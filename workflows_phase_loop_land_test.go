package fyr

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestV910WorkflowsPhaseLoopLandJudgeTrailLeaseAndDynamicFamily(t *testing.T) {
	t.Parallel()
	t.Run("phase_loop refuses .agents/trail.jsonl lease patterns and allows safe globs", func(t *testing.T) {
		for _, bad := range []string{
			".agents/trail.jsonl", "./.agents/trail.jsonl", ".agents/./trail.jsonl", ".agents//trail.jsonl",
			".agents/./**", ".AGENTS/trail.jsonl", ".AGENTS/./trail.jsonl", ".agents/TRAIL.JSONL",
			".AGENTS", ".AGENTS/", ".AGENTS/**",
			".agents/trail.*", ".agents/*", ".agents/**", ".agents", ".agents/", "**", "**/*.jsonl",
		} {
			errOut := runWorkflowScriptExpectError(t, "workflows/phase_loop.py", map[string]any{
				"dry_run": true,
				"slices":  []map[string]any{{"id": "s1", "goal": "g1", "files": []string{bad}}},
			})
			if !strings.Contains(errOut, "trail.jsonl") {
				t.Fatalf("lease %q: expected trail.jsonl refusal, got:\n%s", bad, errOut)
			}
		}
		okDry := runWorkflowScript(t, "workflows/phase_loop.py", map[string]any{
			"dry_run": true,
			"slices": []map[string]any{
				{"id": "s1", "goal": "g1", "files": []string{"docs/**", ".agents/rules/**", "*.go"}},
			},
		})
		if okDry.Output["status"] != "DRY_RUN" {
			t.Fatalf("safe leases rejected: %+v", okDry.Output)
		}
	})

	t.Run("phase_loop passes judge and worker flags to gate and extracts structured land failure detail", func(t *testing.T) {
		binDir, workDir, homeDir := t.TempDir(), t.TempDir(), t.TempDir()
		logFile := filepath.Join(workDir, "fyr.log")
		recFile := filepath.Join(workDir, "record_run.json")
		fakeFyr := `echo "$*" >> ` + logFile + `
case "$1" in
  models) printf '{"allowed":true,"model":"%s"}\n' "$4" ;;
  gate) printf '{"ok":true,"findings":[],"judgeVerdict":"PASS"}\n' ;;
  land) printf '{"ok":false,"branch":"%s","verify":{"ok":false,"steps":[{"name":"go-test","ok":false,"detail":"TestFoo failed"}]}}\n' "$2"; exit 1 ;;
  metrics) cat > ` + recFile + `; printf '{"id":"ok"}\n' ;;
  *) echo "unexpected cmd: $*" >&2; exit 2 ;;
esac`
		writeFakeBin(t, binDir, "fyr", fakeFyr)
		res := runWorkflowScriptWithOpts(t, "workflows/phase_loop.py", map[string]any{
			"plan_id": "PLAN-v910", "phase_name": "Wave 4", "date": "2026-11-23",
			"exec_cli": true, "cross_family": true, "judge_model": "claude-opus-5-5-high",
			"worker_model": "gemini-4-carbon-high", "worker_session": "conv-w1",
			"slices": []map[string]any{{
				"id": "s1", "goal": "g1", "files": []string{"internal/a/**"},
				"judge_criterion": "check s1", "branch": "work/s1",
			}},
		}, workflowExecOpts{
			workDir: workDir, pathPrefix: binDir, homeDir: homeDir,
			rawMocks: map[string]any{
				"builder:s1": map[string]any{"status": "DONE", "branch": "work/s1", "commit": "111aaaa", "files_changed": []string{"internal/a/a.go"}, "verify_ok": true},
			},
		})
		if res.Output["status"] != "ESCALATE" {
			t.Fatalf("expected ESCALATE on land fail, got %+v", res.Output)
		}
		escs, _ := res.Output["escalations"].([]any)
		if len(escs) != 1 {
			t.Fatalf("expected 1 escalation, got %+v", escs)
		}
		reason, _ := escs[0].(map[string]any)["reason"].(string)
		if strings.Contains(reason, "unknown") || !strings.Contains(reason, "go-test") || !strings.Contains(reason, "TestFoo failed") {
			t.Fatalf("expected structured verify step failure detail, got %q", reason)
		}
		rawLog, err := os.ReadFile(logFile)
		if err != nil {
			t.Fatalf("read fyr.log: %v", err)
		}
		logText := string(rawLog)
		var gateLine, landLine string
		for _, ln := range strings.Split(strings.TrimSpace(logText), "\n") {
			if strings.HasPrefix(ln, "gate ") {
				gateLine = ln
			}
			if strings.HasPrefix(ln, "land ") {
				landLine = ln
			}
		}
		for _, want := range []string{"--judge check s1", "--judge-model claude-opus-5-5-high", "--worker-model gemini-4-carbon-high", "--worker-session conv-w1"} {
			if !strings.Contains(gateLine, want) {
				t.Errorf("gate CLI line missing %q:\n%s", want, gateLine)
			}
		}
		for _, forbidden := range []string{"--judge", "--judge-model", "--worker-model", "--worker-session"} {
			if strings.Contains(landLine, forbidden) {
				t.Errorf("land CLI line unexpectedly contains %q (judge must run once in gate):\n%s", forbidden, landLine)
			}
		}
		rawRec, err := os.ReadFile(recFile)
		if err != nil {
			t.Fatalf("expected phase_loop to emit metrics record-run: %v\nlog:\n%s", err, logText)
		}
		var row map[string]any
		if err := json.Unmarshal(rawRec, &row); err != nil || row["kind"] != "phase_loop" || row["status"] != "ESCALATE" {
			t.Fatalf("unexpected record-run payload: err=%v row=%+v raw=%s", err, row, rawRec)
		}
	})

	t.Run("phase_loop land=false with judge_criterion still runs fyr gate --judge without calling land", func(t *testing.T) {
		binDir, workDir, homeDir := t.TempDir(), t.TempDir(), t.TempDir()
		logFile := filepath.Join(workDir, "fyr.log")
		fakeFyr := `echo "$*" >> ` + logFile + `
case "$1" in
  models) printf '{"allowed":true,"model":"%s"}\n' "$4" ;;
  gate) printf '{"ok":true,"findings":[],"judgeVerdict":"PASS"}\n' ;;
  metrics) printf '{"id":"ok"}\n' ;;
  *) echo "unexpected cmd: $*" >&2; exit 2 ;;
esac`
		writeFakeBin(t, binDir, "fyr", fakeFyr)
		res := runWorkflowScriptWithOpts(t, "workflows/phase_loop.py", map[string]any{
			"plan_id": "PLAN-noland", "phase_name": "Wave 5", "date": "2026-11-23",
			"exec_cli": true, "cross_family": true, "land": false,
			"judge_model": "claude-opus-5-5-high", "worker_model": "gemini-4-carbon-high", "worker_session": "conv-nl1",
			"slices": []map[string]any{{
				"id": "s1", "goal": "g1", "files": []string{"internal/a/**"},
				"judge_criterion": "check no-land judge", "branch": "work/s1",
			}},
		}, workflowExecOpts{
			workDir: workDir, pathPrefix: binDir, homeDir: homeDir,
			rawMocks: map[string]any{
				"builder:s1": map[string]any{"status": "DONE", "branch": "work/s1", "commit": "111aaaa", "files_changed": []string{"internal/a/a.go"}, "verify_ok": true},
			},
		})
		if res.Output["status"] != "PASS" {
			t.Fatalf("land=false status = %v, want PASS (%+v)", res.Output["status"], res.Output)
		}
		if landed, _ := res.Output["landed"].([]any); len(landed) != 0 {
			t.Fatalf("land=false unexpectedly landed slices: %+v", landed)
		}
		rawLog, err := os.ReadFile(logFile)
		if err != nil {
			t.Fatalf("read fyr.log: %v", err)
		}
		var gateLine string
		for _, ln := range strings.Split(strings.TrimSpace(string(rawLog)), "\n") {
			if strings.HasPrefix(ln, "land ") {
				t.Errorf("land=false unexpectedly invoked fyr land:\n%s", ln)
			}
			if strings.HasPrefix(ln, "gate ") {
				gateLine = ln
			}
		}
		for _, want := range []string{"--judge check no-land judge", "--judge-model claude-opus-5-5-high", "--worker-model gemini-4-carbon-high", "--worker-session conv-nl1"} {
			if !strings.Contains(gateLine, want) {
				t.Errorf("land=false gate CLI line missing %q:\n%s", want, gateLine)
			}
		}
	})

	t.Run("review_parallel and release_gate dynamic caller_family anthropic picks gemini and records run", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			script string
			args   map[string]any
			agyOut string
			kind   string
		}{
			{
				name:   "review_parallel anthropic caller picks gemini",
				script: "workflows/review_parallel.py",
				args: map[string]any{
					"scope_text": "git diff HEAD", "lenses": []string{"code"},
					"cross_family": true, "caller_model": "claude-opus-5-5-high", "exec_cli": true,
				},
				agyOut: `{"conversation_id":"r1","status":"SUCCESS","denied_actions":[],"structured_output":{"lens":"code","agent":"reviewer","verdict":"APPROVE","artifact_path":".agents/scratch/agents/reviewer-today-worktree-code.md","high_findings":0,"summary":"gemini review ok"}}`,
				kind:   "review_parallel",
			},
			{
				name:   "release_gate anthropic caller picks gemini",
				script: "workflows/release_gate.py",
				args: map[string]any{
					"base_ref": "v9.9.0", "run_reviewer": true, "run_security": false, "run_verifier": false,
					"cross_family": true, "caller_family": "anthropic", "exec_cli": true,
				},
				agyOut: `{"conversation_id":"p1","status":"SUCCESS","denied_actions":[],"structured_output":{"stage":"reviewer","agent":"reviewer","status":"COMPLETE","verdict":"APPROVE","blocking":false,"artifact_path":".agents/scratch/agents/reviewer-today-release-candidate.md","not_examined":"none","summary":"gemini release ok"}}`,
				kind:   "release_gate",
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				binDir, workDir, homeDir := t.TempDir(), t.TempDir(), t.TempDir()
				recFile := filepath.Join(workDir, "rec.json")
				fyrBody := `if [ "$1" = "models" ]; then
  case " $* " in *" --caller-family anthropic "*) ;; *) echo "missing --caller-family anthropic: $*" >&2; exit 2 ;; esac
  printf '{"model":"gemini-4-carbon-high","reason":"cross-family gemini"}\n'
  exit 0
fi
if [ "$1" = "metrics" ] && [ "$2" = "record-run" ]; then
  cat > ` + recFile + `
  printf '{"id":"ok"}\n'
  exit 0
fi
exit 2`
				agyBody := `case " $* " in *" --model gemini-4-carbon-high "*) ;; *) echo "wrong model: $*" >&2; exit 3 ;; esac
printf '%s\n' '` + tc.agyOut + `'`
				writeFakeBin(t, binDir, "fyr", fyrBody)
				writeFakeBin(t, binDir, "agy", agyBody)
				res := runWorkflowScriptWithOpts(t, tc.script, tc.args, workflowExecOpts{
					workDir: workDir, pathPrefix: binDir, homeDir: homeDir,
				})
				routing, _ := res.Output["model_routing"].(map[string]any)
				if routing["enabled"] != true || routing["model"] != "gemini-4-carbon-high" {
					t.Fatalf("expected gemini cross-family for anthropic caller, got routing=%+v calls=%+v", routing, res.Calls)
				}
				if len(res.Calls) != 0 {
					t.Fatalf("expected 0 fallback native calls, got %+v", res.Calls)
				}
				rawRec, err := os.ReadFile(recFile)
				if err != nil {
					t.Fatalf("expected %s to emit metrics record-run: %v", tc.script, err)
				}
				var row map[string]any
				if err := json.Unmarshal(rawRec, &row); err != nil || row["kind"] != tc.kind {
					t.Fatalf("unexpected record-run row: err=%v row=%+v", err, row)
				}
			})
		}

		// Must-fail side: anthropic caller receiving same-family claude pick skips agy and falls back.
		binDir, workDir, homeDir := t.TempDir(), t.TempDir(), t.TempDir()
		writeFakeBin(t, binDir, "fyr", `if [ "$1" = "models" ]; then printf '{"model":"claude-opus-5-5-high","fallback_reason":"gemini pool low"}\n'; exit 0; fi; exit 1`)
		writeFakeBin(t, binDir, "agy", `echo "must not spawn same-family agy" >&2; exit 99`)
		fb := runWorkflowScriptWithOpts(t, "workflows/review_parallel.py", map[string]any{
			"scope_text": "git diff HEAD", "lenses": []string{"code"},
			"cross_family": true, "caller_family": "anthropic",
		}, workflowExecOpts{workDir: workDir, pathPrefix: binDir, homeDir: homeDir})
		if routing, _ := fb.Output["model_routing"].(map[string]any); routing["enabled"] != false || routing["source"] != "fallback-anthropic" || len(fb.Calls) != 1 {
			t.Fatalf("same-family anthropic pick must fall back to native pro: routing=%+v calls=%+v", routing, fb.Calls)
		}
	})
}

func TestWorkflowPhaseLoopPreservesTrailingSlashDirectoryLease(t *testing.T) {
	t.Parallel()
	binDir, workDir, homeDir := t.TempDir(), t.TempDir(), t.TempDir()
	logFile := filepath.Join(workDir, "fyr.log")
	fakeFyr := `echo "$*" >> ` + logFile + `
case "$1" in
  gate) printf '{"ok":true,"findings":[]}\n' ;;
  land) printf '{"ok":true,"branch":"%s","landCommit":"deadbeef"}\n' "$2" ;;
  verify) printf '{"ok":true}\n' ;;
  metrics) printf '{"id":"ok"}\n' ;;
  *) echo "unexpected cmd: $*" >&2; exit 2 ;;
esac`
	writeFakeBin(t, binDir, "fyr", fakeFyr)

	res := runWorkflowScriptWithOpts(t, "workflows/phase_loop.py", map[string]any{
		"phase_name": "Trailing Slash Lease",
		"exec_cli":   true,
		"slices": []map[string]any{
			{"id": "s1", "goal": "g1", "files": []string{"internal/alpha/", "internal/beta//"}, "branch": "work/s1"},
		},
	}, workflowExecOpts{
		workDir: workDir, pathPrefix: binDir, homeDir: homeDir,
		rawMocks: map[string]any{
			"builder:s1": map[string]any{
				"status": "DONE", "branch": "work/s1", "commit": "111aaaa",
				"files_changed": []string{"internal/alpha/a.go", "internal/beta/sub/b.go"}, "verify_ok": true,
			},
		},
	})
	if res.Output["status"] != "PASS" {
		t.Fatalf("status = %v, want PASS (%+v)", res.Output["status"], res.Output)
	}
	rawLog, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatalf("read fyr log: %v", err)
	}
	logText := string(rawLog)
	for _, want := range []string{"gate work/s1", "land work/s1"} {
		found := false
		for _, ln := range strings.Split(strings.TrimSpace(logText), "\n") {
			if strings.HasPrefix(ln, want) {
				found = true
				if !strings.Contains(ln, "--lease internal/alpha/") || !strings.Contains(ln, "--lease internal/beta/") {
					t.Errorf("%s dropped trailing slash on directory lease:\n%s", want, ln)
				}
			}
		}
		if !found {
			t.Errorf("missing %q line in log:\n%s", want, logText)
		}
	}

	// Must-fail: sibling prefix outside trailing-slash dir escalates immediately.
	badRes := runWorkflowScriptWithOpts(t, "workflows/phase_loop.py", map[string]any{
		"phase_name": "Trailing Slash Escape",
		"slices": []map[string]any{
			{"id": "s1", "goal": "g1", "files": []string{"internal/alpha/"}, "branch": "work/s1"},
		},
	}, workflowExecOpts{
		rawMocks: map[string]any{
			"builder:s1": map[string]any{
				"status": "DONE", "branch": "work/s1", "commit": "111aaaa",
				"files_changed": []string{"internal/alpha2/a.go"}, "verify_ok": true,
			},
		},
	})
	if badRes.Output["status"] != "ESCALATE" || len(badRes.Calls) != 1 {
		t.Fatalf("sibling prefix must ESCALATE in 1 turn, got status=%v calls=%d", badRes.Output["status"], len(badRes.Calls))
	}

	// Overlap detection for trailing-slash dirs vs nested files and disjoint siblings.
	errOut := runWorkflowScriptExpectError(t, "workflows/phase_loop.py", map[string]any{
		"dry_run": true,
		"slices": []map[string]any{
			{"id": "s1", "goal": "g1", "files": []string{"internal/alpha/"}},
			{"id": "s2", "goal": "g2", "files": []string{"internal/alpha/sub.go"}},
		},
	})
	if !strings.Contains(errOut, "overlapping files lease") {
		t.Fatalf("expected overlapping files lease for trailing-slash dir vs nested file, got:\n%s", errOut)
	}
	disjoint := runWorkflowScript(t, "workflows/phase_loop.py", map[string]any{
		"dry_run": true,
		"slices": []map[string]any{
			{"id": "s1", "goal": "g1", "files": []string{"internal/alpha/"}},
			{"id": "s2", "goal": "g2", "files": []string{"internal/alpha2/"}},
		},
	})
	if disjoint.Output["status"] != "DRY_RUN" {
		t.Fatalf("disjoint trailing-slash dirs failed dry_run: %+v", disjoint.Output)
	}
}

func TestWorkflowScriptsPhaseLoopLandIntentCLI(t *testing.T) {
	t.Parallel()
	setupFakeFyr := func(t *testing.T, checkIntentBody string) (binDir, workDir, homeDir, logFile, capFile string) {
		t.Helper()
		binDir, workDir, homeDir = t.TempDir(), t.TempDir(), t.TempDir()
		logFile = filepath.Join(workDir, "fyr.log")
		capFile = filepath.Join(workDir, "check_intent.jsonl")
		fakeFyr := `echo "$*" >> ` + logFile + `
case "$1" in
  models) printf '{"allowed":true,"model":"%s"}\n' "$4" ;;
  gate) printf '{"ok":true,"findings":[]}\n' ;;
  check-intent)
    python3 -B -c 'import json,os,sys
cap_path, args = sys.argv[1], sys.argv[2:]
rec = {"args": args, "file_body": None}
if "--intent-file" in args:
    p = args[args.index("--intent-file") + 1]
    rec["file_exists"] = os.path.isfile(p)
    if rec["file_exists"]:
        with open(p, "r", encoding="utf-8") as fh:
            rec["file_body"] = fh.read()
with open(cap_path, "a", encoding="utf-8") as out:
    out.write(json.dumps(rec) + "\n")
' "` + capFile + `" "$@"
    ` + checkIntentBody + ` ;;
  land) printf '{"ok":true,"branch":"%s","landCommit":"deadbeef"}\n' "$2" ;;
  verify) printf '{"ok":true}\n' ;;
  metrics) printf '{"id":"ok"}\n' ;;
  *) echo "unexpected cmd: $*" >&2; exit 2 ;;
esac`
		writeFakeBin(t, binDir, "fyr", fakeFyr)
		return binDir, workDir, homeDir, logFile, capFile
	}

	readCaptures := func(t *testing.T, capFile string) []struct {
		Args       []string `json:"args"`
		FileExists bool     `json:"file_exists"`
		FileBody   string   `json:"file_body"`
	} {
		t.Helper()
		raw, err := os.ReadFile(capFile)
		if err != nil {
			t.Fatalf("read %s: %v", capFile, err)
		}
		var out []struct {
			Args       []string `json:"args"`
			FileExists bool     `json:"file_exists"`
			FileBody   string   `json:"file_body"`
		}
		for _, ln := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
			if ln == "" {
				continue
			}
			var item struct {
				Args       []string `json:"args"`
				FileExists bool     `json:"file_exists"`
				FileBody   string   `json:"file_body"`
			}
			if err := json.Unmarshal([]byte(ln), &item); err != nil {
				t.Fatalf("decode capture line %q: %v", ln, err)
			}
			out = append(out, item)
		}
		return out
	}

	t.Run("merged judge_criterion invokes single check-intent call and omits --judge on gate", func(t *testing.T) {
		binDir, workDir, homeDir, logFile, capFile := setupFakeFyr(t, `printf '{"ok":true,"verdict":"ALIGNED","confidence":"high","summary":"ok"}\n'`)
		scratchHome := filepath.Join(homeDir, "scratch-fyr")
		res := runWorkflowScriptWithOpts(t, "workflows/phase_loop.py", map[string]any{
			"plan_id": "PLAN-1c", "phase_name": "Wave 1", "date": "2026-11-29",
			"exec_cli": true, "cross_family": true, "check_intent": true,
			"judge_model": "claude-opus-5-5-high", "worker_model": "gemini-4-carbon-high",
			"worker_session": "conv-intent-1", "fyr_home": scratchHome, "base_ref": "main",
			"slices": []map[string]any{{
				"id": "s1", "goal": "Implement intent hook", "files": []string{"internal/a/**"},
				"judge_criterion": "Must include must-fail test", "branch": "work/s1",
			}},
		}, workflowExecOpts{
			workDir: workDir, pathPrefix: binDir, homeDir: homeDir,
			rawMocks: map[string]any{
				"builder:s1": map[string]any{"status": "DONE", "branch": "work/s1", "commit": "111aaaa", "files_changed": []string{"internal/a/a.go"}, "verify_ok": true},
			},
		})
		if res.Output["status"] != "PASS" {
			t.Fatalf("status = %v, want PASS (%+v)", res.Output["status"], res.Output)
		}
		rawLog, err := os.ReadFile(logFile)
		if err != nil {
			t.Fatalf("read log: %v", err)
		}
		for _, ln := range strings.Split(strings.TrimSpace(string(rawLog)), "\n") {
			if strings.HasPrefix(ln, "gate ") && (strings.Contains(ln, "--judge ") || strings.Contains(ln, "--judge-model")) {
				t.Errorf("gate must omit --judge when check-intent active:\n%s", ln)
			}
		}
		caps := readCaptures(t, capFile)
		if len(caps) != 1 {
			t.Fatalf("expected 1 check-intent invocation, got %d", len(caps))
		}
		joined := "\x00" + strings.Join(caps[0].Args, "\x00") + "\x00"
		wantCombo := "Goal: Implement intent hook\nAcceptance criterion: Must include must-fail test"
		for _, pair := range []string{
			"\x00check-intent\x00--json\x00",
			"\x00--base\x00main\x00", "\x00--target\x00work/s1\x00",
			"\x00--lease\x00internal/a/**\x00", "\x00--model\x00claude-opus-5-5-high\x00",
			"\x00--worker-model\x00gemini-4-carbon-high\x00",
			"\x00--worker-session\x00conv-intent-1\x00", "\x00--intent\x00" + wantCombo + "\x00",
			"\x00--home=" + scratchHome + "\x00",
		} {
			if !strings.Contains(joined, pair) {
				t.Errorf("check-intent args missing %q in %q", pair, caps[0].Args)
			}
		}
		if strings.Contains(joined, "\x00--tier\x00") {
			t.Errorf("check-intent args must not pass deprecated --tier: %q", caps[0].Args)
		}
	})

	t.Run("long intent > 2048 B spills to --intent-file and cleans up in finally", func(t *testing.T) {
		binDir, workDir, homeDir, _, capFile := setupFakeFyr(t, `printf '{"ok":false,"verdict":"BLOCKED","summary":"cli blocked"}\n'; exit 1`)
		longGoal := strings.Repeat("é", 1100) // 2200 UTF-8 bytes (> 2048) even though 1100 chars
		res := runWorkflowScriptWithOpts(t, "workflows/phase_loop.py", map[string]any{
			"phase_name": "Wave 1", "exec_cli": true, "cross_family": true,
			"check_intent": true, "max_rounds": 1, "land": false,
			"slices": []map[string]any{{
				"id": "s1", "goal": longGoal, "files": []string{"internal/a/**"}, "branch": "work/s1",
			}},
		}, workflowExecOpts{
			workDir: workDir, pathPrefix: binDir, homeDir: homeDir,
			rawMocks: map[string]any{
				"builder:s1": map[string]any{"status": "DONE", "branch": "work/s1", "commit": "111aaaa", "files_changed": []string{"internal/a/a.go"}, "verify_ok": true},
			},
		})
		if res.Output["status"] != "ESCALATE" {
			t.Fatalf("status = %v, want ESCALATE on BLOCKED (%+v)", res.Output["status"], res.Output)
		}
		caps := readCaptures(t, capFile)
		if len(caps) != 1 || !caps[0].FileExists || caps[0].FileBody != longGoal {
			t.Fatalf("expected --intent-file capture matching longGoal, got %+v", caps)
		}
		joined := strings.Join(caps[0].Args, " ")
		intentFileRe := regexp.MustCompile(`--intent-file \.agents/scratch/intent-s1-r1-[0-9]+-[0-9a-f]{8}\.txt\b`)
		if strings.Contains(joined, "--intent ") || !intentFileRe.MatchString(joined) {
			t.Fatalf("expected --intent-file .agents/scratch/intent-s1-r1-<pid>-<hex>.txt without --intent, got %q", caps[0].Args)
		}
		leftovers, err := filepath.Glob(filepath.Join(workDir, ".agents", "scratch", "intent-*.txt"))
		if err != nil || len(leftovers) != 0 {
			t.Fatalf("intent spill file was not cleaned up in finally (leftovers=%v, err=%v)", leftovers, err)
		}
	})

	t.Run("per-slice intent_criterion activates only that slice and cross_family=false skips check-intent", func(t *testing.T) {
		binDir, workDir, homeDir, logFile, capFile := setupFakeFyr(t, `printf '{"ok":true,"verdict":"ALIGNED","summary":"ok"}\n'`)
		res := runWorkflowScriptWithOpts(t, "workflows/phase_loop.py", map[string]any{
			"phase_name": "Wave 1", "exec_cli": true, "cross_family": true, "land": false,
			"slices": []map[string]any{
				{"id": "s1", "goal": "g1", "files": []string{"internal/a/**"}, "intent_criterion": "same", "judge_criterion": "same", "branch": "work/s1"},
				{"id": "s2", "goal": "g2", "files": []string{"internal/b/**"}, "judge_criterion": "judge s2", "branch": "work/s2"},
			},
		}, workflowExecOpts{
			workDir: workDir, pathPrefix: binDir, homeDir: homeDir,
			rawMocks: map[string]any{
				"builder:s1": map[string]any{"status": "DONE", "branch": "work/s1", "commit": "111aaaa", "files_changed": []string{"internal/a/a.go"}, "verify_ok": true},
				"builder:s2": map[string]any{"status": "DONE", "branch": "work/s2", "commit": "222bbbb", "files_changed": []string{"internal/b/b.go"}, "verify_ok": true},
			},
		})
		if res.Output["status"] != "PASS" {
			t.Fatalf("status = %v, want PASS (%+v)", res.Output["status"], res.Output)
		}
		caps := readCaptures(t, capFile)
		if len(caps) != 1 || !strings.Contains(strings.Join(caps[0].Args, "\x00"), "--intent\x00same") {
			t.Fatalf("expected 1 check-intent call with deduplicated 'same' criterion, got %+v", caps)
		}
		rawLog, _ := os.ReadFile(logFile)
		var sawS2Judge bool
		for _, ln := range strings.Split(strings.TrimSpace(string(rawLog)), "\n") {
			if strings.HasPrefix(ln, "gate work/s1") && strings.Contains(ln, "--judge") {
				t.Errorf("s1 gate unexpectedly passed --judge:\n%s", ln)
			}
			if strings.HasPrefix(ln, "gate work/s2") && strings.Contains(ln, "--judge judge s2") {
				sawS2Judge = true
			}
		}
		if !sawS2Judge {
			t.Fatalf("expected s2 to still use gate --judge:\n%s", rawLog)
		}

		// cross_family=false must not invoke check-intent even with check_intent=true.
		bin2, work2, home2, _, cap2 := setupFakeFyr(t, `echo "must not run check-intent" >&2; exit 99`)
		res2 := runWorkflowScriptWithOpts(t, "workflows/phase_loop.py", map[string]any{
			"phase_name": "Wave 1", "exec_cli": true, "cross_family": false, "check_intent": true, "land": false,
			"slices": []map[string]any{{"id": "s1", "goal": "g1", "files": []string{"internal/a/**"}, "branch": "work/s1"}},
		}, workflowExecOpts{
			workDir: work2, pathPrefix: bin2, homeDir: home2,
			rawMocks: map[string]any{
				"builder:s1": map[string]any{"status": "DONE", "branch": "work/s1", "commit": "111aaaa", "files_changed": []string{"internal/a/a.go"}, "verify_ok": true},
			},
		})
		if res2.Output["status"] != "PASS" {
			t.Fatalf("cross_family=false status=%v, want PASS", res2.Output["status"])
		}
		if _, err := os.Stat(cap2); !os.IsNotExist(err) {
			t.Fatalf("check-intent should not run when cross_family=false")
		}
	})

	t.Run("CLI check-intent invalid JSON, empty dict, or non-zero exit fails closed as BLOCKED", func(t *testing.T) {
		for _, body := range []string{`printf 'not json\n'; exit 2`, `printf '{}\n'; exit 0`} {
			binDir, workDir, homeDir, _, _ := setupFakeFyr(t, body)
			res := runWorkflowScriptWithOpts(t, "workflows/phase_loop.py", map[string]any{
				"phase_name": "Wave 1", "exec_cli": true, "cross_family": true, "check_intent": true, "max_rounds": 1, "land": false,
				"slices": []map[string]any{{"id": "s1", "goal": "g1", "files": []string{"internal/a/**"}, "branch": "work/s1"}},
			}, workflowExecOpts{
				workDir: workDir, pathPrefix: binDir, homeDir: homeDir,
				rawMocks: map[string]any{
					"builder:s1": map[string]any{"status": "DONE", "branch": "work/s1", "commit": "111aaaa", "files_changed": []string{"internal/a/a.go"}, "verify_ok": true},
				},
			})
			if res.Output["status"] != "ESCALATE" {
				t.Fatalf("bad CLI output %q must fail closed as ESCALATE, got %+v", body, res.Output)
			}
		}
	})
}

func TestPhaseLoopWaveLand(t *testing.T) {
	t.Parallel()
	waveSlices := func() []map[string]any {
		return []map[string]any{
			{"id": "s1", "goal": "Add alpha", "files": []string{"internal/alpha/**"}, "branch": "work/s1", "max_lines": 800, "max_files": 12},
			{"id": "s2", "goal": "Add beta", "files": []string{"internal/beta/**"}, "branch": "work/s2", "max_lines": 900},
		}
	}

	t.Run("default wave_land stages >=2 passing slices via single fyr land --wave-file with 0600 manifest and cleanup", func(t *testing.T) {
		binDir, workDir, homeDir := t.TempDir(), t.TempDir(), t.TempDir()
		logFile := filepath.Join(workDir, "fyr.log")
		capFile := filepath.Join(workDir, "wave_cap.json")
		fakeFyr := `echo "$*" >> "` + logFile + `"
case "$1" in
  gate) printf '{"ok":true,"findings":[]}\n' ;;
  land)
    python3 -B -c 'import json,os,stat,sys
cap_path, args = sys.argv[1], sys.argv[2:]
rec = {"args": args}
if "--wave-file" in args:
    p = args[args.index("--wave-file") + 1]
    rec["path"] = p
    rec["exists"] = os.path.isfile(p)
    if rec["exists"]:
        st = os.lstat(p)
        rec["is_link"] = stat.S_ISLNK(st.st_mode)
        rec["mode"] = oct(stat.S_IMODE(st.st_mode))
        with open(p, "r", encoding="utf-8") as fh:
            rec["manifest"] = json.load(fh)
with open(cap_path, "w", encoding="utf-8") as out:
    json.dump(rec, out)
' "` + capFile + `" "$@"
    printf '{"ok":true,"mainRoot":"%s","targetBranch":"main","landCommit":"wave9999","slices":[{"branch":"work/s1","stagedCommit":"st1","ok":true},{"branch":"work/s2","stagedCommit":"st2","ok":true}],"finalVerify":{"ok":true,"skipped":""}}\n' "` + workDir + `" ;;
  verify) echo "redundant verify must not run when LandWave returns finalVerify" >&2; exit 99 ;;
  metrics) printf '{"id":"ok"}\n' ;;
  *) echo "unexpected cmd: $*" >&2; exit 2 ;;
esac`
		writeFakeBin(t, binDir, "fyr", fakeFyr)

		res := runWorkflowScriptWithOpts(t, "workflows/phase_loop.py", map[string]any{
			"plan_id": "PLAN-wave", "phase_name": "Wave 4", "date": "2026-12-30",
			"exec_cli": true, "slices": waveSlices(),
		}, workflowExecOpts{
			workDir: workDir, pathPrefix: binDir, homeDir: homeDir,
			rawMocks: map[string]any{
				"builder:s1": map[string]any{"status": "DONE", "branch": "work/s1", "commit": "111aaaa", "files_changed": []string{"internal/alpha/a.go"}, "verify_ok": true},
				"builder:s2": map[string]any{"status": "DONE", "branch": "work/s2", "commit": "222bbbb", "files_changed": []string{"internal/beta/b.go"}, "verify_ok": true},
			},
		})
		if res.Output["status"] != "PASS" {
			t.Fatalf("status = %v, want PASS (%+v)", res.Output["status"], res.Output)
		}
		rawLog, err := os.ReadFile(logFile)
		if err != nil {
			t.Fatalf("read fyr.log: %v", err)
		}
		var landLines []string
		for _, ln := range strings.Split(strings.TrimSpace(string(rawLog)), "\n") {
			if strings.HasPrefix(ln, "land ") {
				landLines = append(landLines, ln)
			}
		}
		if len(landLines) != 1 || !strings.Contains(landLines[0], "--wave-file ") || !strings.Contains(landLines[0], "--json") {
			t.Fatalf("expected exactly 1 fyr land --wave-file --json call, got %v", landLines)
		}
		rawCap, err := os.ReadFile(capFile)
		if err != nil {
			t.Fatalf("read wave capture: %v", err)
		}
		var capRec struct {
			Args     []string `json:"args"`
			Path     string   `json:"path"`
			Exists   bool     `json:"exists"`
			IsLink   bool     `json:"is_link"`
			Mode     string   `json:"mode"`
			Manifest struct {
				Entries []map[string]any `json:"entries"`
			} `json:"manifest"`
		}
		if err := json.Unmarshal(rawCap, &capRec); err != nil {
			t.Fatalf("decode wave capture: %v (%s)", err, rawCap)
		}
		if !capRec.Exists || capRec.IsLink || capRec.Mode != "0o600" {
			t.Fatalf("wave manifest file checks failed: exists=%v isLink=%v mode=%q path=%q", capRec.Exists, capRec.IsLink, capRec.Mode, capRec.Path)
		}
		if !strings.HasPrefix(capRec.Path, ".agents/scratch/wave-manifest-") || !strings.HasSuffix(capRec.Path, ".json") {
			t.Fatalf("unexpected manifest relpath: %q", capRec.Path)
		}
		if len(capRec.Manifest.Entries) != 2 {
			t.Fatalf("manifest entries len = %d, want 2 (%+v)", len(capRec.Manifest.Entries), capRec.Manifest.Entries)
		}
		e0, e1 := capRec.Manifest.Entries[0], capRec.Manifest.Entries[1]
		if e0["branch"] != "work/s1" || int(e0["maxLines"].(float64)) != 800 || int(e0["maxFiles"].(float64)) != 12 {
			t.Fatalf("unexpected entry 0: %+v", e0)
		}
		if _, hasMF := e1["maxFiles"]; hasMF || e1["branch"] != "work/s2" || int(e1["maxLines"].(float64)) != 900 {
			t.Fatalf("unexpected entry 1 (maxFiles should omit when 0): %+v", e1)
		}
		leftovers, err := filepath.Glob(filepath.Join(workDir, ".agents", "scratch", "wave-manifest-*.json"))
		if err != nil || len(leftovers) != 0 {
			t.Fatalf("wave manifest was not unlinked in finally: leftovers=%v err=%v", leftovers, err)
		}
		landed, _ := res.Output["landed"].([]any)
		if len(landed) != 2 {
			t.Fatalf("landed len = %d, want 2 (%+v)", len(landed), landed)
		}
		for i, item := range landed {
			m, _ := item.(map[string]any)
			if m["ok"] != true || m["commit"] != "wave9999" {
				t.Fatalf("landed[%d] = %+v, want ok=true commit=wave9999", i, m)
			}
		}
		if fv, _ := res.Output["final_verify"].(map[string]any); fv == nil || fv["ok"] != true {
			t.Fatalf("final_verify = %+v, want ok=true from LandWaveReport", res.Output["final_verify"])
		}
		if rbs, _ := res.Output["ready_branches"].([]any); len(rbs) != 2 {
			t.Fatalf("ready_branches len = %d, want 2 (%+v)", len(rbs), rbs)
		}
	})

	t.Run("mock land_wave key supports PASS and bisectedBranch recovery without exec_cli", func(t *testing.T) {
		okRes := runWorkflowScriptWithOpts(t, "workflows/phase_loop.py", map[string]any{
			"phase_name": "Wave Mock", "slices": waveSlices(),
		}, workflowExecOpts{
			rawMocks: map[string]any{
				"builder:s1": map[string]any{"status": "DONE", "branch": "work/s1", "commit": "111aaaa", "files_changed": []string{"internal/alpha/a.go"}, "verify_ok": true},
				"builder:s2": map[string]any{"status": "DONE", "branch": "work/s2", "commit": "222bbbb", "files_changed": []string{"internal/beta/b.go"}, "verify_ok": true},
				"land_wave": map[string]any{
					"ok": true, "landCommit": "mockwave1",
					"slices":      []any{map[string]any{"branch": "work/s1", "ok": true}, map[string]any{"branch": "work/s2", "ok": true}},
					"finalVerify": map[string]any{"ok": true, "source": "mock-wave"},
				},
			},
		})
		if okRes.Output["status"] != "PASS" {
			t.Fatalf("mock land_wave PASS status = %v (%+v)", okRes.Output["status"], okRes.Output)
		}
		if landed, _ := okRes.Output["landed"].([]any); len(landed) != 2 || landed[0].(map[string]any)["commit"] != "mockwave1" {
			t.Fatalf("mock land_wave landed = %+v", landed)
		}
		if fv, _ := okRes.Output["final_verify"].(map[string]any); fv == nil || fv["source"] != "mock-wave" {
			t.Fatalf("mock land_wave final_verify = %+v", okRes.Output["final_verify"])
		}

		failRes := runWorkflowScriptWithOpts(t, "workflows/phase_loop.py", map[string]any{
			"phase_name": "Wave Mock Fail", "slices": waveSlices(),
		}, workflowExecOpts{
			rawMocks: map[string]any{
				"builder:s1": map[string]any{"status": "DONE", "branch": "work/s1", "commit": "111aaaa", "files_changed": []string{"internal/alpha/a.go"}, "verify_ok": true},
				"builder:s2": map[string]any{"status": "DONE", "branch": "work/s2", "commit": "222bbbb", "files_changed": []string{"internal/beta/b.go"}, "verify_ok": true},
				"land_wave": map[string]any{
					"ok": false, "bisectedBranch": "  work/s2  ",
					"detail": "final verify failed (bisected work/s2): TestBeta failed",
					"slices": []any{map[string]any{"branch": "work/s1", "ok": true}, map[string]any{"branch": "work/s2", "ok": true}},
				},
			},
		})
		if failRes.Output["status"] != "ESCALATE" || failRes.Output["halt_code"] != "LAND_FAIL" {
			t.Fatalf("expected ESCALATE/LAND_FAIL, got status=%v halt_code=%v (%+v)", failRes.Output["status"], failRes.Output["halt_code"], failRes.Output)
		}
		if failRes.Output["final_verify"] != nil {
			t.Fatalf("expected final_verify=nil on wave land fail, got %+v", failRes.Output["final_verify"])
		}
		rbs, _ := failRes.Output["ready_branches"].([]any)
		if len(rbs) != 1 || rbs[0].(map[string]any)["branch"] != "work/s1" {
			t.Fatalf("expected ready_branches to exclude bisected work/s2 and keep work/s1, got %+v", rbs)
		}
	})

	t.Run("CLI wave_land failure with bisectedBranch excludes bad branch, marks landed ok=false, skips final_verify, sets LAND_FAIL", func(t *testing.T) {
		binDir, workDir, homeDir := t.TempDir(), t.TempDir(), t.TempDir()
		fakeFyr := `case "$1" in
  gate) printf '{"ok":true,"findings":[]}\n' ;;
  land) printf '{"ok":false,"mainRoot":"%s","targetBranch":"main","bisectedBranch":"work/s2","detail":"final verify failed (bisected work/s2): race in beta","slices":[{"branch":"work/s1","ok":true},{"branch":"work/s2","ok":true},{"branch":"work/s3","ok":true}]}\n' "` + workDir + `"; exit 1 ;;
  verify) echo "must skip final_verify on wave land failure" >&2; exit 99 ;;
  metrics) printf '{"id":"ok"}\n' ;;
  *) echo "unexpected cmd: $*" >&2; exit 2 ;;
esac`
		writeFakeBin(t, binDir, "fyr", fakeFyr)
		three := append(waveSlices(), map[string]any{"id": "s3", "goal": "Add gamma", "files": []string{"internal/gamma/**"}, "branch": "work/s3"})
		res := runWorkflowScriptWithOpts(t, "workflows/phase_loop.py", map[string]any{
			"plan_id": "PLAN-bisect", "phase_name": "Wave 4", "exec_cli": true, "slices": three,
		}, workflowExecOpts{
			workDir: workDir, pathPrefix: binDir, homeDir: homeDir,
			rawMocks: map[string]any{
				"builder:s1": map[string]any{"status": "DONE", "branch": "work/s1", "commit": "111aaaa", "files_changed": []string{"internal/alpha/a.go"}, "verify_ok": true},
				"builder:s2": map[string]any{"status": "DONE", "branch": "work/s2", "commit": "222bbbb", "files_changed": []string{"internal/beta/b.go"}, "verify_ok": true},
				"builder:s3": map[string]any{"status": "DONE", "branch": "work/s3", "commit": "333cccc", "files_changed": []string{"internal/gamma/g.go"}, "verify_ok": true},
			},
		})
		if res.Output["status"] != "ESCALATE" || res.Output["halt_code"] != "LAND_FAIL" {
			t.Fatalf("status=%v halt_code=%v, want ESCALATE/LAND_FAIL (%+v)", res.Output["status"], res.Output["halt_code"], res.Output)
		}
		if res.Output["final_verify"] != nil {
			t.Fatalf("final_verify = %+v, want nil", res.Output["final_verify"])
		}
		landed, _ := res.Output["landed"].([]any)
		if len(landed) != 3 {
			t.Fatalf("landed len = %d, want 3 (%+v)", len(landed), landed)
		}
		for i, item := range landed {
			m, _ := item.(map[string]any)
			if m["ok"] != false || m["commit"] != "" {
				t.Fatalf("landed[%d] = %+v, want ok=false commit=\"\"", i, m)
			}
		}
		escs, _ := res.Output["escalations"].([]any)
		if len(escs) != 1 || !strings.Contains(escs[0].(map[string]any)["reason"].(string), "work/s2") {
			t.Fatalf("escalations should name bisected work/s2, got %+v", escs)
		}
		rbs, _ := res.Output["ready_branches"].([]any)
		if len(rbs) != 2 {
			t.Fatalf("ready_branches len = %d, want 2 (%+v)", len(rbs), rbs)
		}
		var gotBranches []string
		for _, rb := range rbs {
			gotBranches = append(gotBranches, rb.(map[string]any)["branch"].(string))
		}
		if strings.Join(gotBranches, ",") != "work/s1,work/s3" {
			t.Fatalf("ready_branches = %v, want [work/s1 work/s3]", gotBranches)
		}
	})

	t.Run("single passing slice or wave_land=false uses single-branch fyr land", func(t *testing.T) {
		for _, tc := range []struct {
			name      string
			args      map[string]any
			wantLands []string
		}{
			{
				name: "single slice with default wave_land=true",
				args: map[string]any{
					"phase_name": "Single Slice", "exec_cli": true, "slices": waveSlices()[:1],
				},
				wantLands: []string{"work/s1"},
			},
			{
				name: "two slices with wave_land=false",
				args: map[string]any{
					"phase_name": "Wave Disabled", "exec_cli": true, "wave_land": false, "slices": waveSlices(),
				},
				wantLands: []string{"work/s1", "work/s2"},
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				binDir, workDir, homeDir := t.TempDir(), t.TempDir(), t.TempDir()
				logFile := filepath.Join(workDir, "fyr.log")
				fakeFyr := `echo "$*" >> "` + logFile + `"
case "$1" in
  gate) printf '{"ok":true,"findings":[]}\n' ;;
  land) printf '{"ok":true,"branch":"%s","landCommit":"single123"}\n' "$2" ;;
  verify) printf '{"ok":true}\n' ;;
  metrics) printf '{"id":"ok"}\n' ;;
  *) echo "unexpected cmd: $*" >&2; exit 2 ;;
esac`
				writeFakeBin(t, binDir, "fyr", fakeFyr)
				res := runWorkflowScriptWithOpts(t, "workflows/phase_loop.py", tc.args, workflowExecOpts{
					workDir: workDir, pathPrefix: binDir, homeDir: homeDir,
					rawMocks: map[string]any{
						"builder:s1": map[string]any{"status": "DONE", "branch": "work/s1", "commit": "111aaaa", "files_changed": []string{"internal/alpha/a.go"}, "verify_ok": true},
						"builder:s2": map[string]any{"status": "DONE", "branch": "work/s2", "commit": "222bbbb", "files_changed": []string{"internal/beta/b.go"}, "verify_ok": true},
					},
				})
				if res.Output["status"] != "PASS" {
					t.Fatalf("status = %v, want PASS (%+v)", res.Output["status"], res.Output)
				}
				rawLog, _ := os.ReadFile(logFile)
				var gotLands []string
				var sawVerify bool
				for _, ln := range strings.Split(strings.TrimSpace(string(rawLog)), "\n") {
					if strings.HasPrefix(ln, "land ") {
						if strings.Contains(ln, "--wave-file") {
							t.Fatalf("must not use --wave-file: %s", ln)
						}
						gotLands = append(gotLands, strings.Fields(ln)[1])
					}
					if strings.HasPrefix(ln, "verify --json") {
						sawVerify = true
					}
				}
				if strings.Join(gotLands, ",") != strings.Join(tc.wantLands, ",") || !sawVerify {
					t.Fatalf("got lands=%v verify=%v, want lands=%v verify=true\nlog:\n%s", gotLands, sawVerify, tc.wantLands, rawLog)
				}
			})
		}
	})

	t.Run("symlinked .agents/scratch fails closed without invoking fyr land", func(t *testing.T) {
		binDir, workDir, homeDir, victimDir := t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()
		if err := os.MkdirAll(filepath.Join(workDir, ".agents"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(victimDir, filepath.Join(workDir, ".agents", "scratch")); err != nil {
			t.Fatal(err)
		}
		logFile := filepath.Join(workDir, "fyr.log")
		fakeFyr := `echo "$*" >> "` + logFile + `"
case "$1" in
  gate) printf '{"ok":true,"findings":[]}\n' ;;
  land) echo "fyr land must not run when .agents/scratch is a symlink" >&2; exit 99 ;;
  verify) echo "fyr verify must not run when wave manifest fails" >&2; exit 99 ;;
  metrics) printf '{"id":"ok"}\n' ;;
  *) exit 2 ;;
esac`
		writeFakeBin(t, binDir, "fyr", fakeFyr)
		res := runWorkflowScriptWithOpts(t, "workflows/phase_loop.py", map[string]any{
			"plan_id": "PLAN-symlink", "phase_name": "Wave Sym", "exec_cli": true, "slices": waveSlices(),
		}, workflowExecOpts{
			workDir: workDir, pathPrefix: binDir, homeDir: homeDir,
			rawMocks: map[string]any{
				"builder:s1": map[string]any{"status": "DONE", "branch": "work/s1", "commit": "111aaaa", "files_changed": []string{"internal/alpha/a.go"}, "verify_ok": true},
				"builder:s2": map[string]any{"status": "DONE", "branch": "work/s2", "commit": "222bbbb", "files_changed": []string{"internal/beta/b.go"}, "verify_ok": true},
			},
		})
		if res.Output["status"] != "ESCALATE" || res.Output["halt_code"] != "LAND_FAIL" {
			t.Fatalf("status=%v halt_code=%v, want ESCALATE/LAND_FAIL (%+v)", res.Output["status"], res.Output["halt_code"], res.Output)
		}
		if res.Output["final_verify"] != nil {
			t.Fatalf("final_verify = %+v, want nil", res.Output["final_verify"])
		}
		rawLog, _ := os.ReadFile(logFile)
		for _, ln := range strings.Split(strings.TrimSpace(string(rawLog)), "\n") {
			if strings.HasPrefix(ln, "land ") || strings.HasPrefix(ln, "verify ") {
				t.Fatalf("unexpected CLI invocation on symlinked scratch: %s", ln)
			}
		}
		entries, err := os.ReadDir(victimDir)
		if err != nil || len(entries) != 0 {
			t.Fatalf("victim symlink target must remain empty, got entries=%v err=%v", entries, err)
		}
		escs, _ := res.Output["escalations"].([]any)
		if len(escs) != 1 || !strings.Contains(strings.ToLower(escs[0].(map[string]any)["reason"].(string)), "symlink") {
			t.Fatalf("expected symlink refusal in escalation reason, got %+v", escs)
		}
		if rbs, _ := res.Output["ready_branches"].([]any); len(rbs) != 2 {
			t.Fatalf("ready_branches should still preserve both gate-passing slices, got %+v", rbs)
		}
	})

	t.Run("stage-1 slice failure without bisectedBranch excludes failing slice from ready_branches", func(t *testing.T) {
		res := runWorkflowScriptWithOpts(t, "workflows/phase_loop.py", map[string]any{
			"plan_id": "PLAN-wave-s1", "phase_name": "Wave Stage1 Fail", "exec_cli": false,
			"slices": append(waveSlices(), map[string]any{"id": "s3", "branch": "work/s3", "files": []string{"internal/gamma/g.go"}, "goal": "g"}),
		}, workflowExecOpts{
			homeDir: t.TempDir(),
			rawMocks: map[string]any{
				"builder:s1": map[string]any{"status": "DONE", "branch": "work/s1", "commit": "111aaaa", "files_changed": []string{"internal/alpha/a.go"}, "verify_ok": true},
				"builder:s2": map[string]any{"status": "DONE", "branch": "work/s2", "commit": "222bbbb", "files_changed": []string{"internal/beta/b.go"}, "verify_ok": true},
				"builder:s3": map[string]any{"status": "DONE", "branch": "work/s3", "commit": "333cccc", "files_changed": []string{"internal/gamma/g.go"}, "verify_ok": true},
				"land_wave": map[string]any{
					"ok":     false,
					"detail": "slice work/s2: fast verify failed",
					"slices": []map[string]any{
						{"branch": "work/s1", "ok": true, "stagedCommit": "c1"},
						{"branch": "work/s2", "ok": false, "detail": "fast verify failed"},
					},
				},
			},
		})
		if res.Output["status"] != "ESCALATE" || res.Output["halt_code"] != "LAND_FAIL" {
			t.Fatalf("status=%v halt_code=%v, want ESCALATE/LAND_FAIL (%+v)", res.Output["status"], res.Output["halt_code"], res.Output)
		}
		escs, _ := res.Output["escalations"].([]any)
		if len(escs) != 1 || escs[0].(map[string]any)["slice_id"] != "s2" {
			t.Fatalf("stage-1 escalation should attribute to slice s2, got %+v", escs)
		}
		rbs, _ := res.Output["ready_branches"].([]any)
		var gotBranches []string
		for _, rb := range rbs {
			gotBranches = append(gotBranches, rb.(map[string]any)["branch"].(string))
		}
		if strings.Join(gotBranches, ",") != "work/s1,work/s3" {
			t.Fatalf("ready_branches = %v, want [work/s1 work/s3]", gotBranches)
		}
	})

	t.Run("fail-closed on non-JSON CLI stdout, rc!=0 with ok:true, finalVerify ok:false, and non-list slices", func(t *testing.T) {
		for _, tc := range []struct {
			name        string
			fakeFyr     string
			wantStatus  string
			wantHalt    string
			wantReason  string
			wantSubstr2 string
		}{
			{
				name: "gate rc!=0 with ok:true fails closed",
				fakeFyr: `case "$1" in
  gate) printf '{"ok":true,"findings":[]}\n'; exit 1 ;;
  metrics) printf '{"id":"ok"}\n' ;;
  *) exit 99 ;;
esac`,
				wantStatus: "ESCALATE",
			},
			{
				name: "gate rc==0 with non-JSON stdout fails closed",
				fakeFyr: `case "$1" in
  gate) printf 'not-json\n'; exit 0 ;;
  metrics) printf '{"id":"ok"}\n' ;;
  *) exit 99 ;;
esac`,
				wantStatus: "ESCALATE",
			},
			{
				name: "wave land rc==0 with non-JSON stdout fails closed",
				fakeFyr: `case "$1" in
  gate) printf '{"ok":true,"findings":[]}\n' ;;
  land) printf 'truncated\n'; exit 0 ;;
  metrics) printf '{"id":"ok"}\n' ;;
  *) exit 99 ;;
esac`,
				wantStatus: "ESCALATE",
				wantHalt:   "LAND_FAIL",
				wantReason: "truncated",
			},
			{
				name: "wave land rc==0 with empty stdout fails closed with invalid JSON",
				fakeFyr: `case "$1" in
  gate) printf '{"ok":true,"findings":[]}\n' ;;
  land) exit 0 ;;
  metrics) printf '{"id":"ok"}\n' ;;
  *) exit 99 ;;
esac`,
				wantStatus: "ESCALATE",
				wantHalt:   "LAND_FAIL",
				wantReason: "exit 0",
			},
			{
				name: "wave land rc!=0 with ok:true fails closed",
				fakeFyr: `case "$1" in
  gate) printf '{"ok":true,"findings":[]}\n' ;;
  land) printf '{"ok":true,"landCommit":"abc","finalVerify":{"ok":true}}\n'; exit 1 ;;
  metrics) printf '{"id":"ok"}\n' ;;
  *) exit 99 ;;
esac`,
				wantStatus: "ESCALATE",
				wantHalt:   "LAND_FAIL",
			},
			{
				name: "wave land finalVerify ok:false escalates main",
				fakeFyr: `case "$1" in
  gate) printf '{"ok":true,"findings":[]}\n' ;;
  land) printf '{"ok":true,"landCommit":"abc","finalVerify":{"ok":false,"detail":"verify red"}}\n' ;;
  metrics) printf '{"id":"ok"}\n' ;;
  *) exit 99 ;;
esac`,
				wantStatus: "ESCALATE",
				wantReason: "verify red",
			},
			{
				name: "wave land non-list slices does not raise TypeError",
				fakeFyr: `case "$1" in
  gate) printf '{"ok":true,"findings":[]}\n' ;;
  land) printf '{"ok":false,"detail":"bad slices","slices":"not-a-list"}\n'; exit 1 ;;
  metrics) printf '{"id":"ok"}\n' ;;
  *) exit 99 ;;
esac`,
				wantStatus: "ESCALATE",
				wantHalt:   "LAND_FAIL",
				wantReason: "bad slices",
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				binDir, workDir, homeDir := t.TempDir(), t.TempDir(), t.TempDir()
				writeFakeBin(t, binDir, "fyr", tc.fakeFyr)
				res := runWorkflowScriptWithOpts(t, "workflows/phase_loop.py", map[string]any{
					"plan_id": "PLAN-fc", "phase_name": "Fail Closed", "exec_cli": true, "max_rounds": 1, "slices": waveSlices(),
				}, workflowExecOpts{
					workDir: workDir, pathPrefix: binDir, homeDir: homeDir,
					rawMocks: map[string]any{
						"builder:s1": map[string]any{"status": "DONE", "branch": "work/s1", "commit": "111aaaa", "files_changed": []string{"internal/alpha/a.go"}, "verify_ok": true},
						"builder:s2": map[string]any{"status": "DONE", "branch": "work/s2", "commit": "222bbbb", "files_changed": []string{"internal/beta/b.go"}, "verify_ok": true},
					},
				})
				if res.Output["status"] != tc.wantStatus {
					t.Fatalf("status=%v, want %s (%+v)", res.Output["status"], tc.wantStatus, res.Output)
				}
				if tc.wantHalt != "" && res.Output["halt_code"] != tc.wantHalt {
					t.Fatalf("halt_code=%v, want %s (%+v)", res.Output["halt_code"], tc.wantHalt, res.Output)
				}
				if tc.wantReason != "" {
					rawEsc, _ := json.Marshal(res.Output["escalations"])
					if !strings.Contains(string(rawEsc), tc.wantReason) {
						t.Fatalf("escalations=%s missing %q", rawEsc, tc.wantReason)
					}
				}
			})
		}
	})

	t.Run("scratch filename guard refuses traversal in artifacts and intent unlink", func(t *testing.T) {
		absLib, err := filepath.Abs("workflows/fyr_workflow_lib.py")
		if err != nil {
			t.Fatal(err)
		}
		absPhase, err := filepath.Abs("workflows/phase_loop.py")
		if err != nil {
			t.Fatal(err)
		}
		tmp := t.TempDir()
		const pyGuard = `
import ast, importlib.util, os, sys
sys.dont_write_bytecode = True
spec = importlib.util.spec_from_file_location("fyr_workflow_lib", sys.argv[1])
wf = importlib.util.module_from_spec(spec)
spec.loader.exec_module(wf)

base = sys.argv[3]
os.makedirs(os.path.join(base, ".agents", "scratch"), exist_ok=True)
victim = os.path.join(base, ".agents", "victim.txt")
with open(victim, "w", encoding="utf-8") as fh:
    fh.write("keep")
scratch_fd = os.open(os.path.join(base, ".agents", "scratch"), os.O_RDONLY | os.O_DIRECTORY)
try:
    for bad in ("../victim.txt", "sub/a.txt", ".hidden", "-dash", "a..b", ""):
        assert not wf._is_safe_scratch_name(bad), f"expected unsafe scratch name: {bad!r}"
        wf.unlink_scratch_file_fd(scratch_fd, bad, None)
    assert os.path.exists(victim), "unlink_scratch_file_fd escaped scratch dir"
    fd, fname, path, dev_ino, err = wf.write_scratch_file_fd("../bad", ".json", "{}", base=base)
    assert fd is None and err, f"write_scratch_file_fd accepted unsafe prefix: {(fd, fname, err)}"

    with open(sys.argv[2], "r", encoding="utf-8") as fh:
        tree = ast.parse(fh.read(), filename=sys.argv[2])
    unlink_fn = next(n for n in tree.body if isinstance(n, ast.FunctionDef) and n.name == "_unlink_intent_if_same")
    ns = {"os": os, "stat": __import__("stat"), "_wf": wf}
    exec(compile(ast.Module(body=[unlink_fn], type_ignores=[]), sys.argv[2], "exec"), ns)
    ns["_unlink_intent_if_same"](scratch_fd, "../victim.txt", None)
    assert os.path.exists(victim), "_unlink_intent_if_same escaped scratch dir"
finally:
    os.close(scratch_fd)
`
		runPyInline(t, pyGuard, absLib, absPhase, tmp)
	})
}
