package main

import (
	"database/sql"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kesokaj/fyr/internal/brain"
	"github.com/kesokaj/fyr/internal/gate"
	"github.com/kesokaj/fyr/internal/models"
	"github.com/kesokaj/fyr/internal/search"
)

func writeIntentJudgeStub(t *testing.T, binDir, body string) {
	t.Helper()
	script := "#!/bin/sh\n" +
		"if [ \"$1\" = \"models\" ]; then\n" +
		"  printf 'claude-opus-5-5-high\\tClaude Opus (High)\\nclaude-sonnet-5-5-high\\tClaude Sonnet (High)\\n'\n" +
		"  exit 0\n" +
		"fi\n" +
		"if [ \"$1\" = \"-p\" ] && [ \"$2\" = \"/usage\" ]; then\n" +
		"  printf 'Claude and GPT models\\tWeekly Limit Remaining\\t60%%\\tx\\nClaude and GPT models\\tFive Hour Limit Remaining\\t80%%\\tx\\n'\n" +
		"  exit 0\n" +
		"fi\n" +
		"if [ \"$1\" = \"-p\" ]; then\n" +
		"  " + body + "\n" +
		"fi\n" +
		"exit 1\n"
	writeCLITestFile(t, filepath.Join(binDir, "agy"), script)
	if err := os.Chmod(filepath.Join(binDir, "agy"), 0o755); err != nil {
		t.Fatalf("chmod agy: %v", err)
	}
}

func TestVerbCheckIntentExitsJSONTextCacheAndGuards(t *testing.T) {
	repo := initCLITestRepo(t)
	home := t.TempDir()
	binDir := t.TempDir()
	setTestHomeWithAuth(t, home, true)
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	writeCLITestFile(t, filepath.Join(repo, "main.go"), "package main\n\nfunc Sub(a, b int) int { return a - b }\n\nfunc main() {}\n")

	// 1. Exit 0 (ALIGNED), --json, stamp written, metrics recorded.
	writeIntentJudgeStub(t, binDir, `printf '{"verdict":"ALIGNED","confidence":"high","summary":"matches sub goal","drifts":[],"course_correction":""}\n'; exit 0`)
	outStr, errStr, code := runCLIWithErr(
		"check-intent", "--home", home, "--dir", repo,
		"--intent", "Implement Sub in main.go",
		"--worker-model", "gemini-4-carbon-high", "--worker-session", "conv-ci-1", "--json",
	)
	if code != 0 {
		t.Fatalf("ALIGNED --json exit=%d, want 0; out=%s err=%s", code, outStr, errStr)
	}
	var rep gate.CheckIntentReport
	if err := json.Unmarshal([]byte(outStr), &rep); err != nil {
		t.Fatalf("invalid json: %v\n%s", err, outStr)
	}
	if !rep.OK || rep.Verdict != "ALIGNED" || rep.Cached || rep.StampPath == "" || rep.Model != "claude-opus-5-5-high" {
		t.Fatalf("unexpected ALIGNED report: %+v", rep)
	}
	rows := queryJudgeVerdictsT(t, home, repo)
	if len(rows) != 1 || rows[0].Verdict != "PASS" || rows[0].Target != "intent:main" || rows[0].WorkerModel != "gemini-4-carbon-high" || rows[0].WorkerSessionID != "conv-ci-1" {
		t.Fatalf("unexpected metrics judge_verdicts rows: %+v", rows)
	}

	// 2. Cache hit must NOT invoke agy at all; swap stub agy to exit 99 to prove cache hit.
	writeCLITestFile(t, filepath.Join(binDir, "agy"), "#!/bin/sh\necho 'cache hit should not call agy' >&2\nexit 99\n")
	_ = os.Chmod(filepath.Join(binDir, "agy"), 0o755)
	outStr, errStr, code = runCLIWithErr("check-intent", "--home", home, "--dir", repo, "--intent", "Implement Sub in main.go", "--json")
	if code != 0 {
		t.Fatalf("cached --json exit=%d, want 0; out=%s err=%s", code, outStr, errStr)
	}
	var cachedRep gate.CheckIntentReport
	if err := json.Unmarshal([]byte(outStr), &cachedRep); err != nil || !cachedRep.OK || !cachedRep.Cached {
		t.Fatalf("expected cached hit, got err=%v rep=%+v", err, cachedRep)
	}

	// Restore agy stub; --force bypasses cache and --tier flash is a deprecated no-op warning on stderr.
	writeIntentJudgeStub(t, binDir, `printf '{"verdict":"ALIGNED","confidence":"high","summary":"matches sub goal","drifts":[],"course_correction":""}\n'; exit 0`)
	outStr, errStr, code = runCLIWithErr("check-intent", "--home", home, "--dir", repo, "--intent", "Implement Sub in main.go", "--tier", "flash", "--force")
	if code != 0 {
		t.Fatalf("text --force --tier flash exit=%d, want 0; out=%s err=%s", code, outStr, errStr)
	}
	assertNotJSON(t, "check-intent ALIGNED text", outStr)
	if !strings.Contains(outStr, "check-intent: ALIGNED") || !strings.Contains(outStr, "claude-opus-5-5-high") {
		t.Fatalf("unexpected text output:\n%s", outStr)
	}
	errLines := strings.Split(strings.TrimSpace(errStr), "\n")
	if len(errLines) != 1 || !strings.Contains(strings.ToLower(errLines[0]), "deprecated") || !strings.Contains(errLines[0], "--tier") {
		t.Fatalf("expected 1-line --tier deprecation warning on stderr, got %q", errStr)
	}

	// 3. Exit 1 (DRIFT) text output and (BLOCKED) --json output.
	writeIntentJudgeStub(t, binDir, `printf '{"verdict":"DRIFT","confidence":"high","summary":"wrong math","drifts":["used subtraction"],"course_correction":"use addition"}\n'; exit 0`)
	outStr, errStr, code = runCLIWithErr("check-intent", "--home", home, "--dir", repo, "--intent", "Implement Add", "--force")
	if code != 1 {
		t.Fatalf("DRIFT text exit=%d, want 1; out=%s err=%s", code, outStr, errStr)
	}
	assertNotJSON(t, "check-intent DRIFT text", outStr)
	for _, want := range []string{"check-intent: DRIFT", "summary: wrong math", "drift: used subtraction", "course-correction: use addition"} {
		if !strings.Contains(outStr, want) {
			t.Errorf("DRIFT text missing %q:\n%s", want, outStr)
		}
	}

	writeIntentJudgeStub(t, binDir, `printf '{"verdict":"ALIGNED","unknown_extra":true}\n'; exit 0`)
	outStr, errStr, code = runCLIWithErr("check-intent", "--home", home, "--dir", repo, "--intent", "Implement Add", "--force", "--json")
	if code != 1 {
		t.Fatalf("BLOCKED --json exit=%d, want 1; out=%s err=%s", code, outStr, errStr)
	}
	var blockedRep gate.CheckIntentReport
	if err := json.Unmarshal([]byte(outStr), &blockedRep); err != nil || blockedRep.OK || blockedRep.Verdict != "BLOCKED" {
		t.Fatalf("expected BLOCKED json, got err=%v rep=%+v out=%s", err, blockedRep, outStr)
	}

	// 4. Branch mode (--base / --target) skips working-tree stamp IO.
	runGitCLI(t, repo, "checkout", "-b", "feat-branch")
	writeCLITestFile(t, filepath.Join(repo, "feat.go"), "package main\n\nfunc Feat() int { return 42 }\n")
	runGitCLI(t, repo, "add", "feat.go")
	runGitCLI(t, repo, "commit", "-m", "add feat")
	runGitCLI(t, repo, "checkout", "main")
	writeIntentJudgeStub(t, binDir, `printf '{"verdict":"ALIGNED","confidence":"high","summary":"branch matches","drifts":[],"course_correction":""}\n'; exit 0`)
	outStr, errStr, code = runCLIWithErr("check-intent", "--home", home, "--dir", repo, "--base", "main", "--target", "feat-branch", "--lease", "feat.go", "--intent", "Add Feat", "--json")
	if code != 0 {
		t.Fatalf("branch ALIGNED exit=%d; out=%s err=%s", code, outStr, errStr)
	}
	var branchRep gate.CheckIntentReport
	if err := json.Unmarshal([]byte(outStr), &branchRep); err != nil || !branchRep.OK || branchRep.StampPath != "" || branchRep.Cached {
		t.Fatalf("unexpected branch report: err=%v rep=%+v", err, branchRep)
	}

	// 5. Exit 2 usage errors, refusals, missing OAuth, symlink intent-file.
	outside := filepath.Join(t.TempDir(), "outside.txt")
	writeCLITestFile(t, outside, "outside goal\n")
	symIntent := filepath.Join(t.TempDir(), "sym-intent.txt")
	if err := os.Symlink(outside, symIntent); err == nil {
		if _, _, c := runCLIWithErr("check-intent", "--home", home, "--dir", repo, "--intent-file", symIntent); c != 2 {
			t.Errorf("symlink intent-file exit=%d, want 2", c)
		}
	}
	for name, args := range map[string][]string{
		"positional":            {"check-intent", "--home", home, "--dir", repo, "extra"},
		"unknown flag":          {"check-intent", "--home", home, "--dir", repo, "--bogus"},
		"intent and file both":  {"check-intent", "--home", home, "--dir", repo, "--intent", "a", "--intent-file", outside},
		"empty intent":          {"check-intent", "--home", home, "--dir", repo, "--intent", "  "},
		"empty tier":            {"check-intent", "--home", home, "--dir", repo, "--intent", "ok", "--tier", ""},
		"invalid tier":          {"check-intent", "--home", home, "--dir", repo, "--intent", "ok", "--tier", "light"},
		"missing intent anchor": {"check-intent", "--home", home, "--dir", repo},
	} {
		if o, e, c := runCLIWithErr(args...); c != 2 {
			t.Errorf("%s: exit=%d, want 2 (out=%q err=%q)", name, c, o, e)
		}
	}

	noAuthHome := t.TempDir()
	setTestHomeWithAuth(t, noAuthHome, false)
	if o, e, c := runCLIWithErr("check-intent", "--home", noAuthHome, "--dir", repo, "--intent", "Implement Sub", "--force"); c != 2 || !strings.Contains(e, "OAuth") {
		t.Errorf("missing OAuth: exit=%d, want 2; out=%q err=%q", c, o, e)
	}
}

func TestVerbCheckIntentRealHomeGuard(t *testing.T) {
	guardHome(t, "")
	out, err := guardFor(t, "check-intent", "--intent", "do work")
	if !isGuardRefusal(err, out) {
		t.Fatalf("check-intent without --home on dev build: err=%v out=%q, want BUG-507 exit 2", err, out)
	}
}

func TestVerbCheckIntentSearchAndBrainLookups(t *testing.T) {
	repo := initCLITestRepo(t)
	home := t.TempDir()
	binDir := t.TempDir()
	setTestHomeWithAuth(t, home, true)
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	if err := search.Index(search.Options{Dir: repo, Home: home}, io.Discard); err != nil {
		t.Fatalf("search.Index: %v", err)
	}
	sdbPath := filepath.Join(repo, ".agents", "scratch", "search.db")
	db, err := sql.Open("sqlite", search.DSN(sdbPath))
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`INSERT INTO vet_history(conversation_id, turn_num, intent, gate, score, raw_prompt, improved_prompt, present_anchors, missing_anchors, suggested_skills, pivot_files, subtask_count, directive, duration_ms, timed_out, injected_bytes, created_at) VALUES
		('conv-vet-1', 1, 'TASK', 'PROCEED', 90, 'Implement Add in main.go', '[VET] keep pure', 'target', '', 'golang', 'main.go', 1, 'PROCEED', 10, 0, 100, 1000),
		('conv-vet-1', 2, 'APPROVAL', 'PROCEED', 90, 'go all approved', '', '', '', '', '', 0, 'PASS_THROUGH', 5, 0, 20, 2000)`)
	if err != nil {
		t.Fatal(err)
	}
	_ = db.Close()

	writeCLITestFile(t, filepath.Join(repo, "main.go"), "package main\n\nfunc Add(a, b int) int { return a + b }\n\nfunc main() {}\n")
	writeIntentJudgeStub(t, binDir, `case "$2" in
  *"go all approved"*)
    printf '{"verdict":"DRIFT","confidence":"high","summary":"received approval turn instead of task turn","drifts":["wrong turn"],"course_correction":"pick turn 1"}\n'; exit 0 ;;
  *"Plan Add Helper"*)
    printf '{"verdict":"ALIGNED","confidence":"high","summary":"saw brain plan anchor","drifts":[],"course_correction":""}\n'; exit 0 ;;
  *"Implement Add in main.go"*)
    printf '{"verdict":"ALIGNED","confidence":"high","summary":"saw vet_history turn 1","drifts":[],"course_correction":""}\n'; exit 0 ;;
esac
printf '{"verdict":"BLOCKED","confidence":"low","summary":"unexpected prompt anchor","drifts":[],"course_correction":""}\n'; exit 0`)

	// 1. Lookup by explicit --conv skips Turn-2 APPROVAL and recovers Turn-1 actionable prompt.
	outStr, errStr, code := runCLIWithErr("check-intent", "--home", home, "--dir", repo, "--conv", "conv-vet-1", "--json")
	if code != 0 {
		t.Fatalf("--conv lookup failed: code=%d out=%s err=%s", code, outStr, errStr)
	}
	var vetRep gate.CheckIntentReport
	if err := json.Unmarshal([]byte(outStr), &vetRep); err != nil || !vetRep.OK || vetRep.Summary != "saw vet_history turn 1" {
		t.Fatalf("unexpected vet_history report: err=%v rep=%+v", err, vetRep)
	}

	// 2. Auto-discovery when --conv is omitted + unknown --conv refuses exit 2.
	outStr, errStr, code = runCLIWithErr("check-intent", "--home", home, "--dir", repo, "--force", "--json")
	if code != 0 {
		t.Fatalf("auto vet_history lookup failed: code=%d out=%s err=%s", code, outStr, errStr)
	}
	var autoRep gate.CheckIntentReport
	if err := json.Unmarshal([]byte(outStr), &autoRep); err != nil || !autoRep.OK || autoRep.Summary != "saw vet_history turn 1" {
		t.Fatalf("unexpected auto vet_history report: err=%v rep=%+v", err, autoRep)
	}
	if _, _, c := runCLIWithErr("check-intent", "--home", home, "--dir", repo, "--conv", "conv-unknown", "--force"); c != 2 {
		t.Fatalf("unknown --conv exit=%d, want 2", c)
	}

	// 3. Lookup via --plan PLAN-* in brain.db under c.home.
	planID := "PLAN-2026-11-29-0100-cli-intent"
	if _, err := brain.Add(brain.Options{Home: home, Dir: repo}, brain.AddInput{
		Kind:  "plan",
		ID:    planID,
		Title: "Plan Add Helper",
		Body:  strings.NewReader("# Plan Add Helper\n\n- [ ] Implement Add in main.go\n"),
	}); err != nil {
		t.Fatalf("brain.Add: %v", err)
	}
	outStr, errStr, code = runCLIWithErr("check-intent", "--home", home, "--dir", repo, "--plan", planID, "--force", "--json")
	if code != 0 {
		t.Fatalf("--plan lookup failed: code=%d out=%s err=%s", code, outStr, errStr)
	}
	var planRep gate.CheckIntentReport
	if err := json.Unmarshal([]byte(outStr), &planRep); err != nil || !planRep.OK || planRep.Summary != "saw brain plan anchor" {
		t.Fatalf("unexpected --plan report: err=%v rep=%+v", err, planRep)
	}
	if _, _, c := runCLIWithErr("check-intent", "--home", home, "--dir", repo, "--plan", "PLAN-2026-11-29-9999-missing", "--force"); c != 2 {
		t.Fatalf("missing --plan exit=%d, want 2", c)
	}
}

func TestVerbCheckIntentDeprecatedTierAndPolicyRefusal(t *testing.T) {
	repo := initCLITestRepo(t)
	home := t.TempDir()
	binDir := t.TempDir()
	setTestHomeWithAuth(t, home, true)
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	writeCLITestFile(t, filepath.Join(repo, "main.go"), "package main\n\nfunc Sub(a, b int) int { return a - b }\n\nfunc main() {}\n")
	writeIntentJudgeStub(t, binDir, `printf '{"verdict":"ALIGNED","confidence":"high","summary":"ok","drifts":[],"course_correction":""}\n'; exit 0`)

	// --tier flash --json emits clean JSON on stdout and 1-line deprecation warning on stderr.
	outStr, errStr, code := runCLIWithErr("check-intent", "--home", home, "--dir", repo, "--intent", "Implement Sub", "--tier", "flash", "--force", "--json")
	if code != 0 {
		t.Fatalf("--tier flash --json exit=%d, want 0; out=%q err=%q", code, outStr, errStr)
	}
	var rep gate.CheckIntentReport
	if err := json.Unmarshal([]byte(outStr), &rep); err != nil || !rep.OK {
		t.Fatalf("expected valid JSON report, got err=%v rep=%+v out=%q", err, rep, outStr)
	}
	if !strings.Contains(strings.ToLower(errStr), "deprecated") || !strings.Contains(errStr, "--tier") {
		t.Fatalf("expected --tier deprecation warning on stderr with --json, got %q", errStr)
	}

	// Omitting --tier produces no deprecation warning on stderr.
	_, errStr, code = runCLIWithErr("check-intent", "--home", home, "--dir", repo, "--intent", "Implement Sub", "--force", "--json")
	if code != 0 || strings.Contains(strings.ToLower(errStr), "deprecated") {
		t.Fatalf("without --tier: code=%d err=%q", code, errStr)
	}

	// Strict policy refuses blocked explicit --model values with exit 2.
	if err := models.SavePolicy(home, models.Policy{
		DisabledFamilies: []string{"anthropic", "other"},
		DisabledModels:   []string{"gemini-3*"},
		AllowedModels:    []string{"gemini-4-*"},
		FailoverPolicy:   "warn",
		DiversityMode:    "cross_subfamily",
		QuotaShedding:    models.QuotaSheddingPolicy{SoftHeadroomPct: 40, HardHeadroomPct: 20},
	}); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"pro", "claude-opus-5-5-high", "gemini-3.1-pro-high", "gemini-pro-orchestrator-neon"} {
		if o, e, c := runCLIWithErr("check-intent", "--home", home, "--dir", repo, "--intent", "Implement Sub", "--model", bad, "--force"); c != 2 {
			t.Errorf("--model %q exit=%d, want 2 (out=%q err=%q)", bad, c, o, e)
		}
	}
}
