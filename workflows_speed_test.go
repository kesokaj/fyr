package fyr

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func runPhaseLoopVerifyCase(t *testing.T, verifyBody string) (workflowRunResult, string) {
	t.Helper()
	binDir, workDir, homeDir := t.TempDir(), t.TempDir(), t.TempDir()
	logFile := filepath.Join(workDir, "fyr.log")
	fakeFyr := `echo "$*" >> ` + logFile + `
case "$1" in
  gate) printf '{"ok":true,"findings":[]}\n' ;;
  land) printf '{"ok":true,"branch":"%s","landCommit":"deadbeef"}\n' "$2" ;;
  verify) ` + verifyBody + ` ;;
  metrics) printf '{"id":"ok"}\n' ;;
  *) echo "unexpected cmd: $*" >&2; exit 2 ;;
esac`
	writeFakeBin(t, binDir, "fyr", fakeFyr)

	res := runWorkflowScriptWithOpts(t, "workflows/phase_loop.py", map[string]any{
		"plan_id":    "PLAN-speed-p7",
		"phase_name": "Verify IfFresh",
		"exec_cli":   true,
		"slices": []map[string]any{
			{"id": "s1", "goal": "g1", "files": []string{"internal/a/**"}, "branch": "work/s1"},
		},
	}, workflowExecOpts{
		workDir: workDir, pathPrefix: binDir, homeDir: homeDir,
		rawMocks: map[string]any{
			"builder:s1": map[string]any{
				"status": "DONE", "branch": "work/s1", "commit": "111aaaa",
				"files_changed": []string{"internal/a/a.go"}, "verify_ok": true,
			},
		},
	})

	rawLog, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatalf("read fyr.log: %v", err)
	}
	var verifyLine string
	for _, ln := range strings.Split(strings.TrimSpace(string(rawLog)), "\n") {
		if strings.HasPrefix(ln, "verify ") || ln == "verify" {
			verifyLine = ln
		}
	}
	return res, verifyLine
}

func TestPhaseLoopFinalVerifyIfFresh(t *testing.T) {
	t.Parallel()

	// Must-pass: fresh skip passes --if-fresh and forwards skipped=fresh to final_verify.
	res, verifyLine := runPhaseLoopVerifyCase(t, `printf '{"ok":true,"skipped":"fresh"}\n'`)
	if res.Output["status"] != "PASS" {
		t.Fatalf("fresh skip status = %v, want PASS (%+v)", res.Output["status"], res.Output)
	}
	if verifyLine != "verify --json --if-fresh" {
		t.Fatalf("fresh skip verify CLI line = %q, want %q", verifyLine, "verify --json --if-fresh")
	}
	fv, ok := res.Output["final_verify"].(map[string]any)
	if !ok || fv["ok"] != true || fv["skipped"] != "fresh" {
		t.Fatalf("fresh skip final_verify = %+v, want ok=true skipped=fresh", res.Output["final_verify"])
	}

	// Must-pass: non-fresh full verify passes --if-fresh and omits skipped.
	fullRes, fullLine := runPhaseLoopVerifyCase(t, `printf '{"ok":true}\n'`)
	if fullRes.Output["status"] != "PASS" {
		t.Fatalf("full verify status = %v, want PASS (%+v)", fullRes.Output["status"], fullRes.Output)
	}
	if fullLine != "verify --json --if-fresh" {
		t.Fatalf("full verify CLI line = %q, want %q", fullLine, "verify --json --if-fresh")
	}
	fullFV, ok := fullRes.Output["final_verify"].(map[string]any)
	if !ok || fullFV["ok"] != true {
		t.Fatalf("full verify final_verify = %+v, want ok=true", fullRes.Output["final_verify"])
	}
	if skipped, has := fullFV["skipped"]; has && skipped != "" {
		t.Fatalf("unexpected skipped field on full verify: %+v", fullFV)
	}

	// Must-fail: failing verify --if-fresh escalates with structured step detail.
	failRes, failLine := runPhaseLoopVerifyCase(t, `printf '{"ok":false,"steps":[{"name":"go-test","ok":false,"detail":"TestBoom failed"}]}\n'; exit 1`)
	if failRes.Output["status"] != "ESCALATE" {
		t.Fatalf("fail verify status = %v, want ESCALATE (%+v)", failRes.Output["status"], failRes.Output)
	}
	if failLine != "verify --json --if-fresh" {
		t.Fatalf("fail verify CLI line = %q, want %q", failLine, "verify --json --if-fresh")
	}
	failFV, ok := failRes.Output["final_verify"].(map[string]any)
	if !ok || failFV["ok"] != false {
		t.Fatalf("fail verify final_verify = %+v, want ok=false", failRes.Output["final_verify"])
	}
	escs, _ := failRes.Output["escalations"].([]any)
	if len(escs) != 1 {
		t.Fatalf("expected 1 escalation, got %+v", escs)
	}
	reason, _ := escs[0].(map[string]any)["reason"].(string)
	if !strings.Contains(reason, "final fyr verify failed") || !strings.Contains(reason, "TestBoom failed") {
		t.Fatalf("escalation reason = %q, want final verify detail", reason)
	}
}

func runWorkflowScriptConcurrent(t *testing.T, script string, args map[string]any, opts workflowExecOpts) workflowRunResult {
	t.Helper()
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not installed")
	}
	absScript, err := filepath.Abs(script)
	if err != nil {
		t.Fatal(err)
	}
	rawArgs, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	harness := strings.Replace(
		pyWorkflowHarness,
		"return [await fn(item) for item in items]",
		"return list(await asyncio.gather(*(fn(item) for item in items)))",
		1,
	)
	if harness == pyWorkflowHarness {
		t.Fatal("failed to patch pyWorkflowHarness for concurrent parallel()")
	}
	cmd := exec.Command("python3", "-B", "-c", harness, absScript, string(rawArgs))
	if opts.workDir != "" {
		cmd.Dir = opts.workDir
	}
	ov := map[string]string{
		"FYR_WORKFLOW_MOCKS":       "",
		"FYR_TEST_CONVERSATION_ID": opts.conversationID,
		"FYR_EVAL_MODEL":           "",
		"PATH":                     opts.pathPrefix + string(os.PathListSeparator) + os.Getenv("PATH"),
		"HOME":                     opts.homeDir,
	}
	cmd.Env = overrideEnv(os.Environ(), ov)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s failed: %v\n%s", script, err, out)
	}
	var res workflowRunResult
	if err := json.Unmarshal(out, &res); err != nil {
		t.Fatalf("decode harness output for %s: %v\n%s", script, err, out)
	}
	return res
}

func runReleaseGateConcCase(t *testing.T, repo string, extraArgs map[string]any, targetPeak int) (workflowRunResult, int) {
	t.Helper()
	binDir := t.TempDir()
	concDir := filepath.Join(t.TempDir(), "conc")
	if err := os.MkdirAll(concDir, 0o755); err != nil {
		t.Fatal(err)
	}
	maxFile := filepath.Join(t.TempDir(), "max_conc.txt")

	writeFakeBin(t, binDir, "fyr", `case "$1" in
  models) printf '{"model":"claude-opus-5-5-high","family":"anthropic","subfamily":"opus","diversity_satisfied":"cross_family","reason":"primary"}\n' ;;
  metrics) printf '{"id":"ok"}\n' ;;
  *) echo "unexpected cmd: $*" >&2; exit 2 ;;
esac`)

	agyBody := `stage="reviewer"
prompt=""
while [ $# -gt 0 ]; do
  case "$1" in
    -p) prompt="$2"; shift 2 ;;
    *) shift ;;
  esac
done
case "$prompt" in
  *"security reviewer"*) stage="security" ;;
esac
python3 -B -c '
import os, sys, time
conc_dir, max_file, target = sys.argv[1], sys.argv[2], int(sys.argv[3])
marker = os.path.join(conc_dir, str(os.getpid()))
open(marker, "w").close()
try:
    deadline = time.monotonic() + 1.0
    peak = len(os.listdir(conc_dir))
    while peak < target and time.monotonic() < deadline:
        time.sleep(0.01)
        cur = len(os.listdir(conc_dir))
        if cur > peak:
            peak = cur
    if peak >= target:
        time.sleep(0.05)
        cur = len(os.listdir(conc_dir))
        if cur > peak:
            peak = cur
    with open(max_file, "a", encoding="utf-8") as fh:
        fh.write(f"{peak}\n")
finally:
    try:
        os.unlink(marker)
    except OSError:
        pass
' "` + concDir + `" "` + maxFile + `" "` + strconv.Itoa(targetPeak) + `"
if [ "$stage" = "security" ]; then
  printf '%s\n' '{"status":"SUCCESS","structured_output":{"stage":"security","agent":"security","status":"COMPLETE","verdict":"CLEAR","blocking":false,"artifact_path":".agents/scratch/agents/sec.md","not_examined":"none","summary":"sec ok"}}'
else
  printf '%s\n' '{"status":"SUCCESS","structured_output":{"stage":"reviewer","agent":"reviewer","status":"COMPLETE","verdict":"APPROVE","blocking":false,"artifact_path":".agents/scratch/agents/rev.md","not_examined":"none","summary":"rev ok"}}'
fi`
	writeFakeBin(t, binDir, "agy", agyBody)

	args := map[string]any{
		"base_ref":     "v1.0.0",
		"version":      "v9.9.0",
		"date":         "2026-12-28",
		"run_reviewer": true,
		"run_security": true,
		"run_verifier": false,
		"cross_family": true,
		"caller_model": "gemini-4-neon-high",
	}
	for k, v := range extraArgs {
		args[k] = v
	}
	res := runWorkflowScriptConcurrent(t, "workflows/release_gate.py", args, workflowExecOpts{
		workDir: repo, pathPrefix: binDir, homeDir: t.TempDir(),
	})

	rawConc, err := os.ReadFile(maxFile)
	if err != nil {
		t.Fatalf("read max_conc.txt: %v", err)
	}
	peak := 0
	for _, ln := range strings.Split(strings.TrimSpace(string(rawConc)), "\n") {
		if ln == "" {
			continue
		}
		n, err := strconv.Atoi(strings.TrimSpace(ln))
		if err != nil {
			t.Fatalf("parse concurrency %q: %v", ln, err)
		}
		if n > peak {
			peak = n
		}
	}
	return res, peak
}

func TestReleaseGateStageConcurrency(t *testing.T) {
	t.Parallel()
	// 102 files across 6 dirs -> 6 shards -> 12 stages (6 reviewer + 6 security).
	var files []string
	for d := 0; d < 6; d++ {
		for i := 0; i < 17; i++ {
			files = append(files, fmt.Sprintf("internal/p%d/f%d.go", d, i))
		}
	}
	repo := initTestGitRange(t, files)

	// Default MAX_CONCURRENT_STAGES reaches 6 and caps at 6 across 12 stages.
	res, peak := runReleaseGateConcCase(t, repo, nil, 6)
	if res.Output["gate_verdict"] != "SHIP" || len(res.Calls) != 0 {
		t.Fatalf("default want SHIP + 0 native calls, got verdict=%v calls=%d logs=%v", res.Output["gate_verdict"], len(res.Calls), res.Logs)
	}
	if res.Output["shard_count"] != float64(6) {
		t.Fatalf("shard_count = %v, want 6", res.Output["shard_count"])
	}
	stages, _ := res.Output["stages"].([]any)
	if len(stages) != 12 {
		t.Fatalf("len(stages) = %d, want 12", len(stages))
	}
	if peak != 6 {
		t.Fatalf("default peak concurrency = %d, want 6 (MAX_CONCURRENT_STAGES=6)", peak)
	}

	// Explicit max_concurrency override still caps stage concurrency below default.
	capRes, capPeak := runReleaseGateConcCase(t, repo, map[string]any{"max_concurrency": 2}, 2)
	if capRes.Output["gate_verdict"] != "SHIP" || len(capRes.Calls) != 0 {
		t.Fatalf("capped want SHIP + 0 native calls, got verdict=%v calls=%d", capRes.Output["gate_verdict"], len(capRes.Calls))
	}
	if capPeak > 2 {
		t.Fatalf("explicit max_concurrency=2 violated: peak = %d", capPeak)
	}
}
