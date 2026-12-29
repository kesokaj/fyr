package main

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/eval"
	"github.com/kesokaj/fyr/internal/gc"
	"github.com/kesokaj/fyr/internal/harness"
	"github.com/kesokaj/fyr/internal/metrics"
	"github.com/kesokaj/fyr/internal/redact"
	"github.com/kesokaj/fyr/internal/trail"
)

// TestEvalVerbRecord is the trial record's golden path over the fake agy
// with --runs 2 and one ERROR (SPEC-fyr-eval § The testing record): each
// trial's line, the summary counting graded trials and errors, the title's
// k and errors, the header naming k, the model, agy, the harness and the
// suite's Wilson interval, the per-trial columns, and the per-row table.
func TestEvalVerbRecord(t *testing.T) {
	r := newEvalRig(t, "", false)
	mark := filepath.Join(r.ctl, "flaky-once")
	suite := evalSuite + "| `flaky` | `if test -e '" + mark + "'; then true; else touch '" + mark + "'; exit 1; fi` | say ok |  | `grep -q 'agy says ok' \"$OUT\"` |  | named |\n"
	r.mustRun(strings.NewReader(suite), "record", "add", "guide", "--id", "GUIDE-eval", "--title", "suite", "--home", r.home)
	r.mustRun(nil, "record", "export", "--home", r.home)
	r.git("add", "-A")
	r.git("commit", "-qm", "the suite")
	// Sessions 1 and 2 are ok's, 3 is flaky's second trial: the header
	// names the models the store holds for the run's trials.
	r.templateModel("1", "gemini-x", "C1")
	r.templateModel("2", "gemini-x", "C2")
	r.templateModel("3", "gemini-y", "C3")
	out, code := r.eval("--runs", "2", "ok", "flaky")
	if code != 1 {
		t.Fatalf("exit %d, want 1 for the ERROR trial:\n%s", code, out)
	}
	session := `\d+s \(\d+s session\)  6 tok  \S+/`
	for _, line := range []string{
		`eval: ok#1  PASS  agy exit 0  ` + session + `ok/1`,
		`eval: ok#2  PASS  agy exit 0  ` + session + `ok/2`,
		`eval: flaky#1  ERROR \(setup; setup failed\)  agy exit -1  \d+s  \S+/flaky/1`,
		`eval: flaky#2  PASS  agy exit 0  ` + session + `flaky/2`,
	} {
		if !regexp.MustCompile(`(?m)^` + line + `$`).MatchString(out) {
			t.Errorf("no line %s:\n%s", line, out)
		}
	}
	m := regexp.MustCompile(`(?m)^eval: 3 of 3 PASS, 1 error; record (TEST-\S+)$`).FindStringSubmatch(out)
	if m == nil {
		t.Fatalf("summary: want 3 of 3 PASS, 1 error:\n%s", out)
	}
	got := r.mustRun(nil, "record", "get", m[1], "--home", r.home)
	key := harnessKey(harness.Source{Dir: r.harness})
	for _, want := range []string{
		" PASS at " + gitShort(r.project) + " (k=2, 1 error)\n",
		"- runs per row: 2; estimator: c/n over graded trials; pass^k = C(c,k)/C(n,k)\n",
		"- model: mixed (gemini-x, gemini-y); agy: agy-fake 9.9; harness: " + key + "\n",
		"- interval: Wilson 95%, per row below and over rows for the suite: [0.34, 1.00]\n",
		"| row | trial | status | cause | reasons | agy exit | seconds | session s | tokens | sandbox |\n",
		"| `ok` | 1 | PASS | - | - | 0 | ",
		"| 6 | `",
		"| `flaky` | 1 | ERROR | setup | setup failed | -1 | ",
		"| row | n | c | errors | wilson95 | expect |\n|---|---|---|---|---|---|\n| `ok` | 2 | 2 | 0 | [0.34, 1.00] | - |\n| `flaky` | 1 | 1 | 1 | [0.21, 1.00] | - |\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the record lacks %q:\n%s", want, got)
		}
	}
	if !regexp.MustCompile("\\| `flaky` \\| 1 \\| ERROR \\| setup \\| setup failed \\| -1 \\| \\d+ \\| - \\| - \\| `").MatchString(got) {
		t.Errorf("the ERROR trial's session seconds and tokens are not -:\n%s", got)
	}
	if strings.Contains(got, "- agy: ") {
		t.Errorf("the old agy line is still in the header:\n%s", got)
	}
}

// TestEvalTally: the counts the title, summary and row table read: graded
// trials and passes, errors apart, rows in the order first run; the
// suite's interval is over rows with a graded trial, each scored c/n, and
// a run with none has no interval; the title's suffix shows only past one
// run per row or with an error.
func TestEvalTally(t *testing.T) {
	t.Parallel()
	res := func(row, status string) eval.Result { return eval.Result{Row: row, Status: status} }
	tl := tallyOf([]eval.Result{res("a", eval.StatusPass), res("b", eval.StatusError), res("a", eval.StatusFail), res("b", eval.StatusError)})
	if tl.pass != 1 || tl.graded != 2 || tl.errors != 2 || len(tl.rows) != 2 || tl.rows[0].row != "a" || tl.rows[1].row != "b" {
		t.Fatalf("tally %+v", tl)
	}
	if b := tl.rows[1]; b.n != 0 || b.c != 0 || b.errors != 2 || b.interval() != "n/a" {
		t.Errorf("row b %+v, interval %s; want n 0, 2 errors, n/a", b, b.interval())
	}
	if got := tl.suiteInterval(); got != "[0.05, 0.95]" {
		t.Errorf("suite interval %s, want [0.05, 0.95] (one row at 1/2)", got)
	}
	if got := tallyOf([]eval.Result{res("b", eval.StatusError)}).suiteInterval(); got != "n/a" {
		t.Errorf("suite interval with no graded trial: %s, want n/a", got)
	}
	for want, c := range map[string]struct{ runs, errors int }{"": {1, 0}, " (k=3, 0 errors)": {3, 0}, " (k=1, 2 errors)": {1, 2}} {
		if got := titleSuffix(c.runs, c.errors); got != want {
			t.Errorf("titleSuffix(%d, %d) = %q, want %q", c.runs, c.errors, got, want)
		}
	}
	for want, models := range map[string][]string{"unknown": nil, "gemini-a": {"gemini-a"}, "mixed (gemini-a, gemini-b)": {"gemini-a", "gemini-b"}} {
		if got := modelName(models); got != want {
			t.Errorf("modelName(%v) = %q, want %q", models, got, want)
		}
	}
}

// TestEvalTallyFromSuite: an indicator row stays in the record's row table
// but out of the suite's interval, and each row takes its own pooled expect
// match, printed "m of n"; a row with no match prints -.
func TestEvalTallyFromSuite(t *testing.T) {
	t.Parallel()
	res := func(row, status string) eval.Result { return eval.Result{Row: row, Status: status} }
	tl := tallyOf([]eval.Result{res("a", eval.StatusPass), res("ind", eval.StatusFail)})
	if got := tl.suiteInterval(); got != "[0.09, 0.91]" {
		t.Fatalf("before the kinds: %s, want [0.09, 0.91] (two rows, mean 1/2)", got)
	}
	tl.fromSuite(map[string]eval.Row{"a": {Kind: eval.KindCapability}, "ind": {Kind: eval.KindIndicator}},
		map[string]metrics.ExpectMatch{"a": {M: 1, N: 2}})
	if got := tl.suiteInterval(); got != "[0.21, 1.00]" {
		t.Errorf("the indicator row counted: %s, want [0.21, 1.00] (one row at 1)", got)
	}
	if got := tl.rows[0].expect.String(); got != "1 of 2" {
		t.Errorf("row a's expect: %s", got)
	}
	if got := tl.rows[1].expect.String(); got != "-" {
		t.Errorf("row ind's expect: %s", got)
	}
}

// TestEveryVerbSurvivesTheVerbList: an expect entry names a normalised verb,
// so every verb the binary has must survive metrics.Verb; one the allowlist
// lacks reduces to bare fyr and an expect on it can never be found.
func TestEveryVerbSurvivesTheVerbList(t *testing.T) {
	t.Parallel()
	for name := range allVerbs() {
		got := metrics.Verb("fyr " + name)
		if len(got) != 1 || got[0] != "fyr "+name {
			t.Errorf("fyr %s normalises to %q", name, got)
		}
	}
}

// TestEvalVerbRecordSuiteColumns: a long-header suite through the whole
// verb, so what recordEval reads from the suite and the store reaches the
// record: the expect match of the row's stored session (a run_command of
// git status, so 2 of 3), - for a row with no list, and an indicator row
// in the row table but out of the suite's interval and in the title's count.
func TestEvalVerbRecordSuiteColumns(t *testing.T) {
	r := newEvalRig(t, "", false)
	suite := "The suite.\n\n| id | setup | prompt | prompt2 | check | agent | grants | version | kind | cluster | expect |\n|---|---|---|---|---|---|---|---|---|---|---|\n" +
		"| `ex` |  | say ok |  | `grep -q 'agy says ok' \"$OUT\"` |  | named |  | regression |  | Bash,git status,Grep |\n" +
		"| `ind` |  | say ok |  | `false` |  | named |  | indicator |  |  |\n"
	r.mustRun(strings.NewReader(suite), "record", "add", "guide", "--id", "GUIDE-eval", "--title", "suite", "--home", r.home)
	r.mustRun(nil, "record", "export", "--home", r.home)
	r.git("add", "-A")
	r.git("commit", "-qm", "the suite")
	r.templateModel("1", "gemini-x", "C1")
	r.templateModel("2", "gemini-x", "C2")
	out, code := r.eval("ex", "ind")
	if code != 1 {
		t.Fatalf("exit %d, want 1 for the FAIL:\n%s", code, out)
	}
	m := regexp.MustCompile(`(?m)^eval: 1 of 2 PASS, 0 errors; record (TEST-\S+)$`).FindStringSubmatch(out)
	if m == nil {
		t.Fatalf("summary:\n%s", out)
	}
	got := r.mustRun(nil, "record", "get", m[1], "--home", r.home)
	for _, want := range []string{"Eval — 1 of 2 PASS at ", "- interval: Wilson 95%, per row below and over rows for the suite: [0.21, 1.00]\n",
		"| `ex` | 1 | 1 | 0 | [0.21, 1.00] | 2 of 3 |\n", "| `ind` | 1 | 0 | 0 | [0.00, 0.79] | - |\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("the record lacks %q:\n%s", want, got)
		}
	}
	view := r.mustRun(nil, "metrics", "evals", "--home", r.home)
	for _, want := range []string{"2 of 3", "suite: regression: 1 row, 1 graded trial; pass rate 1.00", "suite: indicator: 1 row, 1 graded trial"} {
		if !strings.Contains(view, want) {
			t.Errorf("the view lacks %q:\n%s", want, view)
		}
	}
}

func TestEvalTokenGuardsAndFormatting(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		n    int64
		want string
	}{
		{-5, "-"},
		{0, "-"},
		{6, "6"},
		{1_500, "1.5k"},
		{2_500_000, "2.5M"},
	} {
		if got := evalTokensCell(tc.n); got != tc.want {
			t.Errorf("evalTokensCell(%d) = %q, want %q", tc.n, got, tc.want)
		}
	}

	tmp := t.TempDir()
	home := filepath.Join(tmp, "fyr-home")
	sbDir := filepath.Join(tmp, "sb")
	agyHome(t, filepath.Join(sbDir, "home"), "C1")

	if got := evalSandboxTokens(home, eval.Result{Dir: sbDir}); got != 6 {
		t.Fatalf("evalSandboxTokens(valid) = %d, want 6", got)
	}
	if got := evalSandboxTokens(home, eval.Result{}); got != 0 {
		t.Errorf("evalSandboxTokens(empty Dir) = %d, want 0", got)
	}
	if got := evalSandboxTokens(home, eval.Result{Dir: sbDir, Reasons: []string{eval.ReasonProcs}}); got != 0 {
		t.Errorf("evalSandboxTokens(compromised) = %d, want 0", got)
	}

	symDir := filepath.Join(tmp, "sym")
	if err := os.MkdirAll(symDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(sbDir, "home"), filepath.Join(symDir, "home")); err != nil {
		t.Fatal(err)
	}
	if got := evalSandboxTokens(home, eval.Result{Dir: symDir}); got != 0 {
		t.Errorf("evalSandboxTokens(symlink home) = %d, want 0", got)
	}

	run := "2026-12-03-100000/ok/1"
	if err := ingestRow(home, eval.Result{Row: "ok", Run: run, Status: eval.StatusPass, Dir: sbDir}); err != nil {
		t.Fatalf("ingestRow: %v", err)
	}
	if got := trialRunTokens(home, run); got != 6 {
		t.Errorf("trialRunTokens(valid) = %d, want 6", got)
	}
	if got := trialRunTokens(home, ""); got != 0 {
		t.Errorf("trialRunTokens(empty run) = %d, want 0", got)
	}

	setEvalTestOverride(t, home, evalTestOverride{env: map[string]string{"HOME": home}})
	if got := evalSandboxTokens(home, eval.Result{Dir: sbDir}); got != 0 {
		t.Errorf("evalSandboxTokens(shared real home) = %d, want 0", got)
	}
	if got := trialRunTokens(home, run); got != 0 {
		t.Errorf("trialRunTokens(shared real home) = %d, want 0", got)
	}
}

func TestEvalRecordBodySanitizesCLI(t *testing.T) {
	t.Parallel()
	root := t.TempDir()

	// Printable agy version stays intact on the header line.
	clean := evalRecord{
		root:  root,
		src:   harness.Source{Version: "v1.0.0"},
		cli:   "agy-fake 1.2.3",
		key:   "abc1234",
		model: "gemini-x",
		runs:  1,
	}.body()
	if !strings.Contains(clean, "- model: gemini-x; agy: agy-fake 1.2.3; harness: abc1234\n") {
		t.Errorf("clean evalRecord.body missing expected header line:\n%s", clean)
	}

	// ANSI escape, CR/LF, bidi override, and NUL in e.cli must be replaced by
	// search.Printable so they cannot inject into stored testing records.
	dirty := evalRecord{
		root:  root,
		src:   harness.Source{Version: "v1.0.0"},
		cli:   "agy \x1b[31m1.0\x1b[0m\r\n\u202e\x00fake",
		key:   "abc1234",
		model: "gemini-x",
		runs:  1,
	}.body()
	if strings.ContainsAny(dirty, "\x1b\r\u202e\x00") {
		t.Errorf("evalRecord.body left raw ANSI/control/bidi characters in body:\n%q", dirty)
	}
	wantLine := "- model: gemini-x; agy: agy ?[31m1.0?[0m????fake; harness: abc1234\n"
	if !strings.Contains(dirty, wantLine) {
		t.Errorf("evalRecord.body missing sanitized header line %q:\n%s", wantLine, dirty)
	}
}

func TestEvalRecordTestSourceNoSecretMatches(t *testing.T) {
	t.Parallel()
	data, err := os.ReadFile("eval_record_test.go")
	if err != nil {
		t.Fatal(err)
	}
	for i, line := range strings.Split(string(data), "\n") {
		if redact.Redact(line) != line {
			t.Errorf("eval_record_test.go:%d matched redaction pattern", i+1)
		}
	}
}

func TestEvalExpectSkillSummaryAndTrialPersistence(t *testing.T) {
	t.Parallel()
	t.Run("checked persists skill and skill_loaded 1/0 with summary suffix", func(t *testing.T) {
		t.Parallel()
		r := newParallelEvalRig(t, evalSuite, true)
		r.setOverride(func(ov *evalTestOverride) {
			ov.run = func(_ context.Context, o eval.Options, rows []eval.Row) ([]eval.Result, error) {
				now := time.Now().UTC()
				return []eval.Result{
					{
						Row: rows[0].ID, Trial: 1, Run: "2026-12-14-100000/ok/1", Status: eval.StatusPass,
						Started: now, Seconds: 2, Dir: filepath.Join(o.Home, "sb1"),
						SkillChecked: true, SkillLoaded: true, LoadedSkills: []string{"golang"},
					},
					{
						Row: rows[1].ID, Trial: 1, Run: "2026-12-14-100000/two/1", Status: eval.StatusPass,
						Started: now, Seconds: 3, Dir: filepath.Join(o.Home, "sb2"),
						SkillChecked: true, SkillLoaded: false,
					},
				}, nil
			}
		})
		out, code := r.eval("--expect-skill", "golang, fyr-swarm, golang", "ok", "two")
		if code != 0 {
			t.Fatalf("eval --expect-skill: exit %d\n%s", code, out)
		}
		wantSummary := regexp.MustCompile(`(?m)^eval: 2 of 2 PASS, 0 errors; record TEST-\S+, skill_loaded=1/2$`)
		if !wantSummary.MatchString(out) {
			t.Fatalf("summary missing skill_loaded=1/2:\n%s", out)
		}
		trials := exported(t, r.home, "trials")
		if len(trials) != 2 {
			t.Fatalf("len(trials) = %d, want 2: %v", len(trials), trials)
		}
		gotByRun := map[string]map[string]any{}
		for _, tr := range trials {
			gotByRun[str(tr["run"])] = tr
		}
		if tr1 := gotByRun["2026-12-14-100000/ok/1"]; tr1["skill"] != "golang,fyr-swarm" || tr1["skill_loaded"] != float64(1) {
			t.Errorf("trial 1 = %v, want skill=golang,fyr-swarm skill_loaded=1", tr1)
		}
		if tr2 := gotByRun["2026-12-14-100000/two/1"]; tr2["skill"] != "golang,fyr-swarm" || tr2["skill_loaded"] != float64(0) {
			t.Errorf("trial 2 = %v, want skill=golang,fyr-swarm skill_loaded=0", tr2)
		}
	})

	t.Run("omitted keeps summary byte-identical and stores skill_loaded -1", func(t *testing.T) {
		t.Parallel()
		r := newParallelEvalRig(t, evalSuite, true)
		r.setOverride(func(ov *evalTestOverride) {
			ov.run = func(_ context.Context, o eval.Options, rows []eval.Row) ([]eval.Result, error) {
				return []eval.Result{{
					Row: rows[0].ID, Trial: 1, Run: "2026-12-14-100001/ok/1", Status: eval.StatusPass,
					Started: time.Now().UTC(), Seconds: 1, Dir: filepath.Join(o.Home, "sb1"),
				}}, nil
			}
		})
		out, code := r.eval("ok")
		if code != 0 {
			t.Fatalf("eval ok: exit %d\n%s", code, out)
		}
		if !recordIDLine.MatchString(out) || strings.Contains(out, "skill_loaded=") {
			t.Fatalf("unchecked summary unexpected:\n%s", out)
		}
		trials := exported(t, r.home, "trials")
		if len(trials) != 1 {
			t.Fatalf("len(trials) = %d, want 1", len(trials))
		}
		if trials[0]["skill"] != "" || trials[0]["skill_loaded"] != float64(-1) {
			t.Errorf("unchecked trial = %v, want skill=\"\" skill_loaded=-1", trials[0])
		}
	})

	t.Run("summary line formats 0/2 when checked and none loaded", func(t *testing.T) {
		t.Parallel()
		got := evalSummaryLine(2, 2, 0, "TEST-1", []string{"golang"}, []eval.Result{{SkillChecked: true, SkillLoaded: false}, {SkillChecked: true, SkillLoaded: false}})
		if got != "eval: 2 of 2 PASS, 0 errors; record TEST-1, skill_loaded=0/2" {
			t.Errorf("evalSummaryLine = %q", got)
		}
		unch := evalSummaryLine(2, 2, 0, "TEST-1", nil, []eval.Result{{SkillChecked: true, SkillLoaded: true}})
		if unch != "eval: 2 of 2 PASS, 0 errors; record TEST-1" {
			t.Errorf("unchecked evalSummaryLine = %q", unch)
		}
	})

	t.Run("mixed PASS and unchecked ERROR excludes ERROR from denominator and stores -1", func(t *testing.T) {
		t.Parallel()
		r := newParallelEvalRig(t, evalSuite, true)
		r.setOverride(func(ov *evalTestOverride) {
			ov.run = func(_ context.Context, o eval.Options, rows []eval.Row) ([]eval.Result, error) {
				now := time.Now().UTC()
				return []eval.Result{
					{
						Row: rows[0].ID, Trial: 1, Run: "2026-12-14-100002/ok/1", Status: eval.StatusPass,
						Started: now, Seconds: 2, Dir: filepath.Join(o.Home, "sb1"),
						SkillChecked: true, SkillLoaded: true, LoadedSkills: []string{"golang"},
					},
					{
						Row: rows[1].ID, Trial: 1, Run: "2026-12-14-100002/two/1", Status: eval.StatusError,
						Cause: eval.ReasonSetup, Started: now, Seconds: 1, Dir: filepath.Join(o.Home, "sb2"),
						SkillChecked: false, SkillLoaded: false,
					},
				}, nil
			}
		})
		out, code := r.eval("--expect-skill", "golang", "ok", "two")
		if code != 1 {
			t.Fatalf("eval mixed --expect-skill: exit %d, want 1\n%s", code, out)
		}
		wantSummary := regexp.MustCompile(`(?m)^eval: 1 of 1 PASS, 1 error; record TEST-\S+, skill_loaded=1/1$`)
		if !wantSummary.MatchString(out) {
			t.Fatalf("mixed summary missing skill_loaded=1/1:\n%s", out)
		}
		trials := exported(t, r.home, "trials")
		gotByRun := map[string]map[string]any{}
		for _, tr := range trials {
			gotByRun[str(tr["run"])] = tr
		}
		if tr1 := gotByRun["2026-12-14-100002/ok/1"]; tr1["skill"] != "golang" || tr1["skill_loaded"] != float64(1) {
			t.Errorf("checked trial = %v, want skill=golang skill_loaded=1", tr1)
		}
		if tr2 := gotByRun["2026-12-14-100002/two/1"]; tr2["skill"] != "golang" || tr2["skill_loaded"] != float64(-1) {
			t.Errorf("unchecked ERROR trial = %v, want skill=golang skill_loaded=-1", tr2)
		}
	})

	t.Run("all-ERROR unchecked run omits skill_loaded summary suffix and stores -1", func(t *testing.T) {
		t.Parallel()
		r := newParallelEvalRig(t, evalSuite, true)
		r.setOverride(func(ov *evalTestOverride) {
			ov.run = func(_ context.Context, o eval.Options, rows []eval.Row) ([]eval.Result, error) {
				return []eval.Result{{
					Row: rows[0].ID, Trial: 1, Run: "2026-12-14-100003/ok/1", Status: eval.StatusError,
					Cause: eval.ReasonInterrupted, Started: time.Now().UTC(), Seconds: 1,
					Dir: filepath.Join(o.Home, "sb1"), SkillChecked: false, SkillLoaded: false,
				}}, nil
			}
		})
		out, code := r.eval("--expect-skill", "golang", "ok")
		if code != 1 {
			t.Fatalf("eval all-error --expect-skill: exit %d, want 1\n%s", code, out)
		}
		if strings.Contains(out, "skill_loaded=") {
			t.Fatalf("all-error summary unexpectedly contained skill_loaded=:\n%s", out)
		}
		trials := exported(t, r.home, "trials")
		if len(trials) != 1 || trials[0]["skill"] != "golang" || trials[0]["skill_loaded"] != float64(-1) {
			t.Errorf("all-error trial = %v, want skill=golang skill_loaded=-1", trials)
		}
	})
}

func makeFakeEvalTrialDir(t *testing.T, sbRoot, stamp, row string, trial int) string {
	t.Helper()
	dir := filepath.Join(sbRoot, stamp, row, "1")
	if trial == 2 {
		dir = filepath.Join(sbRoot, stamp, row, "2")
	}
	appDir := filepath.Join(dir, "app")
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if out, err := trail.Command(appDir, "init", "-q", "-b", "main").CombinedOutput(); err != nil {
		t.Fatalf("git init %s: %v\n%s", appDir, err, out)
	}
	for _, rel := range []string{
		"home/.cache/big.bin",
		"home/.local/bin/fyr",
		"home/.gemini/antigravity-cli/note.txt",
		"tmp/scratch.txt",
		"agy.log",
	} {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("payload\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestEvalCleanupPostRecordAndKeepSandboxes(t *testing.T) {
	t.Parallel()
	t.Run("default deletes PASS and strips FAIL and prunes empty run dir", func(t *testing.T) {
		t.Parallel()
		r := newParallelEvalRig(t, evalSuite+"| `failrow` |  | say fail |  | `false` |  | named |\n", true)
		var okDir, failDir, okRunDir string
		r.setOverride(func(ov *evalTestOverride) {
			ov.run = func(_ context.Context, o eval.Options, _ []eval.Row) ([]eval.Result, error) {
				sbRoot := eval.ProjectSandboxRoot(o.Home, o.Root)
				okDir = makeFakeEvalTrialDir(t, sbRoot, "2026-12-15-100001", "ok", 1)
				okRunDir = filepath.Join(sbRoot, "2026-12-15-100001")
				failDir = makeFakeEvalTrialDir(t, sbRoot, "2026-12-15-100002", "failrow", 1)
				return []eval.Result{
					{Row: "ok", Trial: 1, Run: "2026-12-15-100001/ok/1", Status: eval.StatusPass, Started: time.Now().UTC(), Seconds: 1, Dir: okDir},
					{Row: "failrow", Trial: 1, Run: "2026-12-15-100002/failrow/1", Status: eval.StatusFail, Cause: eval.ReasonCheck, Started: time.Now().UTC(), Seconds: 1, Dir: failDir},
				}, nil
			}
		})
		out, code := r.eval("ok", "failrow")
		if code != 1 {
			t.Fatalf("eval mixed exit=%d, want 1:\n%s", code, out)
		}
		if _, err := os.Lstat(okDir); !os.IsNotExist(err) {
			t.Errorf("PASS trial dir still exists: %v", err)
		}
		if _, err := os.Lstat(okRunDir); !os.IsNotExist(err) {
			t.Errorf("empty PASS run dir not pruned: %v", err)
		}
		for _, gone := range []string{"home/.cache", "home/.local/bin/fyr", "app/.git", "tmp"} {
			if _, err := os.Lstat(filepath.Join(failDir, filepath.FromSlash(gone))); !os.IsNotExist(err) {
				t.Errorf("FAIL stripped path %s still exists: %v", gone, err)
			}
		}
		for _, kept := range []string{"home/.gemini/antigravity-cli/note.txt", "agy.log", gc.DirMarkerFile} {
			if _, err := os.Lstat(filepath.Join(failDir, filepath.FromSlash(kept))); err != nil {
				t.Errorf("FAIL retained path %s missing: %v", kept, err)
			}
		}
	})

	t.Run("keep-sandboxes preserves PASS and FAIL trees and list rejects it", func(t *testing.T) {
		t.Parallel()
		r := newParallelEvalRig(t, evalSuite, true)
		if out, code := r.eval("--list", "--keep-sandboxes"); code != 2 || !strings.Contains(out, "--keep-sandboxes") {
			t.Fatalf("--list --keep-sandboxes exit=%d out=%q, want 2", code, out)
		}
		var okDir string
		r.setOverride(func(ov *evalTestOverride) {
			ov.run = func(_ context.Context, o eval.Options, _ []eval.Row) ([]eval.Result, error) {
				okDir = makeFakeEvalTrialDir(t, eval.ProjectSandboxRoot(o.Home, o.Root), "2026-12-15-100003", "ok", 1)
				return []eval.Result{{Row: "ok", Trial: 1, Run: "2026-12-15-100003/ok/1", Status: eval.StatusPass, Started: time.Now().UTC(), Seconds: 1, Dir: okDir}}, nil
			}
		})
		if out, code := r.eval("--keep-sandboxes", "ok"); code != 0 {
			t.Fatalf("eval --keep-sandboxes exit=%d:\n%s", code, out)
		}
		if _, err := os.Lstat(filepath.Join(okDir, "home", ".cache", "big.bin")); err != nil {
			t.Errorf("--keep-sandboxes deleted PASS sandbox: %v", err)
		}
	})

	t.Run("failed ingest preserves trial sandbox", func(t *testing.T) {
		t.Parallel()
		r := newParallelEvalRig(t, evalSuite, true)
		var okDir string
		r.setOverride(func(ov *evalTestOverride) {
			ov.run = func(_ context.Context, o eval.Options, _ []eval.Row) ([]eval.Result, error) {
				okDir = makeFakeEvalTrialDir(t, eval.ProjectSandboxRoot(o.Home, o.Root), "2026-12-15-100004", "ok", 1)
				// Corrupt conversations DB so ingestRow fails while brain.Add succeeds.
				convDir := filepath.Join(okDir, "home", ".gemini", "antigravity-cli", "conversations")
				if err := os.MkdirAll(convDir, 0o755); err != nil {
					t.Fatal(err)
				}
				// Make metrics.db unreadable directory to force ingestRow/recordTrialInput failure.
				metricsPath := metrics.Path(o.Home)
				_ = os.RemoveAll(metricsPath)
				if err := os.MkdirAll(metricsPath, 0o755); err != nil {
					t.Fatal(err)
				}
				return []eval.Result{{Row: "ok", Trial: 1, Run: "2026-12-15-100004/ok/1", Status: eval.StatusPass, Started: time.Now().UTC(), Seconds: 1, Dir: okDir}}, nil
			}
		})
		if out, code := r.eval("ok"); code != 1 {
			t.Fatalf("eval failed-ingest exit=%d, want 1:\n%s", code, out)
		}
		if _, err := os.Lstat(okDir); err != nil {
			t.Errorf("failed-ingest trial sandbox was deleted: %v", err)
		}
	})

	t.Run("symlinked runDir outside sandbox root is refused", func(t *testing.T) {
		t.Parallel()
		r := newParallelEvalRig(t, evalSuite, true)
		outside := t.TempDir()
		victim := filepath.Join(outside, "ok", "1")
		if err := os.MkdirAll(filepath.Join(victim, "home"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(victim, "keep.txt"), []byte("precious\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		r.setOverride(func(ov *evalTestOverride) {
			ov.run = func(_ context.Context, o eval.Options, _ []eval.Row) ([]eval.Result, error) {
				sbRoot := eval.ProjectSandboxRoot(o.Home, o.Root)
				if err := os.MkdirAll(sbRoot, 0o755); err != nil {
					t.Fatal(err)
				}
				symRun := filepath.Join(sbRoot, "2026-12-15-100005")
				if err := os.Symlink(outside, symRun); err != nil {
					t.Fatal(err)
				}
				return []eval.Result{{
					Row: "ok", Trial: 1, Run: "2026-12-15-100005/ok/1", Status: eval.StatusPass,
					Started: time.Now().UTC(), Seconds: 1, Dir: filepath.Join(symRun, "ok", "1"),
				}}, nil
			}
		})
		if out, code := r.eval("ok"); code != 0 {
			t.Fatalf("eval symlink runDir exit=%d:\n%s", code, out)
		}
		if _, err := os.Lstat(filepath.Join(victim, "keep.txt")); err != nil {
			t.Errorf("symlinked runDir allowed deletion outside sandbox root: %v", err)
		}
	})
}
