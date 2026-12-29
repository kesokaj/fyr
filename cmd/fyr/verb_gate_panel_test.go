package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/gate"
	iso "github.com/kesokaj/fyr/internal/isolate"
	"github.com/kesokaj/fyr/internal/metrics"
)

func writeFakeCLIPanelAgy(t *testing.T, binDir string, verdicts map[string]string) {
	t.Helper()
	var cases strings.Builder
	for model, verdictJSON := range verdicts {
		q := "'" + strings.ReplaceAll(verdictJSON, "'", "'\\''") + "'"
		cases.WriteString("    " + model + ") printf '%s\\n' " + q + "; exit 0 ;;\n")
	}
	script := "#!/bin/sh\n" +
		"if [ \"$1\" = \"models\" ]; then\n" +
		"  printf 'm1\\tModel One\\nm2\\tModel Two\\nm3\\tModel Three\\n'\n" +
		"  exit 0\n" +
		"fi\n" +
		"if [ \"$1\" = \"-p\" ] && [ \"$2\" = \"/usage\" ]; then\n" +
		"  printf 'Claude and GPT models\\tWeekly Limit Remaining\\t50%%\\tx\\nClaude and GPT models\\tFive Hour Limit Remaining\\t70%%\\tx\\n'\n" +
		"  exit 0\n" +
		"fi\n" +
		"if [ \"$1\" = \"-p\" ]; then\n" +
		"  model=\"\"\n" +
		"  prev=\"\"\n" +
		"  for arg in \"$@\"; do\n" +
		"    if [ \"$prev\" = \"--model\" ]; then\n" +
		"      model=\"$arg\"\n" +
		"      break\n" +
		"    fi\n" +
		"    prev=\"$arg\"\n" +
		"  done\n" +
		"  case \"$model\" in\n" +
		cases.String() +
		"    *) printf '{\"verdict\":\"FAIL\",\"reason\":\"unexpected model %s\"}\\n' \"$model\"; exit 0 ;;\n" +
		"  esac\n" +
		"fi\n" +
		"exit 1\n"
	writeCLITestFile(t, filepath.Join(binDir, "agy"), script)
	if err := os.Chmod(filepath.Join(binDir, "agy"), 0o755); err != nil {
		t.Fatalf("chmod agy: %v", err)
	}
}

func seedRecentWorkerSessionT(t *testing.T, home, repo, model, sessID string) {
	t.Helper()
	st, err := metrics.Open(metrics.Path(home))
	if err != nil {
		t.Fatalf("metrics.Open: %v", err)
	}
	if err := st.Close(); err != nil {
		t.Fatalf("metrics.Close: %v", err)
	}
	db, err := sql.Open("sqlite", metrics.Path(home))
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	defer db.Close()
	nowMS := time.Now().UTC().UnixMilli()
	if _, err := db.Exec(
		`INSERT INTO sessions(id, vendor, project_root, model, agent_type, started_at, ended_at) VALUES (?, 'agy', ?, ?, '', ?, ?)`,
		sessID, filepath.Clean(repo), model, nowMS-60_000, nowMS-1_000,
	); err != nil {
		t.Fatalf("insert session: %v", err)
	}
}

func stageParallelAuthHome(t *testing.T, home string, stageAuth bool, binDir string) {
	t.Helper()
	if stageAuth {
		p := filepath.Join(home, filepath.FromSlash(iso.TokenRel))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatalf("mkdir auth dir: %v", err)
		}
		if err := os.WriteFile(p, []byte("cli-test-auth\n"), 0o600); err != nil {
			t.Fatalf("write auth file: %v", err)
		}
	}
	restore := withCLITestOverride(home, func(ov *cliTestOverride) {
		env := make(map[string]string, len(ov.env)+2)
		for k, v := range ov.env {
			env[k] = v
		}
		env["HOME"] = home
		if binDir != "" {
			env["PATH"] = binDir + string(os.PathListSeparator) + os.Getenv("PATH")
		}
		ov.env = env
	})
	t.Cleanup(restore)
}

func TestJudgePanelCLIInvalidFlags(t *testing.T) {
	t.Parallel()
	repo := initCLITestRepo(t)
	commitBranchFilesT(t, repo, "feat-flags", map[string]string{
		"f.go": "package main\n\nfunc fVal() int { return 1 }\n",
	})

	cases := []struct {
		name    string
		args    []string
		wantSub string
	}{
		{"panel-no-judge", []string{"--judge-panel"}, "--judge-panel requires --judge"},
		{"consensus-no-judge", []string{"--panel-consensus", "2/3"}, "--panel-consensus requires --judge"},
		{"models-no-judge", []string{"--judge-models", "m1,m2,m3"}, "--judge-models requires --judge"},
		{"consensus-no-panel", []string{"--judge", "ok", "--panel-consensus", "2/3"}, "--panel-consensus requires --judge-panel"},
		{"models-no-panel", []string{"--judge", "ok", "--judge-models", "m1,m2,m3"}, "--judge-models requires --judge-panel"},
		{"judge-model-with-panel", []string{"--judge", "ok", "--judge-panel", "--judge-model", "m1"}, "--judge-model cannot be combined"},
		{"judge-model-with-models", []string{"--judge", "ok", "--judge-panel", "--judge-model", "m1", "--judge-models", "m1,m2,m3"}, "--judge-model cannot be combined"},
		{"judge-model-with-models-no-panel", []string{"--judge", "ok", "--judge-model", "m1", "--judge-models", "m1,m2,m3"}, "--judge-model cannot be combined"},
		{"bad-consensus-value", []string{"--judge", "ok", "--judge-panel", "--panel-consensus", "1/3"}, "--panel-consensus must be 2/3 or 3/3"},
		{"blank-consensus-value", []string{"--judge", "ok", "--judge-panel", "--panel-consensus", "   "}, "--panel-consensus must be 2/3 or 3/3"},
		{"two-models", []string{"--judge", "ok", "--judge-panel", "--judge-models", "m1,m2"}, "--judge-models requires 3"},
		{"four-models", []string{"--judge", "ok", "--judge-panel", "--judge-models", "m1,m2,m3,m4"}, "--judge-models requires 3"},
		{"empty-middle-model", []string{"--judge", "ok", "--judge-panel", "--judge-models", "m1,,m3"}, "--judge-models"},
		{"blank-models", []string{"--judge", "ok", "--judge-panel", "--judge-models", "   "}, "--judge-models"},
	}

	for _, verb := range []string{"gate", "land"} {
		verb := verb
		for _, tc := range cases {
			tc := tc
			t.Run(verb+"/"+tc.name, func(t *testing.T) {
				t.Parallel()
				home := t.TempDir()
				stageParallelAuthHome(t, home, true, "")
				full := append([]string{verb, "feat-flags", "--home", home, "--dir", repo}, tc.args...)
				outStr, errStr, code := runCLIWithErr(full...)
				if code != 2 || !strings.Contains(outStr, tc.wantSub) {
					t.Fatalf("%s %v: code=%d out=%q err=%q (want code 2 containing %q)", verb, tc.args, code, outStr, errStr, tc.wantSub)
				}
			})
		}
	}
}

func TestJudgePanelCLIGoldenPathAndMetricsAttribution(t *testing.T) {
	t.Parallel()
	repo := initCLITestRepo(t)
	home, binDir := t.TempDir(), t.TempDir()
	stageParallelAuthHome(t, home, true, binDir)
	seedRecentWorkerSessionT(t, home, repo, "inferred-worker-model", "inferred-sess-1")

	commitBranchFilesT(t, repo, "feat-panel", map[string]string{
		"panel.go":      "package main\n\nfunc panelAdd(a, b int) int { return a + b }\n",
		"panel_test.go": "package main\n\nimport \"testing\"\n\nfunc TestPanelAdd(t *testing.T) {\n\tif panelAdd(2, 3) != 5 {\n\t\tt.Fatal(\"bad\")\n\t}\n}\n",
	})
	writeFakeCLIPanelAgy(t, binDir, map[string]string{
		"m1": `{"verdict":"PASS","reason":"seat 1 verified"}`,
		"m2": `{"verdict":"PASS","reason":"seat 2 verified"}`,
		"m3": `{"verdict":"FAIL","reason":"seat 3 dissent"}`,
	})

	// JSON golden path (no explicit worker flags -> tests inferred attribution on panel_final ONLY).
	outStr, errStr, code := runCLIWithErr(
		"gate", "feat-panel", "--home", home, "--dir", repo,
		"--judge", "verify panelAdd", "--judge-panel", "--judge-models", "m1,m2,m3", "--json",
	)
	if code != 0 {
		t.Fatalf("gate --judge-panel --json failed: code=%d out=%q err=%q", code, outStr, errStr)
	}
	var rep gate.GateReport
	if err := json.Unmarshal([]byte(outStr), &rep); err != nil {
		t.Fatalf("unmarshal GateReport: %v (out=%q)", err, outStr)
	}
	if !rep.OK || rep.JudgeVerdict != "PASS" || rep.JudgeModel != "panel:2/3" {
		t.Fatalf("unexpected report header: ok=%v verdict=%q model=%q", rep.OK, rep.JudgeVerdict, rep.JudgeModel)
	}
	if rep.JudgePanel == nil || rep.JudgePanel.Consensus != "2/3" || rep.JudgePanel.Tries != 1 || rep.JudgePanel.MaxTries != gate.MaxPanelTries {
		t.Fatalf("unexpected JudgePanel summary: %+v", rep.JudgePanel)
	}
	if len(rep.JudgePanel.Rounds) != 1 || len(rep.JudgePanel.Rounds[0].Seats) != 3 {
		t.Fatalf("expected 1 round with 3 seats, got %+v", rep.JudgePanel.Rounds)
	}
	r0 := rep.JudgePanel.Rounds[0]
	if r0.PassCount != 2 || r0.FailCount != 1 || !r0.Reached {
		t.Fatalf("unexpected round 1 counts: %+v", r0)
	}

	rows := queryJudgeVerdictsT(t, home, repo)
	var seatRows, finalRows []metrics.JudgeVerdictRow
	for _, row := range rows {
		switch row.RowKind {
		case "panel_seat":
			seatRows = append(seatRows, row)
		case "panel_final":
			finalRows = append(finalRows, row)
		default:
			t.Fatalf("unexpected row_kind %q in %+v", row.RowKind, row)
		}
	}
	if len(seatRows) != 3 {
		t.Fatalf("got %d panel_seat rows, want 3: %+v", len(seatRows), seatRows)
	}
	if len(finalRows) != 1 {
		t.Fatalf("got %d panel_final rows, want 1: %+v", len(finalRows), finalRows)
	}
	for _, s := range seatRows {
		if s.WorkerModel != "" || s.WorkerSessionID != "" {
			t.Fatalf("panel_seat leaked worker attribution: %+v", s)
		}
		if s.PanelID != rep.JudgePanel.PanelID || s.PanelRound != 1 || s.PanelSeat < 1 || s.PanelSeat > 3 || s.ConsensusPolicy != "2/3" {
			t.Fatalf("panel_seat missing v15 panel columns: %+v", s)
		}
	}
	fin := finalRows[0]
	if fin.WorkerModel != "inferred-worker-model" || fin.WorkerSessionID != "inferred-sess-1" {
		t.Fatalf("panel_final missing inferred worker attribution: %+v", fin)
	}
	if fin.PanelID != rep.JudgePanel.PanelID || fin.PanelRound != 1 || fin.PanelSeat != 0 || fin.ConsensusPolicy != "2/3" || fin.Verdict != "PASS" {
		t.Fatalf("panel_final missing v15 panel columns: %+v", fin)
	}

	// Text output includes panel summary and trims whitespace around --judge-models entries.
	textOut, errStr, code := runCLIWithErr(
		"gate", "feat-panel", "--home", home, "--dir", repo,
		"--judge", "verify panelAdd", "--judge-panel", "--judge-models", " m1 , m2 , m3 ",
	)
	if code != 0 || !strings.Contains(textOut, "gate: PASS (") || !strings.Contains(textOut, "judge panel:2/3=PASS, 1/2 tries)") {
		t.Fatalf("gate --judge-panel text failed: code=%d out=%q err=%q", code, textOut, errStr)
	}
}

func TestJudgePanelCLIDisagreementEscalation(t *testing.T) {
	repo := initCLITestRepo(t)
	home, binDir := t.TempDir(), t.TempDir()
	stageParallelAuthHome(t, home, true, binDir)

	commitBranchFilesT(t, repo, "feat-escalate", map[string]string{
		"esc.go": "package main\n\nfunc escVal() int { return 42 }\n",
	})
	writeFakeCLIPanelAgy(t, binDir, map[string]string{
		"m1": `{"verdict":"PASS","reason":"m1 approves change"}`,
		"m2": `{"verdict":"PASS","reason":"m2 approves change"}`,
		"m3": `{"verdict":"FAIL","reason":"m3 insists on extra check"}`,
	})

	var calls atomic.Int32
	origExec := iso.JudgeExecFunc
	iso.JudgeExecFunc = func(ctx context.Context, opts iso.JudgeExecOptions) (iso.JudgeExecOutput, error) {
		calls.Add(1)
		return origExec(ctx, opts)
	}
	defer func() { iso.JudgeExecFunc = origExec }()

	outStr, errStr, code := runCLIWithErr(
		"gate", "feat-escalate", "--home", home, "--dir", repo,
		"--judge", "verify escVal", "--judge-panel", "--panel-consensus", "3/3",
		"--judge-models", "m1,m2,m3", "--json",
	)
	if code != 1 {
		t.Fatalf("3/3 persistent split expected exit 1, got code=%d out=%q err=%q", code, outStr, errStr)
	}
	if got := calls.Load(); got != 6 {
		t.Fatalf("expected exactly 6 judge calls (3 seats x 2 tries, never try 3), got %d", got)
	}
	var rep gate.GateReport
	if err := json.Unmarshal([]byte(outStr), &rep); err != nil {
		t.Fatalf("unmarshal GateReport: %v (out=%q)", err, outStr)
	}
	if rep.OK || rep.JudgeVerdict != "ESCALATE" || rep.JudgeModel != "panel:3/3" {
		t.Fatalf("unexpected escalate report: ok=%v verdict=%q model=%q", rep.OK, rep.JudgeVerdict, rep.JudgeModel)
	}
	if rep.JudgePanel == nil || rep.JudgePanel.Tries != 2 || rep.JudgePanel.MaxTries != 2 || len(rep.JudgePanel.Rounds) != 2 {
		t.Fatalf("unexpected escalate JudgePanel: %+v", rep.JudgePanel)
	}
	artPath := rep.JudgePanel.ArtifactPath
	wantDir := filepath.Join(repo, ".agents", "scratch", "agents")
	if !strings.HasPrefix(artPath, wantDir+string(filepath.Separator)) || !strings.HasPrefix(filepath.Base(artPath), "judge-panel-") {
		t.Fatalf("artifact path %q not under %s/judge-panel-*.md", artPath, wantDir)
	}
	fi, err := os.Stat(artPath)
	if err != nil {
		t.Fatalf("stat dissent artifact %q: %v", artPath, err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("dissent artifact perm=%04o, want 0600", fi.Mode().Perm())
	}
	body, err := os.ReadFile(artPath)
	if err != nil {
		t.Fatalf("read dissent artifact: %v", err)
	}
	for _, want := range []string{"## Round 1", "## Round 2", "m1 approves change", "m3 insists on extra check"} {
		if !strings.Contains(string(body), want) {
			t.Fatalf("dissent artifact missing %q:\n%s", want, string(body))
		}
	}
	if strings.Contains(string(body), "## Round 3") {
		t.Fatalf("dissent artifact unexpectedly contains Round 3:\n%s", string(body))
	}
	rows := queryJudgeVerdictsT(t, home, repo)
	seatCount, finalCount := 0, 0
	for _, r := range rows {
		if r.RowKind == "panel_seat" {
			seatCount++
			if r.WorkerModel != "" || r.WorkerSessionID != "" {
				t.Fatalf("panel_seat leaked worker attribution: %+v", r)
			}
		} else if r.RowKind == "panel_final" {
			finalCount++
			if r.Verdict != "ESCALATE" || r.PanelRound != 2 {
				t.Fatalf("unexpected panel_final row: %+v", r)
			}
		}
	}
	if seatCount != 6 || finalCount != 1 {
		t.Fatalf("metrics rows want 6 panel_seat + 1 panel_final, got %d + %d", seatCount, finalCount)
	}
}

func TestJudgePanelCLILandForwarding(t *testing.T) {
	repo := initCLITestRepo(t)
	home, binDir := t.TempDir(), t.TempDir()
	setTestHomeWithAuth(t, home, true)
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	commitBranchFilesT(t, repo, "feat-land-panel", map[string]string{
		"lp.go":      "package main\n\nfunc lpVal() int { return 7 }\n",
		"lp_test.go": "package main\n\nimport \"testing\"\n\nfunc TestLPVal(t *testing.T) {\n\tif lpVal() != 7 {\n\t\tt.Fatal(\"bad\")\n\t}\n}\n",
	})
	writeFakeCLIPanelAgy(t, binDir, map[string]string{
		"m1": `{"verdict":"PASS","reason":"land seat 1 ok"}`,
		"m2": `{"verdict":"PASS","reason":"land seat 2 ok"}`,
		"m3": `{"verdict":"FAIL","reason":"land seat 3 minor nit"}`,
	})

	outStr, errStr, code := runCLIWithErr(
		"land", "feat-land-panel", "--home", home, "--dir", repo,
		"--judge", "verify lpVal", "--judge-panel", "--panel-consensus", "2/3",
		"--judge-models", "m1,m2,m3", "--worker-model", "land-worker", "--worker-session", "land-sess-1", "--json",
	)
	if code != 0 {
		t.Fatalf("land --judge-panel failed: code=%d out=%q err=%q", code, outStr, errStr)
	}
	var landRep gate.LandReport
	if err := json.Unmarshal([]byte(outStr), &landRep); err != nil {
		t.Fatalf("unmarshal LandReport: %v (out=%q)", err, outStr)
	}
	if !landRep.OK || landRep.Gate == nil || landRep.Gate.JudgeVerdict != "PASS" || landRep.Gate.JudgePanel == nil {
		t.Fatalf("unexpected LandReport: %+v", landRep)
	}
	if len(landRep.Gate.JudgePanel.Rounds) != 1 || len(landRep.Gate.JudgePanel.Rounds[0].Seats) != 3 {
		t.Fatalf("unexpected land JudgePanel rounds: %+v", landRep.Gate.JudgePanel.Rounds)
	}
	rows := queryJudgeVerdictsT(t, home, repo)
	seatCount, finalCount := 0, 0
	for _, r := range rows {
		switch r.RowKind {
		case "panel_seat":
			seatCount++
			if r.WorkerModel != "" || r.WorkerSessionID != "" {
				t.Fatalf("land panel_seat leaked worker attribution: %+v", r)
			}
		case "panel_final":
			finalCount++
			if r.WorkerModel != "land-worker" || r.WorkerSessionID != "land-sess-1" || r.ConsensusPolicy != "2/3" {
				t.Fatalf("land panel_final mismatch: %+v", r)
			}
		}
	}
	if seatCount != 3 || finalCount != 1 {
		t.Fatalf("land metrics rows want 3 panel_seat + 1 panel_final, got %d + %d", seatCount, finalCount)
	}
}

func TestJudgePanelPrintGateText(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	printGateText(&buf, gate.GateReport{
		OK:           true,
		FilesChanged: 2,
		LinesAdded:   14,
		LinesDeleted: 3,
		JudgeModel:   "panel:2/3",
		JudgeVerdict: "PASS",
		JudgePanel: &gate.JudgePanelReport{
			Consensus: "2/3",
			Tries:     1,
			MaxTries:  2,
			Verdict:   "PASS",
		},
	})
	want := "gate: PASS (2 file(s), +14/-3; judge panel:2/3=PASS, 1/2 tries)\n"
	if got := buf.String(); got != want {
		t.Fatalf("printGateText(panel) = %q, want %q", got, want)
	}
}

func TestJudgePanelRecordVerdictAttributionGuard(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	repo := initCLITestRepo(t)
	seedRecentWorkerSessionT(t, home, repo, "inferred-worker", "inferred-sess")
	recFn := recordGateJudgeVerdict(home)

	seatRec := gate.JudgeVerdictRecord{
		TS: time.Now().UnixMilli(), ProjectRoot: repo, Target: "feat-x",
		Model: "m1", WorkerModel: "should-clear", WorkerSessionID: "should-clear",
		CriterionHash: "abc123", Verdict: "PASS",
		PanelID: "p-123", PanelRound: 2, PanelSeat: 1, ConsensusPolicy: "3/3", RowKind: "panel_seat",
	}
	if err := recFn(seatRec); err != nil {
		t.Fatalf("record panel_seat: %v", err)
	}
	finalRec := gate.JudgeVerdictRecord{
		TS: time.Now().UnixMilli(), ProjectRoot: repo, Target: "feat-x",
		Model: "panel:3/3", CriterionHash: "abc123", Verdict: "PASS",
		PanelID: "p-123", PanelRound: 2, PanelSeat: 0, ConsensusPolicy: "3/3", RowKind: "panel_final",
	}
	if err := recFn(finalRec); err != nil {
		t.Fatalf("record panel_final: %v", err)
	}

	rows := queryJudgeVerdictsT(t, home, repo)
	if len(rows) != 2 {
		t.Fatalf("got %d rows, want 2: %+v", len(rows), rows)
	}
	for _, r := range rows {
		if r.PanelID != "p-123" || r.PanelRound != 2 || r.ConsensusPolicy != "3/3" {
			t.Fatalf("missing panel columns in row: %+v", r)
		}
		if r.RowKind == "panel_seat" {
			if r.WorkerModel != "" || r.WorkerSessionID != "" || r.PanelSeat != 1 {
				t.Fatalf("panel_seat violated attribution guard: %+v", r)
			}
		} else if r.RowKind == "panel_final" {
			if r.WorkerModel != "inferred-worker" || r.WorkerSessionID != "inferred-sess" || r.PanelSeat != 0 {
				t.Fatalf("panel_final missing inferred attribution: %+v", r)
			}
		} else {
			t.Fatalf("unexpected row_kind %q", r.RowKind)
		}
	}
}
