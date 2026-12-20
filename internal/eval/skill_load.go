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
// main-session DBs) for structured read_file/view_file tool-call path matches
// to skills/<name>/SKILL.md. Returned matched slugs are sorted and deduplicated.
//
// Heuristic boundary: this is a stdlib-only local eval-telemetry check over raw
// SQLite .db bytes (not a security gate). JSON tool envelopes whose outer
// braces sit more than maxSkillRecordWindow (4096) bytes from the path field
// are outside the bounded scan window; protobuf frames are unaffected by outer
// sibling size. Unescaped top-level JSON or raw protobuf tool frames embedded
// verbatim on their own line inside stored text remain indistinguishable from
// real steps without full SQLite+protobuf decoding.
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

// maxSkillRecordWindow bounds the symmetric raw-byte scan around each matched
// skill path. maxSkillObjectScanSteps and maxSkillDBScanSteps cap per-match and
// per-DB byte inspections to prevent quadratic CPU blowup on crafted .db files.
const (
	maxSkillRecordWindow    = 4096
	maxSkillObjectScanSteps = 4 * maxSkillRecordWindow
	maxSkillDBScanSteps     = 1 << 20
	maxSkillAncestorDepth   = 4
)

var (
	argsPropPrefixRe = regexp.MustCompile(`"(?:args|arguments|input|params|tool_input)"\s*:\s*$`)
	protoReadFileTag = []byte("\x12\x09read_file")
	protoViewFileTag = []byte("\x12\x09view_file")
)

func matchSkillMatchers(b []byte, matchers []skillMatcher, found map[string]bool) {
	if len(matchers) == 0 {
		return
	}
	perBudget := max(1, maxSkillDBScanSteps/len(matchers))
	for _, m := range matchers {
		if found[m.slug] {
			continue
		}
		budget := perBudget
		for _, loc := range m.re.FindAllIndex(b, -1) {
			if budget <= 0 {
				break
			}
			if hasReadToolCallContext(b, loc[0], loc[1], &budget) {
				found[m.slug] = true
				break
			}
		}
	}
}

func hasReadToolCallContext(b []byte, matchStart, matchEnd int, budget *int) bool {
	if matchStart > 0 && b[matchStart-1] == '\\' {
		return false
	}
	argsStart, argsEnd, ok := enclosingJSONObject(b, matchStart, matchEnd, budget)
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
	callStart, callEnd := argsStart, argsEnd
	if argsPropPrefixRe.Match(b[prefixStart:argsStart]) {
		parentStart, parentEnd, ok := enclosingJSONObject(b, argsStart, argsEnd+1, budget)
		if !ok || !hasTopLevelReadToolName(b, parentStart, parentEnd, argsStart, argsEnd) {
			return false
		}
		callStart, callEnd = parentStart, parentEnd
	} else if !hasTopLevelReadToolName(b, argsStart, argsEnd, -1, -1) {
		return false
	}
	if hasQuotedOrProseSkillWrapper(b, callStart, callEnd) {
		return false
	}
	return !hasDisqualifyingSkillAncestor(b, callStart, callEnd, budget)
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

func enclosingJSONObject(b []byte, innerStart, innerEnd int, budget *int) (int, int, bool) {
	if *budget <= 0 {
		return 0, 0, false
	}
	winStart, winEnd := skillJSONWindowBounds(b, innerStart, innerEnd)
	objBudget := min(*budget, maxSkillObjectScanSteps)
	used := 0
	for pos := innerStart - 1; pos >= winStart && used < objBudget; pos-- {
		used++
		if b[pos] != '{' {
			continue
		}
		if used >= objBudget {
			break
		}
		keyOK, keySteps := hasJSONObjectKeyStart(b, pos, min(winEnd, pos+objBudget-used))
		used += keySteps
		if !keyOK || used >= objBudget {
			continue
		}
		end, atDepth1, closed, steps := scanJSONObject(b, pos, winEnd, innerStart, objBudget-used)
		used += steps
		if closed && end >= innerEnd && atDepth1 {
			*budget -= used
			return pos, end, true
		}
	}
	*budget -= used
	return 0, 0, false
}

func skillJSONWindowBounds(b []byte, innerStart, innerEnd int) (int, int) {
	winStart := max(0, innerStart-maxSkillRecordWindow)
	if idx := bytes.LastIndexByte(b[winStart:innerStart], 0); idx >= 0 {
		winStart += idx + 1
	}
	winEnd := min(len(b), innerEnd+maxSkillRecordWindow)
	if idx := bytes.IndexByte(b[innerEnd:winEnd], 0); idx >= 0 {
		winEnd = innerEnd + idx
	}
	return winStart, winEnd
}

func hasJSONObjectKeyStart(b []byte, pos, limit int) (bool, int) {
	if pos+1 >= limit {
		return false, 0
	}
	i := skipSkillJSONSpaces(b, pos+1, limit)
	if i >= limit || b[i] != '"' {
		return false, i - pos
	}
	keyEnd := advanceJSONString(b, i, limit)
	j := skipSkillJSONSpaces(b, keyEnd+1, limit)
	return j < limit && b[j] == ':', j - pos
}

func advanceJSONString(b []byte, start, limit int) int {
	for i := start + 1; i < limit; i++ {
		if b[i] == '\\' && i+1 < limit {
			i++
			continue
		}
		if b[i] == '"' {
			return i
		}
	}
	return limit - 1
}

func scanJSONObject(b []byte, openPos, limit, target, maxSteps int) (end int, targetAtDepth1 bool, closed bool, steps int) {
	if maxSteps <= 0 {
		return 0, false, false, 0
	}
	scanLimit := min(limit, openPos+maxSteps)
	depth := 0
	for i := openPos; i < scanLimit; i++ {
		if i == target {
			targetAtDepth1 = depth == 1
		}
		switch b[i] {
		case '"':
			i = advanceJSONString(b, i, scanLimit)
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return i, targetAtDepth1, true, i - openPos + 1
			}
		}
	}
	return 0, false, false, scanLimit - openPos
}

type skillObjectTopLevel struct {
	hasReadTool          bool
	hasNonReadTool       bool
	hasAnyRole           bool
	hasDisqualifyingRole bool
}

func hasTopLevelReadToolName(b []byte, objStart, objEnd, skipStart, skipEnd int) bool {
	info := scanSkillObjectTopLevel(b, objStart, objEnd, skipStart, skipEnd)
	return info.hasReadTool && !info.hasNonReadTool && !info.hasAnyRole
}

func scanSkillObjectTopLevel(b []byte, objStart, objEnd, skipStart, skipEnd int) skillObjectTopLevel {
	var info skillObjectTopLevel
	depth := 1
	expectKey := true
	for i := objStart + 1; i < objEnd; i++ {
		if skipStart >= 0 && i == skipStart {
			i = skipEnd
			continue
		}
		switch b[i] {
		case '"':
			keyEnd := advanceJSONString(b, i, objEnd)
			if depth == 1 && expectKey {
				inspectSkillTopLevelKey(b, i, keyEnd, objEnd, &info)
				expectKey = false
			}
			i = keyEnd
		case '{', '[':
			depth++
		case '}', ']':
			depth--
		case ',':
			if depth == 1 {
				expectKey = true
			}
		}
	}
	return info
}

func inspectSkillTopLevelKey(b []byte, keyStart, keyEnd, limit int, info *skillObjectTopLevel) {
	valPos, ok := skillJSONValueStart(b, keyEnd, limit)
	if !ok {
		return
	}
	switch string(b[keyStart+1 : keyEnd]) {
	case "name", "tool", "tool_name", "toolName":
		val, ok := readSkillJSONString(b, valPos, limit)
		if ok && (val == "read_file" || val == "view_file") {
			info.hasReadTool = true
		} else {
			info.hasNonReadTool = true
		}
	case "role":
		info.hasAnyRole = true
		val, ok := readSkillJSONString(b, valPos, limit)
		if !ok || val == "user" || val == "system" {
			info.hasDisqualifyingRole = true
		}
	}
}

func skillJSONValueStart(b []byte, keyEnd, limit int) (int, bool) {
	if keyEnd >= limit || b[keyEnd] != '"' {
		return 0, false
	}
	j := skipSkillJSONSpaces(b, keyEnd+1, limit)
	if j >= limit || b[j] != ':' {
		return 0, false
	}
	return skipSkillJSONSpaces(b, j+1, limit), true
}

func skipSkillJSONSpaces(b []byte, i, limit int) int {
	for i < limit && isSkillJSONSpace(b[i]) {
		i++
	}
	return i
}

func readSkillJSONString(b []byte, pos, limit int) (string, bool) {
	if pos >= limit || b[pos] != '"' {
		return "", false
	}
	end := advanceJSONString(b, pos, limit)
	if end >= limit || b[end] != '"' {
		return "", false
	}
	return string(b[pos+1 : end]), true
}

func hasQuotedOrProseSkillWrapper(b []byte, objStart, objEnd int) bool {
	if objStart == 0 {
		return false
	}
	if hasMatchingSkillQuotes(b, objStart, objEnd) {
		return true
	}
	if b[objStart-1] != ' ' && b[objStart-1] != '\t' {
		return false
	}
	p := objStart - 1
	for p >= 0 && (b[p] == ' ' || b[p] == '\t') {
		p--
	}
	if p < 0 {
		return false
	}
	switch b[p] {
	case '\n', '\r', '[', ',':
		return false
	case ':':
		return !isSkillColonAfterJSONKey(b, p)
	default:
		return b[p] >= 0x20 && b[p] < 0x7f
	}
}

func hasMatchingSkillQuotes(b []byte, objStart, objEnd int) bool {
	if objEnd+1 >= len(b) {
		return false
	}
	prev, next := b[objStart-1], b[objEnd+1]
	return (prev == '\'' && next == '\'') || (prev == '`' && next == '`')
}

func isSkillColonAfterJSONKey(b []byte, colonIdx int) bool {
	q := colonIdx - 1
	for q >= 0 && isSkillJSONSpace(b[q]) {
		q--
	}
	return q >= 0 && b[q] == '"'
}

func hasDisqualifyingSkillAncestor(b []byte, objStart, objEnd int, budget *int) bool {
	curStart, curEnd := objStart, objEnd
	for depth := 0; depth < maxSkillAncestorDepth; depth++ {
		if *budget <= 0 {
			return true
		}
		parentStart, parentEnd, ok := enclosingJSONObject(b, curStart, curEnd+1, budget)
		if !ok {
			return false
		}
		info := scanSkillObjectTopLevel(b, parentStart, parentEnd, curStart, curEnd)
		if info.hasNonReadTool || info.hasDisqualifyingRole {
			return true
		}
		curStart, curEnd = parentStart, parentEnd
	}
	return false
}

func isSkillJSONSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\r'
}
