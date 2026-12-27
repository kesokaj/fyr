package search

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/hooks/guard"
)

func TestLookupWatchdogSummaryRoleROAndSymlinkReject(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	seedWatchdogSummaryDB(t, home)

	// Direct roDSN query must not create state dir or watchdog-agy temp dirs.
	role, name, found := lookupWatchdogSummaryRoleCtx(context.Background(), home, "conv-self")
	if !found || role != "self" || name != "self" {
		t.Fatalf("lookupWatchdogSummaryRoleCtx(conv-self) = (%q, %q, %v), want (self, self, true)", role, name, found)
	}
	entries, err := os.ReadDir(home)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name() != ".gemini" {
			t.Fatalf("unexpected side-effect entry %q in home dir after roDSN lookup", e.Name())
		}
	}
	// Missing conversation returns sql.ErrNoRows handled cleanly without copy fallback.
	roleMiss, _, foundMiss := lookupWatchdogSummaryRoleCtx(context.Background(), home, "conv-missing")
	if foundMiss || roleMiss != "main" {
		t.Fatalf("lookupWatchdogSummaryRoleCtx(conv-missing) = (%q, %v), want (main, false)", roleMiss, foundMiss)
	}

	// Symlinked -wal companion must be refused fail-closed.
	agyDir := filepath.Join(home, ".gemini", "antigravity-cli")
	walTarget := filepath.Join(t.TempDir(), "evil.wal")
	if err := os.WriteFile(walTarget, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	walLink := filepath.Join(agyDir, "conversation_summaries.db-wal")
	_ = os.Remove(walLink)
	if err := os.Symlink(walTarget, walLink); err != nil {
		t.Fatal(err)
	}
	if r, _, ok := lookupWatchdogSummaryRoleCtx(context.Background(), home, "conv-self"); ok || r != "main" {
		t.Fatalf("expected symlinked -wal to be refused, got (%q, %v)", r, ok)
	}
}

func TestIsAuditSubagentRoleClassification(t *testing.T) {
	t.Parallel()
	cases := []struct {
		role      string
		wantAudit bool
		wantBuild bool
		wantCap   int
	}{
		{"", false, false, 40},
		{"   ", false, false, 40},
		{"main", false, false, 40},
		{" MAIN ", false, false, 40},
		{"self", false, true, 120},
		{"SELF", false, true, 120},
		{"builder", false, true, 120},
		{"Builder", false, true, 120},
		{"builder-1", false, true, 120},
		{"builder_slice", false, true, 120},
		{"workflow-builder-8a62522f", false, true, 120},
		{"workflow_builder_1", false, true, 120},
		{"coder", false, true, 120},
		{"coder-2", false, true, 120},
		{"worker", true, false, 40},
		{"worker-1", true, false, 40},
		{"worker-2", true, false, 40},
		{"worker-x", true, false, 40},
		{"implementer", true, false, 40},
		{"reviewer", true, false, 40},
		{"workflow-reviewer-abc", true, false, 40},
		{"security", true, false, 40},
		{"security-audit", true, false, 40},
		{"verifier", true, false, 40},
		{"explorer", true, false, 40},
		{"dreamer", true, false, 40},
		{"documentation", true, false, 40},
		{"research", true, false, 40},
		{"sub-extra", true, false, 40},
		{"judge", true, false, 40},
		{"custom-role", true, false, 40},
		{"custom-audit", true, false, 40},
		{"unknown-role", true, false, 40},
		{"workflow-", true, false, 40},
	}
	for _, tc := range cases {
		if got := IsAuditSubagentRole(tc.role); got != tc.wantAudit {
			t.Errorf("IsAuditSubagentRole(%q) = %v, want %v", tc.role, got, tc.wantAudit)
		}
		if got := IsBuilderSubagentRole(tc.role); got != tc.wantBuild {
			t.Errorf("IsBuilderSubagentRole(%q) = %v, want %v", tc.role, got, tc.wantBuild)
		}
		if _, capAt := SubagentBudgetCap(tc.role); capAt != tc.wantCap {
			t.Errorf("SubagentBudgetCap(%q) cap = %d, want %d", tc.role, capAt, tc.wantCap)
		}
	}
}

func TestWatchdogSummaryRoleBoundedROFailOpen(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	seedWatchdogSummaryDB(t, home)

	// Verify hookRODSN emits mode=ro, busy_timeout(15), and query_only(ON).
	dsn := hookRODSN(filepath.Join(home, "sample.db"))
	for _, want := range []string{"mode=ro", "busy_timeout(15)", "query_only(ON)"} {
		if !strings.Contains(dsn, want) {
			t.Fatalf("hookRODSN = %q, want substring %q", dsn, want)
		}
	}

	// Add a named subagent row for status matrix coverage.
	summaryPath := filepath.Join(home, ".gemini", "antigravity-cli", "conversation_summaries.db")
	wdb, err := sql.Open("sqlite", DSN(summaryPath))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := wdb.Exec(`INSERT INTO conversation_summaries VALUES ('conv-rev', '2026-11-18T10:00:00Z', '[]', 'reviewer', 'conv-main')`); err != nil {
		wdb.Close()
		t.Fatal(err)
	}
	wdb.Close()

	deps := guard.WatchdogRoleDeps{RODSN: hookRODSN, OpenCopy: nil}

	// 1. Confirmed main row -> ("main", "", found=false, confirmedMain=true).
	role, name, found, confirmedMain := guard.LookupWatchdogSummaryRoleStatusCtx(context.Background(), home, "conv-main", deps)
	if role != "main" || name != "" || found || !confirmedMain {
		t.Fatalf("conv-main status = (%q, %q, %v, %v), want (main, \"\", false, true)", role, name, found, confirmedMain)
	}
	// Thin wrapper preserves found=true for confirmed main row (SD91 preamble guard).
	if wr, _, wfound := guard.LookupWatchdogSummaryRoleCtx(context.Background(), home, "conv-main", deps); wr != "main" || !wfound {
		t.Fatalf("thin wrapper conv-main = (%q, %v), want (main, true)", wr, wfound)
	}

	// 2. Subagent rows -> found=true, confirmedMain=false.
	role, name, found, confirmedMain = guard.LookupWatchdogSummaryRoleStatusCtx(context.Background(), home, "conv-self", deps)
	if role != "self" || name != "self" || !found || confirmedMain {
		t.Fatalf("conv-self status = (%q, %q, %v, %v), want (self, self, true, false)", role, name, found, confirmedMain)
	}
	role, name, found, confirmedMain = guard.LookupWatchdogSummaryRoleStatusCtx(context.Background(), home, "conv-rev", deps)
	if role != "reviewer" || name != "reviewer" || !found || confirmedMain {
		t.Fatalf("conv-rev status = (%q, %q, %v, %v), want (reviewer, reviewer, true, false)", role, name, found, confirmedMain)
	}

	// 3. Missing row -> ("main", "", false, false).
	role, name, found, confirmedMain = guard.LookupWatchdogSummaryRoleStatusCtx(context.Background(), home, "conv-missing", deps)
	if role != "main" || name != "" || found || confirmedMain {
		t.Fatalf("conv-missing status = (%q, %q, %v, %v), want (main, \"\", false, false)", role, name, found, confirmedMain)
	}

	// 4. Exclusive SQLite lock (D8): bounded RO fails open in < 100ms, never confirms main, never invokes OpenCopy.
	lockDB, err := sql.Open("sqlite", DSN(summaryPath))
	if err != nil {
		t.Fatal(err)
	}
	defer lockDB.Close()
	lockConn, err := lockDB.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer lockConn.Close()
	if _, err := lockConn.ExecContext(context.Background(), `PRAGMA locking_mode=EXCLUSIVE; BEGIN EXCLUSIVE`); err != nil {
		t.Fatalf("acquire exclusive lock: %v", err)
	}
	defer func() { _, _ = lockConn.ExecContext(context.Background(), `ROLLBACK; PRAGMA locking_mode=NORMAL`) }()

	start := time.Now()
	role, name, found, confirmedMain = guard.LookupWatchdogSummaryRoleStatusCtx(context.Background(), home, "conv-main", deps)
	elapsed := time.Since(start)
	if role != "main" || name != "" || found || confirmedMain {
		t.Fatalf("locked conv-main status = (%q, %q, %v, %v), want (main, \"\", false, false)", role, name, found, confirmedMain)
	}
	if elapsed >= 100*time.Millisecond {
		t.Fatalf("locked LookupWatchdogSummaryRoleStatusCtx took %v, want < 100ms", elapsed)
	}

	// Short ctx (<= 500ms) skips OpenCopy even when OpenCopy is supplied.
	copyCalls := 0
	shortCtx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	spyDeps := guard.WatchdogRoleDeps{
		RODSN: hookRODSN,
		OpenCopy: func(dir, file, tmp string) (*sql.DB, error) {
			copyCalls++
			return openCopy(dir, file, tmp)
		},
	}
	start = time.Now()
	role, name, found, confirmedMain = guard.LookupWatchdogSummaryRoleStatusCtx(shortCtx, home, "conv-main", spyDeps)
	elapsed = time.Since(start)
	if copyCalls != 0 {
		t.Fatalf("short ctx invoked OpenCopy %d times, want 0", copyCalls)
	}
	if role != "main" || name != "" || found || confirmedMain {
		t.Fatalf("locked short-ctx status = (%q, %q, %v, %v), want (main, \"\", false, false)", role, name, found, confirmedMain)
	}
	if elapsed >= 100*time.Millisecond {
		t.Fatalf("locked short-ctx lookup took %v, want < 100ms", elapsed)
	}
}
