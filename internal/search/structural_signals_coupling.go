package search

import (
	"database/sql"
	"path"
	"sort"
	"strings"

	"github.com/kesokaj/fyr/internal/harness"
	"github.com/kesokaj/fyr/internal/redact"
	"github.com/kesokaj/fyr/internal/symgraph"
)

type hiddenCouplingSummary struct {
	hints        []HiddenCouplingHint
	totalPairs   int
	editPairs    int
	readPairs    int
	totalCoPairs int
}

type pairKindKey struct {
	a, b, kind string
}

func summarizeHiddenCoupling(db *sql.DB, repoRoot string, minCount int, astLinked map[[2]string]bool) hiddenCouplingSummary {
	byKind, allPairs := scanCoActivityByPairKind(db, repoRoot, minCount)
	if len(byKind) == 0 {
		return hiddenCouplingSummary{}
	}
	var hidden []HiddenCouplingHint
	totalMissing := map[[2]string]bool{}
	editMissing := map[[2]string]bool{}
	readMissing := map[[2]string]bool{}
	for k, h := range byKind {
		pair := [2]string{k.a, k.b}
		if astLinked[pair] {
			continue
		}
		hidden = append(hidden, h)
		totalMissing[pair] = true
		switch k.kind {
		case "co_modified", "co_edit":
			editMissing[pair] = true
		case "co_read":
			readMissing[pair] = true
		}
	}
	sortHiddenCouplingHints(hidden)
	return hiddenCouplingSummary{
		hints:        hidden,
		totalPairs:   len(totalMissing),
		editPairs:    len(editMissing),
		readPairs:    len(readMissing),
		totalCoPairs: len(allPairs),
	}
}

func scanCoActivityByPairKind(db *sql.DB, repoRoot string, minCount int) (map[pairKindKey]HiddenCouplingHint, map[[2]string]bool) {
	rows, err := db.Query(`SELECT file_a, file_b, kind, count FROM co_activity WHERE count >= ? ORDER BY count DESC, file_a, file_b`, minCount)
	if err != nil {
		return nil, nil
	}
	defer rows.Close()
	canonRoot := CanonicalizePath("", repoRoot)
	best := map[pairKindKey]HiddenCouplingHint{}
	allPairs := map[[2]string]bool{}
	for rows.Next() {
		var a, b, kind string
		var cnt int
		if rows.Scan(&a, &b, &kind, &cnt) != nil {
			continue
		}
		ra, rb := normalizeRepoRel(repoRoot, canonRoot, a), normalizeRepoRel(repoRoot, canonRoot, b)
		if ra == rb || !keepCouplingPath(ra) || !keepCouplingPath(rb) || isCrossLangTestOrScriptPair(ra, rb) {
			continue
		}
		if ra > rb {
			ra, rb = rb, ra
		}
		allPairs[[2]string{ra, rb}] = true
		pk := pairKindKey{a: ra, b: rb, kind: kind}
		if cur, exists := best[pk]; !exists || cnt > cur.Count {
			best[pk] = HiddenCouplingHint{
				FileA: printable(redact.Redact(ra)),
				FileB: printable(redact.Redact(rb)),
				Kind:  printable(kind),
				Count: cnt,
			}
		}
	}
	return best, allPairs
}

func keepCouplingPath(p string) bool {
	if p == "" || isExcludedASTPath(p) || !symgraph.IsCodePath(p) || symgraph.IsDocPath(p) {
		return false
	}
	return !harness.SecretShaped(path.Base(p))
}

// isCrossLangTestOrScriptPair filters cross-language harness pairs that cannot
// share same-language AST import/call edges: any cross-language pair involving
// a test file (e.g. workflows_test.go <-> workflows/*.py) or a workflow/script
// file under workflows/ or scripts/ (e.g. embed.go <-> workflows/*.py).
func isCrossLangTestOrScriptPair(a, b string) bool {
	if couplingLangFamily(a) == couplingLangFamily(b) {
		return false
	}
	return symgraph.IsTestPath(a) || symgraph.IsTestPath(b) ||
		isWorkflowOrScriptPath(a) || isWorkflowOrScriptPath(b)
}

func couplingLangFamily(p string) string {
	switch strings.ToLower(path.Ext(p)) {
	case ".go":
		return "go"
	case ".py":
		return "py"
	case ".ts", ".tsx", ".js", ".jsx", ".mjs", ".cjs":
		return "js"
	case ".sh", ".bash", ".zsh":
		return "sh"
	default:
		return strings.ToLower(path.Ext(p))
	}
}

func isWorkflowOrScriptPath(p string) bool {
	switch couplingLangFamily(p) {
	case "py", "sh":
	default:
		return false
	}
	norm := strings.ToLower(strings.TrimPrefix(strings.ReplaceAll(p, "\\", "/"), "./"))
	return strings.HasPrefix(norm, "workflows/") || strings.HasPrefix(norm, "scripts/") ||
		strings.Contains(norm, "/workflows/") || strings.Contains(norm, "/scripts/")
}

func queryHiddenCouplingPairs(db *sql.DB, repoRoot string, minCount int, astLinked map[[2]string]bool) []HiddenCouplingHint {
	return summarizeHiddenCoupling(db, repoRoot, minCount, astLinked).hints
}

func sortHiddenCouplingHints(hidden []HiddenCouplingHint) {
	sort.Slice(hidden, func(i, j int) bool {
		if hidden[i].Count != hidden[j].Count {
			return hidden[i].Count > hidden[j].Count
		}
		if hidden[i].Kind != hidden[j].Kind {
			if hidden[i].Kind == "co_modified" || hidden[j].Kind == "co_modified" {
				return hidden[i].Kind == "co_modified"
			}
			return hidden[i].Kind < hidden[j].Kind
		}
		if hidden[i].FileA != hidden[j].FileA {
			return hidden[i].FileA < hidden[j].FileA
		}
		return hidden[i].FileB < hidden[j].FileB
	})
}
