package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"

	"github.com/kesokaj/fyr/internal/brain"
	"github.com/kesokaj/fyr/internal/eval"
	"github.com/kesokaj/fyr/internal/harness"
	fyrisolate "github.com/kesokaj/fyr/internal/isolate"
	"github.com/kesokaj/fyr/internal/metrics"
	"github.com/kesokaj/fyr/internal/search"
	"github.com/kesokaj/fyr/internal/trail"
)

// suiteID is the guide record that holds a project's suite (plan fyr-eval D2).
const suiteID = "GUIDE-eval"

// evalSelf is the fyr each sandbox installs and lists records with; a test
// replaces it, since the test binary is not a fyr.
var evalSelf = os.Executable

// evalRun is eval.Run; a test wraps it to land a signal before the first row.
var evalRun = eval.Run

// evalTestHook lets tests adjust eval.Options (e.g. RunnerIsolate and fake binary paths).
var evalTestHook func(*eval.Options)

// evalTestOverride holds per-home test seams stored in evalTestHomes
// (keyed by convHomeKey(home)) so parallel eval tests never mutate package
// globals or process environment.
type evalTestOverride struct {
	run            func(context.Context, eval.Options, []eval.Row) ([]eval.Result, error)
	self           func() (string, error)
	testHook       func(*eval.Options)
	accountHomeDir func() (string, error)
	env            map[string]string
}

var evalTestHomes sync.Map // convHomeKey(home) -> evalTestOverride

func evalTestOverrideFor(home string) (ov evalTestOverride, ok bool) {
	if home == "" {
		return ov, false
	}
	if v, found := evalTestHomes.Load(convHomeKey(home)); found {
		return v.(evalTestOverride), true
	}
	return ov, false
}

func evalRunForHome(home string) func(context.Context, eval.Options, []eval.Row) ([]eval.Result, error) {
	if ov, ok := evalTestOverrideFor(home); ok && ov.run != nil {
		return ov.run
	}
	return evalRun
}

func evalSelfForHome(home string) func() (string, error) {
	if ov, ok := evalTestOverrideFor(home); ok && ov.self != nil {
		return ov.self
	}
	return evalSelf
}

func evalTestHookForHome(home string) func(*eval.Options) {
	if ov, ok := evalTestOverrideFor(home); ok && ov.testHook != nil {
		return ov.testHook
	}
	return evalTestHook
}

func evalAccountHomeDirForHome(home string) func() (string, error) {
	if ov, ok := evalTestOverrideFor(home); ok && ov.accountHomeDir != nil {
		return ov.accountHomeDir
	}
	return accountHomeDir
}

func evalEnvForHome(home, key string) string {
	if ov, ok := evalTestOverrideFor(home); ok && ov.env != nil {
		if v, set := ov.env[key]; set {
			return v
		}
	}
	return os.Getenv(key)
}

func evalUserHomeDir(home string) (string, error) {
	if ov, ok := evalTestOverrideFor(home); ok && ov.env != nil {
		if v, set := ov.env["HOME"]; set {
			if v == "" {
				return "", errors.New("$HOME is not defined")
			}
			return v, nil
		}
	}
	return os.UserHomeDir()
}

// runEval serves `fyr eval` (spec SPEC-fyr-eval, ADR-065). Every refusal
// comes before anything is created, in the plan's step-0 order (D20); the
// --home refusal (ledger D37) comes right after the usage errors, before
// every refusal that reads the tree: not a checkout, no install source, the sandbox root, the suite and its HEAD copy,
// the rows, then the login and agy (inside eval.Run). The install source is
// resolved here rather than by the verb table's source flag, so its error is
// a refusal like the others (exit 2) and --list needs none.
func runEval(c *runtimeCtx) error {
	eo := evalOptsOf(c)
	names := c.fs.Args()
	if err := evalUsage(c, names); err != nil {
		return err
	}
	if why := evalHomeRefused(c.homeFlag, c.home); why != "" && !eo.list {
		return c.evalRefuse("%s", why)
	}
	wd, err := c.projectDir()
	if err != nil {
		return err
	}
	_, root, err := trail.Roots(wd)
	if err != nil {
		return c.evalRefuse("%s is not a git checkout", wd)
	}
	if eo.list {
		return listEval(c, root)
	}
	return execEvalTrials(c, root, names)
}

func execEvalTrials(c *runtimeCtx, root string, names []string) error {
	eo := evalOptsOf(c)
	o, src, rows, err := evalSetup(c, root, names)
	if err != nil {
		return err
	}
	// Before the first trial: every trial installs from the source as it is
	// now, so its key names the harness the trials ran (or "none" for --bare).
	harnessRef := evalHarnessRef(eo, src)
	var buf bytes.Buffer
	origOut := c.out
	if eo.jsonOut {
		o.Out = &buf
		c.out = &buf
		defer func() { c.out = origOut }()
	}
	// A hangup too: its default would kill fyr before the token link is
	// removed, and agy, in its own process group, would run on unattended.
	sig, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	if !eo.bare {
		refreshModelsBestEffort(sig, c.home)
	}
	results, err := evalRunForHome(c.home)(sig, o, rows)
	if err != nil {
		c.out = origOut
		return c.evalRefuse("%v", err)
	}
	stop()
	if len(results) == 0 {
		// Interrupted before the first row: nothing ran, so nothing is
		// recorded, and the export stays as the operator left it.
		if eo.jsonOut {
			if jerr := writeEvalRunJSON(origOut, harnessRef, nil, o.ExpectSkills, buf.String(), false, true); jerr != nil {
				return jerr
			}
			return exitCode(1)
		}
		fmt.Fprintln(c.out, "eval: interrupted before the first row; no record written")
		return exitCode(1)
	}
	labelHoldout(c, rows, results)
	err = recordEval(c, root, o, src, harnessRef, rows, results)
	if eo.jsonOut {
		if jerr := writeEvalRunJSON(origOut, harnessRef, results, o.ExpectSkills, buf.String(), err == nil, false); jerr != nil {
			return jerr
		}
	}
	return err
}

// listEval serves `fyr eval --list`: the working export's rows, each with
// its version and kind (ADR-085).
func listEval(c *runtimeCtx, root string) error {
	suite, err := loadEvalSuite(c, root, false)
	if err != nil {
		return c.evalRefuse("%v", err)
	}
	if evalOptsOf(c).jsonOut {
		return writeEvalListJSON(c, root, suite)
	}
	for _, r := range suite {
		agent, grants := r.Agent, "named"
		if agent == "" {
			agent = "-"
		}
		if _, wide := r.Wide(); wide {
			grants = "wide"
		}
		fmt.Fprintln(c.out, search.Printable(fmt.Sprintf("%s  %s  %s  v%d  %s", r.ID, agent, grants, r.Version, r.Kind)))
	}
	return nil
}

func evalHarnessRef(eo *evalOpts, src harness.Source) string {
	if eo.bare {
		return "none"
	}
	return harnessKey(src)
}

func resolveEvalSource(c *runtimeCtx, bare bool) (harness.Source, error) {
	if bare {
		return harness.Source{}, nil
	}
	return harness.ResolveSource(c.repoFlag, c.home, buildVersion())
}

// evalSetup makes every refusal that comes before a row runs, in the plan's
// step-0 order, and returns the run's options, its install source and its
// rows.
func evalSetup(c *runtimeCtx, root string, names []string) (eval.Options, harness.Source, []eval.Row, error) {
	eo := evalOptsOf(c)
	fail := func(err error) (eval.Options, harness.Source, []eval.Row, error) {
		return eval.Options{}, harness.Source{}, nil, err
	}
	src, err := resolveEvalSource(c, eo.bare)
	if err != nil {
		return fail(c.evalRefuse("%v", err))
	}
	realHome, err := evalUserHomeDir(c.home)
	if err != nil {
		return fail(c.evalRefuse("no home directory: %v", err))
	}
	self, err := evalSelfForHome(c.home)()
	if err != nil {
		return fail(c.evalRefuse("the running fyr: %v", err))
	}
	fixture := eo.fixture
	if fixture != "" {
		if fixture, err = filepath.Abs(fixture); err != nil {
			return fail(c.evalRefuse("--fixture: %v", err))
		}
		if err := trail.Command(fixture, "rev-parse", "--git-dir").Run(); err != nil {
			return fail(c.evalRefuse("--fixture %s is not a git repository", fixture))
		}
	}
	o := eval.Options{
		Root: root, Home: c.home, RealHome: realHome, Fixture: fixture, Self: self, Repo: src.Dir,
		Model: eo.model, Bare: eo.bare, Arm: effectiveEvalArm(eo), StageModelsPolicy: eo.stageModelsPolicy,
		ExpectSkills: eo.expectSkills, Runs: eo.runs, Parallel: eo.parallel, ACP: eo.acp, Runner: eo.runner,
		Out: c.out, BrainWatch: brain.SnapshotScopes,
		TrialTokens: func(r eval.Result) int64 { return evalSandboxTokens(c.home, r) },
	}
	if hook := evalTestHookForHome(c.home); hook != nil {
		hook(&o)
	}
	if err := eval.Preflight(o); err != nil {
		return fail(c.evalRefuse("%v", err))
	}
	suite, err := loadEvalSuite(c, root, true)
	if err != nil {
		return fail(c.evalRefuse("%v", err))
	}
	rows, err := eval.SelectRows(suite, names)
	if err != nil {
		return fail(c.evalRefuse("%v", err))
	}
	return o, src, rows, nil
}

// readSuite parses root's tracked suite file, eval.SuitePath, when it exists
// (ADR-500); else GUIDE-eval from root's brain store or trail export. With
// atHead it refuses a suite that differs from HEAD's (the file always; the
// record when .agents/trail.jsonl is present on disk or in HEAD), so a run
// always names the commit its scenarios came from (D3, D8); --list runs
// nothing and reads the working file or records alone (D19).
func readSuite(home, root string, atHead bool) ([]eval.Row, error) {
	if rows, found, err := eval.ReadTrackedSuite(root, atHead); found || err != nil {
		return rows, err
	}
	return readRecordSuite(home, root, atHead)
}

// readRecordSuite is readSuite's fallback: the GUIDE-eval record, for a
// checkout with no tracked suite file.
func readRecordSuite(home, root string, atHead bool) ([]eval.Row, error) {
	recs, ok, err := brain.ReadScope(home, root)
	if err != nil {
		var terr error
		recs, ok, terr = brain.ReadTrail(root)
		if terr != nil {
			return nil, terr
		}
		if !ok {
			return nil, err
		}
	}
	work, found := findRecord(recs, suiteID)
	if !ok || !found {
		return nil, fmt.Errorf("no %s record in %s", suiteID, filepath.Join(root, ".agents", "trail.jsonl"))
	}
	if atHead {
		_, diskErr := os.Lstat(filepath.Join(root, ".agents", "trail.jsonl"))
		out, headErr := trail.Command(root, "show", "HEAD:.agents/trail.jsonl").Output()
		if diskErr == nil || headErr == nil {
			notCommitted := fmt.Errorf("%s is not committed; commit it first", suiteID)
			if headErr != nil {
				return nil, notCommitted
			}
			headRecs, err := brain.ParseTrail(bytes.NewReader(out))
			if err != nil {
				return nil, fmt.Errorf("HEAD's trail.jsonl: %v", err)
			}
			head, found := findRecord(headRecs, suiteID)
			if !found {
				return nil, notCommitted
			}
			if head.Body != work.Body || head.Updated != work.Updated {
				return nil, fmt.Errorf("%s has uncommitted changes; commit them first", suiteID)
			}
		}
	}
	return eval.ParseSuite(work.Body)
}

func findRecord(recs []brain.Record, id string) (brain.Record, bool) {
	for _, r := range recs {
		if r.ID == id {
			return r, true
		}
	}
	return brain.Record{}, false
}

// ingestRow reads one trial's sandbox home into the metrics store under the
// label eval=<row>, its status as the outcome and its run on every session. A row that failed before its
// sandbox home existed has nothing to read; a sandbox that already existed is
// another invocation's and is never read as this one's; a sandbox the agent
// replaced may lead anywhere, the real home included; a link in place of
// the home, or of a directory on the way to its conversations, is never
// followed, whatever the reasons say (IN35 of the 2026-10-27 audit, and the
// security review of its fix).
func ingestRow(home string, r eval.Result) error {
	// Before any store opens: the row may have linked --home's state to the
	// real one since the start check (D37's security review).
	if real, shared := sharesRealState(home); shared {
		return fmt.Errorf("not ingested: --home now shares the real state of %s", real)
	}
	sb := filepath.Join(r.Dir, "home")
	// A row that left processes running is not read either: one that ignored
	// SIGTERM could swap a directory between this check and the ingest
	// (security review of the fix, round 2). Nor is one the machine could not
	// write, which read sandbox replaced until PLAN.md item 48.
	if !realDirs(sb, ".gemini", "antigravity-cli", "conversations") || fyrisolate.Compromised(r.Reasons) {
		return nil
	}
	outcome := strings.ToLower(r.Status)
	// An unregistered clone still has its sessions ingested, without record
	// events; the refusal is said after the ingest, as a failed ingest.
	regErr := registerClone(home, r.Dir, eval.ProcsChecked)
	s, err := metrics.Open(metrics.Path(home))
	if err != nil {
		return err
	}
	defer s.Close()
	var log bytes.Buffer
	brainHome := ""
	if regErr == nil && realDirs(sb, strings.Split(filepath.ToSlash(harness.StateDir), "/")...) && regularOrAbsent(brain.Path(sb)) {
		brainHome = sb
	}
	res, err := metrics.Ingest(s, metrics.Options{
		Home: home, Source: sb, BrainHome: brainHome, Label: "eval=" + r.Row, Outcome: outcome, Run: r.Run,
	}, &log)
	if err != nil {
		return err
	}
	if len(res.Failed) > 0 {
		return fmt.Errorf("%s failed: %s", strings.Join(res.Failed, ", "), strings.TrimSpace(log.String()))
	}
	if regErr != nil {
		return fmt.Errorf("the clone was not registered, so its sessions have no record events: %w", regErr)
	}
	return nil
}

// evalSandboxTokens sums generation tokens from a trial's sandbox conversations
// without touching the metrics store, skipping compromised or real-state homes.
func evalSandboxTokens(home string, r eval.Result) int64 {
	if r.Dir == "" {
		return 0
	}
	if _, shared := sharesRealState(home); shared {
		return 0
	}
	sb := filepath.Join(r.Dir, "home")
	if !realDirs(sb, ".gemini", "antigravity-cli", "conversations") || fyrisolate.Compromised(r.Reasons) {
		return 0
	}
	return metrics.SandboxTokens(home, sb)
}

// regularOrAbsent reports whether path does not exist or is a regular file
// (never a symlink or directory).
func regularOrAbsent(path string) bool {
	st, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return true
	}
	return err == nil && st.Mode().IsRegular()
}

// realDirs reports whether dir, and each of parts below it in turn, is a
// directory and not a link. A missing part below dir is fine: there is
// nothing to read there, and ingest finds nothing.
func realDirs(dir string, parts ...string) bool {
	if st, err := os.Lstat(dir); err != nil || !st.IsDir() {
		return false
	}
	for _, p := range parts {
		dir = filepath.Join(dir, p)
		st, err := os.Lstat(dir)
		if errors.Is(err, os.ErrNotExist) {
			return true
		}
		if err != nil || !st.IsDir() {
			return false
		}
	}
	return true
}

func evalSkillLoadedCounts(results []eval.Result) (loaded, checked int) {
	for _, r := range results {
		if !r.SkillChecked {
			continue
		}
		checked++
		if r.SkillLoaded {
			loaded++
		}
	}
	return loaded, checked
}

func evalSummaryLine(pass, graded, errs int, id string, expectSkills []string, results []eval.Result) string {
	line := fmt.Sprintf("eval: %d of %d PASS, %s; record %s", pass, graded, errorsText(errs), id)
	if len(expectSkills) > 0 {
		if loaded, checked := evalSkillLoadedCounts(results); checked > 0 {
			line += fmt.Sprintf(", skill_loaded=%d/%d", loaded, checked)
		}
	}
	return search.Printable(line)
}

func evalTrialSkillFields(expectSkills []string, r eval.Result) (string, *int) {
	if len(expectSkills) == 0 {
		return "", nil
	}
	joined := strings.Join(expectSkills, ",")
	if !r.SkillChecked {
		return joined, nil
	}
	v := 0
	if r.SkillLoaded {
		v = 1
	}
	return joined, &v
}

func evalTrialInput(r eval.Result, row eval.Row, key, cli string, o eval.Options, policyModel string, tok int64) metrics.TrialInput {
	t := trialOf(r, row, key, cli)
	skill, loaded := evalTrialSkillFields(o.ExpectSkills, r)
	return metrics.TrialInput{
		Run: t.Run, Label: t.Label, Harness: t.Harness, CLI: t.CLI,
		Status: t.Status, Cause: t.Cause, StartedAt: t.StartedAt, Seconds: t.Seconds,
		SetupSeconds: t.SetupSeconds, SessionSeconds: t.SessionSeconds, CheckSeconds: t.CheckSeconds,
		RowVersion: t.RowVersion, Kind: t.Kind, Cluster: t.Cluster, Expect: t.Expect,
		PolicyModel: trialText(policyModel), Skill: skill, Arm: trialText(o.Arm),
		Tokens: tok, SkillLoaded: loaded,
	}
}

func recordTrialInput(home string, t metrics.TrialInput) error {
	if real, shared := sharesRealState(home); shared {
		return fmt.Errorf("not recorded: --home now shares the real state of %s", real)
	}
	s, err := metrics.Open(metrics.Path(home))
	if err != nil {
		return err
	}
	defer s.Close()
	return s.RecordTrialInput(t)
}
