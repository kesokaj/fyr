package eval

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"

	"github.com/kesokaj/fyr/internal/isolate"
)

var skillSlugRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

// ValidateSkillSlug reports whether slug matches ^[a-z0-9][a-z0-9-]*$.
func ValidateSkillSlug(slug string) bool {
	return skillSlugRe.MatchString(slug)
}

// ParseExpectSkills splits a comma-separated list of skill slugs, trims
// whitespace, rejects empty segments or invalid slugs, and returns unique slugs
// preserving first-seen order.
func ParseExpectSkills(raw string) ([]string, error) {
	parts := strings.Split(raw, ",")
	seen := make(map[string]bool, len(parts))
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		slug := strings.TrimSpace(part)
		if slug == "" {
			return nil, errors.New("empty skill slug")
		}
		if !ValidateSkillSlug(slug) {
			return nil, fmt.Errorf("invalid skill slug %q: want ^[a-z0-9][a-z0-9-]*$", slug)
		}
		if seen[slug] {
			continue
		}
		seen[slug] = true
		out = append(out, slug)
	}
	return out, nil
}

type skillMatcher struct {
	slug string
	re   *regexp.Regexp
}

// CheckSkillLoaded scans committed regular conversation databases under
// sandboxHome (<= maxScan, excluding .db-wal and not skipping <subagents>
// main-session DBs) for structured read_file tool-call path matches to
// skills/<name>/SKILL.md. Returned matched slugs are sorted and deduplicated.
func CheckSkillLoaded(sandboxHome string, skills []string) (loaded []string, notes []string) {
	if len(skills) == 0 {
		return nil, nil
	}
	matchers, notes := buildSkillMatchers(skills)
	if len(matchers) == 0 {
		return nil, notes
	}
	files, dirNotes := listConversationDBs(sandboxHome)
	notes = append(notes, dirNotes...)
	found := make(map[string]bool, len(matchers))
	for _, f := range files {
		b, note := readConversationDBBytes(f)
		if note != "" {
			notes = append(notes, note)
			continue
		}
		matchSkillMatchers(b, matchers, found)
	}
	if len(found) == 0 {
		return nil, notes
	}
	loaded = make([]string, 0, len(found))
	for slug := range found {
		loaded = append(loaded, slug)
	}
	slices.Sort(loaded)
	return loaded, notes
}

func buildSkillMatchers(skills []string) ([]skillMatcher, []string) {
	seen := make(map[string]bool, len(skills))
	var matchers []skillMatcher
	var notes []string
	for _, slug := range skills {
		if !ValidateSkillSlug(slug) {
			notes = append(notes, fmt.Sprintf("invalid skill slug %q, skipped", slug))
			continue
		}
		if seen[slug] {
			continue
		}
		seen[slug] = true
		pat := `"(?:Path|AbsolutePath|file_path)"\s*:\s*"[^"]*(?:/|\\)skills/` + regexp.QuoteMeta(slug) + `/SKILL\.md"`
		matchers = append(matchers, skillMatcher{slug: slug, re: regexp.MustCompile(pat)})
	}
	return matchers, notes
}

func listConversationDBs(sandboxHome string) ([]string, []string) {
	if sandboxHome == "" {
		return nil, nil
	}
	convDir := filepath.Join(sandboxHome, ".gemini", "antigravity-cli", "conversations")
	st, err := os.Lstat(convDir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, []string{fmt.Sprintf("%s: unreadable (%v), not read", convDir, err)}
	}
	if st.Mode()&os.ModeSymlink != 0 {
		return nil, []string{fmt.Sprintf("%s: symlink, not read", convDir)}
	}
	entries, err := os.ReadDir(convDir)
	if err != nil {
		return nil, []string{fmt.Sprintf("%s: unreadable (%v), not read", convDir, err)}
	}
	var paths []string
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".db") {
			paths = append(paths, filepath.Join(convDir, e.Name()))
		}
	}
	return paths, nil
}

func readConversationDBBytes(path string) ([]byte, string) {
	f, err := isolate.OpenRegular(path, os.O_RDONLY)
	if err != nil {
		if errors.Is(err, syscall.ELOOP) || errors.Is(err, syscall.EMLINK) {
			return nil, fmt.Sprintf("%s: symlink, not read", path)
		}
		return nil, fmt.Sprintf("%s: unreadable (%v), not read", path, err)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, fmt.Sprintf("%s: stat failed (%v), not read", path, err)
	}
	if st.Size() > maxScan {
		return nil, fmt.Sprintf("%s: over %d MiB, not read", path, maxScan>>20)
	}
	b, err := io.ReadAll(io.LimitReader(f, maxScan+1))
	if err != nil {
		return nil, fmt.Sprintf("%s: read error (%v), not read", path, err)
	}
	if int64(len(b)) > maxScan {
		return nil, fmt.Sprintf("%s: over %d MiB, not read", path, maxScan>>20)
	}
	return b, ""
}

func matchSkillMatchers(b []byte, matchers []skillMatcher, found map[string]bool) {
	for _, m := range matchers {
		if !found[m.slug] && m.re.Match(b) {
			found[m.slug] = true
		}
	}
}
