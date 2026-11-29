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
	inFiles := false
	hasFilesHeader := leaseHasFilesSection(text)
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(raw)
		handled, keepIn, items := leaseParseLine(line, hasFilesHeader, inFiles)
		inFiles = keepIn
		if !handled {
			continue
		}
		for _, item := range items {
			clean, err := NormalizeLeasePattern(item)
			if err != nil {
				return nil, err
			}
			if clean != "" {
				out = append(out, clean)
			}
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
	for _, raw := range strings.Split(text, "\n") {
		if _, ok := leaseParseHeader(strings.TrimSpace(raw)); ok {
			return true
		}
	}
	return false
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
	clean := strings.TrimSuffix(pat, "/")
	if clean == ".agents" || clean == leaseForbiddenTrailPath {
		return true
	}
	return MatchLeasePattern(pat, leaseForbiddenTrailPath)
}

func leaseMatchSegments(pats, segs []string) bool {
	if len(pats) == 0 {
		return len(segs) == 0
	}
	if pats[0] == "**" {
		for i := 0; i <= len(segs); i++ {
			if leaseMatchSegments(pats[1:], segs[i:]) {
				return true
			}
		}
		return false
	}
	if len(segs) == 0 {
		return false
	}
	ok, err := path.Match(pats[0], segs[0])
	return err == nil && ok && leaseMatchSegments(pats[1:], segs[1:])
}
