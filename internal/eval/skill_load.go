package eval

import (
	"bytes"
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

const maxSkillRecordWindow = 4096

var (
	readToolKeyValueRe = regexp.MustCompile(`^"(?:name|tool|tool_name|toolName)"\s*:\s*"(?:read_file|view_file)"`)
	argsPropPrefixRe   = regexp.MustCompile(`"(?:args|arguments|input|params|tool_input)"\s*:\s*$`)
	protoReadFileTag   = []byte("\x12\x09read_file")
	protoViewFileTag   = []byte("\x12\x09view_file")
)

func matchSkillMatchers(b []byte, matchers []skillMatcher, found map[string]bool) {
	for _, m := range matchers {
		if found[m.slug] {
			continue
		}
		for _, loc := range m.re.FindAllIndex(b, -1) {
			if hasReadToolCallContext(b, loc[0], loc[1]) {
				found[m.slug] = true
				break
			}
		}
	}
}

func hasReadToolCallContext(b []byte, matchStart, matchEnd int) bool {
	if matchStart > 0 && b[matchStart-1] == '\\' {
		return false
	}
	argsStart, argsEnd, ok := enclosingJSONObject(b, matchStart, matchEnd)
	if !ok {
		return false
	}
	if hasProtoReadToolPrefix(b, argsStart, argsEnd-argsStart+1) {
		return true
	}
	prefixStart := max(0, argsStart-64)
	if idx := bytes.LastIndexByte(b[prefixStart:argsStart], 0); idx >= 0 {
		prefixStart += idx + 1
	}
	if argsPropPrefixRe.Match(b[prefixStart:argsStart]) {
		parentStart, parentEnd, ok := enclosingJSONObject(b, argsStart, argsEnd+1)
		if !ok {
			return false
		}
		return hasTopLevelReadToolName(b, parentStart, parentEnd, argsStart, argsEnd)
	}
	return hasTopLevelReadToolName(b, argsStart, argsEnd, -1, -1)
}

func hasProtoReadToolPrefix(b []byte, argsStart, argsLen int) bool {
	var vbuf [10]byte
	n := encodeProtoVarint(vbuf[:0], argsLen)
	prefixLen := 1 + len(n)
	if argsStart < prefixLen || b[argsStart-prefixLen] != 0x1a {
		return false
	}
	if !bytes.Equal(b[argsStart-len(n):argsStart], n) {
		return false
	}
	toolEnd := argsStart - prefixLen
	return bytes.HasSuffix(b[:toolEnd], protoReadFileTag) || bytes.HasSuffix(b[:toolEnd], protoViewFileTag)
}

func encodeProtoVarint(dst []byte, v int) []byte {
	for v >= 0x80 {
		dst = append(dst, byte(v)|0x80)
		v >>= 7
	}
	return append(dst, byte(v))
}

func enclosingJSONObject(b []byte, innerStart, innerEnd int) (int, int, bool) {
	winStart := max(0, innerStart-maxSkillRecordWindow)
	if idx := bytes.LastIndexByte(b[winStart:innerStart], 0); idx >= 0 {
		winStart += idx + 1
	}
	winEnd := min(len(b), innerEnd+maxSkillRecordWindow)
	if idx := bytes.IndexByte(b[innerEnd:winEnd], 0); idx >= 0 {
		winEnd = innerEnd + idx
	}
	for pos := innerStart - 1; pos >= winStart; pos-- {
		if b[pos] != '{' || !hasJSONObjectKeyStart(b, pos, winEnd) {
			continue
		}
		end, atDepth1, closed := scanJSONObject(b, pos, winEnd, innerStart)
		if !closed || end < innerStart {
			continue
		}
		if end >= innerEnd && atDepth1 {
			return pos, end, true
		}
	}
	return 0, 0, false
}

func hasJSONObjectKeyStart(b []byte, pos, limit int) bool {
	i := pos + 1
	for i < limit && (b[i] == ' ' || b[i] == '\t' || b[i] == '\n' || b[i] == '\r') {
		i++
	}
	if i >= limit || b[i] != '"' {
		return false
	}
	keyEnd := advanceJSONString(b, i, limit)
	if keyEnd < 0 {
		return false
	}
	j := keyEnd + 1
	for j < limit && (b[j] == ' ' || b[j] == '\t' || b[j] == '\n' || b[j] == '\r') {
		j++
	}
	return j < limit && b[j] == ':'
}

func advanceJSONString(b []byte, start, limit int) int {
	for i := start + 1; i < limit; i++ {
		if b[i] == '\\' && i+1 < limit && (b[i+1] == '"' || b[i+1] == '\\') {
			i++
			continue
		}
		if b[i] == '"' {
			return i
		}
	}
	return limit - 1
}

func scanJSONObject(b []byte, openPos, limit, target int) (end int, targetAtDepth1 bool, closed bool) {
	depth := 0
	for i := openPos; i < limit; i++ {
		if i == target {
			targetAtDepth1 = depth == 1
		}
		switch b[i] {
		case '"':
			i = advanceJSONString(b, i, limit)
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return i, targetAtDepth1, true
			}
		}
	}
	return 0, false, false
}

func hasTopLevelReadToolName(b []byte, objStart, objEnd, skipStart, skipEnd int) bool {
	depth := 1
	for i := objStart + 1; i < objEnd; i++ {
		if skipStart >= 0 && i == skipStart {
			i = skipEnd
			continue
		}
		switch b[i] {
		case '"':
			if depth == 1 && readToolKeyValueRe.Match(b[i:objEnd]) {
				return true
			}
			i = advanceJSONString(b, i, objEnd)
		case '{':
			depth++
		case '}':
			depth--
		}
	}
	return false
}
