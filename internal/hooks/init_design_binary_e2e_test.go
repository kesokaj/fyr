package hooks_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kesokaj/fyr/internal/check"
	"github.com/kesokaj/fyr/internal/hooks"
	"github.com/kesokaj/fyr/internal/search"
)

// TestInitProjectDesignAndBinaryReadHookE2E scaffolds a fresh git repository
// from skills/fyr-init-project/assets/ (including opt-in DESIGN.md and a real
// >32 KiB PNG generated via stdlib image/png) and verifies both:
//
//	(a) check.Run returns 0 findings on the scaffold (pinning BUG-004);
//	(b) PreToolUse read_file allows the >32 KiB PNG without [CLAMPED] (BUG-003)
//	    while clamping a >600-line / >32 KiB plain-text control file.
func TestInitProjectDesignAndBinaryReadHookE2E(t *testing.T) {
	t.Parallel()
	assetsDir := initProjectAssetsDir(t)
	home := t.TempDir()

	pngBytes := makeLargeValidPNG(t, 160, 120)
	if len(pngBytes) <= hooks.MaxReadFileBytes {
		t.Fatalf("generated PNG size = %d bytes, want > %d", len(pngBytes), hooks.MaxReadFileBytes)
	}
	if _, err := png.Decode(bytes.NewReader(pngBytes)); err != nil {
		t.Fatalf("generated PNG failed decode: %v", err)
	}

	repo := scaffoldInitProjectRepo(t, assetsDir, pngBytes, false)

	t.Run("check-run-clean-on-fresh-scaffold", func(t *testing.T) {
		rep, err := check.Run(repo, initScaffoldVocab(), home)
		if err != nil {
			t.Fatalf("check.Run(scaffold): %v", err)
		}
		if len(rep.Findings) != 0 {
			t.Fatalf("check.Run(scaffold) returned %d findings, want 0:\n%+v", len(rep.Findings), rep.Findings)
		}
	})

	t.Run("check-run-catches-backticked-missing-inspiration-dir", func(t *testing.T) {
		badRepo := scaffoldInitProjectRepo(t, assetsDir, pngBytes, true)
		rep, err := check.Run(badRepo, initScaffoldVocab(), t.TempDir())
		if err != nil {
			t.Fatalf("check.Run(bad scaffold): %v", err)
		}
		found := false
		for _, f := range rep.Findings {
			if f.Where == "DESIGN.md" && strings.Contains(f.Text, "docs/design/inspiration") {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("expected BUG-004 negative control finding for DESIGN.md docs/design/inspiration, got: %+v", rep.Findings)
		}
	})

	t.Run("pre-tool-use-allows-png-and-clamps-large-text", func(t *testing.T) {
		assertPreToolUseBinaryAndTextClamp(t, home, repo)
	})
}

func runInitGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=Test Operator",
		"GIT_AUTHOR_EMAIL=test@example.invalid",
		"GIT_COMMITTER_NAME=Test Operator",
		"GIT_COMMITTER_EMAIL=test@example.invalid",
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func initProjectAssetsDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join("..", "..", "skills", "fyr-init-project", "assets")
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		t.Fatalf("locate skills/fyr-init-project/assets at %s: err=%v", dir, err)
	}
	return dir
}

func makeLargeValidPNG(t *testing.T, width, height int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, width, height))
	var state uint64 = 0x9e3779b97f4a7c15
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			state = state*6364136223846793005 + 1442695040888963407
			img.SetNRGBA(x, y, color.NRGBA{
				R: byte(state >> 56),
				G: byte(state >> 48),
				B: byte(state >> 40),
				A: 0xff,
			})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	return buf.Bytes()
}

func scaffoldInitProjectRepo(t *testing.T, assetsDir string, pngBytes []byte, breakInspirationPath bool) string {
	t.Helper()
	repo := t.TempDir()
	runInitGit(t, repo, "init", "-q")

	copyInitRootDocs(t, assetsDir, repo)
	copyInitAgentsTree(t, filepath.Join(assetsDir, "agents-tree"), filepath.Join(repo, ".agents"))
	writeScaffoldDesignAndAssets(t, assetsDir, repo, pngBytes, breakInspirationPath)
	writeScaffoldTextControls(t, repo)

	runInitGit(t, repo, "add", "-A")
	runInitGit(t, repo, "commit", "-qm", "scaffold init project")
	return repo
}

func initScaffoldVocab() check.Vocabulary {
	return check.Vocabulary{
		"ast":    {Flags: map[string]bool{"slice": true, "contracts": true, "skeleton": true}},
		"close":  {Flags: map[string]bool{"id": true, "title": true, "body-file": true}},
		"search": {Flags: map[string]bool{"refs": true}},
		"verify": {Flags: map[string]bool{"test": true}},
		"record": {
			Subverbs: map[string]map[string]bool{
				"add":  {"id": true, "title": true, "body-file": true},
				"get":  {"global": true},
				"list": {"kind": true},
				"log":  {"limit": true},
			},
		},
	}
}

func copyInitRootDocs(t *testing.T, assetsDir, repo string) {
	t.Helper()
	rootFiles := []string{
		"README.md", "AGENTS.md", "PRD.md", "SDD.md",
		"TDD.md", "TODO.md", "ROADMAP.md", "DREAM.md",
		"docs/README.md", "docs/deploy.md",
	}
	for _, rel := range rootFiles {
		raw, err := os.ReadFile(filepath.Join(assetsDir, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("read asset %s: %v", rel, err)
		}
		text := string(raw)
		if rel == "SDD.md" {
			// Per fyr-init-project Step 3: keep Satisfies as "—" and omit placeholder R1
			// rows from SDD.md ## Trace while PRD.md example R# items stay fenced.
			if !strings.Contains(text, "| R1 | M1 |") || !strings.Contains(text, "| R1 |") {
				t.Fatalf("SDD.md template missing expected | R1 | M1 | / | R1 | anchors")
			}
			text = strings.ReplaceAll(text, "| R1 | M1 |\n", "")
			text = strings.ReplaceAll(text, "| R1 | M1 |", "")
			text = strings.ReplaceAll(text, "| R1 |", "| — |")
		}
		dst := filepath.Join(repo, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dst, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func copyInitAgentsTree(t *testing.T, srcRoot, dstRoot string) {
	t.Helper()
	err := filepath.WalkDir(srcRoot, func(p string, d fs.DirEntry, werr error) error {
		if werr != nil || d.IsDir() {
			return werr
		}
		rel, err := filepath.Rel(srcRoot, p)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		dst := filepath.Join(dstRoot, rel)
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		return os.WriteFile(dst, data, 0o644)
	})
	if err != nil {
		t.Fatalf("copy agents-tree: %v", err)
	}
}

func writeScaffoldDesignAndAssets(t *testing.T, assetsDir, repo string, pngBytes []byte, breakInspirationPath bool) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(assetsDir, "DESIGN.md"))
	if err != nil {
		t.Fatalf("read DESIGN.md asset: %v", err)
	}
	design := strings.ReplaceAll(string(raw), "<project>/", "")
	const refAnchor = "`<docs/design/references/home-desktop.png>`"
	if strings.Count(design, refAnchor) != 1 {
		t.Fatalf("DESIGN.md asset expected 1 occurrence of %s, got %d", refAnchor, strings.Count(design, refAnchor))
	}
	design = strings.Replace(design, refAnchor, "`docs/design/references/home-desktop.png`", 1)
	if breakInspirationPath {
		const inspAnchor = "under docs/design/inspiration/."
		if strings.Count(design, inspAnchor) != 1 {
			t.Fatalf("DESIGN.md asset expected 1 occurrence of %q, got %d", inspAnchor, strings.Count(design, inspAnchor))
		}
		design = strings.Replace(design, inspAnchor, "under `docs/design/inspiration/`.", 1)
	}
	if err := os.WriteFile(filepath.Join(repo, "DESIGN.md"), []byte(design), 0o644); err != nil {
		t.Fatal(err)
	}
	refDir := filepath.Join(repo, "docs", "design", "references")
	if err := os.MkdirAll(refDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(refDir, ".gitkeep"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(refDir, "home-desktop.png"), pngBytes, 0o644); err != nil {
		t.Fatal(err)
	}
}

func writeScaffoldTextControls(t *testing.T, repo string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(repo, ".gitignore"), []byte(".agents/scratch/\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var bigText strings.Builder
	for i := 1; i <= 700; i++ {
		fmt.Fprintf(&bigText, "line %04d: %s\n", i, strings.Repeat("a", 56))
	}
	if bigText.Len() <= hooks.MaxReadFileBytes {
		t.Fatalf("control text size = %d, want > %d", bigText.Len(), hooks.MaxReadFileBytes)
	}
	ctrlPath := filepath.Join(repo, "notes", "large-control.txt")
	if err := os.MkdirAll(filepath.Dir(ctrlPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ctrlPath, []byte(bigText.String()), 0o644); err != nil {
		t.Fatal(err)
	}
}

func assertPreToolUseBinaryAndTextClamp(t *testing.T, home, repo string) {
	t.Helper()
	invoke := func(convID string, args map[string]any) hooks.HookDecisionOutput {
		t.Helper()
		payload, err := json.Marshal(hooks.HookInput{
			ConversationID: convID,
			WorkspacePaths: []string{repo},
			ToolCall:       hooks.HookToolCall{Name: "read_file", Args: args},
		})
		if err != nil {
			t.Fatalf("marshal HookInput: %v", err)
		}
		var out bytes.Buffer
		opts := search.Options{
			Home:   home,
			Dir:    repo,
			Hook:   "pre-tool-use",
			HookIn: bytes.NewReader(payload),
		}
		if err := search.Search(opts, &out); err != nil {
			t.Fatalf("search.Search(pre-tool-use, %+v): %v", args, err)
		}
		var dec hooks.HookDecisionOutput
		if err := json.Unmarshal(out.Bytes(), &dec); err != nil {
			t.Fatalf("unmarshal hook output %q: %v", out.String(), err)
		}
		return dec
	}

	pngRel := "docs/design/references/home-desktop.png"
	if d1 := invoke("conv-e2e-png", map[string]any{"Path": pngRel}); d1.Decision != "allow" || d1.Reason != "" {
		t.Errorf("1st read_file %s = %+v, want allow with empty reason", pngRel, d1)
	}
	if d2 := invoke("conv-e2e-png", map[string]any{
		"Path":         pngRel,
		"ImageOptions": map[string]any{"MediaResolution": "high"},
	}); d2.Decision != "allow" || d2.Reason != "" {
		t.Errorf("2nd read_file %s = %+v, want allow without [CLAMPED]/[UNCHANGED]", pngRel, d2)
	}

	if dTxt := invoke("conv-e2e-text", map[string]any{"Path": "notes/large-control.txt"}); dTxt.Decision != "deny" || !strings.HasPrefix(dTxt.Reason, "[CLAMPED]\n") {
		t.Errorf("control large-control.txt = %+v, want deny [CLAMPED]", dTxt)
	}

	// Negative control: a .png symlink pointing at a large plain-text file must still clamp.
	spoofPath := filepath.Join(repo, "docs", "design", "references", "spoof.png")
	if err := os.Symlink(filepath.Join(repo, "notes", "large-control.txt"), spoofPath); err != nil {
		t.Fatalf("create spoof.png symlink: %v", err)
	}
	if dSpoof := invoke("conv-e2e-spoof", map[string]any{"Path": "docs/design/references/spoof.png"}); dSpoof.Decision != "deny" || !strings.HasPrefix(dSpoof.Reason, "[CLAMPED]\n") {
		t.Errorf("control symlink spoof.png -> large-control.txt = %+v, want deny [CLAMPED]", dSpoof)
	}
}
