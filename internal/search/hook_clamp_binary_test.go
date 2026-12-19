package search

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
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
