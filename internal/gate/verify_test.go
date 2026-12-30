package gate

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/search"
)

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s failed: %v\n%s", strings.Join(args, " "), err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func initTestGoRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	runGit(t, dir, "init", "-b", "main")
	runGit(t, dir, "config", "user.name", "Test Operator")
	runGit(t, dir, "config", "user.email", "test@example.com")

	writeFile(t, filepath.Join(dir, "go.mod"), "module example.com/testmod\n\ngo 1.24\n")
	writeFile(t, filepath.Join(dir, "main.go"), "package main\n\nfunc Add(a, b int) int { return a + b }\n\nfunc main() {}\n")
	writeFile(t, filepath.Join(dir, "main_test.go"), `package main

import "testing"

func TestAdd(t *testing.T) {
	if Add(1, 2) != 3 {
		t.Fatal("bad sum")
	}
}
`)
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-m", "initial commit")
	return dir
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func fixedNow() time.Time {
	return time.Date(2026, 11, 15, 16, 0, 0, 0, time.UTC)
}

func TestVerifyHappyAndMustFail(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("happy", func(t *testing.T) {
		t.Parallel()
		repo := initTestGoRepo(t)
		stampFile := filepath.Join(repo, filepath.FromSlash(StampRelPath))
		rep, err := Verify(ctx, VerifyOptions{Dir: repo, Home: t.TempDir(), Now: fixedNow})
		if err != nil {
			t.Fatalf("Verify happy failed: %v", err)
		}
		if !rep.OK || rep.TreeSHA256 == "" || rep.StampPath != stampFile {
			t.Fatalf("unexpected report: %+v", rep)
		}
		info, err := os.Lstat(stampFile)
		if err != nil {
			t.Fatalf("stat stamp: %v", err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("stamp mode = %o, want 0600", info.Mode().Perm())
		}
		st, err := ReadStamp(repo)
		if err != nil || !st.OK || st.TreeSHA256 != rep.TreeSHA256 {
			t.Fatalf("ReadStamp mismatch: st=%+v err=%v", st, err)
		}
	})

	t.Run("must-fail gofmt clears stale stamp", func(t *testing.T) {
		t.Parallel()
		repo := initTestGoRepo(t)
		stampFile := filepath.Join(repo, filepath.FromSlash(StampRelPath))
		if _, err := WriteStamp(repo, Stamp{TreeSHA256: "stale", GitTreeSHA256: "stale", OK: true}); err != nil {
			t.Fatalf("seed stale stamp: %v", err)
		}
		writeFile(t, filepath.Join(repo, "badfmt.go"), "package main\nfunc   badFmt(   )  {}\n")

		_, err := Verify(ctx, VerifyOptions{Dir: repo, Home: t.TempDir(), Now: fixedNow})
		if !errors.Is(err, ErrFailed) {
			t.Fatalf("expected ErrFailed for gofmt, got %v", err)
		}
		if _, statErr := os.Lstat(stampFile); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("stale stamp should be removed on failure, stat=%v", statErr)
		}
	})

	t.Run("must-fail go vet", func(t *testing.T) {
		t.Parallel()
		repo := initTestGoRepo(t)
		writeFile(t, filepath.Join(repo, "badvet.go"), "package main\n\nimport \"fmt\"\n\nfunc badVet() string {\n\treturn fmt.Sprintf(\"%d\", \"str\")\n}\n")

		_, err := Verify(ctx, VerifyOptions{Dir: repo, Home: t.TempDir(), Now: fixedNow})
		if !errors.Is(err, ErrFailed) {
			t.Fatalf("expected ErrFailed for go vet, got %v", err)
		}
	})

	t.Run("must-fail go test", func(t *testing.T) {
		t.Parallel()
		repo := initTestGoRepo(t)
		writeFile(t, filepath.Join(repo, "fail_test.go"), "package main\n\nimport \"testing\"\n\nfunc TestBoom(t *testing.T) { t.Fatal(\"boom\") }\n")

		_, err := Verify(ctx, VerifyOptions{Dir: repo, Home: t.TempDir(), Now: fixedNow})
		if !errors.Is(err, ErrFailed) {
			t.Fatalf("expected ErrFailed for go test, got %v", err)
		}
	})

	t.Run("must-fail fyr check", func(t *testing.T) {
		t.Parallel()
		repo := initTestGoRepo(t)
		readme := filepath.Join(repo, "README.md")
		writeFile(t, readme, "See `main.go:99`\n")
		runGit(t, repo, "add", "README.md")

		_, err := Verify(ctx, VerifyOptions{Dir: repo, Home: t.TempDir(), Now: fixedNow})
		if !errors.Is(err, ErrFailed) {
			t.Fatalf("expected ErrFailed for fyr check, got %v", err)
		}
	})

	t.Run("must-fail mid-verify modification", func(t *testing.T) {
		t.Parallel()
		repo := initTestGoRepo(t)
		stampFile := filepath.Join(repo, filepath.FromSlash(StampRelPath))
		if _, err := WriteStamp(repo, Stamp{TreeSHA256: "stale", GitTreeSHA256: "stale", OK: true}); err != nil {
			t.Fatalf("seed stale stamp: %v", err)
		}
		writeFile(t, filepath.Join(repo, "mutate_mid_verify_test.go"), `package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestTouchMidVerify(t *testing.T) {
	if err := os.WriteFile(filepath.Join(".", "touched_mid_verify.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}
`)

		_, err := Verify(ctx, VerifyOptions{Dir: repo, Home: t.TempDir(), Now: fixedNow})
		if !errors.Is(err, ErrRefused) {
			t.Fatalf("expected ErrRefused for mid-verify tree mutation, got %v", err)
		}
		if _, statErr := os.Lstat(stampFile); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("stamp must not persist after mid-verify change, stat=%v", statErr)
		}
	})

	t.Run("must-fail symlink stamp", func(t *testing.T) {
		t.Parallel()
		repo := initTestGoRepo(t)
		stampFile := filepath.Join(repo, filepath.FromSlash(StampRelPath))
		outside := filepath.Join(t.TempDir(), "outside.txt")
		writeFile(t, outside, "keep")
		_ = os.Remove(stampFile)
		_ = os.MkdirAll(filepath.Dir(stampFile), 0o755)
		if err := os.Symlink(outside, stampFile); err != nil {
			t.Skipf("symlink unsupported: %v", err)
		}

		_, err := Verify(ctx, VerifyOptions{Dir: repo, Home: t.TempDir(), Now: fixedNow})
		if !errors.Is(err, ErrRefused) {
			t.Fatalf("expected ErrRefused for symlinked stamp, got %v", err)
		}
		got, _ := os.ReadFile(outside)
		if string(got) != "keep" {
			t.Fatalf("symlink target was modified: %q", string(got))
		}
	})
}

func TestGofmtBatchesLargeSlices(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	files := []string{"a.go", "b.go", "c.go", "d.go", "z.go"}
	for _, f := range files[:4] {
		writeFile(t, filepath.Join(dir, f), "package main\n")
	}
	writeFile(t, filepath.Join(dir, "z.go"), "package main\nfunc   bad(  ) {}\n")

	unfmt, _, err := runGofmtBatches(context.Background(), dir, files, 2)
	if err != nil {
		t.Fatalf("runGofmtBatches err=%v", err)
	}
	if len(unfmt) != 1 || unfmt[0] != "z.go" {
		t.Fatalf("got %v, want [z.go]", unfmt)
	}
}

func TestVerifyPropagatesRemoveStaleStampError(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	stampRel := filepath.FromSlash(StampRelPath)

	t.Run("joins removeStaleStamp error on runVerifySteps failure", func(t *testing.T) {
		t.Parallel()
		repo := initTestGoRepo(t)
		writeFile(t, filepath.Join(repo, "corrupt_stamp_test.go"), `package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCorruptStampAndFail(t *testing.T) {
	p := filepath.FromSlash(`+"`"+StampRelPath+"`"+`)
	_ = os.RemoveAll(p)
	if err := os.MkdirAll(p, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Fatal("boom")
}
`)
		_, err := Verify(ctx, VerifyOptions{Dir: repo, Home: t.TempDir(), Now: fixedNow})
		if !errors.Is(err, ErrFailed) || !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "remove stale stamp") {
			t.Fatalf("expected joined ErrFailed + ErrRefused + remove stale stamp, got %v", err)
		}
		_ = os.RemoveAll(filepath.Join(repo, stampRel))
	})

	t.Run("joins removeStaleStamp error on mid-verify tree mutation", func(t *testing.T) {
		t.Parallel()
		repo := initTestGoRepo(t)
		writeFile(t, filepath.Join(repo, "corrupt_stamp_mutate_test.go"), `package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCorruptStampAndMutate(t *testing.T) {
	p := filepath.FromSlash(`+"`"+StampRelPath+"`"+`)
	_ = os.RemoveAll(p)
	if err := os.MkdirAll(p, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("extra_mid_verify.go", []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}
`)
		_, err := Verify(ctx, VerifyOptions{Dir: repo, Home: t.TempDir(), Now: fixedNow})
		if !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "tree changed during verify") || !strings.Contains(err.Error(), "remove stale stamp") {
			t.Fatalf("expected joined ErrRefused + tree changed + remove stale stamp, got %v", err)
		}
		_ = os.RemoveAll(filepath.Join(repo, stampRel))
	})
}

func initTestNonGoRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	runGit(t, dir, "init", "-b", "main")
	runGit(t, dir, "config", "user.name", "Test Operator")
	runGit(t, dir, "config", "user.email", "test@example.com")
	writeFile(t, filepath.Join(dir, "index.ts"), "export const v = 1;\n")
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-m", "init ts")
	return dir
}

func TestVerifyGoWorkSafeTestCmdAndNonGoDigest(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("go.work multi-module verify passes and rejects traversal/symlink", func(t *testing.T) {
		t.Parallel()
		repo := t.TempDir()
		home := t.TempDir()
		runGit(t, repo, "init", "-b", "main")
		runGit(t, repo, "config", "user.name", "Test Operator")
		runGit(t, repo, "config", "user.email", "test@example.com")
		writeFile(t, filepath.Join(repo, "go.work"), "go 1.24\n\nuse (\n\t./moda // first\n\t\"./modb\"\n)\n")
		writeFile(t, filepath.Join(repo, "moda", "go.mod"), "module example.com/moda\n\ngo 1.24\n")
		writeFile(t, filepath.Join(repo, "moda", "a.go"), "package moda\n\nfunc A() int { return 1 }\n")
		writeFile(t, filepath.Join(repo, "moda", "a_test.go"), "package moda\n\nimport \"testing\"\n\nfunc TestA(t *testing.T) {\n\tif A() != 1 {\n\t\tt.Fatal()\n\t}\n}\n")
		writeFile(t, filepath.Join(repo, "modb", "go.mod"), "module example.com/modb\n\ngo 1.24\n")
		writeFile(t, filepath.Join(repo, "modb", "b.go"), "package modb\n\nfunc B() int { return 2 }\n")
		writeFile(t, filepath.Join(repo, "modb", "b_test.go"), "package modb\n\nimport \"testing\"\n\nfunc TestB(t *testing.T) {\n\tif B() != 2 {\n\t\tt.Fatal()\n\t}\n}\n")
		runGit(t, repo, "add", ".")
		runGit(t, repo, "commit", "-m", "init go.work")

		rep, err := Verify(ctx, VerifyOptions{Dir: repo, Home: home, Now: fixedNow})
		if err != nil || !rep.OK || rep.GitTreeSHA256 == "" {
			t.Fatalf("go.work Verify failed: err=%v rep=%+v", err, rep)
		}
		var names []string
		for _, s := range rep.Steps {
			names = append(names, s.Name)
		}
		joined := strings.Join(names, ",")
		for _, want := range []string{"gofmt", "go-vet:moda", "go-test:moda", "go-vet:modb", "go-test:modb", "fyr-check"} {
			if !strings.Contains(joined, want) {
				t.Errorf("go.work steps %q missing %q", joined, want)
			}
		}

		// Traversal and symlinked use dirs refuse fail-closed.
		writeFile(t, filepath.Join(repo, "go.work"), "go 1.24\n\nuse ../outside\n")
		if _, err := Verify(ctx, VerifyOptions{Dir: repo, Home: home, Now: fixedNow}); !errors.Is(err, ErrRefused) {
			t.Fatalf("go.work traversal err = %v, want ErrRefused", err)
		}
		outside := t.TempDir()
		writeFile(t, filepath.Join(outside, "go.mod"), "module example.com/out\n\ngo 1.24\n")
		symDir := filepath.Join(repo, "modsym")
		if err := os.Symlink(outside, symDir); err == nil {
			writeFile(t, filepath.Join(repo, "go.work"), "go 1.24\n\nuse ./modsym\n")
			if _, err := Verify(ctx, VerifyOptions{Dir: repo, Home: home, Now: fixedNow}); !errors.Is(err, ErrRefused) {
				t.Fatalf("go.work symlink dir err = %v, want ErrRefused", err)
			}
		}
	})

	t.Run("safe --test argv parser rejects metacharacters, empty tokens, and unterminated quotes", func(t *testing.T) {
		t.Parallel()
		for _, bad := range []string{
			"   ",
			"echo ok; rm -rf /",
			"echo ok | cat",
			"echo ok && true",
			"echo $(id)",
			"echo `id`",
			"echo hi > out.txt",
			"echo hi < in.txt",
			"echo a\necho b",
			`echo ""`,
			`echo "unterminated`,
			`echo trailing\`,
		} {
			if _, err := parseOptionalTestArgv(bad); !errors.Is(err, ErrRefused) {
				t.Errorf("parseOptionalTestArgv(%q) err = %v, want ErrRefused", bad, err)
			}
		}
		argv, err := parseOptionalTestArgv(`go test -run "Test A" './pkg'`)
		if err != nil || len(argv) != 5 || argv[3] != "Test A" || argv[4] != "./pkg" {
			t.Fatalf("parseOptionalTestArgv valid = (%v, %v)", argv, err)
		}
	})

	t.Run("non-Go repo verifies with --test, skips .agents/scratch, and detects stale edits", func(t *testing.T) {
		t.Parallel()
		repo := initTestNonGoRepo(t)
		rep, err := Verify(ctx, VerifyOptions{Dir: repo, Home: t.TempDir(), TestCmd: "go version", Now: fixedNow})
		if err != nil || !rep.OK || rep.TreeSHA256 == "" || rep.TreeSHA256 != rep.GitTreeSHA256 {
			t.Fatalf("non-Go Verify failed: err=%v rep=%+v", err, rep)
		}
		st, err := ReadStamp(repo)
		if err != nil || !st.OK || st.GitTreeSHA256 != rep.GitTreeSHA256 || st.TreeSHA256 != rep.TreeSHA256 {
			t.Fatalf("non-Go ReadStamp mismatch: st=%+v err=%v", st, err)
		}
		// Writing into .agents/scratch/ must NOT invalidate freshness.
		writeFile(t, filepath.Join(repo, ".agents", "scratch", "note.txt"), "scratch\n")
		if fresh, err := isStampFresh(ctx, repo, st); err != nil || !fresh {
			t.Fatalf("scratch write invalidated non-Go stamp: fresh=%v err=%v", fresh, err)
		}
		// Editing tracked non-Go file or adding untracked non-Go file invalidates freshness.
		writeFile(t, filepath.Join(repo, "index.ts"), "export const v = 2;\n")
		if fresh, err := isStampFresh(ctx, repo, st); err != nil || fresh {
			t.Fatalf("tracked edit failed to invalidate non-Go stamp: fresh=%v err=%v", fresh, err)
		}
		writeFile(t, filepath.Join(repo, "index.ts"), "export const v = 1;\n")
		writeFile(t, filepath.Join(repo, "extra.ts"), "export const x = 9;\n")
		if fresh, err := isStampFresh(ctx, repo, st); err != nil || fresh {
			t.Fatalf("untracked file failed to invalidate non-Go stamp: fresh=%v err=%v", fresh, err)
		}
		// Legacy or omitted-GitTreeSHA256 stamp on a non-Go repo must fail closed (not fall back to empty Go hash).
		curGo, err := search.ComputeGoTreeState(repo)
		if err != nil {
			t.Fatalf("ComputeGoTreeState: %v", err)
		}
		legacyNonGo := Stamp{OK: true, TreeSHA256: curGo.TreeSHA256, GitTreeSHA256: ""}
		if fresh, err := isStampFresh(ctx, repo, legacyNonGo); err != nil || fresh {
			t.Fatalf("non-Go stamp missing GitTreeSHA256 = (fresh=%v, err=%v), want (false, nil)", fresh, err)
		}
	})
}

func TestVerifyInFlightLock(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	const lockRel = ".agents/scratch/verify.lock"

	t.Run("writes 0600 lock during verify and cleans up on pass", func(t *testing.T) {
		t.Parallel()
		repo := initTestGoRepo(t)
		writeFile(t, filepath.Join(repo, "lock_inspect_test.go"), `package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestInspectVerifyLock(t *testing.T) {
	lockPath := filepath.FromSlash(".agents/scratch/verify.lock")
	info, err := os.Lstat(lockPath)
	if err != nil {
		t.Fatalf("expected verify.lock during verify: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("verify.lock mode = %o, want 0600", info.Mode().Perm())
	}
	data, err := os.ReadFile(lockPath)
	if err != nil {
		t.Fatalf("read verify.lock: %v", err)
	}
	if err := os.WriteFile(filepath.FromSlash(".agents/scratch/observed-lock.json"), data, 0o600); err != nil {
		t.Fatalf("record observed lock: %v", err)
	}
}
`)
		rep, err := Verify(ctx, VerifyOptions{Dir: repo, Home: t.TempDir(), Now: fixedNow})
		if err != nil {
			t.Fatalf("Verify failed: %v", err)
		}
		lockPath := filepath.Join(repo, filepath.FromSlash(lockRel))
		if _, statErr := os.Lstat(lockPath); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("verify.lock still exists after Verify pass: %v", statErr)
		}
		raw, err := os.ReadFile(filepath.Join(repo, ".agents", "scratch", "observed-lock.json"))
		if err != nil {
			t.Fatalf("read observed lock: %v", err)
		}
		var got struct {
			PID        int    `json:"pid"`
			TreeSHA256 string `json:"treeSha256"`
			StartedAt  string `json:"startedAt"`
		}
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatalf("unmarshal observed lock %q: %v", string(raw), err)
		}
		if got.PID != os.Getpid() {
			t.Fatalf("lock pid = %d, want %d", got.PID, os.Getpid())
		}
		if got.TreeSHA256 != rep.TreeSHA256 {
			t.Fatalf("lock treeSha256 = %q, want %q", got.TreeSHA256, rep.TreeSHA256)
		}
		if got.StartedAt != fixedNow().UTC().Format(time.RFC3339) {
			t.Fatalf("lock startedAt = %q, want %q", got.StartedAt, fixedNow().UTC().Format(time.RFC3339))
		}
	})

	t.Run("cleans up lock on verify failure", func(t *testing.T) {
		t.Parallel()
		repo := initTestGoRepo(t)
		writeFile(t, filepath.Join(repo, "lock_fail_test.go"), `package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFailAfterSeeingLock(t *testing.T) {
	if _, err := os.Lstat(filepath.FromSlash(".agents/scratch/verify.lock")); err != nil {
		t.Fatalf("missing verify.lock before failure: %v", err)
	}
	t.Fatal("intentional failure")
}
`)
		_, err := Verify(ctx, VerifyOptions{Dir: repo, Home: t.TempDir(), Now: fixedNow})
		if !errors.Is(err, ErrFailed) {
			t.Fatalf("expected ErrFailed, got %v", err)
		}
		lockPath := filepath.Join(repo, filepath.FromSlash(lockRel))
		if _, statErr := os.Lstat(lockPath); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("verify.lock still exists after Verify failure: %v", statErr)
		}
	})

	t.Run("must-fail symlinked verify.lock", func(t *testing.T) {
		t.Parallel()
		repo := initTestGoRepo(t)
		outside := filepath.Join(t.TempDir(), "outside-lock.txt")
		writeFile(t, outside, "keep")
		lockPath := filepath.Join(repo, filepath.FromSlash(lockRel))
		if err := os.MkdirAll(filepath.Dir(lockPath), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, lockPath); err != nil {
			t.Skipf("symlink unsupported: %v", err)
		}
		_, err := Verify(ctx, VerifyOptions{Dir: repo, Home: t.TempDir(), Now: fixedNow})
		if !errors.Is(err, ErrRefused) {
			t.Fatalf("expected ErrRefused for symlinked verify.lock, got %v", err)
		}
		got, _ := os.ReadFile(outside)
		if string(got) != "keep" {
			t.Fatalf("symlink target was modified: %q", string(got))
		}
	})

	t.Run("must-fail symlinked scratch directory", func(t *testing.T) {
		t.Parallel()
		repo := initTestGoRepo(t)
		outsideDir := t.TempDir()
		agentsDir := filepath.Join(repo, ".agents")
		if err := os.MkdirAll(agentsDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outsideDir, filepath.Join(agentsDir, "scratch")); err != nil {
			t.Skipf("symlink unsupported: %v", err)
		}
		_, err := Verify(ctx, VerifyOptions{Dir: repo, Home: t.TempDir(), Now: fixedNow})
		if !errors.Is(err, ErrRefused) {
			t.Fatalf("expected ErrRefused for symlinked scratch dir, got %v", err)
		}
		if _, statErr := os.Lstat(filepath.Join(outsideDir, "verify.lock")); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("verify.lock written through symlinked scratch dir: %v", statErr)
		}
	})

	t.Run("must-fail symlinked .agents parent directory", func(t *testing.T) {
		t.Parallel()
		repo := initTestGoRepo(t)
		outsideDir := t.TempDir()
		if err := os.Symlink(outsideDir, filepath.Join(repo, ".agents")); err != nil {
			t.Skipf("symlink unsupported: %v", err)
		}
		assertRefusal := func(name string, err error) {
			t.Helper()
			if !errors.Is(err, ErrRefused) {
				t.Fatalf("%s: expected ErrRefused for symlinked .agents dir, got %v", name, err)
			}
			var ref *Refusal
			if !errors.As(err, &ref) {
				t.Fatalf("%s: expected *Refusal, got %T (%v)", name, err, err)
			}
		}
		dirRoot, err := openScratchRoot(repo)
		if dirRoot != nil {
			_ = dirRoot.Close()
		}
		assertRefusal("openScratchRoot", err)

		release, err := acquireVerifyLock(repo, "sha-symlink", fixedNow)
		if release != nil {
			release()
		}
		assertRefusal("acquireVerifyLock", err)

		_, err = Verify(ctx, VerifyOptions{Dir: repo, Home: t.TempDir(), Now: fixedNow})
		assertRefusal("Verify", err)

		if _, statErr := os.Lstat(filepath.Join(outsideDir, "scratch", "verify.lock")); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("verify.lock written through symlinked .agents dir: %v", statErr)
		}
	})

	t.Run("release skips lock replaced by newer inode", func(t *testing.T) {
		t.Parallel()
		repo := initTestGoRepo(t)
		release1, err := acquireVerifyLock(repo, "sha-one", fixedNow)
		if err != nil {
			t.Fatalf("acquireVerifyLock 1: %v", err)
		}
		release2, err := acquireVerifyLock(repo, "sha-two", fixedNow)
		if err != nil {
			t.Fatalf("acquireVerifyLock 2: %v", err)
		}
		release1()
		lockPath := filepath.Join(repo, filepath.FromSlash(lockRel))
		raw, err := os.ReadFile(lockPath)
		if err != nil {
			t.Fatalf("release1 removed newer lock: %v", err)
		}
		if !strings.Contains(string(raw), "sha-two") {
			t.Fatalf("unexpected lock contents after release1: %q", string(raw))
		}
		release2()
		if _, statErr := os.Lstat(lockPath); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("release2 did not remove owned lock: %v", statErr)
		}
	})
}

func TestRunGofmtBatchesEndOfFlagsSeparator(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := t.TempDir()
	dashFile := "-cpuprofile=pwned.go"
	pwnPath := filepath.Join(dir, "pwned.go")

	// Unformatted leading-dash file must be checked literally (not parsed as a gofmt flag).
	writeFile(t, filepath.Join(dir, dashFile), "package main\nfunc   Bad()   {}\n")
	unformatted, out, err := runGofmtBatches(ctx, dir, []string{dashFile}, gofmtBatchSize)
	if err != nil {
		t.Fatalf("runGofmtBatches(unformatted dash file) err=%v out=%q", err, out)
	}
	if _, statErr := os.Lstat(pwnPath); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("gofmt flag injection created %s (stat err=%v)", pwnPath, statErr)
	}
	if len(unformatted) != 1 || unformatted[0] != dashFile {
		t.Fatalf("unformatted = %v, want [%q]", unformatted, dashFile)
	}

	// Formatted leading-dash file must pass cleanly without creating pwned.go.
	writeFile(t, filepath.Join(dir, dashFile), "package main\n\nfunc Good() {}\n")
	unformatted, out, err = runGofmtBatches(ctx, dir, []string{dashFile}, gofmtBatchSize)
	if err != nil || len(unformatted) != 0 {
		t.Fatalf("runGofmtBatches(formatted dash file) = (%v, %q, %v), want clean", unformatted, out, err)
	}
	if _, statErr := os.Lstat(pwnPath); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("gofmt flag injection created %s on formatted pass (stat err=%v)", pwnPath, statErr)
	}
}

func installFakeGoBin(t *testing.T) string {
	t.Helper()
	binDir := t.TempDir()
	logPath := filepath.Join(t.TempDir(), "fake-go-test.log")
	script := `#!/bin/sh
if [ "$1" = "test" ]; then
  if [ "${GOMAXPROCS+set}" = "set" ]; then
    printf 'ARGS=%s\nGOMAXPROCS_SET=%s\n' "$*" "$GOMAXPROCS" >> "$FAKE_GO_TEST_LOG"
  else
    printf 'ARGS=%s\nGOMAXPROCS_UNSET\n' "$*" >> "$FAKE_GO_TEST_LOG"
  fi
fi
exit 0
`
	goBin := filepath.Join(binDir, "go")
	if err := os.WriteFile(goBin, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake go bin: %v", err)
	}
	t.Setenv("FAKE_GO_TEST_LOG", logPath)
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return logPath
}

func TestVerifyTestParallelism(t *testing.T) {
	t.Run("default CPU scaling", func(t *testing.T) {
		cases := []struct {
			cpus int
			want int
		}{
			{1, 2}, {4, 2}, {8, 2}, {12, 3}, {16, 4}, {32, 4},
		}
		for _, tc := range cases {
			got, err := resolveVerifyTestParallel(0, func(string) string { return "" }, tc.cpus)
			if err != nil || got != tc.want {
				t.Fatalf("resolveVerifyTestParallel(0, empty, %d) = (%d, %v), want (%d, nil)", tc.cpus, got, err, tc.want)
			}
		}
	})

	t.Run("precedence and valid overrides", func(t *testing.T) {
		cases := []struct {
			name string
			opt  int
			env  string
			want int
		}{
			{"opt overrides valid env", 8, "2", 8},
			{"opt overrides invalid env", 1, "abc", 1},
			{"opt max bound", 64, "65", 64},
			{"env min bound", 0, "1", 1},
			{"env mid value", 0, "8", 8},
			{"env max bound", 0, "64", 64},
		}
		for _, tc := range cases {
			got, err := resolveVerifyTestParallel(tc.opt, func(k string) string {
				if k == "FYR_VERIFY_TEST_P" {
					return tc.env
				}
				return ""
			}, 16)
			if err != nil || got != tc.want {
				t.Fatalf("%s: got (%d, %v), want (%d, nil)", tc.name, got, err, tc.want)
			}
		}
	})

	t.Run("invalid values fail closed with ErrRefused", func(t *testing.T) {
		for _, opt := range []int{-1, 65} {
			if _, err := resolveVerifyTestParallel(opt, func(string) string { return "4" }, 16); !errors.Is(err, ErrRefused) {
				t.Fatalf("opt=%d: got err=%v, want ErrRefused", opt, err)
			}
		}
		for _, raw := range []string{"0", "-1", "abc", "65"} {
			_, err := resolveVerifyTestParallel(0, func(k string) string {
				if k == "FYR_VERIFY_TEST_P" {
					return raw
				}
				return ""
			}, 16)
			if !errors.Is(err, ErrRefused) {
				t.Fatalf("env=%q: got err=%v, want ErrRefused", raw, err)
			}
		}
	})

	t.Run("Verify refuses invalid config before executing go test", func(t *testing.T) {
		ctx := context.Background()
		repo := initTestGoRepo(t)
		logPath := installFakeGoBin(t)

		for _, opt := range []int{-1, 65} {
			t.Setenv("FYR_VERIFY_TEST_P", "")
			rep, err := Verify(ctx, VerifyOptions{Dir: repo, Home: t.TempDir(), TestParallel: opt, Now: fixedNow})
			if !errors.Is(err, ErrRefused) || len(rep.Steps) != 0 {
				t.Fatalf("opt=%d: rep.Steps=%v err=%v, want ErrRefused with 0 steps", opt, rep.Steps, err)
			}
		}
		for _, raw := range []string{"0", "-1", "abc", "65"} {
			t.Setenv("FYR_VERIFY_TEST_P", raw)
			rep, err := Verify(ctx, VerifyOptions{Dir: repo, Home: t.TempDir(), Now: fixedNow})
			if !errors.Is(err, ErrRefused) || len(rep.Steps) != 0 {
				t.Fatalf("FYR_VERIFY_TEST_P=%q: rep.Steps=%v err=%v, want ErrRefused with 0 steps", raw, rep.Steps, err)
			}
		}
		if _, err := os.Lstat(logPath); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("go test was executed despite invalid parallelism (stat err=%v)", err)
		}
	})

	t.Run("Verify propagates -p and leaves GOMAXPROCS unthrottled", func(t *testing.T) {
		ctx := context.Background()
		repo := initTestGoRepo(t)

		// Option precedence over env + caller GOMAXPROCS preserved.
		logPath := installFakeGoBin(t)
		t.Setenv("FYR_VERIFY_TEST_P", "2")
		t.Setenv("GOMAXPROCS", "16")
		if _, err := Verify(ctx, VerifyOptions{Dir: repo, Home: t.TempDir(), TestParallel: 8, Now: fixedNow}); err != nil {
			t.Fatalf("Verify(TestParallel=8): %v", err)
		}
		got, err := os.ReadFile(logPath)
		if err != nil {
			t.Fatalf("read fake go log: %v", err)
		}
		wantArgs := "ARGS=test -race -p 8 -parallel " + strconv.Itoa(resolveVerifyIntraTestParallel(8, runtime.NumCPU())) + " -timeout 30m0s ./..."
		if !strings.Contains(string(got), wantArgs) || !strings.Contains(string(got), "GOMAXPROCS_SET=16") {
			t.Fatalf("unexpected fake go log:\n%s\nwant %q and GOMAXPROCS_SET=16", string(got), wantArgs)
		}

		// Env override + unset GOMAXPROCS remains unset.
		logPath = installFakeGoBin(t)
		t.Setenv("FYR_VERIFY_TEST_P", "3")
		t.Setenv("GOMAXPROCS", "")
		_ = os.Unsetenv("GOMAXPROCS")
		if _, err := Verify(ctx, VerifyOptions{Dir: repo, Home: t.TempDir(), Now: fixedNow}); err != nil {
			t.Fatalf("Verify(env=3): %v", err)
		}
		got, err = os.ReadFile(logPath)
		if err != nil {
			t.Fatalf("read fake go log: %v", err)
		}
		wantArgs = "ARGS=test -race -p 3 -parallel " + strconv.Itoa(resolveVerifyIntraTestParallel(3, runtime.NumCPU())) + " -timeout 30m0s ./..."
		if !strings.Contains(string(got), wantArgs) || !strings.Contains(string(got), "GOMAXPROCS_UNSET") {
			t.Fatalf("unexpected fake go log:\n%s\nwant %q and GOMAXPROCS_UNSET", string(got), wantArgs)
		}

		// Default scaling from runtime.NumCPU().
		logPath = installFakeGoBin(t)
		t.Setenv("FYR_VERIFY_TEST_P", "")
		if _, err := Verify(ctx, VerifyOptions{Dir: repo, Home: t.TempDir(), Now: fixedNow}); err != nil {
			t.Fatalf("Verify(default): %v", err)
		}
		got, err = os.ReadFile(logPath)
		if err != nil {
			t.Fatalf("read fake go log: %v", err)
		}
		wantDefault := max(2, min(4, runtime.NumCPU()/4))
		wantArgs = "ARGS=test -race -p " + strconv.Itoa(wantDefault) + " -parallel " + strconv.Itoa(resolveVerifyIntraTestParallel(wantDefault, runtime.NumCPU())) + " -timeout 30m0s ./..."
		if !strings.Contains(string(got), wantArgs) {
			t.Fatalf("unexpected fake go log:\n%s\nwant %q", string(got), wantArgs)
		}
	})

	t.Run("intra-package -parallel scaling prevents CPU oversubscription", func(t *testing.T) {
		cases := []struct {
			p, cpus, want int
		}{
			{0, 16, 1},
			{4, 0, 1},
			{2, 1, 1},
			{2, 4, 1},
			{2, 8, 3},
			{3, 12, 3},
			{4, 16, 3},
			{2, 16, 4},
			{8, 16, 1},
			{4, 32, 4},
		}
		for _, tc := range cases {
			if got := resolveVerifyIntraTestParallel(tc.p, tc.cpus); got != tc.want {
				t.Errorf("resolveVerifyIntraTestParallel(%d, %d) = %d, want %d", tc.p, tc.cpus, got, tc.want)
			}
		}
	})

	t.Run("Verify propagates -p in go.work workspaces", func(t *testing.T) {
		ctx := context.Background()
		repo := initTestNonGoRepo(t)
		writeFile(t, filepath.Join(repo, "go.work"), "go 1.24\n\nuse ./modA\n")
		writeFile(t, filepath.Join(repo, "modA", "go.mod"), "module example.com/moda\n\ngo 1.24\n")
		writeFile(t, filepath.Join(repo, "modA", "a.go"), "package moda\n\nfunc A() int { return 1 }\n")
		runGit(t, repo, "add", ".")
		runGit(t, repo, "commit", "-m", "add go.work")

		logPath := installFakeGoBin(t)
		t.Setenv("FYR_VERIFY_TEST_P", "")
		if _, err := Verify(ctx, VerifyOptions{Dir: repo, Home: t.TempDir(), TestParallel: 5, Now: fixedNow}); err != nil {
			t.Fatalf("Verify(go.work): %v", err)
		}
		got, err := os.ReadFile(logPath)
		if err != nil {
			t.Fatalf("read fake go log: %v", err)
		}
		wantArgs := "ARGS=test -race -p 5 -parallel " + strconv.Itoa(resolveVerifyIntraTestParallel(5, runtime.NumCPU())) + " -timeout 30m0s ./..."
		if !strings.Contains(string(got), wantArgs) {
			t.Fatalf("unexpected fake go.work log:\n%s\nwant %q", string(got), wantArgs)
		}
	})
}
