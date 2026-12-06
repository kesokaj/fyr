package check

import (
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

var (
	cleanRoomDeployRemoteRe    = regexp.MustCompile(`\bDEPLOY-remote\b`)
	cleanRoomDeployGCPRe       = regexp.MustCompile(`\bDEPLOY-gcp\b`)
	cleanRoomBarePlaceholderRe = regexp.MustCompile(`^<[^<>]+>$`)
)

// cleanRoomDeployNote emits a non-blocking advisory note when tracked,
// non-noindexed AGENTS.md references DEPLOY-remote or DEPLOY-gcp outside fenced
// code blocks and HTML comments without tracked docs/deploy.md or a concrete
// README.md ## Deploy command block in Git (ADR-547).
func (k *checker) cleanRoomDeployNote(docsFiles []string) string {
	if !slices.Contains(docsFiles, "AGENTS.md") {
		return ""
	}
	data, err := k.readFile("AGENTS.md")
	if err != nil {
		return ""
	}
	refs := cleanRoomAgentDeployRefs(string(data))
	if refs == "" {
		return ""
	}
	if k.cleanRoomHasDeployDoc(docsFiles) || k.cleanRoomHasReadmeDeploy(docsFiles) {
		return ""
	}
	return "clean-room-deploy-note: AGENTS.md references " + refs + " without docs/deploy.md or a concrete README.md ## Deploy command block in Git (ADR-547)"
}

func cleanRoomAgentDeployRefs(text string) string {
	rawLines := splitNormalizedLines(text)
	fenced, _ := scanFences(rawLines)
	hasRemote, hasGCP, inComment := false, false, false
	for i, line := range rawLines {
		if fenced[i] {
			continue
		}
		var clean string
		clean, inComment = stripHTMLComments(line, inComment)
		if cleanRoomDeployRemoteRe.MatchString(clean) {
			hasRemote = true
		}
		if cleanRoomDeployGCPRe.MatchString(clean) {
			hasGCP = true
		}
	}
	switch {
	case hasRemote && hasGCP:
		return "DEPLOY-remote and DEPLOY-gcp"
	case hasRemote:
		return "DEPLOY-remote"
	case hasGCP:
		return "DEPLOY-gcp"
	default:
		return ""
	}
}

func (k *checker) cleanRoomHasDeployDoc(docsFiles []string) bool {
	if !slices.Contains(docsFiles, "docs/deploy.md") {
		return false
	}
	data, err := k.readFile(filepath.FromSlash("docs/deploy.md"))
	if err != nil {
		return false
	}
	inComment := false
	for _, line := range splitNormalizedLines(string(data)) {
		var clean string
		clean, inComment = stripHTMLComments(line, inComment)
		if strings.TrimSpace(clean) != "" {
			return true
		}
	}
	return false
}

func (k *checker) cleanRoomHasReadmeDeploy(docsFiles []string) bool {
	if !slices.Contains(docsFiles, "README.md") {
		return false
	}
	data, err := k.readFile("README.md")
	if err != nil {
		return false
	}
	rawLines := splitNormalizedLines(string(data))
	fenced, blocks := scanFences(rawLines)
	blockByOpen := make(map[int]fencedBlock, len(blocks))
	for _, b := range blocks {
		blockByOpen[b.openIdx] = b
	}
	return cleanRoomReadmeHasConcreteBlock(rawLines, fenced, blockByOpen)
}

func cleanRoomReadmeHasConcreteBlock(rawLines []string, fenced []bool, blockByOpen map[int]fencedBlock) bool {
	inDeploy, inComment := false, false
	for i, line := range rawLines {
		if fenced[i] {
			if b, ok := blockByOpen[i]; ok && inDeploy && !inComment && cleanRoomFenceHasConcreteCmd(b.lines) {
				return true
			}
			continue
		}
		var clean string
		clean, inComment = stripHTMLComments(line, inComment)
		level, title, ok := cleanRoomATXHeading(clean)
		if !ok || level > 2 {
			continue
		}
		inDeploy = level == 2 && cleanRoomIsDeployHeading(title)
	}
	return false
}

func cleanRoomATXHeading(line string) (int, string, bool) {
	m := atxHeadingRe.FindStringSubmatch(line)
	if m == nil {
		return 0, "", false
	}
	return len(m[1]), stripTrailingHashes(strings.TrimSpace(m[2])), true
}

func cleanRoomIsDeployHeading(title string) bool {
	low := strings.ToLower(strings.TrimSpace(title))
	return low == "deploy" || low == "deployment" || strings.HasPrefix(low, "deploy ")
}

func cleanRoomFenceHasConcreteCmd(lines []string) bool {
	for _, line := range lines {
		t := strings.TrimSpace(line)
		if t == "" || strings.HasPrefix(t, "#") || cleanRoomBarePlaceholderRe.MatchString(t) {
			continue
		}
		return true
	}
	return false
}
