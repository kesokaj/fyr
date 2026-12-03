package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"strconv"

	"github.com/kesokaj/fyr/internal/brain"
	"github.com/kesokaj/fyr/internal/check"
	"github.com/kesokaj/fyr/internal/search"
)

func checkVerb() verb {
	return verb{flags: registerJSONFlag, run: runCheck}
}

type resumeOpts struct {
	full, jsonOut bool
}

func resumeOptsOf(c *runtimeCtx) *resumeOpts {
	if o, ok := c.opts.(*resumeOpts); ok {
		return o
	}
	o := &resumeOpts{}
	if c.opts == nil {
		c.opts = o
	}
	return o
}

func registerResumeFlags(c *runtimeCtx) {
	o := &resumeOpts{}
	c.opts = o
	c.fs.BoolVar(&o.full, "full", false, "print the full legacy resume without compact caps")
	c.fs.BoolVar(&o.jsonOut, "json", false, "print the result as JSON")
}

// runResume serves `fyr resume` (ADR-508, ADR-543): read-only seven-step
// session resume over the working directory's checkout (compact by default,
// --full for legacy output). Exit 0 ok, 2 on a refusal.
func runResume(c *runtimeCtx) error {
	wd, err := c.projectDir()
	if err != nil {
		return err
	}
	opts := resumeOptsOf(c)
	out, err := brain.ResumeWithOptions(brain.Options{Home: c.home, Dir: wd}, brain.ResumeOptions{Full: opts.full})
	if brain.IsRefusal(err) {
		fmt.Fprintln(c.out, search.Printable("fyr resume: "+err.Error()))
		return exitCode(2)
	}
	if err != nil {
		return err
	}
	if opts.jsonOut {
		return writeVerbJSON(c.out, dirOutputJSON{OK: true, Dir: wd, Output: out})
	}
	fmt.Fprint(c.out, out)
	return nil
}

// runGitCheck serves `fyr git-check`: read-only post-dispatch git status, log
// and tag check over the working directory's checkout. Exit 0 ok, 2 on a
// refusal.
func runGitCheck(c *runtimeCtx) error {
	wd, err := c.projectDir()
	if err != nil {
		return err
	}
	out, err := check.GitCheck(wd)
	if errors.Is(err, check.ErrRefused) {
		fmt.Fprintln(c.out, search.Printable("fyr git-check: "+err.Error()))
		return exitCode(2)
	}
	if err != nil {
		return err
	}
	if jsonOptsOf(c).jsonOut {
		return writeVerbJSON(c.out, dirOutputJSON{OK: true, Dir: wd, Output: out})
	}
	fmt.Fprint(c.out, out)
	return nil
}

// runCheck serves `fyr check` (spec SPEC-fyr-check, ADR-064): read-only over
// the working directory's checkout. Exit 0 clean, 1 with the summary line on
// findings, 1 with no summary and the reason on stderr for a refusal; notes
// never count.
func runCheck(c *runtimeCtx) error {
	wd, err := c.projectDir()
	if err != nil {
		return err
	}
	rep, err := check.Run(wd, vocabulary(), c.home)
	if errors.Is(err, check.ErrRefused) {
		fmt.Fprintln(stderr, search.Printable("check: "+err.Error()))
		return exitCode(1)
	}
	if err != nil {
		return err
	}
	if jsonOptsOf(c).jsonOut {
		if err := writeCheckJSON(c.out, rep); err != nil {
			return err
		}
	} else {
		printCheck(c.out, rep)
	}
	if len(rep.Findings) > 0 {
		return exitCode(1)
	}
	return nil
}

func printCheck(w io.Writer, rep check.Report) {
	for _, f := range rep.Findings {
		where := f.Where
		if f.Line > 0 {
			where += ":" + strconv.Itoa(f.Line)
		}
		fmt.Fprintln(w, search.Printable(where+"  "+f.Rule+"  "+f.Text))
	}
	for _, n := range rep.Notes {
		fmt.Fprintln(w, search.Printable("note: "+n))
	}
	d, s, r, t := check.Counts(rep.Findings)
	fmt.Fprintln(w, search.Printable(fmt.Sprintf("check: %d findings (docs %d, specs %d, requirements %d, traces %d); fyr %s", len(rep.Findings), d, s, r, t, buildVersion())))
}

// metricsFlags lists the non-global flags accepted by each metrics subverb,
// matching the metricsFlagsOutside guards in verb_metrics*.go.
var metricsFlags = map[string]map[string]bool{
	"ingest": {"source": true, "label": true, "outcome": true},
	"show": {
		"since": true, "since-tag": true, "until": true, "project": true,
		"label": true, "all-labels": true, "context-target": true,
		"include-sandboxes": true, "json": true,
	},
	"report": {
		"since": true, "since-tag": true, "until": true, "project": true,
		"global": true, "md": true, "json": true, "daily-digest": true,
		"web": true, "listen": true, "include-sandboxes": true, "label": true,
		"all-labels": true, "context-target": true, "out": true, "no-ingest": true,
	},
	"evals":      {"since": true, "until": true, "harness": true, "json": true},
	"trajectory": {"project": true, "limit": true, "json": true},
	"export":     {},
	"record-run": {"json-in": true, "json": true},
}

// memoryFlags lists the non-global flags accepted by each memory subverb,
// matching the subverb guards in verb_search_memory.go.
var memoryFlags = map[string]map[string]bool{
	"add":  {"type": true, "name": true, "description": true, "body-file": true, "global": true, "json-in": true, "provenance": true},
	"show": {"global": true, "include-low": true, "json": true, "limit": true},
}

// vocabulary is the running binary's verbs, subverbs and flags, read from
// the same FlagSets run parses (plan fyr-check D14): record, state, auto,
// metrics and memory subverbs take their per-subverb flag maps.
// Every verb and subverb also takes the four global flags (--home, --repo,
// --dir, -C) and --help, which the flag package answers.
func vocabulary() check.Vocabulary {
	v := check.Vocabulary{"help": {Flags: map[string]bool{"home": true, "repo": true, "dir": true, "C": true, "help": true}}}
	for name, vb := range allVerbs() {
		c := newCtx(name, vb, io.Discard)
		flags := map[string]bool{"help": true}
		c.fs.VisitAll(func(f *flag.Flag) { flags[f.Name] = true })
		spec := check.VerbSpec{Flags: flags}
		switch name {
		case "record":
			spec.Subverbs = subverbFlagMap(recordFlags)
		case "state":
			spec.Subverbs = subverbFlagMap(stateFlags)
		case "auto":
			spec.Subverbs = map[string]map[string]bool{}
			for _, sub := range autoSubverbs {
				own := map[string]bool{"home": true, "repo": true, "dir": true, "C": true, "help": true}
				for f := range autoFlags[sub] {
					own[f] = true
				}
				spec.Subverbs[sub] = own
			}
		case "metrics":
			spec.Subverbs = subverbFlagMap(metricsFlags)
		case "memory":
			spec.Subverbs = subverbFlagMap(memoryFlags)
		case "conversations":
			spec.Subverbs = subverbFlagMap(conversationsFlags)
		case "checkpoint":
			spec.Subverbs = subverbFlagMap(checkpointFlags)
		}
		v[name] = spec
	}
	return v
}

func subverbFlagMap(src map[string]map[string]bool) map[string]map[string]bool {
	out := map[string]map[string]bool{}
	for sub, takes := range src {
		own := map[string]bool{"home": true, "repo": true, "dir": true, "C": true, "help": true}
		for f := range takes {
			own[f] = true
		}
		out[sub] = own
	}
	return out
}
