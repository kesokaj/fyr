package harness

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

var (
	skillMDLinkRe = regexp.MustCompile(`\]\(([^)\s]+)\)`)
	// A backticked path: references/x.md inside the skill, or <skill>/references/x.md
	// when one skill points into another; resolved against the file's directory,
	// then the skill's root, then skills/.
	skillTickPathRe = regexp.MustCompile("`((?:\\./)?(?:[a-z0-9-]+/)?(?:references|assets|examples|scripts)/[^`\\s]+)`")
	skillFenceRe    = regexp.MustCompile("(?s)```.*?```")
	skillSpanRe     = regexp.MustCompile("`[^`\n]*`")

	// verbatimForkDocs lists upstream verbatim markdown files retained inside
	// forked skills (skills/VENDORED.md ## Forks) whose links are upstream's own
	// and must not be edited in place. All other markdown files inside forks
	// (SKILL.md and locally authored reference docs) are link-checked.
	verbatimForkDocs = map[string]bool{
		"frontend-slate-ui/references/README.md": true,
	}
)

// TestSkillLinksResolve: every relative link and every backticked
// references/… or assets/… path in a skill's markdown names a file that
// exists. The golang skill once carried about thirty pointers to files that
// were never written (audit 2026-09-30, TS2); a pointer to a missing file
// sends the agent to improvise from memory. Skills vendored verbatim and
// explicit upstream verbatim files inside forks are skipped: their links are
// upstream's, and the fix there is a re-fetch.
func TestSkillLinksResolve(t *testing.T) {
	t.Parallel()
	repo, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	checked, missing := findSkillLinkIssues(t, repo, verbatimForkDocs)
	for _, m := range missing {
		t.Errorf("dangling skill link: %s", m)
	}
	for rel := range verbatimForkDocs {
		if _, err := os.Stat(filepath.Join(repo, "skills", filepath.FromSlash(rel))); err != nil {
			t.Errorf("stale verbatimForkDocs entry %s: %v", rel, err)
		}
		if checked[rel] {
			t.Errorf("upstream verbatim fork doc %s should be excluded from link checks", rel)
		}
	}
	for _, wantChecked := range []string{
		"fyr-triage/references/agent-brief.md",
		"frontend-slate-ui/references/docs/component-catalog.md",
	} {
		if !checked[wantChecked] {
			t.Errorf("locally authored fork reference %s was not link-checked", wantChecked)
		}
	}
}

func findSkillLinkIssues(t *testing.T, repo string, verbatim map[string]bool) (map[string]bool, []string) {
	t.Helper()
	vendored := vendoredSkills(t, repo)
	forks := forkSkills(t, repo)
	skills := filepath.Join(repo, "skills")
	checked := map[string]bool{}
	var missing []string
	err := filepath.WalkDir(skills, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".md") {
			return nil
		}
		rel, _ := filepath.Rel(skills, path)
		relSlash := filepath.ToSlash(rel)
		skill := strings.SplitN(relSlash, "/", 2)[0]
		if shouldSkipSkillDoc(relSlash, skill, vendored, forks, verbatim) {
			return nil
		}
		checked[relSlash] = true
		found, err := checkSkillMarkdownLinks(skills, skill, path, relSlash)
		if err != nil {
			return err
		}
		missing = append(missing, found...)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(missing)
	return checked, missing
}

func shouldSkipSkillDoc(relSlash, skill string, vendored, forks, verbatim map[string]bool) bool {
	if relSlash == "VENDORED.md" {
		return true // the manifest names other skills' files by design
	}
	if isVendoredPath(vendored, relSlash) && !forks[skill] {
		return true // vendored verbatim, a whole skill or a subtree: upstream's links are upstream's
	}
	if forks[skill] {
		// Locally authored docs inside forks (SKILL.md and local references/)
		// are link-checked; only explicit upstream verbatim files are skipped.
		return verbatim[relSlash]
	}
	return vendored[skill]
}

func checkSkillMarkdownLinks(skillsDir, skill, path, relSlash string) ([]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	dir := filepath.Dir(path)
	seen := map[string]bool{}
	var missing []string
	check := func(target string) {
		norm, ok := normalizeSkillLinkTarget(target)
		if !ok || seen[norm] {
			return
		}
		seen[norm] = true
		if !skillTargetExists(dir, filepath.Join(skillsDir, skill), skillsDir, norm) {
			missing = append(missing, relSlash+" → "+norm)
		}
	}
	prose := skillFenceRe.ReplaceAllString(string(data), "")
	// A markdown link inside a code span or fence is an example of the
	// format, not a pointer (`- [Title](file.md) — hook`).
	for _, m := range skillMDLinkRe.FindAllStringSubmatch(skillSpanRe.ReplaceAllString(prose, ""), -1) {
		check(m[1])
	}
	for _, m := range skillTickPathRe.FindAllStringSubmatch(prose, -1) {
		// Only paths that look like a file (have an extension in the last segment).
		if filepath.Ext(m[1]) == "" {
			continue
		}
		check(m[1])
	}
	return missing, nil
}

func normalizeSkillLinkTarget(target string) (string, bool) {
	target = strings.TrimSpace(target)
	switch {
	case target == "", strings.HasPrefix(target, "#"), strings.Contains(target, "://"),
		strings.HasPrefix(target, "mailto:"), strings.ContainsAny(target, "<>*"),
		strings.Contains(target, "$"), strings.Contains(target, "{"):
		return "", false
	}
	if i := strings.IndexByte(target, '#'); i >= 0 {
		target = target[:i]
	}
	return target, target != ""
}

func skillTargetExists(dir, skillDir, skillsDir, target string) bool {
	for _, base := range []string{dir, skillDir, skillsDir} {
		if _, err := os.Stat(filepath.Join(base, target)); err == nil {
			return true
		}
	}
	return false
}

// forkSkills reads VENDORED.md's second table (the forks, under their upstream names
// or a new one, headed "Publisher / author"): their SKILL.md and locally authored
// references are link-checked; only explicit verbatimForkDocs entries are skipped.
func forkSkills(t *testing.T, repo string) map[string]bool {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(repo, "skills", "VENDORED.md"))
	if err != nil {
		t.Fatalf("reading VENDORED.md: %v", err)
	}
	out := map[string]bool{}
	inForks := false
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "|") {
			continue
		}
		if strings.Contains(line, "Publisher / author") {
			inForks = true
			continue
		}
		if strings.Contains(line, "| Source |") {
			inForks = false
			continue
		}
		if !inForks {
			continue
		}
		cell := strings.TrimSpace(strings.Trim(strings.SplitN(line, "|", 3)[1], " `"))
		if cell == "" || strings.HasPrefix(cell, "-") {
			continue
		}
		if info, err := os.Stat(filepath.Join(repo, "skills", cell)); err == nil && info.IsDir() {
			out[cell] = true
		}
	}
	return out
}

func TestSkillLinksResolveChecksLocalForkReferences(t *testing.T) {
	t.Parallel()
	verbatim := map[string]bool{"my-fork/references/README.md": true}
	cases := []struct {
		name        string
		localRef    string
		wantMissing []string
	}{
		{
			name:     "must-fail broken links in locally authored fork refs",
			localRef: "See [skill](../SKILL.md), [broken](missing-target.md), and `references/ghost.md`.\n",
			wantMissing: []string{
				"my-fork/references/local-ref.md → missing-target.md",
				"my-fork/references/local-ref.md → references/ghost.md",
			},
		},
		{
			name:     "must-pass valid links in locally authored fork refs",
			localRef: "See [skill](../SKILL.md) and `references/docs/ok.md`.\n",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			repo := writeForkLinkFixture(t, tc.localRef)
			checked, missing := findSkillLinkIssues(t, repo, verbatim)
			for _, want := range []string{"my-fork/SKILL.md", "my-fork/references/local-ref.md", "my-fork/references/docs/ok.md"} {
				if !checked[want] {
					t.Errorf("expected %s to be checked", want)
				}
			}
			for _, skip := range []string{"my-fork/references/README.md", "verbatim-skill/SKILL.md", "verbatim-skill/references/up.md"} {
				if checked[skip] {
					t.Errorf("expected %s to be skipped", skip)
				}
			}
			if strings.Join(missing, "\n") != strings.Join(tc.wantMissing, "\n") {
				t.Errorf("missing = %v, want %v", missing, tc.wantMissing)
			}
		})
	}
}

func writeForkLinkFixture(t *testing.T, localRefBody string) string {
	t.Helper()
	vendoredMD := strings.Join([]string{
		"# Vendored",
		"",
		"| Skill | Source |",
		"|---|---|",
		"| verbatim-skill | upstream |",
		"",
		"## Forks",
		"",
		"| Skill | Publisher / author | Derived from | Pin | Local changes | License |",
		"|---|---|---|---|---|---|",
		"| my-fork | upstream | github.com/example/upstream | 0123456789abcdef0123456789abcdef01234567 | local refs | MIT |",
	}, "\n")
	files := map[string]string{
		"skills/VENDORED.md":                     vendoredMD,
		"skills/verbatim-skill/SKILL.md":         "See [missing](nope.md)\n",
		"skills/verbatim-skill/references/up.md": "See [missing](nope2.md)\n",
		"skills/my-fork/SKILL.md":                "See [local](references/local-ref.md)\n",
		"skills/my-fork/references/README.md":    "See [Contributing](CONTRIBUTING.md)\n",
		"skills/my-fork/references/local-ref.md": localRefBody,
		"skills/my-fork/references/docs/ok.md":   "See [skill](../../SKILL.md) and `references/local-ref.md`.\n",
	}
	repo := t.TempDir()
	for rel, body := range files {
		full := filepath.Join(repo, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return repo
}
