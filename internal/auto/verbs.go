package auto

import (
	"context"
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"
	"time"

	"github.com/kesokaj/fyr/internal/dream"
	"github.com/kesokaj/fyr/internal/isolate"
	"github.com/kesokaj/fyr/internal/metrics"
)

// ExitError is a verb's exit status with the text it prints on stdout, as
// eval's refusals do.
type ExitError struct {
	Code int
	Msg  string
}

func (e *ExitError) Error() string { return e.Msg }

// Options is what every verb runs with; the zero Now, GOOS, Path and Env are
// the machine's own. Ports, Install and Metrics are the adapters only the
// binary can answer; `cmd/fyr` gives them, and a nil one is a check not run.
type Options struct {
	Home    string
	Out     io.Writer
	DryRun  bool
	Force   bool
	Now     func() time.Time
	GOOS    string
	Path    string
	Env     Env
	Ports   Ports
	Ingest  func() (string, error)
	Dream   func() error
	Install func() []Finding
	Metrics func() ([]Finding, error)
	// ReadLimit replaces every read's time limit; a test shortens it.
	ReadLimit time.Duration
	RealHome  string
	Self      string
	Repo      string
	// Work runs one Kickoff file as a worker; nil is isolate.RunWorker.
	Work func(context.Context, isolate.WorkerOptions, ...string) ([]isolate.WorkerResult, error)
	// IsolateAvailable checks host OS sandbox availability; nil is isolate.CheckAvailable.
	IsolateAvailable func() error
	// TestRO, TestRW and TestUnconfined let tests expose stub paths to Landlock.
	TestRO, TestRW []string
	TestUnconfined bool
	timerLookPath  func(string) (string, error)
	// Apply squashes an applied class's PASS branch onto the checkout (Phase 4); nil runs the apply step.
	Apply func(root, branch, class string) (bool, error)
	// TestRunner runs one `# auto: test` command in the apply worktree; nil runs runMarkedTest.
	TestRunner func(wtDir, runner, cmdLine string) error
	// Eval runs one `fyr eval` invocation (Phase 6 and Phase 7); nil runs `<self> eval`.
	Eval        func(context.Context, EvalRequest) (EvalOutcome, error)
	EvalHome    string
	EvalFixture string
	HoldoutFile string
	// AgyVersion returns the first line of `agy --version`; nil runs `agy --version`.
	AgyVersion func() string
	// Report writes the daily HTML metrics report once per calendar day on real sweeps (never in DryRun).
	Report func() error
	// GC runs daily disposable-file garbage collection once per 24h on real sweeps (never in DryRun; throttle lives in gc/state.json).
	GC func(time.Time) error
	// RecordBackgroundRun records a shape-only background_runs row at the end of a real sweep (never in DryRun).
	// Nil defaults to metrics.RecordBackgroundRun(Home, ...) when Home is non-empty.
	RecordBackgroundRun func(metrics.BackgroundRunRow) error
}

func (o Options) recordBackgroundRun(row metrics.BackgroundRunRow) error {
	if o.DryRun {
		return nil
	}
	if o.RecordBackgroundRun != nil {
		return o.RecordBackgroundRun(row)
	}
	if strings.TrimSpace(o.Home) == "" {
		return nil
	}
	return metrics.RecordBackgroundRun(o.Home, row)
}

func (o Options) realHome() string {
	if o.RealHome != "" {
		return o.RealHome
	}
	return o.Home
}

func (o Options) self() string {
	if o.Self != "" {
		return o.Self
	}
	exe, _ := os.Executable()
	return exe
}

func (o Options) workRun() func(context.Context, isolate.WorkerOptions, ...string) ([]isolate.WorkerResult, error) {
	if o.Work != nil {
		return o.Work
	}
	return isolate.RunWorker
}

func (o Options) limit(d time.Duration) time.Duration {
	if o.ReadLimit > 0 {
		return o.ReadLimit
	}
	return d
}

func (o Options) env() Env {
	if o.Env != nil {
		return o.Env
	}
	return machine{}
}

func (o Options) now() time.Time {
	if o.Now != nil {
		return o.Now()
	}
	return time.Now()
}

func (o Options) goos() string {
	if o.GOOS != "" {
		return o.GOOS
	}
	return runtime.GOOS
}

func (o Options) path() string {
	if o.Path != "" {
		return o.Path
	}
	return os.Getenv("PATH")
}

// Request is `on`'s flags; an empty field was not given. The verb has
// refused a flag given empty, and a value out of range, before this.
type Request struct {
	ConversationIdle string
}

// On turns auto on, or validates and reports what would change when DryRun is
// set. The config says on last, so no run sees "on" before the timer exists,
// and any refusal leaves it off (R3).
func On(o Options, r Request) error {
	c, err := prepareOn(o, r)
	if err != nil {
		return err
	}
	if o.DryRun {
		fmt.Fprintf(o.Out, "[dry-run] would turn auto on: stale after %s; fyr auto run runs hourly\n", c.ConversationIdle)
		if dream.TimerInstalledHere(o.Home, o.goos()) {
			fmt.Fprintln(o.Out, "[dry-run] would remove the legacy dream timer")
		}
		return nil
	}
	if err := unit.Install(o.Home, o.path(), o.goos()); err != nil {
		return refuseOn(o, c, err)
	}
	c.Enabled = true
	c.PausedUntil = ""
	if err := save(o.Home, c); err != nil {
		return &ExitError{1, "fyr auto on: " + err.Error() + "; the timer is installed and the config did not change"}
	}
	o.retireLegacyDreamOn()
	fmt.Fprintf(o.Out, "auto on: stale after %s; fyr auto run runs hourly\n", c.ConversationIdle)
	return nil
}

func prepareOn(o Options, r Request) (Config, error) {
	prev, _, err := Load(o.Home)
	if fi, lerr := os.Lstat(ConfigPath(o.Home)); lerr == nil && fi.Mode()&os.ModeSymlink != 0 {
		return Config{}, &ExitError{2, "fyr auto on: " + ConfigPath(o.Home) + " is a link; refused: run fyr auto off, which replaces it"}
	}
	c := defaults()
	if err == nil && prev.Enabled {
		c = prev
	}
	c.PausedUntil = ""
	if r.ConversationIdle != "" {
		c.ConversationIdle = r.ConversationIdle
	}
	if err := ValidConversationIdle(c.ConversationIdle); err != nil {
		return Config{}, &ExitError{2, "fyr auto on: " + err.Error()}
	}
	tm := unit
	if o.timerLookPath != nil {
		tm.LookPath = o.timerLookPath
	}
	if err := tm.Check(o.Home, o.path(), o.goos()); err != nil {
		if o.DryRun {
			return Config{}, &ExitError{2, err.Error()}
		}
		return Config{}, refuseOn(o, c, err)
	}
	return c, nil
}

func (o Options) retireLegacyDreamOn() {
	if !dream.TimerInstalledHere(o.Home, o.goos()) {
		return
	}
	if removed, err := dream.RemoveTimer(o.Home, o.goos()); err != nil {
		fmt.Fprintln(o.Out, "auto on: warning: could not remove legacy dream timer: "+oneLine(err.Error()))
	} else if removed {
		fmt.Fprintln(o.Out, "removed the legacy dream timer")
	}
}

// refuseOn leaves auto off and says why: exit 2 whether or not the off could
// be written, with both reasons when it could not.
func refuseOn(o Options, c Config, cause error) error {
	c.Enabled = false
	c.PausedUntil = ""
	msg := cause.Error()
	if err := save(o.Home, c); err != nil {
		msg += "; " + ConfigPath(o.Home) + " could not be turned off either: " + err.Error()
	}
	return &ExitError{2, msg}
}

// Off is the kill switch: no lock, a corrupt file or a link replaced, and
// its steps are all tried when real (auto config, auto timer, legacy dream
// timer). Exit 1 when one failed: a switch that reports off with `enabled: true`
// on disk is the worse lie.
func Off(o Options) error {
	c, found, err := Load(o.Home)
	_, lerr := os.Lstat(ConfigPath(o.Home))
	present := err != nil || found || lerr == nil
	timer, legacy := unit.InstalledHere(o.Home, o.goos()), dream.TimerInstalledHere(o.Home, o.goos())
	if !timer && !legacy && (!present || (found && !c.Enabled && c.PausedUntil == "")) {
		fmt.Fprintln(o.Out, "auto: already off")
		o.otherSystemNote()
		return nil
	}
	if o.DryRun {
		fmt.Fprintln(o.Out, "[dry-run] would turn auto off")
		if timer {
			fmt.Fprintln(o.Out, "[dry-run] would remove the auto timer")
		}
		if legacy {
			fmt.Fprintln(o.Out, "[dry-run] would remove the dream timer")
		}
		o.otherSystemNote()
		return nil
	}
	return o.applyOff(c, found, err, legacy)
}

func (o Options) applyOff(c Config, found bool, loadErr error, legacy bool) error {
	if loadErr != nil || !found {
		c = defaults()
	}
	c.Enabled = false
	c.PausedUntil = ""
	var failed []string
	if err := save(o.Home, c); err != nil {
		failed = append(failed, "could not write the config: "+err.Error())
	}
	if _, err := unit.Remove(o.Home, o.goos()); err != nil {
		failed = append(failed, err.Error())
	}
	if legacy {
		if _, err := dream.RemoveTimer(o.Home, o.goos()); err != nil {
			failed = append(failed, err.Error())
		}
	}
	o.otherSystemNote()
	if len(failed) > 0 {
		return &ExitError{1, "fyr auto off: " + strings.Join(failed, "; ")}
	}
	fmt.Fprintln(o.Out, "auto off")
	return nil
}

func (o Options) otherSystemNote() {
	if files := dream.OtherSystemTimerFiles(o.Home, o.goos()); len(files) > 0 {
		fmt.Fprintln(o.Out, "a legacy dream timer unit for another system is in this home and stays: "+strings.Join(files, ", "))
	}
	if files := unit.OtherSystemFiles(o.Home, o.goos()); len(files) > 0 {
		fmt.Fprintln(o.Out, "an auto timer unit for another system is in this home and stays: "+strings.Join(files, ", "))
	}
}

// Pause sets paused_until locklessly via atomic rename (same lockless contract
// as Off), keeping the OS timer installed. dur == 0 defaults to 24h; allowed
// range is 15m..30d. Refuses when auto is off or config is corrupt/symlinked.
func Pause(home string, now time.Time, dur time.Duration) (time.Time, error) {
	if dur == 0 {
		dur = DefaultPauseDuration
	}
	if dur < minPauseDuration || dur > maxPauseDuration {
		return time.Time{}, &ExitError{2, fmt.Sprintf("fyr auto pause: duration %s out of range (want 15m to 30d)", dur)}
	}
	if now.IsZero() {
		now = time.Now()
	}
	c, found, err := Load(home)
	if err != nil {
		return time.Time{}, &ExitError{1, "fyr auto pause: " + configLine(err)}
	}
	if !found || !c.Enabled {
		return time.Time{}, &ExitError{1, "fyr auto pause: auto is off; run fyr auto on first"}
	}
	until := now.UTC().Add(dur).Truncate(time.Second)
	c.PausedUntil = until.Format(time.RFC3339)
	if err := save(home, c); err != nil {
		return time.Time{}, &ExitError{1, "fyr auto pause: " + err.Error()}
	}
	return until, nil
}

// Resume clears paused_until locklessly via atomic rename without altering the
// OS timer. Fails closed on corrupt or symlinked auto.json.
func Resume(home string) error {
	c, found, err := Load(home)
	if err != nil {
		return &ExitError{1, "fyr auto resume: " + configLine(err)}
	}
	if !found || c.PausedUntil == "" {
		return nil
	}
	c.PausedUntil = ""
	if err := save(home, c); err != nil {
		return &ExitError{1, "fyr auto resume: " + err.Error()}
	}
	return nil
}

func stateLine(home string, err error) string {
	return "auto: state: " + err.Error() + "; the file is kept: remove " + dir(home) + "/runs.json to start the day's count over"
}

func configLine(err error) string {
	return "auto: config: " + oneLine(err.Error()) + "; run fyr auto off or on"
}
