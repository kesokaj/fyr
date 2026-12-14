package eval

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/kesokaj/fyr/internal/isolate"
)

// Bounds of one CLI session, variables so a test can shorten them: agy's own
// --print-timeout is 20m, and 25m is the kit's `timeout --foreground` around it.
var (
	agyTimeout = 25 * time.Minute
	stopGrace  = 5 * time.Second
)

// namedGrants is the allow list of a named row (run.sh:212).
var namedGrants = func() []string {
	var out []string
	for _, c := range strings.Fields("git go gofmt cat ls date mkdir pwd grep rg find sort wc head tail printf echo cp ln test diff fyr chmod readlink bash python3 sleep govulncheck") {
		out = append(out, "command("+c+")")
	}
	return append(out, "read_file(*)", "write_file(*)")
}()

// row is one row's sandbox and what eval adds to it: the row's setup, check
// and agent, and the records baseline.
type row struct {
	o     Options
	r     Row
	b     *isolate.Box
	stamp string // {{STAMP}}: the row's start, %F-%H%M
}

// newRow is row r's sandbox at dir, as Run builds one.
func newRow(o Options, r Row, dir, stamp string) *row {
	grants := namedGrants
	if _, wide := r.Wide(); wide {
		grants = []string{"command(*)", "read_file(*)", "write_file(*)"}
	}
	timeout, printTimeout := rowTimeouts(r.Timeout)
	b := isolate.New(isolate.Config{
		Dir: dir, Source: o.Fixture, RealHome: o.RealHome, Repo: o.Repo, Self: o.Self,
		Grants: grants, GitName: "agy-rel", GitEmail: "agy-rel@localhost",
		Model: o.Model, EvalModel: o.Model, Timeout: timeout, SkipStores: true,
		StageModelsPolicy: o.StageModelsPolicy, PolicyHome: o.Home, Bare: o.Bare,
		BrainWatch:   trialBrainWatch(o, dir),
		PrintTimeout: printTimeout, StopGrace: stopGrace,
		Prefix: "eval: " + r.ID, Out: o.Out, ACP: r.ACP || o.ACP,
		TestRO: o.TestRO, TestRW: o.TestRW, TestUnconfined: o.TestUnconfined,
	})
	return &row{o: o, r: r, b: b, stamp: stamp}
}

func rowTimeouts(d time.Duration) (time.Duration, string) {
	if d <= 0 {
		return agyTimeout, "20m"
	}
	if d < time.Minute {
		return d, d.String()
	}
	return d + 5*time.Minute, fmt.Sprintf("%dm", int(d/time.Minute))
}

func trialBrainWatch(o Options, dir string) func(string) (string, bool) {
	scopes := []string{filepath.Join(dir, "app")}
	if o.Fixture != "" && !samePath(o.Fixture, o.Root) {
		scopes = append(scopes, o.Fixture)
	}
	scratch := filepath.Dir(dir)
	return func(dbPath string) (string, bool) {
		if o.BrainWatch == nil {
			return "", false
		}
		return o.BrainWatch(dbPath, scratch, scopes)
	}
}

func samePath(a, b string) bool {
	ca, cb := filepath.Clean(a), filepath.Clean(b)
	if ca == cb {
		return true
	}
	if ra, err := filepath.EvalSymlinks(ca); err == nil {
		ca = ra
	}
	if rb, err := filepath.EvalSymlinks(cb); err == nil {
		cb = rb
	}
	return ca == cb
}

// prepare is steps 2-8 of SPEC-fyr-eval § One row; false means the row has
// failed and no CLI runs.
func (w *row) prepare(ctx context.Context) bool {
	if !w.b.Clone(ctx) || !w.recordsBefore(ctx) {
		return false
	}
	w.b.Fingerprint()
	if !w.runSetup(ctx) || !w.installOrVerifyBare(ctx) {
		return false
	}
	if reason, wide := w.r.Wide(); wide {
		w.b.Note("runs with command(*) in its throwaway clone: %s", reason)
	}
	if !w.b.Settings() {
		return false
	}
	w.b.Baseline()
	return ctx.Err() == nil
}

// runSetup is step 5: the row's setup script in the clone, plus record sync
// if setup modified .agents/trail.jsonl on a non-bare run.
func (w *row) runSetup(ctx context.Context) bool {
	if w.r.Setup == "" {
		return true
	}
	trailPath := filepath.Join(w.b.App(), ".agents", "trail.jsonl")
	beforeTrail, _ := os.ReadFile(trailPath)
	if !w.b.Bash(ctx, w.r.Setup, w.setupEnv(), "setup.log") {
		w.b.Fail(ReasonSetup)
		return false
	}
	if w.o.Bare {
		return true
	}
	if afterTrail, err := os.ReadFile(trailPath); err == nil && !bytes.Equal(beforeTrail, afterTrail) {
		return w.syncRecords(ctx)
	}
	return true
}

func (w *row) installOrVerifyBare(ctx context.Context) bool {
	if w.o.Bare {
		return w.b.VerifyBare()
	}
	return w.b.Install(ctx)
}

// recordsBefore is step 3.
func (w *row) recordsBefore(ctx context.Context) bool {
	// Step 3: what the trail held before the agent ran; a check counts only
	// the records the run adds (run.sh:52-62).
	before := filepath.Join(w.b.Home(), "records-before.txt")
	var list []byte
	if !w.o.Bare {
		if _, err := os.Stat(filepath.Join(w.b.App(), ".agents", "trail.jsonl")); err == nil {
			if !w.syncRecords(ctx) {
				return false
			}
			cmd := exec.CommandContext(ctx, w.o.Self, "record", "list", "--home", w.b.Home())
			cmd.Dir = w.b.App()
			cmd.Env = isolate.FyrEnv()
			var errb strings.Builder
			cmd.Stderr = &errb
			if list, err = cmd.Output(); err != nil {
				w.b.Note("record list: %v: %s", err, strings.TrimSpace(errb.String()))
				w.b.Fail(ReasonRecords)
				return false
			}
		}
	}
	if err := os.WriteFile(before, list, 0o600); err != nil {
		w.b.Fail(ReasonRecords)
		return false
	}
	return true
}

func (w *row) syncRecords(ctx context.Context) bool {
	cmd := exec.CommandContext(ctx, w.o.Self, "record", "sync", "--home", w.b.Home())
	cmd.Dir = w.b.App()
	cmd.Env = isolate.FyrEnv()
	var errb strings.Builder
	cmd.Stderr = &errb
	if err := cmd.Run(); err != nil {
		w.b.Note("record sync: %v: %s", err, strings.TrimSpace(errb.String()))
		w.b.Fail(ReasonRecords)
		return false
	}
	return true
}

// nothingQueuedLine is the closing handoff's Kickoff line when a pipeline
// has no remaining work (skills/fyr-handoff/SKILL.md); a multi-turn row stops
// once a session prints it (ADR-509).
const nothingQueuedLine = "Nothing queued; start the next task in a fresh conversation."

// session is steps 9-10: prompt, then prompt2 (up to r.Turns total sessions
// when r.Turns > 1, or one follow-up when r.Turns == 0 && r.Prompt2 != "")
// while the previous session exited 0 on an intact sandbox (and for r.Turns > 1,
// without printing nothingQueuedLine). It returns the last agy exit status (-1: none, killed).
func (w *row) session(ctx context.Context, agy, tok string) int {
	vars := map[string]string{"CLONE": w.b.App(), "SB": w.b.Home(), "FIXDIR": w.o.Fixture, "STAMP": w.stamp}
	rc := w.b.Session(ctx, agy, tok, Expand(w.r.Prompt, vars), "out.txt")
	turns := w.r.Turns
	if turns == 0 && w.r.Prompt2 != "" {
		turns = 2
	}
	prevOut := filepath.Join(w.b.Dir(), "out.txt")
	// An earlier session may have replaced the sandbox: each later session
	// opens its output through the same paths, so it runs only on an intact one.
	for t := 2; t <= turns && rc == 0 && ctx.Err() == nil && w.b.Intact(); t++ {
		if w.r.Turns > 1 && outDone(prevOut) {
			break
		}
		name := fmt.Sprintf("out%d.txt", t)
		rc = w.b.Session(ctx, agy, tok, Expand(w.r.Prompt2, vars), name)
		prevOut = filepath.Join(w.b.Dir(), name)
	}
	return rc
}

func outDone(path string) bool {
	f, err := isolate.OpenRegular(path, os.O_RDONLY)
	if err != nil {
		return false
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 4<<20))
	return err == nil && strings.Contains(string(b), nothingQueuedLine)
}

// afterSession is steps 11-13. A sandbox the session replaced is not
// followed: no removal through it, no check run in it. It reports whether
// step 13 ran.
func (w *row) afterSession(ctx context.Context, res *Result) bool {
	if !w.b.After() || ctx.Err() != nil {
		return false
	}
	// Step 13: the row's check.
	if !w.b.Bash(ctx, w.r.Check, w.checkEnv(), "check.log") {
		w.b.Fail(ReasonCheck)
	}
	// Step 13, check f: the agent the row names was invoked.
	if w.r.Agent != "" {
		ok, notes := invokedNotes(w.b.Home(), w.r.Agent)
		for _, n := range notes {
			w.b.Note("%s", n)
		}
		if !ok {
			w.b.Fail(ReasonAgent(w.r.Agent))
		}
	}
	w.checkSkillLoad(res)
	return true
}

func (w *row) checkSkillLoad(res *Result) {
	if len(w.o.ExpectSkills) == 0 {
		return
	}
	loaded, notes := CheckSkillLoaded(w.b.Home(), w.o.ExpectSkills)
	for _, n := range notes {
		w.b.Note("%s", n)
	}
	res.SkillChecked = true
	res.LoadedSkills = loaded
	res.SkillLoaded = len(loaded) > 0
}

// checkEnv is run.sh's check environment (:237): env -i, eval's own PATH
// (the wrapper directory is never on it), HOME=SB, and the row's paths.
func (w *row) checkEnv() []string {
	env := []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + w.b.Home(),
		"SB=" + w.b.Home(),
		"OUT=" + filepath.Join(w.b.Dir(), "out.txt"),
		"OUT2=" + filepath.Join(w.b.Dir(), "out2.txt"),
		"EVENTS=" + filepath.Join(w.b.Dir(), "events.jsonl"),
		"FIXDIR=" + w.o.Fixture,
		"CLONE=" + w.b.App(),
	}
	for t := 3; t <= w.r.Turns; t++ {
		env = append(env, fmt.Sprintf("OUT%d=%s", t, filepath.Join(w.b.Dir(), fmt.Sprintf("out%d.txt", t))))
	}
	return env
}

// setupEnv is the check's, plus the git identity run.sh's gi() used, and FYR,
// this binary: setup runs before the install, so $SB/bin/fyr is not there yet.
func (w *row) setupEnv() []string {
	env := w.checkEnv()
	if w.o.Bare {
		env = append(env, "FYR=", "FYR_EVAL_BARE=1")
	} else {
		env = append(env, "FYR="+w.o.Self)
	}
	return append(env,
		"GIT_AUTHOR_NAME=fixture", "GIT_AUTHOR_EMAIL=f@localhost",
		"GIT_COMMITTER_NAME=fixture", "GIT_COMMITTER_EMAIL=f@localhost")
}
