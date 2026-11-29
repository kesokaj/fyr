package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kesokaj/fyr/internal/brain"
	"github.com/kesokaj/fyr/internal/trail"
)

func TestCheckpointCLISaveShowClearAndJSON(t *testing.T) {
	home := t.TempDir()
	root := checkRepo(t, map[string]string{
		".gitignore": ".agents/scratch/*\n",
		"main.go":    "package main\n\nfunc main() {}\n",
	})
	planID, err := brain.Add(brain.Options{Home: home, Dir: root}, brain.AddInput{
		Kind:  "plan",
		Title: "CLI Checkpoint Plan",
		Body:  strings.NewReader("### Phase 2B — CLI\n- [ ] Wire checkpoint subverbs\n"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "-C", root, "checkout", "-b", "work/cp").CombinedOutput(); err != nil {
		t.Fatalf("git checkout -b: %v\n%s", err, out)
	}
	if err := os.WriteFile(filepath.Join(root, "main.go"), []byte("package main\n\nfunc main() { println(1) }\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	t.Run("text_round_trip", func(t *testing.T) {
		var out, errBuf bytes.Buffer
		stderr = &errBuf
		defer func() { stderr = os.Stderr }()

		code := exitOf(run([]string{
			"checkpoint", "save", "--dir", root, "--home", home, "--conv", "conv-cli",
			"--plan", planID, "--next", "Run tests",
			"--decision", "D1", "--decision", "D2", "--dead-end", "DE1",
		}, &out))
		if code != 0 || errBuf.Len() != 0 {
			t.Fatalf("save exit=%d err=%q out:\n%s", code, errBuf.String(), out.String())
		}
		if !strings.Contains(out.String(), "compact-ledger-conv-cli.md") || !strings.Contains(out.String(), "/compact ") {
			t.Fatalf("save output missing path or /compact line:\n%s", out.String())
		}

		out.Reset()
		if code := exitOf(run([]string{"checkpoint", "show", "--dir", root, "--home", home, "--conv", "conv-cli"}, &out)); code != 0 {
			t.Fatalf("show exit=%d out:\n%s", code, out.String())
		}
		for _, want := range []string{"Plan: " + planID, "Phase 2B", "Wire checkpoint subverbs", "Run tests", "- D1", "- D2", "- DE1"} {
			if !strings.Contains(out.String(), want) {
				t.Fatalf("show output missing %q:\n%s", want, out.String())
			}
		}

		out.Reset()
		if code := exitOf(run([]string{"checkpoint", "clear", "--dir", root, "--home", home, "--conv", "conv-cli"}, &out)); code != 0 {
			t.Fatalf("clear exit=%d out:\n%s", code, out.String())
		}
		if _, err := os.Lstat(trail.CompactLedgerPath(root, "conv-cli")); !os.IsNotExist(err) {
			t.Fatalf("ledger file still exists after clear: %v", err)
		}
	})

	t.Run("json_round_trip", func(t *testing.T) {
		out, code := runCLI(t, "checkpoint", "save", "--dir", root, "--home", home, "--conv", "conv-json", "--base", "HEAD", "--next", "Next JSON", "--json")
		if code != 0 {
			t.Fatalf("save --json exit=%d:\n%s", code, out)
		}
		var rep map[string]any
		if err := json.Unmarshal([]byte(out), &rep); err != nil {
			t.Fatalf("invalid json: %v\n%s", err, out)
		}
		if rep["ok"] != true || rep["action"] != "save" || rep["conversationId"] != "conv-json" || rep["compactCommand"] == "" {
			t.Fatalf("unexpected save json: %+v", rep)
		}

		out, code = runCLI(t, "checkpoint", "show", "--dir", root, "--home", home, "--conv", "conv-json", "--json")
		if code != 0 {
			t.Fatalf("show --json exit=%d:\n%s", code, out)
		}
		rep = mustJSONObject(t, "show --json", out)
		if rep["ok"] != true || rep["found"] != true || !strings.Contains(rep["content"].(string), "Next JSON") {
			t.Fatalf("unexpected show json: %+v", rep)
		}

		out, code = runCLI(t, "checkpoint", "clear", "--dir", root, "--home", home, "--conv", "conv-json", "--json")
		if code != 0 {
			t.Fatalf("clear --json exit=%d:\n%s", code, out)
		}
		rep = mustJSONObject(t, "clear --json", out)
		if rep["ok"] != true || rep["found"] != true {
			t.Fatalf("unexpected clear json: %+v", rep)
		}

		out, code = runCLI(t, "checkpoint", "show", "--dir", root, "--home", home, "--conv", "conv-json", "--json")
		if code != 0 {
			t.Fatalf("show after clear --json exit=%d:\n%s", code, out)
		}
		rep = mustJSONObject(t, "show after clear --json", out)
		if rep["ok"] != true || rep["found"] != false {
			t.Fatalf("expected found=false after clear, got: %+v", rep)
		}
	})
}

func TestCheckpointCLIUsageErrorsExit2(t *testing.T) {
	home := t.TempDir()
	root := checkRepo(t, map[string]string{"a.go": "package main\n"})
	for _, args := range [][]string{
		{"checkpoint", "--home", home},
		{"checkpoint", "frob", "--home", home},
		{"checkpoint", "save", "extra", "--home", home},
		{"checkpoint", "show", "a", "b", "--home", home},
		{"checkpoint", "show", "--next", "x", "--home", home},
		{"checkpoint", "show", "--decision", "d", "--home", home},
		{"checkpoint", "clear", "--plan", "PLAN-1", "--home", home},
		{"checkpoint", "clear", "--base", "HEAD", "--home", home},
		{"checkpoint", "save", "--dir", root, "--home", home, "--plan", ""},
		{"checkpoint", "save", "--dir", root, "--home", home, "--base", ""},
	} {
		out, code := runCLI(t, args...)
		if code != 2 {
			t.Errorf("fyr %v: exit=%d, want 2\n%s", args, code, out)
		}
	}
}

func TestCheckpointRealHomeGuardRefusal(t *testing.T) {
	guardHome(t, "")
	root := checkRepo(t, map[string]string{"a.go": "package main\n"})
	for _, sub := range []string{"save", "show", "clear"} {
		var out bytes.Buffer
		err := run([]string{"checkpoint", sub, "--dir", root}, &out)
		if !isGuardRefusal(err, out.String()) {
			t.Errorf("checkpoint %s without --home: err=%v out=%q, want exit 2 BUG-507 refusal", sub, err, out.String())
		}
	}
}

func TestCheckpointShowSanitizesControlBytes(t *testing.T) {
	home := t.TempDir()
	root := checkRepo(t, map[string]string{
		".gitignore": ".agents/scratch/*\n",
		"main.go":    "package main\n",
	})
	rawLedger := "# Compact Ledger\n\n- Branch: \x1b[31mred\x1b[0m\x07\x7f\n- Note: \x1b]0;title\x07ok\n"
	if _, err := trail.WriteCompactLedger(root, "conv-ansi", []byte(rawLedger)); err != nil {
		t.Fatal(err)
	}

	out, code := runCLI(t, "checkpoint", "show", "--dir", root, "--home", home, "--conv", "conv-ansi")
	if code != 0 {
		t.Fatalf("checkpoint show exit=%d:\n%s", code, out)
	}
	for i := 0; i < len(out); i++ {
		b := out[i]
		if (b < 0x20 && b != '\n') || b == 0x7f {
			t.Fatalf("checkpoint show stdout retained control byte 0x%02x at %d:\n%q", b, i, out)
		}
	}
	if !strings.Contains(out, "red") || !strings.Contains(out, "ok") || strings.Count(out, "\n") < 3 {
		t.Fatalf("checkpoint show stdout lost printable lines:\n%q", out)
	}
}
