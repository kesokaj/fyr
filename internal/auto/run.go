package auto

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/kesokaj/fyr/internal/metrics"
	"github.com/kesokaj/fyr/internal/trail"
)

// Run is what the timer runs: G1, then G2 past a dry run, then the sweep. A
// dry run resolves the same config, state, gates and projects and refuses what
// the real run refuses; it takes no lock, reads no `/usage`, runs no check and
// writes nothing (review-standards § 8).
func Run(o Options, dryRun bool) error {
	now := o.now()
	say := func(line string) {
		fmt.Fprintln(o.Out, line)
		if !dryRun {
			if err := appendLog(o.Home, now, line); err != nil {
				fmt.Fprintln(o.Out, "auto: log: "+oneLine(err.Error()))
			}
		}
	}
	c, found, err := Load(o.Home)
	switch {
	case err != nil:
		say(configLine(err))
		return &ExitError{Code: 1}
	case !found || !c.Enabled:
		say("G1 switch: off")
		return nil
	}
	if until, paused := c.pausedUntilTime(now); paused {
		say("G1 paused: until " + until.UTC().Format(time.RFC3339))
		if !dryRun {
			o.recordHalt(now, "skipped", "G1_PAUSED", say)
		}
		return nil
	}
	if dryRun {
		return o.runDry(c, now, say)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGQUIT)
	defer stop()
	return o.locked(ctx, c, now, say)
}

func (o Options) runDry(c Config, now time.Time, say func(string)) error {
	say("G1 switch: on, stale after " + c.ConversationIdle)
	st, err := usableState(o.Home, now)
	if err != nil {
		say(stateLine(o.Home, err))
		return &ExitError{Code: 1}
	}
	say("G2 lock: not taken in a dry run")
	say("metrics: not ingested in a dry run")
	say("dream: not run in a dry run")
	r := &run{o: o, env: o.env(), cfg: c, dry: true, say: say, st: st}
	r.sweep()
	say("budget: not read in a dry run")
	return r.exit()
}

// locked is a real run past G1.
func (o Options) locked(ctx context.Context, c Config, now time.Time, say func(string)) error {
	if err := ensureDir(o.Home); err != nil {
		fmt.Fprintln(o.Out, "auto: "+oneLine(err.Error()))
		return &ExitError{Code: 1}
	}
	unlock, held, err := lock(o.Home)
	if err != nil {
		say("G2 lock: " + err.Error())
		return &ExitError{Code: 1}
	}
	if held {
		say("G2 lock: held by another run")
		return nil
	}
	defer unlock()
	// A corrupt state stops the run and stays: the day's model count in it
	// is G9's, and starting over would hand the budget back.
	st, err := usableState(o.Home, now)
	if err != nil {
		say(stateLine(o.Home, err))
		return &ExitError{Code: 1}
	}
	// Only a past date is a new day: a state up to a day ahead keeps its count.
	if today := now.Format("2006-01-02"); st.Date < today {
		st.Date, st.ModelRuns = today, 0
	}
	c, runSweep, haltReason, preFailed := o.runPreSweep(c, st, now, say)
	if !runSweep {
		o.prune(now)
		o.recordPreSweepHalt(now, haltReason, preFailed, say)
		if preFailed {
			return &ExitError{Code: 1}
		}
		return nil
	}
	return o.finishSweep(ctx, c, st, now, say, preFailed)
}

func (o Options) recordPreSweepHalt(start time.Time, haltReason string, preFailed bool, say func(string)) {
	outcome, reason := "skipped", haltReason
	if reason == "" {
		reason = "G1_SWITCH_OFF"
	}
	if preFailed {
		outcome = "fail"
	}
	o.recordHalt(start, outcome, reason, say)
}

func (o Options) recordHalt(start time.Time, outcome, reason string, say func(string)) {
	err := o.recordBackgroundRun(metrics.BackgroundRunRow{
		TS:         start.UnixMilli(),
		Kind:       "auto",
		Outcome:    outcome,
		HaltReason: reason,
		DurationMS: max(int64(0), o.now().Sub(start).Milliseconds()),
	})
	if err != nil {
		say("auto: background_runs: " + oneLine(err.Error()))
	}
}

func (o Options) finishSweep(ctx context.Context, c Config, st State, now time.Time, say func(string), preFailed bool) error {
	r := &run{ctx: ctx, o: o, env: o.env(), cfg: c, say: say, st: st}
	r.sweep()
	r.st.LastRun, r.st.Verdict = now, r.verdict
	r.st.OpenAsks = reconcileOpenAsks(r.o.Home, r.o.Now, r.st.OpenAsks)
	if err := saveState(o.Home, r.st); err != nil {
		say("auto: state: " + err.Error())
		r.setHaltReason("STATE_SAVE_ERROR")
		r.recordSweepRun(now, true, say)
		return &ExitError{Code: 1}
	}
	o.prune(now)
	r.recordSweepRun(now, preFailed, say)
	o.runDailyReport(say)
	o.runDailyGC(now, say)
	o.runIndexRefresh(ctx, say)
	if err := r.exit(); err != nil {
		return err
	}
	if preFailed {
		return &ExitError{Code: 1}
	}
	return nil
}

func (o Options) runDailyReport(say func(string)) {
	if o.DryRun || o.Report == nil {
		return
	}
	if err := o.Report(); err != nil {
		say("report: " + oneLine(err.Error()))
	}
}

func (o Options) runDailyGC(now time.Time, say func(string)) {
	if o.DryRun || o.GC == nil {
		return
	}
	if err := o.GC(now); err != nil {
		say("gc: " + oneLine(err.Error()))
	}
}

func (o Options) runIndexRefresh(ctx context.Context, say func(string)) {
	if o.DryRun {
		return
	}
	fn := o.resolvedPorts().IndexRefresh
	if fn == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := fn(ctx); err != nil {
		say("index: " + oneLine(err.Error()))
	}
}

func (r *run) recordSweepRun(start time.Time, extraFail bool, say func(string)) {
	if r.dry {
		return
	}
	outcome := "pass"
	switch {
	case extraFail || r.failed:
		outcome = "fail"
	case !r.workerRan && isBlockingHaltReason(r.haltReason):
		outcome = "blocked"
	}
	workerRan, applied := 0, 0
	if r.workerRan {
		workerRan = 1
	}
	if r.appliedSHA != "" || r.appliedAny {
		applied = 1
	}
	haltReason := r.haltReason
	if haltReason == "" && (extraFail || r.failed) {
		haltReason = "RUN_FAIL"
	}
	err := r.o.recordBackgroundRun(metrics.BackgroundRunRow{
		TS:                start.UnixMilli(),
		Kind:              "auto",
		Outcome:           outcome,
		HaltReason:        haltReason,
		DurationMS:        max(int64(0), r.o.now().Sub(start).Milliseconds()),
		ProjectsChecked:   r.projectsChecked,
		ProposalsWritten:  r.proposalsWritten,
		WorkerRan:         workerRan,
		Applied:           applied,
		KickoffBytes:      r.kickoffBytes,
		EvidenceDropped:   r.evidenceDropped,
		DraftsInvalid:     r.draftsInvalid,
		EvalSessionsSaved: r.evalSessionsSaved,
		DupShortCircuits:  r.dupShortCircuits,
	})
	if err != nil {
		say("auto: background_runs: " + oneLine(err.Error()))
	}
}

func (o Options) prune(now time.Time) {
	if err := pruneLog(o.Home, now); err != nil {
		fmt.Fprintln(o.Out, "auto: log: "+oneLine(err.Error()))
	}
}

func (o Options) runPreSweep(c Config, st State, now time.Time, say func(string)) (Config, bool, string, bool) {
	if o.Ingest != nil {
		o.runPreSweepIngest(say)
		c2, ok, haltReason, cfgFailed := o.reloadAfterPreSweep(c, false, say)
		if !ok {
			return c2, false, haltReason, cfgFailed
		}
		c = c2
	}
	dreamRan, failed := o.runPreSweepDream(st, now, say)
	if !dreamRan {
		return c, true, "", failed
	}
	return o.reloadAfterPreSweep(c, failed, say)
}

func (o Options) runPreSweepIngest(say func(string)) {
	if o.Ingest == nil {
		return
	}
	line, err := o.Ingest()
	if line != "" {
		say(line)
	}
	if err != nil {
		say("metrics ingest failed: " + oneLine(err.Error()))
	}
}

func (o Options) runPreSweepDream(st State, now time.Time, say func(string)) (ran, failed bool) {
	if o.Dream == nil {
		return false, false
	}
	if runs := st.modelRunsToday(now); runs >= modelRunsPerDay {
		say(fmt.Sprintf("dream: skipped (G9_DAILY_CAP: %d of %d model runs today)", runs, modelRunsPerDay))
		return false, false
	}
	if err := o.Dream(); err != nil {
		say("dream: " + oneLine(err.Error()))
		return true, true
	}
	return true, false
}

func (o Options) reloadAfterPreSweep(c Config, failed bool, say func(string)) (Config, bool, string, bool) {
	c2, found, err := Load(o.Home)
	if err != nil {
		say(configLine(err))
		return c, false, "CONFIG_ERROR", true
	}
	if !found || !c2.Enabled {
		say("G1 switch: off, stopped before the sweep")
		return c, false, "G1_SWITCH_OFF", failed
	}
	if until, paused := c2.pausedUntilTime(o.now()); paused {
		say("G1 paused: until " + until.UTC().Format(time.RFC3339) + ", stopped before the sweep")
		return c, false, "G1_PAUSED", failed
	}
	return c2, true, "", failed
}

// run is one pass over the machine and its projects.
type run struct {
	ctx     context.Context
	o       Options
	env     Env
	cfg     Config
	dry     bool
	say     func(string)
	st      State
	verdict string
	failed  bool
	halted  bool // again stopped the run inside a project

	usageRead         bool
	usageText         string
	usageErr          error
	projectsChecked   int
	workerRan         bool
	projectWorkerRan  bool
	pendingReportID   string
	appliedSHA        string
	appliedAny        bool
	appliedSignalID   string
	appliedReportDate string
	installPending    bool
	haltReason        string
	kickoffBytes      int
	evidenceDropped   int
	draftsInvalid     int
	proposalsWritten  int
	evalSessionsSaved int
	dupShortCircuits  int
	sweepCache        *projectPassCache
	autoLogs          map[string]*trail.LogEntry
	autoProposalLogs  map[string]*autoProposalLog
	selectTaskFn      func(string, *Project, []Finding) (*Task, string)
}

func (r *run) setHaltReason(reason string) {
	if r.haltReason == "" && strings.TrimSpace(reason) != "" {
		r.haltReason = reason
	}
}

func classifyHaltReason(line string) string {
	s := strings.TrimSpace(oneLine(line))
	switch {
	case strings.HasPrefix(s, "G3 power:"):
		return "G3_POWER"
	case strings.HasPrefix(s, "G1 paused:"):
		return "G1_PAUSED"
	case strings.HasPrefix(s, "G1 switch:"):
		return "G1_SWITCH_OFF"
	case strings.HasPrefix(s, "G2 lock:"):
		return "G2_LOCK_HELD"
	case strings.HasPrefix(s, "G9 cooldown:"):
		return "G9_COOLDOWN"
	case strings.HasPrefix(s, "G9 budget: /usage unreadable"):
		return "G9_USAGE_UNREADABLE"
	case strings.HasPrefix(s, "G9 budget: target pool"):
		return "G9_POOL_UNREADABLE"
	case strings.HasPrefix(s, "G9 budget:") && strings.Contains(s, "model runs today"):
		return "G9_DAILY_CAP"
	case strings.HasPrefix(s, "G9 budget:"):
		return "G9_BUDGET_FLOOR"
	case strings.HasPrefix(s, "targets:"):
		return "TARGETS_ERROR"
	case strings.HasPrefix(s, "auto: config:"):
		return "CONFIG_ERROR"
	default:
		return short(s)
	}
}

func (r *run) context() context.Context {
	if r.ctx != nil {
		return r.ctx
	}
	return context.Background()
}

func (r *run) exit() error {
	if r.failed {
		return &ExitError{Code: 1}
	}
	return nil
}

// stopMachine ends the sweep with one line naming the gate.
func (r *run) stopMachine(line string) {
	r.say(line)
	r.verdict = line
	r.halted = true
	r.setHaltReason(classifyHaltReason(line))
}

// again reads G1 and G3 before the next project, so an `off` during a run
// stops it there (D7) and an updated conversation_idle takes effect.
func (r *run) again(root string) bool {
	c, found, err := Load(r.o.Home)
	switch {
	case err != nil:
		r.stopMachine(configLine(err))
		r.failed = true
		return false
	case !found || !c.Enabled:
		r.stopMachine("G1 switch: off, stopped before " + oneLine(root))
		return false
	}
	if until, paused := c.pausedUntilTime(r.o.now()); paused {
		r.stopMachine("G1 paused: until " + until.UTC().Format(time.RFC3339) + ", stopped before " + oneLine(root))
		return false
	}
	r.cfg = c
	if stop := r.machineStop(); stop != "" {
		r.stopMachine(stop)
		return false
	}
	return true
}

// usage is one `/usage` reading per run, the health check's and G9's.
func (r *run) usage() (string, error) {
	if !r.usageRead {
		r.usageRead = true
		r.usageText, r.usageErr = r.env.Usage(r.o.Home, dir(r.o.Home))
	}
	return r.usageText, r.usageErr
}

// budgetForModel is G9: `/usage` is read only for a project past G8, so the
// free gates spend no call.
func (r *run) budgetForModel(targetModel string) (string, bool) {
	parseUsage := r.o.resolvedPorts().parseUsage
	runs := r.st.modelRunsToday(r.o.now())
	if runs >= modelRunsPerDay {
		return gateBudgetForModelWith(parseUsage, runs, targetModel, "", nil)
	}
	text, err := r.usage()
	if !r.workerRan {
		if cd := r.cooldownStopFor(targetModel, text, err); cd != "" {
			return cd, true
		}
	}
	return gateBudgetForModelWith(parseUsage, runs, targetModel, text, err)
}

func (r *run) cooldownStopFor(targetModel, text string, readErr error) string {
	if r.o.Force || r.st.LastModelRun.IsZero() {
		return ""
	}
	weekPct, known := targetPoolWeekQuotaWith(r.o.resolvedPorts().parseUsage, targetModel, text, readErr)
	cd := adaptiveModelCooldown(weekPct, known)
	elapsed := r.o.now().Sub(r.st.LastModelRun)
	if elapsed >= cd {
		return ""
	}
	shown := max(time.Duration(0), elapsed).Round(time.Minute)
	rem := max(time.Minute, (cd - max(time.Duration(0), elapsed)).Round(time.Minute))
	return fmt.Sprintf("G9 cooldown: last model run %s ago (%s remaining of %dh cooldown; pass --force to override)", shown, rem, int(cd/time.Hour))
}

func parseWorkspacePathToken(raw string) string {
	s := strings.TrimSpace(raw)
	if len(s) >= 2 && s[0] == s[len(s)-1] && strings.ContainsRune("\"'`", rune(s[0])) {
		s = strings.TrimSpace(s[1 : len(s)-1])
	}
	if s == "" || strings.ContainsAny(s, "\r\n\x00") {
		return ""
	}
	if strings.HasPrefix(s, "file://") {
		if u, err := url.Parse(s); err == nil && u.Scheme == "file" && filepath.IsAbs(u.Path) {
			return filepath.Clean(u.Path)
		}
		return ""
	}
	if !filepath.IsAbs(s) {
		return ""
	}
	return filepath.Clean(s)
}

func workspaceMatchesRoot(ws, root string) bool {
	cleanWS, cleanRoot := canonicalWorkspacePath(ws), canonicalWorkspacePath(root)
	if cleanWS == "" || cleanRoot == "" {
		return false
	}
	if cleanWS == cleanRoot {
		return true
	}
	if cleanRoot == "/" || !strings.HasPrefix(cleanWS, cleanRoot+string(filepath.Separator)) {
		return false
	}
	rootMain, _, err := trail.Roots(cleanRoot)
	if err != nil {
		return true
	}
	wsMain, _, wErr := trail.Roots(nearestExistingDir(cleanWS, cleanRoot))
	return wErr == nil && wsMain == rootMain
}

func canonicalWorkspacePath(p string) string {
	clean := filepath.Clean(p)
	if !filepath.IsAbs(clean) {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(clean); err == nil {
		return filepath.Clean(resolved)
	}
	var tail []string
	for cur := clean; filepath.Dir(cur) != cur; cur = filepath.Dir(cur) {
		tail = append(tail, filepath.Base(cur))
		if resolved, err := filepath.EvalSymlinks(filepath.Dir(cur)); err == nil {
			slices.Reverse(tail)
			return filepath.Join(append([]string{filepath.Clean(resolved)}, tail...)...)
		}
	}
	return clean
}

func nearestExistingDir(ws, root string) string {
	for d := ws; d != root && filepath.Dir(d) != d; d = filepath.Dir(d) {
		if fi, err := os.Stat(d); err == nil && fi.IsDir() {
			return d
		}
	}
	return root
}

func skipResumeSection(lines []string, idx int) (int, bool) {
	kind := resumeHeadingKind(strings.TrimSpace(lines[idx]))
	if kind == 0 {
		return idx, false
	}
	if kind == 2 {
		if end, ok := findResumeSectionEnd(lines, idx); ok {
			return end, true
		}
	}
	for j := idx + 1; j < len(lines); j++ {
		if isResumeBlockStop(strings.TrimSpace(lines[j])) {
			return j - 1, true
		}
	}
	return len(lines) - 1, true
}

func findResumeSectionEnd(lines []string, idx int) (int, bool) {
	for j := idx + 1; j < len(lines); j++ {
		t := strings.TrimSpace(lines[j])
		if isResumeBoundaryLine(t) || strings.HasPrefix(t, "# ") {
			return 0, false
		}
		if rk := resumeHeadingKind(t); rk > 0 {
			return j - 1, true
		} else if strings.HasPrefix(t, "## ") {
			return 0, false
		}
	}
	return 0, false
}

func isResumeBlockStop(t string) bool {
	return t == "" || isResumeBoundaryLine(t) || strings.HasPrefix(t, "# ") || strings.HasPrefix(t, "## ")
}

func resumeHeadingKind(line string) int {
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "## memory", "## open records", "## daily health & auto actions":
		return 1
	case "## recent changes", "## newest handoff", "## open plans", "## todo.md now", "## agents.md":
		return 2
	}
	return 0
}

func isResumeBoundaryLine(raw string) bool {
	t := strings.TrimSpace(raw)
	if t == "" {
		return false
	}
	if strings.HasPrefix(t, "{") && json.Valid([]byte(t)) {
		return true
	}
	low := strings.ToLower(t)
	return isToolMetadataLine(low) || isCommandExitLine(low) || isPromptMetaTagLine(low)
}

func isListingOutputLine(text string) bool {
	t := strings.TrimSpace(text)
	return memoryIndexLineRe.MatchString(t) || recordListLineRe.MatchString(t) || memoryFooterRe.MatchString(t)
}
