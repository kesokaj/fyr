package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/kesokaj/fyr/internal/conversations"
	"github.com/kesokaj/fyr/internal/gate"
	"github.com/kesokaj/fyr/internal/search"
	"github.com/kesokaj/fyr/internal/trail"
)

const cliContMaxStdinBytes = 1 << 20

type continueTagSlice []string

func (s *continueTagSlice) String() string { return strings.Join(*s, ",") }
func (s *continueTagSlice) Set(v string) error {
	*s = append(*s, v)
	return nil
}

type continueOpts struct {
	global, project                bool
	preCompact, noPreCompact       bool
	phaseBoundary, noPhaseBoundary bool
	archiveParent, noArchiveParent bool
	maxHops                        int
	modelPolicy, model, role       string
	handoff, promptFile, title     string
	environmentID                  string
	tags                           continueTagSlice
	allowDirty, dryRun, jsonOut    bool
}

func continueOptsOf(c *runtimeCtx) *continueOpts {
	if o, ok := c.opts.(*continueOpts); ok {
		return o
	}
	o := &continueOpts{}
	c.opts = o
	return o
}

func continueVerb() verb {
	return verb{
		flags:       registerContinueFlags,
		writesState: continueWritesState,
		positional:  true,
		run:         runContinue,
	}
}

func continueWritesState(c *runtimeCtx) bool {
	sub := c.fs.Arg(0)
	return !continueOptsOf(c).dryRun && (sub == "on" || sub == "off" || sub == "spawn")
}

func registerContinueFlags(c *runtimeCtx) {
	o := &continueOpts{}
	c.opts = o
	c.fs.BoolVar(&o.global, "global", false, "on, off: apply to global config instead of this project")
	c.fs.BoolVar(&o.project, "project", false, "on, off: apply only to this project checkout")
	c.fs.IntVar(&o.maxHops, "max-hops", 0, "on: maximum continuation chain hops `N`, 1 to 20 (default 6)")
	c.fs.BoolVar(&o.preCompact, "pre-compact", false, "on: enable pre-compact and context-knee continuation cues")
	c.fs.BoolVar(&o.noPreCompact, "no-pre-compact", false, "on: disable pre-compact and context-knee continuation cues")
	c.fs.BoolVar(&o.phaseBoundary, "phase-boundary", false, "on: enable phase-boundary continuation")
	c.fs.BoolVar(&o.noPhaseBoundary, "no-phase-boundary", false, "on: disable phase-boundary continuation")
	c.fs.BoolVar(&o.archiveParent, "archive-parent", false, "on, spawn: archive parent conversation after spawn")
	c.fs.BoolVar(&o.noArchiveParent, "no-archive-parent", false, "on: keep parent conversation unarchived after spawn")
	c.fs.StringVar(&o.modelPolicy, "model-policy", "", "on --global: model policy `POLICY` (inherit, pick, explicit)")
	c.fs.StringVar(&o.model, "model", "", "on --global, spawn: explicit model `ID`")
	c.fs.StringVar(&o.role, "role", "", "on --global, spawn: model catalog `ROLE` (default planner)")
	c.fs.StringVar(&o.handoff, "handoff", "", "spawn: stored handoff record `ID` whose Kickoff seeds the next conversation")
	c.fs.StringVar(&o.promptFile, "prompt-file", "", "spawn: read Kickoff prompt from regular `FILE`")
	c.fs.StringVar(&o.title, "title", "", "spawn: override the spawned conversation `TEXT` title")
	c.fs.StringVar(&o.environmentID, "environment-id", "", "spawn: optional Antigravity environment `ID`")
	c.fs.Var(&o.tags, "tag", "spawn: attach conversation `TAG` (repeatable)")
	c.fs.BoolVar(&o.allowDirty, "allow-dirty", false, "spawn: allow dirty working tree with stored handoff or compact ledger")
	c.fs.BoolVar(&o.dryRun, "dry-run", false, "on, off, spawn: preview changes and write or spawn nothing")
	c.fs.BoolVar(&o.jsonOut, "json", false, "print the result as JSON")
}

var continueFlags = map[string]map[string]bool{
	"on": {
		"global": true, "project": true, "max-hops": true,
		"pre-compact": true, "no-pre-compact": true,
		"phase-boundary": true, "no-phase-boundary": true,
		"archive-parent": true, "no-archive-parent": true,
		"model-policy": true, "model": true, "role": true,
		"dry-run": true, "json": true,
	},
	"off":    {"global": true, "project": true, "dry-run": true, "json": true},
	"status": {"json": true},
	"spawn": {
		"handoff": true, "prompt-file": true, "title": true,
		"model": true, "role": true, "environment-id": true,
		"tag": true, "allow-dirty": true, "archive-parent": true,
		"dry-run": true, "json": true,
	},
}

func runContinue(c *runtimeCtx) error {
	co := continueOptsOf(c)
	sub, given, err := cliContParseSub(c, co)
	if err != nil {
		return err
	}
	switch sub {
	case "on":
		return cliContRunOn(c, co, given)
	case "off":
		return cliContRunOff(c, co)
	case "status":
		return cliContRunStatus(c, co)
	case "spawn":
		return cliContRunSpawn(c, co)
	}
	return nil
}

func cliContParseSub(c *runtimeCtx, co *continueOpts) (string, map[string]bool, error) {
	args := c.fs.Args()
	if len(args) != 1 {
		return "", nil, cliContUsageErr(c, co.jsonOut, "")
	}
	sub := args[0]
	own, ok := continueFlags[sub]
	if !ok {
		return "", nil, cliContUsageErr(c, co.jsonOut, fmt.Sprintf("fyr continue: unknown subcommand %q", sub))
	}
	given, stray := map[string]bool{}, ""
	c.fs.Visit(func(f *flag.Flag) {
		given[f.Name] = true
		if !isGlobalFlag(f.Name) && !own[f.Name] && stray == "" {
			stray = f.Name
		}
	})
	if stray != "" {
		return "", nil, cliContUsageErr(c, co.jsonOut, fmt.Sprintf("fyr continue %s takes no --%s", sub, stray))
	}
	return sub, given, nil
}

func cliContUsageErr(c *runtimeCtx, jsonOut bool, msg string) error {
	if !jsonOut {
		return usageErr(c.out, "continue", msg)
	}
	if msg == "" {
		msg = "usage: fyr continue <on|off|status|spawn> [flags]"
	}
	if err := writeVerbJSON(c.out, map[string]any{
		"ok":        false,
		"exit_code": gate.SpawnExitUsage,
		"code":      gate.SpawnCodeUsage,
		"message":   msg,
	}); err != nil {
		return err
	}
	return exitCode(gate.SpawnExitUsage)
}

func cliContProjectDir(c *runtimeCtx) (string, error) {
	wd, err := c.projectDir()
	if err != nil {
		return "", err
	}
	if c.dirFlag != "" {
		fi, serr := os.Stat(wd)
		if serr != nil {
			return "", serr
		}
		if !fi.IsDir() {
			return "", fmt.Errorf("project directory %q is not a directory", wd)
		}
	}
	return wd, nil
}

func cliContProjectRoot(c *runtimeCtx) (string, error) {
	wd, err := cliContProjectDir(c)
	if err != nil {
		return "", err
	}
	if mainRoot, _, rerr := trail.Roots(wd); rerr == nil && mainRoot != "" {
		return mainRoot, nil
	}
	return wd, nil
}

func cliContProjectDirErr(c *runtimeCtx, jsonOut bool, err error) error {
	return cliContAPIError(c, jsonOut, err)
}

func cliContAPIError(c *runtimeCtx, jsonOut bool, err error) error {
	if !jsonOut {
		return err
	}
	if jerr := writeVerbJSON(c.out, map[string]any{
		"ok":        false,
		"exit_code": gate.SpawnExitError,
		"code":      gate.SpawnCodeAPIError,
		"message":   err.Error(),
	}); jerr != nil {
		return jerr
	}
	return exitCode(gate.SpawnExitError)
}

func cliContPrintableLines(s string) string {
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		lines[i] = search.Printable(strings.ReplaceAll(line, "\r", ""))
	}
	return strings.Join(lines, "\n")
}

func cliContBoolPair(pos, neg bool) *bool {
	if pos {
		v := true
		return &v
	}
	if neg {
		v := false
		return &v
	}
	return nil
}

func cliContValidateOnFlags(c *runtimeCtx, co *continueOpts, given map[string]bool) error {
	for _, pair := range []struct {
		both bool
		msg  string
	}{
		{co.global && co.project, "--global and --project are mutually exclusive"},
		{co.preCompact && co.noPreCompact, "--pre-compact and --no-pre-compact are mutually exclusive"},
		{co.phaseBoundary && co.noPhaseBoundary, "--phase-boundary and --no-phase-boundary are mutually exclusive"},
		{co.archiveParent && co.noArchiveParent, "--archive-parent and --no-archive-parent are mutually exclusive"},
	} {
		if pair.both {
			return cliContUsageErr(c, co.jsonOut, "fyr continue on: "+pair.msg)
		}
	}
	if !co.global && (given["model-policy"] || given["model"] || given["role"]) {
		return cliContUsageErr(c, co.jsonOut, "fyr continue on: --model-policy, --model, and --role require --global")
	}
	return cliContValidateOnValues(c, co, given)
}

func cliContValidateOnValues(c *runtimeCtx, co *continueOpts, given map[string]bool) error {
	if given["max-hops"] {
		if err := conversations.ValidContinuationMaxHops(co.maxHops); err != nil {
			return cliContUsageErr(c, co.jsonOut, "fyr continue on: "+err.Error())
		}
	}
	if given["model-policy"] {
		if err := conversations.ValidContinuationModelPolicy(co.modelPolicy); err != nil {
			return cliContUsageErr(c, co.jsonOut, "fyr continue on: "+err.Error())
		}
	}
	return nil
}

func cliContRunOn(c *runtimeCtx, co *continueOpts, given map[string]bool) error {
	if err := cliContValidateOnFlags(c, co, given); err != nil {
		return err
	}
	opts := conversations.ContinuationOnOptions{
		Global:          co.global,
		OnPreCompact:    cliContBoolPair(co.preCompact, co.noPreCompact),
		OnPhaseBoundary: cliContBoolPair(co.phaseBoundary, co.noPhaseBoundary),
		ArchiveParent:   cliContBoolPair(co.archiveParent, co.noArchiveParent),
		ModelPolicy:     co.modelPolicy,
		DefaultModel:    co.model,
		DefaultRole:     co.role,
		DryRun:          true,
	}
	if given["max-hops"] {
		v := co.maxHops
		opts.MaxHops = &v
	}
	if !co.global {
		root, err := cliContProjectRoot(c)
		if err != nil {
			return cliContProjectDirErr(c, co.jsonOut, err)
		}
		opts.ProjectRoot = root
	}
	cfg, msg, err := conversations.ContinuationOn(c.home, opts)
	if err != nil {
		return cliContUsageErr(c, co.jsonOut, "fyr continue on: "+err.Error())
	}
	if !co.dryRun {
		opts.DryRun = false
		cfg, msg, err = conversations.ContinuationOn(c.home, opts)
	}
	return cliContWriteAction(c, "on", co, cfg, msg, err)
}

func cliContRunOff(c *runtimeCtx, co *continueOpts) error {
	if co.global && co.project {
		return cliContUsageErr(c, co.jsonOut, "fyr continue off: --global and --project are mutually exclusive")
	}
	opts := conversations.ContinuationOffOptions{
		Global:  co.global || !co.project,
		Project: co.project,
		DryRun:  co.dryRun,
	}
	if co.project {
		root, err := cliContProjectRoot(c)
		if err != nil {
			return cliContProjectDirErr(c, co.jsonOut, err)
		}
		opts.ProjectRoot = root
	}
	cfg, msg, err := conversations.ContinuationOff(c.home, opts)
	return cliContWriteAction(c, "off", co, cfg, msg, err)
}

func cliContWriteAction(c *runtimeCtx, sub string, co *continueOpts, cfg conversations.ContinuationConfig, msg string, err error) error {
	if err != nil {
		return cliContAPIError(c, co.jsonOut, err)
	}
	if !co.jsonOut {
		fmt.Fprintln(c.out, cliContPrintableLines(msg))
		return nil
	}
	return writeVerbJSON(c.out, map[string]any{
		"ok": true, "exit_code": 0, "code": gate.SpawnCodeOK,
		"subcommand": sub, "dry_run": co.dryRun, "config": cfg, "output": msg,
	})
}

func cliContRunStatus(c *runtimeCtx, co *continueOpts) error {
	root, err := cliContProjectRoot(c)
	if err != nil {
		return cliContProjectDirErr(c, co.jsonOut, err)
	}
	rep, msg, err := conversations.ContinuationStatus(c.home, root)
	if !co.jsonOut {
		fmt.Fprintln(c.out, cliContPrintableLines(msg))
	} else if jerr := writeVerbJSON(c.out, rep); jerr != nil {
		return jerr
	}
	if err != nil {
		return exitCode(gate.SpawnExitError)
	}
	return nil
}

func cliContRunSpawn(c *runtimeCtx, co *continueOpts) error {
	wd, err := cliContProjectDir(c)
	if err != nil {
		return cliContProjectDirErr(c, co.jsonOut, err)
	}
	opts := gate.SpawnOptions{
		Dir:           wd,
		Home:          c.home,
		HandoffID:     co.handoff,
		PromptFile:    co.promptFile,
		Title:         co.title,
		Model:         co.model,
		Role:          co.role,
		EnvironmentID: co.environmentID,
		Tags:          append([]string(nil), co.tags...),
		AllowDirty:    co.allowDirty,
		ArchiveParent: co.archiveParent,
		DryRun:        co.dryRun,
	}
	if strings.TrimSpace(co.handoff) == "" && strings.TrimSpace(co.promptFile) == "" {
		prompt, failExit, failCode, rerr := cliContReadStdin()
		if rerr != nil {
			failRes := gate.SpawnResult{OK: false, ExitCode: failExit, Code: failCode, Message: rerr.Error()}
			return cliContFinishSpawn(c, co, failRes, rerr)
		}
		opts.StdinPrompt = prompt
	}
	res, err := gate.Spawn(context.Background(), opts)
	return cliContFinishSpawn(c, co, res, err)
}

func cliContReadStdin() (string, int, string, error) {
	r, ok := peekCloseStdin(stdin)
	if !ok {
		return "", 0, "", nil
	}
	raw, err := io.ReadAll(io.LimitReader(r, cliContMaxStdinBytes+1))
	if err != nil {
		return "", gate.SpawnExitError, gate.SpawnCodeAPIError, fmt.Errorf("read stdin: %w", err)
	}
	if len(raw) > cliContMaxStdinBytes {
		return "", gate.SpawnExitUsage, gate.SpawnCodeUsage, fmt.Errorf("stdin prompt exceeds %d bytes", cliContMaxStdinBytes)
	}
	return string(raw), 0, "", nil
}

func cliContSpawnExit(res gate.SpawnResult, err error) int {
	if res.ExitCode != 0 {
		return res.ExitCode
	}
	if err != nil {
		return gate.SpawnExitError
	}
	return 0
}

func cliContFinishSpawn(c *runtimeCtx, co *continueOpts, res gate.SpawnResult, err error) error {
	if res.Redacted {
		fmt.Fprintln(stderr, "fyr continue spawn: redacted sensitive pattern(s) before creating conversation")
	}
	if co.jsonOut {
		if jerr := writeVerbJSON(c.out, res); jerr != nil {
			return jerr
		}
		if code := cliContSpawnExit(res, err); code != 0 {
			return exitCode(code)
		}
		return nil
	}
	if err != nil {
		msg := search.Printable(res.Message)
		if res.ExitCode == gate.SpawnExitUsage {
			return usageErr(c.out, "continue", "fyr continue spawn: "+msg)
		}
		fmt.Fprintf(c.out, "fyr continue spawn: %s: %s\n", search.Printable(res.Code), msg)
		return exitCode(cliContSpawnExit(res, err))
	}
	cliContPrintSpawnHuman(c, res)
	return nil
}

func cliContPrintSpawnHuman(c *runtimeCtx, res gate.SpawnResult) {
	if res.DryRun {
		fmt.Fprintf(c.out, "[dry-run] continue spawn: hop %d/%d model=%s (%s) title=%q\n",
			res.Hop, res.MaxHops, search.Printable(res.Model), search.Printable(res.ModelSource), res.Title)
		if res.Redacted {
			fmt.Fprintln(c.out, "note: redacted=true")
		}
		return
	}
	fmt.Fprintf(c.out, "[Next conversation](%s)\n", search.Printable(res.ConversationLink))
	line := fmt.Sprintf("continue: hop %d/%d model=%s (%s)",
		res.Hop, res.MaxHops, search.Printable(res.Model), search.Printable(res.ModelSource))
	if res.Redacted {
		line += " redacted=true"
	}
	if res.ParentArchived {
		line += " parent_archived=true"
	}
	fmt.Fprintln(c.out, line)
	if res.Warning != "" {
		fmt.Fprintln(c.out, "warning:", search.Printable(res.Warning))
	}
}
