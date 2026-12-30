package gate

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const (
	hermeticGateModels = "gemini-4-carbon-high\tGemini 4 Carbon (High)\n" +
		"claude-opus-5-5-high\tClaude Opus 5.5 (High)\n"
	hermeticGateUsage = "Gemini Models\tWeekly Limit Remaining\t80%\tx\n" +
		"Gemini Models\tFive Hour Limit Remaining\t90%\tx\n" +
		"Claude and GPT models\tWeekly Limit Remaining\t50%\tx\n" +
		"Claude and GPT models\tFive Hour Limit Remaining\t70%\tx\n"
	hermeticWorkerModel   = "gemini-4-carbon-high"
	hermeticJudgeModel    = "claude-opus-5-5-high"
	hermeticWorkerSession = "sess-hermetic-9b"
	hermeticGatePassJSON  = `{"conversation_id":"c-gate","status":"SUCCESS","structured_output":{"verdict":"PASS","reason":"hermetic-stub-gate-pass"}}`
	hermeticIntentOKJSON  = `{"conversation_id":"c-intent","status":"SUCCESS","structured_output":{"verdict":"ALIGNED","confidence":"high","summary":"hermetic-stub-intent-aligned","drifts":[],"course_correction":""}}`
)

// TestHermeticEmptyPathGate verifies that Gate and CheckIntent fail closed with
// zero host PATH reliance under PATH="" when no explicit executable path is set,
// and honor explicit AgyPath/Env with a controlled temp-dir stub even under
// empty or git-only PATH (never touching real $HOME).
func TestHermeticEmptyPathGate(t *testing.T) {
	gitBin, err := exec.LookPath("git")
	if err != nil {
		t.Fatalf("locate git for fixture setup: %v", err)
	}
	repo := initTestGoRepo(t)
	wt := addWorktreeBranch(t, repo, "feat-hermetic")
	writeFile(t, filepath.Join(wt, "pkg", "mul.go"), "package pkg\n\nfunc Mul(a, b int) int { return a * b }\n")
	runGit(t, wt, "add", "pkg/mul.go")
	runGit(t, wt, "commit", "-m", "add Mul")

	dirtyRepo := initTestGoRepo(t)
	writeFile(t, filepath.Join(dirtyRepo, "main.go"), "package main\n\nfunc Add(a, b int) int { return a + b + 1 }\n\nfunc main() {}\n")

	t.Setenv("PATH", "")
	t.Setenv("HOME", t.TempDir())
	if got := os.Getenv("PATH"); got != "" {
		t.Fatalf("PATH = %q, want empty", got)
	}

	t.Run("empty-path-refuses-without-explicit-paths", func(t *testing.T) {
		testHermeticGateEmptyPathRefuses(t, repo, wt, dirtyRepo)
	})
	t.Run("empty-path-honors-explicit-agy-path-and-env", func(t *testing.T) {
		testHermeticGateEmptyPathExplicitStub(t, wt, dirtyRepo)
	})
	t.Run("git-only-path-refuses-missing-agy", func(t *testing.T) {
		testHermeticGateGitOnlyMissingAgy(t, gitBin, repo, wt, dirtyRepo)
	})
	t.Run("git-only-path-honors-explicit-agy-path-and-env", func(t *testing.T) {
		testHermeticGateGitOnlyExplicitStub(t, gitBin, repo, wt, dirtyRepo)
	})
}

func hermeticGateEnv(realHome, workerModel, workerSession string) func(string) string {
	vals := map[string]string{
		"HOME":               realHome,
		"FYR_WORKER_MODEL":   workerModel,
		"FYR_WORKER_SESSION": workerSession,
	}
	return func(k string) string { return vals[k] }
}

func writeHermeticAgyStub(t *testing.T, verdictEnvelope string) (string, string) {
	t.Helper()
	binDir := filepath.Join(t.TempDir(), "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	callsLog := filepath.Join(t.TempDir(), "agy.calls")
	agyPath := filepath.Join(binDir, "agy")
	// Use only POSIX /bin/sh builtins so the stub runs cleanly with PATH="".
	script := "#!/bin/sh\n" +
		"if [ \"$1\" = \"models\" ]; then\n" +
		"  printf 'models\\n' >> " + shSingleQuote(callsLog) + "\n" +
		"  printf '%s' " + shSingleQuote(hermeticGateModels) + "\n" +
		"  exit 0\n" +
		"fi\n" +
		"if [ \"$1\" = \"-p\" ] && [ \"$2\" = \"/usage\" ]; then\n" +
		"  printf 'usage\\n' >> " + shSingleQuote(callsLog) + "\n" +
		"  printf '%s' " + shSingleQuote(hermeticGateUsage) + "\n" +
		"  exit 0\n" +
		"fi\n" +
		"if [ \"$1\" = \"-p\" ]; then\n" +
		"  case \"$*\" in *\"--output-format json\"*) ;; *) printf 'missing json flag\\n' >&2; exit 40 ;; esac\n" +
		"  case \"$*\" in *\"--model " + hermeticJudgeModel + "\"*) ;; *) printf 'unexpected model\\n' >&2; exit 41 ;; esac\n" +
		"  case \"$*\" in *\"BEGIN DATA\"*) ;; *) printf 'missing BEGIN DATA\\n' >&2; exit 42 ;; esac\n" +
		"  printf '%s\\n' " + shSingleQuote(verdictEnvelope) + "\n" +
		"  exit 0\n" +
		"fi\n" +
		"exit 1\n"
	if err := os.WriteFile(agyPath, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return agyPath, callsLog
}

func hermeticGitOnlyDir(t *testing.T, gitBin string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Symlink(gitBin, filepath.Join(dir, "git")); err != nil {
		t.Fatalf("symlink git: %v", err)
	}
	return dir
}

func assertHermeticCallsContain(t *testing.T, callsLog string, wants ...string) {
	t.Helper()
	b, err := os.ReadFile(callsLog)
	if err != nil {
		t.Fatalf("read calls log %s: %v", callsLog, err)
	}
	got := string(b)
	for _, want := range wants {
		if !strings.Contains(got, want) {
			t.Errorf("calls log missing %q:\n%s", want, got)
		}
	}
}

func testHermeticGateEmptyPathRefuses(t *testing.T, repo, wt, dirtyRepo string) {
	ctx := context.Background()
	home, realHome := t.TempDir(), t.TempDir()

	rep, err := Gate(ctx, GateOptions{
		Dir: repo, Target: wt, Home: home, RealHome: realHome,
		Lease: []string{"pkg/**"}, Judge: "Mul returns a * b",
	})
	if rep.OK || !errors.Is(err, ErrRefused) {
		t.Fatalf("Gate under PATH=\"\" = (OK=%v, err=%v), want !OK + ErrRefused", rep.OK, err)
	}

	irep, err := CheckIntent(ctx, CheckIntentOptions{
		Dir: dirtyRepo, Home: home, RealHome: realHome, Intent: "Update Add",
	})
	if irep.OK || !errors.Is(err, ErrRefused) {
		t.Fatalf("CheckIntent(dirty) under PATH=\"\" = (OK=%v, err=%v), want !OK + ErrRefused", irep.OK, err)
	}

	brep, err := CheckIntent(ctx, CheckIntentOptions{
		Dir: repo, Target: wt, Home: home, RealHome: realHome, Intent: "Add Mul",
	})
	if brep.OK || !errors.Is(err, ErrRefused) {
		t.Fatalf("CheckIntent(branch) under PATH=\"\" = (OK=%v, err=%v), want !OK + ErrRefused", brep.OK, err)
	}

	if _, _, _, _, err := resolveGateJudgeModel(ctx, home, GateOptions{Home: home, Judge: "Mul returns a * b"}); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "judge unavailable") {
		t.Fatalf("resolveGateJudgeModel under PATH=\"\" = %v, want ErrRefused judge unavailable", err)
	}
	if _, _, _, err := intentResolveJudgeModel(ctx, home, CheckIntentOptions{Home: home, Intent: "Update Add"}); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "judge unavailable") {
		t.Fatalf("intentResolveJudgeModel under PATH=\"\" = %v, want ErrRefused judge unavailable", err)
	}
}

func testHermeticGateEmptyPathExplicitStub(t *testing.T, wt, dirtyRepo string) {
	ctx := context.Background()
	realHome := t.TempDir()
	stageFakeJudgeAuth(t, realHome)
	env := hermeticGateEnv(realHome, hermeticWorkerModel, hermeticWorkerSession)

	gateHome := t.TempDir()
	gateStub, gateCalls := writeHermeticAgyStub(t, hermeticGatePassJSON)
	agyPath, model, fb, caller, err := resolveGateJudgeModel(ctx, gateHome, GateOptions{
		Home: gateHome, AgyPath: gateStub, Env: env, Judge: "Mul returns a * b",
	})
	if err != nil || agyPath != gateStub || model != hermeticJudgeModel || caller != hermeticWorkerModel {
		t.Fatalf("resolveGateJudgeModel = (%q, %q, %q, %q, %v)", agyPath, model, fb, caller, err)
	}
	assertHermeticCallsContain(t, gateCalls, "models", "usage")

	gRes, err := runIsolatedJudge(ctx, agyPath, model, fb, JudgeRequest{
		Home: gateHome, RealHome: resolveRealHomeWithEnv("", env), RepoDir: wt, Target: wt,
		Criterion: "Mul returns a * b", Diff: "+func Mul(a, b int) int { return a * b }\n",
		StampSummary: "ok=true", WorkerModel: caller, WorkerSessionID: resolveGateEnv(env, "FYR_WORKER_SESSION"),
	})
	if err != nil || gRes.Verdict != "PASS" || gRes.Reason != "hermetic-stub-gate-pass" || gRes.WorkerSessionID != hermeticWorkerSession {
		t.Fatalf("runIsolatedJudge under PATH=\"\" = (%+v, %v)", gRes, err)
	}

	intentHome := t.TempDir()
	intentStub, intentCalls := writeHermeticAgyStub(t, hermeticIntentOKJSON)
	iAgy, iModel, iFB, err := intentResolveJudgeModel(ctx, intentHome, CheckIntentOptions{
		Home: intentHome, AgyPath: intentStub, Env: env, Intent: "Update Add",
	})
	if err != nil || iAgy != intentStub || iModel != hermeticJudgeModel {
		t.Fatalf("intentResolveJudgeModel = (%q, %q, %q, %v)", iAgy, iModel, iFB, err)
	}
	assertHermeticCallsContain(t, intentCalls, "models", "usage")

	iRes, err := intentRunIsolatedJudge(ctx, iAgy, iModel, iFB, IntentJudgeRequest{
		Home: intentHome, RealHome: resolveRealHomeWithEnv("", env), RepoDir: dirtyRepo,
		Target: "working-tree", Intent: "Update Add", IntentSource: "flag", Model: iModel,
		WorkerModel: resolveGateEnv(env, "FYR_WORKER_MODEL"), WorkerSessionID: resolveGateEnv(env, "FYR_WORKER_SESSION"),
		Diff: "+func Add(a, b int) int { return a + b + 1 }\n",
	})
	if err != nil || iRes.Verdict != "ALIGNED" || iRes.Summary != "hermetic-stub-intent-aligned" || iRes.WorkerSessionID != hermeticWorkerSession {
		t.Fatalf("intentRunIsolatedJudge under PATH=\"\" = (%+v, %v)", iRes, err)
	}
}

func testHermeticGateGitOnlyMissingAgy(t *testing.T, gitBin, repo, wt, dirtyRepo string) {
	t.Setenv("PATH", hermeticGitOnlyDir(t, gitBin))
	ctx := context.Background()
	home, realHome := t.TempDir(), t.TempDir()
	stageFakeJudgeAuth(t, realHome)

	rep, err := Gate(ctx, GateOptions{
		Dir: repo, Target: wt, Home: home, RealHome: realHome,
		Lease: []string{"pkg/**"}, Judge: "Mul returns a * b",
	})
	if rep.OK || !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "judge unavailable") {
		t.Fatalf("Gate without AgyPath = (OK=%v, err=%v), want ErrRefused judge unavailable", rep.OK, err)
	}

	irep, err := CheckIntent(ctx, CheckIntentOptions{
		Dir: dirtyRepo, Home: home, RealHome: realHome, Intent: "Update Add", Force: true,
	})
	if irep.OK || !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "judge unavailable") {
		t.Fatalf("CheckIntent without AgyPath = (OK=%v, err=%v), want ErrRefused judge unavailable", irep.OK, err)
	}
}

func testHermeticGateGitOnlyExplicitStub(t *testing.T, gitBin, repo, wt, dirtyRepo string) {
	t.Setenv("PATH", hermeticGitOnlyDir(t, gitBin))
	ctx := context.Background()
	realHome := t.TempDir()
	stageFakeJudgeAuth(t, realHome)
	env := hermeticGateEnv(realHome, hermeticWorkerModel, hermeticWorkerSession)

	gateHome := t.TempDir()
	gateStub, gateCalls := writeHermeticAgyStub(t, hermeticGatePassJSON)
	var gateRecs []JudgeVerdictRecord
	rep, err := Gate(ctx, GateOptions{
		Dir: repo, Target: wt, Home: gateHome, AgyPath: gateStub, Env: env,
		Lease: []string{"pkg/**"}, Judge: "Mul returns a * b",
		RecordVerdict: func(r JudgeVerdictRecord) error { gateRecs = append(gateRecs, r); return nil },
	})
	if err != nil || !rep.OK || rep.JudgeModel != hermeticJudgeModel || rep.JudgeVerdict != "PASS" {
		t.Fatalf("Gate with explicit AgyPath/Env = (rep=%+v, err=%v)", rep, err)
	}
	if len(gateRecs) != 1 || gateRecs[0].WorkerModel != hermeticWorkerModel || gateRecs[0].WorkerSessionID != hermeticWorkerSession {
		t.Fatalf("Gate verdict record did not honor Env: %+v", gateRecs)
	}
	assertHermeticCallsContain(t, gateCalls, "models", "usage")

	intentHome := t.TempDir()
	intentStub, intentCalls := writeHermeticAgyStub(t, hermeticIntentOKJSON)
	var intentRecs []JudgeVerdictRecord
	irep, err := CheckIntent(ctx, CheckIntentOptions{
		Dir: dirtyRepo, Home: intentHome, AgyPath: intentStub, Env: env,
		Intent: "Update Add", Force: true,
		RecordVerdict: func(r JudgeVerdictRecord) error { intentRecs = append(intentRecs, r); return nil },
	})
	if err != nil || !irep.OK || irep.Model != hermeticJudgeModel || irep.Verdict != "ALIGNED" || irep.Summary != "hermetic-stub-intent-aligned" {
		t.Fatalf("CheckIntent with explicit AgyPath/Env = (rep=%+v, err=%v)", irep, err)
	}
	if len(intentRecs) != 1 || intentRecs[0].WorkerModel != hermeticWorkerModel || intentRecs[0].WorkerSessionID != hermeticWorkerSession {
		t.Fatalf("CheckIntent verdict record did not honor Env: %+v", intentRecs)
	}
	assertHermeticCallsContain(t, intentCalls, "models", "usage")
}
