package check

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/kesokaj/fyr/internal/brain"
)

var (
	bugFixSectionRe        = regexp.MustCompile(`(?i)^(?:#{2,6}\s+fix\b|(?:[-*+]\s+)?\*\*fix\b)`)
	bugPreventionSectionRe = regexp.MustCompile(`(?i)^(?:#{2,6}\s+(?:prevention|graduation)\b|(?:[-*+]\s+)?\*\*(?:prevention|graduation)\b)`)
	bugTestCitationRe      = regexp.MustCompile(`\bTest[A-Z][A-Za-z0-9_]*(?:/[A-Za-z0-9_.-]+)*`)
)

type bugTestRef struct {
	name string
	line int
}

// bugTrailRule validates graduated bug records (`Kind == "bug" && Status == "graduated"`):
// each must document a Fix section/label, a Prevention or Graduation section/label,
// and (when the repo has tracked Go tests) cite at least one existing Go Test*
// symbol with zero missing or renamed cited Test* symbols.
func (k *checker) bugTrailRule(recs []brain.Record) []Finding {
	hasTests := k.hasTrackedGoTests()
	var out []Finding
	for _, r := range recs {
		if r.Kind != "bug" || r.Status != "graduated" {
			continue
		}
		out = append(out, k.bugTrailCheckRecord(r, hasTests)...)
	}
	return out
}

func (k *checker) bugTrailCheckRecord(r brain.Record, hasTests bool) []Finding {
	hasFix, hasPrevention := bugTrailInspectSections(r.Body)
	var out []Finding
	if !hasFix {
		out = append(out, Finding{
			Where: r.ID,
			Rule:  "bug-trail",
			Text:  "graduated bug lacks a Fix section or label",
		})
	}
	if !hasPrevention {
		out = append(out, Finding{
			Where: r.ID,
			Rule:  "bug-trail",
			Text:  "graduated bug lacks a Prevention or Graduation section or label",
		})
	}
	if hasTests {
		out = append(out, k.bugTrailCheckTests(r)...)
	}
	return out
}

func bugTrailInspectSections(body string) (hasFix, hasPrevention bool) {
	unfenced(body, func(_ int, l string) bool {
		trimmed := strings.TrimSpace(l)
		if !hasFix && bugFixSectionRe.MatchString(trimmed) {
			hasFix = true
		}
		if !hasPrevention && bugPreventionSectionRe.MatchString(trimmed) {
			hasPrevention = true
		}
		return !(hasFix && hasPrevention)
	})
	return hasFix, hasPrevention
}

func (k *checker) bugTrailCheckTests(r brain.Record) []Finding {
	refs := bugTrailExtractTests(r.Body)
	var out []Finding
	existing := 0
	for _, ref := range refs {
		if k.testDeclared(ref.name) {
			existing++
			continue
		}
		out = append(out, Finding{
			Where: r.ID,
			Line:  ref.line,
			Rule:  "bug-trail",
			Text:  fmt.Sprintf("cited test `%s` not found in tracked *_test.go", ref.name),
		})
	}
	if existing == 0 && len(out) == 0 {
		out = append(out, Finding{
			Where: r.ID,
			Rule:  "bug-trail",
			Text:  "graduated bug cites no existing Go Test* symbol",
		})
	}
	return out
}

func bugTrailExtractTests(body string) []bugTestRef {
	seen := map[string]bool{}
	var refs []bugTestRef
	for i, rawLine := range strings.Split(body, "\n") {
		line := strings.TrimSuffix(rawLine, "\r")
		clean := placeholderRe.ReplaceAllString(line, "")
		for _, m := range bugTestCitationRe.FindAllStringIndex(clean, -1) {
			if m[0] > 0 && clean[m[0]-1] == '/' {
				continue
			}
			if m[1] < len(clean) && clean[m[1]] == '*' && (m[0] == 0 || clean[m[0]-1] != '*') {
				continue
			}
			name, _, _ := strings.Cut(clean[m[0]:m[1]], "/")
			if seen[name] {
				continue
			}
			seen[name] = true
			refs = append(refs, bugTestRef{name: name, line: i + 1})
		}
	}
	return refs
}
