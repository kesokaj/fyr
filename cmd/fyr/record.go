package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/kesokaj/fyr/internal/brain"
	"github.com/kesokaj/fyr/internal/gc"
	"github.com/kesokaj/fyr/internal/redact"
	"github.com/kesokaj/fyr/internal/search"
	"github.com/kesokaj/fyr/internal/trail"
)

// recordOpts holds parsed flags for `fyr record`.
type recordOpts struct {
	title, titleFile, bodyFile, out, status, id, project, kind, section, tag, since, summary string
	global, body, rmBodyFile, jsonIn, jsonOut, open, all, dryRun, toc, add                   bool
	limit                                                                                    int
}

func recordOptsOf(c *runtimeCtx) *recordOpts {
	if o, ok := c.opts.(*recordOpts); ok {
		return o
	}
	o := &recordOpts{}
	if c.opts == nil {
		c.opts = o
	}
	return o
}

func recordVerb() verb {
	return verb{
		flags: registerRecordFlags,
		writesState: func(c *runtimeCtx) bool {
			// Every record verb except import --dry-run and read-only log opens
			// brain.db for writes (reads do not auto-load trail.jsonl, ADR-091).
			opts, args := recordOptsOf(c), c.fs.Args()
			return !opts.dryRun && !(len(args) > 0 && args[0] == "log" && !opts.add)
		},
		positional: true,
		run:        runRecord,
	}
}

func registerRecordFlags(c *runtimeCtx) {
	o := &recordOpts{}
	c.opts = o
	c.fs.StringVar(&o.title, "title", "", "add, edit: the record's one-line title, `T`")
	c.fs.StringVar(&o.titleFile, "title-file", "", "add: read the title from `FILE`, one line, instead of --title")
	c.fs.StringVar(&o.bodyFile, "body-file", "", "add, edit: read the body from `FILE` instead of stdin")
	c.fs.BoolVar(&o.rmBodyFile, "rm-body-file", false, "add, edit: remove --body-file after a successful write (regular files inside .agents/scratch/ only)")
	c.fs.StringVar(&o.out, "out", "", "get: write the record's body to `FILE` under .agents/scratch/")
	c.fs.StringVar(&o.status, "status", "", "add, edit: the status `S`; each kind takes its own, and a status it does not take is refused with the kind's list")
	c.fs.StringVar(&o.id, "id", "", "add: the `ID` to use instead of the next one; log --add: required reference ID")
	c.fs.StringVar(&o.project, "project", "", "add, list with --global: the project `ROOT` a global record is about")
	c.fs.BoolVar(&o.global, "global", false, "the global scope instead of this project's")
	c.fs.BoolVar(&o.body, "body", false, "edit: read the new body on stdin")
	c.fs.BoolVar(&o.jsonIn, "json-in", false, "add, edit: read JSON payload from stdin")
	c.fs.BoolVar(&o.jsonOut, "json", false, "get, list, log, sync-todo: print output as JSON")
	c.fs.StringVar(&o.kind, "kind", "", "list: only records of kind `K`")
	c.fs.IntVar(&o.limit, "limit", 0, "list, log: print at most `N` items")
	c.fs.BoolVar(&o.open, "open", false, "list: only open records (open plans and bugs, current specs, deploy docs and guides, queued proposals)")
	c.fs.BoolVar(&o.all, "all", false, "list: every scope, each line ending in its scope")
	c.fs.BoolVar(&o.dryRun, "dry-run", false, "print what would change, change nothing")
	c.fs.BoolVar(&o.toc, "toc", false, "get: print Markdown heading line ranges and byte sizes")
	c.fs.StringVar(&o.section, "section", "", "get: print only section(s) matching Markdown `HEADING`")
	c.fs.BoolVar(&o.add, "add", false, "log: append an activity_log entry instead of reading")
	c.fs.StringVar(&o.tag, "tag", "", "log: entry tag `T`")
	c.fs.StringVar(&o.since, "since", "", "log: entries on or after `YYYY-MM-DD`")
	c.fs.StringVar(&o.summary, "summary", "", "log --add: one-line summary `TEXT`")
}

// recordFlags is the flags each record subverb takes, besides --home and
// --repo: one it does not take is a usage error, never parsed and ignored
// (IN5's rule, per subverb).
var recordFlags = map[string]map[string]bool{
	"add":       {"title": true, "title-file": true, "body-file": true, "rm-body-file": true, "status": true, "id": true, "project": true, "global": true, "json-in": true},
	"get":       {"global": true, "out": true, "json": true, "toc": true, "section": true},
	"edit":      {"status": true, "title": true, "body": true, "body-file": true, "rm-body-file": true, "global": true, "json-in": true},
	"list":      {"kind": true, "open": true, "project": true, "all": true, "global": true, "limit": true, "json": true},
	"log":       {"limit": true, "tag": true, "since": true, "json": true, "add": true, "id": true, "summary": true},
	"export":    {},
	"sync":      {},
	"sync-todo": {"json": true},
	"import":    {"dry-run": true, "global": true},
}

// runRecord serves `record add|get|edit|list|log|export|sync|sync-todo|import`
// (SPEC-fyr-record); it needs no harness tree. Exit 0 with or without output,
// 1 a refusal, 2 a usage error, the reason on the writer.
func runRecord(c *runtimeCtx) error {
	var sub string
	rest := c.fs.Args()
	if len(rest) > 0 {
		sub, rest = rest[0], rest[1:]
	}
	takes, ok := recordFlags[sub] // no subcommand is not one of them
	if !ok {
		return usageErr(c.out, "record", unknownRecordSub(sub))
	}
	set, err := recordFlagsSet(c, sub, takes)
	if err != nil {
		return err
	}
	wd, err := c.projectDir()
	if err != nil {
		return err
	}
	return dispatchRecord(c, brain.Options{Home: c.home, Dir: wd, Repo: c.repoFlag, Global: recordOptsOf(c).global}, sub, rest, set)
}

func dispatchRecord(c *runtimeCtx, o brain.Options, sub string, rest []string, set map[string]bool) error {
	if handled, err := dispatchRecordZeroArg(c, o, sub, rest, set); handled {
		return err
	}
	switch sub {
	case "add":
		if len(rest) == 1 {
			return recordAdd(c, o, rest[0], set)
		}
	case "get":
		if len(rest) > 0 {
			return recordGet(c, o, rest, set)
		}
	case "edit":
		if len(rest) == 1 {
			return recordEdit(c, o, rest[0], set)
		}
	case "import":
		if len(rest) <= 1 && (!recordOptsOf(c).global || len(rest) == 0) {
			return recordImport(c, o, rest)
		}
	}
	return usageErr(c.out, "record", "")
}

func dispatchRecordZeroArg(c *runtimeCtx, o brain.Options, sub string, rest []string, set map[string]bool) (bool, error) {
	if len(rest) != 0 {
		return false, nil
	}
	switch sub {
	case "list":
		return true, recordList(c, o, set)
	case "log":
		return true, recordLog(c, o, set)
	case "export":
		return true, recordExport(c, o)
	case "sync":
		return true, recordSync(c, o)
	case "sync-todo":
		return true, recordSyncTodo(c, o)
	}
	return false, nil
}

// unknownRecordSub is the reason line for a subverb record does not have; a
// bare `fyr record` has none (the operator's reading, plan ledger D24).
func unknownRecordSub(sub string) string {
	if sub == "" {
		return ""
	}
	return fmt.Sprintf("fyr record: unknown subcommand %q", sub)
}

// recordFlagsSet returns the flags set on the command line; a flag sub does
// not take is a usage error, said on the writer.
func recordFlagsSet(c *runtimeCtx, sub string, takes map[string]bool) (map[string]bool, error) {
	set := map[string]bool{}
	var stray []string
	c.fs.Visit(func(f *flag.Flag) {
		set[f.Name] = true
		if !isGlobalFlag(f.Name) && !takes[f.Name] {
			stray = append(stray, "--"+f.Name)
		}
	})
	if len(stray) > 0 {
		sort.Strings(stray)
		return nil, usageErr(c.out, "record", fmt.Sprintf("fyr record %s does not take %s", sub, strings.Join(stray, ", ")))
	}
	return set, nil
}

// recordList serves `record list`: one line per record, or JSON with --json.
func recordList(c *runtimeCtx, o brain.Options, set map[string]bool) error {
	opts := recordOptsOf(c)
	if set["limit"] && opts.limit < 1 {
		return usageErr(c.out, "record", "fyr record list: --limit must be at least 1")
	}
	recs, err := brain.List(o, brain.ListFilter{Kind: opts.kind, Open: opts.open, Project: opts.project, All: opts.all})
	if err != nil {
		return recordErr(c, err)
	}
	sortRecordList(recs)
	if opts.limit > 0 && len(recs) > opts.limit {
		recs = recs[:opts.limit]
	}
	if opts.jsonOut {
		js, jerr := brain.FormatRecordsJSON(recs, false)
		if jerr != nil {
			return recordErrTo(cliStderr(c.home), jerr)
		}
		fmt.Fprint(c.out, js)
		return nil
	}
	for _, r := range recs {
		fmt.Fprintln(c.out, formatRecordListLine(r, opts.all))
	}
	return nil
}

func recordUpdatedDay(r brain.Record) string {
	if r.Updated == "" {
		return ""
	}
	if t, err := time.Parse(time.RFC3339Nano, r.Updated); err == nil {
		return t.UTC().Format("2006-01-02")
	}
	if len(r.Updated) >= 10 {
		return r.Updated[:10]
	}
	return ""
}

func recordListOrderKey(r brain.Record) (day string, ts time.Time) {
	day = r.Date
	if r.Status == "current" {
		if upd := recordUpdatedDay(r); upd > day {
			day = upd
		}
		if t, err := time.Parse(time.RFC3339Nano, r.Updated); err == nil {
			ts = t.UTC()
		}
	}
	return day, ts
}

func sortRecordList(recs []brain.Record) {
	sort.SliceStable(recs, func(i, j int) bool {
		di, ti := recordListOrderKey(recs[i])
		dj, tj := recordListOrderKey(recs[j])
		if di != dj {
			return di > dj
		}
		if !ti.Equal(tj) {
			return ti.After(tj)
		}
		return false
	})
}

func formatRecordListLine(r brain.Record, showScope bool) string {
	line := brain.FormatLine(r, showScope)
	if r.Status != "current" {
		return line
	}
	upd := recordUpdatedDay(r)
	if upd == "" || upd == r.Date {
		return line
	}
	if r.Date != "" && strings.Contains(line, "  "+r.Date+"  ") {
		return strings.Replace(line, "  "+r.Date+"  ", "  "+r.Date+" (updated "+upd+")  ", 1)
	}
	return line + " (updated " + upd + ")"
}

// recordGet serves `record get`: each record found, a blank line between,
// then the refusal naming any missing; with --toc prints heading ranges and
// sizes; with --section prints only matching Markdown section(s); with --out
// writes one record's body under .agents/scratch/; or with --json prints JSON.
func recordGet(c *runtimeCtx, o brain.Options, ids []string, set map[string]bool) error {
	if err := validateRecordGet(c, o, ids, set); err != nil {
		return err
	}
	opts := recordOptsOf(c)
	recs, _, err := brain.Get(o, ids)
	switch {
	case opts.toc:
		return recordGetTOC(c, o, recs, err, set)
	case set["section"]:
		return recordGetSection(c, o, recs, err, set)
	default:
		return recordGetFull(c, o, recs, err, set)
	}
}

func validateRecordGet(c *runtimeCtx, o brain.Options, ids []string, set map[string]bool) error {
	opts := recordOptsOf(c)
	if set["out"] && opts.jsonOut {
		return usageErr(c.out, "record", "fyr record get takes --out or --json, not both")
	}
	if opts.toc && set["section"] {
		return usageErr(c.out, "record", "fyr record get takes --toc or --section, not both")
	}
	if set["section"] && strings.TrimSpace(opts.section) == "" {
		return usageErr(c.out, "record", "fyr record get: --section requires a heading")
	}
	if !set["out"] {
		return nil
	}
	if len(ids) != 1 {
		return usageErr(c.out, "record", "fyr record get --out takes one id")
	}
	if _, _, err := brain.CheckScratchOut(o.Dir, opts.out); err != nil {
		return recordErr(c, err)
	}
	return nil
}

func recordGetFull(c *runtimeCtx, o brain.Options, recs []brain.Record, err error, set map[string]bool) error {
	opts := recordOptsOf(c)
	if set["out"] {
		if err != nil {
			return recordErr(c, err)
		}
		return recordErr(c, writeRecordScratchOut(o.Dir, opts.out, recs[0].Body))
	}
	if opts.jsonOut {
		errW := cliStderr(c.home)
		if len(recs) > 0 || err == nil {
			js, jerr := brain.FormatRecordsJSON(recs, true)
			if jerr != nil {
				return recordErrTo(errW, jerr)
			}
			fmt.Fprint(c.out, js)
		}
		return recordErrTo(errW, err)
	}
	for i, r := range recs {
		if i > 0 {
			fmt.Fprintln(c.out)
		}
		fmt.Fprint(c.out, brain.FormatGet(r))
	}
	return recordErr(c, err)
}

func recordGetTOC(c *runtimeCtx, o brain.Options, recs []brain.Record, err error, set map[string]bool) error {
	opts := recordOptsOf(c)
	if set["out"] {
		if err != nil {
			return recordErr(c, err)
		}
		return recordErr(c, writeRecordScratchOut(o.Dir, opts.out, brain.FormatRecordTOCBody(recs[0].Body)))
	}
	if opts.jsonOut {
		errW := cliStderr(c.home)
		if len(recs) > 0 || err == nil {
			js, jerr := brain.FormatRecordTOCJSON(recs)
			if jerr != nil {
				return recordErrTo(errW, jerr)
			}
			fmt.Fprint(c.out, js)
		}
		return recordErrTo(errW, err)
	}
	for i, r := range recs {
		if i > 0 {
			fmt.Fprintln(c.out)
		}
		fmt.Fprint(c.out, brain.FormatRecordTOC(r))
	}
	return recordErr(c, err)
}

func recordGetSection(c *runtimeCtx, o brain.Options, recs []brain.Record, err error, set map[string]bool) error {
	opts := recordOptsOf(c)
	if set["out"] {
		return recordGetSectionOut(c, o, recs, err, opts.section)
	}
	if opts.jsonOut {
		return recordGetSectionJSON(c, recs, err, opts.section)
	}
	var missed []string
	for i, r := range recs {
		if i > 0 {
			fmt.Fprintln(c.out)
		}
		if secs := brain.ExtractRecordSections(r.Body, opts.section); len(secs) > 0 {
			fmt.Fprint(c.out, brain.FormatRecordSections(r, secs))
			continue
		}
		fmt.Fprint(c.out, brain.FormatRecordTOC(r))
		missed = append(missed, r.ID)
	}
	getRes := recordErr(c, err)
	if len(missed) > 0 {
		return recordSectionMissErr(c.out, opts.section, missed)
	}
	return getRes
}

func recordGetSectionOut(c *runtimeCtx, o brain.Options, recs []brain.Record, err error, heading string) error {
	if err != nil {
		return recordErr(c, err)
	}
	secs := brain.ExtractRecordSections(recs[0].Body, heading)
	if len(secs) == 0 {
		fmt.Fprint(c.out, brain.FormatRecordTOC(recs[0]))
		return recordSectionMissErr(c.out, heading, []string{recs[0].ID})
	}
	return recordErr(c, writeRecordScratchOut(o.Dir, recordOptsOf(c).out, brain.JoinSectionBodies(secs)))
}

func recordGetSectionJSON(c *runtimeCtx, recs []brain.Record, err error, heading string) error {
	var matched []brain.Record
	var missed []brain.Record
	for _, r := range recs {
		if secs := brain.ExtractRecordSections(r.Body, heading); len(secs) > 0 {
			r.Body = brain.JoinSectionBodies(secs)
			matched = append(matched, r)
		} else {
			missed = append(missed, r)
		}
	}
	errW := cliStderr(c.home)
	if len(matched) > 0 || (err == nil && len(missed) == 0) {
		js, jerr := brain.FormatRecordsJSON(matched, true)
		if jerr != nil {
			return recordErrTo(errW, jerr)
		}
		fmt.Fprint(c.out, js)
	}
	missedIDs := make([]string, len(missed))
	for i, r := range missed {
		fmt.Fprint(errW, brain.FormatRecordTOC(r))
		missedIDs[i] = r.ID
	}
	getRes := recordErrTo(errW, err)
	if len(missedIDs) > 0 {
		return recordSectionMissErr(errW, heading, missedIDs)
	}
	return getRes
}

func recordSectionMissErr(w io.Writer, heading string, ids []string) error {
	msg := fmt.Sprintf("fyr record: section %q not found in %s", heading, strings.Join(ids, ", "))
	fmt.Fprintln(w, search.Printable(msg))
	return exitCode(1)
}

// recordErr prints a refusal (exit 1) or a usage error (exit 2) on the
// writer, through printable: the message can quote a record's own text.
func recordErr(c *runtimeCtx, err error) error {
	return recordErrTo(c.out, err)
}

func recordErrTo(w io.Writer, err error) error {
	switch {
	case err == nil:
		return nil
	case brain.IsUsage(err):
		fmt.Fprintln(w, search.Printable("fyr record: "+err.Error()))
		return exitCode(2)
	case brain.IsRefusal(err):
		fmt.Fprintln(w, search.Printable("fyr record: "+err.Error()))
		return exitCode(1)
	}
	// Any other error can carry a checkout's path, which a hand-extracted
	// archive can fill with escape bytes: filtered too (security review
	// 2026-10-25, finding 8).
	return errors.New(search.Printable(err.Error()))
}

func writeRecordScratchOut(dir, outPath, body string) error {
	if err := brain.WriteScratch(dir, outPath, body); err != nil {
		return err
	}
	if top, segs, err := brain.CheckScratchOut(dir, outPath); err == nil && len(segs) > 0 {
		target := filepath.Join(append([]string{top, ".agents", "scratch"}, segs...)...)
		_ = gc.MarkFilePreserveKeep(top, target, gc.ManifestEntry{Producer: "record-get", CreatedAt: gcNow().UTC().Format(time.RFC3339), TTL: gc.TTLDraft})
	}
	return nil
}

func preflightRmBodyFile(c *runtimeCtx, sub string, o brain.Options, opts *recordOpts, set map[string]bool) error {
	if !opts.rmBodyFile {
		return nil
	}
	if !set["body-file"] {
		return usageErr(c.out, "record", "fyr record "+sub+": --rm-body-file requires --body-file")
	}
	if _, _, _, err := gc.VerifyScratchFileTarget(o.Dir, opts.bodyFile, true); err != nil {
		fmt.Fprintln(c.out, search.Printable(fmt.Sprintf("fyr record: --rm-body-file %s: %v", opts.bodyFile, err)))
		return exitCode(1)
	}
	return nil
}

func finishRecordBodyFile(o brain.Options, opts *recordOpts, set map[string]bool) {
	if !set["body-file"] {
		return
	}
	top, segs, target, err := gc.VerifyScratchFileTarget(o.Dir, opts.bodyFile, opts.rmBodyFile)
	if err != nil {
		return
	}
	if opts.rmBodyFile {
		if _, rerr := gc.RemoveFileSafe(filepath.Join(top, ".agents", "scratch"), strings.Join(segs, "/")); rerr != nil && !errors.Is(rerr, os.ErrNotExist) {
			fmt.Fprintln(cliStderr(o.Home), search.Printable("fyr record: warning: --rm-body-file: "+rerr.Error()))
			return
		}
		_ = gc.RemoveManifestEntry(top, target)
		return
	}
	_ = gc.MarkFilePreserveKeep(top, target, gc.ManifestEntry{Producer: "record-body-file", CreatedAt: gcNow().UTC().Format(time.RFC3339), TTL: gc.TTLDraft})
}

func printImportPaths(p func(string, ...any), header string, paths []string) {
	if len(paths) == 0 {
		return
	}
	p(header, len(paths))
	for _, f := range paths {
		p("%s", brain.ShellQuote(f))
	}
}

func formatSyncTodoState(res brain.TodoSyncResult) string {
	state := "DREAM.md unchanged"
	if res.DreamChanged {
		state = "DREAM.md updated"
	}
	if res.TodoChanged {
		state += ", TODO.md cleaned"
	}
	return state
}

func recordLog(c *runtimeCtx, o brain.Options, set map[string]bool) error {
	opts := recordOptsOf(c)
	if opts.add {
		return recordLogAdd(c, o, opts, set)
	}
	return recordLogRead(c, o, opts, set)
}

func recordLogRead(c *runtimeCtx, o brain.Options, opts *recordOpts, set map[string]bool) error {
	if set["id"] || set["summary"] {
		return usageErr(c.out, "record", "fyr record log takes --id and --summary only with --add")
	}
	if set["limit"] && (opts.limit < 1 || opts.limit > brain.MaxActivityLogLimit) {
		return usageErr(c.out, "record", fmt.Sprintf("fyr record log: --limit must be between 1 and %d", brain.MaxActivityLogLimit))
	}
	entries, err := brain.ListActivityLog(o, brain.ActivityLogQuery{Limit: opts.limit, Tag: opts.tag, Since: opts.since})
	if err != nil {
		return recordErr(c, err)
	}
	if opts.jsonOut {
		if entries == nil {
			entries = []brain.ActivityLogEntry{}
		}
		return recordErrTo(cliStderr(c.home), writeVerbJSON(c.out, entries))
	}
	for _, e := range entries {
		fmt.Fprintln(c.out, search.Printable(fmt.Sprintf("%s %s · [%s] %s (%s)", e.Date, e.Time, e.Tag, e.Summary, e.RefID)))
	}
	return nil
}

func recordLogAdd(c *runtimeCtx, o brain.Options, opts *recordOpts, set map[string]bool) error {
	if set["limit"] || set["since"] {
		return usageErr(c.out, "record", "fyr record log --add takes no --limit or --since")
	}
	refID := strings.TrimSpace(opts.id)
	if strings.TrimSpace(opts.tag) == "" || refID == "" || strings.TrimSpace(opts.summary) == "" {
		return usageErr(c.out, "record", "fyr record log --add requires --tag, --id, and --summary")
	}
	inserted, err := brain.AppendActivityLog(o, trail.LogEntry{Tag: opts.tag, ID: refID, Summary: opts.summary})
	if err != nil {
		return recordErr(c, err)
	}
	if inserted {
		warnLogRedact(c.home, "--id", refID)
		warnLogRedact(c.home, "--summary", opts.summary)
	}
	outID := brain.NormalizeActivityRefID(refID)
	if opts.jsonOut {
		return recordErrTo(cliStderr(c.home), writeVerbJSON(c.out, struct {
			Inserted bool   `json:"inserted"`
			RefID    string `json:"ref_id"`
		}{Inserted: inserted, RefID: outID}))
	}
	fmt.Fprintln(c.out, outID)
	return nil
}

func warnLogRedact(home, flagName, val string) {
	if redact.Redact(val) != val {
		fmt.Fprintf(cliStderr(home), "fyr record log: warning: %s held redactable text; redacted before storage\n", flagName)
	}
}
