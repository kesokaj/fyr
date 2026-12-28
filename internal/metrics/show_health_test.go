package metrics

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/metrics/show"
	"github.com/kesokaj/fyr/internal/search"
)

func TestSubagentCapForRoleAlignedWithSearch(t *testing.T) {
	t.Parallel()
	cases := []struct {
		role      string
		wantAudit bool
		wantCap   int
	}{
		// Empty/blank subagent agent_type intentionally falls back to AuditSubagentCap (40),
		// whereas search.IsAuditSubagentRole treats empty as unresolved (false).
		{"", false, show.AuditSubagentCap},
		{"   ", false, show.AuditSubagentCap},
		// Main is not an audit subagent role.
		{"main", false, show.BuilderSubagentCap},
		{"MAIN", false, show.BuilderSubagentCap},
		// Builder / coder / self roles get the 120-call budget.
		{"self", false, show.BuilderSubagentCap},
		{"builder", false, show.BuilderSubagentCap},
		{"builder-phase0", false, show.BuilderSubagentCap},
		{"workflow-builder-8a62522f", false, show.BuilderSubagentCap},
		{"coder", false, show.BuilderSubagentCap},
		{"coder-1", false, show.BuilderSubagentCap},
		// Audit, specialized, and custom/unknown roles align on the 40-call audit budget.
		{"worker-1", true, show.AuditSubagentCap},
		{"worker-2", true, show.AuditSubagentCap},
		{"worker-x", true, show.AuditSubagentCap},
		{"implementer", true, show.AuditSubagentCap},
		{"reviewer", true, show.AuditSubagentCap},
		{"workflow-reviewer-abc", true, show.AuditSubagentCap},
		{"security", true, show.AuditSubagentCap},
		{"verifier", true, show.AuditSubagentCap},
		{"explorer", true, show.AuditSubagentCap},
		{"dreamer", true, show.AuditSubagentCap},
		{"documentation", true, show.AuditSubagentCap},
		{"research", true, show.AuditSubagentCap},
		{"sub-extra", true, show.AuditSubagentCap},
		{"judge", true, show.AuditSubagentCap},
		{"custom-role", true, show.AuditSubagentCap},
		{"custom-audit", true, show.AuditSubagentCap},
		{"unknown-role", true, show.AuditSubagentCap},
	}
	for _, tc := range cases {
		if gotAudit := search.IsAuditSubagentRole(tc.role); gotAudit != tc.wantAudit {
			t.Errorf("search.IsAuditSubagentRole(%q) = %v, want %v", tc.role, gotAudit, tc.wantAudit)
		}
		if gotCap := subagentCapForRole(tc.role); gotCap != tc.wantCap {
			t.Errorf("subagentCapForRole(%q) = %d, want %d", tc.role, gotCap, tc.wantCap)
		}
	}
}

func TestSearchDBSessionMetaWindowedBounds(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)
	since := now.AddDate(0, 0, -7)
	inWinMS := now.Add(-2 * time.Hour).UnixMilli()

	setupStore := func(t *testing.T) (string, string, *Store) {
		t.Helper()
		home := t.TempDir()
		proj := filepath.Join(t.TempDir(), "proj")
		if err := os.MkdirAll(filepath.Join(proj, ".agents", "scratch"), 0o755); err != nil {
			t.Fatal(err)
		}
		s := openT(t, Path(home))
		if _, err := s.db.Exec(`INSERT INTO sessions(id, vendor, project_root, started_at, ended_at) VALUES ('M_WIN', 'agy', ?, ?, ?)`,
			proj, inWinMS, inWinMS+60_000); err != nil {
			t.Fatal(err)
		}
		if _, err := s.db.Exec(`INSERT INTO sessions(id, vendor, project_root, parent_id, agent_type, started_at, ended_at) VALUES ('S_WIN', 'agy', ?, 'M_WIN', 'reviewer', ?, ?)`,
			proj, inWinMS+1000, inWinMS+5000); err != nil {
			t.Fatal(err)
		}
		return home, proj, s
	}

	t.Run("updated_at_filters_unix_sec_ms_and_rfc3339", func(t *testing.T) {
		t.Parallel()
		home, proj, s := setupStore(t)
		sdb := filepath.Join(proj, ".agents", "scratch", "search.db")
		sqliteT(t, sdb,
			`CREATE TABLE session_meta(conversation_id TEXT PRIMARY KEY, generation_id INT, tool_calls INT, agent_name TEXT, parent_conversation_id TEXT, updated_at TEXT)`,
			// Must-pass: in-window rows (Unix seconds, Unix millis, RFC3339, exact since bound, zero-ts known session).
			fmt.Sprintf(`INSERT INTO session_meta VALUES ('M_WIN', 2, 100, '', '', '%d')`, now.Add(-time.Hour).Unix()),
			fmt.Sprintf(`INSERT INTO session_meta VALUES ('sub-in-ms', 1, 55, 'reviewer', 'M_WIN', '%d')`, now.Add(-30*time.Minute).UnixMilli()),
			fmt.Sprintf(`INSERT INTO session_meta VALUES ('sub-in-rfc', 3, 130, 'builder-1', 'M_WIN', '%s')`, since.Format(time.RFC3339)),
			`INSERT INTO session_meta VALUES ('S_WIN', 1, 45, 'reviewer', 'M_WIN', '0')`,
			// Must-fail: out-of-window rows (before since, at exact now bound, after now, invalid ts, zero-ts unknown historical).
			fmt.Sprintf(`INSERT INTO session_meta VALUES ('old-main', 9, 200, '', '', '%d')`, since.Add(-time.Second).Unix()),
			fmt.Sprintf(`INSERT INTO session_meta VALUES ('old-sub-sec', 4, 88, 'reviewer', 'old-main', '%d')`, since.Add(-48*time.Hour).Unix()),
			fmt.Sprintf(`INSERT INTO session_meta VALUES ('old-sub-ms', 5, 99, 'verifier', 'old-main', '%d')`, since.Add(-24*time.Hour).UnixMilli()),
			fmt.Sprintf(`INSERT INTO session_meta VALUES ('future-sub-at-now', 6, 77, 'security', 'M_WIN', '%s')`, now.Format(time.RFC3339)),
			`INSERT INTO session_meta VALUES ('corrupt-ts-sub', 7, 66, 'reviewer', 'M_WIN', 'not-a-timestamp')`,
			`INSERT INTO session_meta VALUES ('legacy-unknown-zero', 8, 70, 'reviewer', 'old-main', '0')`,
		)
		sum, err := s.Show(ShowOptions{Home: home, Since: since, Now: now})
		if err != nil {
			t.Fatalf("Show: %v", err)
		}
		// Expected compactions: M_WIN(2) + sub-in-ms(1) + sub-in-rfc(3) + S_WIN(1) = 7.
		if sum.Health.SearchDBCompactions != 7 {
			t.Errorf("SearchDBCompactions = %d, want 7 (historical/future/invalid rows must be excluded)", sum.Health.SearchDBCompactions)
		}
		// Expected over-budget subagents: sub-in-ms(55>40), sub-in-rfc(130>120), S_WIN(45>40) = 3.
		if sum.Health.SubagentsOverBudget != 3 {
			t.Errorf("SubagentsOverBudget = %d, want 3 (out-of-window subagents must be excluded)", sum.Health.SubagentsOverBudget)
		}
	})

	t.Run("legacy_schema_without_timestamp_uses_windowed_session_membership", func(t *testing.T) {
		t.Parallel()
		home, proj, s := setupStore(t)
		sdb := filepath.Join(proj, ".agents", "scratch", "search.db")
		sqliteT(t, sdb,
			`CREATE TABLE session_meta(conversation_id TEXT PRIMARY KEY, generation_id INT, tool_calls INT, agent_name TEXT, parent_conversation_id TEXT)`,
			// Must-pass: in-window main, in-window sub, and sub whose parent is in-window main.
			`INSERT INTO session_meta VALUES ('M_WIN', 2, 150, '', '')`,
			`INSERT INTO session_meta VALUES ('S_WIN', 1, 45, 'reviewer', 'M_WIN')`,
			`INSERT INTO session_meta VALUES ('child-of-win', 1, 48, 'explorer', 'M_WIN')`,
			// Must-fail: historical main, historical sub under old parent, orphan sub not in windowed set.
			`INSERT INTO session_meta VALUES ('M_OLD', 10, 200, '', '')`,
			`INSERT INTO session_meta VALUES ('sub-of-old', 5, 80, 'reviewer', 'M_OLD')`,
			`INSERT INTO session_meta VALUES ('orphan-reviewer-old', 4, 90, 'reviewer', '')`,
		)
		sum, err := s.Show(ShowOptions{Home: home, Since: since, Now: now})
		if err != nil {
			t.Fatalf("Show: %v", err)
		}
		// Expected compactions: M_WIN(2) + S_WIN(1) + child-of-win(1) = 4.
		if sum.Health.SearchDBCompactions != 4 {
			t.Errorf("SearchDBCompactions = %d, want 4 (legacy non-window rows must be excluded)", sum.Health.SearchDBCompactions)
		}
		// Expected over-budget subagents: S_WIN(45>40), child-of-win(48>40) = 2.
		if sum.Health.SubagentsOverBudget != 2 {
			t.Errorf("SubagentsOverBudget = %d, want 2 (legacy non-window subagents must be excluded)", sum.Health.SubagentsOverBudget)
		}
	})
}
