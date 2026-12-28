package gate

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func laterNow() time.Time {
	return fixedNow().Add(10 * time.Minute)
}

func TestVerifyIfFreshSkipsMatchingStamp(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := initTestGoRepo(t)

	first, err := Verify(ctx, VerifyOptions{Dir: repo, Now: fixedNow})
	if err != nil {
		t.Fatalf("initial Verify failed: %v", err)
	}
	if !first.OK || first.Skipped != "" || len(first.Steps) == 0 {
		t.Fatalf("unexpected initial VerifyReport: %+v", first)
	}

	// Scratch writes must not invalidate --if-fresh.
	writeFile(t, filepath.Join(repo, ".agents", "scratch", "ephemeral.txt"), "scratch\n")

	got, err := Verify(ctx, VerifyOptions{Dir: repo, IfFresh: true, Now: laterNow})
	if err != nil {
		t.Fatalf("Verify --if-fresh failed: %v", err)
	}
	if !got.OK || got.Skipped != "fresh" {
		t.Fatalf("expected OK=true Skipped=fresh, got %+v", got)
	}
	if len(got.Steps) != 0 {
		t.Fatalf("expected 0 steps on fresh skip, got %+v", got.Steps)
	}
	if got.StampPath != first.StampPath ||
		got.TreeSHA256 != first.TreeSHA256 ||
		got.GitTreeSHA256 != first.GitTreeSHA256 ||
		got.Root != first.Root ||
		got.Branch != first.Branch ||
		got.Head != first.Head ||
		got.UpdatedAt != first.UpdatedAt {
		t.Fatalf("fresh report fields mismatch:\ngot:  %+v\nwant: %+v", got, first)
	}
}

func TestVerifyIfFreshRunsOnStaleStamp(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := initTestGoRepo(t)

	first, err := Verify(ctx, VerifyOptions{Dir: repo, Now: fixedNow})
	if err != nil {
		t.Fatalf("initial Verify failed: %v", err)
	}

	writeFile(t, filepath.Join(repo, "main.go"), "package main\n\n// updated\nfunc Add(a, b int) int { return a + b }\n\nfunc main() {}\n")

	got, err := Verify(ctx, VerifyOptions{Dir: repo, IfFresh: true, Now: laterNow})
	if err != nil {
		t.Fatalf("Verify --if-fresh on stale stamp failed: %v", err)
	}
	if !got.OK || got.Skipped != "" {
		t.Fatalf("expected full run (Skipped=\"\"), got %+v", got)
	}
	if len(got.Steps) == 0 {
		t.Fatalf("expected steps to run on stale stamp, got %+v", got)
	}
	if got.TreeSHA256 == first.TreeSHA256 || got.UpdatedAt != laterNow().UTC().Format(time.RFC3339) {
		t.Fatalf("expected refreshed stamp digest and timestamp:\ngot:   %+v\nfirst: %+v", got, first)
	}

	// Legacy stamp without GitTreeSHA256 must fail closed and run full verify.
	if _, err := WriteStamp(repo, Stamp{
		TreeSHA256:    got.TreeSHA256,
		GitTreeSHA256: "",
		UpdatedAt:     fixedNow().UTC().Format(time.RFC3339),
		Branch:        got.Branch,
		Head:          got.Head,
		OK:            true,
	}); err != nil {
		t.Fatalf("WriteStamp legacy: %v", err)
	}
	recheck, err := Verify(ctx, VerifyOptions{Dir: repo, IfFresh: true, Now: laterNow})
	if err != nil || !recheck.OK || recheck.Skipped != "" || len(recheck.Steps) == 0 {
		t.Fatalf("expected legacy stamp without GitTreeSHA256 to trigger full run, got err=%v rep=%+v", err, recheck)
	}
}

func TestVerifyIfFreshRunsWithoutStamp(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := initTestGoRepo(t)

	got, err := Verify(ctx, VerifyOptions{Dir: repo, IfFresh: true, Now: fixedNow})
	if err != nil {
		t.Fatalf("Verify --if-fresh without stamp failed: %v", err)
	}
	if !got.OK || got.Skipped != "" || len(got.Steps) == 0 {
		t.Fatalf("expected full run without stamp, got %+v", got)
	}
	st, err := ReadStamp(repo)
	if err != nil || !st.OK || st.GitTreeSHA256 == "" || st.TreeSHA256 != got.TreeSHA256 {
		t.Fatalf("stamp not written cleanly: st=%+v err=%v", st, err)
	}
}

func TestVerifyIfFreshRunsAfterNonGoEdit(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := initTestGoRepo(t)
	docPath := filepath.Join(repo, "NOTES.md")
	writeFile(t, docPath, "# Notes\n\nInitial text.\n")
	runGit(t, repo, "add", "NOTES.md")
	runGit(t, repo, "commit", "-m", "add notes")

	first, err := Verify(ctx, VerifyOptions{Dir: repo, Now: fixedNow})
	if err != nil {
		t.Fatalf("initial Verify failed: %v", err)
	}

	// Edit a non-Go .md file: Go tree hash stays identical, git tree digest changes.
	writeFile(t, docPath, "# Notes\n\nUpdated text.\n")

	got, err := Verify(ctx, VerifyOptions{Dir: repo, IfFresh: true, Now: laterNow})
	if err != nil {
		t.Fatalf("Verify --if-fresh after .md edit failed: %v", err)
	}
	if !got.OK || got.Skipped != "" || len(got.Steps) == 0 {
		t.Fatalf("expected full run after .md edit, got %+v", got)
	}
	if got.TreeSHA256 != first.TreeSHA256 {
		t.Fatalf("expected Go TreeSHA256 unchanged: got=%s first=%s", got.TreeSHA256, first.TreeSHA256)
	}
	if got.GitTreeSHA256 == first.GitTreeSHA256 {
		t.Fatalf("expected GitTreeSHA256 to change after .md edit: %s", got.GitTreeSHA256)
	}

	// A broken doc reference added after stamp must run fyr check and fail (not skip).
	writeFile(t, docPath, "# Notes\n\nSee `main.go:99`\n")
	badRep, err := Verify(ctx, VerifyOptions{Dir: repo, IfFresh: true, Now: laterNow})
	if !errors.Is(err, ErrFailed) || badRep.Skipped != "" {
		t.Fatalf("expected ErrFailed after broken .md edit, got err=%v rep=%+v", err, badRep)
	}
}

func TestVerifyIfFreshRefusesWithTest(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := initTestGoRepo(t)

	_, err := Verify(ctx, VerifyOptions{Dir: repo, IfFresh: true, TestCmd: "go version", Now: fixedNow})
	if !errors.Is(err, ErrRefused) {
		t.Fatalf("expected ErrRefused for --if-fresh with --test, got %v", err)
	}
	if !strings.Contains(err.Error(), "--if-fresh cannot be combined with --test") {
		t.Fatalf("unexpected refusal message: %v", err)
	}
}

func TestVerifyVetFailureFailsConcurrentRun(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := initTestGoRepo(t)

	// Write a passing stamp first so we also confirm stale stamp removal on failure.
	if _, err := Verify(ctx, VerifyOptions{Dir: repo, Now: fixedNow}); err != nil {
		t.Fatalf("initial Verify failed: %v", err)
	}

	// Unreachable code fails `go vet ./...` while `go test -race ./...` passes
	// (go test's built-in vet subset does not include the unreachable analyzer).
	writeFile(t, filepath.Join(repo, "badvet.go"), "package main\n\nfunc badVet() int {\n\treturn 1\n\treturn 2\n}\n")

	rep, err := Verify(ctx, VerifyOptions{Dir: repo, Now: laterNow})
	if !errors.Is(err, ErrFailed) {
		t.Fatalf("expected ErrFailed when go vet fails, got %v", err)
	}
	if rep.OK {
		t.Fatalf("expected rep.OK=false on vet failure, got %+v", rep)
	}
	stampFile := filepath.Join(repo, filepath.FromSlash(StampRelPath))
	if _, statErr := os.Lstat(stampFile); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("stale stamp should be removed on concurrent vet failure, stat=%v", statErr)
	}

	var sawVetFail, sawTestPass bool
	for _, s := range rep.Steps {
		if s.Name == "go-vet" && !s.OK {
			sawVetFail = true
		}
		if s.Name == "go-test" && s.OK {
			sawTestPass = true
		}
	}
	if !sawVetFail || !sawTestPass {
		t.Fatalf("expected failing go-vet and passing go-test in concurrent steps, got %+v", rep.Steps)
	}
}

func TestVerifyConcurrentStepOrder(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("vet fails while test succeeds", func(t *testing.T) {
		t.Parallel()
		repo := initTestGoRepo(t)
		// Unreachable code fails `go vet ./...` while `go test -race ./...` passes
		// (go test's built-in vet subset does not include the unreachable analyzer).
		writeFile(t, filepath.Join(repo, "badvet.go"), "package main\n\nfunc badVet() int {\n\treturn 1\n\treturn 2\n}\n")

		rep, err := Verify(ctx, VerifyOptions{Dir: repo, Now: fixedNow})
		if !errors.Is(err, ErrFailed) {
			t.Fatalf("expected ErrFailed, got %v", err)
		}
		vetIdx, testIdx := -1, -1
		for i, s := range rep.Steps {
			switch s.Name {
			case "go-vet":
				vetIdx = i
			case "go-test":
				testIdx = i
			}
		}
		if vetIdx < 0 || testIdx < 0 {
			t.Fatalf("expected both go-vet and go-test in steps, got %+v", rep.Steps)
		}
		if vetIdx >= testIdx {
			t.Fatalf("expected go-vet (idx %d) before go-test (idx %d): %+v", vetIdx, testIdx, rep.Steps)
		}
		if rep.Steps[vetIdx].OK || !rep.Steps[testIdx].OK {
			t.Fatalf("expected go-vet FAIL and go-test PASS, got %+v", rep.Steps)
		}
	})

	t.Run("both succeed", func(t *testing.T) {
		t.Parallel()
		repo := initTestGoRepo(t)
		rep, err := Verify(ctx, VerifyOptions{Dir: repo, Now: fixedNow})
		if err != nil || !rep.OK {
			t.Fatalf("expected pass, got err=%v rep=%+v", err, rep)
		}
		if len(rep.Steps) < 3 || rep.Steps[0].Name != "gofmt" || rep.Steps[1].Name != "go-vet" || rep.Steps[2].Name != "go-test" {
			t.Fatalf("unexpected step order: %+v", rep.Steps)
		}
	})

	t.Run("both fail", func(t *testing.T) {
		t.Parallel()
		repo := initTestGoRepo(t)
		// Unreachable code fails `go vet ./...` while `go test -race ./...` passes
		// (go test's built-in vet subset does not include the unreachable analyzer).
		writeFile(t, filepath.Join(repo, "badvet.go"), "package main\n\nfunc badVet() int {\n\treturn 1\n\treturn 2\n}\n")
		writeFile(t, filepath.Join(repo, "fail_test.go"), "package main\n\nimport \"testing\"\n\nfunc TestBoom(t *testing.T) { t.Fatal(\"boom\") }\n")

		rep, err := Verify(ctx, VerifyOptions{Dir: repo, Now: fixedNow})
		if !errors.Is(err, ErrFailed) {
			t.Fatalf("expected ErrFailed, got %v", err)
		}
		if len(rep.Steps) < 3 || rep.Steps[1].Name != "go-vet" || rep.Steps[2].Name != "go-test" {
			t.Fatalf("unexpected steps: %+v", rep.Steps)
		}
		if rep.Steps[1].OK || rep.Steps[2].OK {
			t.Fatalf("expected both go-vet and go-test to fail, got %+v", rep.Steps)
		}
	})
}

func TestVerifyFreshSourcesNoSecretHits(t *testing.T) {
	t.Parallel()
	// Must-fail self-check: confirm the secret-assignment pattern catches the
	// colon-separated word shape without embedding a literal hit in source.
	probe := strings.Join([]string{"both ", "pass", ": ", "go-vet"}, "")
	if cls, ok := secretNeedleClass(probe); !ok {
		t.Fatalf("secretNeedleClass failed to flag synthetic probe %q (cls=%q)", probe, cls)
	}
	for _, name := range []string{"verify.go", "verify_fresh_test.go"} {
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		for i, line := range strings.Split(string(data), "\n") {
			if cls, ok := secretNeedleClass(line); ok {
				t.Errorf("%s:%d matched secret pattern (%s): %q", name, i+1, cls, line)
			}
		}
	}
}
