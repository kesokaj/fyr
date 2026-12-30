package eval

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/kesokaj/fyr/internal/isolate"
	"github.com/kesokaj/fyr/internal/models"
)

// Options is one invocation of eval.
type Options struct {
	Root              string   // project checkout (suite, record scope, default fixture)
	Home              string   // fyr's home: sandboxes, stores
	RealHome          string   // $HOME: the token, the fingerprint
	Fixture           string   // the repository each row clones; "" is Root
	Self              string   // os.Executable(): the fyr that installs and lists
	Repo              string   // the install source tree (D16); "" is the harness embedded in Self
	Runner            string   // sandbox runner: isolate ("" uses isolate.DefaultRunner)
	Model             string   // explicit agy --model override; "" keeps default agy model
	Bare              bool     // skip harness install, exclude SB/bin from PATH, write bare-check.log
	Arm               string   // validated lowercase arm tag stored in trials.arm (default "" or "bare" when Bare)
	StageModelsPolicy bool     // stage Home's models-policy.json (0400) into sandbox (never RealHome)
	ExpectSkills      []string // optional expected skill slugs verified via CheckSkillLoaded
	Runs              int      // trials per row, 1 to MaxRuns; 0 is 1
	Parallel          int      // trials at once, 1 to MaxParallel; 0 is 1
	ACP               bool     // drive trials via `agy acp --stdio --process-per-session`
	Out               io.Writer
	Now               func() time.Time
	BrainWatch        func(dbPath, scratchDir string, scopes []string) (string, bool) // check c per-scope brain.db watch (ADR-506)
	TrialTokens       func(Result) int64                                              // optional token reader for live trial result lines
	HostOS            string                                                          // optional GOOS override for tests; "" uses runtime.GOOS
	AgyPath           string                                                          // optional agy binary path override for tests; "" uses exec.LookPath("agy")
	TestRO            []string
	TestRW            []string
	TestUnconfined    bool
}

// MaxRuns is the most trials of one row an invocation runs (the
// eval-metrics plan D25).
const MaxRuns = 25

// MaxParallel is the most trials an invocation runs at once (Item 23 of
// PLAN-2026-11-02-1806-fyr-speed).
const MaxParallel = MaxRuns

// Result is one trial's outcome: one run of a row in its own sandbox.
type Result struct {
	Row    string
	Trial  int    // 1 to Options.Runs
	Run    string // "<stamp>/<row>/<trial>", the sandbox under ProjectSandboxRoot; the trial's key
	Status string // StatusPass, StatusFail or StatusError
	Cause  string // classify's closed set; "" for a PASS
	// Reasons are the fixed reason strings, in the order the steps gave
	// them; Cause names one of them.
	Reasons        []string
	AgyExit        int
	Started        time.Time // the trial's start
	Seconds        int       // the whole trial
	SetupSeconds   int       // steps 1-8 (prepare); -1 when prepare did not complete
	SessionSeconds int       // the agy session(s); -1 when none started
	CheckSeconds   int       // step 13 (afterSession); -1 when not run
	Tokens         int64     // summed tokens across all sessions in this trial
	Dir            string    // the sandbox
	SkillChecked   bool      // true when Options.ExpectSkills was non-empty and checkSkillLoad ran in afterSession
	SkillLoaded    bool      // true when len(LoadedSkills) > 0 for Options.ExpectSkills
	LoadedSkills   []string  // matched expected skill slugs, sorted & deduplicated
}

// The fixed reason strings of a FAIL or an ERROR (SPEC-fyr-eval § One row,
// step 15); classify maps each to its status and cause.
// The steps internal/isolate runs carry its strings; eval's own are records,
// check, interrupted and ReasonAgent.
const (
	ReasonExists      = isolate.ReasonExists
	ReasonClone       = isolate.ReasonClone
	ReasonRecords     = "records list"
	ReasonSetup       = isolate.ReasonSetup
	ReasonInstall     = isolate.ReasonInstall
	ReasonSettings    = isolate.ReasonSettings
	ReasonToken       = isolate.ReasonToken
	ReasonCheck       = "check failed"
	ReasonDenied      = isolate.ReasonDenied
	ReasonInvalid     = isolate.ReasonInvalid
	ReasonProcs       = isolate.ReasonProcs
	ReasonRealConfig  = isolate.ReasonRealConfig
	ReasonCredentials = isolate.ReasonCredentials
	ReasonInterrupted = "interrupted"
	ReasonReplaced    = isolate.ReasonReplaced
	ReasonWrite       = isolate.ReasonWrite
)

// ProcsChecked reports whether safety check e runs on this system (O1).
const ProcsChecked = isolate.ProcsChecked

// ReasonAgent is the FAIL reason of an agent row whose agent the
// conversation store does not show invoked.
func ReasonAgent(agent string) string {
	return agentPrefix + agent + " in the conversation store"
}

// agentPrefix is ReasonAgent's fixed start, which classify matches.
const agentPrefix = "no invoke_subagent of "

// hostOS is runtime.GOOS, a fallback when Options.HostOS is empty.
var hostOS = runtime.GOOS

func (o Options) hostOS() string {
	if o.HostOS != "" {
		return o.HostOS
	}
	return hostOS
}

// ProjectSandboxRoot is where eval makes its sandboxes for project root under
// fyr's home: <home>/.config/fyr/eval/<project> (D9 of PLAN-2026-11-02-1806-fyr-speed).
func ProjectSandboxRoot(home, root string) string { return isolate.ProjectRoot(home, "eval", root) }

// Preflight is the refusals before step 1 that come before the suite is read
// (D20): root is a checkout, and the sandbox root passes guards a and b on
// its nearest existing ancestor. cmd calls it first; Run calls it again.
func Preflight(o Options) error {
	if err := validateEvalOptions(o); err != nil {
		return err
	}
	if err := isolate.OutsideCheckout(o.Root); err == nil {
		return fmt.Errorf("%s is not a git checkout", o.Root)
	}
	return isolate.CheckRoot(o.RealHome, o.Repo, ProjectSandboxRoot(o.Home, o.Root))
}

// Run refuses (error, no row run) or runs every row Options.Runs times, up
// to Options.Parallel trials at once, printing in trial order (rows in the
// order given and trials innermost), and returns one result per started
// trial. On ctx's end in-flight trials finish as ERROR (interrupted),
// unstarted trials are not run, and the trials started are returned with a
// nil error (D22; the eval-metrics plan D18; Item 23).
func Run(ctx context.Context, o Options, rows []Row) ([]Result, error) {
	if o.Runs == 0 {
		o.Runs = 1
	}
	if o.Runs < 1 || o.Runs > MaxRuns {
		return nil, fmt.Errorf("runs %d: want 1 to %d", o.Runs, MaxRuns)
	}
	if o.Parallel == 0 {
		o.Parallel = 1
	}
	if o.Parallel < 1 || o.Parallel > MaxParallel {
		return nil, fmt.Errorf("parallel %d: want 1 to %d", o.Parallel, MaxParallel)
	}
	if o.Fixture == "" {
		o.Fixture = o.Root
	}
	if abs, err := filepath.Abs(o.Fixture); err == nil {
		o.Fixture = abs
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if err := validateEvalOptions(o); err != nil {
		return nil, err
	}
	if err := Preflight(o); err != nil {
		return nil, err
	}
	if err := checkRows(rows); err != nil {
		return nil, err
	}
	agy, tok, cleanup, err := prepareEvalRunner(ctx, &o)
	if err != nil {
		return nil, err
	}
	defer cleanup()
	return runTrials(ctx, o, rows, agy, tok, o.Now().Format("2006-01-02-150405")), nil
}

func prepareEvalRunner(ctx context.Context, o *Options) (agy, tok string, cleanup func(), err error) {
	cleanup = func() {}
	if _, err := isolate.ResolveEvalRunner(o.Runner); err != nil {
		return "", "", cleanup, err
	}
	goos := o.hostOS()
	if _, err = isolate.CheckWorkLogin(o.Home, o.RealHome, goos); err != nil {
		return "", "", cleanup, err
	}
	agyLookup := "agy"
	if p := strings.TrimSpace(o.AgyPath); p != "" {
		agyLookup = p
	}
	agy, err = exec.LookPath(agyLookup)
	if err != nil {
		return "", "", cleanup, errors.New("agy not found on PATH")
	}
	tok, err = isolate.SyncWorkToken(o.Home, o.RealHome, goos)
	if err != nil {
		return "", "", cleanup, err
	}
	if o.Bare {
		return agy, tok, cleanup, nil
	}
	builtSelf, cleanSelf := isolate.PrepareSelf(ctx, o.Repo, o.Self)
	o.Self = builtSelf
	return agy, tok, cleanSelf, nil
}

func checkRows(rows []Row) error {
	if len(rows) == 0 {
		return errors.New("no row to run")
	}
	seen := map[string]bool{}
	for _, r := range rows {
		if seen[r.ID] {
			return fmt.Errorf("row %s is named twice", r.ID)
		}
		seen[r.ID] = true
		if err := checkOneRow(r); err != nil {
			return err
		}
	}
	return nil
}

func checkOneRow(r Row) error {
	if !validID.MatchString(r.ID) {
		return fmt.Errorf("row %q: invalid id", r.ID)
	}
	if r.Timeout < 0 || r.Timeout > MaxTimeout {
		return fmt.Errorf("row %s: timeout %s: want at most %s", r.ID, r.Timeout, MaxTimeout)
	}
	if r.Turns < 0 || r.Turns > MaxTurns {
		return fmt.Errorf("row %s: turns %d: want 1 to %d", r.ID, r.Turns, MaxTurns)
	}
	if r.Turns == 1 && r.Prompt2 != "" {
		return fmt.Errorf("row %s: turns 1 cannot have prompt2", r.ID)
	}
	if r.Turns > 1 && r.Prompt2 == "" {
		return fmt.Errorf("row %s: turns %d requires prompt2", r.ID, r.Turns)
	}
	return nil
}

type trialSpec struct {
	row   Row
	trial int
	run   string
	dir   string
}

type trialDone struct {
	idx int
	res Result
	out string
}

func trialSpecs(o Options, rows []Row, stamp string) []trialSpec {
	root := ProjectSandboxRoot(o.Home, o.Root)
	specs := make([]trialSpec, 0, len(rows)*o.Runs)
	for _, r := range rows {
		for i := 1; i <= o.Runs; i++ {
			run := path.Join(stamp, r.ID, strconv.Itoa(i))
			specs = append(specs, trialSpec{
				row:   r,
				trial: i,
				run:   run,
				dir:   filepath.Join(root, filepath.FromSlash(run)),
			})
		}
	}
	return specs
}

// runTrials runs each row o.Runs times under one stamp, trials innermost, up
// to o.Parallel at once (1 for a KindBenchmark row), printing each trial's
// notes and result line in trial order, and stops launching once ctx has ended.
func runTrials(ctx context.Context, o Options, rows []Row, agy, tok, stamp string) []Result {
	specs := trialSpecs(o, rows, stamp)
	finishRunMarker := evalStartRunMarker(ctx, o, stamp, len(specs) > 0)
	defer finishRunMarker()
	results := make([]Result, len(specs))
	outs := make([]string, len(specs))
	done := make([]bool, len(specs))
	ch := make(chan trialDone, len(specs))
	next, inFlight, launched, printed := 0, 0, 0, 0
	launch := func() {
		for next < len(specs) && inFlight < o.Parallel && ctx.Err() == nil {
			if inFlight > 0 && (specs[next].row.Kind == KindBenchmark || specs[next-1].row.Kind == KindBenchmark) {
				break
			}
			idx, s := next, specs[next]
			next++
			inFlight++
			launched++
			go func() {
				var buf bytes.Buffer
				tOpts := o
				tOpts.Out = &buf
				res := runRow(ctx, tOpts, s.row, agy, tok, s.dir)
				res.Trial, res.Run = s.trial, s.run
				ch <- trialDone{idx: idx, res: res, out: buf.String()}
			}()
		}
	}
	launch()
	for inFlight > 0 {
		d := <-ch
		inFlight--
		results[d.idx], outs[d.idx], done[d.idx] = d.res, d.out, true
		for printed < launched && done[printed] {
			printTrialResult(o, outs[printed], &results[printed])
			printed++
		}
		launch()
	}
	return results[:launched]
}

var evalArmRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,31}$`)

// ValidArm reports whether arm is a valid lowercase trial arm tag.
func ValidArm(arm string) bool {
	return evalArmRe.MatchString(arm)
}

func validateEvalOptions(o Options) error {
	if err := validateEvalModel(o.Home, o.Model); err != nil {
		return err
	}
	if o.Bare && o.Repo != "" {
		return errors.New("--bare cannot be combined with --repo")
	}
	if o.Bare && o.StageModelsPolicy {
		return errors.New("--bare cannot be combined with --stage-models-policy")
	}
	if o.Arm != "" && !ValidArm(o.Arm) {
		return fmt.Errorf("invalid --arm %q: want lowercase [a-z0-9][a-z0-9._-]{0,31}", o.Arm)
	}
	if o.StageModelsPolicy {
		if err := isolate.CheckModelsPolicyPresent(o.Home); err != nil {
			return err
		}
	}
	for _, s := range o.ExpectSkills {
		if !ValidateSkillSlug(s) {
			return fmt.Errorf("invalid expect-skill %q: want ^[a-z0-9][a-z0-9-]*$", s)
		}
	}
	return nil
}

func validateEvalModel(home, model string) error {
	pol, hasPol, err := models.LoadPolicy(home)
	if err != nil {
		return fmt.Errorf("load models policy: %w", err)
	}
	if model == "" {
		if hasPol && pol.RestrictsModels() {
			return fmt.Errorf("--model is required under restrictive models-policy.json: %w", models.ErrPolicyBlocked)
		}
		return nil
	}
	if !models.ModelIDRe.MatchString(model) {
		return fmt.Errorf("invalid --model %q", model)
	}
	if dec := pol.EvaluateModel(model, models.ModeHeadless); !dec.Allowed {
		return fmt.Errorf("--model %q: %w", model, dec.Err())
	}
	return nil
}

func printTrialResult(o Options, out string, r *Result) {
	if o.TrialTokens != nil && r.Tokens == 0 {
		tok := o.TrialTokens(*r)
		r.Tokens = tok
	}
	fmt.Fprint(o.Out, out)
	fmt.Fprintln(o.Out, resultLine(*r))
}

// FormatTokens formats a token total concisely with SI suffixes (k/M/G).
func FormatTokens(n int64) string {
	switch {
	case n >= 1_000_000_000:
		return fmt.Sprintf("%.1fG", float64(n)/1e9)
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1e6)
	case n >= 1_000:
		return fmt.Sprintf("%.1fk", float64(n)/1e3)
	default:
		return fmt.Sprintf("%d", n)
	}
}

// resultLine is a trial's line (SPEC-fyr-eval § The verb): the row and its
// trial, the status with the cause before the reasons, the session's
// seconds when one started, and formatted token totals when positive.
func resultLine(r Result) string {
	v := r.Status
	if r.Cause != "" || len(r.Reasons) > 0 {
		// A reason that is the cause word for word (interrupted) is said once.
		said := []string{r.Cause}
		for _, x := range r.Reasons {
			if x != r.Cause {
				said = append(said, x)
			}
		}
		v += " (" + strings.Join(said, "; ") + ")"
	}
	secs := fmt.Sprintf("%ds", r.Seconds)
	if r.SessionSeconds >= 0 {
		secs += fmt.Sprintf(" (%ds session)", r.SessionSeconds)
	}
	if r.Tokens > 0 {
		secs += "  " + FormatTokens(r.Tokens) + " tok"
	}
	return isolate.Printable(fmt.Sprintf("eval: %s#%d  %s  agy exit %d  %s  %s", r.Row, r.Trial, v, r.AgyExit, secs, r.Dir))
}

// runRow is steps 1-15 of SPEC-fyr-eval § One row for one trial. A failure
// inside steps 1-8 skips 9-13 and still runs 14 once the sandbox is eval's
// own (the comments follow the spec's numbers, IN52 of the 2026-10-27 audit).
// Steps 1, 2, 4, 6-12 and 14 are internal/isolate's.
func runRow(ctx context.Context, o Options, r Row, agy, tok, dir string) Result {
	t0 := time.Now()
	createdAt := t0.UTC().Format(time.RFC3339)
	w := newRow(o, r, dir, o.Now().Format("2006-01-02-1504"))
	res := Result{Row: r.ID, AgyExit: -1, Started: t0, SetupSeconds: -1, SessionSeconds: -1, CheckSeconds: -1, Dir: dir}
	made := false
	finish := func() Result {
		if made {
			evalStampDirMarker(dir, "eval-trial", createdAt, 0, evalTrialStripPaths)
		}
		res.Seconds = int(time.Since(t0).Seconds())
		res.Reasons = w.b.Reasons()
		res.Status, res.Cause = classify(res.Reasons, w.b.TimedOut())
		return res
	}
	// Step 1: a directory of this invocation, never one that already exists.
	if !w.b.Make() {
		return finish()
	}
	made = true
	evalStampDirMarker(dir, "eval-trial", createdAt, os.Getpid(), evalTrialStripPaths)
	if w.prepare(ctx) {
		res.SetupSeconds = int(time.Since(t0).Seconds())
		s0 := time.Now()
		res.AgyExit = w.session(ctx, agy, tok)
		if w.b.Started() {
			res.SessionSeconds = int(time.Since(s0).Seconds())
		}
		c0 := time.Now()
		if w.afterSession(ctx, &res) {
			res.CheckSeconds = int(time.Since(c0).Seconds())
		}
	}
	w.b.ExitChecks()
	if ctx.Err() != nil && !w.b.Has(ReasonInterrupted) {
		w.b.Fail(ReasonInterrupted)
	}
	return finish()
}
