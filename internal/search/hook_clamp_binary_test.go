package search

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPreToolUseHookAllowsInWorkspacePNGAndImages(t *testing.T) {
	t.Parallel()
	dir, home := setupHookRepo(t), t.TempDir()

	// Build a realistic >40 KiB PNG payload containing hundreds of 0x0a bytes (mirroring
	// home-desktop.png from v11.9.0 dogfooding) and a >20 KiB WebP payload.
	pngHeader := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0, 0, 0, 0x0d, 'I', 'H', 'D', 'R'}
	pngData := append([]byte{}, pngHeader...)
	for len(pngData) < 50*1024 {
		if len(pngData)%130 == 0 {
			pngData = append(pngData, '\n')
		} else {
			pngData = append(pngData, byte((len(pngData)*17+3)&0xff))
		}
	}
	pngRel := filepath.Join(".agents", "scratch", "ui-mockups", "round-1", "home-desktop.png")
	pngAbs := filepath.Join(dir, pngRel)
	if err := os.MkdirAll(filepath.Dir(pngAbs), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pngAbs, pngData, 0o644); err != nil {
		t.Fatal(err)
	}

	webpHeader := []byte{'R', 'I', 'F', 'F', 0x00, 0x50, 0x00, 0x00, 'W', 'E', 'B', 'P', 'V', 'P', '8', ' '}
	webpData := append([]byte{}, webpHeader...)
	for len(webpData) < 24*1024 {
		webpData = append(webpData, '\n', 0x01, 0x02, 0x03)
	}
	if err := os.WriteFile(filepath.Join(dir, "shot.webp"), webpData, 0o644); err != nil {
		t.Fatal(err)
	}

	callRead := func(convID string, args map[string]any) HookDecisionOutput {
		t.Helper()
		req, err := json.Marshal(map[string]any{
			"conversationId": convID,
			"workspacePaths": []string{dir},
			"toolCall":       map[string]any{"name": "read_file", "args": args},
		})
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		var out bytes.Buffer
		if err := Search(Options{Home: home, Hook: "pre-tool-use", HookIn: bytes.NewReader(req), hookDeadline: testHookDeadline}, &out); err != nil {
			t.Fatalf("pre-tool-use: %v", err)
		}
		var dec HookDecisionOutput
		if err := json.Unmarshal(out.Bytes(), &dec); err != nil {
			t.Fatalf("unmarshal %q: %v", out.String(), err)
		}
		return dec
	}

	// Both initial and repeat reads of in-workspace PNG/WebP must be allowed without [CLAMPED] or [UNCHANGED].
	if dec := callRead("conv-e2e-png", map[string]any{"Path": pngAbs}); dec.Decision != "allow" || strings.Contains(dec.Reason, "[CLAMPED]") {
		t.Fatalf("1st read_file home-desktop.png = %+v, want allow", dec)
	}
	if dec := callRead("conv-e2e-png", map[string]any{"Path": pngAbs}); dec.Decision != "allow" || strings.Contains(dec.Reason, "[UNCHANGED]") {
		t.Fatalf("2nd read_file home-desktop.png = %+v, want allow", dec)
	}
	if dec := callRead("conv-e2e-webp", map[string]any{"Path": "shot.webp"}); dec.Decision != "allow" {
		t.Fatalf("1st read_file shot.webp = %+v, want allow", dec)
	}
	if dec := callRead("conv-e2e-webp", map[string]any{"Path": "shot.webp", "ImageOptions": map[string]any{"MediaResolution": "high"}}); dec.Decision != "allow" {
		t.Fatalf("2nd read_file shot.webp = %+v, want allow", dec)
	}
}

func seedLargeExtensionlessFiles(t *testing.T, dir string) string {
	t.Helper()
	blobsDir := filepath.Join(dir, "blobs")
	if err := os.MkdirAll(blobsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	over1MiB := 1<<20 + 4096
	elfData := make([]byte, over1MiB)
	copy(elfData, []byte{0x7f, 'E', 'L', 'F', 2, 1, 1, 0})
	for i := 16; i < len(elfData); i += 128 {
		elfData[i] = '\n'
	}
	nulData := bytes.Repeat([]byte("x"), over1MiB)
	nulData[120] = 0x00
	for i := 256; i < len(nulData); i += 128 {
		nulData[i] = '\n'
	}
	var largeText, midText strings.Builder
	for i := 1; largeText.Len() < over1MiB; i++ {
		fmt.Fprintf(&largeText, "plain text line %06d %s\n", i, strings.Repeat("t", 48))
	}
	for i := 1; i <= 700; i++ {
		fmt.Fprintf(&midText, "plain text line %04d %s\n", i, strings.Repeat("m", 50))
	}
	for name, data := range map[string][]byte{
		"big-elf":  elfData,
		"big-nul":  nulData,
		"big-text": []byte(largeText.String()),
		"mid-text": []byte(midText.String()),
	} {
		if err := os.WriteFile(filepath.Join(blobsDir, name), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return blobsDir
}

func TestPreToolReadLargeExtensionlessBinary(t *testing.T) {
	t.Parallel()
	dir, home := setupHookRepo(t), t.TempDir()
	blobsDir := seedLargeExtensionlessFiles(t, dir)

	callReadErr := func(convID, rel string) (HookDecisionOutput, error) {
		req, err := json.Marshal(map[string]any{
			"conversationId": convID,
			"workspacePaths": []string{dir},
			"toolCall":       map[string]any{"name": "read_file", "args": map[string]any{"Path": rel}},
		})
		if err != nil {
			return HookDecisionOutput{}, fmt.Errorf("marshal: %w", err)
		}
		var out bytes.Buffer
		if err := Search(Options{Home: home, Hook: "pre-tool-use", HookIn: bytes.NewReader(req), hookDeadline: testHookDeadline}, &out); err != nil {
			return HookDecisionOutput{}, fmt.Errorf("pre-tool-use(%s): %w", rel, err)
		}
		var dec HookDecisionOutput
		if err := json.Unmarshal(out.Bytes(), &dec); err != nil {
			return HookDecisionOutput{}, fmt.Errorf("unmarshal %q: %w", out.String(), err)
		}
		return dec, nil
	}
	callRead := func(convID, rel string) HookDecisionOutput {
		t.Helper()
		dec, err := callReadErr(convID, rel)
		if err != nil {
			t.Fatal(err)
		}
		return dec
	}

	for _, rel := range []string{"blobs/big-elf", "blobs/big-nul"} {
		for pass := 1; pass <= 2; pass++ {
			if dec := callRead("conv-e2e-"+rel, rel); dec.Decision != "allow" || dec.Reason != "" {
				t.Fatalf("pass %d %s = %+v, want allow with empty reason", pass, rel, dec)
			}
		}
	}
	if dec := callRead("conv-e2e-big-text", "blobs/big-text"); dec.Decision != "allow" {
		t.Fatalf("big-text = %+v, want allow", dec)
	}
	if dec := callRead("conv-e2e-mid-text", "blobs/mid-text"); dec.Decision != "deny" || !strings.HasPrefix(dec.Reason, "[CLAMPED]\n") {
		t.Fatalf("mid-text = %+v, want deny [CLAMPED]", dec)
	}
	if mkfifo, err := exec.LookPath("mkfifo"); err == nil {
		if err := exec.Command(mkfifo, filepath.Join(blobsDir, "pipe")).Run(); err == nil {
			type fifoRes struct {
				dec HookDecisionOutput
				err error
			}
			done := make(chan fifoRes, 1)
			go func() {
				dec, err := callReadErr("conv-e2e-fifo", "blobs/pipe")
				done <- fifoRes{dec: dec, err: err}
			}()
			select {
			case res := <-done:
				if res.err != nil {
					t.Fatalf("fifo error: %v", res.err)
				}
				if res.dec.Decision != "allow" {
					t.Fatalf("fifo = %+v, want allow", res.dec)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("pre-tool-use hook blocked on FIFO")
			}
		}
	}
}
