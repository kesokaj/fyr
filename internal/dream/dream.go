// Package dream is `fyr dream`: the background job that reads every
// registered project's memory, trail, feedback, a numbers-only summary of its
// metrics and the Antigravity transcripts (after ingesting every session's shape
// into the metrics store), asks
// a CLI with no tool granted what should become a rule, a skill or a memory, and
// stores the answer as global `proposal` records (R3's exception, R10, plan
// 2026-09-30-parity-memory-dream; brain plan Phase 4: only projects idle for
// a day, read from their records).
package dream

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/kesokaj/fyr/internal/brain"
	"github.com/kesokaj/fyr/internal/metrics"
	"github.com/kesokaj/fyr/internal/models"
	"github.com/kesokaj/fyr/internal/search"
	"github.com/kesokaj/fyr/internal/trail"
)

// maxPrompt caps what one project sends to the CLI (the plan's Interfaces).
const maxPrompt = 256 * 1024

// Options is one run.
type Options struct {
	Home       string // fyr's home (--home); the child CLI keeps the real environment
	Model      string // optional --model ID; empty picks dreamer from models.json + models-policy.json when present
	All        bool
	Project    string // --project <dir>
	DryRun     bool
	SkipIngest bool // true when caller (fyr auto) already ingested metrics first
	Out        io.Writer
	Now        func() time.Time
	Projects   func(home string) ([]search.Project, error) // defaultProjects; a test replaces it
	Scopes     func(home string) ([]string, error)         // brain.Scopes: projects whose trail is records; a test replaces it
	// Active says why a project is in use and is not dreamt over yet, ""
	// when it has been idle for idleFor (D22); nil is the real check
	// (activityIn), a test replaces it.
	Active func(home string, p search.Project, now time.Time) string
	// Session reports whether an interactive agy session of the operator's
	// runs, which an --all run needs before it does anything (plan D2, D9);
	// nil is the real check (agySession), a test replaces it.
	Session func() (bool, error)
	// ConversationIdle enables sliding-window conversation evaluation (cutoff = now - ConversationIdle)
	// without whole-project idle blocks (ADR-524). Zero preserves the 24h project idle gate.
	ConversationIdle time.Duration
	// HarnessRepo is the optional resolved harness checkout included in --all targets.
	HarnessRepo string
	// WriteRatings persists validated conversation ratings in realRun (never in DryRun).
	// Nil defaults to writing session_ratings in metrics.db during realRun.
	WriteRatings func(home, project string, rows []metrics.SessionRating) error
	// RecordBackgroundRun records a shape-only background_runs row in realRun (never in DryRun).
	// Nil defaults to metrics.RecordBackgroundRun during realRun.
	RecordBackgroundRun func(metrics.BackgroundRunRow) error

	brainHome string      // where the brain store is read: Home, or a dry run's copy
	hooks     *dreamHooks // unexported per-Options test hooks; nil preserves defaults
}

// idleFor is how long a project must have been left alone before a dream
// reads it (brain plan D22): no commit, no record update, no Antigravity
// session in that window.
const (
	idleFor          = 24 * time.Hour
	preflightLockTTL = 2 * time.Hour
	activeSyncWindow = 15 * time.Minute
)

// cooldown is how long an --all run leaves a project alone after its CLI
// call started, success or failure (visible-dream plan D10): a failed
// project keeps its watermark, so an hourly timer would otherwise try it
// every hour, each a call of up to cliTimeout.
const cooldown = 24 * time.Hour

// Input is one piece of what a project sends.
type Input struct {
	Kind, Label, Text string
	Time              time.Time
}

// Collected is what one project would send.
type Collected struct {
	Root, Name string
	Changed    bool
	Inputs     []Input
	Dropped    []string
	Prompt     string
	// Through is just before the oldest dated input the cap dropped, or zero
	// when it dropped none: the watermark a successful run stores (ADR-069).
	Through time.Time
}

// firstLook is how far back a project's first dream reads.
const firstLook = 14 * 24 * time.Hour

func defaultProjects(home string) ([]search.Project, error) {
	return defaultProjectsWithHooks(hooksForHome(home), home)
}

func defaultProjectsWithHooks(h *dreamHooks, home string) ([]search.Project, error) {
	projects, err := search.ListProjects(home)
	if err != nil {
		return nil, err
	}
	agyWS, err := search.ListAgyWorkspaces(home)
	if err != nil {
		return nil, err
	}
	return filterRefusedProjectsWithHooks(h, append(projects, agyWS...), home), nil
}

func (o *Options) withDefaults() {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Projects == nil {
		h := o.hooks
		o.Projects = func(home string) ([]search.Project, error) { return defaultProjectsWithHooks(h, home) }
	}
	if o.Scopes == nil {
		o.Scopes = brain.Scopes
	}
	if o.brainHome == "" {
		o.brainHome = o.Home
	}
	if o.Active == nil {
		bh, h := o.brainHome, o.hooks
		o.Active = func(home string, p search.Project, now time.Time) string {
			return activityInWithHooks(h, home, bh, p, now)
		}
	}
	if o.Session == nil {
		h := o.hooks
		o.Session = func() (bool, error) { return agySessionWithHooks(h, runtime.GOOS, os.Getuid()) }
	}
	if !o.DryRun && o.RecordBackgroundRun == nil && strings.TrimSpace(o.Home) != "" {
		h := o.Home
		o.RecordBackgroundRun = func(row metrics.BackgroundRunRow) error {
			return metrics.RecordBackgroundRun(h, row)
		}
	}
}

// Run is `fyr dream`. Exactly one of All and Project is set: cmd/fyr refuses
// any other command line as a usage error, with dream's synopsis, before Run
// is called (ledger item 86); the guard below only keeps another caller from
// a run that would lock, log or write first.
func Run(o Options) error {
	if o.All == (o.Project != "") {
		return &ExitError{2, "fyr dream: exactly one of --all and --project"}
	}
	if o.hooks != nil && strings.TrimSpace(o.Home) != "" {
		defer registerHomeHooks(o.Home, o.hooks)()
	}
	if o.DryRun && o.brainHome == "" {
		// A dry run reads a copy of the brain store: opening the live one
		// migrates it, loads trail.jsonl into it, or creates it (security
		// review of the dream over records, finding 5).
		tmp, cleanup, err := brainCopy(o.Home)
		if err != nil {
			return &ExitError{2, "fyr dream: " + err.Error()}
		}
		defer cleanup()
		o.brainHome = tmp
	}
	o.withDefaults()
	if !o.DryRun {
		return o.realRun()
	}
	projects, skips, err := o.targets()
	if err != nil {
		return &ExitError{2, "fyr dream: " + err.Error()}
	}
	st, err := readState(o.Home)
	if err != nil {
		return &ExitError{2, "fyr dream: " + err.Error()}
	}
	return o.dryRun(projects, skips, st)
}

// inUse is why p is not idle yet, "" when it is. An active or invalid
// release.lock or legacy preflight.lock always blocks dreaming regardless of
// ConversationIdle; under --all with ConversationIdle == 0, whole-project
// activity also blocks.
func (o Options) inUse(p search.Project) string {
	now := time.Now()
	if o.Now != nil {
		now = o.Now()
	}
	if why, err := preflightLockStatus(p.Root, now); err != nil {
		return "release/preflight lock invalid: " + err.Error()
	} else if why != "" {
		return why
	}
	if !o.All || o.ConversationIdle > 0 || o.Active == nil {
		return ""
	}
	return o.Active(o.Home, p, now)
}

var releaseLockNames = [2]string{"release.lock", "preflight.lock"}

func checkNoSymlinkDir(path, label string) (bool, error) {
	fi, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return false, fmt.Errorf("%w: %s is a symlink", trail.ErrStampSymlink, label)
	}
	if !fi.IsDir() {
		return false, fmt.Errorf("%w: %s is not a directory", trail.ErrStampNotRegular, label)
	}
	return true, nil
}

func checkScratchLockFile(scratchDir, name string, now time.Time) (string, error) {
	fi, err := os.Lstat(filepath.Join(scratchDir, name))
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("%w: .agents/scratch/%s is a symlink", trail.ErrStampSymlink, name)
	}
	if !fi.Mode().IsRegular() {
		return "", fmt.Errorf("%w: .agents/scratch/%s is not a regular file", trail.ErrStampNotRegular, name)
	}
	if now.Sub(fi.ModTime()) < preflightLockTTL {
		return name + " active (mtime " + fi.ModTime().UTC().Format(time.RFC3339) + ")", nil
	}
	return "", nil
}

// preflightLockStatus checks <root>/.agents/scratch/release.lock and legacy
// preflight.lock without following symlinks on .agents, .agents/scratch, or
// either lock file. Symlinks, FIFOs, directories, and stat errors fail closed
// with an error; a regular lock newer than preflightLockTTL returns a non-empty
// skip reason (preferring release.lock when both exist).
func preflightLockStatus(root string, now time.Time) (string, error) {
	if strings.TrimSpace(root) == "" || root == search.GlobalWorkspace {
		return "", nil
	}
	agentsDir := filepath.Join(root, ".agents")
	if ok, err := checkNoSymlinkDir(agentsDir, ".agents"); err != nil || !ok {
		return "", err
	}
	scratchDir := filepath.Join(agentsDir, "scratch")
	if ok, err := checkNoSymlinkDir(scratchDir, ".agents/scratch"); err != nil || !ok {
		return "", err
	}
	var active string
	for _, name := range releaseLockNames {
		why, err := checkScratchLockFile(scratchDir, name, now)
		if err != nil {
			return "", err
		}
		if active == "" && why != "" {
			active = why
		}
	}
	return active, nil
}

// activityIn is the real check behind Options.Active: the newest of the
// checkout's last commit, its scope's last record update and its newest
// Antigravity conversation, when that is within idleFor of now. A
// record dated after now is clock skew or a planted line, never a sign of
// use (security review of the dream over records, finding 4). The commit
// is read through trail.Log, which refuses a partial clone on a git that
// would fetch through the clone's own config (finding 2).
func activityIn(home, brainHome string, p search.Project, now time.Time) string {
	return activityInWithHooks(hooksForHome(home), home, brainHome, p, now)
}

func activityInWithHooks(h *dreamHooks, home, brainHome string, p search.Project, now time.Time) string {
	return activityWithinWithHooks(h, home, brainHome, p, now, idleFor)
}

func activityWithin(home, brainHome string, p search.Project, now time.Time, window time.Duration) string {
	return activityWithinWithHooks(hooksForHome(home), home, brainHome, p, now, window)
}

func activityWithinWithHooks(h *dreamHooks, home, brainHome string, p search.Project, now time.Time, window time.Duration) string {
	cut := now.Add(-window)
	if out, err := trail.Log(p.Root, "-1", "--format=%ct"); err == nil {
		if sec, err := strconv.ParseInt(strings.TrimSpace(string(out)), 10, 64); err == nil {
			if t := time.Unix(sec, 0); t.After(cut) && !t.After(now) {
				return "a commit at " + t.UTC().Format(time.RFC3339)
			}
		}
	}
	if in, err := h.forDreamFn()(brainHome, p.Root, now, now); err == nil && in.Last.After(cut) {
		return "a record updated at " + in.Last.UTC().Format(time.RFC3339)
	}
	if convs, _, err := search.AgyConversationTextInWindow(home, p.Root, cut, now); err == nil && len(convs) > 0 {
		return "an Antigravity session at " + convs[0].Modified.UTC().Format(time.RFC3339)
	}
	return ""
}

// absent says why p cannot be dreamt over at all, or "" when it is valid
// (a directory on disk or search.GlobalWorkspace).
func absent(p search.Project) string {
	if p.Root == search.GlobalWorkspace {
		return ""
	}
	if info, err := os.Stat(p.Root); err != nil || !info.IsDir() {
		return "gone"
	}
	if _, _, err := trail.Roots(p.Root); err != nil && !errors.Is(err, trail.ErrNotCheckout) {
		return "invalid git checkout"
	}
	return ""
}

// attempted is when an --all run last started root's CLI call, when that is
// within cooldown of now, and zero otherwise; --project, which the operator
// asked for, ignores it. When ConversationIdle > 0, only failed/incomplete
// attempts trigger the 24h cooldown so newly-stale conversations are rated hourly.
func (o Options) attempted(st state, root string) time.Time {
	if !o.All {
		return time.Time{}
	}
	m := st.Attempts
	if o.ConversationIdle > 0 {
		m = st.FailedAttempts
	}
	t, ok := m[root]
	if !ok || !t.After(o.Now().Add(-cooldown)) {
		return time.Time{}
	}
	return t
}

func (o Options) window(st state, root string) (since, upper, cutoff time.Time) {
	now := o.Now()
	since = o.since(st, root)
	if o.ConversationIdle > 0 {
		cutoff = now.Add(-o.ConversationIdle)
		return since, cutoff, cutoff
	}
	return since, now, time.Time{}
}

func (o Options) since(st state, root string) time.Time {
	if t, ok := st.Projects[root]; ok {
		return t
	}
	return o.Now().Add(-firstLook)
}

// command is the headless call with no tool granted (D4, D7b, D28; ADR-089).
// Antigravity has no no-tools flag: it runs in plan mode from a HOME whose
// settings grant no tool without review, the operator's own when the oracle
// shows that, else a private one that grants nothing (branchFor). Plan mode
// still runs write_file for its own plan under brain/ (the 1.4.12 capture):
// that is not refused, the turn just gives no answer (answer), and the
// prompt's warning keeps it from trying; the prompt goes on stdin
// as one stream-json message, never on the command line (Linux caps one
// argument at 128 KiB, and argv is readable in /proc).
func command() []string {
	return []string{"agy", "--input-format", "stream-json", "--output-format", "stream-json", "--mode", "plan", "-p", ""}
}

func commandWithModel(model string) []string {
	model = strings.TrimSpace(model)
	if model == "" {
		return command()
	}
	base := command()
	out := make([]string, 0, len(base)+2)
	out = append(out, base[:len(base)-2]...)
	out = append(out, "--model", model)
	return append(out, base[len(base)-2:]...)
}

func commandFor(home, model string) []string {
	argv := commandWithModel(model)
	if h := hooksForHome(home); h != nil && h.LookPath != nil {
		if p, ok := resolveBinaryWithHooks(h, argv[0], home); ok {
			argv[0] = p
		}
		return argv
	}
	if p, ok := resolveFallbackBinary(argv[0], home); ok {
		argv[0] = p
	}
	return argv
}

func (o Options) resolveModel() (string, error) {
	if strings.TrimSpace(o.Model) != "" || models.HasUnsafePolicyRune(o.Model) {
		return resolveExplicitDreamModel(o.Home, o.Model)
	}
	cat, ok, err := models.LoadCatalog(o.Home)
	if err != nil {
		return "", fmt.Errorf("load model catalog: %w", err)
	}
	if !ok {
		return resolveModelWithoutCatalog(o.Home)
	}
	pick, err := models.PickFromCatalogForHome(o.Home, cat, "dreamer", "")
	if err != nil {
		return "", fmt.Errorf("resolve dreamer model: %w", err)
	}
	return pick.Model, nil
}

func resolveModelWithoutCatalog(home string) (string, error) {
	pol, hasPol, err := models.LoadPolicy(home)
	if err != nil {
		return "", fmt.Errorf("load models policy: %w", err)
	}
	if hasPol {
		if pin := pol.RolePreferences["dreamer"].Model; strings.TrimSpace(pin) != "" || models.HasUnsafePolicyRune(pin) {
			return validateDreamModel(pol, pin, "policy role_preferences.dreamer.model")
		}
		if pol.RestrictsModels() {
			return "", errors.New("resolve dreamer model: model catalog missing under restrictive models-policy.json; run `fyr models --refresh` or pass an allowed --model")
		}
	}
	return "", nil
}

func validateDreamModel(pol models.Policy, raw, source string) (string, error) {
	resolved := raw
	if !models.HasUnsafePolicyRune(raw) {
		resolved = strings.TrimSpace(raw)
	}
	if dec := pol.EvaluateModel(resolved, models.ModeHeadless); !dec.Allowed {
		return "", fmt.Errorf("%s %q: %w", source, raw, dec.Err())
	}
	if !models.ModelIDRe.MatchString(resolved) {
		return "", fmt.Errorf("%s %q: invalid model ID %q", source, raw, resolved)
	}
	return resolved, nil
}

func resolveExplicitDreamModel(home, model string) (string, error) {
	pol, _, err := models.LoadPolicy(home)
	if err != nil {
		return "", fmt.Errorf("load models policy: %w", err)
	}
	resolved := model
	if !models.HasUnsafePolicyRune(model) {
		resolved = strings.TrimSpace(model)
	}
	if strings.TrimSpace(home) != "" {
		cat, ok, catErr := models.LoadCatalog(home)
		if catErr != nil {
			return "", fmt.Errorf("load model catalog: %w", catErr)
		}
		if ok {
			resolved = models.ResolveCatalogModelID(cat, resolved)
		}
	}
	if dec := pol.EvaluateModel(resolved, models.ModeHeadless); !dec.Allowed {
		return "", fmt.Errorf("dream --model %q: %w", model, dec.Err())
	}
	if !models.ModelIDRe.MatchString(resolved) {
		return "", fmt.Errorf("dream --model %q: invalid model ID %q", model, resolved)
	}
	return resolved, nil
}

// ExitError is a run's exit status: 1 when a project failed, 2 when the run
// failed before its first project.
type ExitError struct {
	Code int
	Msg  string
}

func (e *ExitError) Error() string { return e.Msg }
