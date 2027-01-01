package gate

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadWaveManifest(t *testing.T) {
	t.Parallel()

	t.Run("valid array manifest", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		raw := `[
			{"branch":"work/slice-a","message":"squash: slice a","lease":["internal/gate/land_*.go"],"maxFiles":5,"maxLines":200},
			{"branch":"work/slice-b","lease":["internal/gate/verify_*.go","internal/gate/*.md"]}
		]`
		writeFile(t, filepath.Join(root, ".agents", "scratch", "wave.json"), raw)

		entries, err := loadWaveManifest(root, ".agents/scratch/wave.json")
		if err != nil {
			t.Fatalf("LoadWaveManifest valid failed: %v", err)
		}
		if len(entries) != 2 || entries[0].Branch != "work/slice-a" || entries[1].Branch != "work/slice-b" {
			t.Fatalf("unexpected entries: %+v", entries)
		}
		if entries[0].Message != "squash: slice a" || entries[0].MaxFiles != 5 || entries[0].MaxLines != 200 {
			t.Fatalf("unexpected entry[0] fields: %+v", entries[0])
		}
	})

	t.Run("valid object manifest", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		writeFile(t, filepath.Join(root, "wave.json"), `{"entries":[{"branch":"work/a","lease":["a/"]},{"branch":"work/b","lease":["b/"]}]}`)
		entries, err := loadWaveManifest(root, "wave.json")
		if err != nil {
			t.Fatalf("LoadWaveManifest object failed: %v", err)
		}
		if len(entries) != 2 {
			t.Fatalf("got %d entries, want 2", len(entries))
		}
	})

	t.Run("refuses symlink manifest and symlink parent dir", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		realPath := filepath.Join(root, "real.json")
		writeFile(t, realPath, `[{"branch":"work/a","lease":["a.go"]}]`)
		linkPath := filepath.Join(root, "link.json")
		if err := os.Symlink(realPath, linkPath); err != nil {
			t.Fatal(err)
		}
		if _, err := loadWaveManifest(root, "link.json"); !errors.Is(err, ErrRefused) {
			t.Fatalf("symlink file: got %v, want ErrRefused", err)
		}

		realDir := filepath.Join(root, "realdir")
		writeFile(t, filepath.Join(realDir, "wave.json"), `[{"branch":"work/a"}]`)
		linkDir := filepath.Join(root, "linkdir")
		if err := os.Symlink(realDir, linkDir); err != nil {
			t.Fatal(err)
		}
		if _, err := loadWaveManifest(root, "linkdir/wave.json"); !errors.Is(err, ErrRefused) {
			t.Fatalf("symlink parent dir: got %v, want ErrRefused", err)
		}
	})

	t.Run("refuses dotdot traversal and out-of-root absolute paths", func(t *testing.T) {
		t.Parallel()
		outer := t.TempDir()
		root := filepath.Join(outer, "repo")
		writeFile(t, filepath.Join(outer, "escape.json"), `[{"branch":"work/a"}]`)
		writeFile(t, filepath.Join(root, "wave.json"), `[{"branch":"work/a"}]`)

		for _, bad := range []string{"../escape.json", "sub/../wave.json", filepath.Join(outer, "escape.json")} {
			if _, err := loadWaveManifest(root, bad); !errors.Is(err, ErrRefused) {
				t.Fatalf("path %q: got %v, want ErrRefused", bad, err)
			}
		}
	})

	t.Run("refuses manifest exceeding 256 KiB", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		big := make([]byte, (256<<10)+1)
		for i := range big {
			big[i] = ' '
		}
		if err := os.WriteFile(filepath.Join(root, "big.json"), big, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := loadWaveManifest(root, "big.json"); !errors.Is(err, ErrRefused) {
			t.Fatalf("oversize manifest: got %v, want ErrRefused", err)
		}
	})

	t.Run("refuses empty list and duplicate branches", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		writeFile(t, filepath.Join(root, "empty.json"), `[]`)
		if _, err := loadWaveManifest(root, "empty.json"); !errors.Is(err, ErrRefused) {
			t.Fatalf("empty list: got %v, want ErrRefused", err)
		}
		writeFile(t, filepath.Join(root, "dup.json"), `[{"branch":"work/a","lease":["a.go"]},{"branch":"work/a","lease":["b.go"]}]`)
		if _, err := loadWaveManifest(root, "dup.json"); !errors.Is(err, ErrRefused) {
			t.Fatalf("duplicate branch: got %v, want ErrRefused", err)
		}
	})

	t.Run("refuses invalid branch refs", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		badBranches := []string{"", "-bad", "a..b", "a b", "HEAD", "a.lock", "a@{1}", "a:b", "/a", "a/", "a//b", ".hidden"}
		for _, br := range badBranches {
			data, _ := json.Marshal([]WaveEntry{{Branch: br}})
			writeFile(t, filepath.Join(root, "bad.json"), string(data))
			if _, err := loadWaveManifest(root, "bad.json"); !errors.Is(err, ErrRefused) {
				t.Fatalf("branch %q: got %v, want ErrRefused", br, err)
			}
		}
	})

	t.Run("refuses pairwise-overlapping leases", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		cases := []struct {
			name string
			l1   []string
			l2   []string
		}{
			{"identical file", []string{"a.go"}, []string{"a.go"}},
			{"dir prefix and file", []string{"internal/gate/"}, []string{"internal/gate/land.go"}},
			{"recursive glob and file", []string{"internal/**"}, []string{"internal/gate/land.go"}},
			{"overlapping globs", []string{"internal/gate/*.go"}, []string{"internal/gate/land_*.go"}},
		}
		for _, tc := range cases {
			entries := []WaveEntry{
				{Branch: "work/a", Lease: tc.l1},
				{Branch: "work/b", Lease: tc.l2},
			}
			data, _ := json.Marshal(entries)
			writeFile(t, filepath.Join(root, "overlap.json"), string(data))
			if _, err := loadWaveManifest(root, "overlap.json"); !errors.Is(err, ErrRefused) {
				t.Fatalf("%s: got %v, want ErrRefused", tc.name, err)
			}
		}
	})
}

func makeWaveBranch(t *testing.T, repo, branch string, files map[string]string, commitMsg string) {
	t.Helper()
	wt := filepath.Join(t.TempDir(), "wt-"+strings.ReplaceAll(branch, "/", "-"))
	runGit(t, repo, "worktree", "add", "-b", branch, wt, "main")
	for rel, body := range files {
		writeFile(t, filepath.Join(wt, filepath.FromSlash(rel)), body)
	}
	runGit(t, wt, "add", ".")
	runGit(t, wt, "commit", "-m", commitMsg)
	runGit(t, repo, "worktree", "remove", wt)
}

func branchExists(repo, branch string) bool {
	return exec.Command("git", "-C", repo, "show-ref", "--verify", "--quiet", "refs/heads/"+branch).Run() == nil
}

func initWaveNonGoRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	runGit(t, dir, "init", "-b", "main")
	runGit(t, dir, "config", "user.name", "Test Operator")
	runGit(t, dir, "config", "user.email", "test@example.com")
	writeFile(t, filepath.Join(dir, "README.md"), "# Non-Go Repo\n")
	writeFile(t, filepath.Join(dir, "check.sh"), "#!/bin/sh\ntest -f a.txt && test -f b.txt\n")
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-m", "initial non-go commit")
	return dir
}

func TestLandWaveGoHappyPath(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := initTestGoRepo(t)
	home := t.TempDir()
	baseHead := runGit(t, repo, "rev-parse", "HEAD")

	makeWaveBranch(t, repo, "work/slice-a", map[string]string{
		"pkg/a/a.go":      "package a\n\nfunc One() int { return 1 }\n",
		"pkg/a/a_test.go": "package a\n\nimport \"testing\"\n\nfunc TestOne(t *testing.T) {\n\tif One() != 1 {\n\t\tt.Fatal(\"bad\")\n\t}\n}\n",
	}, "add pkg/a")
	makeWaveBranch(t, repo, "work/slice-b", map[string]string{
		"pkg/b/b.go":      "package b\n\nfunc Two() int { return 2 }\n",
		"pkg/b/b_test.go": "package b\n\nimport \"testing\"\n\nfunc TestTwo(t *testing.T) {\n\tif Two() != 2 {\n\t\tt.Fatal(\"bad\")\n\t}\n}\n",
	}, "add pkg/b")

	rep, err := LandWave(ctx, LandWaveOptions{
		Dir:  repo,
		Home: home,
		Entries: []WaveEntry{
			{Branch: "work/slice-a", Message: "feat: add pkg/a", Lease: []string{"pkg/a/"}},
			{Branch: "work/slice-b", Message: "feat: add pkg/b", Lease: []string{"pkg/b/"}},
		},
	})
	if err != nil {
		t.Fatalf("LandWave Go happy failed: %v\nreport=%+v", err, rep)
	}
	if !rep.OK || rep.Target != "main" || rep.LandCommit == "" || rep.BisectedBranch != "" {
		t.Fatalf("unexpected report: %+v", rep)
	}
	if len(rep.Slices) != 2 || !rep.Slices[0].OK || !rep.Slices[1].OK {
		t.Fatalf("unexpected slices: %+v", rep.Slices)
	}
	if rep.FinalVerify == nil || !rep.FinalVerify.OK {
		t.Fatalf("expected passing FinalVerify, got %+v", rep.FinalVerify)
	}
	if got := runGit(t, repo, "rev-parse", "HEAD"); got != rep.LandCommit || got == baseHead {
		t.Fatalf("main HEAD = %q, want %q (base=%q)", got, rep.LandCommit, baseHead)
	}
	if count := runGit(t, repo, "rev-list", "--count", baseHead+"..HEAD"); count != "2" {
		t.Fatalf("commits landed on main = %s, want 2", count)
	}
	for _, br := range []string{"work/slice-a", "work/slice-b"} {
		if branchExists(repo, br) {
			t.Fatalf("branch %s should have been deleted", br)
		}
	}
	st, err := ReadStamp(repo)
	if err != nil || !st.OK || st.Head != rep.LandCommit {
		t.Fatalf("verify.stamp mismatch: st=%+v err=%v", st, err)
	}
	if _, err := os.Stat(filepath.Join(repo, ".agents", "scratch", "land-wt")); err != nil {
		t.Fatalf("expected persistent land-wt to exist: %v", err)
	}
}

func TestLandWaveNonGoHappyPath(t *testing.T) {
	ctx := context.Background()
	repo := initWaveNonGoRepo(t)
	home := t.TempDir()
	baseHead := runGit(t, repo, "rev-parse", "HEAD")

	makeWaveBranch(t, repo, "work/doc-a", map[string]string{"a.txt": "alpha\n"}, "add a.txt")
	makeWaveBranch(t, repo, "work/doc-b", map[string]string{"b.txt": "beta\n"}, "add b.txt")

	// Poison go and gofmt on PATH to prove non-Go wave landing never invokes Go toolchain.
	poisonBin := filepath.Join(t.TempDir(), "poison-go")
	if err := os.MkdirAll(poisonBin, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, bin := range []string{"go", "gofmt"} {
		if err := os.WriteFile(filepath.Join(poisonBin, bin), []byte("#!/bin/sh\necho 'forbidden go toolchain call' >&2\nexit 99\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", poisonBin+string(os.PathListSeparator)+os.Getenv("PATH"))

	rep, err := LandWave(ctx, LandWaveOptions{
		Dir:     repo,
		Home:    home,
		TestCmd: "sh check.sh",
		Entries: []WaveEntry{
			{Branch: "work/doc-a", Lease: []string{"a.txt"}},
			{Branch: "work/doc-b", Lease: []string{"b.txt"}},
		},
	})
	if err != nil {
		t.Fatalf("LandWave non-Go happy failed: %v\nreport=%+v", err, rep)
	}
	if !rep.OK || rep.FinalVerify == nil || !rep.FinalVerify.OK {
		t.Fatalf("unexpected non-Go report: %+v", rep)
	}
	if got := runGit(t, repo, "rev-parse", "HEAD"); got != rep.LandCommit || got == baseHead {
		t.Fatalf("main HEAD = %q, want %q", got, rep.LandCommit)
	}
	if _, err := os.Stat(filepath.Join(repo, "a.txt")); err != nil {
		t.Fatalf("missing a.txt on main: %v", err)
	}
	if _, err := os.Stat(filepath.Join(repo, "b.txt")); err != nil {
		t.Fatalf("missing b.txt on main: %v", err)
	}
	for _, br := range []string{"work/doc-a", "work/doc-b"} {
		if branchExists(repo, br) {
			t.Fatalf("branch %s should have been deleted", br)
		}
	}
}

func TestLandWavePerSliceGateFailureLeavesMainUntouched(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := initTestGoRepo(t)
	home := t.TempDir()
	baseHead := runGit(t, repo, "rev-parse", "HEAD")

	makeWaveBranch(t, repo, "work/ok", map[string]string{
		"pkg/ok/ok.go": "package ok\n\nfunc OK() bool { return true }\n",
	}, "add ok")
	makeWaveBranch(t, repo, "work/out-of-lease", map[string]string{
		"pkg/unleased/bad.go": "package unleased\n",
	}, "touch unleased file")

	rep, err := LandWave(ctx, LandWaveOptions{
		Dir:  repo,
		Home: home,
		Entries: []WaveEntry{
			{Branch: "work/ok", Lease: []string{"pkg/ok/"}},
			{Branch: "work/out-of-lease", Lease: []string{"pkg/other/"}},
		},
	})
	if !errors.Is(err, ErrFailed) {
		t.Fatalf("expected ErrFailed on lease violation, got %v", err)
	}
	if rep.OK || len(rep.Slices) != 2 || !rep.Slices[0].OK || rep.Slices[1].OK {
		t.Fatalf("unexpected slices on gate failure: %+v", rep)
	}
	if got := runGit(t, repo, "rev-parse", "HEAD"); got != baseHead {
		t.Fatalf("main HEAD moved on per-slice failure: got %q want %q", got, baseHead)
	}
	for _, br := range []string{"work/ok", "work/out-of-lease"} {
		if !branchExists(repo, br) {
			t.Fatalf("branch %s must be preserved on failure", br)
		}
	}
}

func TestLandWaveFinalVerifyFailureBisectsOffendingSlice(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := initTestGoRepo(t)
	home := t.TempDir()

	// Seed pkg/b and cmd/fyr (which imports pkg/b and asserts b.Val() == 42).
	// Per-slice fast verify excludes cmd/fyr as a direct dependent, so slice 1
	// passes fast verify but breaks final authoritative Verify (`go test -race ./...`).
	writeFile(t, filepath.Join(repo, "pkg", "b", "b.go"), "package b\n\nfunc Val() int { return 42 }\n")
	writeFile(t, filepath.Join(repo, "pkg", "b", "b_test.go"), "package b\n\nimport \"testing\"\n\nfunc TestVal(t *testing.T) {\n\tif Val() != 42 {\n\t\tt.Fatal(\"bad\")\n\t}\n}\n")
	writeFile(t, filepath.Join(repo, "cmd", "fyr", "main.go"), "package main\n\nimport \"example.com/testmod/pkg/b\"\n\nfunc ReadVal() int {\n\treturn b.Val()\n}\n\nfunc main() {}\n")
	writeFile(t, filepath.Join(repo, "cmd", "fyr", "main_test.go"), "package main\n\nimport \"testing\"\n\nfunc TestReadVal(t *testing.T) {\n\tif ReadVal() != 42 {\n\t\tt.Fatalf(\"got %d, want 42\", ReadVal())\n\t}\n}\n")
	runGit(t, repo, "add", ".")
	runGit(t, repo, "commit", "-m", "seed pkg/b and cmd/fyr")
	baseHead := runGit(t, repo, "rev-parse", "HEAD")

	makeWaveBranch(t, repo, "work/s0-good", map[string]string{
		"pkg/a/a.go": "package a\n\nfunc A() int { return 1 }\n",
	}, "slice 0 good")
	makeWaveBranch(t, repo, "work/s1-bad", map[string]string{
		"pkg/b/b.go":      "package b\n\nfunc Val() int { return 99 }\n",
		"pkg/b/b_test.go": "package b\n\nimport \"testing\"\n\nfunc TestVal(t *testing.T) {\n\tif Val() != 99 {\n\t\tt.Fatal(\"bad\")\n\t}\n}\n",
	}, "slice 1 breaks cmd/fyr")
	makeWaveBranch(t, repo, "work/s2-good", map[string]string{
		"pkg/c/c.go": "package c\n\nfunc C() int { return 3 }\n",
	}, "slice 2 good")

	rep, err := LandWave(ctx, LandWaveOptions{
		Dir:  repo,
		Home: home,
		Entries: []WaveEntry{
			{Branch: "work/s0-good", Lease: []string{"pkg/a/"}},
			{Branch: "work/s1-bad", Lease: []string{"pkg/b/"}},
			{Branch: "work/s2-good", Lease: []string{"pkg/c/"}},
		},
	})
	if !errors.Is(err, ErrFailed) {
		t.Fatalf("expected ErrFailed on final verify failure, got %v", err)
	}
	if rep.OK || rep.FinalVerify == nil || rep.FinalVerify.OK {
		t.Fatalf("unexpected report: %+v", rep)
	}
	if rep.BisectedBranch != "work/s1-bad" {
		t.Fatalf("BisectedBranch = %q, want %q (report=%+v)", rep.BisectedBranch, "work/s1-bad", rep)
	}
	if got := runGit(t, repo, "rev-parse", "HEAD"); got != baseHead {
		t.Fatalf("main HEAD moved on final verify failure: got %q want %q", got, baseHead)
	}
	for _, br := range []string{"work/s0-good", "work/s1-bad", "work/s2-good"} {
		if !branchExists(repo, br) {
			t.Fatalf("branch %s must be preserved on final verify failure", br)
		}
	}
}

func TestLandWaveMidRunMainMutationRefused(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := initWaveNonGoRepo(t)
	home := t.TempDir()

	// Script mutates the main checkout while final Verify runs inside land-wt.
	mutateScript := "#!/bin/sh\necho stray > '" + repo + "/stray.txt'\n"
	writeFile(t, filepath.Join(repo, "mutate.sh"), mutateScript)
	runGit(t, repo, "add", "mutate.sh")
	runGit(t, repo, "commit", "-m", "add mutate script")
	baseHead := runGit(t, repo, "rev-parse", "HEAD")

	makeWaveBranch(t, repo, "work/m1", map[string]string{"m1.txt": "1\n"}, "add m1")
	makeWaveBranch(t, repo, "work/m2", map[string]string{"m2.txt": "2\n"}, "add m2")

	rep, err := LandWave(ctx, LandWaveOptions{
		Dir:     repo,
		Home:    home,
		TestCmd: "sh mutate.sh",
		Entries: []WaveEntry{
			{Branch: "work/m1", Lease: []string{"m1.txt"}},
			{Branch: "work/m2", Lease: []string{"m2.txt"}},
		},
	})
	if !errors.Is(err, ErrRefused) {
		t.Fatalf("expected ErrRefused on mid-run main mutation, got %v (report=%+v)", err, rep)
	}
	if rep.OK {
		t.Fatalf("report must not be OK on mutation refusal: %+v", rep)
	}
	if got := runGit(t, repo, "rev-parse", "HEAD"); got != baseHead {
		t.Fatalf("main HEAD moved despite mid-run mutation: got %q want %q", got, baseHead)
	}
	for _, br := range []string{"work/m1", "work/m2"} {
		if !branchExists(repo, br) {
			t.Fatalf("branch %s must be preserved on mutation refusal", br)
		}
	}
}

func TestLoadWaveManifestSecurityAndSymlinkRoot(t *testing.T) {
	t.Parallel()

	t.Run("refuses empty or omitted lease in multi-slice manifest", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		for _, tc := range []struct {
			name string
			raw  string
		}{
			{"omitted lease", `[{"branch":"work/a"},{"branch":"work/b"}]`},
			{"empty lease array", `[{"branch":"work/a","lease":["a.go"]},{"branch":"work/b","lease":[]}]`},
			{"blank lease entry", `[{"branch":"work/a","lease":["a.go"]},{"branch":"work/b","lease":[""]}]`},
		} {
			writeFile(t, filepath.Join(root, "wave.json"), tc.raw)
			if _, err := loadWaveManifest(root, "wave.json"); !errors.Is(err, ErrRefused) {
				t.Fatalf("%s: got %v, want ErrRefused", tc.name, err)
			}
		}
	})

	t.Run("refuses oversized segment and pattern DoS manifests", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		deepGlob := strings.Repeat("a/", maxWavePatternSegments) + "x.go"
		for _, tc := range []struct {
			name, pat string
		}{
			{"deep literal segments", deepGlob},
			{"raw uncollapsed double-star segments", strings.Repeat("**/", maxWavePatternSegments) + "z.go"},
		} {
			raw, _ := json.Marshal([]WaveEntry{
				{Branch: "work/a", Lease: []string{tc.pat}},
				{Branch: "work/b", Lease: []string{"b.go"}},
			})
			writeFile(t, filepath.Join(root, "deep.json"), string(raw))
			if _, err := loadWaveManifest(root, "deep.json"); !errors.Is(err, ErrRefused) {
				t.Fatalf("%s: got %v, want ErrRefused", tc.name, err)
			}
		}
		// Repeated ** segments collapse cleanly and still detect overlap without blowing up.
		if !waveLeasePatternsOverlap("a/**/**/**/**/x.go", "a/**/x.go") {
			t.Fatal("collapsed ** patterns must overlap")
		}
	})

	t.Run("accepts canonical or symlinked root with symlinked or canonical manifest while refusing in-repo loop", func(t *testing.T) {
		t.Parallel()
		base := t.TempDir()
		realRoot := filepath.Join(base, "real-repo")
		symRoot := filepath.Join(base, "sym-repo")
		manifest := filepath.Join(realRoot, ".agents", "scratch", "wave.json")
		writeFile(t, manifest, `[{"branch":"work/a","lease":["a.go"]}]`)
		if err := os.Symlink(realRoot, symRoot); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(realRoot, filepath.Join(realRoot, "loop")); err != nil {
			t.Fatal(err)
		}
		canonRoot, err := filepath.EvalSymlinks(realRoot)
		if err != nil {
			t.Fatal(err)
		}
		canonManifest, err := filepath.EvalSymlinks(manifest)
		if err != nil {
			t.Fatal(err)
		}
		entries, err := loadWaveManifest(symRoot, canonManifest)
		if err != nil || len(entries) != 1 || entries[0].Branch != "work/a" {
			t.Fatalf("loadWaveManifest(symlinkRoot, canonAbs) = (%+v, %v), want 1 entry", entries, err)
		}
		symManifest := filepath.Join(symRoot, ".agents", "scratch", "wave.json")
		entries, err = loadWaveManifest(canonRoot, symManifest)
		if err != nil || len(entries) != 1 || entries[0].Branch != "work/a" {
			t.Fatalf("loadWaveManifest(canonRoot, symlinkAbs) = (%+v, %v), want 1 entry", entries, err)
		}
		loopManifest := filepath.Join(symRoot, "loop", ".agents", "scratch", "wave.json")
		if _, err := loadWaveManifest(canonRoot, loopManifest); !errors.Is(err, ErrRefused) {
			t.Fatalf("in-repo loop symlink via symlinked root: got %v, want ErrRefused", err)
		}
	})
}

func TestLandWaveBranchOnlyIgnoresShadowDir(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := initWaveNonGoRepo(t)
	home := t.TempDir()
	makeWaveBranch(t, repo, "slice-real", map[string]string{"real.txt": "ok\n"}, "add real")
	// Direct BranchOnly Gate call refuses non-branch revision syntax (defense in depth).
	if _, err := Gate(ctx, GateOptions{Dir: repo, Home: home, Target: "main~0", BranchOnly: true}); !errors.Is(err, ErrRefused) {
		t.Fatalf("Gate(BranchOnly, main~0) = %v, want ErrRefused", err)
	}
	// Create a nested decoy directory with the same name as the branch containing a .git marker.
	writeFile(t, filepath.Join(repo, "slice-real", ".git"), "gitdir: /nonexistent\n")
	if err := os.WriteFile(filepath.Join(repo, ".gitignore"), []byte("slice-real/\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, repo, "add", ".gitignore")
	runGit(t, repo, "commit", "-m", "ignore decoy dir")

	rep, err := LandWave(ctx, LandWaveOptions{
		Dir:     repo,
		Home:    home,
		TestCmd: "true",
		Entries: []WaveEntry{{Branch: "slice-real", Lease: []string{"real.txt"}}},
	})
	if err != nil || !rep.OK {
		t.Fatalf("LandWave failed despite BranchOnly isolation: err=%v rep=%+v", err, rep)
	}
}

func TestLandForwardsAgyPathAndEnv(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := initTestGoRepo(t)
	home, realHome := t.TempDir(), t.TempDir()
	stageFakeJudgeAuth(t, realHome)
	agyPath, callsLog := writeHermeticAgyStub(t, hermeticGatePassJSON)
	env := hermeticGateEnv(realHome, hermeticWorkerModel, hermeticWorkerSession)

	makeWaveBranch(t, repo, "feat-iso-land", map[string]string{
		"iso.go": "package main\n\nfunc IsoVal() int { return 42 }\n",
	}, "add IsoVal")

	var recorded []JudgeVerdictRecord
	rep, err := Land(ctx, LandOptions{
		Dir:      repo,
		Branch:   "feat-iso-land",
		Home:     home,
		RealHome: realHome,
		AgyPath:  agyPath,
		Env:      env,
		Lease:    []string{"iso.go"},
		Judge:    "verify IsoVal",
		RecordVerdict: func(rec JudgeVerdictRecord) error {
			recorded = append(recorded, rec)
			return nil
		},
	})
	if err != nil || !rep.OK {
		t.Fatalf("Land with explicit AgyPath/Env failed: err=%v rep=%+v", err, rep)
	}
	assertHermeticCallsContain(t, callsLog, "models", "usage")
	if rep.Gate == nil || rep.Gate.JudgeModel != hermeticJudgeModel {
		t.Fatalf("JudgeModel = %+v, want %q", rep.Gate, hermeticJudgeModel)
	}
	if len(recorded) != 1 || recorded[0].WorkerModel != hermeticWorkerModel || recorded[0].WorkerSessionID != hermeticWorkerSession {
		t.Fatalf("recorded verdicts = %+v, want worker=(%q,%q)", recorded, hermeticWorkerModel, hermeticWorkerSession)
	}
}

func TestLandWaveFallbackTempWorktreeAndScratchManifest(t *testing.T) {
	t.Parallel()
	t.Run("fallback temp worktree released before finish", testLandWaveFallbackRelease)
	t.Run("isLandWorktreeStatusEntry matches fallback worktrees only", testIsLandWorktreeStatusEntryFallback)
	t.Run("unignored scratch wave manifest succeeds", testLandWaveUnignoredScratchManifest)
	t.Run("rejects unexempted scratch and non-scratch untracked files", testLandWaveRejectsUnexemptedFiles)
	t.Run("rejects symlinked scratch manifest and symlinked scratch dir", testLandWaveRejectsSymlinkScratchManifest)
}

func testLandWaveFallbackRelease(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := initWaveNonGoRepo(t)
	home := t.TempDir()
	makeWaveBranch(t, repo, "work/fb-a", map[string]string{"a.txt": "a\n"}, "add a")
	makeWaveBranch(t, repo, "work/fb-b", map[string]string{"b.txt": "b\n"}, "add b")

	lockFile, locked, err := tryLockLandWorktree(repo)
	if err != nil || !locked {
		t.Fatalf("tryLockLandWorktree = (locked=%v, err=%v), want locked", locked, err)
	}
	defer releaseLandLock(lockFile)

	// Also place a sibling fallback worktree dir entry to confirm isLandWorktreeStatusEntry exempts land-wt-<digits>.
	siblingDir := filepath.Join(repo, ".agents", "scratch", "land-wt-999999")
	writeFile(t, filepath.Join(siblingDir, "keep.txt"), "sibling\n")
	defer func() { _ = os.RemoveAll(siblingDir) }()

	manifestRel := ".agents/scratch/wave-manifest-fallback.json"
	writeFile(t, filepath.Join(repo, filepath.FromSlash(manifestRel)),
		`[{"branch":"work/fb-a","lease":["a.txt"]},{"branch":"work/fb-b","lease":["b.txt"]}]`)

	rep, err := LandWave(ctx, LandWaveOptions{Dir: repo, Home: home, WaveFile: manifestRel, TestCmd: "true"})
	if err != nil || !rep.OK {
		t.Fatalf("LandWave fallback failed: err=%v rep=%+v", err, rep)
	}
	if branchExists(repo, "work/fb-a") || branchExists(repo, "work/fb-b") {
		t.Fatalf("wave branches were not deleted after fallback land")
	}
	matches, _ := filepath.Glob(filepath.Join(repo, ".agents", "scratch", "land-wt-*"))
	for _, m := range matches {
		if m != siblingDir {
			t.Fatalf("fallback temp worktree leaked on disk: %s", m)
		}
	}
	if list := runGit(t, repo, "worktree", "list", "--porcelain"); strings.Contains(list, "land-wt-") {
		t.Fatalf("fallback temp worktree still registered in git worktree list:\n%s", list)
	}
}

func testIsLandWorktreeStatusEntryFallback(t *testing.T) {
	t.Parallel()
	for _, allow := range []string{
		"?? .agents/scratch/land-wt.lock",
		"?? .agents/scratch/land-wt/",
		"?? .agents/scratch/land-wt/a.go",
		"?? .agents/scratch/land-wt-123456/",
		"?? .agents/scratch/land-wt-123456/sub/a.go",
	} {
		if !isLandWorktreeStatusEntry(allow) {
			t.Errorf("isLandWorktreeStatusEntry(%q) = false, want true", allow)
		}
	}
	for _, deny := range []string{
		"?? .agents/scratch/land-wt-/",
		"?? .agents/scratch/land-wt-notes.txt",
		"?? .agents/scratch/other.txt",
		" M .agents/scratch/land-wt-123456/a.go",
	} {
		if isLandWorktreeStatusEntry(deny) {
			t.Errorf("isLandWorktreeStatusEntry(%q) = true, want false", deny)
		}
	}
}

func testLandWaveUnignoredScratchManifest(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, useAbs := range []bool{false, true} {
		repo := initWaveNonGoRepo(t)
		home := t.TempDir()
		makeWaveBranch(t, repo, "work/wm-a", map[string]string{"a.txt": "a\n"}, "add a")
		makeWaveBranch(t, repo, "work/wm-b", map[string]string{"b.txt": "b\n"}, "add b")
		manifestRel := ".agents/scratch/wave-manifest-123.json"
		manifestAbs := filepath.Join(repo, filepath.FromSlash(manifestRel))
		writeFile(t, manifestAbs, `[{"branch":"work/wm-a","lease":["a.txt"]},{"branch":"work/wm-b","lease":["b.txt"]}]`)
		wavePath := manifestRel
		if useAbs {
			wavePath = manifestAbs
		}
		rep, err := LandWave(ctx, LandWaveOptions{Dir: repo, Home: home, WaveFile: wavePath, TestCmd: "true"})
		if err != nil || !rep.OK {
			t.Fatalf("useAbs=%v LandWave unignored scratch manifest failed: err=%v rep=%+v", useAbs, err, rep)
		}
	}
}

func testLandWaveRejectsUnexemptedFiles(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	// Case 1: unrelated unignored scratch file alongside valid wave manifest must be refused.
	repo1 := initWaveNonGoRepo(t)
	makeWaveBranch(t, repo1, "work/u1", map[string]string{"a.txt": "a\n"}, "add a")
	manifest1 := ".agents/scratch/wave-manifest-ok.json"
	writeFile(t, filepath.Join(repo1, filepath.FromSlash(manifest1)), `[{"branch":"work/u1","lease":["a.txt"]}]`)
	writeFile(t, filepath.Join(repo1, ".agents", "scratch", "stray-untracked.json"), "stray\n")
	if _, err := LandWave(ctx, LandWaveOptions{Dir: repo1, Home: t.TempDir(), WaveFile: manifest1, TestCmd: "true"}); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "dirty") {
		t.Fatalf("unrelated scratch file: got %v, want dirty ErrRefused", err)
	}

	// Case 2: untracked manifest outside .agents/scratch/ is NOT exempted from dirty check.
	repo2 := initWaveNonGoRepo(t)
	makeWaveBranch(t, repo2, "work/u2", map[string]string{"a.txt": "a\n"}, "add a")
	writeFile(t, filepath.Join(repo2, "wave-outside.json"), `[{"branch":"work/u2","lease":["a.txt"]}]`)
	if _, err := LandWave(ctx, LandWaveOptions{Dir: repo2, Home: t.TempDir(), WaveFile: "wave-outside.json", TestCmd: "true"}); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "dirty") {
		t.Fatalf("untracked non-scratch manifest: got %v, want dirty ErrRefused", err)
	}
}

func testLandWaveRejectsSymlinkScratchManifest(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	// Case 1: symlinked manifest inside .agents/scratch/.
	repo1 := initWaveNonGoRepo(t)
	makeWaveBranch(t, repo1, "work/s1", map[string]string{"a.txt": "a\n"}, "add a")
	realFile := filepath.Join(t.TempDir(), "outside.json")
	writeFile(t, realFile, `[{"branch":"work/s1","lease":["a.txt"]}]`)
	scratchDir1 := filepath.Join(repo1, ".agents", "scratch")
	if err := os.MkdirAll(scratchDir1, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realFile, filepath.Join(scratchDir1, "wave-link.json")); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	if _, err := LandWave(ctx, LandWaveOptions{Dir: repo1, Home: t.TempDir(), WaveFile: ".agents/scratch/wave-link.json", TestCmd: "true"}); !errors.Is(err, ErrRefused) {
		t.Fatalf("symlinked scratch manifest: got %v, want ErrRefused", err)
	}
	if _, err := waveAllowedScratchPath(repo1, ".agents/scratch/wave-link.json"); !errors.Is(err, ErrRefused) {
		t.Fatalf("waveAllowedScratchPath(symlink file): got %v, want ErrRefused", err)
	}

	// Case 2: symlinked .agents/scratch directory.
	repo2 := initWaveNonGoRepo(t)
	makeWaveBranch(t, repo2, "work/s2", map[string]string{"a.txt": "a\n"}, "add a")
	extScratch := t.TempDir()
	writeFile(t, filepath.Join(extScratch, "wave.json"), `[{"branch":"work/s2","lease":["a.txt"]}]`)
	if err := os.MkdirAll(filepath.Join(repo2, ".agents"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(extScratch, filepath.Join(repo2, ".agents", "scratch")); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	if _, err := LandWave(ctx, LandWaveOptions{Dir: repo2, Home: t.TempDir(), WaveFile: ".agents/scratch/wave.json", TestCmd: "true"}); !errors.Is(err, ErrRefused) {
		t.Fatalf("symlinked scratch dir: got %v, want ErrRefused", err)
	}
	if _, err := waveAllowedScratchPath(repo2, ".agents/scratch/wave.json"); !errors.Is(err, ErrRefused) {
		t.Fatalf("waveAllowedScratchPath(symlink scratch dir): got %v, want ErrRefused", err)
	}

	// Case 3: non-regular dir inside scratch & outside-scratch path returns "".
	repo3 := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo3, ".agents", "scratch", "as-dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := waveAllowedScratchPath(repo3, ".agents/scratch/as-dir"); !errors.Is(err, ErrRefused) {
		t.Fatalf("waveAllowedScratchPath(dir): got %v, want ErrRefused", err)
	}
	writeFile(t, filepath.Join(repo3, "outside.json"), `[]`)
	if rel, err := waveAllowedScratchPath(repo3, "outside.json"); err != nil || rel != "" {
		t.Fatalf("waveAllowedScratchPath(outside) = (%q, %v), want (\"\", nil)", rel, err)
	}
	writeFile(t, filepath.Join(repo3, ".agents", "scratch", "ok.json"), `[]`)
	if rel, err := waveAllowedScratchPath(repo3, "./.agents/scratch//ok.json"); err != nil || rel != ".agents/scratch/ok.json" {
		t.Fatalf("waveAllowedScratchPath(ok) = (%q, %v), want (\".agents/scratch/ok.json\", nil)", rel, err)
	}
}
