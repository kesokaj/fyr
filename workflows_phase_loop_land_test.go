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
