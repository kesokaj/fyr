package fyr

import (
	"database/sql"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kesokaj/fyr/internal/sqliteutil"
	"github.com/kesokaj/fyr/internal/trail"
)

func runGitRealIntentTest(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s failed: %v\n%s", strings.Join(args, " "), err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func writeIntentTestFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func setupRealIntentRepo(t *testing.T) string {
	t.Helper()
	workDir := t.TempDir()
	runGitRealIntentTest(t, workDir, "init", "-b", "main")
	runGitRealIntentTest(t, workDir, "config", "user.name", "Test Operator")
	runGitRealIntentTest(t, workDir, "config", "user.email", "test@example.com")
	writeIntentTestFile(t, filepath.Join(workDir, ".gitignore"), ".agents/scratch/\n")
	writeIntentTestFile(t, filepath.Join(workDir, "go.mod"), "module example.com/intentcli\n\ngo 1.24\n")
	writeIntentTestFile(t, filepath.Join(workDir, "main.go"), "package main\n\nfunc main() {}\n")
	writeIntentTestFile(t, filepath.Join(workDir, "main_test.go"), "package main\n\nimport \"testing\"\n\nfunc TestMainOK(t *testing.T) {}\n")
	runGitRealIntentTest(t, workDir, "add", ".")
	runGitRealIntentTest(t, workDir, "commit", "-m", "initial")

	// Round 1 branch: drifting code (WrongChange).
	runGitRealIntentTest(t, workDir, "checkout", "-b", "work/s1-r1", "main")
	writeIntentTestFile(t, filepath.Join(workDir, "target.go"), "package main\n\nfunc WrongChange() int { return -1 }\n")
	runGitRealIntentTest(t, workDir, "add", "target.go")
	runGitRealIntentTest(t, workDir, "commit", "-m", "round 1 drift")

	// Round 2 branch: aligned code (RightChange + test).
	runGitRealIntentTest(t, workDir, "checkout", "-b", "work/s1-r2", "main")
	writeIntentTestFile(t, filepath.Join(workDir, "target.go"), "package main\n\nfunc RightChange() int { return 42 }\n")
	writeIntentTestFile(t, filepath.Join(workDir, "target_test.go"), "package main\n\nimport \"testing\"\n\nfunc TestRightChange(t *testing.T) {\n\tif RightChange() != 42 {\n\t\tt.Fatal()\n\t}\n}\n")
	runGitRealIntentTest(t, workDir, "add", "target.go", "target_test.go")
	runGitRealIntentTest(t, workDir, "commit", "-m", "round 2 aligned")

	runGitRealIntentTest(t, workDir, "checkout", "main")
	return workDir
}

func readJudgeVerdictsSQL(t *testing.T, scratchHome string) []struct{ target, verdict, workerModel, workerSess string } {
	t.Helper()
	var dbPath string
	if err := filepath.WalkDir(scratchHome, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if !d.IsDir() && d.Name() == "metrics.db" {
			dbPath = p
			return fs.SkipAll
		}
		return nil
	}); err != nil {
		t.Fatalf("walk %s: %v", scratchHome, err)
	}
	if dbPath == "" {
		t.Fatalf("metrics.db not found under %s", scratchHome)
	}
	db, err := sql.Open("sqlite", sqliteutil.DSN(dbPath))
	if err != nil {
		t.Fatalf("open metrics.db: %v", err)
	}
	defer db.Close()
	rows, err := db.Query(`SELECT target, verdict, worker_model, worker_session_id FROM judge_verdicts ORDER BY id ASC`)
	if err != nil {
		t.Fatalf("query judge_verdicts: %v", err)
	}
	defer rows.Close()
	var out []struct{ target, verdict, workerModel, workerSess string }
	for rows.Next() {
		var r struct{ target, verdict, workerModel, workerSess string }
		if err := rows.Scan(&r.target, &r.verdict, &r.workerModel, &r.workerSess); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	return out
}

func TestWorkflowPhaseLoopRealCheckIntentCLI(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not installed")
	}
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go not installed")
	}
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	if os.Getenv("GOCACHE") == "" {
		if cacheDir, err := os.UserCacheDir(); err == nil {
			goCache := filepath.Join(cacheDir, "go-build")
			if st, err := os.Stat(goCache); err == nil && st.IsDir() {
				t.Setenv("GOCACHE", goCache)
			}
		}
	}

	binDir := t.TempDir()
	fyrBin := filepath.Join(binDir, "fyr")
	buildCmd := exec.Command("go", "build", "-o", fyrBin, "./cmd/fyr")
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("go build ./cmd/fyr: %v\n%s", err, out)
	}

	writeFakeBin(t, binDir, "agy", `if [ "$1" = "models" ]; then
  printf 'claude-opus-5-5-high\tClaude Opus (High)\nclaude-sonnet-5-5-high\tClaude Sonnet (High)\n'
  exit 0
fi
if [ "$1" = "-p" ] && [ "$2" = "/usage" ]; then
  printf 'Claude and GPT models\tWeekly Limit Remaining\t60%%\tx\nClaude and GPT models\tFive Hour Limit Remaining\t80%%\tx\n'
  exit 0
fi
if [ "$1" = "-p" ]; then
  case "$2" in
    *WrongChange*)
      printf '{"verdict":"DRIFT","confidence":"high","summary":"wrong function implemented","drifts":["implemented WrongChange instead of RightChange"],"course_correction":"replace WrongChange with RightChange"}\n'
      exit 0
      ;;
    *RightChange*)
      printf '{"verdict":"ALIGNED","confidence":"high","summary":"implements RightChange as requested","drifts":[],"course_correction":""}\n'
      exit 0
      ;;
  esac
  printf '{"verdict":"BLOCKED","confidence":"low","summary":"unexpected diff","drifts":["unknown diff"],"course_correction":"check diff"}\n'
  exit 0
fi
exit 1`)

	homeDir := t.TempDir()
	tokPath := filepath.Join(homeDir, ".gemini", "antigravity-cli", "antigravity-oauth-token")
	if err := os.MkdirAll(filepath.Dir(tokPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tokPath, []byte("real-cli-test-auth\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Run("DRIFT round 1 defect packet drives round 2 ALIGNED land and metrics verdict", func(t *testing.T) {
		workDir := setupRealIntentRepo(t)
		scratchHome := filepath.Join(t.TempDir(), "scratch-fyr")
		seedStamp := trail.IntentStamp{
			TreeSHA256: "seed-tree-sha", IntentSHA256: "seed-intent", Head: runGitRealIntentTest(t, workDir, "rev-parse", "HEAD"),
			Verdict: "ALIGNED", Confidence: "high", Summary: "seed", UpdatedAt: "2026-11-29T00:00:00Z", UpdatedAtMS: 1,
		}
		if _, err := trail.WriteIntentStamp(workDir, seedStamp); err != nil {
			t.Fatal(err)
		}

		res := runWorkflowScriptWithOpts(t, "workflows/phase_loop.py", map[string]any{
			"plan_id": "PLAN-real-cli", "phase_name": "Wave 3", "date": "2026-11-29",
			"exec_cli": true, "cross_family": true, "check_intent": true, "land": true,
			"judge_model": "claude-opus-5-5-high", "worker_model": "gemini-4-carbon-high",
			"worker_session": "conv-real-1", "fyr_home": scratchHome, "base_ref": "main",
			"slices": []map[string]any{{
				"id": "s1", "goal": "Implement RightChange returning 42 in target.go",
				"files": []string{"target*.go"}, "judge_criterion": "Include unit test for RightChange",
				"branch": "work/s1",
			}},
		}, workflowExecOpts{
			workDir: workDir, pathPrefix: binDir, homeDir: homeDir,
			rawMocks: map[string]any{
				"builder:s1": []any{
					map[string]any{"status": "DONE", "branch": "work/s1-r1", "commit": "111aaaa", "files_changed": []string{"target.go"}, "verify_ok": true},
					map[string]any{"status": "DONE", "branch": "work/s1-r2", "commit": "222bbbb", "files_changed": []string{"target.go", "target_test.go"}, "verify_ok": true},
				},
			},
		})
		if res.Output["status"] != "PASS" {
			t.Fatalf("status = %v, want PASS (%+v)", res.Output["status"], res.Output)
		}
		if len(res.Calls) != 2 || res.Calls[0].Turn != 1 || res.Calls[1].Turn != 2 {
			t.Fatalf("expected 2 builder rounds, got %+v", res.Calls)
		}
		for _, want := range []string{"Defect Packet", "[intent]", "wrong function implemented", "implemented WrongChange instead of RightChange", "replace WrongChange with RightChange"} {
			if !strings.Contains(res.Calls[1].Prompt, want) {
				t.Errorf("round-2 prompt missing %q:\n%s", want, res.Calls[1].Prompt)
			}
		}

		// Branch mode must leave working-tree intent-check.stamp untouched.
		gotStamp, err := trail.ReadIntentStamp(workDir)
		if err != nil || gotStamp.TreeSHA256 != "seed-tree-sha" {
			t.Fatalf("branch-mode check-intent overwrote working-tree stamp: %+v err=%v", gotStamp, err)
		}

		verdicts := readJudgeVerdictsSQL(t, scratchHome)
		if len(verdicts) != 2 {
			t.Fatalf("expected 2 judge_verdicts rows, got %d: %+v", len(verdicts), verdicts)
		}
		var sawDrift, sawAligned bool
		for _, v := range verdicts {
			if v.workerModel != "gemini-4-carbon-high" || v.workerSess != "conv-real-1" {
				t.Errorf("verdict missing worker attribution: %+v", v)
			}
			if v.verdict == "FAIL" && v.target == "intent:work/s1-r1" {
				sawDrift = true
			}
			if v.verdict == "PASS" && v.target == "intent:work/s1-r2" {
				sawAligned = true
			}
		}
		if !sawDrift || !sawAligned {
			t.Fatalf("expected FAIL on work/s1-r1 and PASS on work/s1-r2, got %+v", verdicts)
		}
	})

	t.Run("long goal > 2048 B spills to --intent-file against compiled fyr binary", func(t *testing.T) {
		workDir := setupRealIntentRepo(t)
		scratchHome := filepath.Join(t.TempDir(), "scratch-fyr")
		longGoal := "Implement RightChange returning 42 in target.go. " + strings.Repeat("context ", 300)
		res := runWorkflowScriptWithOpts(t, "workflows/phase_loop.py", map[string]any{
			"plan_id": "PLAN-spill", "phase_name": "Wave 3", "date": "2026-11-29",
			"exec_cli": true, "cross_family": true, "check_intent": true, "land": false,
			"fyr_home": scratchHome, "base_ref": "main",
			"slices": []map[string]any{{
				"id": "s1", "goal": longGoal, "files": []string{"target*.go"}, "branch": "work/s1",
			}},
		}, workflowExecOpts{
			workDir: workDir, pathPrefix: binDir, homeDir: homeDir,
			rawMocks: map[string]any{
				"builder:s1": map[string]any{"status": "DONE", "branch": "work/s1-r2", "commit": "222bbbb", "files_changed": []string{"target.go", "target_test.go"}, "verify_ok": true},
			},
		})
		if res.Output["status"] != "PASS" {
			t.Fatalf("long intent spill status = %v, want PASS (%+v)", res.Output["status"], res.Output)
		}
		leftovers, err := filepath.Glob(filepath.Join(workDir, ".agents", "scratch", "intent-*.txt"))
		if err != nil || len(leftovers) != 0 {
			t.Fatalf("spill file not removed after real CLI run (leftovers=%v, err=%v)", leftovers, err)
		}
	})
}
