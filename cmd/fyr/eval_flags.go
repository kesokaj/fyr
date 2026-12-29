package main

import (
	"flag"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/kesokaj/fyr/internal/eval"
	"github.com/kesokaj/fyr/internal/harness"
	fyrisolate "github.com/kesokaj/fyr/internal/isolate"
	"github.com/kesokaj/fyr/internal/models"
	"github.com/kesokaj/fyr/internal/search"
	"github.com/kesokaj/fyr/internal/trail"
)

// evalOpts holds parsed flags for `fyr eval`.
type evalOpts struct {
	fixture, runner, model, arm, expectSkill string
	expectSkills                             []string
	list, acp, jsonOut                       bool
	bare, stageModelsPolicy, keepSandboxes   bool
	runs, parallel                           int
}

func evalOptsOf(c *runtimeCtx) *evalOpts {
	if o, ok := c.opts.(*evalOpts); ok {
		return o
	}
	o := &evalOpts{}
	if c.opts == nil {
		c.opts = o
	}
	return o
}

func evalVerb() verb {
	return verb{flags: registerEvalFlags, writesState: evalWritesState, positional: true, readsRepo: true, run: runEval}
}

func evalWritesState(c *runtimeCtx) bool {
	// Sandboxes, the metrics store and the testing record; --list reads,
	// and a refused --home is refused before anything moves (D37).
	return !evalOptsOf(c).list && evalHomeRefused(c.homeFlag, c.home) == ""
}

func registerEvalFlags(c *runtimeCtx) {
	o := &evalOpts{}
	c.opts = o
	c.fs.StringVar(&o.fixture, "fixture", "", "the git repository `DIR` each row clones (default: this checkout)")
	c.fs.BoolVar(&o.list, "list", false, "print the suite's rows (id, agent or -, named or wide, version, kind) and run nothing")
	c.fs.StringVar(&o.model, "model", "", "pass --model `ID` to agy for each trial (default: agy default; required under restrictive models-policy.json)")
	c.fs.IntVar(&o.parallel, "parallel", 1, "run up to `N` trials at once, 1 to 25 (default 1; benchmark trials stay at 1)")
	c.fs.IntVar(&o.runs, "runs", 1, "run each named row `N` times, 1 to 25, each trial in its own sandbox")
	c.fs.String("suite-file", "", "read the suite from `PATH` outside every checkout; labels rows eval=holdout/<id>")
	c.fs.BoolVar(&o.acp, "acp", false, "drive trials via agy acp --stdio --process-per-session")
	c.fs.BoolVar(&o.bare, "bare", false, "run without installing the fyr harness (no rules, skills, agents, hooks, or sandbox fyr binary)")
	c.fs.StringVar(&o.arm, "arm", "", "tag each trial's trials.arm column with `NAME` (lowercase [a-z0-9][a-z0-9._-]{0,31}; default bare when --bare)")
	c.fs.StringVar(&o.expectSkill, "expect-skill", "", "verify each trial loaded skills in `SLUGS` (comma-separated skill slugs)")
	c.fs.BoolVar(&o.stageModelsPolicy, "stage-models-policy", false, "stage models-policy.json from --home into each sandbox (0400, never real $HOME)")
	c.fs.BoolVar(&o.keepSandboxes, "keep-sandboxes", false, "keep trial sandboxes untouched after ingest and recording (default deletes PASS and strips FAIL/ERROR)")
	c.fs.StringVar(&o.runner, "runner", fyrisolate.DefaultRunner, "where each trial's session runs: `R` is isolate (default "+fyrisolate.DefaultRunner+")")
	c.fs.BoolVar(&o.jsonOut, "json", false, "print the result as JSON")
}

func evalSuiteFile(c *runtimeCtx) (string, bool) {
	set := false
	c.fs.Visit(func(f *flag.Flag) { set = set || f.Name == "suite-file" })
	if fn := c.fs.Lookup("suite-file"); fn != nil {
		return fn.Value.String(), set
	}
	return "", set
}

func loadEvalSuite(c *runtimeCtx, root string, atHead bool) ([]eval.Row, error) {
	if path, set := evalSuiteFile(c); set {
		return eval.ReadSuiteFile(path)
	}
	return readSuite(c.home, root, atHead)
}

func labelHoldout(c *runtimeCtx, rows []eval.Row, results []eval.Result) {
	if _, set := evalSuiteFile(c); !set {
		return
	}
	for i := range rows {
		rows[i].ID = "holdout/" + rows[i].ID
	}
	for i := range results {
		results[i].Row = "holdout/" + results[i].Row
	}
}

func effectiveEvalArm(o *evalOpts) string {
	if o.arm != "" {
		return o.arm
	}
	if o.bare {
		return "bare"
	}
	return ""
}

func evalListUsage(c *runtimeCtx, names []string, seen map[string]bool) error {
	switch {
	case len(names) > 0:
		fmt.Fprintln(c.out, "fyr eval: --list takes no row")
		return exitCode(2)
	case seen["runs"]:
		fmt.Fprintln(c.out, "fyr eval: --list takes no --runs")
		return exitCode(2)
	case seen["parallel"]:
		fmt.Fprintln(c.out, "fyr eval: --list takes no --parallel")
		return exitCode(2)
	case seen["runner"]:
		fmt.Fprintln(c.out, "fyr eval: --list takes no runner flags")
		return exitCode(2)
	case seen["model"]:
		fmt.Fprintln(c.out, "fyr eval: --list takes no --model")
		return exitCode(2)
	case seen["bare"]:
		fmt.Fprintln(c.out, "fyr eval: --list takes no --bare")
		return exitCode(2)
	case seen["arm"]:
		fmt.Fprintln(c.out, "fyr eval: --list takes no --arm")
		return exitCode(2)
	case seen["expect-skill"]:
		fmt.Fprintln(c.out, "fyr eval: --list takes no --expect-skill")
		return exitCode(2)
	case seen["stage-models-policy"]:
		fmt.Fprintln(c.out, "fyr eval: --list takes no --stage-models-policy")
		return exitCode(2)
	case seen["keep-sandboxes"]:
		fmt.Fprintln(c.out, "fyr eval: --list takes no --keep-sandboxes")
		return exitCode(2)
	}
	return nil
}

func evalBareAndArmUsage(c *runtimeCtx, o *evalOpts, seen map[string]bool) error {
	if o.bare && (seen["repo"] || c.repoFlag != "") {
		return usageErr(c.out, "eval", "fyr eval: --bare cannot be combined with --repo")
	}
	if o.bare && o.stageModelsPolicy {
		return usageErr(c.out, "eval", "fyr eval: --bare cannot be combined with --stage-models-policy")
	}
	if (seen["arm"] || o.arm != "") && !eval.ValidArm(o.arm) {
		return usageErr(c.out, "eval", fmt.Sprintf("fyr eval: invalid --arm %q: want lowercase [a-z0-9][a-z0-9._-]{0,31}", o.arm))
	}
	return nil
}

func evalUnpinnedModelUsage(c *runtimeCtx) error {
	if evalHomeRefused(c.homeFlag, c.home) != "" {
		return nil
	}
	pol, hasPol, err := models.LoadPolicy(c.home)
	if err != nil {
		return usageErr(c.out, "eval", fmt.Sprintf("fyr eval: load models policy: %v", err))
	}
	if hasPol && pol.RestrictsModels() {
		return usageErr(c.out, "eval", "fyr eval: --model is required under restrictive models-policy.json; pass an allowed concrete model")
	}
	return nil
}

func evalModelUsage(c *runtimeCtx, modelSet bool, model string) error {
	if evalOptsOf(c).list {
		return nil
	}
	if !modelSet && model == "" {
		return evalUnpinnedModelUsage(c)
	}
	if !models.ModelIDRe.MatchString(model) {
		return usageErr(c.out, "eval", fmt.Sprintf("fyr eval: invalid --model %q", model))
	}
	pol := models.Policy{}
	if evalHomeRefused(c.homeFlag, c.home) == "" {
		loaded, _, err := models.LoadPolicy(c.home)
		if err != nil {
			return usageErr(c.out, "eval", fmt.Sprintf("fyr eval: load models policy: %v", err))
		}
		pol = loaded
	}
	if dec := pol.EvaluateModel(model, models.ModeHeadless); !dec.Allowed {
		if dec.Rule == "interactive_only" {
			return usageErr(c.out, "eval", fmt.Sprintf("fyr eval: --model %q is interactive-only and cannot run headless (%v)", model, dec.Err()))
		}
		return usageErr(c.out, "eval", fmt.Sprintf("fyr eval: --model %q: %v", model, dec.Err()))
	}
	return nil
}

func evalExpectSkillUsage(c *runtimeCtx, o *evalOpts, skillSet bool) error {
	if !skillSet && o.expectSkill == "" {
		o.expectSkills = nil
		return nil
	}
	skills, err := eval.ParseExpectSkills(o.expectSkill)
	if err != nil {
		return usageErr(c.out, "eval", fmt.Sprintf("fyr eval: invalid --expect-skill %q: %v", o.expectSkill, err))
	}
	o.expectSkills = skills
	return nil
}

// evalUsage is the usage errors, exit 2, before any other refusal.
func evalUsage(c *runtimeCtx, names []string) error {
	o := evalOptsOf(c)
	seen := map[string]bool{}
	c.fs.Visit(func(f *flag.Flag) { seen[f.Name] = true })
	if o.list {
		if err := evalListUsage(c, names, seen); err != nil {
			return err
		}
	}
	switch {
	case !o.list && len(names) == 0:
		return usageErr(c.out, "eval", "")
	case o.runs < 1 || o.runs > eval.MaxRuns:
		return usageErr(c.out, "eval", fmt.Sprintf("fyr eval: --runs %d: want 1 to %d", o.runs, eval.MaxRuns))
	case o.parallel < 1 || o.parallel > eval.MaxParallel:
		return usageErr(c.out, "eval", fmt.Sprintf("fyr eval: --parallel %d: want 1 to %d", o.parallel, eval.MaxParallel))
	}
	if err := evalModelUsage(c, seen["model"], o.model); err != nil {
		return err
	}
	if err := evalBareAndArmUsage(c, o, seen); err != nil {
		return err
	}
	if err := evalExpectSkillUsage(c, o, seen["expect-skill"]); err != nil {
		return err
	}
	if err := fyrisolate.CheckEvalRunner(o.runner); err != nil {
		return usageErr(c.out, "eval", "fyr eval: "+err.Error())
	}
	return nil
}

// evalRefuse prints an eval refusal and returns exit 2.
func (c *runtimeCtx) evalRefuse(format string, a ...any) error {
	fmt.Fprintln(c.out, search.Printable("eval: "+fmt.Sprintf(format, a...)))
	return exitCode(2)
}

// evalHomeRefused is why `fyr eval` refuses its --home, or "" (ledger D37):
// a run writes its sandboxes, its eval=<row> sessions and its testing record
// under --home, so a missing one, the real home, or a home that reaches the
// real state through a link would put them in the operator's own stores.
// writesState asks it too, so a refused run never writes to the real home.
func evalHomeRefused(homeFlag, home string) string {
	if homeFlag == "" {
		return "--home is required: a run writes its sandboxes, metrics and testing record there; pass a home outside every checkout, never the real one"
	}
	if real, shared := sharesRealState(home); shared {
		return fmt.Sprintf("--home %s is the real home %s, or shares its state directory; pass a separate home", home, real)
	}
	return ""
}

// sharesRealState reports whether home is a real home, or reaches a real
// home's state through a link: home itself, home/.config, home/.config/fyr
// or any entry directly in it (the stores, their -wal and -shm files, the
// registration key, eval/), each compared by file identity (os.SameFile, so a
// case variant of the path on a case-insensitive disk and a bind mount count)
// with the same path. The real homes are $HOME and the account's home from
// the account database, which a changed HOME does not move. A dangling link
// on the way counts as shared: where it leads cannot be told yet (the
// security review of D37).
func sharesRealState(home string) (string, bool) {
	for _, real := range realHomesFor(home) {
		if sharesHome(home, real) {
			return real, true
		}
	}
	return "", false
}

// realHomes is $HOME and the account's home, each once.
func realHomes() []string {
	return realHomesFor("")
}

func realHomesFor(home string) []string {
	var homes []string
	if h, err := evalUserHomeDir(home); err == nil {
		homes = append(homes, h)
	}
	if h, err := evalAccountHomeDirForHome(home)(); err == nil && h != "" && !trail.SameDir(h, firstOf(homes)) {
		homes = append(homes, h)
	}
	return homes
}

// accountHomeDir is the account's home from the account database (LookupId,
// never Current, which falls back to HOME); a test seam, so a test never
// names the operator's own home as --home.
var accountHomeDir = func() (string, error) {
	u, err := user.LookupId(strconv.Itoa(os.Getuid()))
	if err != nil {
		return "", err
	}
	return u.HomeDir, nil
}

func firstOf(s []string) string {
	if len(s) == 0 {
		return ""
	}
	return s[0]
}

// sharesHome is sharesRealState for one real home.
func sharesHome(home, real string) bool {
	pairs := [][2]string{{home, real}}
	a, b := home, real
	for _, part := range strings.Split(harness.StateDir, "/") {
		a, b = filepath.Join(a, part), filepath.Join(b, part)
		pairs = append(pairs, [2]string{a, b})
	}
	// Every entry the home's state directory holds, by name: a store, a
	// side file or the key, symlinked or hard-linked to the real one, would
	// send that write there (D37's security review, round 2).
	entries, _ := os.ReadDir(a)
	for _, e := range entries {
		pairs = append(pairs, [2]string{filepath.Join(a, e.Name()), filepath.Join(b, e.Name())})
	}
	for _, p := range pairs {
		if dangling(p[0]) || sameFile(p[0], p[1]) {
			return true
		}
	}
	return false
}

// sameFile reports whether a and b are one file or directory: by identity
// when both exist, else by their cleaned spelling.
func sameFile(a, b string) bool {
	ia, errA := os.Stat(a)
	ib, errB := os.Stat(b)
	if errA == nil && errB == nil {
		return os.SameFile(ia, ib)
	}
	return filepath.Clean(a) == filepath.Clean(b)
}

// dangling reports whether p is a link whose target does not resolve.
func dangling(p string) bool {
	fi, err := os.Lstat(p)
	if err != nil || fi.Mode()&os.ModeSymlink == 0 {
		return false
	}
	_, err = os.Stat(p)
	return err != nil
}
