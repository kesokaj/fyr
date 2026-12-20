package auto

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"

	"github.com/kesokaj/fyr/internal/brain"
	"github.com/kesokaj/fyr/internal/redact"
)

const (
	draftMaxBytes  = 4096
	maxDraftLines  = 100
	draftMaxTitleB = 512
)

// DraftCheckIssue describes one invalid draft line found by CheckDrafts.
type DraftCheckIssue struct {
	Line   int    `json:"line"`
	Reason string `json:"reason"`
}

// DraftCheckReport summarizes store-free validation of an auto-drafts JSONL buffer.
type DraftCheckReport struct {
	OK      bool              `json:"ok"`
	Class   string            `json:"class,omitempty"`
	Total   int               `json:"total"`
	Valid   int               `json:"valid"`
	Invalid int               `json:"invalid"`
	Issues  []DraftCheckIssue `json:"issues"`
}

type draftLine struct {
	Kind              string
	Action            string
	ID                string
	Target            string
	Title             string
	Body              string
	Quote             string
	MemoryType        string
	Scope             string
	Sessions          string
	SignalID          string
	ReportDate        string
	ActionScope       string
	RecommendedAction string
	ProblemID         string
	RootCause         string
	MechanismClass    string
	Rationale         string
	PredictedRows     string
	PredictedSignals  string
	Cue               string
	hasSIMField       bool
	hasOtherField     bool
}

type draftStats struct {
	valid            int
	invalid          int
	proposalsWritten int
}

// CheckDrafts validates an auto-drafts JSONL buffer without opening brain.db or
// metrics.db. When class is empty, all known draft kinds are accepted and
// validated against their structural, field, size, and redaction constraints.
func CheckDrafts(class string, data []byte) DraftCheckReport {
	rep := DraftCheckReport{OK: true, Class: class, Issues: []DraftCheckIssue{}}
	var manifest *simManifest
	nonEmpty := 0
	for i, raw := range strings.Split(string(data), "\n") {
		lineNum := i + 1
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		nonEmpty++
		if nonEmpty > maxDraftLines {
			rep.Invalid++
			rep.Total++
			rep.OK = false
			rep.Issues = append(rep.Issues, DraftCheckIssue{Line: lineNum, Reason: fmt.Sprintf("over %d draft lines; remainder refused", maxDraftLines)})
			break
		}
		rep.Total++
		if err := checkOneDraftLine(class, line, &manifest); err != nil {
			rep.Invalid++
			rep.OK = false
			rep.Issues = append(rep.Issues, DraftCheckIssue{Line: lineNum, Reason: oneLine(redact.Redact(err.Error()))})
			continue
		}
		rep.Valid++
	}
	return rep
}

func checkOneDraftLine(class, line string, manifest **simManifest) error {
	d, err := parseAndValidateDraft(line)
	if err != nil {
		return err
	}
	if merr, handled := validateSIMManifestEntry(class, class == "", d, manifest); handled {
		return merr
	}
	return validateDraftLineStoreFree(class, d)
}

// processDraftLinesStats validates each JSONL line from a worker's
// auto-drafts.jsonl and writes valid memory, feedback and proposal records with
// provenance "derived" (§ Drafts, D8, D39). Invalid lines become report
// findings and are never stored. At most one valid sim_manifest and the
// valid/invalid line counts are returned.
func (r *run) processDraftLinesStats(root, class string, data []byte) ([]Finding, *simManifest, draftStats) {
	var out []Finding
	var manifest *simManifest
	var stats draftStats
	lines := strings.Split(string(data), "\n")
	nonEmpty := 0
	for i, raw := range lines {
		lineNum := i + 1
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		nonEmpty++
		if nonEmpty > maxDraftLines {
			stats.invalid++
			out = append(out, Finding{"draft", "invalid", class, fmt.Sprintf("line %d: over %d draft lines; remainder refused", lineNum, maxDraftLines)})
			break
		}
		d, err := parseAndValidateDraft(line)
		if err != nil {
			stats.invalid++
			out = append(out, Finding{"draft", "invalid", class, fmt.Sprintf("line %d: %s", lineNum, oneLine(redact.Redact(err.Error())))})
			continue
		}
		if mf, handled := handleSIMManifestDraft(class, lineNum, d, &manifest); handled {
			if mf.Check != "" {
				stats.invalid++
				out = append(out, mf)
			} else {
				stats.valid++
			}
			continue
		}
		f, err := r.applyDraftLineWithStats(root, class, d, &stats)
		if err != nil {
			stats.invalid++
			out = append(out, Finding{"draft", "invalid", class, fmt.Sprintf("line %d: %s", lineNum, oneLine(redact.Redact(err.Error())))})
			continue
		}
		stats.valid++
		if f.Check != "" {
			out = append(out, f)
		}
	}
	return out, manifest, stats
}

func parseAndValidateDraft(line string) (draftLine, error) {
	if len(line) > draftMaxBytes {
		return draftLine{}, errors.New("draft line is over 4 KiB")
	}
	if !utf8.ValidString(line) {
		return draftLine{}, errors.New("draft line is not valid UTF-8")
	}
	if redact.Redact(line) != line || redact.RedactJSONL(line+"\n") != line+"\n" {
		return draftLine{}, errors.New("draft line refused by redactor")
	}
	d, err := decodeDraftObject(line)
	if err != nil {
		return draftLine{}, err
	}
	if redactorRefusesDraft(d) {
		return draftLine{}, errors.New("draft field refused by redactor")
	}
	if hasControlDraftMeta(d) {
		return draftLine{}, errors.New("draft metadata contains control characters")
	}
	if err := validateDraftKindFields(d); err != nil {
		return draftLine{}, err
	}
	return d, nil
}

func redactorRefusesDraft(d draftLine) bool {
	for _, fld := range []string{
		d.Kind, d.Action, d.ID, d.Target, d.Title, d.Body, d.Quote,
		d.MemoryType, d.Scope, d.Sessions, d.SignalID, d.ReportDate,
		d.ActionScope, d.RecommendedAction, d.ProblemID, d.RootCause,
		d.MechanismClass, d.Rationale, d.PredictedRows, d.PredictedSignals, d.Cue,
	} {
		if redact.Redact(fld) != fld {
			return true
		}
	}
	return false
}

func hasControlDraftMeta(d draftLine) bool {
	for _, fld := range []string{
		d.ID, d.Title, d.MemoryType, d.Scope, d.Sessions,
		d.SignalID, d.ReportDate, d.ActionScope, d.RecommendedAction,
		d.ProblemID, d.RootCause, d.MechanismClass, d.Rationale,
		d.PredictedRows, d.PredictedSignals, d.Cue,
	} {
		if hasControlRune(fld) {
			return true
		}
	}
	return false
}

// decodeDraftObject reads one JSON object key by key, refusing repeated keys,
// unknown or case-folded keys, null or non-string values, and trailing tokens.
func decodeDraftObject(line string) (draftLine, error) {
	var d draftLine
	dec := json.NewDecoder(bytes.NewReader([]byte(line)))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return d, errors.New("not a JSON object")
	}
	seen := map[string]bool{}
	for dec.More() {
		t, err := dec.Token()
		if err != nil {
			return d, errors.New("malformed JSON draft line")
		}
		key, ok := t.(string)
		if !ok || seen[key] {
			return d, fmt.Errorf("duplicate or invalid key %q", key)
		}
		seen[key] = true
		var val *string
		if err := dec.Decode(&val); err != nil || val == nil {
			return d, fmt.Errorf("key %q must be a string", key)
		}
		if err := setDraftField(&d, key, *val); err != nil {
			return d, err
		}
	}
	if _, err := dec.Token(); err != nil {
		return d, errors.New("malformed JSON draft line")
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return d, errors.New("trailing data after JSON object")
	}
	return d, nil
}

func setDraftField(d *draftLine, key, val string) error {
	if setSIMDraftField(d, key, val) {
		return nil
	}
	switch key {
	case "kind":
		d.Kind = val
		return nil
	case "action":
		d.Action = val
	case "id":
		d.ID = val
	case "target":
		d.Target = val
	case "title":
		d.Title = val
	case "body":
		d.Body = val
	case "quote":
		d.Quote = val
	case "memory_type":
		d.MemoryType = val
	case "scope":
		d.Scope = val
	case "sessions":
		d.Sessions = val
	case "signal_id":
		d.SignalID = val
	case "report_date":
		d.ReportDate = val
	case "action_scope":
		d.ActionScope = val
	case "recommended_action":
		d.RecommendedAction = val
	default:
		return fmt.Errorf("unknown key %q", key)
	}
	d.hasOtherField = true
	return nil
}

func (r *run) applyDraftLineWithStats(root, class string, d draftLine, stats *draftStats) (Finding, error) {
	if err := draftAllowedForClass(class, d); err != nil {
		return Finding{}, err
	}
	switch d.Kind {
	case "finding":
		return applyFindingDraft(class, d)
	case "memory":
		return r.applyMemoryDraft(root, d)
	case "feedback":
		return r.applyFeedbackDraft(root, class, d)
	case "proposal":
		return r.applyProposalDraft(root, class, d, stats)
	default:
		return Finding{}, fmt.Errorf("unknown draft kind %q", d.Kind)
	}
}

func draftAllowedForClass(class string, d draftLine) error {
	switch d.Kind {
	case "finding":
		return nil
	case "memory":
		switch class {
		case ClassMemoryConsolidation:
			return nil
		case ClassMemoryCandidates:
			if d.Action != "add" {
				return fmt.Errorf("memory action %q is not allowed in class %q", d.Action, class)
			}
			return nil
		default:
			return fmt.Errorf("memory draft is not allowed in class %q", class)
		}
	case "feedback":
		if class != ClassRetroLite {
			return fmt.Errorf("feedback draft is not allowed in class %q", class)
		}
		return nil
	case "proposal":
		if class == ClassMemoryCandidates {
			return fmt.Errorf("proposal draft is not allowed in class %q", class)
		}
		return nil
	default:
		return fmt.Errorf("unknown draft kind %q", d.Kind)
	}
}

func applyFindingDraft(class string, d draftLine) (Finding, error) {
	if d.Action != "" || d.ID != "" || d.Target != "" || d.Title != "" || d.MemoryType != "" || d.Scope != "" || d.Sessions != "" || hasProposalMetaFields(d) {
		return Finding{}, errors.New("finding draft takes only body and quote")
	}
	if strings.TrimSpace(d.Body) == "" {
		return Finding{}, errors.New("finding draft body is empty")
	}
	if !hasValidDraftBodyText(d.Body, true) {
		return Finding{}, errors.New("finding draft body holds invalid control characters")
	}
	if d.Quote != "" && !hasValidDraftBodyText(d.Quote, true) {
		return Finding{}, errors.New("finding draft quote holds invalid control characters")
	}
	detail := oneLine(d.Body)
	if strings.TrimSpace(d.Quote) != "" {
		detail += " (quote: " + oneLine(d.Quote) + ")"
	}
	return Finding{"draft", "finding", class, detail}, nil
}

func validateDraftLineStoreFree(class string, d draftLine) error {
	if class != "" {
		if err := draftAllowedForClass(class, d); err != nil {
			return err
		}
	}
	switch d.Kind {
	case "finding":
		_, err := applyFindingDraft(class, d)
		return err
	case "memory":
		_, err := validateMemoryDraftFields(d)
		return err
	case "feedback":
		return validateFeedbackDraftFields(d)
	case "proposal":
		_, err := validateProposalDraftFields(d)
		return err
	default:
		return fmt.Errorf("unknown draft kind %q", d.Kind)
	}
}

func hasValidDraftBodyText(s string, foldCR bool) bool {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	if foldCR {
		s = strings.ReplaceAll(s, "\r", "\n")
	}
	for _, r := range s {
		if r == '\t' || r == '\n' {
			continue
		}
		if isDisallowedDraftRune(r) {
			return false
		}
	}
	return true
}

func validateMemoryDraftFields(d draftLine) ([]string, error) {
	if d.Target != "" || d.Title != "" || d.Quote != "" || hasProposalMetaFields(d) {
		return nil, errors.New("memory draft takes only action, id, body, memory_type, scope and sessions")
	}
	if d.Action != "add" && d.Action != "retire" && d.Action != "merge" {
		return nil, fmt.Errorf("memory draft action must be add, retire or merge, not %q", d.Action)
	}
	if d.Scope != "" && d.Scope != "project" && d.Scope != "global" {
		return nil, fmt.Errorf("memory scope must be project or global, not %q", d.Scope)
	}
	if d.Scope == "global" && (d.Action == "retire" || d.Action == "merge") {
		return nil, fmt.Errorf("global memory cannot be %sd via draft", d.Action)
	}
	slug := strings.TrimPrefix(strings.TrimSpace(d.ID), "MEMORY-")
	if !brain.IsValidMemorySlug(slug) {
		return nil, fmt.Errorf("memory draft id must match ^[a-z0-9][a-z0-9-]{0,63}$, not %q", d.ID)
	}
	if d.MemoryType != "" {
		if _, err := brain.NormalizeMemoryType(d.MemoryType); err != nil {
			return nil, err
		}
	}
	if !hasValidDraftBodyText(d.Body, false) {
		return nil, errors.New("memory draft body holds invalid control characters")
	}
	return splitDraftSessions(d.Sessions), nil
}

func splitDraftSessions(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var sessions []string
	for _, s := range strings.Split(raw, ",") {
		if s = strings.TrimSpace(s); s != "" {
			sessions = append(sessions, s)
		}
	}
	return sessions
}

func (r *run) applyMemoryDraft(root string, d draftLine) (Finding, error) {
	sessions, err := validateMemoryDraftFields(d)
	if err != nil {
		return Finding{}, err
	}
	isGlobal := d.Scope == "global" || root == "" || root == globalWorkspace
	if isGlobal && (d.Action == "retire" || d.Action == "merge") {
		return Finding{}, fmt.Errorf("global memory cannot be %sd via draft", d.Action)
	}
	bo := brain.Options{Home: r.o.Home, Dir: root, Global: isGlobal, Now: r.o.Now}
	opts := brain.MemoryDraftOptions{Type: d.MemoryType, EvidenceCount: 1, SourceSessions: sessions}
	_, err = brain.MemoryDraftWithOptions(bo, d.Action, d.ID, d.Body, opts)
	return Finding{}, err
}

func validateFeedbackDraftFields(d draftLine) error {
	if d.Action != "" || d.ID != "" || d.Target != "" || d.Title != "" || d.MemoryType != "" || d.Scope != "" || d.Sessions != "" || hasProposalMetaFields(d) {
		return errors.New("feedback draft takes only body and quote")
	}
	if !hasValidDraftBodyText(d.Body, false) {
		return errors.New("feedback draft body holds invalid control characters")
	}
	if d.Quote != "" && !hasValidDraftBodyText(d.Quote, false) {
		return errors.New("feedback draft quote holds invalid control characters")
	}
	return nil
}

func (r *run) applyFeedbackDraft(root, class string, d draftLine) (Finding, error) {
	if err := validateFeedbackDraftFields(d); err != nil {
		return Finding{}, err
	}
	first, _, _ := strings.Cut(strings.TrimSpace(d.Body), "\n")
	title := oneLine(strings.TrimSpace(first))
	for len(title) > 120 {
		_, size := utf8.DecodeLastRuneInString(title)
		title = title[:len(title)-size]
	}
	if title == "" {
		title = "derived feedback (" + class + ")"
	}
	body := strings.TrimSpace(d.Body)
	if strings.TrimSpace(d.Quote) != "" {
		body += "\n\nQuote: " + strings.TrimSpace(d.Quote)
	}
	g := brain.Options{Home: r.o.Home, Global: true, Now: r.o.Now}
	_, err := brain.Add(g, brain.AddInput{
		Kind: "feedback", Title: title, Project: root, Provenance: "derived", Body: strings.NewReader(body),
	})
	return Finding{}, err
}

func validateProposalDraftFields(d draftLine) (string, error) {
	if d.Action != "" || d.ID != "" || d.Quote != "" || d.MemoryType != "" || d.Scope != "" || d.Sessions != "" {
		return "", errors.New("proposal draft takes only target, title, body, signal_id, report_date, action_scope and recommended_action")
	}
	if d.Target != "project" && d.Target != "harness" {
		return "", fmt.Errorf("proposal target must be project or harness, not %q", d.Target)
	}
	if err := validateProposalDraftMeta(d); err != nil {
		return "", err
	}
	if !hasValidDraftBodyText(d.Body, true) {
		return "", errors.New("proposal draft body holds invalid control characters")
	}
	title := oneLine(strings.TrimSpace(d.Title))
	if title == "" {
		return "", errors.New("proposal title is empty")
	}
	if hasControlRune(title) || len(title) > draftMaxTitleB {
		return "", fmt.Errorf("proposal title is invalid or over %d bytes", draftMaxTitleB)
	}
	return title, nil
}

func (r *run) applyProposalDraft(root, class string, d draftLine, stats *draftStats) (Finding, error) {
	title, err := validateProposalDraftFields(d)
	if err != nil {
		return Finding{}, err
	}
	prefix := "Auto, " + d.Target + " — "
	if !strings.HasPrefix(title, prefix) {
		title = prefix + title
	}
	meta := formatProposalDraftMeta(d)
	body := fmt.Sprintf("Target: %s\nClass: %s\nProvenance: derived\n%s\n%s", d.Target, class, meta, indentProposalBody(d.Body))
	_, created, err := r.upsertProposal(proposalSpec{
		Project: r.resolveProposalDraftProject(root, d), Title: title, Body: body, UpdateBody: d.Body, ReportDate: d.ReportDate, Derived: true,
	})
	if err != nil {
		return Finding{}, err
	}
	if created {
		r.st.OpenAsks++
		if stats != nil {
			stats.proposalsWritten++
		}
	}
	return Finding{}, nil
}

func (r *run) resolveProposalDraftProject(root string, d draftLine) string {
	if d.Target == "harness" {
		if r.o.Repo != "" {
			return r.o.Repo
		}
		return globalWorkspace
	}
	if d.Target == "project" && !r.isHarnessCheckout(root) && hasGlobalSignal(d) {
		if r.o.Repo != "" {
			return r.o.Repo
		}
		return globalWorkspace
	}
	return root
}

func hasGlobalSignal(d draftLine) bool {
	if strings.HasPrefix(d.SignalID, "sig:global:") {
		return true
	}
	for _, fld := range strings.FieldsFunc(d.Title+"\n"+d.Body, isSignalTokenSep) {
		if isValidSignalID(fld) && strings.HasPrefix(fld, "sig:global:") {
			return true
		}
	}
	return false
}

func indentProposalBody(s string) string {
	s = strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(strings.TrimSpace(s))
	return "    " + strings.ReplaceAll(s, "\n", "\n    ")
}
