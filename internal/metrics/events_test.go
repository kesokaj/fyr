package metrics

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/brain"
)

func gitT(t *testing.T, dir string, when time.Time, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	stamp := when.UTC().Format(time.RFC3339)
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_DATE="+stamp, "GIT_COMMITTER_DATE="+stamp,
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.invalid", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.invalid")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// eventsFixture: a migrated project with three main sessions. S1
// (10:00-10:20) commits once, and its trail records a handoff, a PASS
// verifier log and a review stamped inside it; S2 (12:00-12:10) and S3
// (12:05-12:30) overlap, and the one commit between them is ambiguous. A bug
// record cites S1's commit; one global feedback record falls in S1's window.
func eventsFixture(t *testing.T) (*Store, string, string) {
	t.Helper()
	home := t.TempDir()
	root := filepath.Join(t.TempDir(), "proj")
	os.MkdirAll(root, 0o755)
	day := time.Date(2026, 10, 8, 0, 0, 0, 0, time.UTC)
	at := func(h, m int) time.Time { return day.Add(time.Duration(h)*time.Hour + time.Duration(m)*time.Minute) }
	gitT(t, root, at(9, 0), "init", "-q", "-b", "main")
	gitT(t, root, at(9, 0), "config", "commit.gpgsign", "false")

	os.WriteFile(filepath.Join(root, "w"), []byte("x\n"), 0o644)
	gitT(t, root, at(10, 10), "add", "w")
	gitT(t, root, at(10, 10), "commit", "-q", "-m", "s1 work")
	sha1 := gitT(t, root, at(10, 10), "rev-parse", "HEAD")

	os.WriteFile(filepath.Join(root, "f"), []byte("x\n"), 0o644)
	gitT(t, root, at(12, 7), "add", "f")
	gitT(t, root, at(12, 7), "commit", "-q", "-m", "s2 or s3")

	markRegistered(t, home, root) // the join reads a registered checkout's trail only (ADR-068)
	o := brain.Options{Home: home, Dir: root, Now: func() time.Time { return at(14, 0) }}
	for _, r := range [][4]string{
		{"handoff", "HANDOFF-" + stamp(at(10, 15)) + "-x", "Handoff — x", "handoff\n"},
		{"testing", "TEST-" + stamp(at(10, 16)) + "-verify-x", "Verification — x", "# V\n\n## Status: PASS\n"},
		{"review", "REVIEW-" + stamp(at(10, 17)) + "-review-x", "Review — x", "- **[high / confidence: high]** a\n- **[low / confidence: low]** b\n- **[low / confidence: high]** c\n"},
		{"bug", "BUG-007", "broke", "Introduced in " + sha1[:9] + ".\n"},
	} {
		addRecord(t, o, brain.AddInput{Kind: r[0], ID: r[1], Title: r[2]}, r[3])
	}
	if _, err := brain.Export(o); err != nil {
		t.Fatal(err)
	}
	gitT(t, root, at(14, 0), "add", ".agents")
	gitT(t, root, at(14, 0), "commit", "-q", "-m", "trail") // after every window

	g := brain.Options{Home: home, Dir: t.TempDir(), Global: true, Now: func() time.Time { return at(14, 0) }}
	addRecord(t, g, brain.AddInput{Kind: "feedback", Title: "fb", Project: root}, `{"ts":"2026-10-08T10:05:00Z","rule":"x"}`)
	addRecord(t, g, brain.AddInput{Kind: "feedback", Title: "fb", Project: root}, `{"ts":"2026-10-08T15:00:00Z"}`)

	s := openT(t, filepath.Join(t.TempDir(), "metrics.db"))
	for _, x := range []struct {
		id         string
		start, end time.Time
	}{{"S1", at(10, 0), at(10, 20)}, {"S2", at(12, 0), at(12, 10)}, {"S3", at(12, 5), at(12, 30)}} {
		if _, err := s.db.Exec(`INSERT INTO sessions(id, vendor, project_root, started_at, ended_at) VALUES (?, 'agy', ?, ?, ?)`,
			x.id, root, x.start.UnixMilli(), x.end.UnixMilli()); err != nil {
			t.Fatal(err)
		}
	}
	return s, home, sha1
}

func TestJoinEvents(t *testing.T) {
	t.Parallel()
	s, home, sha1 := eventsFixture(t)
	if _, err := s.joinEvents(home); err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	rows, _ := s.db.Query(`SELECT session_id, kind, ref, value FROM events ORDER BY 1, 2, 3`)
	for rows.Next() {
		var sid, kind, ref, value string
		rows.Scan(&sid, &kind, &ref, &value)
		if kind == "commit" && ref != sha1 {
			ref = "other"
		}
		got[sid+" "+kind+" "+ref] = value
	}
	rows.Close()
	want := map[string]string{
		"S1 commit " + sha1: "",
		"S1 handoff HANDOFF-" + stamp(at(10, 15)) + "-x":      "",
		"S1 verifier TEST-" + stamp(at(10, 16)) + "-verify-x": "PASS",
		"S1 review REVIEW-" + stamp(at(10, 17)) + "-review-x": "high=1,medium=0,low=2",
		"S1 bug BUG-007":                     sha1,
		"S1 correction 2026-10-08T10:05:00Z": "",
		"S2 commit other":                    "ambiguous",
		"S3 commit other":                    "ambiguous",
	}
	for k, v := range want {
		if gv, ok := got[k]; !ok || gv != v {
			t.Errorf("event %q = %q (present %v), want %q", k, gv, ok, v)
		}
	}
	for k := range got {
		if _, ok := want[k]; !ok {
			t.Errorf("unexpected event %q", k)
		}
	}
	n := len(got)
	if _, err := s.joinEvents(home); err != nil {
		t.Fatal(err)
	}
	var again int
	s.db.QueryRow(`SELECT count(*) FROM events`).Scan(&again)
	if again != n {
		t.Fatalf("second join: %d events, want %d", again, n)
	}
}

// events is every stored event as "session kind ref=value", sorted.
func events(t *testing.T, s *Store) []string {
	t.Helper()
	rows, err := s.db.Query(`SELECT session_id, kind, ref, value FROM events ORDER BY 1, 2, 3`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var sid, kind, ref, value string
		if err := rows.Scan(&sid, &kind, &ref, &value); err != nil {
			t.Fatal(err)
		}
		out = append(out, sid+" "+kind+" "+ref+"="+value)
	}
	return out
}

// The rewrite turns an older ingest's file-name refs into ID form, drops the
// one a session already holds in ID form, leaves every other kind alone, and
// is a no-op the second time.
func TestRefRewrite(t *testing.T) {
	t.Parallel()
	s, home, _ := eventsFixture(t)
	s1Stamp := stamp(at(10, 15))
	for _, e := range [][4]string{
		{"S1", "handoff", s1Stamp + "-x.md", ""}, // what an older ingest stored for the fixture's own handoff
		{"S2", "handoff", "Lone Handoff.md", ""},
		{"S2", "verifier", "2026-01-01-verify-y.md", "FAIL"},
		{"S2", "review", "R+1.md", "high=0,medium=1,low=0"},
		{"S3", "handoff", "dup.md", "old"},
		{"S3", "handoff", "HANDOFF-dup", "new"},
		{"S3", "handoff", "HANDOFF-notes.md", ""}, // already an ID: a file notes.md.md imports as this
		{"S3", "commit", "c.md", ""},
		{"S3", "bug", "BUG-010.md", "abc"},
		{"S3", "correction", "x.md", ""},
	} {
		if _, err := s.db.Exec(`INSERT INTO events(session_id, ts, kind, ref, value) VALUES (?, 1, ?, ?, ?)`, e[0], e[1], e[2], e[3]); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.joinEvents(home); err != nil {
		t.Fatal(err)
	}
	got := events(t, s)
	has := map[string]bool{}
	for _, e := range got {
		has[e] = true
	}
	for _, want := range []string{
		"S1 handoff HANDOFF-" + s1Stamp + "-x=",
		"S2 handoff HANDOFF-lone-handoff=",
		"S2 verifier TEST-2026-01-01-verify-y=FAIL",
		"S2 review REVIEW-r-1=high=0,medium=1,low=0",
		"S3 handoff HANDOFF-dup=new",
		"S3 handoff HANDOFF-notes.md=",
		"S3 commit c.md=",
		"S3 bug BUG-010.md=abc",
		"S3 correction x.md=",
	} {
		if !has[want] {
			t.Errorf("missing %q in %v", want, got)
		}
	}
	for _, e := range got {
		for _, gone := range []string{"S1 handoff " + s1Stamp + "-x.md", "S3 handoff dup.md"} {
			if strings.HasPrefix(e, gone) {
				t.Errorf("left behind: %q", e)
			}
		}
		if f := strings.Fields(e); (f[1] == "handoff" || f[1] == "verifier" || f[1] == "review") && strings.Contains(f[2], ".md=") && f[2] != "HANDOFF-notes.md=" {
			t.Errorf("a file-name ref survived: %q", e)
		}
	}
	var n int
	s.db.QueryRow(`SELECT count(*) FROM events WHERE session_id = 'S1' AND kind = 'handoff'`).Scan(&n)
	if n != 1 {
		t.Errorf("S1 holds %d handoff events for one file, want 1", n)
	}
	if _, err := s.joinEvents(home); err != nil {
		t.Fatal(err)
	}
	if again := events(t, s); strings.Join(again, "\n") != strings.Join(got, "\n") {
		t.Errorf("a second join changed the store:\n%v\nwant\n%v", again, got)
	}
}

func TestShowOutcomeFromEvents(t *testing.T) {
	t.Parallel()
	s, home, _ := eventsFixture(t)
	s.joinEvents(home)
	sum, err := s.Show(ShowOptions{Since: time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC), Now: time.Date(2026, 10, 9, 0, 0, 0, 0, time.UTC)})
	if err != nil {
		t.Fatal(err)
	}
	if c := sum.A.DoDClosed["agy"]; c.Closed != 1 || c.Ambiguous != 0 || c.Of != 3 {
		t.Errorf("dod_closed = %+v, want closed 1 of 3", c)
	}
	if sum.A.Verifier["PASS"] != 1 || sum.A.ReviewFindings["high"] != 1 || sum.A.ReviewFindings["low"] != 2 ||
		sum.A.EscapedBugs != 1 || sum.A.Corrections != 1 {
		t.Errorf("A = %+v", sum.A)
	}
}

// A session started in a subdirectory of the project belongs to it: its
// commits join (events group by git toplevel) and --project selects it, while
// a sibling whose name only shares the prefix does not match.
func TestSubdirectorySessionsBelongToTheProject(t *testing.T) {
	t.Parallel()
	s, home, sha1 := eventsFixture(t)
	var root string
	s.db.QueryRow(`SELECT project_root FROM sessions WHERE id = 'S1'`).Scan(&root)
	sub := filepath.Join(root, ".agents")
	s.db.Exec(`UPDATE sessions SET project_root = ? WHERE id = 'S1'`, sub)
	s.db.Exec(`INSERT INTO sessions(id, vendor, project_root, started_at, ended_at) VALUES ('U', 'agy', ?, 1, 2)`,
		strings.ToUpper(root)+"/sub") // another directory on a case-sensitive file system
	sibling := root + "x"
	os.MkdirAll(sibling, 0o755)
	s.db.Exec(`INSERT INTO sessions(id, vendor, project_root, started_at, ended_at) VALUES ('X', 'agy', ?, 1, 2)`, sibling)
	if _, err := s.joinEvents(home); err != nil {
		t.Fatal(err)
	}
	var n int
	s.db.QueryRow(`SELECT count(*) FROM events WHERE session_id = 'S1' AND kind = 'commit' AND ref = ?`, sha1).Scan(&n)
	if n != 1 {
		t.Errorf("the subdirectory session's commit did not join")
	}
	s.db.QueryRow(`SELECT count(*) FROM events WHERE session_id = 'S1' AND kind = 'handoff'`).Scan(&n)
	if n != 1 {
		t.Errorf("the subdirectory session's handoff did not join (the trail is the toplevel's)")
	}
	sum, err := s.Show(ShowOptions{Since: time.Unix(0, 0), Now: time.Date(2026, 10, 9, 0, 0, 0, 0, time.UTC), Project: root})
	if err != nil {
		t.Fatal(err)
	}
	if sum.Sessions["agy"] != 3 {
		t.Errorf("--project %s selected %d sessions, want 3 (S1 in a subdirectory, S2, S3; not the sibling)", root, sum.Sessions["agy"])
	}
}

func TestJoinCommitsExcludesHeadlessWorkers(t *testing.T) {
	t.Parallel()
	s, home, sha1 := eventsFixture(t)
	var root string
	if err := s.db.QueryRow(`SELECT project_root FROM sessions WHERE id = 'S1'`).Scan(&root); err != nil {
		t.Fatal(err)
	}
	// Add concurrent headless workers overlapping S1 (10:00-10:20).
	for _, w := range []struct {
		id, parent, agent string
		start, end        time.Time
	}{
		{"W_REV", "", "reviewer", at(10, 5), at(10, 15)},
		{"W_BLD", "", "builder", at(10, 8), at(10, 18)},
	} {
		var parent any
		if w.parent != "" {
			parent = w.parent
		}
		if _, err := s.db.Exec(`INSERT INTO sessions(id, vendor, project_root, parent_id, agent_type, started_at, ended_at) VALUES (?, 'agy', ?, ?, ?, ?, ?)`,
			w.id, root, parent, w.agent, w.start.UnixMilli(), w.end.UnixMilli()); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.joinEvents(home); err != nil {
		t.Fatal(err)
	}
	var val string
	if err := s.db.QueryRow(`SELECT value FROM events WHERE session_id = 'S1' AND kind = 'commit' AND ref = ?`, sha1).Scan(&val); err != nil {
		t.Fatalf("S1 commit missing: %v", err)
	}
	if val != "" {
		t.Errorf("S1 commit value = %q, want empty (headless workers must not cause ambiguity)", val)
	}
	var workerEvents int
	if err := s.db.QueryRow(`SELECT count(*) FROM events WHERE session_id IN ('W_REV', 'W_BLD')`).Scan(&workerEvents); err != nil {
		t.Fatal(err)
	}
	if workerEvents != 0 {
		t.Errorf("headless workers received %d joined events, want 0", workerEvents)
	}
	// Overlapping interactive main sessions S2 & S3 must still mark their commit ambiguous.
	var ambig int
	if err := s.db.QueryRow(`SELECT count(*) FROM events WHERE session_id IN ('S2', 'S3') AND kind = 'commit' AND value = 'ambiguous'`).Scan(&ambig); err != nil {
		t.Fatal(err)
	}
	if ambig != 2 {
		t.Errorf("interactive main overlap ambiguous rows = %d, want 2", ambig)
	}
}

func TestJoinEventsPurgesStaleBackfilledWorkerRows(t *testing.T) {
	t.Parallel()
	s, home, sha1 := eventsFixture(t)
	var root string
	if err := s.db.QueryRow(`SELECT project_root FROM sessions WHERE id = 'S1'`).Scan(&root); err != nil {
		t.Fatal(err)
	}
	// Simulate a headless worker that previously had blank agent_type (so an earlier
	// joinEvents run wrote ambiguous commit + joined trail rows to both S1 and W_BACKFILLED)
	// and has now been backfilled with agent_type='reviewer'.
	if _, err := s.db.Exec(`INSERT INTO sessions(id, vendor, project_root, parent_id, agent_type, started_at, ended_at)
		VALUES ('W_BACKFILLED', 'agy', ?, '', 'reviewer', ?, ?)`,
		root, at(10, 5).UnixMilli(), at(10, 15).UnixMilli()); err != nil {
		t.Fatal(err)
	}
	ts := at(10, 10).UnixMilli()
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO events(session_id, ts, kind, ref, value) VALUES ('S1', ?, 'commit', ?, 'ambiguous')`, []any{ts, sha1}},
		{`INSERT INTO events(session_id, ts, kind, ref, value) VALUES ('W_BACKFILLED', ?, 'commit', ?, 'ambiguous')`, []any{ts, sha1}},
		{`INSERT INTO events(session_id, ts, kind, ref, value) VALUES ('W_BACKFILLED', ?, 'handoff', 'H-stale', '')`, []any{ts}},
		{`INSERT INTO events(session_id, ts, kind, ref, value) VALUES ('W_BACKFILLED', ?, 'bug', 'BUG-stale', ?)`, []any{ts, sha1}},
		{`INSERT INTO events(session_id, ts, kind, ref, value) VALUES ('W_BACKFILLED', ?, 'correction', 'COR-stale', '')`, []any{ts}},
		{`INSERT INTO events(session_id, ts, kind, ref, value) VALUES ('W_BACKFILLED', ?, 'compaction', 'cp:1', '120000')`, []any{ts}},
	} {
		if _, err := s.db.Exec(q.sql, q.args...); err != nil {
			t.Fatalf("%s: %v", q.sql, err)
		}
	}

	if _, err := s.joinEvents(home); err != nil {
		t.Fatal(err)
	}
	var s1Val string
	if err := s.db.QueryRow(`SELECT value FROM events WHERE session_id = 'S1' AND kind = 'commit' AND ref = ?`, sha1).Scan(&s1Val); err != nil {
		t.Fatalf("S1 commit missing: %v", err)
	}
	if s1Val != "" {
		t.Errorf("S1 commit value = %q, want empty after backfill upgrade", s1Val)
	}
	var staleJoined int
	if err := s.db.QueryRow(`SELECT count(*) FROM events WHERE session_id = 'W_BACKFILLED' AND kind IN ('commit', 'handoff', 'verifier', 'review', 'bug', 'correction')`).Scan(&staleJoined); err != nil {
		t.Fatal(err)
	}
	if staleJoined != 0 {
		t.Errorf("stale joined worker events = %d, want 0", staleJoined)
	}
	var nonJoined int
	if err := s.db.QueryRow(`SELECT count(*) FROM events WHERE session_id = 'W_BACKFILLED' AND kind = 'compaction'`).Scan(&nonJoined); err != nil {
		t.Fatal(err)
	}
	if nonJoined != 1 {
		t.Errorf("non-joined compaction events on worker = %d, want 1", nonJoined)
	}
}

func TestDoDClosedCreditsFyrCloseAndExcludesWorkers(t *testing.T) {
	t.Parallel()
	s := openT(t, filepath.Join(t.TempDir(), "metrics.db"))
	for _, q := range []string{
		// S_CLOSE: interactive main session with unambiguous commit and successful `fyr close` step (no handoff event).
		`INSERT INTO sessions(id, vendor, project_root, started_at, ended_at) VALUES ('S_CLOSE', 'agy', '/p', 1791453600000, 1791454800000)`,
		`INSERT INTO steps(session_id, ext_id, ts, kind, tool, is_error, denied) VALUES ('S_CLOSE', 'sc:1', 1791454200000, 'tool', 'Bash', 0, 0)`,
		`INSERT INTO step_verbs(session_id, ext_id, n, verb) VALUES ('S_CLOSE', 'sc:1', 0, 'fyr close --id --title --body-file')`,
		`INSERT INTO events(session_id, ts, kind, ref, value) VALUES ('S_CLOSE', 1791454100000, 'commit', 'abc111', '')`,
		// S_FAIL: interactive main session with commit but only a failed `fyr close` step (must not count as closed).
		`INSERT INTO sessions(id, vendor, project_root, started_at, ended_at) VALUES ('S_FAIL', 'agy', '/p', 1791457200000, 1791458400000)`,
		`INSERT INTO steps(session_id, ext_id, ts, kind, tool, is_error, denied) VALUES ('S_FAIL', 'sf:1', 1791457800000, 'tool', 'Bash', 1, 0)`,
		`INSERT INTO step_verbs(session_id, ext_id, n, verb) VALUES ('S_FAIL', 'sf:1', 0, 'fyr close --id')`,
		`INSERT INTO events(session_id, ts, kind, ref, value) VALUES ('S_FAIL', 1791457700000, 'commit', 'abc222', '')`,
		// W_HEADLESS: headless worker with agent_type='worker' (must be excluded from DoD denominator).
		`INSERT INTO sessions(id, vendor, project_root, agent_type, started_at, ended_at) VALUES ('W_HEADLESS', 'agy', '/p', 'worker', 1791453700000, 1791454000000)`,
		`INSERT INTO events(session_id, ts, kind, ref, value) VALUES ('W_HEADLESS', 1791453800000, 'commit', 'abc333', '')`,
	} {
		if _, err := s.db.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	sum, err := s.Show(ShowOptions{Since: time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC), Now: time.Date(2026, 10, 10, 0, 0, 0, 0, time.UTC)})
	if err != nil {
		t.Fatal(err)
	}
	got := sum.A.DoDClosed["agy"]
	if got.Closed != 1 || got.Ambiguous != 0 || got.Of != 2 {
		t.Fatalf("DoDClosed = %+v, want Closed=1 Ambiguous=0 Of=2", got)
	}
}

func TestShowBlankConversationIDTurnVetsReconcileIntoUnlinked(t *testing.T) {
	t.Parallel()
	s := openT(t, filepath.Join(t.TempDir(), "metrics.db"))
	since := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	now := time.Date(2026, 10, 10, 0, 0, 0, 0, time.UTC)
	ts := time.Date(2026, 10, 8, 10, 0, 0, 0, time.UTC).UnixMilli()
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO sessions(id, vendor, project_root, started_at, ended_at) VALUES ('M1', 'agy', '/proj/alpha', ?, ?)`, []any{ts, ts + 60000}},
		{`INSERT INTO turn_vets(project_root, conversation_id, turn_num, intent, gate, score, bypassed, pivots_count, ledger_saved, created_at, duration_ms, timed_out) VALUES
			('/proj/alpha', 'M1', 1, 'task', 'allow', 80, 0, 0, 0, ?, 100, 0),
			('/proj/alpha', '', 1, 'task', 'allow', 70, 0, 0, 0, ?, 200, 1),
			('/proj/alpha', '', 2, 'task', 'allow', 75, 0, 0, 0, ?, 150, 0)`, []any{ts + 10, ts + 20, ts + 30}},
	} {
		if _, err := s.db.Exec(q.sql, q.args...); err != nil {
			t.Fatalf("%s: %v", q.sql, err)
		}
	}
	sum, err := s.Show(ShowOptions{Since: since, Now: now})
	if err != nil {
		t.Fatal(err)
	}
	if sum.E.TurnVets != 3 || sum.E.TimedOutTurns != 1 {
		t.Fatalf("sum.E = (TurnVets=%d, TimedOut=%d), want (3, 1)", sum.E.TurnVets, sum.E.TimedOutTurns)
	}
	var mainVets, unlinkedVets, unlinkedTimed int
	for _, role := range sum.AgentRoles {
		switch role.Role {
		case "main":
			mainVets = role.TurnVets
		case "unlinked":
			unlinkedVets = role.TurnVets
			unlinkedTimed = role.TimedOutTurns
		}
	}
	if mainVets != 1 || unlinkedVets != 2 || unlinkedTimed != 1 {
		t.Fatalf("AgentRoles = %+v, want main.TurnVets=1 unlinked=(TurnVets=2, TimedOut=1)", sum.AgentRoles)
	}
}
