package check

import (
	"fmt"
	"path"
	"path/filepath"
	"regexp"
	"strings"
)

const evalOverfitMaxAnchorGap = 96

// EvalOverfitHit records one anti-eval-overfitting match in a skill Markdown file.
type EvalOverfitHit struct {
	Line    int
	Pattern string
}

type evalOverfitSpan struct {
	label      string
	start, end int
}

var (
	evalOverfitLiteralPhrases = []string{
		"grader expects",
		"deterministic_eval_summary",
		"deterministic_eval_result",
		"eval row check",
		"to pass GUIDE-eval",
	}
	evalOverfitAnchors         = []string{"GUIDE-eval", "eval row"}
	evalOverfitAllowlistedDocs = map[string]bool{
		"skills/VENDORED.md":          true,
		"skills/fyr-auto/SKILL.md":    true,
		"skills/fyr-release/SKILL.md": true,
		"skills/fyr-audit/SKILL.md":   true,
	}
	guideEvalRowIDRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
)

// IsEvalOverfitAllowlisted reports whether relPath is exempt from anti-eval-overfitting
// checks: skills/VENDORED.md, vendored subpaths, and explicit meta-eval skills.
func IsEvalOverfitAllowlisted(relPath string) bool {
	norm := path.Clean(strings.ReplaceAll(strings.TrimSpace(relPath), "\\", "/"))
	norm = strings.TrimPrefix(norm, "./")
	if evalOverfitAllowlistedDocs[norm] {
		return true
	}
	for _, seg := range strings.Split(norm, "/") {
		if seg == "vendor" || seg == "vendored" {
			return true
		}
	}
	return false
}

// ScanSkillEvalOverfit scans lines of relPath for grader-leak phrases and active
// GUIDE-eval.md row IDs paired with "GUIDE-eval" or "eval row" on the same line.
func ScanSkillEvalOverfit(relPath string, lines []string, rowIDs []string) []EvalOverfitHit {
	if IsEvalOverfitAllowlisted(relPath) {
		return nil
	}
	cleanIDs := evalOverfitUniqueStrings(rowIDs)
	var hits []EvalOverfitHit
	for i, line := range lines {
		hits = append(hits, scanEvalOverfitLine(i+1, line, cleanIDs)...)
	}
	return hits
}

func evalOverfitUniqueStrings(in []string) []string {
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		trimmed := strings.TrimSpace(s)
		if trimmed != "" && !seen[trimmed] {
			seen[trimmed] = true
			out = append(out, trimmed)
		}
	}
	return out
}

func scanEvalOverfitLine(lineNum int, rawLine string, rowIDs []string) []EvalOverfitHit {
	low := asciiLower(rawLine)
	var hits []EvalOverfitHit
	for _, phrase := range evalOverfitLiteralPhrases {
		if strings.Contains(low, asciiLower(phrase)) {
			hits = append(hits, EvalOverfitHit{Line: lineNum, Pattern: phrase})
		}
	}
	if len(rowIDs) == 0 {
		return hits
	}
	anchors := evalOverfitAnchorSpans(low)
	if len(anchors) == 0 {
		return hits
	}
	return append(hits, evalOverfitPairedHits(lineNum, low, anchors, rowIDs)...)
}

func asciiLower(s string) string {
	for i := 0; i < len(s); i++ {
		if s[i] >= 'A' && s[i] <= 'Z' {
			buf := []byte(s)
			for j := i; j < len(buf); j++ {
				if buf[j] >= 'A' && buf[j] <= 'Z' {
					buf[j] += 'a' - 'A'
				}
			}
			return string(buf)
		}
	}
	return s
}

func evalOverfitAnchorSpans(lowLine string) []evalOverfitSpan {
	var spans []evalOverfitSpan
	for _, anchor := range evalOverfitAnchors {
		spans = append(spans, evalOverfitBoundedSpans(lowLine, asciiLower(anchor), anchor)...)
	}
	return spans
}

func evalOverfitPairedHits(lineNum int, lowLine string, anchors []evalOverfitSpan, rowIDs []string) []EvalOverfitHit {
	var hits []EvalOverfitHit
	seen := map[string]bool{}
	for _, id := range rowIDs {
		for _, rSpan := range evalOverfitBoundedSpans(lowLine, asciiLower(id), id) {
			for _, aSpan := range anchors {
				key := aSpan.label + "\x00" + id
				if !seen[key] && evalOverfitPairMatches(lowLine, aSpan, rSpan) {
					seen[key] = true
					hits = append(hits, EvalOverfitHit{Line: lineNum, Pattern: aSpan.label + " + " + id})
				}
			}
		}
	}
	return hits
}

func evalOverfitPairMatches(lowLine string, a, r evalOverfitSpan) bool {
	if a.end > r.start && r.end > a.start {
		return false
	}
	betweenStart, betweenEnd := a.end, r.start
	if r.end <= a.start {
		betweenStart, betweenEnd = r.end, a.start
	}
	if betweenEnd-betweenStart > evalOverfitMaxAnchorGap {
		return false
	}
	gapText := lowLine[betweenStart:betweenEnd]
	return !strings.Contains(gapText, ". ") && !strings.Contains(gapText, "; ")
}

func evalOverfitBoundedSpans(haystack, needle, label string) []evalOverfitSpan {
	var spans []evalOverfitSpan
	for off := 0; off+len(needle) <= len(haystack); {
		idx := strings.Index(haystack[off:], needle)
		if idx < 0 {
			break
		}
		start, end := off+idx, off+idx+len(needle)
		leftOK := start == 0 || !isEvalOverfitIDByte(haystack[start-1])
		rightOK := end == len(haystack) || !isEvalOverfitIDByte(haystack[end])
		if leftOK && rightOK {
			spans = append(spans, evalOverfitSpan{label: label, start: start, end: end})
		}
		off = start + 1
	}
	return spans
}

func isEvalOverfitIDByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_' || b == '-'
}

// ExtractGuideEvalRowIDs extracts unique row IDs from the first ID-headed
// Markdown table in GUIDE-eval.md.
func ExtractGuideEvalRowIDs(data []byte) []string {
	return extractGuideEvalRowIDs(data)
}

func extractGuideEvalRowIDs(data []byte) []string {
	lines := splitNormalizedLines(string(data))
	inTable := false
	seen := map[string]bool{}
	var ids []string
	for _, raw := range lines {
		trimmed := strings.TrimSpace(raw)
		if !inTable {
			inTable = isGuideEvalTableHeader(trimmed)
			continue
		}
		if !strings.HasPrefix(trimmed, "|") {
			break
		}
		if isGuideEvalSepRow(trimmed) {
			continue
		}
		first, _, _ := strings.Cut(strings.TrimPrefix(trimmed, "|"), "|")
		id := strings.Trim(strings.TrimSpace(first), "`")
		if guideEvalRowIDRe.MatchString(id) && !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	return ids
}

func isGuideEvalTableHeader(trimmed string) bool {
	if !strings.HasPrefix(trimmed, "|") {
		return false
	}
	first, _, ok := strings.Cut(strings.TrimPrefix(trimmed, "|"), "|")
	return ok && strings.EqualFold(strings.TrimSpace(first), "id")
}

func isGuideEvalSepRow(trimmed string) bool {
	parts := strings.Split(strings.Trim(trimmed, "|"), "|")
	if len(parts) == 0 {
		return false
	}
	for _, cell := range parts {
		if !sepCellRe.MatchString(strings.TrimSpace(cell)) {
			return false
		}
	}
	return true
}

func isSkillVendoredSkip(relPath string, skip []vendoredSkip) bool {
	for _, s := range skip {
		if strings.HasPrefix(relPath, s.prefix) && (!s.fork || relPath != s.prefix+"SKILL.md") {
			return true
		}
	}
	return false
}

func (k *checker) evalOverfitRule() []Finding {
	var rowIDs []string
	if guideData, err := k.readFile(filepath.FromSlash(".agents/eval/GUIDE-eval.md")); err == nil {
		rowIDs = extractGuideEvalRowIDs(guideData)
	}
	skip := k.vendoredSkips()
	isMarked := k.noIndexed()
	var out []Finding
	for _, p := range k.tracked {
		if !strings.HasPrefix(p, "skills/") || !strings.HasSuffix(p, ".md") {
			continue
		}
		if IsEvalOverfitAllowlisted(p) || isMarked(path.Dir(p)) || isSkillVendoredSkip(p, skip) {
			continue
		}
		data, err := k.readFile(filepath.FromSlash(p))
		if err != nil {
			continue
		}
		for _, hit := range ScanSkillEvalOverfit(p, splitNormalizedLines(string(data)), rowIDs) {
			out = append(out, Finding{
				Where: p,
				Line:  hit.Line,
				Rule:  "eval-overfit",
				Text:  fmt.Sprintf("eval-overfit pattern %q in skill prose", hit.Pattern),
			})
		}
	}
	return out
}
