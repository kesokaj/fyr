package vet

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// IntentMode is one of the 9 deterministic turn intents classified by ClassifyIntent.
type IntentMode string

const (
	IntentApproval   IntentMode = "APPROVAL"
	IntentCorrection IntentMode = "CORRECTION"
	IntentQuestion   IntentMode = "QUESTION"
	IntentTrivial    IntentMode = "TRIVIAL"
	IntentTask       IntentMode = "TASK"
	IntentBug        IntentMode = "BUG"
	IntentFeature    IntentMode = "FEATURE"
	IntentReview     IntentMode = "REVIEW"
	IntentRelease    IntentMode = "RELEASE"
)

// VetGate is the execution gate assigned by prompt vetting.
type VetGate string

const (
	GatePassThrough      VetGate = "PASS_THROUGH"
	GateEnrichAndProceed VetGate = "ENRICH_AND_PROCEED"
	GateVetFirst         VetGate = "VET_FIRST"
)

// MaxSkillDigestBytes caps per-skill digest bytes in pre-invocation output.
const MaxSkillDigestBytes = 600

// SkillMeta describes a harness skill candidate for pre-invocation prefetching.
type SkillMeta struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Path        string `json:"path"`
	Digest      string `json:"digest"`
	Reason      string `json:"reason,omitempty"`
}

// MatchedRecord is a project or global record (MEMORY-*, BUG-*, ADR-*, PLAN-*)
// matched for the current turn.
type MatchedRecord struct {
	ID         string  `json:"id"`
	Kind       string  `json:"kind"`
	Status     string  `json:"status,omitempty"`
	Title      string  `json:"title"`
	Provenance string  `json:"provenance,omitempty"`
	Body       string  `json:"body,omitempty"`
	StaleTag   string  `json:"staleTag,omitempty"`
	MemoryKind string  `json:"memoryKind,omitempty"`
	Validity   float64 `json:"validity,omitempty"`
	Global     bool    `json:"global,omitempty"`
}

// TurnBrainContext holds full-body memories, open bug prevention rules, ADR
// constraints, active plan phase, and detected conflicts for a turn.
type TurnBrainContext struct {
	Memories   []MatchedRecord `json:"memories,omitempty"`
	Bugs       []MatchedRecord `json:"bugs,omitempty"`
	ADRs       []MatchedRecord `json:"adrs,omitempty"`
	ActivePlan *MatchedRecord  `json:"activePlan,omitempty"`
	Conflicts  []string        `json:"conflicts,omitempty"`
}

// SliceResult holds the AST slice capsule and metadata for prompt vetting.
type SliceResult struct {
	Capsule        string         `json:"capsule,omitempty"`
	Pivots         int            `json:"pivots,omitempty"`
	SymbolHits     int            `json:"symbolHits,omitempty"`
	Files          []string       `json:"files,omitempty"`
	Confident      bool           `json:"confident,omitempty"`
	PkgCommunities map[string]int `json:"pkgCommunities,omitempty"`
}

// Result is the structured output of prompt vetting and turn envelope assembly.
type Result struct {
	Intent              IntentMode      `json:"intent"`
	Gate                VetGate         `json:"gate"`
	Score               int             `json:"score"`
	Bypassed            bool            `json:"bypassed,omitempty"`
	SessionModel        string          `json:"sessionModel,omitempty"`
	SessionModelDisplay string          `json:"sessionModelDisplay,omitempty"`
	SessionThinking     string          `json:"sessionThinking,omitempty"`
	Route               string          `json:"route,omitempty"`
	PriorTurnContext    string          `json:"priorTurnContext,omitempty"`
	TargetFiles         []string        `json:"targetFiles,omitempty"`
	SuggestedVerify     string          `json:"suggestedVerify,omitempty"`
	ImprovedPrompt      string          `json:"improvedPrompt,omitempty"`
	Subtasks            []SubtaskSlice  `json:"subtasks,omitempty"`
	CarriedFromTurn     int             `json:"carriedFromTurn,omitempty"`
	PresentAnchors      []string        `json:"presentAnchors,omitempty"`
	MissingAnchors      []string        `json:"missingAnchors,omitempty"`
	Skills              []SkillMeta     `json:"skills,omitempty"`
	SecurityRequired    bool            `json:"securityRequired,omitempty"`
	MatchedRecords      []MatchedRecord `json:"matchedRecords,omitempty"`
	Conflicts           []string        `json:"conflicts,omitempty"`
	FenceBoundary       string          `json:"fenceBoundary,omitempty"`
	UserMarkdownBanner  string          `json:"userMarkdownBanner"`
	TurnContract        string          `json:"turnContract"`
	SystemMessage       string          `json:"systemMessage,omitempty"`
}

var (
	// FilePathRe matches file and directory paths mentioned in prompts.
	FilePathRe = regexp.MustCompile(`(?:^|[\s` + "`" + `'\"(]|\./)(?:cmd|internal|skills|rules|context|agents|docker|\.agents|scripts|pkg|web|ui|src|docs|test|tests|api|app|lib)/(?:[A-Za-z0-9_.-]+/)*[A-Za-z0-9_.-]+|(?:[A-Za-z0-9_.-]+/)*[A-Za-z0-9_-]+\.(?:go|ts|tsx|js|jsx|py|sh|md|sql|json|yaml|yml|toml|css|html|svg|proto|txt)\b|\b(?:Dockerfile|Makefile)\b`)
	// IdentExprRe matches code identifiers (backticked, camelCase, snake_case, pkg.Sym).
	IdentExprRe = regexp.MustCompile("`[^`]+`|\\b[A-Z][A-Za-z0-9]+\\.[A-Za-z0-9_]+\\b|\\b[a-z]+[A-Z][A-Za-z0-9_]*\\b|\\b[A-Z][a-z0-9]+[A-Z][A-Za-z0-9_]*\\b|\\b[a-z0-9]+_[a-z0-9_]+\\b")
	flagOrRange = regexp.MustCompile(`--[a-z][a-z0-9-]*|:\d+(?:-\d+)?\b|\b(?:func|type|struct|interface|return|error|panic|nil|exit)\b`)
)

// Directive computes the ordered pre-invocation directive label for res.
func Directive(res Result) string {
	if res.Gate == GatePassThrough {
		return "PASS_THROUGH"
	}
	if len(res.Subtasks) >= minSubtaskSlices {
		return "COORDINATE_SUBTASKS"
	}
	switch res.Intent {
	case IntentQuestion:
		return "ANSWER_ONLY"
	case IntentCorrection:
		return "CORRECTION"
	default:
		return "ENRICH_AND_PROCEED"
	}
}

// EvaluateAnchors checks the 6 prompt anchors (target, goal, scope,
// inputs_outputs, constraints, verification) and returns present and missing lists.
func EvaluateAnchors(prompt string, slice SliceResult, brainCtx TurnBrainContext) ([]string, []string) {
	p := strings.TrimSpace(prompt)
	low := strings.ToLower(p)
	sliceConfident := slice.Confident || slice.Pivots > 0
	hasTarget := (sliceConfident && (slice.SymbolHits > 0 || len(slice.Files) > 0)) || slice.Pivots > 0 ||
		FilePathRe.MatchString(p) || IdentExprRe.MatchString(p)
	hasGoal := len(strings.Fields(p)) >= 3
	hasScope := (sliceConfident && len(slice.Files) > 0) || FilePathRe.MatchString(p) ||
		ContainsAnyWord(low, "only", "in", "package", "file", "module", "phase", "without", "handler", "middleware", "server", "config")
	hasIO := flagOrRange.MatchString(p) || strings.ContainsAny(p, "()`[]{}") ||
		ContainsAnyWord(low, "flag", "json", "input", "output", "returns", "returning", "error", "repro", "expect", "command", "stdin", "stdout", "status", "http", "endpoint", "response", "request", "timeout", "retry", "csv", "yaml", "xml", "exit", "format", "formatting", "pagination")
	hasConstraints := len(brainCtx.Conflicts) == 0 && (len(brainCtx.ADRs) > 0 || len(brainCtx.Memories) > 0 ||
		ContainsAnyWord(low, "adr", "prd", "bug", "ms", "bytes", "tokens", "stdlib", "limit", "budget", "never", "must", "approvals"))
	hasVerify := ContainsAnyWord(low, "test", "tests", "verify", "expect", "benchmark", "repro", "check", "pass")

	checks := []struct {
		name string
		ok   bool
	}{
		{"target", hasTarget}, {"goal", hasGoal}, {"scope", hasScope},
		{"inputs_outputs", hasIO}, {"constraints", hasConstraints}, {"verification", hasVerify},
	}
	var present, missing []string
	for _, c := range checks {
		if c.ok {
			present = append(present, c.name)
		} else {
			missing = append(missing, c.name)
		}
	}
	return present, missing
}

// VetPromptCoreWithHistory executes deterministic vetting using prior turn
// history and recent skill suggestions.
func VetPromptCoreWithHistory(
	prompt string,
	intent IntentMode,
	slice SliceResult,
	brainCtx TurnBrainContext,
	catalog []SkillMeta,
	prev *HistoryRow,
	recentSkills map[string]bool,
	recentPivots []string,
) Result {
	trimmed := StripSandboxPreamble(strings.TrimSpace(prompt))
	cleanPrompt := strings.TrimSpace(strings.TrimPrefix(trimmed, "!"))
	if intent == "" {
		intent = ClassifyIntent(cleanPrompt, slice.SymbolHits)
	}
	conflicts := DetectTurnConflicts(cleanPrompt, brainCtx)
	ctxWithConflicts := brainCtx
	ctxWithConflicts.Conflicts = conflicts
	score, present, missing := ComputeScore(cleanPrompt, intent, slice, ctxWithConflicts, prev)
	carriedFrom, files := resolveCarryAndFiles(cleanPrompt, intent, slice, prev)
	skills, secReq := MatchSkills(cleanPrompt, intent, files, catalog)
	skills = FilterSuggestedSkills(skills, files, recentSkills, recentPivots)
	res := Result{
		Intent:           intent,
		Gate:             DecideGate(trimmed, intent, slice, present, conflicts),
		Score:            score,
		CarriedFromTurn:  carriedFrom,
		PresentAnchors:   present,
		MissingAnchors:   missing,
		Skills:           skills,
		SecurityRequired: secReq,
		MatchedRecords:   CollectMatchedRecords(brainCtx),
		Conflicts:        conflicts,
	}
	populateVetDeltas(&res, trimmed, cleanPrompt, slice, files, prev)
	if !res.Bypassed && res.Gate != GatePassThrough {
		res.Subtasks = DecomposeSubtasks(cleanPrompt, intent, slice, files, catalog)
	}
	AttachAdvisoryRoute(cleanPrompt, &res, slice, ctxWithConflicts)
	return res
}

func resolveCarryAndFiles(cleanPrompt string, intent IntentMode, slice SliceResult, prev *HistoryRow) (int, []string) {
	carriedFrom := 0
	if prev != nil && shouldCarryForwardVet(cleanPrompt, intent, slice, prev) {
		carriedFrom = prev.TurnNum
	}
	files := ExtractPromptAndSliceFiles(cleanPrompt, slice.Files)
	if carriedFrom > 0 && len(prev.PivotFiles) > 0 {
		merged := append(append([]string{}, slice.Files...), prev.PivotFiles...)
		files = ExtractPromptAndSliceFiles(cleanPrompt, merged)
	}
	return carriedFrom, files
}

// DecideGate determines whether a turn passes through or enriches and proceeds.
// Blocking VET_FIRST is retired in v11.0.0 (ADR-546).
func DecideGate(rawPrompt string, intent IntentMode, _ SliceResult, _, _ []string) VetGate {
	if rawPrompt == "" || strings.HasPrefix(rawPrompt, "!") {
		return GatePassThrough
	}
	low := strings.ToLower(rawPrompt)
	if strings.HasPrefix(rawPrompt, "/") || strings.HasPrefix(low, "run /") || intent == IntentApproval || intent == IntentTrivial {
		return GatePassThrough
	}
	return GateEnrichAndProceed
}

// DetectTurnConflicts detects active project ADR/PRD invariant violations.
func DetectTurnConflicts(prompt string, brainCtx TurnBrainContext) []string {
	seen := map[string]bool{}
	var out []string
	add := func(c string) {
		if c = strings.Join(strings.Fields(c), " "); c != "" && !seen[c] {
			seen[c] = true
			out = append(out, c)
		}
	}
	for _, c := range brainCtx.Conflicts {
		add(c)
	}
	low := strings.ToLower(prompt)
	for _, adr := range brainCtx.ADRs {
		if c := CheckADRConflict(low, adr); c != "" {
			add(c)
		}
	}
	return out
}

func isActiveConflictRecord(rec MatchedRecord) bool {
	switch strings.ToLower(strings.TrimSpace(rec.Status)) {
	case "", "accepted", "open", "active", "current":
		return true
	default:
		return false
	}
}

// CheckADRConflict reports a conflict string when lowPrompt contains an
// unnegated match for a rejected or forbidden phrase in an active ADR/PRD record.
func CheckADRConflict(lowPrompt string, adr MatchedRecord) string {
	if !isActiveConflictRecord(adr) {
		return ""
	}
	lowPrompt = strings.ToLower(lowPrompt)
	text := strings.ToLower(adr.Title + "\n" + adr.Body)
	safeTitle := strings.Join(strings.Fields(adr.Title), " ")
	for _, line := range strings.Split(text, "\n") {
		if phrase := matchADRConflictLine(lowPrompt, strings.TrimSpace(line)); phrase != "" {
			return fmt.Sprintf("conflicts with %s (%s): %q", adr.ID, safeTitle, phrase)
		}
	}
	return ""
}

func matchADRConflictLine(lowPrompt, line string) string {
	for _, p := range adrConflictPrefixes {
		for off := 0; off < len(line); {
			idx := strings.Index(line[off:], p.prefix)
			if idx < 0 {
				break
			}
			pos := off + idx
			if isLeftWordBoundary(line, pos) {
				if phrase := matchADRConflictRest(lowPrompt, line[pos+len(p.prefix):], p.minWords); phrase != "" {
					return phrase
				}
			}
			off = pos + len(p.prefix)
		}
	}
	return ""
}

func matchADRConflictRest(lowPrompt, rest string, minWords int) string {
	for _, phrase := range extractConflictPhrases(rest, minWords) {
		if phrase != "" && hasUnnegatedPhraseMatch(lowPrompt, phrase) {
			return phrase
		}
	}
	return ""
}

func hasUnnegatedPhraseMatch(lowPrompt, phrase string) bool {
	if phrase == "" {
		return false
	}
	for off := 0; off <= len(lowPrompt)-len(phrase); {
		idx := strings.Index(lowPrompt[off:], phrase)
		if idx < 0 {
			return false
		}
		pos := off + idx
		if end, ok := matchPhraseBounds(lowPrompt, pos, len(phrase)); ok && !isPhraseNegated(lowPrompt, pos, end) {
			return true
		}
		_, sz := utf8.DecodeRuneInString(lowPrompt[pos:])
		off = pos + max(1, sz)
	}
	return false
}

func matchPhraseBounds(s string, pos, n int) (int, bool) {
	if !isLeftWordBoundary(s, pos) {
		return 0, false
	}
	end := pos + n
	if isRightWordBoundary(s, end) {
		return end, true
	}
	if end < len(s) && s[end] == 's' && isRightWordBoundary(s, end+1) {
		return end + 1, true
	}
	return 0, false
}

func isLeftWordBoundary(s string, pos int) bool {
	if pos <= 0 {
		return true
	}
	r, _ := utf8.DecodeLastRuneInString(s[:pos])
	return !isVetWordRune(r)
}

func isRightWordBoundary(s string, end int) bool {
	if end >= len(s) {
		return true
	}
	r, _ := utf8.DecodeRuneInString(s[end:])
	return !isVetWordRune(r)
}

func isVetWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_'
}

func isPhraseNegated(lowPrompt string, pos, end int) bool {
	return hasPrecedingNegation(lowPrompt[:pos]) || hasTrailingNegation(lowPrompt[end:])
}

func trimBeforeClauseBreak(before string) string {
	if idx := strings.LastIndexAny(before, clauseBreakPunct); idx >= 0 {
		before = before[idx+1:]
	}
	for _, sep := range []string{" - ", "--", "->"} {
		if idx := strings.LastIndex(before, sep); idx >= 0 {
			before = before[idx+len(sep):]
		}
	}
	return before
}

func trimAfterClauseBreak(after string) string {
	if idx := strings.IndexAny(after, clauseBreakPunct); idx >= 0 {
		after = after[:idx]
	}
	for _, sep := range []string{" - ", "--", "->"} {
		if idx := strings.Index(after, sep); idx >= 0 {
			after = after[:idx]
		}
	}
	return after
}

func hasPrecedingNegation(before string) bool {
	words := splitClauseTokens(trimBeforeClauseBreak(before))
	const maxWindow = 3
	for i, checked := len(words)-1, 0; i >= 0 && checked < maxWindow; i, checked = i-1, checked+1 {
		if clauseBreakWords[words[i]] {
			return false
		}
		if negationWords[words[i]] {
			return true
		}
	}
	return false
}

func hasTrailingNegation(after string) bool {
	words := splitClauseTokens(trimAfterClauseBreak(after))
	if len(words) < 2 {
		return false
	}
	switch words[0] {
	case "is", "are", "remains", "stays":
		return isTrailingNegTail(words[1:])
	case "must", "should", "shall", "will", "can", "may":
		if words[1] == "not" || words[1] == "never" {
			return isTrailingModalNegTail(words[2:])
		}
		return len(words) >= 3 && words[1] == "be" && isTrailingNegTail(words[2:])
	default:
		return false
	}
}

func isTrailingModalNegTail(tail []string) bool {
	if len(tail) == 0 {
		return true
	}
	if tail[0] == "be" {
		return len(tail) == 1 || trailingAllowedWords[tail[1]]
	}
	return trailingAllowedWords[tail[0]]
}

func isTrailingNegTail(tail []string) bool {
	if len(tail) == 0 {
		return false
	}
	if trailingForbiddenWords[tail[0]] {
		return true
	}
	if tail[0] == "not" || tail[0] == "never" {
		return len(tail) == 1 || trailingAllowedWords[tail[1]]
	}
	return false
}

func splitClauseTokens(s string) []string {
	raw := strings.FieldsFunc(s, func(r rune) bool {
		return !isVetWordRune(r) && r != '-' && r != '\''
	})
	out := make([]string, 0, len(raw))
	for _, tok := range raw {
		if tok = strings.Trim(tok, "-'"); tok != "" {
			out = append(out, tok)
		}
	}
	return out
}

const clauseBreakPunct = ",;.!?:()\n\r[]{}|/"

var negationWords = map[string]bool{
	"no": true, "not": true, "never": true, "non": true, "without": true,
	"forbid": true, "forbids": true, "forbidding": true, "forbidden": true,
	"ban": true, "bans": true, "banning": true, "banned": true,
	"prohibit": true, "prohibits": true, "prohibiting": true, "prohibited": true,
	"disallow": true, "disallows": true, "disallowing": true, "disallowed": true,
	"avoid": true, "avoids": true, "avoiding": true,
	"prevent": true, "prevents": true, "preventing": true,
	"don't": true, "dont": true, "doesn't": true, "doesnt": true,
	"didn't": true, "didnt": true, "cannot": true, "can't": true, "cant": true,
	"won't": true, "wont": true, "mustn't": true, "mustnt": true,
	"shouldn't": true, "shouldnt": true,
}

var clauseBreakWords = map[string]bool{
	"and": true, "but": true, "then": true, "also": true, "yet": true,
	"however": true, "while": true, "whereas": true, "instead": true,
	"because": true, "since": true, "although": true, "though": true,
	"unless": true, "if": true, "so": true, "otherwise": true,
}

var trailingForbiddenWords = map[string]bool{
	"forbidden": true, "prohibited": true, "banned": true,
	"disallowed": true, "rejected": true,
}

var trailingAllowedWords = map[string]bool{
	"allowed": true, "permitted": true, "used": true, "enabled": true,
	"supported": true, "accepted": true, "needed": true, "wanted": true,
}

var adrConflictPrefixes = []struct {
	prefix   string
	minWords int
}{
	{"rejected:", 1},
	{"forbid:", 1},
	{"forbidden:", 1},
	{"banned:", 1},
	{"prohibited:", 1},
	{"forbids ", 2},
	{"do not use ", 2},
	{"must not use ", 2},
	{"never ", 2},
}

func extractConflictPhrases(rest string, minWords int) []string {
	rest = trimConflictRest(rest, minWords)
	var phrases []string
	for _, part := range strings.FieldsFunc(rest, isConflictSep) {
		if cand := cleanConflictCandidate(part, minWords); cand != "" {
			phrases = append(phrases, cand)
		}
	}
	return phrases
}

func trimConflictRest(rest string, minWords int) string {
	if cut := strings.Index(rest, ". "); cut >= 0 {
		rest = rest[:cut]
	}
	if minWords < 2 {
		return rest
	}
	if cut := strings.IndexAny(rest, ".;:()"); cut >= 0 {
		return rest[:cut]
	}
	return rest
}

func isConflictSep(r rune) bool {
	return r == ',' || r == ';' || r == '(' || r == ')' || r == ':'
}

func cleanConflictCandidate(part string, minWords int) string {
	w := strings.Fields(strings.Trim(part, "`*\"'. "))
	if len(w) > 1 && (w[0] == "or" || w[0] == "and") {
		w = w[1:]
	}
	if len(w) < minWords || len(w) > 4 {
		return ""
	}
	if minWords >= 2 && hasConflictPathToken(w) {
		return ""
	}
	cand := strings.Join(w, " ")
	if len(cand) < 4 || stopWordsVet[cand] {
		return ""
	}
	return cand
}

func hasConflictPathToken(words []string) bool {
	return slices.ContainsFunc(words, func(tok string) bool {
		return strings.HasPrefix(tok, ".") || strings.HasPrefix(tok, "~") || strings.Contains(tok, "/")
	})
}

var stopWordsVet = map[string]bool{
	"none": true, "true": true, "false": true, "this": true, "that": true,
	"with": true, "from": true, "into": true, "only": true, "when": true,
	"search": true, "agents": true, "status": true, "record": true, "records": true,
	"memory": true, "metrics": true, "config": true, "files": true, "branch": true,
	"worker": true, "workers": true, "skills": true, "rules": true, "tests": true,
	"check": true, "index": true, "store": true, "hooks": true,
}
