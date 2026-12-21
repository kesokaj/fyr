package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/kesokaj/fyr/internal/auto"
	"github.com/kesokaj/fyr/internal/brain"
	"github.com/kesokaj/fyr/internal/check"
	"github.com/kesokaj/fyr/internal/dream"
	"github.com/kesokaj/fyr/internal/eval"
	"github.com/kesokaj/fyr/internal/gc"
	"github.com/kesokaj/fyr/internal/harness"
	workisolate "github.com/kesokaj/fyr/internal/isolate"
	"github.com/kesokaj/fyr/internal/metrics"
	"github.com/kesokaj/fyr/internal/models"
	"github.com/kesokaj/fyr/internal/search"
	"github.com/kesokaj/fyr/internal/trail"
)

// autoOpts holds parsed flags for `fyr auto`.
type autoOpts struct {
	convIdle, file, class       string
	lines, limit                int
	all, dryRun, force, jsonOut bool
}

func autoOptsOf(c *runtimeCtx) *autoOpts {
	if o, ok := c.opts.(*autoOpts); ok {
		return o
	}
	o := &autoOpts{}
	if c.opts == nil {
		c.opts = o
	}
	return o
}

func autoVerb() verb {
	return verb{flags: registerAutoFlags, writesState: autoWritesState, positional: true, readsRepo: true, run: runAuto}
}

func autoWritesState(c *runtimeCtx) bool {
	if len(c.args) >= 1 && c.args[0] == "sim" {
		return len(c.args) >= 2 && (c.args[1] == "record" || c.args[1] == "merge")
	}
	// status and any --dry-run read; on, off, pause, resume and real run write auto.json or auto/.
	sub := c.fs.Arg(0)
	return !autoOptsOf(c).dryRun && (sub == "on" || sub == "off" || sub == "pause" || sub == "resume" || sub == "run")
}

func registerAutoFlags(c *runtimeCtx) {
	o := &autoOpts{}
	c.opts = o
	c.fs.StringVar(&o.convIdle, "conversation-idle", "", "on: how long a conversation sits untouched before rating, `D`, 5m to 7d (default 1h)")
	c.fs.StringVar(&o.file, "file", "", "check-drafts: JSONL `PATH` to validate (default .agents/scratch/agents/auto-drafts.jsonl)")
	c.fs.StringVar(&o.class, "class", "", "check-drafts: enforce draft allowlist for `CLASS`")
	c.fs.IntVar(&o.limit, "limit", 0, "log: alias for --lines, print the last `N` lines of auto.log")
	c.fs.IntVar(&o.lines, "lines", 0, "log: print the last `N` lines of auto.log (default 50)")
	c.fs.BoolVar(&o.all, "all", false, "log: print every line of auto.log")
	c.fs.BoolVar(&o.force, "force", false, "run: bypass the 4h model-run cooldown")
	c.fs.BoolVar(&o.dryRun, "dry-run", false, "print what would change, change nothing")
	c.fs.BoolVar(&o.jsonOut, "json", false, "print the result as JSON")
}

// autoEnv is the machine a run reads; a test replaces it, and nil is the real
// one.
var autoEnv auto.Env

// autoSubverbs are `fyr auto`'s subcommands, each with the flags it reads:
// a flag another one owns is a usage error, never one parsed and dropped.
var autoSubverbs = []string{"on", "off", "pause", "resume", "status", "run", "log", "check-drafts", "sim"}

var autoFlags = map[string]map[string]bool{
	"on":           {"conversation-idle": true, "dry-run": true, "json": true},
	"off":          {"dry-run": true, "json": true},
	"pause":        {"json": true},
	"resume":       {"json": true},
	"status":       {"json": true},
	"run":          {"dry-run": true, "force": true, "json": true},
	"log":          {"lines": true, "limit": true, "all": true, "json": true},
	"check-drafts": {"file": true, "class": true, "json": true},
	"sim": {
		"signal": true, "path": true, "status": true, "limit": true,
		"provenance": true, "json-in": true, "json": true,
	},
}

// runAuto needs no harness tree: `off` and `on` work on any place, and
// harness skill edits apply only when a clean checkout is present.
func runAuto(c *runtimeCtx) error {
	if len(c.args) > 0 && c.args[0] == "sim" {
		return runAutoSIM(c, c.args[1:])
	}
	ao := autoOptsOf(c)
	sub, subArg, err := parseAutoSub(c, ao)
	if err != nil {
		return err
	}
	if sub == "check-drafts" {
		return c.runAutoCheckDrafts(ao)
	}
	var buf bytes.Buffer
	out := c.out
	if ao.jsonOut {
		out = &buf
	}
	err = c.dispatchAutoSub(sub, subArg, auto.Options{Home: c.home, Out: out, DryRun: ao.dryRun, Force: ao.force})
	return finishAutoRun(c, ao, sub, &buf, err)
}

func (c *runtimeCtx) runAutoCheckDrafts(ao *autoOpts) error {
	if msg := c.autoCheckDraftsFlagError(ao); msg != "" {
		return usageErr(c.out, "auto", msg)
	}
	path, err := c.resolveDraftsCheckPath(ao.file)
	if err != nil {
		return c.checkDraftsExitError(ao, err)
	}
	data, err := readCheckDraftsFile(path)
	if err != nil {
		return c.checkDraftsExitError(ao, err)
	}
	rep := auto.CheckDrafts(ao.class, data)
	text := formatDraftCheckDiagnostics(rep)
	if ao.jsonOut {
		if jerr := writeAutoCheckDraftsJSON(c.out, path, rep, text); jerr != nil {
			return jerr
		}
	} else {
		fmt.Fprint(c.out, text)
	}
	if rep.Invalid > 0 {
		return exitCode(1)
	}
	return nil
}

func (c *runtimeCtx) checkDraftsExitError(ao *autoOpts, err error) error {
	msg := "fyr auto check-drafts: " + search.Printable(err.Error())
	if ao.jsonOut {
		if jerr := writeVerbExitErrorJSON(c.out, "auto", msg, msg); jerr != nil {
			return jerr
		}
		return exitCode(2)
	}
	fmt.Fprintln(c.out, msg)
	return exitCode(2)
}

func (c *runtimeCtx) autoCheckDraftsFlagError(ao *autoOpts) string {
	var fileGiven bool
	c.fs.Visit(func(f *flag.Flag) { fileGiven = fileGiven || f.Name == "file" })
	if fileGiven && strings.TrimSpace(ao.file) == "" {
		return "fyr auto check-drafts: --file cannot be empty"
	}
	if ao.class != "" && !auto.IsValidClass(ao.class) {
		return fmt.Sprintf("fyr auto check-drafts: unknown --class %q", ao.class)
	}
	return ""
}

func (c *runtimeCtx) resolveDraftsCheckPath(raw string) (string, error) {
	path := strings.TrimSpace(raw)
	if path == "" {
		path = filepath.Join(".agents", "scratch", "agents", "auto-drafts.jsonl")
	}
	if !filepath.IsAbs(path) && c.dirFlag != "" {
		wd, err := c.projectDir()
		if err != nil {
			return "", err
		}
		path = filepath.Join(wd, path)
	}
	return path, nil
}

func readCheckDraftsFile(path string) ([]byte, error) {
	f, err := brain.OpenInputFile("--file", path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, (1<<20)+1))
	if err != nil {
		return nil, err
	}
	if len(data) > 1<<20 {
		return nil, errors.New("drafts file exceeds 1 MiB")
	}
	return data, nil
}

func formatDraftCheckDiagnostics(rep auto.DraftCheckReport) string {
	var buf bytes.Buffer
	for _, iss := range rep.Issues {
		fmt.Fprintf(&buf, "line %d: %s\n", iss.Line, search.Printable(iss.Reason))
	}
	fmt.Fprintf(&buf, "check-drafts: %d valid, %d invalid (%d total)\n", rep.Valid, rep.Invalid, rep.Total)
	return buf.String()
}

func parseAutoSub(c *runtimeCtx, ao *autoOpts) (string, string, error) {
	args := c.fs.Args()
	if len(args) == 0 && ao.dryRun {
		args = []string{"run"}
	}
	if len(args) == 0 {
		return "", "", usageErr(c.out, "auto", "")
	}
	sub := args[0]
	own, ok := autoFlags[sub]
	if !ok {
		return "", "", usageErr(c.out, "auto", fmt.Sprintf("fyr auto: unknown subcommand %q", sub))
	}
	if len(args) > 2 || (len(args) == 2 && sub != "pause") {
		return "", "", usageErr(c.out, "auto", "")
	}
	var stray string
	c.fs.Visit(func(f *flag.Flag) {
		if !isGlobalFlag(f.Name) && !own[f.Name] {
			stray = f.Name
		}
	})
	if stray != "" {
		return "", "", usageErr(c.out, "auto", fmt.Sprintf("fyr auto %s takes no --%s", sub, stray))
	}
	subArg := ""
	if len(args) == 2 {
		subArg = args[1]
	}
	return sub, subArg, nil
}

func finishAutoRun(c *runtimeCtx, ao *autoOpts, sub string, buf *bytes.Buffer, err error) error {
	var ee *auto.ExitError
	if errors.As(err, &ee) {
		if ao.jsonOut {
			if jerr := writeVerbExitErrorJSON(c.out, "auto", ee.Msg, buf.String()); jerr != nil {
				return jerr
			}
			return exitCode(ee.Code)
		}
		if ee.Msg != "" {
			fmt.Fprintln(c.out, ee.Msg)
		}
		return exitCode(ee.Code)
	}
	if err == nil && ao.jsonOut {
		return writeAutoJSON(c, sub, buf.String())
	}
	return err
}

func (c *runtimeCtx) dispatchAutoSub(sub, subArg string, o auto.Options) error {
	o.Ports = autoPorts(vocabulary())
	ao := autoOptsOf(c)
	switch sub {
	case "on":
		if reason := c.autoRequestError(); reason != "" {
			return usageErr(c.out, "auto", reason)
		}
		return auto.On(o, auto.Request{ConversationIdle: ao.convIdle})
	case "off":
		return auto.Off(o)
	case "pause":
		return c.dispatchAutoPause(subArg, o)
	case "resume":
		return dispatchAutoResume(o)
	case "status":
		o.Repo = c.resolveAutoRepo()
		return auto.Status(o)
	case "run":
		return auto.Run(c.autoRunOptions(o), ao.dryRun)
	case "log":
		if reason := c.autoLogError(); reason != "" {
			return usageErr(c.out, "auto", reason)
		}
		lines := ao.lines
		if ao.limit > 0 {
			lines = ao.limit
		}
		return auto.Log(o, lines, ao.all)
	}
	return nil
}

func (c *runtimeCtx) dispatchAutoPause(subArg string, o auto.Options) error {
	dur, err := auto.ParsePauseDuration(subArg)
	if err != nil {
		return usageErr(c.out, "auto", "fyr auto pause: "+err.Error())
	}
	until, err := auto.Pause(o.Home, time.Now(), dur)
	if err != nil {
		return err
	}
	fmt.Fprintf(o.Out, "auto paused until %s\n", until.UTC().Format(time.RFC3339))
	return nil
}

func dispatchAutoResume(o auto.Options) error {
	if err := auto.Resume(o.Home); err != nil {
		return err
	}
	if cfg, found, err := auto.Load(o.Home); err == nil && (!found || !cfg.Enabled) {
		fmt.Fprintln(o.Out, "auto: off (not paused)")
		return nil
	}
	fmt.Fprintln(o.Out, "auto resumed")
	return nil
}

func (c *runtimeCtx) autoLogError() string {
	ao := autoOptsOf(c)
	var linesGiven, limitGiven bool
	c.fs.Visit(func(f *flag.Flag) {
		linesGiven = linesGiven || f.Name == "lines"
		limitGiven = limitGiven || f.Name == "limit"
	})
	if linesGiven && limitGiven {
		return "fyr auto log: --lines and --limit exclude each other"
	}
	if ao.lines < 0 || (linesGiven && ao.lines <= 0) {
		return "fyr auto log: --lines must be above 0"
	}
	if ao.limit < 0 || (limitGiven && ao.limit <= 0) {
		return "fyr auto log: --limit must be above 0"
	}
	if linesGiven && ao.all {
		return "fyr auto log: --lines and --all exclude each other"
	}
	if limitGiven && ao.all {
		return "fyr auto log: --limit and --all exclude each other"
	}
	return ""
}

func autoIngest(home string) (string, error) {
	r, err := ingestInto(metrics.Options{Home: home}, io.Discard)
	if err != nil {
		return "", err
	}
	if len(r.Failed) > 0 {
		err = fmt.Errorf("%d source(s) failed", len(r.Failed))
	}
	return r.Line(), err
}

func (c *runtimeCtx) autoRunOptions(o auto.Options) auto.Options {
	home := c.home
	o.Repo, o.Env, o.Ports = c.resolveAutoRepo(), autoEnv, autoPorts(vocabulary())
	o.Ports.IndexRefresh = func(ctx context.Context) error { return search.RefreshRegisteredProjects(ctx, home, o.Repo) }
	if self, err := os.Executable(); err == nil {
		o.Self = self
	}
	if real, err := os.UserHomeDir(); err == nil {
		o.RealHome = real
	}
	recordBg := func(row metrics.BackgroundRunRow) error {
		if o.DryRun {
			return nil
		}
		return metrics.RecordBackgroundRun(home, row)
	}
	o.RecordBackgroundRun = recordBg
	var ingested bool
	var ingestErr error
	o.Ingest = func() (string, error) {
		line, err := autoIngest(home)
		ingested, ingestErr = true, err
		return line, err
	}
	o.Dream = autoDreamCallback(home, o.Repo, recordBg)
	nowFn := o.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	o.Report = func() error { return autoWriteDailyReport(home, o.Repo, nowFn()) }
	o.GC = func(runNow time.Time) error { return autoRunDailyGC(home, o.Repo, runNow) }
	o.Install = func() []auto.Finding { return autoInstallFindings(c.repoFlag, home) }
	o.Metrics = func() ([]auto.Finding, error) {
		refreshModelsBestEffort(context.Background(), home)
		if !ingested {
			return autoMetricsFindings(home)
		}
		fs, err := autoMetricsEvalFindings(home)
		return fs, errors.Join(ingestErr, err)
	}
	return o
}

func autoRunDailyGC(home, repo string, now time.Time) error {
	if !gc.ShouldRunDaily(home, repo, now) {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	_, err := gc.Run(ctx, gc.Options{
		Home:               home,
		RepoRoot:           repo,
		CallerOwnsAutoLock: true,
		Now:                func() time.Time { return now },
		CompactDB:          cliGCCompactDB,
		CheckpointWAL:      cliGCCheckpointWAL,
	})
	return err
}

func autoDreamCallback(home, repo string, recordBg func(metrics.BackgroundRunRow) error) func() error {
	return func() error {
		return dream.Run(dream.Options{
			Home:                home,
			Out:                 io.Discard,
			All:                 true,
			SkipIngest:          true,
			ConversationIdle:    auto.ConversationIdleDuration(home),
			HarnessRepo:         repo,
			Session:             func() (bool, error) { return true, nil },
			RecordBackgroundRun: recordBg,
		})
	}
}

func autoWriteDailyReport(home, harnessRepo string, now time.Time) error {
	dbPath := metrics.Path(home)
	if _, err := os.Lstat(dbPath); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	s, err := metrics.Open(dbPath)
	if err != nil {
		return err
	}
	defer s.Close()
	digest, err := refreshDailyDigest(s, home, harnessRepo, now)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(metrics.DailyReportPath(home, now)); err == nil {
		return nil
	}
	showOpts := metrics.ShowOptions{Home: home, Now: now}
	sum, err := s.Show(showOpts)
	if err != nil {
		return err
	}
	evals, err := metrics.ReportEvalsWithDevFallback(s, home, showOpts)
	if err != nil {
		return err
	}
	sum.DailyDigest = &digest
	return metrics.WriteDailyReport(sum, evals, home, now)
}

func refreshDailyDigest(s *metrics.Store, home, harnessRepo string, now time.Time) (metrics.DailyDigest, error) {
	digest, err := metrics.BuildDailyDigest(s, home, "", now)
	if err != nil {
		return metrics.DailyDigest{}, err
	}
	if err := metrics.SaveDailyDigest(s, digest); err != nil {
		return metrics.DailyDigest{}, err
	}
	if err := metrics.WriteLatestDailyDigest(home, digest); err != nil {
		return metrics.DailyDigest{}, err
	}
	_, _ = auto.SyncSIMFieldOutcomes(home, harnessRepo, &digest, s, now)
	return digest, nil
}

// autoRequestError refuses a flag of `on` given empty or out of range before
// anything is read or written.
func (c *runtimeCtx) autoRequestError() string {
	given := map[string]bool{}
	c.fs.Visit(func(f *flag.Flag) { given[f.Name] = true })
	if given["conversation-idle"] {
		if err := auto.ValidConversationIdle(autoOptsOf(c).convIdle); err != nil {
			return "fyr auto on: --conversation-idle: " + err.Error()
		}
	}
	return ""
}

func (c *runtimeCtx) resolveAutoRepo() string {
	explicit := c.repoFlag
	if explicit == "" && os.Getenv("FYR_REPO") == "" && !harness.IsReleaseVersion(buildVersion()) {
		st, found, err := harness.LoadState(c.home)
		if err != nil || !found || st.Origin().Kind != harness.OriginPath || st.Repo == "" {
			return ""
		}
		explicit = st.Repo
	}
	src, err := harness.ResolveSource(explicit, c.home, buildVersion())
	if err != nil {
		return ""
	}
	return autoDreamHarnessRepo(c.repoFlag, c.home, src.Dir)
}

// autoDreamHarnessRepo restricts dream.Options.HarnessRepo to an explicit
// --repo / FYR_REPO or a resolved path matching the installed OriginPath
// checkout in state.json, preventing CWD's repo from leaking into scratch
// runs or untrusted CWD clones.
func autoDreamHarnessRepo(repoFlag, home, resolvedRepo string) string {
	if resolvedRepo == "" {
		return ""
	}
	if repoFlag != "" || os.Getenv("FYR_REPO") != "" {
		return resolvedRepo
	}
	if st, found, err := harness.LoadState(home); err == nil && found && st.Origin().Kind == harness.OriginPath && st.Repo != "" && trail.SameDir(resolvedRepo, st.Repo) {
		return resolvedRepo
	}
	return ""
}

func autoPorts(vocab check.Vocabulary) auto.Ports {
	return auto.Ports{
		CheckRepo:            func(dir, home string) ([]auto.CheckFinding, error) { return autoCheckRepo(dir, vocab, home) },
		InstalledCommit:      autoInstalledCommit,
		ParseUsage:           autoParseUsage,
		PickModel:            autoPickModel,
		ReadTrackedSuite:     autoReadTrackedSuite,
		ReadSuiteFile:        autoReadSuiteFile,
		ParseSuite:           autoParseSuite,
		CapsuleDeps:          autoCapsuleDeps,
		ReadAgyConversations: autoReadAgyConversations,
		NewFence:             autoNewFence,
	}
}

func autoCheckRepo(dir string, vocab check.Vocabulary, home string) ([]auto.CheckFinding, error) {
	rep, err := check.Run(dir, vocab, home)
	out := make([]auto.CheckFinding, 0, len(rep.Findings))
	for _, f := range rep.Findings {
		out = append(out, auto.CheckFinding{Rule: f.Rule, Where: f.Where, Line: f.Line, Text: f.Text})
	}
	return out, err
}

func autoInstalledCommit(home string) string {
	hst, found, err := harness.LoadState(home)
	if err != nil || !found {
		return ""
	}
	return hst.Commit
}

func autoParseUsage(text string) ([]auto.Pool, error) {
	pools, err := models.ParseUsage(text)
	if err != nil {
		return nil, err
	}
	out := make([]auto.Pool, len(pools))
	for i, p := range pools {
		out[i] = auto.Pool{Name: p.Name, Five: p.Five, Week: p.Week}
	}
	return out, nil
}

func autoPickModel(home, role string) string {
	cat, ok, err := models.LoadCatalog(home)
	if err != nil || !ok {
		return ""
	}
	pick, err := models.PickFromCatalogForHome(home, cat, role, "")
	if err != nil {
		return ""
	}
	return pick.Model
}

func autoMapEvalRows(rows []eval.Row) []auto.EvalRow {
	out := make([]auto.EvalRow, len(rows))
	for i, r := range rows {
		out[i] = auto.EvalRow{ID: r.ID, Prompt: r.Prompt, Prompt2: r.Prompt2, Agent: r.Agent, Kind: r.Kind}
	}
	return out
}

func autoReadTrackedSuite(root string) ([]auto.EvalRow, bool, error) {
	rows, found, err := eval.ReadTrackedSuite(root, false)
	if err != nil || !found {
		return nil, found, err
	}
	return autoMapEvalRows(rows), true, nil
}

func autoReadSuiteFile(path string) ([]auto.EvalRow, error) {
	rows, err := eval.ReadSuiteFile(path)
	if err != nil {
		return nil, err
	}
	return autoMapEvalRows(rows), nil
}

func autoParseSuite(body string) ([]auto.EvalRow, error) {
	rows, err := eval.ParseSuite(body)
	if err != nil {
		return nil, err
	}
	return autoMapEvalRows(rows), nil
}

func autoCapsuleDeps(sliceSession, preseedSession string) workisolate.CapsuleDeps {
	return workisolate.CapsuleDeps{
		SliceFn: func(dir, query string, budget int) (string, error) {
			var buf bytes.Buffer
			err := search.BuildContextSlice(search.Options{
				Dir: dir, Slice: query, Budget: budget, Hops: 2, Session: sliceSession,
			}, &buf)
			return buf.String(), err
		},
		PreseedFn: func(dir string, pivots []workisolate.CapsulePivot) error {
			sp := make([]search.CapsulePivot, len(pivots))
			for i, p := range pivots {
				sp[i] = search.CapsulePivot{Path: p.Path, StartLine: p.StartLine, EndLine: p.EndLine}
			}
			return search.RegisterCapsulePivots(dir, preseedSession, 1, sp)
		},
	}
}

func autoReadAgyConversations(home, root string, since, cutoff time.Time) ([]auto.AgyConversation, error) {
	agy, _, err := search.AgyConversationTextInWindow(home, root, since, cutoff)
	if err != nil {
		return nil, err
	}
	out := make([]auto.AgyConversation, len(agy))
	for i, a := range agy {
		out[i] = auto.AgyConversation{ID: a.ID, Text: a.Text}
	}
	return out, nil
}

func autoNewFence(texts ...string) func(name, who, body string) string {
	f := search.New(texts...)
	return f.Data
}

func autoStatusFinding(rule, text string) auto.Finding {
	return auto.Finding{Check: "status", Rule: rule, Where: "fyr", Text: text}
}

// autoInstallFindings is catalog 2: what `fyr status` would flag, read without
// its retro line, which opens the store. A source that cannot be resolved is a
// finding; only the lines that ask for action become one.
func autoInstallFindings(repoFlag, home string) []auto.Finding {
	var fs []auto.Finding
	if !auto.TimerInstalledHere(home, runtime.GOOS) {
		fs = append(fs, autoStatusFinding("timer", "auto is on and its timer is not installed"))
	}
	src, err := harness.ResolveSource(repoFlag, home, buildVersion())
	if err != nil {
		return append(fs, autoStatusFinding("source", err.Error()))
	}
	info := autoSourceRepoInfo(src.Dir)
	fs = append(fs, autoBinaryStatusFindings(home, src.Dir, info)...)
	return append(fs, autoDriftStatusFindings(src, home)...)
}

func autoSourceRepoInfo(dir string) harness.RepoInfo {
	var info harness.RepoInfo
	if dir == "" || !harness.IsCheckout(dir) {
		return info
	}
	// Not harness.Inspect: its git status starts what the checkout's config
	// names, and this runs from a timer.
	if out, err := trail.Command(dir, "rev-parse", "--short", "HEAD").Output(); err == nil {
		info.Commit = strings.TrimSpace(string(out))
	}
	return info
}

func autoBinaryStatusFindings(home, dir string, info harness.RepoInfo) []auto.Finding {
	var buf bytes.Buffer
	binaryLines(home, dir, info, &buf)
	var fs []auto.Finding
	for _, line := range strings.Split(buf.String(), "\n") {
		if strings.Contains(line, "run `fyr update`") || strings.HasPrefix(line, "shadowed") || strings.HasPrefix(line, "leftover") {
			fs = append(fs, autoStatusFinding("binary", strings.Join(strings.Fields(line), " ")))
		}
	}
	return fs
}

func autoDriftStatusFindings(src harness.Source, home string) []auto.Finding {
	var buf bytes.Buffer
	var fs []auto.Finding
	if err := driftLines(src, home, &buf); err != nil {
		var code exitCode
		if !errors.As(err, &code) {
			fs = append(fs, autoStatusFinding("drift", err.Error()))
		}
	}
	for _, line := range strings.Split(buf.String(), "\n") {
		if strings.HasPrefix(line, "drift") && !strings.HasPrefix(line, "drift      none") {
			fs = append(fs, autoStatusFinding("drift", strings.Join(strings.Fields(line), " ")))
		}
	}
	return fs
}

// autoMetricsFindings is catalog 3: ingest, then every eval row's flags. A
// failed ingest source is an error: the row flags still read what is stored.
func autoMetricsFindings(home string) ([]auto.Finding, error) {
	ingest := ingestTo(home, io.Discard)
	fs, err := autoMetricsEvalFindings(home)
	return fs, errors.Join(ingest, err)
}

func autoMetricsEvalFindings(home string) ([]auto.Finding, error) {
	s, err := metrics.Open(metrics.Path(home))
	if err != nil {
		return nil, err
	}
	defer s.Close()
	e, err := s.Evals(metrics.EvalOptions{Now: time.Now()})
	if err != nil {
		return nil, err
	}
	var fs []auto.Finding
	for _, row := range e.Rows {
		for _, flag := range row.Flags {
			fs = append(fs, auto.Finding{Check: "metrics", Rule: flag, Where: row.Row, Text: fmt.Sprintf("%d trials, last %s", row.N, row.Last)})
		}
	}
	return fs, nil
}
