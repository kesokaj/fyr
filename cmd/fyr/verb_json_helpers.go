package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/kesokaj/fyr/internal/auto"
	"github.com/kesokaj/fyr/internal/check"
	"github.com/kesokaj/fyr/internal/eval"
	"github.com/kesokaj/fyr/internal/harness"
	"github.com/kesokaj/fyr/internal/search"
	"github.com/kesokaj/fyr/internal/watch"
)

func writeVerbJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func captureVerbOutput(c *runtimeCtx, fn func() error) (string, error) {
	var buf bytes.Buffer
	orig := c.out
	c.out = &buf
	err := fn()
	c.out = orig
	return buf.String(), err
}

func verbSourceLabel(src harness.Source) string {
	if src.Dir != "" {
		return src.Dir
	}
	if src.Origin != "" {
		return src.Origin
	}
	return strings.TrimSpace("embedded " + src.Version)
}

type versionJSON struct {
	Version string `json:"version"`
}

type checkFindingJSON struct {
	Where string `json:"where"`
	Line  int    `json:"line,omitempty"`
	Rule  string `json:"rule"`
	Text  string `json:"text"`
}

type checkCountsJSON struct {
	Total        int `json:"total"`
	Docs         int `json:"docs"`
	Specs        int `json:"specs"`
	Requirements int `json:"requirements"`
	Traces       int `json:"traces"`
}

type checkReportJSON struct {
	OK       bool               `json:"ok"`
	Findings []checkFindingJSON `json:"findings"`
	Notes    []string           `json:"notes"`
	Counts   checkCountsJSON    `json:"counts"`
	Version  string             `json:"version"`
}

func writeCheckJSON(w io.Writer, rep check.Report) error {
	return writeCheckJSONForHome(w, "", rep)
}

func writeCheckJSONForHome(w io.Writer, home string, rep check.Report) error {
	findings := make([]checkFindingJSON, 0, len(rep.Findings))
	for _, f := range rep.Findings {
		findings = append(findings, checkFindingJSON{
			Where: search.Printable(f.Where),
			Line:  f.Line,
			Rule:  search.Printable(f.Rule),
			Text:  search.Printable(f.Text),
		})
	}
	notes := make([]string, 0, len(rep.Notes))
	for _, n := range rep.Notes {
		notes = append(notes, search.Printable(n))
	}
	d, s, r, tr := check.Counts(rep.Findings)
	return writeVerbJSON(w, checkReportJSON{
		OK:       len(rep.Findings) == 0,
		Findings: findings,
		Notes:    notes,
		Counts: checkCountsJSON{
			Total:        len(rep.Findings),
			Docs:         d,
			Specs:        s,
			Requirements: r,
			Traces:       tr,
		},
		Version: cliVersion(home),
	})
}

type dirOutputJSON struct {
	OK     bool   `json:"ok"`
	Dir    string `json:"dir"`
	Output string `json:"output"`
}

type listJSON struct {
	Source string `json:"source"`
	Output string `json:"output"`
}

type renderJSON struct {
	Source  string `json:"source"`
	Bytes   int    `json:"bytes"`
	Content string `json:"content"`
}

type diffJSON struct {
	OK     bool   `json:"ok"`
	Drift  bool   `json:"drift"`
	Output string `json:"output"`
}

type installJSON struct {
	Verb   string `json:"verb"`
	OK     bool   `json:"ok"`
	DryRun bool   `json:"dry_run"`
	Home   string `json:"home"`
	Output string `json:"output"`
}

type uninstallJSON struct {
	OK     bool   `json:"ok"`
	DryRun bool   `json:"dry_run"`
	Home   string `json:"home"`
	Output string `json:"output"`
}

type updateJSON struct {
	OK      bool   `json:"ok"`
	DryRun  bool   `json:"dry_run"`
	Check   bool   `json:"check"`
	FromZip string `json:"from_zip"`
	Behind  bool   `json:"behind"`
	Output  string `json:"output"`
}

func writeUpdateJSON(c *runtimeCtx, behind, ok bool, out string) error {
	o := updateOptsOf(c)
	return writeVerbJSON(c.out, updateJSON{
		OK:      ok,
		DryRun:  o.dryRun,
		Check:   o.check,
		FromZip: o.fromZip,
		Behind:  behind,
		Output:  out,
	})
}

func (c *runtimeCtx) runUpdateFromZip() error {
	o := updateOptsOf(c)
	if !o.jsonOut {
		return updateFromZip(o.fromZip, c.home, o.dryRun, c.out)
	}
	var buf bytes.Buffer
	if err := updateFromZip(o.fromZip, c.home, o.dryRun, &buf); err != nil {
		return err
	}
	return writeUpdateJSON(c, false, true, buf.String())
}

type adoptJSON struct {
	OK     bool     `json:"ok"`
	Force  bool     `json:"force"`
	Args   []string `json:"args"`
	Output string   `json:"output"`
}

type indexJSON struct {
	OK       bool   `json:"ok"`
	Global   bool   `json:"global"`
	Rebuild  bool   `json:"rebuild"`
	Register bool   `json:"register"`
	Dir      string `json:"dir"`
	Output   string `json:"output"`
}

func writeIndexJSON(c *runtimeCtx, dir, out string) error {
	o := indexOptsOf(c)
	return writeVerbJSON(c.out, indexJSON{
		OK:       true,
		Global:   o.global,
		Rebuild:  o.rebuild,
		Register: o.register,
		Dir:      dir,
		Output:   out,
	})
}

func (c *runtimeCtx) runIndex(o search.Options) error {
	if !indexOptsOf(c).jsonOut {
		return search.Index(o, c.out)
	}
	var buf bytes.Buffer
	if err := search.Index(o, &buf); err != nil {
		return err
	}
	return writeIndexJSON(c, o.Dir, buf.String())
}

type dreamJSON struct {
	OK      bool   `json:"ok"`
	All     bool   `json:"all"`
	Project string `json:"project"`
	DryRun  bool   `json:"dry_run"`
	Output  string `json:"output"`
}

func writeDreamJSON(c *runtimeCtx, project, out string) error {
	o := dreamOptsOf(c)
	return writeVerbJSON(c.out, dreamJSON{
		OK:      true,
		All:     o.all,
		Project: project,
		DryRun:  o.dryRun,
		Output:  out,
	})
}

type autoJSON struct {
	OK         bool   `json:"ok"`
	Subcommand string `json:"subcommand"`
	DryRun     bool   `json:"dry_run"`
	Output     string `json:"output"`
}

type verbErrorJSON struct {
	OK     bool   `json:"ok"`
	Verb   string `json:"verb"`
	Error  string `json:"error,omitempty"`
	Output string `json:"output"`
}

func writeVerbExitErrorJSON(w io.Writer, verb, errMsg, output string) error {
	if errMsg == "" {
		errMsg = strings.TrimSpace(output)
	}
	if output == "" {
		output = errMsg
	}
	return writeVerbJSON(w, verbErrorJSON{
		OK:     false,
		Verb:   verb,
		Error:  errMsg,
		Output: output,
	})
}

func writeAutoJSON(c *runtimeCtx, sub, out string) error {
	return writeVerbJSON(c.out, autoJSON{
		OK:         true,
		Subcommand: sub,
		DryRun:     autoOptsOf(c).dryRun,
		Output:     out,
	})
}

type autoCheckDraftsJSON struct {
	OK         bool                   `json:"ok"`
	Subcommand string                 `json:"subcommand"`
	File       string                 `json:"file"`
	Class      string                 `json:"class,omitempty"`
	Total      int                    `json:"total"`
	Valid      int                    `json:"valid"`
	Invalid    int                    `json:"invalid"`
	Issues     []auto.DraftCheckIssue `json:"issues"`
	Output     string                 `json:"output"`
}

func writeAutoCheckDraftsJSON(w io.Writer, file string, rep auto.DraftCheckReport, out string) error {
	issues := make([]auto.DraftCheckIssue, len(rep.Issues))
	for i, iss := range rep.Issues {
		issues[i] = auto.DraftCheckIssue{Line: iss.Line, Reason: search.Printable(iss.Reason)}
	}
	return writeVerbJSON(w, autoCheckDraftsJSON{
		OK:         rep.Invalid == 0,
		Subcommand: "check-drafts",
		File:       search.Printable(file),
		Class:      rep.Class,
		Total:      rep.Total,
		Valid:      rep.Valid,
		Invalid:    rep.Invalid,
		Issues:     issues,
		Output:     out,
	})
}

type evalListRowJSON struct {
	ID      string `json:"id"`
	Agent   string `json:"agent"`
	Grants  string `json:"grants"`
	Version int    `json:"version"`
	Kind    string `json:"kind"`
}

type evalListJSON struct {
	OK    bool              `json:"ok"`
	Suite string            `json:"suite"`
	Rows  []evalListRowJSON `json:"rows"`
}

func evalSuiteLabel(c *runtimeCtx, root string) string {
	if path, set := evalSuiteFile(c); set {
		return path
	}
	if _, err := os.Lstat(filepath.Join(root, filepath.FromSlash(eval.SuitePath))); err == nil {
		return eval.SuitePath
	}
	return suiteID
}

func writeEvalListJSON(c *runtimeCtx, root string, suite []eval.Row) error {
	rows := make([]evalListRowJSON, 0, len(suite))
	for _, r := range suite {
		grants := "named"
		if _, wide := r.Wide(); wide {
			grants = "wide"
		}
		rows = append(rows, evalListRowJSON{
			ID:      r.ID,
			Agent:   r.Agent,
			Grants:  grants,
			Version: r.Version,
			Kind:    r.Kind,
		})
	}
	return writeVerbJSON(c.out, evalListJSON{
		OK:    true,
		Suite: evalSuiteLabel(c, root),
		Rows:  rows,
	})
}

type evalTrialResultJSON struct {
	Row          string   `json:"row"`
	Trial        int      `json:"trial"`
	Run          string   `json:"run"`
	Status       string   `json:"status"`
	Cause        string   `json:"cause,omitempty"`
	Reasons      []string `json:"reasons,omitempty"`
	AgyExit      int      `json:"agy_exit"`
	Seconds      int      `json:"seconds"`
	Sandbox      string   `json:"sandbox"`
	SkillLoaded  *bool    `json:"skill_loaded,omitempty"`
	LoadedSkills []string `json:"loaded_skills,omitempty"`
}

type evalRunJSON struct {
	OK           bool                  `json:"ok"`
	Interrupted  bool                  `json:"interrupted,omitempty"`
	Harness      string                `json:"harness"`
	ExpectSkills []string              `json:"expect_skills,omitempty"`
	SkillLoaded  *int                  `json:"skill_loaded,omitempty"`
	SkillChecked *int                  `json:"skill_checked,omitempty"`
	Results      []evalTrialResultJSON `json:"results"`
	Output       string                `json:"output"`
}

func writeEvalRunJSON(w io.Writer, harnessRef string, results []eval.Result, expectSkills []string, out string, ok, interrupted bool) error {
	checked := len(expectSkills) > 0
	items := make([]evalTrialResultJSON, 0, len(results))
	for _, r := range results {
		item := evalTrialResultJSON{
			Row: r.Row, Trial: r.Trial, Run: r.Run, Status: r.Status,
			Cause: r.Cause, Reasons: r.Reasons, AgyExit: r.AgyExit, Seconds: r.Seconds, Sandbox: r.Dir,
		}
		if checked && r.SkillChecked {
			loaded := r.SkillLoaded
			item.SkillLoaded, item.LoadedSkills = &loaded, r.LoadedSkills
		}
		items = append(items, item)
	}
	payload := evalRunJSON{OK: ok, Interrupted: interrupted, Harness: harnessRef, Results: items, Output: out}
	if checked {
		loadedCount, checkedCount := evalSkillLoadedCounts(results)
		payload.ExpectSkills = expectSkills
		payload.SkillLoaded, payload.SkillChecked = &loadedCount, &checkedCount
	}
	return writeVerbJSON(w, payload)
}

func statusWithoutSourceJSON(st harness.State, home string, out io.Writer) error {
	var buf bytes.Buffer
	err := statusWithoutSource(st, home, &buf)
	var code exitCode
	if err != nil && !errors.As(err, &code) {
		return err
	}
	sum := statusSummary{Drifted: err != nil, Lines: []string{}}
	for _, line := range strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n") {
		if line != "" {
			sum.Lines = append(sum.Lines, line)
			applyStatusLine(&sum, line)
		}
	}
	if jerr := writeVerbJSON(out, sum); jerr != nil {
		return jerr
	}
	return err
}

type opsTestOverride struct {
	watchProcLister    func() ([]watch.ProcInfo, error)
	rankFeedBaseURL    string
	rankFeedHTTPClient *http.Client
	rankFeedNow        func() time.Time
	rankFeedTTL        time.Duration
}

var opsTestHomes sync.Map // cliHomeKey(home) -> opsTestOverride

func opsTestOverrideFor(home string) (opsTestOverride, bool) {
	key := cliHomeKey(home)
	if key == "" {
		return opsTestOverride{}, false
	}
	if v, ok := opsTestHomes.Load(key); ok {
		return v.(opsTestOverride), true
	}
	return opsTestOverride{}, false
}

func opsWatchProcLister(home string) func() ([]watch.ProcInfo, error) {
	if ov, ok := opsTestOverrideFor(home); ok && ov.watchProcLister != nil {
		return ov.watchProcLister
	}
	return watchProcLister
}

func opsRankFeedBaseURL(home string) string {
	if ov, ok := opsTestOverrideFor(home); ok && ov.rankFeedBaseURL != "" {
		return ov.rankFeedBaseURL
	}
	return modelsRankFeedBaseURL
}

func opsRankFeedHTTPClient(home string) *http.Client {
	if ov, ok := opsTestOverrideFor(home); ok && ov.rankFeedHTTPClient != nil {
		return ov.rankFeedHTTPClient
	}
	return modelsRankFeedHTTPClient
}

func opsRankFeedNow(home string) func() time.Time {
	if ov, ok := opsTestOverrideFor(home); ok && ov.rankFeedNow != nil {
		return ov.rankFeedNow
	}
	return modelsRankFeedNow
}

func opsRankFeedTTL(home string) time.Duration {
	if ov, ok := opsTestOverrideFor(home); ok && ov.rankFeedTTL > 0 {
		return ov.rankFeedTTL
	}
	return modelsRankFeedTTL
}
