package fyr_test

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/kesokaj/fyr/internal/redact"
)

var frontmatterStopwords = map[string]bool{
	"about": true, "after": true, "all": true, "also": true, "and": true, "any": true,
	"are": true, "before": true, "between": true, "both": true, "but": true, "can": true,
	"during": true, "each": true, "first": true, "for": true, "from": true, "fyr": true,
	"has": true, "have": true, "how": true, "into": true, "its": true, "just": true,
	"load": true, "may": true, "more": true, "most": true, "new": true, "not": true,
	"off": true, "one": true, "only": true, "other": true, "our": true, "out": true,
	"over": true, "own": true, "per": true, "run": true, "runs": true, "same": true,
	"such": true, "than": true, "that": true, "the": true, "then": true, "this": true,
	"through": true, "too": true, "under": true, "use": true, "using": true, "very": true,
	"via": true, "what": true, "when": true, "where": true, "which": true, "who": true,
	"why": true, "with": true, "without": true, "you": true, "your": true,
}

func skillDescKeywords(desc string) map[string]bool {
	words := strings.FieldsFunc(strings.ToLower(desc), func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < '0' || r > '9')
	})
	out := make(map[string]bool, len(words))
	for _, w := range words {
		if len(w) < 3 || frontmatterStopwords[w] {
			continue
		}
		out[w] = true
	}
	return out
}

func findSkillDescOverlaps(descs map[string]string, minShared int) []string {
	names := make([]string, 0, len(descs))
	kw := make(map[string]map[string]bool, len(descs))
	for name, desc := range descs {
		names = append(names, name)
		kw[name] = skillDescKeywords(desc)
	}
	sort.Strings(names)
	var pairs []string
	for i := 0; i < len(names); i++ {
		for j := i + 1; j < len(names); j++ {
			a, b := names[i], names[j]
			var shared []string
			for tok := range kw[a] {
				if kw[b][tok] {
					shared = append(shared, tok)
				}
			}
			if len(shared) >= minShared {
				sort.Strings(shared)
				pairs = append(pairs, a+" <-> "+b+" ("+strings.Join(shared, ", ")+")")
			}
		}
	}
	return pairs
}

// TestV910SkillDietBudget pins Phase 17 (WS6c: F-041 golang diet, F-044
// prompt-tax diet for the six >20 KB skills, R7 single-handoff close in
// fyr-feature, and frontmatter keyword deduplication across all skills).
func TestV910SkillDietBudget(t *testing.T) {
	t.Parallel()
	const (
		maxDietBytes    = 13 * 1024 // 13,312 B per trimmed skill
		maxGolangBytes  = 12 * 1024 // 12,288 B for golang SKILL.md
		baselineSix     = 141567    // 26094+25499+23509+23247+22834+20384
		maxCombinedSix  = 106175    // >= 25% byte reduction from baseline
		maxOverlapPairs = 5         // down from 23 pairs sharing >= 2 keywords
	)
	// Must-fail self-check on the overlap detector itself.
	sample := map[string]string{
		"alpha": "React Tailwind web dashboards",
		"beta":  "Angular UI. Not for React or Tailwind.",
	}
	if got := findSkillDescOverlaps(sample, 2); len(got) != 1 {
		t.Fatalf("overlap detector self-check failed: got %v, want 1 pair", got)
	}

	dietSkills := []string{
		"fyr-feature",
		"frontend-ui-economist",
		"fyr-release",
		"fyr-review",
		"frontend-ui-modern",
		"fyr-retro",
	}
	combined := 0
	for _, name := range dietSkills {
		p := filepath.Join("skills", name, "SKILL.md")
		raw := readSkill(t, p)
		combined += len(raw)
		if len(raw) > maxDietBytes {
			t.Errorf("%s is %d B, want <= %d B (13 KB)", p, len(raw), maxDietBytes)
		}
		refs, err := filepath.Glob(filepath.Join("skills", name, "references", "*.md"))
		if err != nil || len(refs) == 0 {
			t.Errorf("skills/%s/references/*.md missing progressive reference files", name)
			continue
		}
		linkedLocal := false
		for _, r := range refs {
			if strings.Contains(raw, "references/"+filepath.Base(r)) {
				linkedLocal = true
				break
			}
		}
		if !linkedLocal {
			t.Errorf("%s must link at least one local references/*.md file", p)
		}
	}
	if combined > maxCombinedSix {
		t.Errorf("combined 6 core SKILL.md bytes = %d B, want <= %d B (>= 25%% reduction from %d B)", combined, maxCombinedSix, baselineSix)
	} else {
		pct := float64(baselineSix-combined) * 100 / float64(baselineSix)
		t.Logf("6 trimmed skills combined: %d B (%.1f%% reduction from %d B)", combined, pct, baselineSix)
	}

	goSkill := readSkill(t, "skills/golang/SKILL.md")
	if len(goSkill) > maxGolangBytes {
		t.Errorf("skills/golang/SKILL.md is %d B, want <= %d B (12 KB)", len(goSkill), maxGolangBytes)
	}
	if !strings.Contains(goSkill, "references/service.md") || !strings.Contains(goSkill, "references/testing.md") {
		t.Errorf("skills/golang/SKILL.md must link to references/service.md and references/testing.md")
	}

	// Verify all 7 core skills open with a concise actionable rule digest right below the H1.
	for _, name := range append(append([]string{}, dietSkills...), "golang") {
		p := filepath.Join("skills", name, "SKILL.md")
		raw := readSkill(t, p)
		_, body, ok := strings.Cut(raw[4:], "\n---\n")
		if !ok {
			t.Fatalf("%s: missing closing frontmatter fence", p)
		}
		lines := strings.Split(strings.TrimSpace(body), "\n")
		if len(lines) < 3 || !strings.HasPrefix(lines[0], "# ") {
			t.Errorf("%s: expected H1 heading at start of body", p)
			continue
		}
		head := strings.TrimSpace(strings.Join(lines[1:min(len(lines), 10)], "\n"))
		if len(head) < 120 || strings.HasPrefix(head, "```") {
			t.Errorf("%s: top-600B rule digest below H1 is missing or starts with a fence (%d B)", p, len(head))
		}
	}

	// PRD.md R7 / D10: single-handoff close in fyr-feature (`change` optional).
	assertSkillTextCases(t, []skillTextCase{{
		name: "fyr-feature-r7-single-handoff",
		path: "skills/fyr-feature/SKILL.md",
		want: []string{"`change` optional", "handoff"},
	}})

	// Frontmatter keyword overlap check across all skills/*/SKILL.md.
	paths, err := filepath.Glob("skills/*/SKILL.md")
	if err != nil || len(paths) == 0 {
		t.Fatalf("glob skills/*/SKILL.md: %v (n=%d)", err, len(paths))
	}
	descs := make(map[string]string, len(paths))
	for _, p := range paths {
		name := filepath.Base(filepath.Dir(p))
		descs[name] = parseSkillFrontmatterDescription(t, p)
	}
	overlaps := findSkillDescOverlaps(descs, 2)
	if len(overlaps) > maxOverlapPairs {
		t.Errorf("found %d skill frontmatter pairs sharing >= 2 keywords (want <= %d):\n  %s",
			len(overlaps), maxOverlapPairs, strings.Join(overlaps, "\n  "))
	} else {
		t.Logf("frontmatter keyword overlap pairs (>= 2 shared): %d (limit <= %d)", len(overlaps), maxOverlapPairs)
	}
}

// TestV910SkillDietNoSecretPatterns pins Round 2 of Phase 17 (broadened across
// every markdown file under skills/ plus the skill test files): no line may
// trip internal/redact or the PEM private-key header check used by fyr gate.
func TestV910SkillDietNoSecretPatterns(t *testing.T) {
	t.Parallel()
	assertSkillsMarkdownNoSecrets(t)
}

// TestSkillAllBudgetAndSecrets enforces byte ceilings across every skill
// directory under skills/*/SKILL.md (keeping tighter caps on the 7 diet-pinned
// skills) and dynamically scans all skills/**/*.md files for secret patterns.
func TestSkillAllBudgetAndSecrets(t *testing.T) {
	t.Parallel()
	assertAllSkillByteCeilings(t)
	assertSkillsMarkdownNoSecrets(t)
}

func checkSkillSizeCeiling(path string, size, ceiling int) error {
	if size > ceiling {
		return fmt.Errorf("%s is %d B, want <= %d B", path, size, ceiling)
	}
	return nil
}

func assertAllSkillByteCeilings(t *testing.T) {
	t.Helper()
	const (
		maxAnySkillBytes = 25 * 1024 // 25,600 B ceiling for all skills/*/SKILL.md
		maxDietBytes     = 13 * 1024 // 13,312 B tighter cap for the 6 trimmed core skills
		maxGolangBytes   = 12 * 1024 // 12,288 B tighter cap for golang
	)
	if err := checkSkillSizeCeiling("sample/SKILL.md", maxAnySkillBytes+1, maxAnySkillBytes); err == nil {
		t.Fatal("checkSkillSizeCeiling self-check failed to reject oversized skill")
	}
	if err := checkSkillSizeCeiling("sample/SKILL.md", maxAnySkillBytes, maxAnySkillBytes); err != nil {
		t.Fatalf("checkSkillSizeCeiling self-check rejected in-budget skill: %v", err)
	}
	caps := map[string]int{
		"fyr-feature":           maxDietBytes,
		"frontend-ui-economist": maxDietBytes,
		"fyr-release":           maxDietBytes,
		"fyr-review":            maxDietBytes,
		"frontend-ui-modern":    maxDietBytes,
		"fyr-retro":             maxDietBytes,
		"golang":                maxGolangBytes,
	}
	entries, err := os.ReadDir("skills")
	if err != nil {
		t.Fatalf("readdir skills: %v", err)
	}
	checked := 0
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		p := filepath.Join("skills", e.Name(), "SKILL.md")
		raw := readSkill(t, p)
		limit := maxAnySkillBytes
		if c, ok := caps[e.Name()]; ok {
			limit = c
		}
		if err := checkSkillSizeCeiling(p, len(raw), limit); err != nil {
			t.Error(err)
		}
		checked++
	}
	if checked < 36 {
		t.Errorf("checked only %d skill directories under skills/, want >= 36", checked)
	}
}

// baselineSkillDocRedactionHits pins pre-existing benign documentation example
// lines in technical reference skills that trip generic keyword redaction
// needles. Vendor-prefix and private-key needles are NEVER allowed in any file,
// and no file may exceed its pinned baseline (0 for all unlisted markdown).
var baselineSkillDocRedactionHits = map[string]int{
	"skills/api-auth-gcp/SKILL.md":                              5,
	"skills/api-auth-gcp/references/go-samples.md":              3,
	"skills/bash/references/testing-linting.md":                 1,
	"skills/cloud-run-deploy/SKILL.md":                          2,
	"skills/data-gcp/SKILL.md":                                  2,
	"skills/data-gcp/references/connect.md":                     1,
	"skills/docker/SKILL.md":                                    1,
	"skills/docker/references/setup.md":                         2,
	"skills/frontend-ui-economist/references/charts.md":         1,
	"skills/frontend-ui-economist/references/token-contract.md": 1,
	"skills/golang/references/service.md":                       2,
	"skills/json-api-style/SKILL.md":                            1,
	"skills/json-api-style/references/json-api-conventions.md":  1,
	"skills/terraform/references/resources-gcp.md":              8,
	"skills/terraform/references/upgrades.md":                   1,
}

var hardVendorClasses = []string{
	"private key",
	"aws access key",
	"aws session key",
	"google api key",
	"google oauth token",
	"google oauth secret",
	"github token",
	"gitlab token",
	"anthropic key",
	"openai key",
	"stripe webhook secret",
	"pypi token",
	"age secret key",
	"digitalocean token",
}

func assertSkillsMarkdownNoSecrets(t *testing.T) {
	t.Helper()
	// Runtime non-constant construction avoids compile-time constant folding into the test binary.
	pemPrefix := strings.Join([]string{"-----", "BEG", "IN ([A-Z0-9 ]+ )?PRIV", "ATE KEY-----"}, "")
	privKeyRe := regexp.MustCompile(pemPrefix)
	hasSecret := func(line string) bool {
		return line != "" && (redact.Redact(line) != line || privKeyRe.MatchString(line))
	}
	// Must-fail self-checks on the detector.
	sampleAssign := strings.Join([]string{"scan for ", "tok", "en=examplevalue"}, "")
	if !hasSecret(sampleAssign) {
		t.Fatal("secret detector self-check failed to flag literal credential assignment")
	}
	sampleAWS := strings.Join([]string{"val ", "AK", "IA", "IOSFODNN7EXAMPLE"}, "")
	if cls, ok := redact.FirstNeedle(sampleAWS); !ok || !slices.Contains(hardVendorClasses, cls) {
		t.Fatalf("hard vendor needle self-check failed: ok=%v cls=%q", ok, cls)
	}
	checked := walkSkillMarkdownFiles(t)
	for _, p := range checked {
		scanSkillFileForSecrets(t, p, privKeyRe, hasSecret)
	}
}

func walkSkillMarkdownFiles(t *testing.T) []string {
	t.Helper()
	checked := []string{"skills_text_test.go", "skills_diet_test.go"}
	err := filepath.WalkDir("skills", func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if !d.IsDir() && strings.HasSuffix(d.Name(), ".md") {
			checked = append(checked, filepath.ToSlash(path))
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk skills markdown: %v", err)
	}
	if len(checked) < 38 {
		t.Fatalf("dynamic skills markdown walk found only %d files", len(checked))
	}
	return checked
}

func scanSkillFileForSecrets(t *testing.T, p string, privKeyRe *regexp.Regexp, hasSecret func(string) bool) {
	t.Helper()
	hits := 0
	var firstHit string
	for i, line := range strings.Split(readSkill(t, p), "\n") {
		if privKeyRe.MatchString(line) {
			t.Errorf("%s:%d matched PEM private key header", p, i+1)
			continue
		}
		if cls, ok := redact.FirstNeedle(line); ok && slices.Contains(hardVendorClasses, cls) {
			t.Errorf("%s:%d matched hard vendor class %q", p, i+1, cls)
			continue
		}
		if hasSecret(line) {
			hits++
			if firstHit == "" {
				firstHit = fmt.Sprintf("%s:%d: %s", p, i+1, strings.TrimSpace(line))
			}
		}
	}
	if limit := baselineSkillDocRedactionHits[p]; hits > limit {
		t.Errorf("%s has %d redaction hits (ratchet limit %d); first hit: %s", p, hits, limit, firstHit)
	}
}
