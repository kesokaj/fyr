package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/kesokaj/fyr/internal/brain"
	"github.com/kesokaj/fyr/internal/search"
)

const maxSIMJSONIn = 1 << 20

type simRecordJSONDoc struct {
	ProblemID        string   `json:"problem_id"`
	RootCause        string   `json:"root_cause"`
	MechanismClass   string   `json:"mechanism_class"`
	Status           string   `json:"status"`
	SignalID         string   `json:"signal_id"`
	SourceKind       string   `json:"source_kind"`
	ProposalID       string   `json:"proposal_id"`
	CommitSHA        string   `json:"commit_sha"`
	ParentSHA        string   `json:"parent_sha"`
	HarnessVersion   string   `json:"harness_version"`
	ProposerModel    string   `json:"proposer_model"`
	PolicyModel      string   `json:"policy_model"`
	ProjectScope     string   `json:"project_scope"`
	Files            []string `json:"files"`
	What             string   `json:"what"`
	PredictedRows    []string `json:"predicted_rows"`
	PredictedSignals []string `json:"predicted_signals"`
	EvalVerdict      string   `json:"eval_verdict"`
	FixedRows        []string `json:"fixed_rows"`
	MissedRows       []string `json:"missed_rows"`
	RegressedRows    []string `json:"regressed_rows"`
	EvalOK           int      `json:"eval_passed"`
	EvalTotal        int      `json:"eval_total"`
	FieldStatus      string   `json:"field_status"`
	FieldMetric      string   `json:"field_metric"`
	FieldBaseline    *float64 `json:"field_baseline"`
	Cue              string   `json:"cue"`
	Attribution      string   `json:"attribution"`
	DiffSig          string   `json:"diff_sig"`
	Provenance       string   `json:"provenance"`
}

func validSIMListStatus(s string) bool {
	switch s {
	case "active", "resolved", "merged", "obsolete", "all":
		return true
	}
	return false
}

func decodeAutoSIMRecordJSON(r io.Reader) (simRecordJSONDoc, error) {
	if r == nil {
		return simRecordJSONDoc{}, errors.New("invalid --json-in payload: empty input")
	}
	raw, err := io.ReadAll(io.LimitReader(r, maxSIMJSONIn+1))
	if err != nil {
		return simRecordJSONDoc{}, err
	}
	if len(raw) > maxSIMJSONIn {
		return simRecordJSONDoc{}, fmt.Errorf("invalid --json-in payload: exceeds %d bytes", maxSIMJSONIn)
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return simRecordJSONDoc{}, errors.New("invalid --json-in payload: expected a JSON object")
	}
	var doc simRecordJSONDoc
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&doc); err != nil {
		return simRecordJSONDoc{}, fmt.Errorf("invalid --json-in payload: %w", err)
	}
	var extra json.RawMessage
	if err := dec.Decode(&extra); err != io.EOF {
		return simRecordJSONDoc{}, errors.New("invalid --json-in payload: trailing tokens after JSON object")
	}
	return doc, nil
}

func buildSIMRecordInput(doc simRecordJSONDoc) brain.SIMRecordInput {
	in := brain.SIMRecordInput{
		ProblemID:        doc.ProblemID,
		RootCause:        doc.RootCause,
		MechanismClass:   doc.MechanismClass,
		ProblemStatus:    doc.Status,
		SignalID:         doc.SignalID,
		SourceKind:       doc.SourceKind,
		ProposalID:       doc.ProposalID,
		CommitSHA:        doc.CommitSHA,
		ParentSHA:        doc.ParentSHA,
		HarnessVersion:   doc.HarnessVersion,
		ProposerModel:    doc.ProposerModel,
		PolicyModel:      doc.PolicyModel,
		ProjectScope:     doc.ProjectScope,
		Files:            doc.Files,
		What:             doc.What,
		PredictedRows:    doc.PredictedRows,
		PredictedSignals: doc.PredictedSignals,
		EvalVerdict:      doc.EvalVerdict,
		FixedRows:        doc.FixedRows,
		MissedRows:       doc.MissedRows,
		RegressedRows:    doc.RegressedRows,
		EvalPassed:       doc.EvalOK,
		EvalTotal:        doc.EvalTotal,
		FieldStatus:      doc.FieldStatus,
		FieldMetric:      doc.FieldMetric,
		FieldBaseline:    doc.FieldBaseline,
		Cue:              doc.Cue,
		Attribution:      doc.Attribution,
		DiffSig:          doc.DiffSig,
		Provenance:       doc.Provenance,
	}
	applySIMRecordDefaults(&in)
	return in
}

func applySIMRecordDefaults(in *brain.SIMRecordInput) {
	if strings.TrimSpace(in.SourceKind) == "" {
		in.SourceKind = "operator_commit"
	}
	if strings.TrimSpace(in.EvalVerdict) == "" {
		in.EvalVerdict = "operator_verified"
	}
	if strings.TrimSpace(in.FieldStatus) == "" {
		in.FieldStatus = "n/a"
	}
	if strings.TrimSpace(in.Provenance) == "" {
		in.Provenance = "operator"
	}
	if strings.TrimSpace(in.MechanismClass) == "" && strings.TrimSpace(in.ProblemID) == "" {
		in.MechanismClass = "prompt_guidance"
	}
}

func autoSIMErr(c *runtimeCtx, err error) error {
	switch {
	case err == nil:
		return nil
	case brain.IsUsage(err):
		fmt.Fprintln(c.out, search.Printable("fyr auto sim: "+err.Error()))
		return exitCode(2)
	case brain.IsRefusal(err):
		fmt.Fprintln(c.out, search.Printable("fyr auto sim: "+err.Error()))
		return exitCode(1)
	}
	return errors.New(search.Printable(err.Error()))
}

func autoSIMUsageErr(out io.Writer, reason string) error {
	if reason != "" {
		fmt.Fprintln(out, search.Printable(reason))
	}
	fmt.Fprintln(out, "usage: fyr auto sim status [--json]")
	fmt.Fprintln(out, "       fyr auto sim list [--signal SIG] [--path PREFIX] [--status S] [--limit N] [--json]")
	fmt.Fprintln(out, "       fyr auto sim show <SIM-ID> [--json]")
	fmt.Fprintln(out, "       fyr auto sim record --json-in [--json]")
	fmt.Fprintln(out, "       fyr auto sim merge <OLD-ID> <TARGET-ID> [--provenance P] [--json]")
	fmt.Fprintln(out, "run 'fyr auto sim -h' for flags")
	return exitCode(2)
}

func autoSIMHelp() string {
	return `usage: fyr auto sim status [--json]
       fyr auto sim list [--signal SIG] [--path PREFIX] [--status S]
                         [--limit N] [--json]
       fyr auto sim show <SIM-ID> [--json]
       fyr auto sim record --json-in [--json]
       fyr auto sim merge <OLD-ID> <TARGET-ID> [--provenance P] [--json]

Manage the global Self-Improvement Memory (SIM) ledger in
~/.config/fyr/brain.db. status, list, and show are read-only; record and
merge mutate brain.db. record reads a JSON payload from stdin via
--json-in.

` + helpLast + "\n"
}

func renderAutoSIMStatus(w io.Writer, s brain.SIMStatusSummary, asJSON bool) error {
	if asJSON {
		return writePrettyJSON(w, s)
	}
	fmt.Fprintf(w, "problems: active=%d resolved=%d\n", s.ActiveProblems, s.ResolvedProblems)
	fmt.Fprintf(w, "attempts: total=%d kept=%d not_kept=%d reverted=%d\n",
		s.TotalAttempts, s.KeptAttempts, s.NotKeptAttempts, s.RevertedAttempts)
	fmt.Fprintf(w, "attribution: isolated=%d confounded=%d no_observed_effect=%d dup_short_circuits=%d\n",
		s.IsolatedCount, s.ConfoundedCount, s.NoEffectCount, s.DupShortCircuits)
	return nil
}

func writePrettyJSON(w io.Writer, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(w, string(b))
	return err
}

func renderAutoSIMList(w io.Writer, items []brain.SIMProblemSummary, asJSON bool) error {
	if asJSON {
		if items == nil {
			items = []brain.SIMProblemSummary{}
		}
		return writePrettyJSON(w, items)
	}
	if len(items) == 0 {
		fmt.Fprintln(w, "(none)")
		return nil
	}
	for _, it := range items {
		model := it.LastModel
		if model == "" {
			model = it.Problem.OpenedModel
		}
		fmt.Fprintf(w, "%s  %s  %d  %s/%s  %s  %s\n",
			it.Problem.ID, it.Problem.Status, it.AttemptCount,
			orDash(it.LastVerdict), orDash(it.LastField),
			search.Printable(orDash(model)), search.Printable(it.Problem.RootCause))
	}
	return nil
}

func renderAutoSIMShow(w io.Writer, d brain.SIMProblemDetail, asJSON bool) error {
	if asJSON {
		if d.Attempts == nil {
			d.Attempts = []brain.SIMAttempt{}
		}
		return writePrettyJSON(w, d)
	}
	p := d.Problem
	fmt.Fprintf(w, "%s  %s  mechanism=%s  signal=%s  provenance=%s\n",
		p.ID, p.Status, orDash(p.MechanismClass), search.Printable(orDash(p.SignalID)), p.Provenance)
	fmt.Fprintf(w, "root_cause: %s\n", search.Printable(p.RootCause))
	if p.TargetPaths != "" {
		fmt.Fprintf(w, "target_paths: %s\n", search.Printable(p.TargetPaths))
	}
	fmt.Fprintf(w, "opened: %s  updated: %s  harness=%s  model=%s\n",
		search.Printable(p.OpenedAt), search.Printable(p.UpdatedAt), search.Printable(orDash(p.OpenedHarness)), search.Printable(orDash(p.OpenedModel)))
	if len(d.Aliases) > 0 {
		fmt.Fprintf(w, "aliases: %s\n", strings.Join(d.Aliases, ", "))
	}
	fmt.Fprintf(w, "attempts (%d):\n", len(d.Attempts))
	for _, a := range d.Attempts {
		renderAutoSIMAttempt(w, a)
	}
	return nil
}

func renderAutoSIMAttempt(w io.Writer, a brain.SIMAttempt) {
	fmt.Fprintf(w, "  #%d  %s  source=%s  verdict=%s  field=%s  provenance=%s\n",
		a.ID, search.Printable(a.CreatedAt), a.SourceKind, a.EvalVerdict, a.FieldStatus, a.Provenance)
	if a.Attribution != "" {
		fmt.Fprintf(w, "    attribution: %s\n", search.Printable(a.Attribution))
	}
	if a.Cue != "" {
		fmt.Fprintf(w, "    cue: %s\n", search.Printable(a.Cue))
	}
	fmt.Fprintf(w, "    what: %s\n", search.Printable(a.What))
	if a.ProposerModel != "" || a.PolicyModel != "" {
		fmt.Fprintf(w, "    models: proposer=%s policy=%s\n",
			search.Printable(orDash(a.ProposerModel)), search.Printable(orDash(a.PolicyModel)))
	}
	if a.CommitSHA != "" || a.ParentSHA != "" || a.ProposalID != "" || a.HarnessVersion != "" {
		fmt.Fprintf(w, "    commit=%s parent=%s proposal=%s harness=%s\n",
			orDash(a.CommitSHA), orDash(a.ParentSHA), search.Printable(orDash(a.ProposalID)), search.Printable(orDash(a.HarnessVersion)))
	}
	if len(a.FixedRows) > 0 || len(a.MissedRows) > 0 || len(a.RegressedRows) > 0 {
		fmt.Fprintf(w, "    rows: fixed=[%s] missed=[%s] regressed=[%s]\n",
			search.Printable(strings.Join(a.FixedRows, ",")),
			search.Printable(strings.Join(a.MissedRows, ",")),
			search.Printable(strings.Join(a.RegressedRows, ",")))
	}
	if len(a.FieldModels) > 0 {
		parts := make([]string, 0, len(a.FieldModels))
		for _, m := range a.FieldModels {
			parts = append(parts, fmt.Sprintf("%s:%s(%d)", search.Printable(m.Model), orDash(m.Status), m.Sessions))
		}
		fmt.Fprintf(w, "    field_models: %s\n", strings.Join(parts, ", "))
	}
}
