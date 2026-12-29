package main

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kesokaj/fyr/internal/gate"
)

func initCLINonGoRepo(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	runGitCLI(t, repo, "init", "-b", "main")
	runGitCLI(t, repo, "config", "user.name", "Test Operator")
	runGitCLI(t, repo, "config", "user.email", "test@example.com")
	writeCLITestFile(t, filepath.Join(repo, "app.ts"), "export const answer = 42;\n")
	runGitCLI(t, repo, "add", ".")
	runGitCLI(t, repo, "commit", "-m", "init ts repo")
	return repo
}

func TestCLIVerifyMultiStackAndTestFlag(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	repo := initCLINonGoRepo(t)

	// 1. Shell metacharacter in --test refuses with exit 2.
	_, errStr, code := runCLIWithErr("verify", "--home", home, "--dir", repo, "--test", "echo ok; touch pwned")
	if code != 2 || !strings.Contains(errStr, "metacharacter") {
		t.Fatalf("--test metacharacter: code=%d err=%q, want exit 2 refusal", code, errStr)
	}

	// 2. Passing --test command on non-Go repo succeeds and stamps GitTreeSHA256.
	outStr, errStr, code := runCLIWithErr("verify", "--home", home, "--dir", repo, "--test", "go version", "--json")
	if code != 0 {
		t.Fatalf("verify --test pass failed: code=%d out=%s err=%s", code, outStr, errStr)
	}
	var rep gate.VerifyReport
	if err := json.Unmarshal([]byte(outStr), &rep); err != nil || !rep.OK || rep.TreeSHA256 == "" || rep.GitTreeSHA256 == "" || rep.TreeSHA256 != rep.GitTreeSHA256 {
		t.Fatalf("unexpected non-Go VerifyReport: err=%v rep=%+v", err, rep)
	}
	hasTestStep := false
	for _, s := range rep.Steps {
		if s.Name == "test" && s.OK {
			hasTestStep = true
		}
	}
	if !hasTestStep {
		t.Fatalf("missing passing test step in %+v", rep.Steps)
	}

	// 3. fyr close passes on fresh non-Go verify.stamp, then refuses after editing app.ts.
	bodyPath := filepath.Join(t.TempDir(), "handoff.md")
	writeCLITestFile(t, bodyPath, "Verified TS repo.\n")
	outStr, errStr, code = runCLIWithErr("close", "--home", home, "--dir", repo, "--title", "ts-done", "--body-file", bodyPath)
	if code != 0 || !strings.HasPrefix(strings.TrimSpace(outStr), "HANDOFF-") {
		t.Fatalf("close on fresh non-Go stamp failed: code=%d out=%q err=%q", code, outStr, errStr)
	}
	writeCLITestFile(t, filepath.Join(repo, "app.ts"), "export const answer = 43;\n")
	_, errStr, code = runCLIWithErr("close", "--home", home, "--dir", repo, "--title", "ts-stale", "--body-file", bodyPath)
	if code != 2 || !strings.Contains(errStr, "stale") {
		t.Fatalf("close on edited non-Go repo: code=%d err=%q, want exit 2 stale refusal", code, errStr)
	}

	// 4. Failing --test command exits 1.
	_, _, code = runCLIWithErr("verify", "--home", home, "--dir", repo, "--test", "git rev-parse --verify refs/heads/definitely-missing")
	if code != 1 {
		t.Fatalf("verify --test failing cmd: code=%d, want 1", code)
	}
}

func TestCLIVerifyIfFresh(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	repo := initCLINonGoRepo(t)

	// 1. --if-fresh combined with --test refuses with exit 2.
	_, errStr, code := runCLIWithErr("verify", "--home", home, "--dir", repo, "--if-fresh", "--test", "go version")
	if code != 2 || !strings.Contains(errStr, "--if-fresh cannot be combined with --test") {
		t.Fatalf("verify --if-fresh --test: code=%d err=%q, want exit 2 refusal", code, errStr)
	}

	// 2. Initial verify writes a fresh stamp.
	outStr, errStr, code := runCLIWithErr("verify", "--home", home, "--dir", repo, "--json")
	if code != 0 {
		t.Fatalf("initial verify failed: code=%d out=%s err=%s", code, outStr, errStr)
	}
	var first gate.VerifyReport
	if err := json.Unmarshal([]byte(outStr), &first); err != nil || !first.OK || first.Skipped != "" {
		t.Fatalf("unexpected initial report: err=%v rep=%+v", err, first)
	}

	// 3. verify --if-fresh --json skips with skipped:"fresh" and exit 0.
	outStr, errStr, code = runCLIWithErr("verify", "--home", home, "--dir", repo, "--if-fresh", "--json")
	if code != 0 {
		t.Fatalf("verify --if-fresh --json failed: code=%d out=%s err=%s", code, outStr, errStr)
	}
	var skipped gate.VerifyReport
	if err := json.Unmarshal([]byte(outStr), &skipped); err != nil {
		t.Fatalf("unmarshal skipped report: %v (out=%q)", err, outStr)
	}
	if !skipped.OK || skipped.Skipped != "fresh" || len(skipped.Steps) != 0 || skipped.StampPath != first.StampPath || skipped.GitTreeSHA256 != first.GitTreeSHA256 {
		t.Fatalf("unexpected skipped report: %+v (first=%+v)", skipped, first)
	}

	// 4. Text mode prints skipped fresh summary and exits 0.
	outStr, errStr, code = runCLIWithErr("verify", "--home", home, "--dir", repo, "--if-fresh")
	if code != 0 || !strings.Contains(outStr, "verify: PASS") || !strings.Contains(outStr, "fresh") {
		t.Fatalf("verify --if-fresh text: code=%d out=%q err=%q", code, outStr, errStr)
	}

	// 5. After editing a file, --if-fresh runs full verification again.
	writeCLITestFile(t, filepath.Join(repo, "app.ts"), "export const answer = 44;\n")
	outStr, errStr, code = runCLIWithErr("verify", "--home", home, "--dir", repo, "--if-fresh", "--json")
	if code != 0 {
		t.Fatalf("verify --if-fresh after edit failed: code=%d out=%s err=%s", code, outStr, errStr)
	}
	var rerun gate.VerifyReport
	if err := json.Unmarshal([]byte(outStr), &rerun); err != nil || !rerun.OK || rerun.Skipped != "" || len(rerun.Steps) == 0 {
		t.Fatalf("expected full rerun after edit: err=%v rep=%+v", err, rerun)
	}
}
