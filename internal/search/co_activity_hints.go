package search

import (
	"database/sql"
	"fmt"
	"sort"
	"strings"

	"github.com/kesokaj/fyr/internal/cochange"
	"github.com/kesokaj/fyr/internal/redact"
)

const (
	gitCoChangeMinProb        = 0.60
	sessionCoActivityMinCount = 3
	sessionCoActivityLimit    = 10
	gitCoChangePairLimit      = 50
)

type coChangeHintItem struct {
	key        string
	text       string
	confidence float64
	count      int
}

type sessionCoChangeRow struct {
	fileA string
	fileB string
	kind  string
	count int
}

type gitCoChangePairRow struct {
	project   string
	fileA     string
	fileB     string
	coCommits int
}

type gitCoChangeFileKey struct {
	project string
	file    string
}

func (sc *scope) activeCoChangeHints(paths map[string]bool) []string {
	if len(paths) == 0 || sc == nil || sc.st == nil {
		return nil
	}
	pathList := boundedSortedHintPaths(paths)
	if len(pathList) == 0 {
		return nil
	}
	sessionRows, gitPairs := sc.queryCombinedCoChangeRows(pathList, sessionCoActivityMinCount, cochange.MinCoCommits)
	if len(sessionRows) == 0 && len(gitPairs) == 0 {
		return nil
	}
	session := buildSessionCoChangeHints(paths, sessionRows, sessionCoActivityLimit)
	gitHints := sc.buildGitCoChangeHints(paths, gitPairs, gitCoChangePairLimit, gitCoChangeMinProb)
	return mergeCoChangeHintItems(session, gitHints, 5)
}

func appendAnyStrings(dst []any, vals []string) []any {
	for _, v := range vals {
		dst = append(dst, v)
	}
	return dst
}

func (sc *scope) queryCombinedCoChangeRows(pathList []string, minSessionCount, minCoCommits int) ([]sessionCoChangeRow, []gitCoChangePairRow) {
	q, args := sc.buildCombinedCoChangeQuery(pathList, minSessionCount, minCoCommits)
	rows, err := sc.st.db.Query(q, args...)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "no such table") {
			return sc.querySessionCoActivityFallback(pathList, minSessionCount), nil
		}
		return nil, nil
	}
	defer rows.Close()
	return scanCombinedCoChangeRows(rows)
}

func (sc *scope) buildCombinedCoChangeQuery(pathList []string, minSessionCount, minCoCommits int) (string, []any) {
	ph := placeholders(len(pathList))
	q := `SELECT 's', '', file_a, file_b, kind, count FROM co_activity` +
		` WHERE count >= ? AND (file_a IN (` + ph + `) OR file_b IN (` + ph + `))` +
		` UNION ALL ` +
		`SELECT 'g', project, file_a, file_b, '', co_commits FROM git_cochange` +
		` WHERE co_commits >= ?`
	args := make([]any, 0, 2+len(sc.projects)+4*len(pathList))
	args = append(args, minSessionCount)
	args = appendAnyStrings(args, pathList)
	args = appendAnyStrings(args, pathList)
	args = append(args, minCoCommits)
	if len(sc.projects) > 0 {
		q += ` AND project IN ` + sc.in()
		args = append(args, sc.keys()...)
	}
	q += ` AND (file_a IN (` + ph + `) OR file_b IN (` + ph + `))`
	args = appendAnyStrings(args, pathList)
	args = appendAnyStrings(args, pathList)
	return q, args
}

func scanCombinedCoChangeRows(rows *sql.Rows) ([]sessionCoChangeRow, []gitCoChangePairRow) {
	var coModified, otherSession []sessionCoChangeRow
	var gitPairs []gitCoChangePairRow
	for rows.Next() {
		var src, proj, a, b, kind string
		var count int
		if err := rows.Scan(&src, &proj, &a, &b, &kind, &count); err != nil {
			continue
		}
		if src == "s" {
			row := sessionCoChangeRow{fileA: a, fileB: b, kind: kind, count: count}
			if kind == "co_modified" {
				coModified = append(coModified, row)
			} else {
				otherSession = append(otherSession, row)
			}
		} else {
			gitPairs = append(gitPairs, gitCoChangePairRow{project: proj, fileA: a, fileB: b, coCommits: count})
		}
	}
	if len(coModified) > 0 {
		return coModified, gitPairs
	}
	return otherSession, gitPairs
}

func (sc *scope) querySessionCoActivityFallback(pathList []string, minSessionCount int) []sessionCoChangeRow {
	ph := placeholders(len(pathList))
	q := `SELECT file_a, file_b, kind, count FROM co_activity WHERE count >= ? AND (file_a IN (` + ph + `) OR file_b IN (` + ph + `))`
	args := make([]any, 0, 1+2*len(pathList))
	args = append(args, minSessionCount)
	args = appendAnyStrings(args, pathList)
	args = appendAnyStrings(args, pathList)
	rows, err := sc.st.db.Query(q, args...)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var coModified, other []sessionCoChangeRow
	for rows.Next() {
		var r sessionCoChangeRow
		if err := rows.Scan(&r.fileA, &r.fileB, &r.kind, &r.count); err != nil {
			continue
		}
		if r.kind == "co_modified" {
			coModified = append(coModified, r)
		} else {
			other = append(other, r)
		}
	}
	if len(coModified) > 0 {
		return coModified
	}
	return other
}

func buildSessionCoChangeHints(paths map[string]bool, rows []sessionCoChangeRow, limit int) []coChangeHintItem {
	if len(rows) == 0 {
		return nil
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].count != rows[j].count {
			return rows[i].count > rows[j].count
		}
		if rows[i].fileA != rows[j].fileA {
			return rows[i].fileA < rows[j].fileA
		}
		if rows[i].fileB != rows[j].fileB {
			return rows[i].fileB < rows[j].fileB
		}
		return rows[i].kind < rows[j].kind
	})
	filtered := make([]sessionCoChangeRow, 0, len(rows))
	for _, r := range rows {
		if !isExcludedGraphCoChangePair(r.fileA, r.fileB) {
			filtered = append(filtered, r)
		}
	}
	if limit > 0 && len(filtered) > limit {
		filtered = filtered[:limit]
	}
	out := make([]coChangeHintItem, 0, len(filtered))
	for _, r := range filtered {
		fa, fb := printable(redact.Redact(r.fileA)), printable(redact.Redact(r.fileB))
		out = append(out, coChangeHintItem{
			key:        coChangeHintKey(paths, r.fileA, r.fileB),
			text:       fmt.Sprintf("%s <-> %s (%s: %d)", fa, fb, printable(r.kind), r.count),
			confidence: sessionCoActivityConfidence(r.kind, r.count),
			count:      r.count,
		})
	}
	return out
}

func (sc *scope) fetchGitCoChangeFileCommits(pairs []gitCoChangePairRow) map[gitCoChangeFileKey]int {
	byProject := map[string][]string{}
	seen := make(map[gitCoChangeFileKey]bool, len(pairs)*2)
	for _, p := range pairs {
		for _, f := range [2]string{p.fileA, p.fileB} {
			k := gitCoChangeFileKey{project: p.project, file: f}
			if !seen[k] {
				seen[k] = true
				byProject[p.project] = append(byProject[p.project], f)
			}
		}
	}
	projects := make([]string, 0, len(byProject))
	for proj := range byProject {
		projects = append(projects, proj)
	}
	sort.Strings(projects)
	clauses := make([]string, 0, len(projects))
	args := make([]any, 0, len(seen)+len(projects))
	for _, proj := range projects {
		files := byProject[proj]
		sort.Strings(files)
		clauses = append(clauses, `(project = ? AND file IN (`+placeholders(len(files))+`))`)
		args = append(args, proj)
		args = appendAnyStrings(args, files)
	}
	q := `SELECT project, file, commits FROM git_cochange_files WHERE ` + strings.Join(clauses, " OR ")
	rows, err := sc.st.db.Query(q, args...)
	if err != nil {
		return nil
	}
	defer rows.Close()
	out := make(map[gitCoChangeFileKey]int, len(seen))
	for rows.Next() {
		var k gitCoChangeFileKey
		var commits int
		if err := rows.Scan(&k.project, &k.file, &commits); err == nil {
			out[k] = commits
		}
	}
	return out
}

func (sc *scope) buildGitCoChangeHints(paths map[string]bool, pairs []gitCoChangePairRow, limit int, minProb float64) []coChangeHintItem {
	if len(pairs) == 0 {
		return nil
	}
	sort.Slice(pairs, func(i, j int) bool {
		if pairs[i].coCommits != pairs[j].coCommits {
			return pairs[i].coCommits > pairs[j].coCommits
		}
		if pairs[i].fileA != pairs[j].fileA {
			return pairs[i].fileA < pairs[j].fileA
		}
		if pairs[i].fileB != pairs[j].fileB {
			return pairs[i].fileB < pairs[j].fileB
		}
		return pairs[i].project < pairs[j].project
	})
	filtered := filterGitCoChangePairs(pairs, limit)
	if len(filtered) == 0 {
		return nil
	}
	fileCommits := sc.fetchGitCoChangeFileCommits(filtered)
	var out []coChangeHintItem
	for _, p := range filtered {
		commitsA := fileCommits[gitCoChangeFileKey{project: p.project, file: p.fileA}]
		commitsB := fileCommits[gitCoChangeFileKey{project: p.project, file: p.fileB}]
		prob := targetDirectionalProb(paths, p.fileA, p.fileB, p.coCommits, commitsA, commitsB)
		if prob < minProb {
			continue
		}
		fa, fb := printable(redact.Redact(p.fileA)), printable(redact.Redact(p.fileB))
		out = append(out, coChangeHintItem{
			key:        coChangeHintKey(paths, p.fileA, p.fileB),
			text:       fmt.Sprintf("%s <-> %s (git_cochange: %d, p=%.2f)", fa, fb, p.coCommits, prob),
			confidence: prob,
			count:      p.coCommits,
		})
	}
	return out
}

func filterGitCoChangePairs(pairs []gitCoChangePairRow, limit int) []gitCoChangePairRow {
	filtered := make([]gitCoChangePairRow, 0, len(pairs))
	for _, p := range pairs {
		if !isExcludedGraphCoChangePair(p.fileA, p.fileB) {
			filtered = append(filtered, p)
		}
	}
	if limit > 0 && len(filtered) > limit {
		filtered = filtered[:limit]
	}
	return filtered
}

func boundedSortedHintPaths(paths map[string]bool) []string {
	pathList := sortedMapKeys(paths)
	if len(pathList) > 200 {
		return pathList[:200]
	}
	return pathList
}

func targetDirectionalProb(paths map[string]bool, a, b string, coCommits, commitsA, commitsB int) float64 {
	switch {
	case paths[a] && !paths[b]:
		return cochange.DirectionalProb(coCommits, commitsA)
	case paths[b] && !paths[a]:
		return cochange.DirectionalProb(coCommits, commitsB)
	default:
		return max(cochange.DirectionalProb(coCommits, commitsA), cochange.DirectionalProb(coCommits, commitsB))
	}
}

func coChangeHintKey(paths map[string]bool, a, b string) string {
	switch {
	case paths[a] && !paths[b]:
		return b
	case paths[b] && !paths[a]:
		return a
	case a <= b:
		return a + "\x00" + b
	default:
		return b + "\x00" + a
	}
}

func sessionCoActivityConfidence(kind string, count int) float64 {
	if count <= 0 {
		return 0
	}
	base := float64(count) / float64(count+2)
	if kind != "co_modified" {
		return base * 0.5
	}
	return base
}

func coChangeHintRanksHigher(a, b coChangeHintItem) bool {
	if a.confidence != b.confidence {
		return a.confidence > b.confidence
	}
	if a.count != b.count {
		return a.count > b.count
	}
	return a.text < b.text
}

func mergeCoChangeHintItems(session, gitHints []coChangeHintItem, limit int) []string {
	best := make(map[string]coChangeHintItem, len(session)+len(gitHints))
	for _, it := range append(session, gitHints...) {
		if cur, ok := best[it.key]; !ok || coChangeHintRanksHigher(it, cur) {
			best[it.key] = it
		}
	}
	if len(best) == 0 {
		return nil
	}
	merged := make([]coChangeHintItem, 0, len(best))
	for _, it := range best {
		merged = append(merged, it)
	}
	sort.Slice(merged, func(i, j int) bool {
		return coChangeHintRanksHigher(merged[i], merged[j])
	})
	if limit > 0 && len(merged) > limit {
		merged = merged[:limit]
	}
	out := make([]string, len(merged))
	for i, it := range merged {
		out[i] = it.text
	}
	return out
}

func (sc *scope) activeLinkedRecords(paths map[string]bool, brainRefs func(string) []LinkedRecord) []LinkedRecord {
	seen := map[string]LinkedRecord{}
	for _, r := range sc.linkedRecordsForPaths(paths, nil) {
		seen[r.ID] = r
	}
	if brainRefs != nil {
		for _, p := range sortedMapKeys(paths) {
			for _, r := range brainRefs(p) {
				if r.ID != "" {
					seen[r.ID] = r
				}
			}
		}
		refIDs := make([]string, 0, len(seen))
		for id, cur := range seen {
			if cur.Status == "ref" {
				refIDs = append(refIDs, id)
			}
		}
		sort.Strings(refIDs)
		for _, id := range refIDs {
			for _, r := range brainRefs(id) {
				if r.ID == id {
					seen[id] = r
				}
			}
		}
	}
	var out []LinkedRecord
	for _, r := range seen {
		if isActiveLinkedStatus(r.Status) {
			out = append(out, r)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func isActiveLinkedStatus(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "", "ref", "open", "accepted", "current":
		return true
	default:
		return false
	}
}
