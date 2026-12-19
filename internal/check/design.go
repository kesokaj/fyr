package check

import (
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
)

const maxDesignImageBytes = 500 * 1024

var (
	designSourceLineRe = regexp.MustCompile("^Token source:[ \\t]*(?:`([^`]+)`|(<[^>]+>|[^\\s`·]+))")
	designImageLinkRe  = regexp.MustCompile(`!\[[^\]]*\]\((<[^>]+>|[^\s)]+)(?:\s+"[^"]*")?\)`)
)

type designRef struct {
	line int
	raw  string
}

type designRefKey struct {
	line   int
	target string
}

// designRefRule validates optional root DESIGN.md references (Token source:,
// Markdown image links, and ## Reference screenshots File cells) against the
// checkout via per-segment Lstat and git tracking. Silent when absent.
func (k *checker) designRefRule() (findings []Finding, notes []string) {
	fi, err := k.root.Lstat("DESIGN.md")
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return []Finding{{Where: "DESIGN.md", Line: 1, Rule: "design-ref", Text: fmt.Sprintf("DESIGN.md: %v", err)}}, nil
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return []Finding{{Where: "DESIGN.md", Line: 1, Rule: "design-ref", Text: "DESIGN.md is a symlink"}}, nil
	}
	if !fi.Mode().IsRegular() {
		return []Finding{{Where: "DESIGN.md", Line: 1, Rule: "design-ref", Text: "DESIGN.md is not a regular file"}}, nil
	}
	data, err := k.readFile("DESIGN.md")
	if err != nil {
		return []Finding{{Where: "DESIGN.md", Line: 1, Rule: "design-ref", Text: fmt.Sprintf("DESIGN.md: %v", err)}}, nil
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
	var refs []designRef
	inRefs := false
	for i, line := range rawLines {
		if fenced[i] {
			continue
		}
		if next, isHeading := updateRefSection(line, inRefs); isHeading {
			inRefs = next
			continue
		}
		refs = append(refs, extractLineDesignRefs(i+1, line)...)
		if ref, ok := extractRefTableRow(inRefs, rawLines, fenced, i); ok {
			refs = append(refs, ref)
		}
	}
	return refs
}

func updateRefSection(line string, inRefs bool) (next bool, isHeading bool) {
	lvl, title := designHeadingLevel(line)
	if lvl == 0 {
		return inRefs, false
	}
	if lvl == 2 {
		return title == "Reference screenshots", true
	}
	if lvl == 1 {
		return false, true
	}
	return inRefs, true
}

func extractRefTableRow(inRefs bool, rawLines []string, fenced []bool, i int) (designRef, bool) {
	if !inRefs || isTableSeparator(rawLines[i]) || isTableHeaderRow(rawLines, fenced, i) {
		return designRef{}, false
	}
	return extractRefTableCell(i+1, rawLines[i])
}

func isTableHeaderRow(rawLines []string, fenced []bool, i int) bool {
	return i+1 < len(rawLines) && !fenced[i+1] && isTableSeparator(rawLines[i+1])
}

func extractLineDesignRefs(lineNum int, line string) []designRef {
	var refs []designRef
	if m := designSourceLineRe.FindStringSubmatch(line); m != nil {
		raw := strings.TrimSpace(m[1])
		if raw == "" {
			raw = m[2]
		}
		if !shouldSkipDesignPath(raw) {
			refs = append(refs, designRef{line: lineNum, raw: raw})
		}
	}
	masked, _ := lineCodeSpans(line)
	for _, m := range designImageLinkRe.FindAllStringSubmatch(masked, -1) {
		if !shouldSkipDesignPath(m[1]) {
			refs = append(refs, designRef{line: lineNum, raw: m[1]})
		}
	}
	return refs
}

func extractRefTableCell(lineNum int, line string) (designRef, bool) {
	if !isTableDataLine(line) {
		return designRef{}, false
	}
	cells := tableCells(line)
	if len(cells) < 3 {
		return designRef{}, false
	}
	raw := unwrapBackticks(strings.TrimSpace(cells[2]))
	if shouldSkipDesignPath(raw) || !isDesignTablePathCandidate(raw) {
		return designRef{}, false
	}
	return designRef{line: lineNum, raw: raw}, true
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
		return nil, fmt.Sprintf("design-ref-note: DESIGN.md:%d: %s is %d KiB (> 500 KiB target)", line, clean, (fi.Size()+1023)/1024)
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
	return &Finding{Where: "DESIGN.md", Line: line, Rule: "design-ref", Text: text}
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

func shouldSkipDesignPath(raw string) bool {
	if raw == "" || raw == "none" || raw == "—" {
		return true
	}
	if strings.HasPrefix(raw, "<") && strings.HasSuffix(raw, ">") {
		return true
	}
	low := strings.ToLower(raw)
	return strings.HasPrefix(low, "http://") || strings.HasPrefix(low, "https://") || strings.HasPrefix(low, "data:")
}

func isDesignTablePathCandidate(raw string) bool {
	return strings.HasPrefix(strings.TrimPrefix(raw, "./"), "docs/design/") || strings.HasPrefix(raw, "/") || strings.Contains(raw, "\\") || hasParentDirSegment(raw)
}

func unwrapBackticks(s string) string {
	if len(s) >= 2 && s[0] == '`' && s[len(s)-1] == '`' {
		return strings.TrimSpace(s[1 : len(s)-1])
	}
	return s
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
