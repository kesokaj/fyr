package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/kesokaj/fyr/internal/gc"
	"github.com/kesokaj/fyr/internal/harness"
	"github.com/kesokaj/fyr/internal/search"
	"github.com/kesokaj/fyr/internal/trail"
)

type gcStringSlice []string

func (s *gcStringSlice) String() string     { return strings.Join(*s, ",") }
func (s *gcStringSlice) Set(v string) error { *s = append(*s, v); return nil }

type gcOpts struct {
	scope, maxAge, hookInterval, grace string
	ttl, producer, mode                string
	evalHomes, stripPaths              gcStringSlice
	keepEvalRuns, lines                int
	dryRun, vacuum, force, fromHook    bool
	all, jsonOut                       bool
}

func gcOptsOf(c *runtimeCtx) *gcOpts {
	if o, ok := c.opts.(*gcOpts); ok {
		return o
	}
	o := &gcOpts{}
	c.opts = o
	return o
}

func gcVerb() verb {
	return verb{flags: registerGCFlags, writesState: gcWritesState, positional: true, run: runGC}
}

func gcWritesState(c *runtimeCtx) bool {
	if gcOptsOf(c).dryRun {
		return false
	}
	sub := "run"
	if c.fs.NArg() > 0 {
		sub = c.fs.Arg(0)
	}
	return sub == "run" || sub == "on" || sub == "off" || sub == "adopt"
}

func registerGCFlags(c *runtimeCtx) {
	o := &gcOpts{}
	c.opts = o
	c.fs.BoolVar(&o.dryRun, "dry-run", false, "run, on, off, adopt: preview changes and change nothing")
	c.fs.BoolVar(&o.jsonOut, "json", false, "print the result as JSON")
	c.fs.StringVar(&o.scope, "scope", "", "run, adopt: comma-separated `LIST` (project,eval,db,tmp; adopt omits db)")
	c.fs.Var(&o.evalHomes, "eval-home", "run, status, adopt: extra eval home `DIR` (repeatable)")
	c.fs.BoolVar(&o.vacuum, "vacuum", false, "run: run full SQLite VACUUM on search.db instead of incremental_vacuum")
	c.fs.BoolVar(&o.force, "force", false, "run: bypass grace_window on manual sweeps (cannot combine with --from-hook)")
	c.fs.BoolVar(&o.fromHook, "from-hook", false, "run: enforce hook_interval throttle, kill switches, and skip tmp scope")
	c.fs.IntVar(&o.keepEvalRuns, "keep-eval-runs", gc.DefaultKeepEvalRuns, "run, on: surviving eval runs to keep per project, `N`, 0 to 50 (default 3)")
	c.fs.StringVar(&o.maxAge, "max-age", "", "run: cap entry TTL to `D` for this sweep (such as 24h, 7d, 0)")
	c.fs.StringVar(&o.hookInterval, "hook-interval", "", "on: minimum interval between hook sweeps, `D`, 15m to 7d (default 24h)")
	c.fs.StringVar(&o.grace, "grace", "", "on: mtime grace window before deletion, `D`, 1m to 24h (default 15m)")
	c.fs.StringVar(&o.ttl, "ttl", "", "mark: time-to-live `D` (such as 24h, 7d, 0; default 7d)")
	c.fs.StringVar(&o.producer, "producer", "", "mark: producer label `NAME` (default manual)")
	c.fs.StringVar(&o.mode, "mode", "", "mark: directory marker mode `MODE` (dir, children, strip; default dir)")
	c.fs.Var(&o.stripPaths, "strip-path", "mark: relative subpath `SUB` to strip (repeatable; requires --mode strip)")
	c.fs.IntVar(&o.lines, "lines", 0, "log: print the last `N` lines of gc.log (default 50)")
	c.fs.BoolVar(&o.all, "all", false, "log: print every line of gc.log")
}

var gcFlags = map[string]map[string]bool{
	"run":    {"dry-run": true, "json": true, "scope": true, "eval-home": true, "vacuum": true, "force": true, "from-hook": true, "keep-eval-runs": true, "max-age": true},
	"status": {"eval-home": true, "json": true},
	"on":     {"hook-interval": true, "grace": true, "keep-eval-runs": true, "dry-run": true, "json": true},
	"off":    {"dry-run": true, "json": true},
	"mark":   {"ttl": true, "producer": true, "mode": true, "strip-path": true, "json": true},
	"keep":   {"json": true},
	"adopt":  {"dry-run": true, "scope": true, "eval-home": true, "json": true},
	"log":    {"lines": true, "all": true, "json": true},
}

func runGC(c *runtimeCtx) error {
	o := gcOptsOf(c)
	sub, rest, given, err := cliGCParseSub(c)
	if err != nil {
		return err
	}
	handlers := map[string]func() error{
		"run":    func() error { return cliGCRun(c, o, given) },
		"status": func() error { return cliGCStatus(c, o) },
		"on":     func() error { return cliGCOnOff(c, o, given, true) },
		"off":    func() error { return cliGCOnOff(c, o, given, false) },
		"mark":   func() error { return cliGCMark(c, o, rest, given) },
		"keep":   func() error { return cliGCKeep(c, o, rest) },
		"adopt":  func() error { return cliGCAdopt(c, o) },
		"log":    func() error { return cliGCLog(c, o, given) },
	}
	return handlers[sub]()
}

func cliGCSanitizeLines(s string) string {
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = search.Printable(strings.ReplaceAll(l, "\r", ""))
	}
	return strings.Join(lines, "\n")
}

func cliGCOutput(c *runtimeCtx, jsonOut bool, text string, payload any) error {
	if !jsonOut {
		fmt.Fprintln(c.out, cliGCSanitizeLines(text))
		return nil
	}
	return writeVerbJSON(c.out, payload)
}

func cliGCFail(c *runtimeCtx, o *gcOpts, sub string, err error) error {
	msg := search.Printable("gc " + sub + ": " + err.Error())
	if !o.jsonOut {
		fmt.Fprintln(c.out, msg)
		return exitCode(1)
	}
	if jerr := writeVerbJSON(c.out, map[string]any{"ok": false, "subcommand": sub, "dry_run": o.dryRun, "error": search.Printable(err.Error()), "output": msg}); jerr != nil {
		return jerr
	}
	return exitCode(1)
}

func cliGCParseSub(c *runtimeCtx) (string, []string, map[string]bool, error) {
	args := c.fs.Args()
	sub, rest := "run", args
	if len(args) > 0 {
		if _, ok := gcFlags[args[0]]; !ok {
			return "", nil, nil, usageErr(c.out, "gc", fmt.Sprintf("fyr gc: unknown subcommand %q", args[0]))
		}
		sub, rest = args[0], args[1:]
	}
	if (sub == "mark" || sub == "keep") && len(rest) == 0 {
		return "", nil, nil, usageErr(c.out, "gc", fmt.Sprintf("fyr gc %s requires at least one path", sub))
	}
	if sub != "mark" && sub != "keep" && len(rest) > 0 {
		return "", nil, nil, usageErr(c.out, "gc", fmt.Sprintf("fyr gc %s takes no arguments: %q", sub, rest))
	}
	own, given, stray := gcFlags[sub], map[string]bool{}, ""
	c.fs.Visit(func(f *flag.Flag) {
		given[f.Name] = true
		if !isGlobalFlag(f.Name) && !own[f.Name] && stray == "" {
			stray = f.Name
		}
	})
	if stray != "" {
		return "", nil, nil, usageErr(c.out, "gc", fmt.Sprintf("fyr gc %s takes no --%s", sub, stray))
	}
	return sub, rest, given, nil
}

func cliGCResolveRepoRoot(c *runtimeCtx) (string, string, error) {
	wd, err := c.projectDir()
	if err != nil {
		return "", "", err
	}
	if c.dirFlag != "" {
		if fi, serr := os.Stat(wd); serr != nil {
			return "", "", serr
		} else if !fi.IsDir() {
			return "", "", fmt.Errorf("project directory %q is not a directory", wd)
		}
	}
	if top := trail.Toplevel(wd); top != "" {
		return wd, top, nil
	}
	if c.dirFlag != "" || func() bool { _, e := os.Lstat(filepath.Join(wd, ".agents", "scratch")); return e == nil }() {
		return wd, wd, nil
	}
	return wd, "", nil
}

func cliGCValidateScopeEntry(sub, scope string, fromHook bool) string {
	switch scope {
	case gc.ScopeProject, gc.ScopeEval:
		return ""
	case gc.ScopeDB:
		if sub == "adopt" {
			return "fyr gc adopt: --scope db is not supported"
		}
		return ""
	case gc.ScopeTmp:
		if fromHook {
			return "fyr gc run: --scope tmp cannot be combined with --from-hook"
		}
		return ""
	default:
		return fmt.Sprintf("fyr gc %s: unknown scope %q", sub, scope)
	}
}

func cliGCParseScopeList(c *runtimeCtx, raw, sub string, fromHook bool) ([]string, error) {
	if raw == "" {
		return nil, nil
	}
	var scopes []string
	for _, p := range strings.Split(raw, ",") {
		trimmed := strings.TrimSpace(p)
		if trimmed == "" {
			return nil, usageErr(c.out, "gc", "fyr gc "+sub+": --scope contains an empty entry")
		}
		if reason := cliGCValidateScopeEntry(sub, trimmed, fromHook); reason != "" {
			return nil, usageErr(c.out, "gc", reason)
		}
		scopes = append(scopes, trimmed)
	}
	return scopes, nil
}

func cliGCExpandEvalHomes(c *runtimeCtx, raw []string, sub string) ([]string, error) {
	evalHomes := make([]string, 0, len(raw))
	for _, item := range raw {
		trimmed := strings.TrimSpace(item)
		if trimmed == "" {
			return nil, usageErr(c.out, "gc", "fyr gc "+sub+": --eval-home requires a path")
		}
		expanded, err := expandHomeFlag(trimmed)
		if err != nil {
			return nil, usageErr(c.out, "gc", "fyr gc "+sub+": "+err.Error())
		}
		evalHomes = append(evalHomes, expanded)
	}
	return evalHomes, nil
}

func cliGCResolveScopeArgs(c *runtimeCtx, o *gcOpts, sub string) (string, []string, []string, error) {
	scopes, err := cliGCParseScopeList(c, o.scope, sub, o.fromHook)
	if err != nil {
		return "", nil, nil, err
	}
	evalHomes, err := cliGCExpandEvalHomes(c, o.evalHomes, sub)
	if err != nil {
		return "", nil, nil, err
	}
	wd, repoRoot, err := cliGCResolveRepoRoot(c)
	if err != nil {
		return "", nil, nil, err
	}
	for i, expanded := range evalHomes {
		if !filepath.IsAbs(expanded) {
			expanded = filepath.Join(wd, expanded)
		}
		evalHomes[i] = filepath.Clean(expanded)
	}
	return repoRoot, scopes, evalHomes, nil
}

func cliGCScopeArgErr(c *runtimeCtx, o *gcOpts, sub string, failOpen bool, err error) error {
	var ec exitCode
	if errors.As(err, &ec) {
		return err
	}
	return cliGCFinishReport(c, o, sub, gc.Report{}, "", false, failOpen, err)
}

func cliGCRun(c *runtimeCtx, o *gcOpts, given map[string]bool) error {
	if o.fromHook && o.force {
		return usageErr(c.out, "gc", "fyr gc run: --force cannot be combined with --from-hook")
	}
	keepPtr, maxAgePtr, err := cliGCRunOverrides(c, o, given)
	if err != nil {
		return err
	}
	repoRoot, scopes, evalHomes, err := cliGCResolveScopeArgs(c, o, "run")
	if err != nil {
		return cliGCScopeArgErr(c, o, "run", o.fromHook, err)
	}
	if o.fromHook && gcEnvFor(c.home, gc.EnvNoAutoGC) == "1" {
		rep := gc.Report{DryRun: o.dryRun, Skipped: true, SkipReason: gc.EnvNoAutoGC + "=1"}
		return cliGCFinishReport(c, o, "run", rep, gc.FormatReport(rep), true, true, nil)
	}
	ctx := context.Background()
	if o.fromHook {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
	}
	rep, err := gc.Run(ctx, gc.Options{
		Home: c.home, RepoRoot: repoRoot, Scopes: scopes, EvalHomes: evalHomes,
		DryRun: o.dryRun, Force: o.force, FromHook: o.fromHook, Vacuum: o.vacuum,
		KeepEvalRuns: keepPtr, MaxAge: maxAgePtr, ActiveConvID: strings.TrimSpace(gcEnvFor(c.home, convEnvConvID)),
		Now: gcNowFor(c.home), CompactDB: cliGCCompactDB, CheckpointWAL: cliGCCheckpointWAL,
	})
	return cliGCFinishReport(c, o, "run", rep, gc.FormatReport(rep), len(rep.Errors) == 0, o.fromHook, err)
}

func cliGCRunOverrides(c *runtimeCtx, o *gcOpts, given map[string]bool) (*int, *time.Duration, error) {
	var keepPtr *int
	var maxAgePtr *time.Duration
	if given["keep-eval-runs"] {
		if err := gc.ValidKeepEvalRuns(o.keepEvalRuns); err != nil {
			return nil, nil, usageErr(c.out, "gc", "fyr gc run: "+err.Error())
		}
		v := o.keepEvalRuns
		keepPtr = &v
	}
	if given["max-age"] {
		d, err := gc.ParseSpan(o.maxAge)
		if err != nil {
			return nil, nil, usageErr(c.out, "gc", "fyr gc run: invalid --max-age: "+err.Error())
		}
		maxAgePtr = &d
	}
	return keepPtr, maxAgePtr, nil
}

func cliGCFinishReport(c *runtimeCtx, o *gcOpts, sub string, rep any, msg string, ok, failOpen bool, err error) error {
	if errors.Is(err, gc.ErrUsage) {
		return usageErr(c.out, "gc", err.Error())
	}
	if errors.Is(err, gc.ErrLockHeld) {
		skip := fmt.Sprintf("gc %s: skipped (lock held)", sub)
		return cliGCOutput(c, o.jsonOut, skip, map[string]any{"ok": true, "subcommand": sub, "dry_run": o.dryRun, "skipped": true, "output": skip})
	}
	if err != nil {
		if failOpen {
			if o.jsonOut {
				return writeVerbJSON(c.out, map[string]any{"ok": true, "subcommand": sub, "dry_run": o.dryRun, "skipped": true, "error": search.Printable(err.Error()), "output": ""})
			}
			return nil
		}
		return cliGCFail(c, o, sub, err)
	}
	if jerr := cliGCOutput(c, o.jsonOut, msg, map[string]any{"ok": ok, "subcommand": sub, "dry_run": o.dryRun, "report": rep, "output": msg}); jerr != nil {
		return jerr
	}
	if !ok && !failOpen {
		return exitCode(1)
	}
	return nil
}

func cliGCStatus(c *runtimeCtx, o *gcOpts) error {
	repoRoot, _, evalHomes, err := cliGCResolveScopeArgs(c, o, "status")
	if err != nil {
		return cliGCScopeArgErr(c, o, "status", false, err)
	}
	rep := gc.Status(c.home, repoRoot, evalHomes, gcNowFor(c.home)())
	if jerr := cliGCOutput(c, o.jsonOut, gc.FormatStatus(rep), rep); jerr != nil {
		return jerr
	}
	if rep.ConfigErr != "" || rep.StateErr != "" {
		return exitCode(1)
	}
	return nil
}

func cliGCOnOff(c *runtimeCtx, o *gcOpts, given map[string]bool, enable bool) error {
	cfg, found, err := gc.LoadConfig(c.home)
	if err != nil || !found {
		cfg = gc.DefaultConfig()
	}
	cfg.Enabled = enable
	sub, msg := "off", "gc: off (config saved)"
	if enable {
		sub = "on"
		if err := cliGCApplyOnFlags(c, o, given, &cfg); err != nil {
			return err
		}
		msg = fmt.Sprintf("gc: on (hook_interval=%s grace_window=%s keep_eval_runs=%d)",
			cfg.HookInterval, cfg.GraceWindow, cfg.KeepEvalRuns)
	}
	if o.dryRun {
		if err := gc.CheckConfigWritePath(c.home); err != nil {
			return cliGCFail(c, o, sub, err)
		}
		if !enable {
			msg = "gc: would disable auto-gc"
		}
		msg = "[dry-run] " + msg
	} else if err := gc.SaveConfig(c.home, cfg); err != nil {
		return cliGCFail(c, o, sub, err)
	}
	return cliGCOutput(c, o.jsonOut, msg, map[string]any{"ok": true, "subcommand": sub, "dry_run": o.dryRun, "config": cfg, "output": msg})
}

func cliGCApplyOnFlags(c *runtimeCtx, o *gcOpts, given map[string]bool, cfg *gc.Config) error {
	for _, chk := range []struct {
		set   bool
		err   func() error
		apply func()
	}{
		{given["hook-interval"], func() error { return gc.ValidHookInterval(o.hookInterval) }, func() { cfg.HookInterval = o.hookInterval }},
		{given["grace"], func() error { return gc.ValidGraceWindow(o.grace) }, func() { cfg.GraceWindow = o.grace }},
		{given["keep-eval-runs"], func() error { return gc.ValidKeepEvalRuns(o.keepEvalRuns) }, func() { cfg.KeepEvalRuns = o.keepEvalRuns }},
	} {
		if chk.set {
			if err := chk.err(); err != nil {
				return usageErr(c.out, "gc", "fyr gc on: "+err.Error())
			}
			chk.apply()
		}
	}
	return nil
}

type gcMarkItem struct {
	Path     string `json:"path"`
	Kind     string `json:"kind"`
	Mode     string `json:"mode,omitempty"`
	Producer string `json:"producer"`
	TTL      string `json:"ttl"`
}

type gcMarkTarget struct {
	raw, abs string
	isDir    bool
	err      error
}

func cliGCMark(c *runtimeCtx, o *gcOpts, targets []string, given map[string]bool) error {
	ttl, producer, mode, err := cliGCValidateMarkFlags(c, o)
	if err != nil {
		return err
	}
	wd, repoRoot, err := cliGCResolveRepoRoot(c)
	if err != nil {
		return cliGCFail(c, o, "mark", err)
	}
	if repoRoot == "" {
		repoRoot = wd
	}
	plan, err := cliGCPreflightMarkTargets(c, o, targets, wd, repoRoot, given)
	if err != nil {
		return err
	}
	nowStr, items := gcNowFor(c.home)().UTC().Format(time.RFC3339), make([]gcMarkItem, 0, len(plan))
	var errs, lines []string
	for _, t := range plan {
		item, merr := cliGCExecuteMarkTarget(o, t, repoRoot, ttl, producer, mode, nowStr)
		if merr != nil {
			em := search.Printable(merr.Error())
			errs, lines = append(errs, em), append(lines, "error: "+em)
			continue
		}
		items = append(items, item)
		lines = append(lines, fmt.Sprintf("marked [%s] %s (producer=%s ttl=%s)", item.Kind, search.Printable(item.Path), item.Producer, item.TTL))
	}
	return cliGCFinishList(c, o.jsonOut, "mark", "items", items, errs, lines)
}

func cliGCValidateMarkFlags(c *runtimeCtx, o *gcOpts) (string, string, string, error) {
	ttl, producer, mode := o.ttl, strings.TrimSpace(o.producer), o.mode
	if ttl == "" {
		ttl = gc.TTLDraft
	}
	if producer == "" {
		producer = "manual"
	}
	if mode == "" {
		mode = gc.ModeDir
	}
	switch {
	case func() bool { _, err := gc.ParseSpan(ttl); return err != nil }():
		return "", "", "", usageErr(c.out, "gc", fmt.Sprintf("fyr gc mark: invalid --ttl %q", ttl))
	case search.Printable(producer) != producer:
		return "", "", "", usageErr(c.out, "gc", "fyr gc mark: --producer must not contain control characters")
	case mode != gc.ModeDir && mode != gc.ModeChildren && mode != gc.ModeStrip:
		return "", "", "", usageErr(c.out, "gc", fmt.Sprintf("fyr gc mark: invalid --mode %q (want dir, children, or strip)", mode))
	case mode == gc.ModeStrip && len(o.stripPaths) == 0:
		return "", "", "", usageErr(c.out, "gc", "fyr gc mark: --mode strip requires at least one --strip-path")
	case mode != gc.ModeStrip && len(o.stripPaths) > 0:
		return "", "", "", usageErr(c.out, "gc", "fyr gc mark: --strip-path requires --mode strip")
	}
	for _, sp := range o.stripPaths {
		if err := gc.ValidateStripPath(sp); err != nil {
			return "", "", "", usageErr(c.out, "gc", "fyr gc mark: "+err.Error())
		}
	}
	return ttl, producer, mode, nil
}

func cliGCPreflightMarkTargets(c *runtimeCtx, o *gcOpts, targets []string, wd, repoRoot string, given map[string]bool) ([]gcMarkTarget, error) {
	dirFlags := given["mode"] || len(o.stripPaths) > 0
	plan := make([]gcMarkTarget, 0, len(targets))
	for _, raw := range targets {
		abs := cliGCResolvePath(raw, wd)
		fi, err := os.Lstat(abs)
		switch {
		case err != nil:
			plan = append(plan, gcMarkTarget{raw: raw, abs: abs, err: err})
		case fi.Mode()&os.ModeSymlink != 0:
			plan = append(plan, gcMarkTarget{raw: raw, abs: abs, err: errors.New("refusing symlink")})
		case fi.IsDir():
			plan = append(plan, gcMarkTarget{raw: raw, abs: abs, isDir: true, err: cliGCCheckMarkDirHomes(abs, repoRoot, c.home)})
		case !fi.Mode().IsRegular():
			plan = append(plan, gcMarkTarget{raw: raw, abs: abs, err: errors.New("not a regular file or directory")})
		case dirFlags:
			return nil, usageErr(c.out, "gc", "fyr gc mark: --mode and --strip-path apply to directories only")
		default:
			plan = append(plan, gcMarkTarget{raw: raw, abs: abs})
		}
	}
	return plan, nil
}

func cliGCCheckMarkDirHomes(abs, repoRoot, home string) error {
	if err := gc.CheckMarkDirTarget(abs, repoRoot, home); err != nil {
		return err
	}
	for _, rh := range realHomesFor(home) {
		if rh == "" || trail.SameDir(rh, home) {
			continue
		}
		if err := gc.CheckMarkDirTarget(abs, repoRoot, rh); err != nil {
			return err
		}
	}
	return nil
}

func cliGCExecuteMarkTarget(o *gcOpts, t gcMarkTarget, repoRoot, ttl, producer, mode, nowStr string) (gcMarkItem, error) {
	if t.err != nil {
		return gcMarkItem{}, fmt.Errorf("%s: %w", t.raw, t.err)
	}
	if t.isDir {
		m := gc.DirMarker{Version: gc.MarkerVersion, Mode: mode, Producer: producer, CreatedAt: nowStr, TTL: ttl, StripPaths: append([]string(nil), o.stripPaths...)}
		if err := gc.WriteDirMarker(t.abs, m); err != nil {
			return gcMarkItem{}, fmt.Errorf("%s: %w", t.raw, err)
		}
		return gcMarkItem{Path: t.abs, Kind: "dir", Mode: mode, Producer: producer, TTL: ttl}, nil
	}
	if err := gc.MarkFile(repoRoot, t.abs, gc.ManifestEntry{Producer: producer, CreatedAt: nowStr, TTL: ttl}); err != nil {
		return gcMarkItem{}, fmt.Errorf("%s: %w", t.raw, err)
	}
	return gcMarkItem{Path: t.abs, Kind: "file", Producer: producer, TTL: ttl}, nil
}

func cliGCResolvePath(raw, wd string) string {
	if filepath.IsAbs(raw) {
		return filepath.Clean(raw)
	}
	return filepath.Clean(filepath.Join(wd, raw))
}

func cliGCFinishList(c *runtimeCtx, jsonOut bool, sub, field string, items any, errs, lines []string) error {
	out := cliGCSanitizeLines(strings.Join(lines, "\n"))
	if err := cliGCOutput(c, jsonOut, out, map[string]any{"ok": len(errs) == 0, "subcommand": sub, field: items, "errors": errs, "output": out}); err != nil {
		return err
	}
	if len(errs) > 0 {
		return exitCode(1)
	}
	return nil
}

func cliGCKeep(c *runtimeCtx, o *gcOpts, targets []string) error {
	wd, err := c.projectDir()
	if err != nil {
		return cliGCFail(c, o, "keep", err)
	}
	pinned := make([]string, 0, len(targets))
	var errs, lines []string
	for _, raw := range targets {
		abs := cliGCResolvePath(raw, wd)
		if err := gc.PinPath(abs); err != nil {
			msg := search.Printable(fmt.Sprintf("%s: %v", raw, err))
			errs, lines = append(errs, msg), append(lines, "error: "+msg)
			continue
		}
		pinned, lines = append(pinned, abs), append(lines, "pinned "+search.Printable(abs))
	}
	return cliGCFinishList(c, o.jsonOut, "keep", "pinned", pinned, errs, lines)
}

func cliGCAdopt(c *runtimeCtx, o *gcOpts) error {
	repoRoot, scopes, evalHomes, err := cliGCResolveScopeArgs(c, o, "adopt")
	if err != nil {
		return cliGCScopeArgErr(c, o, "adopt", false, err)
	}
	rep, err := gc.Adopt(context.Background(), gc.AdoptOptions{
		Home: c.home, RepoRoot: repoRoot, Scopes: scopes, EvalHomes: evalHomes,
		DryRun: o.dryRun, ActiveConvID: strings.TrimSpace(gcEnvFor(c.home, convEnvConvID)), Now: gcNowFor(c.home),
	})
	return cliGCFinishReport(c, o, "adopt", rep, gc.FormatAdopt(rep), len(rep.Errors) == 0, false, err)
}

func cliGCLog(c *runtimeCtx, o *gcOpts, given map[string]bool) error {
	if given["lines"] && o.all {
		return usageErr(c.out, "gc", "fyr gc log: --lines and --all exclude each other")
	}
	if given["lines"] && o.lines < 1 {
		return usageErr(c.out, "gc", "fyr gc log: --lines must be >= 1")
	}
	n := o.lines
	if n == 0 && !o.all {
		n = 50
	}
	lines, found, err := gc.ReadLog(c.home, n, o.all)
	if err != nil {
		return cliGCFail(c, o, "log", err)
	}
	clean := make([]string, len(lines))
	for i, l := range lines {
		clean[i] = search.Printable(strings.ReplaceAll(l, "\r", ""))
	}
	out := "no gc log yet"
	if found && len(clean) > 0 {
		out = strings.Join(clean, "\n")
	}
	return cliGCOutput(c, o.jsonOut, out, map[string]any{"ok": true, "path": gc.LogPath(c.home), "found": found, "lines": clean})
}

func cliGCCompactDB(ctx context.Context, path string, fullVacuum bool, now time.Time) (gc.DBCompactReport, error) {
	r, err := search.CompactDB(ctx, path, search.CompactOptions{FullVacuum: fullVacuum, Now: now})
	return gc.DBCompactReport{Path: r.Path, BeforeBytes: r.BeforeBytes, AfterBytes: r.AfterBytes, ReclaimedBytes: r.ReclaimedBytes, MigratedAutoVacuum: r.MigratedAutoVacuum, FullVacuum: r.FullVacuum, Skipped: r.Skipped, SkipReason: r.SkipReason}, err
}

func cliGCCheckpointWAL(ctx context.Context, path string) (gc.DBCompactReport, error) {
	r, err := search.CheckpointWALOnly(ctx, path)
	return gc.DBCompactReport{Path: r.Path, BeforeBytes: r.BeforeBytes, AfterBytes: r.AfterBytes, ReclaimedBytes: r.ReclaimedBytes, Skipped: r.Skipped, SkipReason: r.SkipReason}, err
}

func cliGCDefaultSpawnDetached(home, root string) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	args := []string{"gc", "run", "--from-hook", "--home", home}
	if strings.TrimSpace(root) != "" {
		args = append(args, "--dir", root)
	}
	cmd := exec.Command(self, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Env = append(os.Environ(), harness.ChildEnv+"=1")
	return cmd.Start()
}

func sessionStartGC(ctx context.Context, home, root string, now time.Time) string {
	if (ctx != nil && ctx.Err() != nil) || strings.TrimSpace(home) == "" || gcEnvFor(home, gc.EnvNoAutoGC) == "1" {
		return ""
	}
	if _, ok := gc.ShouldRunFromHook(home, root, now); !ok || gc.AutoLockHeld(home) {
		return ""
	}
	unlock, held, err := gc.AcquireLock(home)
	if err != nil || held {
		return ""
	}
	if err := gc.StampAttempt(home, now); err != nil {
		unlock()
		return ""
	}
	unlock()
	// Fail-open: hook startup must never fail or block the session if detached GC spawn fails.
	_ = gcSpawnDetachedFor(home, root)
	return ""
}
