package trail

import (
	"path"
	"slices"
	"strings"
)

var todoLogGenericRoots = map[string]bool{
	"": true, ".": true, "skills": true, "rules": true, "workflows": true, "agents": true, "commands": true,
}

func todoLogIsUnsafeProposalPath(slashed string) bool {
	if strings.HasPrefix(slashed, "/") {
		return true
	}
	if len(slashed) >= 2 && slashed[1] == ':' && ((slashed[0] >= 'a' && slashed[0] <= 'z') || (slashed[0] >= 'A' && slashed[0] <= 'Z')) {
		return true
	}
	return slices.Contains(strings.Split(slashed, "/"), "..")
}

// NormalizeProposalFilePath canonicalizes comma-separated proposal File paths.
func NormalizeProposalFilePath(raw string) string {
	cleaned := strings.NewReplacer("`", "", "\"", "", "'", "").Replace(raw)
	seen := map[string]bool{}
	var out []string
	for _, part := range strings.Split(cleaned, ",") {
		slashed := strings.ReplaceAll(strings.TrimSpace(part), "\\", "/")
		if slashed == "" || todoLogIsUnsafeProposalPath(slashed) {
			continue
		}
		seg := strings.TrimSuffix(strings.ToLower(path.Clean(slashed)), "/")
		if todoLogIsUnsafeProposalPath(seg) || todoLogGenericRoots[seg] || seen[seg] {
			continue
		}
		seen[seg] = true
		out = append(out, seg)
	}
	slices.Sort(out)
	return strings.Join(out, ",")
}
