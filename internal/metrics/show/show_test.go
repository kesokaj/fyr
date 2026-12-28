package show

import (
	"bytes"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	r "github.com/kesokaj/fyr/internal/metrics/report"
	"github.com/kesokaj/fyr/internal/search"
)

func TestParseFileHashRangeAndReadIntervalMustPassAndMustFail(t *testing.T) {
	t.Parallel()
	ranged, base, s, e := ParseFileHashRange("r:abc123:10-20")
	if !ranged || base != "abc123" || s != 10 || e != 20 {
		t.Fatalf("ParseFileHashRange(ranged) = (%v,%q,%d,%d)", ranged, base, s, e)
	}
	ranged, base, s, e = ParseFileHashRange("f:abc123")
	if ranged || base != "abc123" || s != 1 || e <= 1 {
		t.Fatalf("ParseFileHashRange(full) = (%v,%q,%d,%d)", ranged, base, s, e)
	}
	if r, b, _, _ := ParseFileHashRange("invalid"); r || b != "" {
		t.Fatalf("ParseFileHashRange(invalid) = (%v,%q)", r, b)
	}
	seen := map[string][][2]int{}
	if RecordReadInterval(seen, "a", 1, 20) {
		t.Fatal("first interval should not be redundant")
	}
	if RecordReadInterval(seen, "a", 21, 40) {
		t.Fatal("disjoint interval should not be redundant")
	}
	if !RecordReadInterval(seen, "a", 10, 29) {
		t.Fatal("overlapping interval >=50% should be redundant")
	}
	if RecordReadInterval(seen, "", 1, 10) || RecordReadInterval(seen, "a", 20, 10) {
		t.Fatal("invalid intervals must return false")
	}
}

func TestSummaryAddFinishNumbersAndWrite(t *testing.T) {
	t.Parallel()
	since := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	now := since.Add(48 * time.Hour)
	sum := NewSummary(since, now)
	sum.B.ContextTarget = DefaultContextTarget
	x := Sess{ID: "s1", Vendor: "agy", Start: since.UnixMilli(), End: since.Add(10 * time.Minute).UnixMilli()}
	steps := []Stp{
		{Ext: "1", Kind: "user", TS: since.UnixMilli()},
		{Ext: "2", Kind: "tool", Tool: "Read", Hash: "r:f1:1-20", TS: since.Add(time.Minute).UnixMilli()},
		{Ext: "3", Kind: "tool", Tool: "Read", Hash: "r:f1:1-20", TS: since.Add(2 * time.Minute).UnixMilli()},
		{Ext: "4", Kind: "tool", Tool: "Bash", Hash: "h1", Verbs: []string{"fyr search foo"}, VerbNs: []int{0}, TS: since.Add(3 * time.Minute).UnixMilli()},
		{Ext: "5", Kind: "tool", Tool: "Grep", TS: since.Add(4 * time.Minute).UnixMilli()},
		{Ext: "6", Kind: "generation", In: 100, Out: 50, Ctx: 150, TS: since.Add(5 * time.Minute).UnixMilli()},
	}
	sum.Add(x, steps)
	sum.Finish([]Sess{x}, nil, nil, Estimators{})
	if sum.Sessions["agy"] != 1 || sum.C.SQLiteVerbs["agy"] != 1 || sum.C.GrepCalls["agy"] != 1 || sum.C.RedundantReads["agy"] != 1 {
		t.Fatalf("unexpected summary counters: sessions=%v sqlite=%v grep=%v red=%v", sum.Sessions, sum.C.SQLiteVerbs, sum.C.GrepCalls, sum.C.RedundantReads)
	}
	nums := sum.Numbers()
	if nums["sessions.agy"] != 1 || nums["C.redundant_reads.agy"] != 1 {
		t.Fatalf("unexpected Numbers(): %v", nums)
	}
	var txt, js bytes.Buffer
	sum.WriteText(&txt)
	if !strings.Contains(txt.String(), "metrics 2026-11-01 .. 2026-11-03") {
		t.Fatalf("unexpected text output: %q", txt.String())
	}
	if err := sum.WriteJSON(&js); err != nil || !strings.Contains(js.String(), `"sessions"`) {
		t.Fatalf("WriteJSON err=%v out=%q", err, js.String())
	}
}

func TestSubagentCapAndRoleCohortAccumulation(t *testing.T) {
	t.Parallel()
	if got := SubagentCapForRole("reviewer"); got != 40 {
		t.Errorf("SubagentCapForRole(reviewer) = %d, want 40", got)
	}
	if got := SubagentCapForRole("builder"); got != 120 {
		t.Errorf("SubagentCapForRole(builder) = %d, want 120", got)
	}
	all := []Sess{{ID: "s1", Vendor: "agy", Agent: "builder"}}
	steps := map[string][]Stp{
		"s1": {
			{Ext: "1", Kind: "tool", Tool: "Bash", Verbs: []string{"cd dir", "rg foo"}, VerbNs: []int{0, 1}},
			{Ext: "1", Kind: "tool", Tool: "Bash", Verbs: []string{"cd dir", "rg foo"}, VerbNs: []int{0, 1}}, // duplicate skipped
			{Ext: "2", Kind: "tool", Tool: "Bash", Verbs: []string{"cat foo.go"}, VerbNs: []int{0}},
		},
	}
	roles := BuildAgentRoles(all, steps, map[string][2]int{"s1": {2, 1}})
	if len(roles) != 1 || roles[0].ToolCalls != 2 || roles[0].GrepCalls != 1 || roles[0].TimedOutTurns != 1 {
		t.Fatalf("unexpected roles: %+v", roles)
	}
}

func TestSD137AutoStateInWindow(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)
	since := now.AddDate(0, 0, -7)
	if autoStateInWindow(time.Time{}, "", since, now) {
		t.Fatal("empty lastRun and empty date must return false")
	}
	if !autoStateInWindow(now.Add(-time.Hour), "", since, now) || autoStateInWindow(since.Add(-time.Hour), "", since, now) {
		t.Fatal("lastRun window check wrong")
	}
	if !autoStateInWindow(time.Time{}, "2026-11-18", since, now) || autoStateInWindow(time.Time{}, "bad-date", since, now) {
		t.Fatal("date fallback check wrong")
	}
}

func TestStructuralAccSplitCoupling(t *testing.T) {
	t.Parallel()
	var acc structuralAcc
	acc.add(search.StructuralSignals{HiddenCouplingPairs: 2, HiddenCouplingEditPairs: 1, HiddenCouplingReadPairs: 1, TotalCodeFiles: 4})
	acc.add(search.StructuralSignals{HiddenCouplingPairs: 3, HiddenCouplingEditPairs: 2, HiddenCouplingReadPairs: 1, TotalCodeFiles: 4})
	got := acc.finish()
	if got.HiddenCouplingPairs != 5 || got.HiddenCouplingEditPairs != 3 || got.HiddenCouplingReadPairs != 2 {
		t.Fatalf("structuralAcc split mismatch: %+v", got)
	}
}

func TestImpactSubverbsGraphVerbEventHealthAndNestedGitRoots(t *testing.T) {
	t.Parallel()
	if !IsSQLiteVerb("fyr graph --md") || !IsSQLiteVerb("fyr graph") {
		t.Fatal("IsSQLiteVerb must match fyr graph")
	}
	if got := ExtractASTSubverbs("fyr ast --impact internal/a.go"); !reflect.DeepEqual(got, []string{"--impact"}) {
		t.Fatalf("ExtractASTSubverbs(--impact) = %v, want [--impact]", got)
	}
	if got := ExtractASTSubverbs("fyr ast --impact-diff HEAD"); !reflect.DeepEqual(got, []string{"--impact-diff"}) {
		t.Fatalf("ExtractASTSubverbs(--impact-diff) = %v, want [--impact-diff]", got)
	}

	var h r.HealthSignals
	CollectEventHealth(&h, []Sess{{ID: "s1", Vendor: "agy"}}, map[string][]SessEvent{
		"s1": {
			{Kind: "impact_advisory", Ref: "s1:1", Value: "impact"},
			{Kind: "impact_advisory", Ref: "s1:2", Value: "impact"},
			{Kind: "impact_gap", Ref: "s1:3", Value: "gap"},
			{Kind: "route_drift", Ref: "s1:4", Value: "drift"},
		},
	})
	if h.ImpactAdvisories != 2 || h.ImpactGapWarns != 1 || h.RouteDriftCatches != 1 {
		t.Fatalf("CollectEventHealth impact counts = (%d,%d,%d), want (2,1,1)", h.ImpactAdvisories, h.ImpactGapWarns, h.RouteDriftCatches)
	}

	outer := t.TempDir()
	nestedRepo := filepath.Join(outer, "scratch", "child-repo")
	nestedSubdir := filepath.Join(nestedRepo, "internal", "pkg")
	plainSubdir := filepath.Join(outer, "internal", "pkg")
	if err := os.MkdirAll(filepath.Join(outer, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(nestedRepo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(nestedSubdir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(plainSubdir, 0o755); err != nil {
		t.Fatal(err)
	}
	canon := BuildRootCanonicalizerWithRoots([]Sess{{ID: "s0", Root: outer}, {ID: "s1", Root: nestedRepo}}, nil, nil, nil, RootFuncs{})
	if got := canon(nestedRepo); got != nestedRepo {
		t.Fatalf("nested git repo collapsed: got %q, want %q", got, nestedRepo)
	}
	if got := canon(nestedSubdir); got != nestedRepo {
		t.Fatalf("nested git repo subdir collapsed to outer: got %q, want %q", got, nestedRepo)
	}
	if got := canon(plainSubdir); got != outer {
		t.Fatalf("plain subdir did not collapse: got %q, want %q", got, outer)
	}
}

func TestParseSessionMetaTSMustPassAndMustFail(t *testing.T) {
	t.Parallel()
	want := time.Date(2026, 11, 18, 10, 0, 0, 0, time.UTC)
	for _, raw := range []string{
		fmt.Sprintf("%d", want.Unix()),
		fmt.Sprintf("%d", want.UnixMilli()),
		want.Format(time.RFC3339),
		want.Format(time.RFC3339Nano),
		"2026-11-18 10:00:00+00:00",
		"2026-11-18 10:00:00",
	} {
		got, ok := parseSessionMetaTS(raw)
		if !ok || !got.Equal(want) {
			t.Errorf("parseSessionMetaTS(%q) = (%v, %v), want (%v, true)", raw, got, ok, want)
		}
	}
	for _, bad := range []string{"", "   ", "0", "-100", "not-a-ts", "2026-99-99"} {
		if got, ok := parseSessionMetaTS(bad); ok {
			t.Errorf("parseSessionMetaTS(%q) = (%v, true), want false", bad, got)
		}
	}
}

func TestQuerySearchDBSessionMetaTimeColumnsAndFallback(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)
	since := now.AddDate(0, 0, -7)
	openMem := func(t *testing.T, stmts ...string) *sql.DB {
		t.Helper()
		db, err := sql.Open("sqlite", "file::memory:")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = db.Close() })
		for _, stmt := range stmts {
			if _, err := db.Exec(stmt); err != nil {
				t.Fatalf("%s: %v", stmt, err)
			}
		}
		return db
	}

	t.Run("last_updated_column_rfc3339_and_ms", func(t *testing.T) {
		t.Parallel()
		db := openMem(t,
			`CREATE TABLE session_meta(conversation_id TEXT PRIMARY KEY, generation_id INT, tool_calls INT, agent_type TEXT, parent_id TEXT, last_updated TEXT)`,
			fmt.Sprintf(`INSERT INTO session_meta VALUES ('sub-in', 2, 50, 'reviewer', 'm1', '%s')`, now.Add(-time.Hour).Format(time.RFC3339)),
			fmt.Sprintf(`INSERT INTO session_meta VALUES ('sub-old', 7, 80, 'reviewer', 'm1', '%d')`, since.Add(-time.Hour).UnixMilli()),
		)
		over := map[string]bool{}
		got := querySearchDBSessionMeta(db, map[string]bool{"m1": true}, nil, over, since, now)
		if got != 2 || len(over) != 1 || !over["sub-in"] {
			t.Fatalf("last_updated filter: compactions=%d over=%v, want 2 and {sub-in}", got, over)
		}
	})

	t.Run("ts_column_unix_seconds", func(t *testing.T) {
		t.Parallel()
		db := openMem(t,
			`CREATE TABLE session_meta(conversation_id TEXT PRIMARY KEY, generation_id INT, tool_count INT, subagent TEXT, parent_id TEXT, ts INT)`,
			fmt.Sprintf(`INSERT INTO session_meta VALUES ('sub-in', 3, 60, 'verifier', 'm1', %d)`, since.Unix()),
			fmt.Sprintf(`INSERT INTO session_meta VALUES ('sub-at-now', 5, 70, 'verifier', 'm1', %d)`, now.Unix()),
			fmt.Sprintf(`INSERT INTO session_meta VALUES ('sub-before', 4, 75, 'verifier', 'm1', %d)`, since.Add(-time.Second).Unix()),
		)
		over := map[string]bool{}
		got := querySearchDBSessionMeta(db, map[string]bool{"m1": true}, nil, over, since, now)
		if got != 3 || len(over) != 1 || !over["sub-in"] {
			t.Fatalf("ts filter: compactions=%d over=%v, want 3 and {sub-in}", got, over)
		}
	})

	t.Run("no_timestamp_column_empty_known_set_excludes_historical", func(t *testing.T) {
		t.Parallel()
		db := openMem(t,
			`CREATE TABLE session_meta(conversation_id TEXT PRIMARY KEY, generation_id INT, tool_calls INT, agent_name TEXT, parent_conversation_id TEXT)`,
			`INSERT INTO session_meta VALUES ('old-rev', 5, 90, 'reviewer', 'old-main')`,
		)
		over := map[string]bool{}
		got := querySearchDBSessionMeta(db, nil, nil, over, since, now)
		if got != 0 || len(over) != 0 {
			t.Fatalf("no-ts empty-known filter: compactions=%d over=%v, want 0 and empty", got, over)
		}
	})
}
