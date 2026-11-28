package gate

import (
	"os"
	"strings"

	"github.com/kesokaj/fyr/internal/trail"
)

func loadLeasePatterns(opts GateOptions) ([]string, error) {
	var patterns []string
	for _, raw := range opts.Lease {
		for _, p := range strings.Split(raw, ",") {
			cleaned, err := normalizeLeasePattern(p)
			if err != nil {
				return nil, err
			}
			if cleaned != "" {
				patterns = append(patterns, cleaned)
			}
		}
	}
	if opts.LeaseFile != "" {
		data, err := os.ReadFile(opts.LeaseFile)
		if err != nil {
			return nil, refusef("read lease file %s: %v", opts.LeaseFile, err)
		}
		fromFile, err := ParseLease(string(data))
		if err != nil {
			return nil, err
		}
		if len(fromFile) == 0 {
			return nil, refusef("lease file %s contained no patterns", opts.LeaseFile)
		}
		patterns = append(patterns, fromFile...)
	}
	return patterns, nil
}

// ParseLease extracts file/glob lease patterns from plain lists or markdown/brief
// `Files:` sections, wrapping validation refusals in ErrRefused.
func ParseLease(text string) ([]string, error) {
	out, err := trail.ParseLease(text)
	if err != nil {
		return nil, refusef("%v", err)
	}
	return out, nil
}

func normalizeLeasePattern(p string) (string, error) {
	out, err := trail.NormalizeLeasePattern(p)
	if err != nil {
		return "", refusef("%v", err)
	}
	return out, nil
}

func matchesAnyLease(patterns []string, relPath string) bool {
	return trail.MatchesAnyLease(patterns, relPath)
}
