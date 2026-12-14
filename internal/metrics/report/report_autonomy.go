package report

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/kesokaj/fyr/internal/harness"
	"github.com/kesokaj/fyr/internal/search"
	"github.com/kesokaj/fyr/internal/trail"
)

// CountKeptAutoBranches counts local refs/heads/work/auto-* branches across
// candidate git repositories derived from baseRoots and registered projects.
func CountKeptAutoBranches(home, project string, includeSandboxes bool, baseRoots []string, isSandbox func(string, string) bool) int {
	roots := CandidateGitRoots(home, project, includeSandboxes, baseRoots, isSandbox)
	total := 0
	for _, root := range roots {
		out, err := trail.Command(root, "for-each-ref", "--format=%(refname:short)", "refs/heads/work/auto-*").Output()
		if err != nil {
			continue
		}
		total += countNonEmptyLines(string(out))
	}
	return total
}

func countNonEmptyLines(text string) int {
	n := 0
	for _, line := range strings.Split(text, "\n") {
		if strings.TrimSpace(line) != "" {
			n++
		}
	}
	return n
}

// CandidateGitRoots returns sorted, deduplicated readable git main roots from
// baseRoots plus registered projects when project is empty.
func CandidateGitRoots(home, project string, includeSandboxes bool, baseRoots []string, isSandbox func(string, string) bool) []string {
	raw := append([]string(nil), baseRoots...)
	if project == "" && home != "" {
		raw = appendRegisteredRoots(raw, home, includeSandboxes, isSandbox)
	}
	return resolveReadableGitRoots(raw)
}

func appendRegisteredRoots(raw []string, home string, includeSandboxes bool, isSandbox func(string, string) bool) []string {
	projs, err := search.ListProjects(home)
	if err != nil {
		return raw
	}
	for _, p := range projs {
		trimmed := strings.TrimSpace(p.Root)
		if trimmed == "" {
			continue
		}
		clean := filepath.Clean(trimmed)
		if !includeSandboxes && isSandbox != nil && isSandbox(clean, home) {
			continue
		}
		raw = append(raw, clean)
	}
	return raw
}

func resolveReadableGitRoots(raw []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, r := range raw {
		cleanMain, ok := readableGitMainRoot(r)
		if !ok || seen[cleanMain] {
			continue
		}
		seen[cleanMain] = true
		out = append(out, cleanMain)
	}
	sort.Strings(out)
	return out
}

func readableGitMainRoot(r string) (string, bool) {
	fi, err := os.Stat(r)
	if err != nil || !fi.IsDir() {
		return "", false
	}
	mainRoot, _, err := trail.Roots(r)
	if err != nil || mainRoot == "" || !trail.Readable(mainRoot) {
		return "", false
	}
	return filepath.Clean(mainRoot), true
}

// CountProposalsFromBrainDB counts queued/open vs closed proposal records in brain.db.
func CountProposalsFromBrainDB(home, project string) (queued, closed int) {
	db, cleanup, ok := OpenCopySQLiteFile(home, home, harness.StateDir, "brain.db")
	if !ok {
		return 0, 0
	}
	defer cleanup()
	cols := TableCols(db, "records")
	if !cols["kind"] || !cols["status"] || !cols["id"] {
		return 0, 0
	}
	q, args := buildProposalCountQuery(cols, project)
	rows, err := queryProposalStatuses(db, q, args)
	if err != nil {
		return 0, 0
	}
	for _, st := range rows {
		low := strings.ToLower(strings.TrimSpace(st))
		if low == "queued" || low == "open" {
			queued++
		} else {
			closed++
		}
	}
	return queued, closed
}

func buildProposalCountQuery(cols map[string]bool, project string) (string, []any) {
	q := `SELECT status FROM records WHERE (kind = 'proposal' OR id LIKE 'PROPOSAL-%')`
	proj := strings.TrimSpace(project)
	if proj == "" {
		return q, nil
	}
	clean := filepath.Clean(proj)
	if cols["scope"] && cols["project"] {
		return q + ` AND (scope = ? OR project = ?)`, []any{clean, clean}
	}
	if cols["scope"] {
		return q + ` AND scope = ?`, []any{clean}
	}
	return q, nil
}

func queryProposalStatuses(db *sql.DB, q string, args []any) ([]string, error) {
	rows, err := db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var st string
		if err := rows.Scan(&st); err != nil {
			return nil, err
		}
		out = append(out, st)
	}
	return out, rows.Err()
}

// SIMAttributionCounts summarizes causal attribution counts from brain.db sim_attempts.
type SIMAttributionCounts struct {
	Isolated         int `json:"isolated"`
	Confounded       int `json:"confounded"`
	NoObservedEffect int `json:"no_observed_effect"`
	DuplicateDiff    int `json:"duplicate_diff"`
}

// SelfImprovementEfficiency summarizes unattended learning efficiency and eval skill-load telemetry.
type SelfImprovementEfficiency struct {
	AvgKickoffBytes    *float64 `json:"avg_kickoff_bytes"`
	EvidenceDropped    int      `json:"evidence_dropped"`
	InvalidDrafts      int      `json:"invalid_drafts"`
	DupShortCircuits   int      `json:"duplicate_short_circuits"`
	EvalSessionsSaved  int      `json:"eval_sessions_saved"`
	SkillLoadedTrials  int      `json:"skill_loaded_trials"`
	SkillCheckedTrials int      `json:"skill_checked_trials"`
	SkillLoadRatePct   *float64 `json:"skill_load_rate_pct"`
}

// BuildSelfImprovementEfficiency rolls up background run efficiency and skill-load rate from s.
func BuildSelfImprovementEfficiency(s *Summary) SelfImprovementEfficiency {
	if s == nil {
		return SelfImprovementEfficiency{}
	}
	dr, ar := s.Health.DreamRuns, s.Health.AutoRuns
	eff := SelfImprovementEfficiency{
		AvgKickoffBytes:    combinedAvgKickoffBytes(dr, ar),
		EvidenceDropped:    dr.EvidenceDropped + ar.EvidenceDropped,
		InvalidDrafts:      dr.DraftsInvalid + ar.DraftsInvalid,
		DupShortCircuits:   dr.DupShortCircuits + ar.DupShortCircuits,
		EvalSessionsSaved:  dr.EvalSessionsSaved + ar.EvalSessionsSaved,
		SkillLoadedTrials:  s.Health.SkillLoadedTrials,
		SkillCheckedTrials: s.Health.SkillCheckedTrials,
		SkillLoadRatePct:   s.Health.SkillLoadRatePct,
	}
	if eff.SkillLoadRatePct == nil && eff.SkillCheckedTrials > 0 {
		pct := Round4(float64(eff.SkillLoadedTrials) * 100.0 / float64(eff.SkillCheckedTrials))
		eff.SkillLoadRatePct = &pct
	}
	return eff
}

func combinedAvgKickoffBytes(dr, ar BackgroundKindStats) *float64 {
	if n := dr.KickoffRuns + ar.KickoffRuns; n > 0 {
		avg := Round4(float64(dr.KickoffBytesTotal+ar.KickoffBytesTotal) / float64(n))
		return &avg
	}
	if ar.AvgKickoffBytes != nil {
		v := *ar.AvgKickoffBytes
		return &v
	}
	if dr.AvgKickoffBytes != nil {
		v := *dr.AvgKickoffBytes
		return &v
	}
	return nil
}

func simAttributionOf(s *Summary) SIMAttributionCounts {
	if s == nil || s.SIM == nil {
		return SIMAttributionCounts{}
	}
	return s.SIM.Attribution
}

func selfImprovementEfficiencyTable(s *Summary) Table {
	eff := BuildSelfImprovementEfficiency(s)
	return Table{
		Head: []string{"Metric", "Value"},
		Rows: [][]string{
			{"Avg kickoff bytes", FmtFloatPtr(eff.AvgKickoffBytes, "%.0f")},
			{"Evidence dropped", fmt.Sprint(eff.EvidenceDropped)},
			{"Invalid drafts", fmt.Sprint(eff.InvalidDrafts)},
			{"Duplicate short-circuits", fmt.Sprint(eff.DupShortCircuits)},
			{"Eval sessions saved", fmt.Sprint(eff.EvalSessionsSaved)},
			{"Skill-load rate", FmtPctRatio(eff.SkillLoadRatePct, eff.SkillLoadedTrials, eff.SkillCheckedTrials)},
		},
	}
}

func backgroundAutonomySection(s *Summary) reportSection {
	dr := s.Health.DreamRuns
	ar := s.Health.AutoRuns
	t := Table{
		Head: []string{"Metric", "Value"},
		Rows: [][]string{
			{"Dream runs (pass / fail)", fmt.Sprintf("%d (%d / %d)", dr.Runs, dr.Passed, dr.Failed)},
			{"Dream mean duration / outputs", fmt.Sprintf("%s (proposals:%d, ratings:%d)", FmtDurationMS(dr.Runs, dr.MeanDurationMS), dr.ProposalsWritten, dr.RatingsWritten)},
			{"Auto runs (pass / fail)", fmt.Sprintf("%d (%d / %d)", ar.Runs, ar.Passed, ar.Failed)},
			{"Auto workers run / applied commits", fmt.Sprintf("%d / %d", ar.WorkersRan, ar.Applied)},
			{"Session ratings (outcome / token efficiency)", fmt.Sprintf("%d (%s / %s)", s.A.RatingsCount, FmtFloatPtr(s.A.MeanOutcomeScore, "%.2f"), FmtFloatPtr(s.A.MeanTokenEfficiency, "%.2f"))},
			{"Kept work/auto-* branches", fmt.Sprint(s.Health.KeptAutoBranches)},
			{"PROPOSAL-* records (queued / closed)", fmt.Sprintf("%d / %d", s.Health.ProposalsQueued, s.Health.ProposalsClosed)},
		},
	}
	return reportSection{
		Title:    "Background Autonomy",
		Note:     "Unattended dream and auto sweeps, session ratings, kept auto branches, and proposal queue.",
		Table:    t,
		SubTitle: "Self-Improvement Efficiency",
		SubTable: selfImprovementEfficiencyTable(s),
	}
}

// FmtDurationMS formats a mean millisecond duration, or "n/a" when runs <= 0.
func FmtDurationMS(runs int, ms float64) string {
	if runs <= 0 {
		return "n/a"
	}
	if ms >= 1000 {
		return fmt.Sprintf("%.2fs", ms/1000.0)
	}
	return fmt.Sprintf("%.0fms", ms)
}
