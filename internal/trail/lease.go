package trail

import (
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

const leaseForbiddenTrailPath = ".agents/trail.jsonl"

// ParseLease extracts file/glob lease patterns from plain lists or markdown/brief
// `Files:` / `Lease:` sections.
func ParseLease(text string) ([]string, error) {
	var out []string
	mdClose := ""
	inFiles := false
	hasFilesHeader := leaseHasFilesSection(text)
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(raw)
		var skip, stop bool
		mdClose, skip, stop = leaseCheckFenceOrStop(line, mdClose)
		if stop {
			break
		}
		if skip {
			continue
		}
		handled, keepIn, items := leaseParseLine(line, hasFilesHeader, inFiles)
		inFiles = keepIn
		if !handled {
			continue
		}
		var err error
		if out, err = leaseNormalizeTokens(items, out); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func leaseNormalizeTokens(items, out []string) ([]string, error) {
	for _, item := range items {
		clean, err := NormalizeLeasePattern(item)
		if err != nil {
			return nil, err
		}
		if clean != "" {
			out = append(out, clean)
		}
	}
	return out, nil
}

// NormalizeLeasePattern normalizes a single file/glob lease pattern and rejects
// absolute paths, parent traversals, or patterns covering .agents/trail.jsonl.
func NormalizeLeasePattern(p string) (string, error) {
	p = strings.TrimSpace(strings.Trim(strings.TrimSpace(p), "`\"'"))
	if p == "" {
		return "", nil
	}
	slash := filepath.ToSlash(p)
	if strings.HasPrefix(slash, "/") || strings.Contains(slash, "..") {
		return "", fmt.Errorf("invalid lease pattern %q", p)
	}
	hasDirSlash := strings.HasSuffix(slash, "/")
	cleaned := path.Clean(slash)
	if cleaned == "" || cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.HasPrefix(cleaned, "/") {
		return "", fmt.Errorf("invalid lease pattern %q", p)
	}
	if hasDirSlash {
		cleaned += "/"
	}
	if leaseMatchesForbiddenTrail(cleaned) {
		return "", fmt.Errorf("lease pattern %q may not match %s", p, leaseForbiddenTrailPath)
	}
	return cleaned, nil
}

func leaseCleanRelPath(relPath string) (string, bool) {
	if relPath == "" {
		return "", false
	}
	slash := filepath.ToSlash(relPath)
	if slash == "." || strings.HasPrefix(slash, "/") || slices.Contains(strings.Split(slash, "/"), "..") {
		return "", false
	}
	cleaned := path.Clean(slash)
	if cleaned == "" || cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.HasPrefix(cleaned, "/") {
		return "", false
	}
	return cleaned, true
}

// MatchesAnyLease reports whether relPath matches at least one normalized lease pattern.
func MatchesAnyLease(patterns []string, relPath string) bool {
	clean, ok := leaseCleanRelPath(relPath)
	if !ok {
		return false
	}
	for _, pat := range patterns {
		if MatchLeasePattern(pat, clean) {
			return true
		}
	}
	return false
}

// MatchLeasePattern reports whether repo-relative slash path relPath matches pat,
// supporting trailing `/` directory prefixes and recursive `**` segment globs.
func MatchLeasePattern(pat, relPath string) bool {
	clean, ok := leaseCleanRelPath(relPath)
	if !ok {
		return false
	}
	if strings.HasSuffix(pat, "/") {
		return clean == strings.TrimSuffix(pat, "/") || strings.HasPrefix(clean, pat)
	}
	if !strings.Contains(pat, "**") {
		ok, err := path.Match(pat, clean)
		return err == nil && ok
	}
	return leaseMatchSegments(strings.Split(pat, "/"), strings.Split(clean, "/"))
}

func leaseStripHeadingHashes(line string) (string, bool) {
	if !strings.HasPrefix(line, "#") {
		return line, false
	}
	return strings.TrimSpace(strings.TrimLeft(line, "#")), true
}

func leaseParseHeader(line string) (string, bool) {
	body, _ := leaseStripHeadingHashes(line)
	low := strings.ToLower(body)
	if strings.HasPrefix(low, "files:") || strings.HasPrefix(low, "lease:") {
		_, rest, _ := strings.Cut(body, ":")
		return rest, true
	}
	return "", false
}

func leaseHasFilesSection(text string) bool {
	mdClose := ""
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(raw)
		var skip, stop bool
		mdClose, skip, stop = leaseCheckFenceOrStop(line, mdClose)
		if stop {
			return false
		}
		if skip {
			continue
		}
		if _, ok := leaseParseHeader(line); ok {
			return true
		}
	}
	return false
}

func leaseToggleMarkdownFence(trimmed, curClose string) (string, bool) {
	if curClose != "" {
		if strings.HasPrefix(trimmed, curClose) && strings.TrimLeft(trimmed, string(curClose[0])) == "" {
			return "", true
		}
		return curClose, false
	}
	if len(trimmed) < 3 || (trimmed[0] != '`' && trimmed[0] != '~') {
		return "", false
	}
	ch := trimmed[0]
	rest := strings.TrimLeft(trimmed, string(ch))
	n := len(trimmed) - len(rest)
	if n < 3 || (ch == '`' && strings.ContainsRune(rest, '`')) {
		return "", false
	}
	return strings.Repeat(string(ch), n), true
}

func leaseIsUntrustedBoundary(trimmed string) bool {
	return strings.EqualFold(trimmed, "[fyr_worker_capsule]") ||
		(strings.HasPrefix(trimmed, "=====") && strings.Contains(strings.ToLower(trimmed), " begin data "))
}

func leaseCheckFenceOrStop(trimmed, mdClose string) (string, bool, bool) {
	if next, toggled := leaseToggleMarkdownFence(trimmed, mdClose); toggled {
		return next, true, false
	}
	if mdClose != "" {
		return mdClose, true, false
	}
	return mdClose, false, leaseIsUntrustedBoundary(trimmed)
}

func leaseParseLine(line string, hasHeader, inFiles bool) (bool, bool, []string) {
	if line == "" {
		return false, inFiles, nil
	}
	if rest, ok := leaseParseHeader(line); ok {
		return true, true, leaseSplitTokens(rest)
	}
	if strings.HasPrefix(line, "#") {
		return false, false, nil
	}
	if hasHeader {
		if !inFiles {
			return false, false, nil
		}
		item, ok := leaseStripBulletPrefix(line)
		if !ok {
			return false, false, nil
		}
		return true, true, leaseSplitTokens(item)
	}
	item, _ := leaseStripBulletPrefix(line)
	return true, false, leaseSplitTokens(item)
}

func leaseStripBulletPrefix(line string) (string, bool) {
	for _, p := range []string{"- ", "* "} {
		if strings.HasPrefix(line, p) {
			return strings.TrimSpace(line[len(p):]), true
		}
	}
	return line, false
}

func leaseSplitTokens(s string) []string {
	var out []string
	for _, field := range strings.FieldsFunc(s, func(r rune) bool {
		return r == ',' || r == ' ' || r == '\t'
	}) {
		tok := strings.Trim(field, "`\"'")
		if tok != "" {
			out = append(out, tok)
		}
	}
	return out
}

func leaseMatchesForbiddenTrail(pat string) bool {
	low := strings.ToLower(pat)
	clean := strings.TrimSuffix(low, "/")
	if clean == ".agents" || clean == leaseForbiddenTrailPath {
		return true
	}
	return MatchLeasePattern(low, leaseForbiddenTrailPath)
}

func collapseLeaseDoubleStars(pats []string) []string {
	out := make([]string, 0, len(pats))
	for _, seg := range pats {
		if seg == "**" && len(out) > 0 && out[len(out)-1] == "**" {
			continue
		}
		out = append(out, seg)
	}
	return out
}

func leaseMatchSegments(pats, segs []string) bool {
	prev := make([]bool, len(segs)+1)
	prev[0] = true
	for _, pat := range collapseLeaseDoubleStars(pats) {
		prev = leaseStepSegment(pat, segs, prev)
	}
	return prev[len(segs)]
}

func leaseStepSegment(pat string, segs []string, prev []bool) []bool {
	curr := make([]bool, len(segs)+1)
	if pat == "**" {
		matched := false
		for j := 0; j <= len(segs); j++ {
			matched = matched || prev[j]
			curr[j] = matched
		}
		return curr
	}
	for j := 1; j <= len(segs); j++ {
		if !prev[j-1] {
			continue
		}
		ok, err := path.Match(pat, segs[j-1])
		curr[j] = err == nil && ok
	}
	return curr
}
