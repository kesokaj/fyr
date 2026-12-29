package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/kesokaj/fyr/internal/auto"
	"github.com/kesokaj/fyr/internal/brain"
)

var autoSIMBoolFlags = map[string]bool{
	"json":    true,
	"json-in": true,
}

func flagTokenName(a string) (string, bool) {
	if !strings.HasPrefix(a, "-") || a == "-" || a == "--" {
		return "", false
	}
	t := strings.TrimPrefix(a, "-")
	t = strings.TrimPrefix(t, "-")
	if t == "" || strings.HasPrefix(t, "-") {
		return "", false
	}
	name, _, _ := strings.Cut(t, "=")
	return name, true
}

func isAutoSIMValueFlag(name string) bool {
	return autoFlags["sim"][name] && !autoSIMBoolFlags[name]
}

// hasAutoSIMSubcommand reports whether rest names "sim" as its first
// non-global-flag positional argument.
func hasAutoSIMSubcommand(rest []string) bool {
	for i := 0; i < len(rest); i++ {
		a := rest[i]
		if a == "--" {
			return false
		}
		if name, ok := flagTokenName(a); ok {
			if isGlobalFlag(name) {
				if !strings.Contains(a, "=") && i+1 < len(rest) {
					i++
				}
				continue
			}
			return false
		}
		return a == "sim"
	}
	return false
}

// splitAutoSIMGlobals pulls global flags (--home, --repo, --dir, -C) from
// anywhere in rest while honoring sim value flags and `--`.
func splitAutoSIMGlobals(rest []string) (globals, simArgs []string) {
	for i := 0; i < len(rest); i++ {
		a := rest[i]
		if a == "--" {
			simArgs = append(simArgs, rest[i:]...)
			break
		}
		if name, ok := flagTokenName(a); ok {
			if isGlobalFlag(name) {
				globals = append(globals, a)
				if !strings.Contains(a, "=") && i+1 < len(rest) {
					globals = append(globals, rest[i+1])
					i++
				}
				continue
			}
			simArgs = append(simArgs, a)
			if isAutoSIMValueFlag(name) && !strings.Contains(a, "=") && i+1 < len(rest) {
				simArgs = append(simArgs, rest[i+1])
				i++
			}
			continue
		}
		simArgs = append(simArgs, a)
	}
	return globals, simArgs
}

func hasAutoSIMHelp(simArgs []string) bool {
	for i := 1; i < len(simArgs); i++ {
		a := simArgs[i]
		if a == "--" {
			return false
		}
		if name, ok := flagTokenName(a); ok {
			if name == "h" || name == "help" {
				return true
			}
			if isAutoSIMValueFlag(name) && !strings.Contains(a, "=") && i+1 < len(simArgs) {
				i++
			}
		}
	}
	return false
}

// parseAutoSIMArgs parses global flags for `fyr auto sim ...`, answers `-h`
// before the real-home guard, and leaves the sim arguments in c.args.
func (c *runtimeCtx) parseAutoSIMArgs(rest []string) (bool, error) {
	globals, simArgs := splitAutoSIMGlobals(rest)
	gfs := flag.NewFlagSet("auto", flag.ContinueOnError)
	gfs.SetOutput(c.out)
	gfs.Usage = func() {}
	registerGlobalFlags(gfs, c)
	if err := gfs.Parse(globals); err != nil {
		return true, usageErr(c.out, "auto", "")
	}
	if hasAutoSIMHelp(simArgs) {
		fmt.Fprint(c.out, autoSIMHelp())
		return true, nil
	}
	c.args = simArgs
	return false, nil
}

func newSIMFlagSet(name string, c *runtimeCtx) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(c.out)
	fs.Usage = func() {}
	return fs
}

func parseSIMFlagSet(fs *flag.FlagSet, rest []string, c *runtimeCtx) (bool, error) {
	if err := fs.Parse(reorder(fs, rest)); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(c.out, autoSIMHelp())
			return true, nil
		}
		return true, autoSIMUsageErr(c.out, "")
	}
	return false, nil
}

func runAutoSIM(c *runtimeCtx, args []string) error {
	if len(args) == 0 {
		return autoSIMUsageErr(c.out, "")
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "status":
		return runAutoSIMStatus(c, rest)
	case "list":
		return runAutoSIMList(c, rest)
	case "show":
		return runAutoSIMShow(c, rest)
	case "record":
		return runAutoSIMRecord(c, rest)
	case "merge":
		return runAutoSIMMerge(c, rest)
	default:
		return autoSIMUsageErr(c.out, fmt.Sprintf("fyr auto sim: unknown subcommand %q (status, list, show, record, merge)", sub))
	}
}

func runAutoSIMStatus(c *runtimeCtx, rest []string) error {
	fs := newSIMFlagSet("auto sim status", c)
	var asJSON bool
	fs.BoolVar(&asJSON, "json", false, "print SIM status as JSON")
	if stop, err := parseSIMFlagSet(fs, rest, c); stop {
		return err
	}
	if fs.NArg() > 0 {
		return autoSIMUsageErr(c.out, fmt.Sprintf("fyr auto sim status takes no arguments: %q", fs.Args()))
	}
	sum, err := brain.GetSIMStatus(c.home)
	if err != nil {
		return autoSIMErr(c, err)
	}
	return renderAutoSIMStatus(c.out, sum, asJSON)
}

func runAutoSIMList(c *runtimeCtx, rest []string) error {
	fs := newSIMFlagSet("auto sim list", c)
	var sig, pathPrefix, status string
	var limit int
	var asJSON bool
	fs.StringVar(&sig, "signal", "", "filter by diagnostic signal `ID`")
	fs.StringVar(&pathPrefix, "path", "", "filter by target path `PREFIX`")
	fs.StringVar(&status, "status", "active", "filter by status (active, resolved, merged, obsolete, all)")
	fs.IntVar(&limit, "limit", 20, "maximum problems to list `N`")
	fs.BoolVar(&asJSON, "json", false, "print problems as JSON")
	if stop, err := parseSIMFlagSet(fs, rest, c); stop {
		return err
	}
	if fs.NArg() > 0 {
		return autoSIMUsageErr(c.out, fmt.Sprintf("fyr auto sim list takes no arguments: %q", fs.Args()))
	}
	if limit < 1 {
		return autoSIMUsageErr(c.out, "fyr auto sim list: --limit must be >= 1")
	}
	if !validSIMListStatus(status) {
		return autoSIMUsageErr(c.out, fmt.Sprintf("fyr auto sim list: invalid --status %q (active, resolved, merged, obsolete, all)", status))
	}
	items, err := brain.ListSIMProblems(c.home, brain.SIMListFilter{
		SignalID: sig, PathPrefix: pathPrefix, Status: status, Limit: limit,
	})
	if err != nil {
		return autoSIMErr(c, err)
	}
	return renderAutoSIMList(c.out, items, asJSON)
}

func runAutoSIMShow(c *runtimeCtx, rest []string) error {
	fs := newSIMFlagSet("auto sim show", c)
	var asJSON bool
	fs.BoolVar(&asJSON, "json", false, "print problem detail as JSON")
	if stop, err := parseSIMFlagSet(fs, rest, c); stop {
		return err
	}
	if fs.NArg() != 1 || strings.TrimSpace(fs.Arg(0)) == "" {
		return autoSIMUsageErr(c.out, "fyr auto sim show requires <SIM-ID>")
	}
	detail, err := brain.GetSIMProblem(c.home, fs.Arg(0))
	if err != nil {
		return autoSIMErr(c, err)
	}
	return renderAutoSIMShow(c.out, detail, asJSON)
}

func runAutoSIMRecord(c *runtimeCtx, rest []string) error {
	in, asJSON, stop, err := parseAutoSIMRecordFlags(c, rest)
	if stop || err != nil {
		return err
	}
	res, err := brain.RecordSIMAttempt(c.home, in)
	if err != nil {
		return autoSIMErr(c, err)
	}
	if asJSON {
		return writePrettyJSON(c.out, res)
	}
	fmt.Fprintf(c.out, "%s attempt #%d\n", res.ProblemID, res.AttemptID)
	return nil
}

func parseAutoSIMRecordFlags(c *runtimeCtx, rest []string) (brain.SIMRecordInput, bool, bool, error) {
	fs := newSIMFlagSet("auto sim record", c)
	var jsonIn, asJSON bool
	fs.BoolVar(&jsonIn, "json-in", false, "read attempt JSON payload from stdin (required)")
	fs.BoolVar(&asJSON, "json", false, "print recorded attempt as JSON")
	if stop, err := parseSIMFlagSet(fs, rest, c); stop {
		return brain.SIMRecordInput{}, false, true, err
	}
	if fs.NArg() > 0 {
		return brain.SIMRecordInput{}, false, true, autoSIMUsageErr(c.out, fmt.Sprintf("fyr auto sim record takes no arguments: %q", fs.Args()))
	}
	if !jsonIn {
		return brain.SIMRecordInput{}, false, true, autoSIMUsageErr(c.out, "fyr auto sim record requires --json-in")
	}
	doc, err := decodeAutoSIMRecordJSON(cliStdin(c.home))
	if err != nil {
		return brain.SIMRecordInput{}, false, true, autoSIMUsageErr(c.out, "fyr auto sim record: "+err.Error())
	}
	in := buildSIMRecordInput(doc)
	in.Now = time.Now().UTC()
	return in, asJSON, false, nil
}

func runAutoSIMMerge(c *runtimeCtx, rest []string) error {
	fs := newSIMFlagSet("auto sim merge", c)
	var prov string
	var asJSON bool
	fs.StringVar(&prov, "provenance", "operator", "merge provenance (operator or derived)")
	fs.BoolVar(&asJSON, "json", false, "print merge result as JSON")
	if stop, err := parseSIMFlagSet(fs, rest, c); stop {
		return err
	}
	if fs.NArg() != 2 {
		return autoSIMUsageErr(c.out, "fyr auto sim merge requires <OLD-ID> <TARGET-ID>")
	}
	if prov != "operator" && prov != "derived" {
		return autoSIMUsageErr(c.out, fmt.Sprintf("fyr auto sim merge: invalid --provenance %q (operator, derived)", prov))
	}
	res, err := brain.MergeSIMProblem(c.home, fs.Arg(0), fs.Arg(1), prov, time.Now().UTC())
	if err != nil {
		return autoSIMErr(c, err)
	}
	if asJSON {
		return writePrettyJSON(c.out, res)
	}
	fmt.Fprintf(c.out, "%s -> %s\n", res.OldID, res.TargetID)
	return nil
}

// autoEnv is the machine a run reads; a test replaces it, and nil is the real
// one.
var autoEnv auto.Env

// autoTestOverride holds per-home test seams stored in autoTestHomes
// (keyed by cliHomeKey(home)) so parallel auto tests stay isolated without
// mutating package globals.
type autoTestOverride struct {
	env auto.Env
}

var autoTestHomes sync.Map // cliHomeKey(home) -> autoTestOverride

func autoEnvFor(home string) auto.Env {
	if key := cliHomeKey(home); key != "" {
		if v, ok := autoTestHomes.Load(key); ok {
			if ov := v.(autoTestOverride); ov.env != nil {
				return ov.env
			}
		}
	}
	return autoEnv
}

func autoUserHomeDir(home string) (string, error) {
	if ov, ok := cliTestOverrideFor(home); ok && ov.env != nil {
		if v, set := ov.env["HOME"]; set {
			if v == "" {
				return "", errors.New("$HOME is not defined")
			}
			return v, nil
		}
	}
	return os.UserHomeDir()
}

func autoExplicitRepo(repoFlag, home string) string {
	if repoFlag != "" {
		return repoFlag
	}
	return cliEnv(home, "FYR_REPO")
}
