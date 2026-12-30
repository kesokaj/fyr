package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kesokaj/fyr/internal/gate"
)

func writeWaveManifestT(t *testing.T, repo, rel string, entries []gate.WaveEntry) string {
	t.Helper()
	raw, err := json.MarshalIndent(entries, "", "  ")
	if err != nil {
		t.Fatalf("marshal wave manifest: %v", err)
	}
	full := filepath.Join(repo, filepath.FromSlash(rel))
	writeCLITestFile(t, full, string(raw)+"\n")
	return rel
}

func TestVerbLandWaveHappyPath(t *testing.T) {
	t.Run("json with explicit test command", func(t *testing.T) {
		home := t.TempDir()
		repo := initCLITestRepo(t)
		commitBranchFilesT(t, repo, "slice-a", map[string]string{
			"a.go":      "package main\n\nfunc A() int { return 1 }\n",
			"a_test.go": "package main\n\nimport \"testing\"\n\nfunc TestA(t *testing.T) {\n\tif A() != 1 {\n\t\tt.Fatal()\n\t}\n}\n",
		})
		commitBranchFilesT(t, repo, "slice-b", map[string]string{
			"b.go":      "package main\n\nfunc B() int { return 2 }\n",
			"b_test.go": "package main\n\nimport \"testing\"\n\nfunc TestB(t *testing.T) {\n\tif B() != 2 {\n\t\tt.Fatal()\n\t}\n}\n",
		})
		beforeHead := runGitCLI(t, repo, "rev-parse", "HEAD")
		manifestRel := writeWaveManifestT(t, repo, ".agents/scratch/wave.json", []gate.WaveEntry{
			{Branch: "slice-a", Message: "land slice a", Lease: []string{"a*.go"}},
			{Branch: "slice-b", Message: "land slice b", Lease: []string{"b*.go"}},
		})

		outStr, errStr, code := runCLIWithErr(
			"land", "--wave-file", manifestRel,
			"--timeout", "5m",
			"--test", "go test ./...",
			"--home", home, "--dir", repo, "--json",
		)
		if code != 0 {
			t.Fatalf("fyr land --wave-file --json failed: code=%d out=%s err=%s", code, outStr, errStr)
		}
		var rep gate.LandWaveReport
		if err := json.Unmarshal([]byte(outStr), &rep); err != nil {
			t.Fatalf("decode LandWaveReport: %v\nout=%s", err, outStr)
		}
		if !rep.OK || rep.Target != "main" || rep.LandCommit == "" || rep.LandCommit == beforeHead {
			t.Fatalf("unexpected LandWaveReport: %+v", rep)
		}
		if len(rep.Slices) != 2 || !rep.Slices[0].OK || !rep.Slices[1].OK {
			t.Fatalf("unexpected wave slices: %+v", rep.Slices)
		}
		if rep.FinalVerify == nil || !rep.FinalVerify.OK || rep.BisectedBranch != "" || rep.StampPath == "" {
			t.Fatalf("unexpected finalVerify/bisected/stamp: %+v", rep)
		}
		if afterHead := runGitCLI(t, repo, "rev-parse", "HEAD"); afterHead != rep.LandCommit {
			t.Fatalf("main HEAD = %s, want %s", afterHead, rep.LandCommit)
		}
		for _, br := range []string{"slice-a", "slice-b"} {
			if out := runGitCLI(t, repo, "branch", "--list", br); out != "" {
				t.Errorf("branch %s still exists after wave land: %q", br, out)
			}
		}
		if _, err := os.Stat(filepath.Join(repo, "a.go")); err != nil {
			t.Errorf("a.go missing on main after wave land: %v", err)
		}
		if _, err := os.Stat(filepath.Join(repo, "b.go")); err != nil {
			t.Errorf("b.go missing on main after wave land: %v", err)
		}
	})

	t.Run("text output", func(t *testing.T) {
		home := t.TempDir()
		repo := initCLITestRepo(t)
		commitBranchFilesT(t, repo, "slice-t", map[string]string{
			"t.go": "package main\n\nfunc TVal() int { return 3 }\n",
		})
		manifestRel := writeWaveManifestT(t, repo, ".agents/scratch/wave-text.json", []gate.WaveEntry{
			{Branch: "slice-t", Lease: []string{"t.go"}},
		})
		outStr, errStr, code := runCLIWithErr(
			"land", "--wave-file", manifestRel,
			"--test", "go test ./...",
			"--home", home, "--dir", repo,
		)
		if code != 0 || !strings.Contains(outStr, "land: PASS wave (1 slice(s)) -> main") {
			t.Fatalf("fyr land --wave-file text failed: code=%d out=%q err=%q", code, outStr, errStr)
		}
	})

	t.Run("subdirectory invocation resolves repo-root manifest", func(t *testing.T) {
		home := t.TempDir()
		repo := initCLITestRepo(t)
		subDir := filepath.Join(repo, "sub", "nested")
		if err := os.MkdirAll(subDir, 0o755); err != nil {
			t.Fatal(err)
		}
		commitBranchFilesT(t, repo, "slice-sub", map[string]string{
			"subfile.go": "package main\n\nfunc SubVal() int { return 7 }\n",
		})
		manifestRel := writeWaveManifestT(t, repo, ".agents/scratch/wave-sub.json", []gate.WaveEntry{
			{Branch: "slice-sub", Lease: []string{"subfile.go"}},
		})
		outStr, errStr, code := runCLIWithErr(
			"land", "--wave-file", manifestRel,
			"--test", "go test ./...",
			"--home", home, "--dir", subDir, "--json",
		)
		if code != 0 {
			t.Fatalf("subdirectory fyr land --wave-file failed: code=%d out=%s err=%s", code, outStr, errStr)
		}
		var rep gate.LandWaveReport
		if err := json.Unmarshal([]byte(outStr), &rep); err != nil || !rep.OK {
			t.Fatalf("unexpected subdirectory LandWaveReport: err=%v rep=%+v", err, rep)
		}
	})
}

func TestVerbLandWaveInvalidFlags(t *testing.T) {
	home := t.TempDir()
	repo := initCLITestRepo(t)
	manifestRel := writeWaveManifestT(t, repo, ".agents/scratch/wave.json", []gate.WaveEntry{
		{Branch: "slice-a"},
	})
	leasePath := filepath.Join(repo, ".agents/scratch/lease.txt")
	writeCLITestFile(t, leasePath, "a.go\n")

	cases := []struct {
		name string
		args []string
		want string
	}{
		{
			name: "wave-file with positional branch",
			args: []string{"land", "--wave-file", manifestRel, "slice-a"},
			want: "takes no <branch>",
		},
		{
			name: "wave-file with lease",
			args: []string{"land", "--wave-file", manifestRel, "--lease", "a.go"},
			want: "cannot be combined with --lease",
		},
		{
			name: "wave-file with lease-file",
			args: []string{"land", "--wave-file", manifestRel, "--lease-file", leasePath},
			want: "cannot be combined with --lease-file",
		},
		{
			name: "wave-file with message",
			args: []string{"land", "--wave-file", manifestRel, "--message", "squash"},
			want: "cannot be combined with --message",
		},
		{
			name: "wave-file with max-files",
			args: []string{"land", "--wave-file", manifestRel, "--max-files", "10"},
			want: "cannot be combined with --max-files",
		},
		{
			name: "wave-file with max-lines",
			args: []string{"land", "--wave-file", manifestRel, "--max-lines", "100"},
			want: "cannot be combined with --max-lines",
		},
		{
			name: "wave-file with judge",
			args: []string{"land", "--wave-file", manifestRel, "--judge", "check it"},
			want: "cannot be combined with --judge",
		},
		{
			name: "wave-file with judge-panel",
			args: []string{"land", "--wave-file", manifestRel, "--judge-panel"},
			want: "cannot be combined with --judge-panel",
		},
		{
			name: "wave-file with judge-model",
			args: []string{"land", "--wave-file", manifestRel, "--judge-model", "gemini-4-carbon-high"},
			want: "cannot be combined with --judge-model",
		},
		{
			name: "wave-file with panel-consensus",
			args: []string{"land", "--wave-file", manifestRel, "--panel-consensus", "2/3"},
			want: "cannot be combined with --panel-consensus",
		},
		{
			name: "wave-file with judge-models",
			args: []string{"land", "--wave-file", manifestRel, "--judge-models", "a,b,c"},
			want: "cannot be combined with --judge-models",
		},
		{
			name: "wave-file with worker-model",
			args: []string{"land", "--wave-file", manifestRel, "--worker-model", "m1"},
			want: "cannot be combined with --worker-model",
		},
		{
			name: "wave-file with worker-session",
			args: []string{"land", "--wave-file", manifestRel, "--worker-session", "s1"},
			want: "cannot be combined with --worker-session",
		},
		{
			name: "empty wave-file",
			args: []string{"land", "--wave-file", "   "},
			want: "--wave-file requires a manifest path",
		},
		{
			name: "test without wave-file",
			args: []string{"land", "slice-a", "--test", "go test ./..."},
			want: "--test requires --wave-file",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fullArgs := append(append([]string{}, tc.args...), "--home", home, "--dir", repo)
			outStr, errStr, code := runCLIWithErr(fullArgs...)
			if code != 2 {
				t.Fatalf("fyr %v: exit=%d, want 2 (out=%q err=%q)", tc.args, code, outStr, errStr)
			}
			if !strings.Contains(outStr, tc.want) || !strings.Contains(outStr, "usage: fyr land") {
				t.Fatalf("fyr %v: out=%q want %q + usage synopsis", tc.args, outStr, tc.want)
			}
		})
	}
}

func TestVerbLandWaveManifestRefusal(t *testing.T) {
	home := t.TempDir()
	repo := initCLITestRepo(t)
	outside := filepath.Join(t.TempDir(), "outside.json")
	writeCLITestFile(t, outside, `[{"branch":"slice-a"}]`+"\n")

	realInside := filepath.Join(repo, ".agents/scratch/real.json")
	writeCLITestFile(t, realInside, `[{"branch":"slice-a"}]`+"\n")
	symPath := filepath.Join(repo, ".agents/scratch/symlink.json")
	if err := os.Symlink(realInside, symPath); err != nil {
		t.Fatalf("symlink manifest: %v", err)
	}
	badJSON := ".agents/scratch/bad.json"
	writeCLITestFile(t, filepath.Join(repo, badJSON), "{not-json\n")

	cases := []struct {
		name     string
		manifest string
	}{
		{name: "missing manifest", manifest: ".agents/scratch/missing.json"},
		{name: "symlinked manifest", manifest: ".agents/scratch/symlink.json"},
		{name: "outside root manifest", manifest: outside},
		{name: "parent traversal manifest", manifest: "../outside.json"},
		{name: "malformed json manifest", manifest: badJSON},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			outStr, errStr, code := runCLIWithErr(
				"land", "--wave-file", tc.manifest,
				"--home", home, "--dir", repo, "--json",
			)
			if code != 2 {
				t.Fatalf("fyr land --wave-file %q: exit=%d, want 2 (out=%q err=%q)", tc.manifest, code, outStr, errStr)
			}
			if strings.TrimSpace(errStr) == "" {
				t.Fatalf("expected error detail on stderr for %q", tc.manifest)
			}
		})
	}
}

func TestVerbLandWaveVerifyFailureBisect(t *testing.T) {
	home := t.TempDir()
	repo := initCLITestRepo(t)
	// wave_check_test.go is gated behind -tags wavecheck so per-slice fast verify
	// passes for both slices, while final verify (--test "go test -tags wavecheck .")
	// catches bad_marker.txt and bisects the failure cleanly to slice-bad.
	writeCLITestFile(t, filepath.Join(repo, "wave_check_test.go"), `//go:build wavecheck

package main

import (
	"os"
	"testing"
)

func TestWaveMarker(t *testing.T) {
	if _, err := os.Stat("bad_marker.txt"); err == nil {
		t.Fatal("bad_marker.txt must not exist")
	}
}
`)
	runGitCLI(t, repo, "add", "wave_check_test.go")
	runGitCLI(t, repo, "commit", "-m", "add tagged wave marker check")

	commitBranchFilesT(t, repo, "slice-good", map[string]string{
		"good.go":      "package main\n\nfunc Good() int { return 1 }\n",
		"good_test.go": "package main\n\nimport \"testing\"\n\nfunc TestGood(t *testing.T) {\n\tif Good() != 1 {\n\t\tt.Fatal()\n\t}\n}\n",
	})
	commitBranchFilesT(t, repo, "slice-bad", map[string]string{
		"bad_marker.txt": "boom\n",
	})

	beforeHead := runGitCLI(t, repo, "rev-parse", "HEAD")
	manifestRel := writeWaveManifestT(t, repo, ".agents/scratch/wave-fail.json", []gate.WaveEntry{
		{Branch: "slice-good", Lease: []string{"good*.go"}},
		{Branch: "slice-bad", Lease: []string{"bad_marker.txt"}},
	})

	outStr, errStr, code := runCLIWithErr(
		"land", "--wave-file", manifestRel,
		"--test", "go test -tags wavecheck .",
		"--home", home, "--dir", repo, "--json",
	)
	if code != 1 {
		t.Fatalf("verify-failing wave: exit=%d, want 1 (out=%s err=%s)", code, outStr, errStr)
	}
	var rep gate.LandWaveReport
	if err := json.Unmarshal([]byte(outStr), &rep); err != nil {
		t.Fatalf("decode failure LandWaveReport: %v\nout=%s", err, outStr)
	}
	if rep.OK || rep.BisectedBranch != "slice-bad" || rep.FinalVerify == nil || rep.FinalVerify.OK {
		t.Fatalf("unexpected failure LandWaveReport: %+v", rep)
	}
	if afterHead := runGitCLI(t, repo, "rev-parse", "HEAD"); afterHead != beforeHead {
		t.Fatalf("main HEAD moved on failed wave: before=%s after=%s", beforeHead, afterHead)
	}
	for _, br := range []string{"slice-good", "slice-bad"} {
		if out := runGitCLI(t, repo, "branch", "--list", br); out == "" {
			t.Errorf("branch %s was deleted despite wave failure", br)
		}
	}

	// Text mode also exits 1 and surfaces the bisected branch.
	textOut, textErr, textCode := runCLIWithErr(
		"land", "--wave-file", manifestRel,
		"--test", "go test -tags wavecheck .",
		"--home", home, "--dir", repo,
	)
	if textCode != 1 || !strings.Contains(textOut, "land: FAIL wave") || !strings.Contains(textOut, "slice-bad") {
		t.Fatalf("text failure wave: code=%d out=%q err=%q", textCode, textOut, textErr)
	}
}
