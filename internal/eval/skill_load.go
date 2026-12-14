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
	convRoot, convDir, dirNotes := openConversationRoot(sandboxHome)
	notes = append(notes, dirNotes...)
	if convRoot == nil {
		return nil, notes
	}
	defer convRoot.Close()
	names, listNotes := listConversationDBNames(convRoot, convDir)
	notes = append(notes, listNotes...)
	found := make(map[string]bool, len(matchers))
	for _, name := range names {
		b, note := readConversationDBBytes(convRoot, filepath.Join(convDir, name), name)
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

func openConversationRoot(sandboxHome string) (*os.Root, string, []string) {
	if sandboxHome == "" {
		return nil, "", nil
	}
	cur, err := os.OpenRoot(sandboxHome)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, "", nil
		}
		return nil, "", []string{fmt.Sprintf("%s: unreadable (%v), not read", sandboxHome, err)}
	}
	curPath := sandboxHome
	for _, seg := range []string{".gemini", "antigravity-cli", "conversations"} {
		nextPath := filepath.Join(curPath, seg)
		next, note := openRootSubdir(cur, seg, nextPath)
		_ = cur.Close()
		if next == nil {
			if note == "" {
				return nil, "", nil
			}
			return nil, "", []string{note}
		}
		cur, curPath = next, nextPath
	}
	return cur, curPath, nil
}

func openRootSubdir(parent *os.Root, seg, displayPath string) (*os.Root, string) {
	st, err := parent.Lstat(seg)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, ""
		}
		if errors.Is(err, syscall.ELOOP) || errors.Is(err, syscall.EMLINK) {
			return nil, fmt.Sprintf("%s: symlink, not read", displayPath)
		}
		return nil, fmt.Sprintf("%s: unreadable (%v), not read", displayPath, err)
	}
	if st.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Sprintf("%s: symlink, not read", displayPath)
	}
	if !st.IsDir() {
		return nil, fmt.Sprintf("%s: not a directory, not read", displayPath)
	}
	sub, err := parent.OpenRoot(seg)
	if err != nil {
		if errors.Is(err, syscall.ELOOP) || errors.Is(err, syscall.EMLINK) {
			return nil, fmt.Sprintf("%s: symlink, not read", displayPath)
		}
		return nil, fmt.Sprintf("%s: unreadable (%v), not read", displayPath, err)
	}
	return sub, ""
}

func listConversationDBNames(convRoot *os.Root, convDir string) ([]string, []string) {
	d, err := convRoot.Open(".")
	if err != nil {
		return nil, []string{fmt.Sprintf("%s: unreadable (%v), not read", convDir, err)}
	}
	names, err := d.Readdirnames(-1)
	_ = d.Close()
	if err != nil {
		return nil, []string{fmt.Sprintf("%s: unreadable (%v), not read", convDir, err)}
	}
	slices.Sort(names)
	var dbs []string
	for _, name := range names {
		if strings.HasSuffix(name, ".db") {
			dbs = append(dbs, name)
		}
	}
	return dbs, nil
}

func readConversationDBBytes(convRoot *os.Root, displayPath, name string) ([]byte, string) {
	lst, err := convRoot.Lstat(name)
	if err != nil {
		if errors.Is(err, syscall.ELOOP) || errors.Is(err, syscall.EMLINK) {
			return nil, fmt.Sprintf("%s: symlink, not read", displayPath)
		}
		return nil, fmt.Sprintf("%s: unreadable (%v), not read", displayPath, err)
	}
	if lst.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Sprintf("%s: symlink, not read", displayPath)
	}
	if !lst.Mode().IsRegular() {
		return nil, fmt.Sprintf("%s: not a regular file, not read", displayPath)
	}
	f, err := convRoot.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		if errors.Is(err, syscall.ELOOP) || errors.Is(err, syscall.EMLINK) {
			return nil, fmt.Sprintf("%s: symlink, not read", displayPath)
		}
		return nil, fmt.Sprintf("%s: unreadable (%v), not read", displayPath, err)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, fmt.Sprintf("%s: stat failed (%v), not read", displayPath, err)
	}
	if !st.Mode().IsRegular() {
		return nil, fmt.Sprintf("%s: not a regular file, not read", displayPath)
	}
	if st.Size() > maxScan {
		return nil, fmt.Sprintf("%s: over %d MiB, not read", displayPath, maxScan>>20)
	}
	b, err := io.ReadAll(io.LimitReader(f, maxScan+1))
	if err != nil {
		return nil, fmt.Sprintf("%s: read error (%v), not read", displayPath, err)
	}
	if int64(len(b)) > maxScan {
		return nil, fmt.Sprintf("%s: over %d MiB, not read", displayPath, maxScan>>20)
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
