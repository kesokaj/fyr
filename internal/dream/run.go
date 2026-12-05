package dream

import (
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/kesokaj/fyr/internal/harness"
	"github.com/kesokaj/fyr/internal/metrics"
	"github.com/kesokaj/fyr/internal/search"
)

const (
	cliTimeout = 10 * time.Minute
	killGrace  = 30 * time.Second
	keepFailed = 30 * 24 * time.Hour
)

// realRun takes the lock, then reads the state and the projects, dreams over
// every changed project and writes what the CLI proposes. Every failure before
// the first project is a run log line, last_run.error where the state can be
// written, and exit 2 (the plan's Interfaces, code review 2026-09-30). An
// --all run with no agy session stops first, before ConfigDir creates the
// directory: the hourly timer's no-op leaves nothing behind (plan D2), but
// sweeps what a killed run left (sweepIdle).
func (o Options) realRun() error {
	if stop, err := o.noSession(); stop {
		o.sweepIdle()
		return err
	}
	conf, err := harness.ConfigDir(o.Home)
	if err != nil {
		return &ExitError{2, "fyr dream: " + err.Error()}
	}
	unlock, held, err := lock(filepath.Join(conf, "dream.lock"))
	if err != nil {
		return &ExitError{2, "fyr dream: " + err.Error()}
	}
	if held {
		fmt.Fprintln(o.Out, "fyr dream: already running")
		return nil
	}
	defer unlock()

	r := &dreamRun{o: o, conf: conf, t0: o.Now(), logf: logger(filepath.Join(conf, "dream.log"), o.Now)}
	if r.st, err = readState(o.Home); err != nil {
		// The state is not rewritten: that would erase the watermarks.
		r.logf("- run 0 projects, 0 proposals, error " + scrub(err.Error(), r.o.Home))
		return &ExitError{2, "fyr dream: " + err.Error()}
	}
	removeCopies(conf, o.Now())
	prune(filepath.Join(conf, "dream-failed"), r.t0)
	if !o.SkipIngest {
		o.ingestFirst(r.logf)
	}
	projects, skips, err := o.targets()
	if err != nil {
		return r.fail(err.Error())
	}
	for _, s := range skips {
		r.logf(s.root + " skip " + s.why)
	}
	if o.SkipIngest && len(projects) == 0 {
		return r.result(0)
	}
	if err := r.prepareAgy(); err != nil {
		return r.fail(err.Error())
	}
	defer r.removePrivate()
	for _, p := range projects {
		r.project(p)
	}
	return r.result(len(projects))
}

// noSession is an --all run's first step: true when no agy session of the
// operator's runs, after saying so, or when the check errors, with exit 2.
// --project never asks.
func (o Options) noSession() (bool, error) {
	if !o.All {
		return false, nil
	}
	on, err := o.Session()
	if err != nil {
		return true, &ExitError{2, "fyr dream: " + err.Error()}
	}
	if !on {
		fmt.Fprintln(o.Out, "fyr dream: no agy session of this user; nothing to do")
	}
	return !on, nil
}

// sweepIdle is the sweep of a run that stops for want of a session: a
// killed run's private home holds a login copy, and an hourly timer with
// no session would otherwise keep it for days. It runs only in a
// ~/.config/fyr that exists, under the lock, so it creates no directory
// and never sweeps a live run's copies.
func (o Options) sweepIdle() {
	conf := filepath.Join(o.Home, harness.StateDir)
	if info, err := os.Lstat(conf); err != nil || !info.IsDir() {
		return
	}
	unlock, held, err := lock(filepath.Join(conf, "dream.lock"))
	if err != nil || held {
		return
	}
	defer unlock()
	removeCopies(conf, o.Now())
}

// prepareAgy checks the CLI and makes the empty working directory; each
// project's HOME is its branch's (branchFor).
func (r *dreamRun) prepareAgy() error {
	if err := checkAgy(r.o.Home); err != nil {
		return err
	}
	model, err := r.o.resolveModel()
	if err != nil {
		return err
	}
	r.argv = commandFor(r.o.Home, model)
	r.work = harness.DreamWork(r.o.Home)
	return os.MkdirAll(r.work, 0o700)
}

// dreamRun is one run's state across its projects.
type dreamRun struct {
	o           Options
	conf        string
	t0          time.Time
	logf        func(string)
	st          state
	argv        []string
	work        string
	private     string // the private home, once a project needed it
	dropPrivate func() // its cleanup
	failed      int    // projects that failed
	total       int    // proposals written
	ratings     int    // session ratings written
	stateErr    error  // the first state write that failed
}

func (r *dreamRun) recordRun(projectsChecked int, outcome string) {
	if r.o.DryRun || r.o.RecordBackgroundRun == nil {
		return
	}
	dur := max(int64(0), r.o.Now().Sub(r.t0).Milliseconds())
	err := r.o.RecordBackgroundRun(metrics.BackgroundRunRow{
		TS:               r.t0.UnixMilli(),
		Kind:             "dream",
		Outcome:          outcome,
		DurationMS:       dur,
		ProjectsChecked:  projectsChecked,
		ProposalsWritten: r.total,
		RatingsWritten:   r.ratings,
	})
	if err != nil {
		r.logf("background_runs: " + scrub(err.Error(), r.o.Home))
	}
}

// finish records the run in the state and the log.
func (r *dreamRun) finish(n, proposals int, runErr string) error {
	r.st.LastRun = lastRun{At: r.t0, Projects: n, Proposals: proposals, Error: runErr}
	line := fmt.Sprintf("- run %d projects, %d proposals", n, proposals)
	if runErr != "" {
		line += ", error " + runErr
	}
	r.logf(line)
	return saveState(r.o.Home, r.st)
}

// fail ends a run that failed before its first project: exit 2.
func (r *dreamRun) fail(msg string) error {
	msg = scrub(msg, r.o.Home)
	_ = r.finish(0, 0, msg)
	r.recordRun(0, "fail")
	return &ExitError{2, "fyr dream: " + msg}
}

// project dreams over one project and writes what the CLI proposes.
func (r *dreamRun) project(p search.Project) {
	if why := absent(p); why != "" {
		r.logf(p.Root + " skip " + why)
		return
	}
	if t := r.o.attempted(r.st, p.Root); !t.IsZero() {
		r.logf(p.Root + " skip attempted " + t.UTC().Format(time.RFC3339))
		return
	}
	if why := r.o.inUse(p); why != "" {
		r.logf(p.Root + " skip in use (" + why + ")")
		return
	}
	since, upper, cutoff := r.o.window(r.st, p.Root)
	c, err := collectWindow(r.o.Home, r.o.Home, p, since, cutoff, upper, maxPrompt)
	if err != nil {
		r.failed++
		r.logf(p.Root + " fail " + scrub(err.Error(), r.o.Home))
		return
	}
	if !c.Changed {
		r.logf(p.Root + " unchanged")
		return
	}
	b, ok := r.branchFor(p)
	if !ok {
		return
	}
	resp, ok := r.ask(p, c, b)
	if !ok {
		return
	}
	nProps, nRatings, err := r.o.writeCounts(r.conf, c, resp, filepath.Base(r.argv[0]), r.t0)
	if err != nil {
		r.failed++
		r.logf(p.Root + " fail " + scrub(err.Error(), r.o.Home))
		return
	}
	r.recordSuccess(p.Root, c, since, cutoff)
	r.total += nProps
	r.ratings += nRatings
	r.logf(fmt.Sprintf("%s ok %d proposals", p.Root, nProps))
}

func (r *dreamRun) recordSuccess(root string, c Collected, since, cutoff time.Time) {
	delete(r.st.FailedAttempts, root)
	upper := r.t0
	if r.o.ConversationIdle > 0 {
		delete(r.st.Attempts, root)
		upper = cutoff
	}
	// Short of upper when the cap dropped news: the next run offers it again (ADR-069).
	next := watermark(c, upper)
	if !c.Through.IsZero() && !next.After(since) && upper.After(since) {
		if adv := since.Add(time.Nanosecond); !adv.After(upper) {
			next = adv
		} else {
			next = upper
		}
	}
	if next.After(since) {
		r.st.Projects[root] = next
	}
	r.save()
}

// ask calls the CLI with the project's prompt in its branch and returns its
// answer; a failed call or an answer that does not parse fails the project.
func (r *dreamRun) ask(p search.Project, c Collected, b branch) (response, bool) {
	// Stored before the call, so a run killed mid-call still counts it.
	attemptAt := r.o.Now()
	r.st.Attempts[p.Root] = attemptAt
	r.st.FailedAttempts[p.Root] = attemptAt
	r.save()
	stdout, stderr, err := call(r.argv, c.Prompt, r.work, b.env)
	if err != nil {
		r.failed++
		r.o.keepFailure(r.conf, c, r.t0, stdout, stderr)
		reason := err.Error()
		if hint := agyAuthHint(stdout, stderr, b.where); hint != "" {
			reason += ": " + hint
		}
		r.logf(p.Root + " fail " + scrub(reason, r.o.Home))
		return response{}, false
	}
	text, aerr := answer(stdout)
	resp, ok := parse(text)
	if aerr != nil || !ok {
		r.failed++
		r.o.keepFailure(r.conf, c, r.t0, stdout, stderr)
		reason := "invalid output"
		if aerr != nil {
			reason = aerr.Error()
		}
		if hint := agyAuthHint(stdout, stderr, b.where); hint != "" {
			reason += ": " + hint
		}
		r.logf(p.Root + " fail " + scrub(reason, r.o.Home))
		return response{}, false
	}
	return resp, true
}

// save writes the state, keeping the first error for result.
func (r *dreamRun) save() {
	if err := saveState(r.o.Home, r.st); err != nil && r.stateErr == nil {
		r.stateErr = err
	}
}

// result records the run and returns its exit: 2 when the watermarks could
// not be saved, 1 when a project failed.
func (r *dreamRun) result(n int) error {
	runErr := ""
	if r.failed > 0 {
		runErr = fmt.Sprintf("%d project(s) failed", r.failed) // so `status` never reads a run with failures as clean
	}
	if err := r.finish(n, r.total, runErr); err != nil && r.stateErr == nil {
		r.stateErr = err
	}
	outcome := "pass"
	if r.failed > 0 || r.stateErr != nil {
		outcome = "fail"
	}
	r.recordRun(n, outcome)
	if r.stateErr != nil {
		return &ExitError{2, "fyr dream: the watermarks could not be saved, so the next run re-sends this one: " + r.stateErr.Error()}
	}
	if r.failed > 0 {
		return &ExitError{1, fmt.Sprintf("fyr dream: %d project(s) failed; see %s", r.failed, filepath.Join(r.conf, "dream.log"))}
	}
	return nil
}
