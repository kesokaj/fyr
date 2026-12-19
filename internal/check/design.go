package check

import (
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

const maxDesignImageBytes = 500 * 1024

var (
	designSourceLineRe = regexp.MustCompile("^Token source:[ \\t]*(?:`([^`]+)`|(<[^>\\r\\n]+>|[^\\s`·]+))")
	designImageLinkRe  = regexp.MustCompile(`!\[[^\]]*\]\([ \t]*(<[^>\r\n]+>|[^\s)]+)(?:[ \t]+(?:"[^"]*"|'[^']*'))?[ \t]*\)`)
	designRefDefRe     = regexp.MustCompile(`^[ ]{0,3}\[([^\]]+)\]:[ \t]*(<[^>\r\n]+>|[^\s]+)(?:[ \t]+(?:"[^"]*"|'[^']*'|\([^)]*\)))?[ \t]*$`)
	designRefImageRe   = regexp.MustCompile(`!\[([^\]]*)\]\[([^\]]*)\]`)
	designRefLinkRe    = regexp.MustCompile(`\[([^\]]*)\]\[([^\]]*)\]`)
	designInlineLinkRe = regexp.MustCompile(`^\[[^\]]*\]\([ \t]*(<[^>\r\n]+>|[^\s)]+)(?:[ \t]+(?:"[^"]*"|'[^']*'))?[ \t]*\)$`)
	designShortcutRe   = regexp.MustCompile(`!\[([^\]]+)\]`)
	designCellRefRe    = regexp.MustCompile(`^\[([^\]]+)\](?:\[([^\]]*)\])?$`)
)

type designRef struct {
	line int
	raw  string
}

type designRefKey struct {
	line   int
	target string
}

type refTableState struct {
	inRefs  bool
	fileCol int
}

// designRefRule validates optional root DESIGN.md references (Token source:,
// Markdown inline and reference-style image/file links, and ## Reference
// screenshots File cells) against the checkout via per-segment Lstat and git
// tracking. Silent when absent.
func (k *checker) designRefRule() (findings []Finding, notes []string) {
	fi, err := k.root.Lstat("DESIGN.md")
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return []Finding{*designFinding(1, fmt.Sprintf("DESIGN.md: %v", err))}, nil
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return []Finding{*designFinding(1, "DESIGN.md is a symlink")}, nil
	}
	if !fi.Mode().IsRegular() {
		return []Finding{*designFinding(1, "DESIGN.md is not a regular file")}, nil
	}
	data, err := k.readFile("DESIGN.md")
	if err != nil {
		return []Finding{*designFinding(1, fmt.Sprintf("DESIGN.md: %v", err))}, nil
	}
	tracked := make(map[string]bool, len(k.tracked))
	for _, p := range k.tracked {
		tracked[p] = true
	}
	seen := map[designRefKey]bool{}
	for _, ref := range extractDesignRefs(string(data)) {
		f, note := k.validateDesignRef(ref, tracked, seen)
		if f != nil {
			findings = append(findings, *f)
		}
		if note != "" {
			notes = append(notes, note)
		}
	}
	return findings, notes
}

func extractDesignRefs(text string) []designRef {
	rawLines := splitNormalizedLines(text)
	fenced, _ := scanFences(rawLines)
	refDefs := collectDesignRefDefs(rawLines, fenced)
	var refs []designRef
	state := refTableState{fileCol: -1}
	for i, line := range rawLines {
		if fenced[i] {
			continue
		}
		if state.updateHeading(line) {
			continue
		}
		refs = append(refs, extractLineDesignRefs(i+1, line, refDefs)...)
		if ref, ok := state.step(rawLines, fenced, i, refDefs); ok {
			refs = append(refs, ref)
		}
	}
	return refs
}

func collectDesignRefDefs(rawLines []string, fenced []bool) map[string]designRef {
	defs := map[string]designRef{}
	for i, line := range rawLines {
		if fenced[i] {
			continue
		}
		m := designRefDefRe.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		key := normalizeDesignRefLabel(m[1])
		if key == "" {
			continue
		}
		if _, exists := defs[key]; !exists {
			raw, _ := unwrapAngleBrackets(strings.TrimSpace(m[2]))
			defs[key] = designRef{line: i + 1, raw: raw}
		}
	}
	return defs
}

func (s *refTableState) updateHeading(line string) bool {
	lvl, title := designHeadingLevel(line)
	if lvl == 0 {
		return false
	}
	s.inRefs = lvl == 2 && title == "Reference screenshots"
	s.fileCol = -1
	return true
}

func (s *refTableState) step(rawLines []string, fenced []bool, i int, refDefs map[string]designRef) (designRef, bool) {
	if !s.inRefs {
		return designRef{}, false
	}
	line := rawLines[i]
	if isTableHeaderRow(rawLines, fenced, i) {
		s.fileCol = findDesignFileColumn(tableCells(line))
		return designRef{}, false
	}
	if isTableSeparator(line) {
		return designRef{}, false
	}
	if !isTableDataLine(line) {
		s.fileCol = -1
		return designRef{}, false
	}
	if s.fileCol < 0 {
		return designRef{}, false
	}
	return extractRefTableCell(i+1, line, s.fileCol, refDefs)
}

func findDesignFileColumn(cells []string) int {
	for i, c := range cells {
		name := strings.Trim(strings.TrimSpace(c), "`*")
		if strings.EqualFold(name, "file") {
			return i
		}
	}
	return -1
}

func isTableHeaderRow(rawLines []string, fenced []bool, i int) bool {
	return i+1 < len(rawLines) && !fenced[i+1] && isTableSeparator(rawLines[i+1])
}

func extractLineDesignRefs(lineNum int, line string, refDefs map[string]designRef) []designRef {
	var refs []designRef
	if ref, ok := extractTokenSourceRef(lineNum, line); ok {
		refs = append(refs, ref)
	}
	masked, _ := lineCodeSpans(line)
	for _, m := range designImageLinkRe.FindAllStringSubmatch(masked, -1) {
		raw, _ := unwrapAngleBrackets(strings.TrimSpace(m[1]))
		if !isExternalOrEmptyDesignPath(raw) {
			refs = append(refs, designRef{line: lineNum, raw: raw})
		}
	}
	if len(refDefs) > 0 {
		refs = append(refs, extractRefImageRefs(masked, refDefs)...)
		refs = append(refs, extractRefFileLinkRefs(masked, refDefs)...)
	}
	return refs
}

func extractTokenSourceRef(lineNum int, line string) (designRef, bool) {
	m := designSourceLineRe.FindStringSubmatch(line)
	if m == nil {
		return designRef{}, false
	}
	raw := strings.TrimSpace(m[1])
	if raw == "" {
		raw = strings.TrimSpace(m[2])
	}
	if inner, wrapped := unwrapAngleBrackets(raw); wrapped {
		if !hasConcreteDesignPathShape(inner) {
			return designRef{}, false
		}
		raw = inner
	}
	if isExternalOrEmptyDesignPath(raw) {
		return designRef{}, false
	}
	return designRef{line: lineNum, raw: raw}, true
}

func extractRefImageRefs(masked string, refDefs map[string]designRef) []designRef {
	var refs []designRef
	for _, m := range designRefImageRe.FindAllStringSubmatch(masked, -1) {
		label := strings.TrimSpace(m[2])
		if label == "" {
			label = m[1]
		}
		if def, ok := refDefs[normalizeDesignRefLabel(label)]; ok && !isExternalOrEmptyDesignPath(def.raw) {
			refs = append(refs, def)
		}
	}
	for _, idx := range designShortcutRe.FindAllStringSubmatchIndex(masked, -1) {
		if idx[1] < len(masked) && (masked[idx[1]] == '(' || masked[idx[1]] == '[') {
			continue
		}
		label := masked[idx[2]:idx[3]]
		if def, ok := refDefs[normalizeDesignRefLabel(label)]; ok && !isExternalOrEmptyDesignPath(def.raw) {
			refs = append(refs, def)
		}
	}
	return refs
}

func extractRefFileLinkRefs(masked string, refDefs map[string]designRef) []designRef {
	var refs []designRef
	for _, idx := range designRefLinkRe.FindAllStringSubmatchIndex(masked, -1) {
		if idx[0] > 0 && masked[idx[0]-1] == '!' {
			continue
		}
		label := strings.TrimSpace(masked[idx[4]:idx[5]])
		if label == "" {
			label = masked[idx[2]:idx[3]]
		}
		def, ok := refDefs[normalizeDesignRefLabel(label)]
		if ok && !isExternalOrEmptyDesignPath(def.raw) && isDesignTablePathCandidate(def.raw) {
			refs = append(refs, def)
		}
	}
	return refs
}

func extractRefTableCell(lineNum int, line string, fileCol int, refDefs map[string]designRef) (designRef, bool) {
	cells := tableCells(line)
	if fileCol < 0 || fileCol >= len(cells) {
		return designRef{}, false
	}
	cell := strings.TrimSpace(cells[fileCol])
	if ref, ok := extractRefCellLink(lineNum, cell, refDefs); ok {
		return ref, true
	}
	raw, backticked := unwrapBackticks(cell)
	if inner, wrapped := unwrapAngleBrackets(raw); wrapped {
		if backticked && !hasDangerousOrDotSlashPrefix(inner) {
			return designRef{}, false
		}
		raw = inner
	}
	if isExternalOrEmptyDesignPath(raw) || !isDesignTablePathCandidate(raw) {
		return designRef{}, false
	}
	return designRef{line: lineNum, raw: raw}, true
}

func extractRefCellLink(lineNum int, cell string, refDefs map[string]designRef) (designRef, bool) {
	if m := designInlineLinkRe.FindStringSubmatch(cell); m != nil {
		raw, _ := unwrapAngleBrackets(strings.TrimSpace(m[1]))
		if !isExternalOrEmptyDesignPath(raw) && isDesignTablePathCandidate(raw) {
			return designRef{line: lineNum, raw: raw}, true
		}
		return designRef{}, false
	}
	m := designCellRefRe.FindStringSubmatch(cell)
	if m == nil || len(refDefs) == 0 {
		return designRef{}, false
	}
	label := strings.TrimSpace(m[2])
	if label == "" {
		label = m[1]
	}
	def, ok := refDefs[normalizeDesignRefLabel(label)]
	if ok && !isExternalOrEmptyDesignPath(def.raw) && isDesignTablePathCandidate(def.raw) {
		return def, true
	}
	return designRef{}, false
}

func (k *checker) validateDesignRef(ref designRef, tracked map[string]bool, seen map[designRefKey]bool) (*Finding, string) {
	if reason := invalidRawDesignPath(ref.raw); reason != "" {
		return dedupDesignFinding(seen, ref.line, ref.raw, reason), ""
	}
	clean := path.Clean(ref.raw)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return dedupDesignFinding(seen, ref.line, ref.raw, fmt.Sprintf("%s escapes checkout root", ref.raw)), ""
	}
	key := designRefKey{line: ref.line, target: clean}
	if seen[key] {
		return nil, ""
	}
	seen[key] = true
	return k.checkDesignSegments(ref.line, clean, tracked)
}

func (k *checker) checkDesignSegments(line int, clean string, tracked map[string]bool) (*Finding, string) {
	segs := strings.Split(clean, "/")
	var lastInfo os.FileInfo
	for idx := range segs {
		prefix := strings.Join(segs[:idx+1], "/")
		fi, f := k.checkDesignPrefix(line, clean, prefix, idx == len(segs)-1)
		if f != nil {
			return f, ""
		}
		lastInfo = fi
	}
	return checkFinalDesignFile(line, clean, lastInfo, tracked)
}

func (k *checker) checkDesignPrefix(line int, clean, prefix string, isFinal bool) (os.FileInfo, *Finding) {
	fi, err := k.root.Lstat(filepath.FromSlash(prefix))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, designFinding(line, fmt.Sprintf("%s is missing", clean))
		}
		return nil, designFinding(line, fmt.Sprintf("%s: %v", clean, err))
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		if isFinal {
			return nil, designFinding(line, fmt.Sprintf("%s is a symlink", clean))
		}
		return nil, designFinding(line, fmt.Sprintf("%s traverses symlink %s", clean, prefix))
	}
	if !isFinal && !fi.IsDir() {
		return nil, designFinding(line, fmt.Sprintf("%s: %s is not a directory", clean, prefix))
	}
	return fi, nil
}

func checkFinalDesignFile(line int, clean string, fi os.FileInfo, tracked map[string]bool) (*Finding, string) {
	if !fi.Mode().IsRegular() {
		return designFinding(line, fmt.Sprintf("%s is not a regular file", clean)), ""
	}
	if !tracked[clean] {
		return designFinding(line, fmt.Sprintf("%s is not tracked by git", clean)), ""
	}
	if isDesignImageExt(clean) && fi.Size() > maxDesignImageBytes {
		note := fmt.Sprintf("design-ref-note: DESIGN.md:%d: %s is %d KiB (> 500 KiB target)", line, clean, (fi.Size()+1023)/1024)
		return nil, sanitizeDesignText(note)
	}
	return nil, ""
}

func dedupDesignFinding(seen map[designRefKey]bool, line int, raw, text string) *Finding {
	key := designRefKey{line: line, target: raw}
	if seen[key] {
		return nil
	}
	seen[key] = true
	return designFinding(line, text)
}

func designFinding(line int, text string) *Finding {
	return &Finding{Where: "DESIGN.md", Line: line, Rule: "design-ref", Text: sanitizeDesignText(text)}
}

func sanitizeDesignText(s string) string {
	return strings.Map(func(r rune) rune {
		if r == utf8.RuneError || unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp) {
			return '?'
		}
		return r
	}, s)
}

func invalidRawDesignPath(raw string) string {
	switch {
	case raw == "":
		return "empty design reference path"
	case strings.HasPrefix(raw, "/"):
		return fmt.Sprintf("%s must be a repo-relative path", raw)
	case strings.Contains(raw, "\\"):
		return fmt.Sprintf("%s must use forward slashes", raw)
	case hasParentDirSegment(raw):
		return fmt.Sprintf("%s must not contain '..' traversal", raw)
	default:
		return ""
	}
}

func hasParentDirSegment(p string) bool {
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." {
			return true
		}
	}
	return false
}

func isExternalOrEmptyDesignPath(raw string) bool {
	if raw == "" || raw == "none" || raw == "—" {
		return true
	}
	low := strings.ToLower(raw)
	return strings.HasPrefix(low, "http://") || strings.HasPrefix(low, "https://") || strings.HasPrefix(low, "data:")
}

func hasDangerousOrDotSlashPrefix(s string) bool {
	return strings.HasPrefix(s, "/") || strings.Contains(s, "\\") || hasParentDirSegment(s) || strings.HasPrefix(s, "./")
}

func hasConcreteDesignPathShape(s string) bool {
	return hasDangerousOrDotSlashPrefix(s) || strings.HasPrefix(trimLeadingDotSlash(s), "docs/design/")
}

func isDesignTablePathCandidate(raw string) bool {
	return strings.HasPrefix(trimLeadingDotSlash(raw), "docs/design/") || strings.HasPrefix(raw, "/") || strings.Contains(raw, "\\") || hasParentDirSegment(raw)
}

func trimLeadingDotSlash(s string) string {
	for strings.HasPrefix(s, "./") {
		s = strings.TrimLeft(s[2:], "/")
	}
	return s
}

func unwrapAngleBrackets(s string) (string, bool) {
	if len(s) >= 2 && s[0] == '<' && s[len(s)-1] == '>' {
		return strings.TrimSpace(s[1 : len(s)-1]), true
	}
	return s, false
}

func unwrapBackticks(s string) (string, bool) {
	if len(s) >= 2 && s[0] == '`' && s[len(s)-1] == '`' {
		return strings.TrimSpace(s[1 : len(s)-1]), true
	}
	return s, false
}

func normalizeDesignRefLabel(label string) string {
	return strings.ToLower(strings.Join(strings.Fields(label), " "))
}

func designHeadingLevel(line string) (int, string) {
	t := strings.TrimLeft(line, " \t")
	level := 0
	for level < len(t) && t[level] == '#' {
		level++
	}
	if level == 0 || level > 6 || level == len(t) || (t[level] != ' ' && t[level] != '\t') {
		return 0, ""
	}
	title := strings.TrimSpace(t[level:])
	title = strings.TrimSpace(strings.TrimRight(title, "#"))
	return level, title
}

func isDesignImageExt(p string) bool {
	switch strings.ToLower(path.Ext(p)) {
	case ".png", ".webp", ".jpg", ".jpeg", ".svg":
		return true
	default:
		return false
	}
}
