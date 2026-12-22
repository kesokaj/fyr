package brain

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/kesokaj/fyr/internal/trail"
)

func buildV6BrainStore(t *testing.T, home, scope string) string {
	t.Helper()
	p := Path(home)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", "file:"+p)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 6; i++ {
		if _, err := db.Exec(migrations[i]); err != nil {
			t.Fatalf("migration %d: %v", i+1, err)
		}
	}
	if _, err := db.Exec(`PRAGMA user_version = 6`); err != nil {
		t.Fatal(err)
	}
	ts := fixed.UTC().Format(time.RFC3339)
	if _, err := db.Exec(`INSERT INTO records(scope, repo_id, id, kind, status, date, title, body, project, updated)
		VALUES(?, 'git:github.com/org/demo', 'ADR-001', 'adr', 'accepted', '2026-12-20', 'Existing v6 ADR', 'keep body', '', ?)`, scope, ts); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO sim_problems(id, root_cause, norm_root_cause, status, provenance, opened_at, updated_at)
		VALUES('SIM-P001', 'v6 sim problem', 'v6 sim problem', 'active', 'derived', ?, ?)`, ts, ts); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestBrainSchemaV6ToV7AndActivityLog(t *testing.T) {
	t.Parallel()
	t.Run("missing_and_v6_readonly_no_create_no_upgrade", testActivityLogReadOnlyMissingAndV6)
	t.Run("v6_to_v7_migration_preserves_rows_and_appends", testActivityLogV6ToV7Migration)
	t.Run("defaults_redaction_uuid_elision_and_cap", testActivityLogSanitizeRedactAndCap)
	t.Run("dedupe_ordering_and_filters", testActivityLogDedupeOrderingAndFilters)
	t.Run("validation_refusals", testActivityLogValidationRefusals)
	t.Run("non_git_dir_and_repo_override", testActivityLogNonGitAndRepoOverride)
}

func testActivityLogReadOnlyMissingAndV6(t *testing.T) {
	dir, missingHome := repo(t), t.TempDir()
	got, err := ListActivityLog(Options{Home: missingHome, Dir: dir}, ActivityLogQuery{})
	if err != nil || got != nil {
		t.Fatalf("ListActivityLog missing DB = (%+v, %v), want (nil, nil)", got, err)
	}
	if _, err := os.Lstat(Path(missingHome)); !os.IsNotExist(err) {
		t.Fatalf("ListActivityLog created missing brain.db: %v", err)
	}

	v6Home := t.TempDir()
	scope, _ := scopeAndTop(dir)
	dbPath := buildV6BrainStore(t, v6Home, scope)
	got, err = ListActivityLog(Options{Home: v6Home, Dir: dir}, ActivityLogQuery{})
	if err != nil || got != nil {
		t.Fatalf("ListActivityLog v6 DB = (%+v, %v), want (nil, nil)", got, err)
	}
	if uv := readUserVersion(t, dbPath); uv != 6 {
		t.Fatalf("ListActivityLog mutated v6 user_version to %d, want 6", uv)
	}
}

func testActivityLogV6ToV7Migration(t *testing.T) {
	dir, home := repo(t), t.TempDir()
	scope, _ := scopeAndTop(dir)
	dbPath := buildV6BrainStore(t, home, scope)
	o := Options{Home: home, Dir: dir, Now: func() time.Time { return fixed }}

	ins, err := AppendActivityLog(o, trail.LogEntry{
		Tag: "session", Summary: "migrated cleanly to v7", ID: "HANDOFF-001",
	})
	if err != nil || !ins {
		t.Fatalf("AppendActivityLog v6->v7 = (%v, %v), want (true, nil)", ins, err)
	}
	if uv := readUserVersion(t, dbPath); uv != 7 {
		t.Fatalf("user_version after v6->v7 = %d, want 7", uv)
	}
	recs, _, err := Get(o, []string{"ADR-001"})
	if err != nil || len(recs) != 1 || recs[0].Title != "Existing v6 ADR" {
		t.Fatalf("v6 record lost after migration: (%+v, %v)", recs, err)
	}
	st, err := GetSIMStatus(home)
	if err != nil || st.ActiveProblems != 1 {
		t.Fatalf("v6 sim_problems lost after migration: (%+v, %v)", st, err)
	}
	rows, err := ListActivityLog(o, ActivityLogQuery{})
	if err != nil || len(rows) != 1 || rows[0].RefID != "HANDOFF-001" {
		t.Fatalf("ListActivityLog after migration = (%+v, %v)", rows, err)
	}
}

func testActivityLogSanitizeRedactAndCap(t *testing.T) {
	dir, home := repo(t), t.TempDir()
	tz := time.FixedZone("UTC+2", 2*3600)
	localNow := time.Date(2026, 12, 22, 1, 30, 0, 0, tz) // UTC is 2026-12-21T23:30:00Z
	o := Options{Home: home, Dir: dir, Now: func() time.Time { return localNow }}

	secret := strings.Join([]string{"gh", "p_", strings.Repeat("a", 36)}, "")
	envLine := strings.Join([]string{"GITHUB_", "TOK", "EN=", secret}, "")
	uuid := "f47ac10b-58cc-4372-a567-0e02b2c3d479"
	ins, err := AppendActivityLog(o, trail.LogEntry{
		Tag:     "note",
		Summary: "line1\n" + envLine + "\n\tctrl\x07run " + uuid + "  end",
		ID:      "REF-" + uuid,
	})
	if err != nil || !ins {
		t.Fatalf("AppendActivityLog redact/uuid = (%v, %v)", ins, err)
	}

	longSummary := strings.Repeat("α", trail.MaxLogEntryRunes+50)
	ins, err = AppendActivityLog(o, trail.LogEntry{
		Tag:     "release",
		Summary: longSummary,
		ID:      "REL-LONG",
	})
	if err != nil || !ins {
		t.Fatalf("AppendActivityLog long = (%v, %v)", ins, err)
	}
	exactSummary := strings.Repeat("β", trail.MaxLogEntryRunes)
	ins, err = AppendActivityLog(Options{Home: home, Dir: dir}, trail.LogEntry{
		Tag:     "auto",
		Summary: exactSummary,
		ID:      "AUTO-EXACT",
	})
	if err != nil || !ins {
		t.Fatalf("AppendActivityLog nil Now = (%v, %v)", ins, err)
	}
	boundarySecret := strings.Repeat("x", trail.MaxLogEntryRunes-16) + " " + secret
	ins, err = AppendActivityLog(o, trail.LogEntry{
		Tag:     "note",
		Summary: boundarySecret,
		ID:      "REL-BOUNDARY-SECRET",
	})
	if err != nil || !ins {
		t.Fatalf("AppendActivityLog boundary secret = (%v, %v)", ins, err)
	}

	got, err := ListActivityLog(o, ActivityLogQuery{})
	if err != nil || len(got) != 4 {
		t.Fatalf("ListActivityLog = (%+v, %v), want 4", got, err)
	}
	byID := map[string]ActivityLogEntry{}
	for _, e := range got {
		byID[e.RefID] = e
	}
	if bs := byID["REL-BOUNDARY-SECRET"]; utf8.RuneCountInString(bs.Summary) > trail.MaxLogEntryRunes ||
		strings.Contains(bs.Summary, "ghp_") || strings.Contains(bs.Summary, secret[:12]) || !strings.Contains(bs.Summary, "[redacted") {
		t.Fatalf("rune-240 boundary secret leaked, exceeded cap, or skipped redaction (runes=%d): %q", utf8.RuneCountInString(bs.Summary), bs.Summary)
	}
	red := byID["REF-f47ac10b…"]
	if red.Date != "2026-12-22" || red.Time != "01:30" || red.CreatedAt != "2026-12-21T23:30:00Z" {
		t.Fatalf("clock defaults wrong: %+v", red)
	}
	if strings.Contains(red.Summary, secret) || !strings.Contains(red.Summary, "[redacted by fyr]") ||
		strings.Contains(red.Summary, uuid) || !strings.Contains(red.Summary, "f47ac10b…") ||
		strings.ContainsAny(red.Summary, "\n\r\t\x07") {
		t.Fatalf("sanitization/redaction failed: %q", red.Summary)
	}
	if !strings.Contains(red.Summary, "ctrl run") {
		t.Fatalf("control char not collapsed to single space: %q", red.Summary)
	}
	lng := byID["REL-LONG"]
	if rc := utf8.RuneCountInString(lng.Summary); rc > trail.MaxLogEntryRunes || !strings.HasSuffix(lng.Summary, "...") {
		t.Fatalf("long summary cap failed: runes=%d summary=%q", rc, lng.Summary)
	}
	if ex := byID["AUTO-EXACT"]; ex.Summary != exactSummary || ex.Date == "" || ex.Time == "" {
		t.Fatalf("exact summary or nil Now failed: %+v", ex)
	}
	rawJSON, err := json.Marshal(red)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{`"date":`, `"time":`, `"tag":`, `"summary":`, `"ref_id":`, `"created_at":`} {
		if !strings.Contains(string(rawJSON), key) {
			t.Fatalf("JSON missing %s: %s", key, string(rawJSON))
		}
	}
}

func testActivityLogDedupeOrderingAndFilters(t *testing.T) {
	dirA, dirB, home := repo(t), repo(t), t.TempDir()
	oA := Options{Home: home, Dir: dirA, Now: func() time.Time { return fixed }}
	oB := Options{Home: home, Dir: dirB, Now: func() time.Time { return fixed }}

	entries := []trail.LogEntry{
		{Date: "2026-12-20", Time: "09:00", Tag: "bug", Summary: "older day", ID: "E1"},
		{Date: "2026-12-21", Time: "08:00", Tag: "proposal", Summary: "mid morning", ID: "E2"},
		{Date: "2026-12-21", Time: "12:00", Tag: "dream", Summary: "same ts first", ID: "E3"},
		{Date: "2026-12-21", Time: "12:00", Tag: "dream", Summary: "same ts second", ID: "E4"},
		{Date: "2026-12-22", Time: "07:15", Tag: "session", Summary: "newest", ID: "E5"},
	}
	for _, e := range entries {
		ins, err := AppendActivityLog(oA, e)
		if err != nil || !ins {
			t.Fatalf("append %s = (%v, %v)", e.ID, ins, err)
		}
	}
	// Duplicate (scope, ref_id) is ignored idempotently; same ref_id in another scope succeeds.
	if ins, err := AppendActivityLog(oA, trail.LogEntry{
		Date: "2026-12-23", Time: "23:59", Tag: "note", Summary: "overwrite attempt", ID: "E5",
	}); err != nil || ins {
		t.Fatalf("duplicate AppendActivityLog = (%v, %v), want (false, nil)", ins, err)
	}
	if ins, err := AppendActivityLog(oB, trail.LogEntry{
		Date: "2026-12-22", Time: "07:15", Tag: "session", Summary: "other repo", ID: "E5",
	}); err != nil || !ins {
		t.Fatalf("other scope AppendActivityLog = (%v, %v), want (true, nil)", ins, err)
	}

	got, err := ListActivityLog(oA, ActivityLogQuery{})
	if err != nil {
		t.Fatal(err)
	}
	wantOrder := []string{"E5", "E4", "E3", "E2", "E1"}
	if len(got) != len(wantOrder) {
		t.Fatalf("len=%d, want %d", len(got), len(wantOrder))
	}
	for i, id := range wantOrder {
		if got[i].RefID != id {
			t.Fatalf("order[%d] = %s, want %s (all=%+v)", i, got[i].RefID, id, got)
		}
	}
	if got[0].Summary != "newest" {
		t.Fatalf("duplicate overwrote original E5 summary: %+v", got[0])
	}

	if limited, err := ListActivityLog(oA, ActivityLogQuery{Limit: 2}); err != nil || len(limited) != 2 || limited[0].RefID != "E5" || limited[1].RefID != "E4" {
		t.Fatalf("Limit=2 = (%+v, %v)", limited, err)
	}
	if tagged, err := ListActivityLog(oA, ActivityLogQuery{Tag: "dream"}); err != nil || len(tagged) != 2 || tagged[0].RefID != "E4" || tagged[1].RefID != "E3" {
		t.Fatalf("Tag=dream = (%+v, %v)", tagged, err)
	}
	if since, err := ListActivityLog(oA, ActivityLogQuery{Since: "2026-12-21"}); err != nil || len(since) != 4 {
		t.Fatalf("Since=2026-12-21 = (%d rows, %v), want 4", len(since), err)
	}
	// Limit clamp: >500 clamped to MaxActivityLogLimit (500) and <=0 defaults to DefaultActivityLogLimit (50).
	bulkDir := repo(t)
	oBulk := Options{Home: home, Dir: bulkDir, Now: func() time.Time { return fixed }}
	if _, err := AppendActivityLog(oBulk, trail.LogEntry{
		Date: "2026-12-22", Time: "10:00", Tag: "note", Summary: "row", ID: "BULK-0000",
	}); err != nil {
		t.Fatalf("bulk seed 0: %v", err)
	}
	bulkScope, bulkRepoID, err := scopeForOptions(oBulk)
	if err != nil {
		t.Fatal(err)
	}
	seedBulkActivityRows(t, Path(home), bulkScope, bulkRepoID, MaxActivityLogLimit+4)
	if defRows, err := ListActivityLog(oBulk, ActivityLogQuery{Limit: 0}); err != nil || len(defRows) != DefaultActivityLogLimit {
		t.Fatalf("default limit len=%d err=%v, want %d", len(defRows), err, DefaultActivityLogLimit)
	}
	if maxRows, err := ListActivityLog(oBulk, ActivityLogQuery{Limit: 9999}); err != nil || len(maxRows) != MaxActivityLogLimit {
		t.Fatalf("clamped limit len=%d err=%v, want %d", len(maxRows), err, MaxActivityLogLimit)
	}
}

func seedBulkActivityRows(t *testing.T, dbPath, scope, repoID string, n int) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	stmt, err := tx.Prepare(`INSERT INTO activity_log(scope, repo_id, date, time, tag, summary, ref_id, created_at) VALUES (?, ?, '2026-12-22', '10:00', 'note', 'row', ?, '2026-12-22T10:00:00Z')`)
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= n; i++ {
		if _, err := stmt.Exec(scope, repoID, fmt.Sprintf("BULK-%04d", i)); err != nil {
			t.Fatalf("bulk insert %d: %v", i, err)
		}
	}
	stmt.Close()
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

func testActivityLogValidationRefusals(t *testing.T) {
	dir, home := repo(t), t.TempDir()
	o := Options{Home: home, Dir: dir, Now: func() time.Time { return fixed }}

	secretTag := strings.Join([]string{"gh", "p_", strings.Repeat("z", 36)}, "")
	badEntries := map[string]trail.LogEntry{
		"empty tag":      {Tag: "", Summary: "s", ID: "ID1"},
		"uppercase tag":  {Tag: "SESSION", Summary: "s", ID: "ID1"},
		"unknown tag":    {Tag: "other", Summary: "s", ID: "ID1"},
		"bad date":       {Date: "2026-13-40", Tag: "note", Summary: "s", ID: "ID1"},
		"short date":     {Date: "2026-1-2", Tag: "note", Summary: "s", ID: "ID1"},
		"bad time":       {Time: "24:00", Tag: "note", Summary: "s", ID: "ID1"},
		"hms time":       {Time: "12:30:00", Tag: "note", Summary: "s", ID: "ID1"},
		"empty id":       {Tag: "note", Summary: "s", ID: "  \n\t "},
		"oversized id":   {Tag: "note", Summary: "s", ID: strings.Repeat("x", MaxActivityRefIDRunes+1)},
		"empty summary":  {Tag: "note", Summary: "\x00\t\n", ID: "ID1"},
		"secret in tag":  {Tag: secretTag, Summary: "s", ID: "ID1"},
		"secret in date": {Date: secretTag, Tag: "note", Summary: "s", ID: "ID1"},
		"secret in time": {Time: secretTag, Tag: "note", Summary: "s", ID: "ID1"},
	}
	for name, entry := range badEntries {
		if _, err := AppendActivityLog(o, entry); err == nil {
			t.Errorf("AppendActivityLog(%s) succeeded, want error", name)
		} else if strings.HasPrefix(name, "secret in ") && strings.Contains(err.Error(), secretTag) {
			t.Errorf("AppendActivityLog(%s) echoed raw secret in error: %v", name, err)
		}
	}
	if _, err := AppendActivityLog(Options{Home: home, Dir: dir, Global: true}, trail.LogEntry{Tag: "note", Summary: "s", ID: "ID1"}); err == nil {
		t.Error("AppendActivityLog(--global) succeeded, want error")
	}
	if _, err := AppendActivityLog(Options{Home: home}, trail.LogEntry{Tag: "note", Summary: "s", ID: "ID1"}); err == nil {
		t.Error("AppendActivityLog(empty dir) succeeded, want error")
	}
	if _, err := os.Lstat(Path(home)); !os.IsNotExist(err) {
		t.Fatalf("invalid AppendActivityLog calls created brain.db: %v", err)
	}

	for name, q := range map[string]ActivityLogQuery{
		"bad tag":         {Tag: "invalid"},
		"uppercase tag":   {Tag: "BUG"},
		"bad since":       {Since: "2026-02-30"},
		"short since":     {Since: "2026-1-1"},
		"secret in since": {Since: secretTag},
	} {
		if _, err := ListActivityLog(o, q); err == nil {
			t.Errorf("ListActivityLog(%s) succeeded, want error", name)
		} else if name == "secret in since" && strings.Contains(err.Error(), secretTag) {
			t.Errorf("ListActivityLog(%s) echoed raw secret in error: %v", name, err)
		}
	}
	if _, err := ListActivityLog(Options{Home: home, Dir: dir, Global: true}, ActivityLogQuery{}); err == nil {
		t.Error("ListActivityLog(--global) succeeded, want error")
	}
}

func testActivityLogNonGitAndRepoOverride(t *testing.T) {
	home := t.TempDir()
	nonGit := t.TempDir()
	oNonGit := Options{Home: home, Dir: nonGit, Now: func() time.Time { return fixed }}

	ins, err := AppendActivityLog(oNonGit, trail.LogEntry{
		Tag: "note", Summary: "non-git project event", ID: "NG-1",
	})
	if err != nil || !ins {
		t.Fatalf("AppendActivityLog non-git = (%v, %v)", ins, err)
	}
	got, err := ListActivityLog(oNonGit, ActivityLogQuery{})
	if err != nil || len(got) != 1 || got[0].RefID != "NG-1" {
		t.Fatalf("ListActivityLog non-git = (%+v, %v)", got, err)
	}
	// Verify --repo override resolves to nonGit even when o.Dir is a different directory.
	otherDir := t.TempDir()
	gotViaRepo, err := ListActivityLog(Options{Home: home, Dir: otherDir, Repo: nonGit}, ActivityLogQuery{})
	if err != nil || len(gotViaRepo) != 1 || gotViaRepo[0].RefID != "NG-1" {
		t.Fatalf("ListActivityLog via --repo = (%+v, %v)", gotViaRepo, err)
	}
	// Verify repo_id column populated with path:<hash> for non-git dir.
	db, err := sql.Open("sqlite", "file:"+Path(home)+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var repoID string
	if err := db.QueryRow(`SELECT repo_id FROM activity_log WHERE ref_id = 'NG-1'`).Scan(&repoID); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(repoID, "path:") {
		t.Fatalf("non-git repo_id = %q, want path: prefix", repoID)
	}
	// Verify subdirectory inside a git repo shares scope with repo root.
	gitDir := repo(t)
	subDir := filepath.Join(gitDir, "nested", "pkg")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if ins, err := AppendActivityLog(Options{Home: home, Dir: subDir, Now: func() time.Time { return fixed }}, trail.LogEntry{
		Tag: "session", Summary: "logged from subdir", ID: "SUB-1",
	}); err != nil || !ins {
		t.Fatalf("AppendActivityLog git subdir = (%v, %v)", ins, err)
	}
	if fromRoot, err := ListActivityLog(Options{Home: home, Dir: gitDir}, ActivityLogQuery{}); err != nil || len(fromRoot) != 1 || fromRoot[0].RefID != "SUB-1" {
		t.Fatalf("ListActivityLog git root = (%+v, %v)", fromRoot, err)
	}
}
