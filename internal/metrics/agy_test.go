package metrics

import (
	"bytes"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/brain"
	"github.com/kesokaj/fyr/internal/harness"
	"github.com/kesokaj/fyr/internal/models"
)

const canary = "SECRETCANARY123"

func ingestT(t *testing.T, s *Store, o Options) Result {
	t.Helper()
	r, err := Ingest(s, o, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func pbV(n int, v uint64) []byte {
	return binary.AppendUvarint(binary.AppendUvarint(nil, uint64(n<<3)), v)
}

func pbB(n int, b []byte) []byte {
	out := binary.AppendUvarint(nil, uint64(n<<3|2))
	out = binary.AppendUvarint(out, uint64(len(b)))
	return append(out, b...)
}

func cat(parts ...[]byte) []byte { return bytes.Join(parts, nil) }

// agyStepMeta is a step's metadata as the spike found it (D35): the time at
// 1→1, a tool's name at 4→2 and its arguments JSON at 4→3.
func agyStepMeta(sec uint64, tool string, args any) []byte {
	m := pbB(1, pbV(1, sec))
	if tool != "" {
		a, _ := json.Marshal(args)
		m = cat(m, pbB(4, cat(pbB(2, []byte(tool)), pbB(3, a))))
	}
	return m
}

// agyGen is one gen_metadata row (D3a): usage at 1→4, the model at 1→19, the
// context used at 1→9→10→1.
func agyGen(in, out, cached, ctx uint64) []byte {
	usage := cat(pbV(2, in), pbV(3, out))
	if cached > 0 {
		usage = cat(usage, pbV(5, cached))
	}
	return pbB(1, cat(pbB(4, usage), pbB(9, pbB(10, cat(pbV(1, ctx), pbV(4, 256000)))), pbB(19, []byte("gemini-test"))))
}

func sqliteT(t *testing.T, path string, stmts ...string) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	// WAL, so an open of the live file in place would have to create -shm
	// beside it: in the read-only directory below that fails, and the test
	// sees it.
	if _, err := db.Exec(`PRAGMA journal_mode=WAL`); err != nil {
		t.Fatal(err)
	}
	for _, q := range stmts {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
}

// agyFixture writes a home with one Antigravity conversation C1 in root (a
// user turn, a reply, a run_command, a failed view_file of a SKILL.md, a
// view_file of a plan) and its explorer subagent C2.
func agyFixture(t *testing.T) (home, root string) {
	t.Helper()
	home = t.TempDir()
	root = filepath.Join(t.TempDir(), "proj")
	os.MkdirAll(filepath.Join(root, ".agents", "docs", "plans"), 0o755)
	dir := filepath.Join(home, ".gemini", "antigravity-cli")
	os.MkdirAll(filepath.Join(dir, "conversations"), 0o755)
	sqliteT(t, filepath.Join(dir, "conversation_summaries.db"),
		"CREATE TABLE conversation_summaries (`conversation_id` text, `last_modified_time` datetime NOT NULL, `workspace_uris` text NOT NULL, `agent_name` text NOT NULL DEFAULT '', `parent_conversation_id` text NOT NULL DEFAULT '')",
		`INSERT INTO conversation_summaries VALUES ('C1', '2026-10-08 10:05:00+00:00', '["file://`+root+`"]', '', '')`,
		`INSERT INTO conversation_summaries VALUES ('C2', '2026-10-08 10:04:00+00:00', '["file://`+root+`"]', 'explorer', 'C1')`,
		`INSERT INTO conversation_summaries VALUES ('../x', '2026-10-08 10:04:00+00:00', '[]', '', '')`,
	)
	conv := func(id string, steps [][]any, gens [][]byte) {
		p := filepath.Join(dir, "conversations", id+".db")
		sqliteT(t, p,
			"CREATE TABLE steps (`idx` integer, `step_type` integer NOT NULL DEFAULT 0, `status` integer NOT NULL DEFAULT 0, `metadata` blob, `error_details` blob, `step_payload` blob)",
			"CREATE TABLE gen_metadata (`idx` integer, `data` blob, `size` integer NOT NULL DEFAULT 0)")
		db, _ := sql.Open("sqlite", p)
		defer db.Close()
		for i, s := range steps {
			db.Exec(`INSERT INTO steps VALUES (?, ?, ?, ?, ?, ?)`, i, s[0], s[1], s[2], s[3], []byte("TOOL OUTPUT "+canary))
		}
		for i, g := range gens {
			db.Exec(`INSERT INTO gen_metadata VALUES (?, ?, ?)`, i, g, len(g))
		}
	}
	const t0 = 1791367200 // 2026-10-07 10:00:00Z (the summaries table dates the conversation 10-08; the session starts at its first step)
	conv("C1", [][]any{
		{14, 3, agyStepMeta(t0, "", nil), nil},
		{15, 3, agyStepMeta(t0+5, "", nil), nil},
		{132, 3, agyStepMeta(t0+6, "run_command", map[string]string{"CommandLine": "git add . && go test -race ./... # " + canary}), nil},
		{132, 7, agyStepMeta(t0+7, "view_file", map[string]string{"AbsolutePath": "/home/u/.gemini/config/skills/golang/SKILL.md"}), []byte("err " + canary)},
		{132, 3, agyStepMeta(t0+8, "view_file", map[string]string{"AbsolutePath": filepath.Join(root, ".agents", "docs", "plans", canary+".md")}), nil},
		{132, 3, agyStepMeta(t0+9, "brand_new_tool", map[string]string{"Other": canary}), nil},
		{101, 3, agyStepMeta(t0+10, "", nil), nil},
		{15, 3, agyStepMeta(t0+11, "", nil), nil},
	}, [][]byte{agyGen(1000, 50, 0, 33000), agyGen(900, 40, 500, 42000)})
	conv("C2", [][]any{{15, 3, agyStepMeta(t0+3, "", nil), nil}}, nil)
	return home, root
}

func TestAgyIngestShape(t *testing.T) {
	t.Parallel()
	home, root := agyFixture(t)
	src := filepath.Join(home, ".gemini", "antigravity-cli")
	for _, d := range []string{src, filepath.Join(src, "conversations")} {
		if err := os.Chmod(d, 0o500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.Chmod(d, 0o700) })
	}
	before, _ := os.ReadDir(filepath.Join(src, "conversations"))

	dir := t.TempDir()
	s := openT(t, filepath.Join(dir, "metrics.db"))
	r := ingestT(t, s, Options{Home: home})
	if r.Sessions != 2 || len(r.Failed) != 0 {
		t.Fatalf("result %+v, want 2 sessions, none failed", r)
	}
	after, _ := os.ReadDir(filepath.Join(src, "conversations"))
	if len(after) != len(before) {
		t.Fatalf("files appeared beside the live databases: %v", after)
	}

	q := func(query string) any {
		var v any
		if err := s.db.QueryRow(query).Scan(&v); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
		return v
	}
	checks := map[string]any{
		`SELECT vendor || project_root FROM sessions WHERE id='C1'`:                      "agy" + root,
		`SELECT parent_id || '/' || agent_type FROM sessions WHERE id='C2'`:              "C1/explorer",
		`SELECT model FROM sessions WHERE id='C1'`:                                       "gemini-test",
		`SELECT count(*) FROM steps WHERE session_id='C1' AND kind='tool'`:               int64(4),
		`SELECT count(*) FROM steps WHERE session_id='C1' AND kind='user'`:               int64(1),
		`SELECT count(*) FROM steps WHERE session_id='C1' AND kind='assistant'`:          int64(2),
		`SELECT count(*) FROM steps WHERE tool='Bash'`:                                   int64(1),
		`SELECT count(*) FROM steps WHERE tool='Read' AND is_error=1 AND skill='golang'`: int64(1),
		`SELECT count(*) FROM steps WHERE target_kind='plan'`:                            int64(1),
		`SELECT count(*) FROM steps WHERE tool='agy:brand_new_tool'`:                     int64(1),
		`SELECT sum(tok_in) FROM steps WHERE kind='generation'`:                          int64(1900),
		`SELECT sum(cache_read) FROM steps WHERE kind='generation'`:                      int64(500),
		`SELECT max(context) FROM steps WHERE kind='generation'`:                         int64(42000),
		`SELECT group_concat(verb, '|') FROM step_verbs WHERE session_id='C1'`:           "git add .|go test -race",
		`SELECT started_at FROM sessions WHERE id='C1'`:                                  int64(1791367200000),
	}
	for query, want := range checks {
		if got := q(query); got != want {
			t.Errorf("%s = %v (%T), want %v", query, got, got, want)
		}
	}

	if r2 := ingestT(t, s, Options{Home: home}); r2.Sessions+r2.Steps != 0 {
		t.Fatalf("second ingest added %+v", r2)
	}
	exp := filepath.Join(dir, "export.jsonl")
	if err := s.Export(exp); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{filepath.Join(dir, "metrics.db"), filepath.Join(dir, "metrics.db-wal"), exp} {
		if b, _ := os.ReadFile(f); bytes.Contains(b, []byte(canary)) {
			t.Errorf("%s holds the canary", filepath.Base(f))
		}
	}
	if entries, _ := filepath.Glob(filepath.Join(dir, "metrics-agy-*")); len(entries) != 0 {
		t.Errorf("temporary copies left behind: %v", entries)
	}
}

// An ingest killed mid-copy leaves metrics-agy-*; the next ingest sweeps
// copies older than an hour and keeps a fresh one (another ingest's).
func TestIngestSweepsStaleCopies(t *testing.T) {
	t.Parallel()
	home, _ := agyFixture(t)
	dir := t.TempDir()
	s := openT(t, filepath.Join(dir, "metrics.db"))
	old, fresh := filepath.Join(dir, "metrics-agy-old"), filepath.Join(dir, "metrics-agy-fresh")
	for _, d := range []string{old, fresh} {
		os.MkdirAll(d, 0o700)
		os.WriteFile(filepath.Join(d, "C1.db"), []byte("copy"), 0o600)
	}
	past := time.Now().Add(-2 * time.Hour)
	os.Chtimes(old, past, past)
	ingestT(t, s, Options{Home: home})
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Error("a stale copy was kept")
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Error("a fresh copy (another ingest's) was removed")
	}
}

// A conversation ingested while a tool step was still running is read again
// when it changes: the step's later status reaches the store (review
// 2026-10-08: rows were inserted once and never updated).
func TestAgyStepUpdatedOnReingest(t *testing.T) {
	t.Parallel()
	home, _ := agyFixture(t)
	s := openT(t, filepath.Join(t.TempDir(), "metrics.db"))
	o := Options{Home: home}
	ingestT(t, s, o)
	src := filepath.Join(home, ".gemini", "antigravity-cli")
	db, _ := sql.Open("sqlite", filepath.Join(src, "conversations", "C1.db"))
	db.Exec(`UPDATE steps SET status = 7 WHERE idx = 2`) // the run_command step fails late
	db.Close()
	sum, _ := sql.Open("sqlite", filepath.Join(src, "conversation_summaries.db"))
	sum.Exec(`UPDATE conversation_summaries SET last_modified_time = '2026-10-08 10:06:00+00:00' WHERE conversation_id = 'C1'`)
	sum.Close()
	ingestT(t, s, o)
	var e int
	s.db.QueryRow(`SELECT is_error FROM steps WHERE ext_id = 'C1:2'`).Scan(&e)
	if e != 1 {
		t.Fatalf("is_error = %d after the step failed, want 1", e)
	}
}

// agyRunCopy is the Antigravity fixture as another run's home: the same
// shape under conversation ids R1 and R2, as a sandbox run's own
// conversations would be.
func agyRunCopy(t *testing.T) string {
	t.Helper()
	home, _ := agyFixture(t)
	dir := filepath.Join(home, ".gemini", "antigravity-cli")
	sqliteT(t, filepath.Join(dir, "conversation_summaries.db"),
		`UPDATE conversation_summaries SET parent_conversation_id = 'R1' WHERE parent_conversation_id = 'C1'`,
		`UPDATE conversation_summaries SET conversation_id = 'R' || substr(conversation_id, 2) WHERE conversation_id IN ('C1', 'C2')`)
	for _, id := range []string{"1", "2"} {
		if err := os.Rename(filepath.Join(dir, "conversations", "C"+id+".db"), filepath.Join(dir, "conversations", "R"+id+".db")); err != nil {
			t.Fatal(err)
		}
	}
	return home
}

func TestSourceLabelAndOutcome(t *testing.T) {
	t.Parallel()
	home, _ := agyFixture(t)
	s := openT(t, filepath.Join(t.TempDir(), "metrics.db"))
	ingestT(t, s, Options{Home: "/nonexistent", Source: home, Label: "arm=lean", Outcome: "pass"})
	var n int
	s.db.QueryRow(`SELECT count(*) FROM sessions WHERE label='arm=lean' AND outcome='pass'`).Scan(&n)
	if n != 2 {
		t.Fatalf("labelled sessions = %d, want 2", n)
	}
	for _, o := range []Options{{Source: "x"}, {Label: "nokv"}, {Outcome: "maybe", Source: "x", Label: "a=b"}, {Outcome: "pass"}, {Label: "a=b"}} {
		if o.Validate() == nil {
			t.Errorf("Validate(%+v) accepted", o)
		}
	}
}

// The kit ingests a run first and learns its outcome later: a second ingest
// with --outcome stamps the label's sessions that have none, even though no
// conversation changed, and leaves an earlier run's outcome alone.
func TestOutcomeStampedAfterTheRun(t *testing.T) {
	t.Parallel()
	run1, _ := agyFixture(t)
	s := openT(t, filepath.Join(t.TempDir(), "metrics.db"))
	ingestT(t, s, Options{Source: run1, Label: "arm=x", Outcome: "fail"})

	run2 := agyRunCopy(t) // a second run of the same arm: other conversation ids
	ingestT(t, s, Options{Source: run2, Label: "arm=x"})
	ingestT(t, s, Options{Source: run2, Label: "arm=x", Outcome: "pass"})
	got := map[string]string{}
	rows, _ := s.db.Query(`SELECT id, COALESCE(outcome, '') FROM sessions WHERE parent_id IS NULL`)
	for rows.Next() {
		var id, o string
		rows.Scan(&id, &o)
		got[id] = o
	}
	rows.Close()
	if got["C1"] != "fail" || got["R1"] != "pass" {
		t.Fatalf("outcomes %v, want C1 fail (kept) and R1 pass (stamped late)", got)
	}
}

// An agent name or a model is stored only when it is name-shaped: a
// prompt-injected session cannot put escape bytes or prose into the store or
// onto the operator's terminal (security review of v2.6.0, part 1).
func TestAgyIdentifiersAreNameShaped(t *testing.T) {
	t.Parallel()
	home, _ := agyFixture(t)
	dir := filepath.Join(home, ".gemini", "antigravity-cli")
	sqliteT(t, filepath.Join(dir, "conversation_summaries.db"),
		`UPDATE conversation_summaries SET agent_name = 'rev' || char(27) || 'viewer free text' WHERE conversation_id = 'C2'`)
	sqliteT(t, filepath.Join(dir, "conversations", "C1.db"), `DELETE FROM gen_metadata`)
	db, _ := sql.Open("sqlite", filepath.Join(dir, "conversations", "C1.db"))
	db.Exec(`INSERT INTO gen_metadata VALUES (0, ?, 0)`, pbB(1, pbB(19, []byte("x\x1b[31mred"))))
	db.Close()
	s := openT(t, filepath.Join(t.TempDir(), "metrics.db"))
	ingestT(t, s, Options{Home: home})
	var agent, model sql.NullString
	s.db.QueryRow(`SELECT agent_type FROM sessions WHERE id = 'C2'`).Scan(&agent)
	s.db.QueryRow(`SELECT model FROM sessions WHERE id = 'C1'`).Scan(&model)
	var good int
	s.db.QueryRow(`SELECT count(*) FROM steps WHERE skill = 'golang'`).Scan(&good)
	if agent.Valid || model.Valid || good != 1 {
		t.Fatalf("agent %v, model %v, golang %d; want NULL, NULL, 1", agent, model, good)
	}
}

// BUG-152's rule: what ingest prints is filtered by Unicode class: a control
// byte, a bidi override or a line separator in a conversation id never
// reaches the terminal (release review of v2.6.0, round 4).
func TestIngestPrintsNoControlOrFormatCharacters(t *testing.T) {
	t.Parallel()
	for _, id := range []string{"bad\x1b]0;t\x07", "bad\u202eevil\u2028next"} {
		home, _ := agyFixture(t)
		dir := filepath.Join(home, ".gemini", "antigravity-cli")
		sqliteT(t, filepath.Join(dir, "conversation_summaries.db"),
			`INSERT INTO conversation_summaries VALUES ('`+id+`', '2026-10-08 10:05:00+00:00', '[]', '', '')`)
		// Not a database: the copy opens and the read fails, which is printed.
		os.WriteFile(filepath.Join(dir, "conversations", id+".db"), []byte("not a database"), 0o600)
		s := openT(t, filepath.Join(t.TempDir(), "metrics.db"))
		var out bytes.Buffer
		r, err := Ingest(s, Options{Home: home}, &out)
		if err != nil {
			t.Fatal(err)
		}
		if len(r.Failed) == 0 {
			t.Fatalf("the unreadable conversation did not fail, so nothing was printed to check: %q", out.String())
		}
		if strings.ContainsAny(out.String(), "\x1b\x07\u202e\u2028") {
			t.Fatalf("ingest printed a control, format or separator character:\n%q", out.String())
		}
	}
}

// TestRecordRead pins C3's record verbs (plan D8, D16): the kind of the ID
// `fyr record get` names, `list` for `fyr record list`, `record` for an
// unknown prefix or no ID, and nothing for another program or verb.
func TestRecordRead(t *testing.T) {
	t.Parallel()
	for cmd, want := range map[string]string{
		"fyr record get HANDOFF-2026-10-25-1908-handoff-x":                 "handoff",
		"fyr --home /x record get --global FEEDBACK-2026-10-21-1439-x":     "feedback",
		"fyr record --home=/x get --repo /r TEST-2026-10-25-1900-verify-x": "testing",
		"go run ./cmd/fyr record get BUG-001":                              "bug",
		".agents/scratch/bin/fyr record get PROPOSAL-x":                    "proposal",
		"cd x && fyr record list --open":                                   "list",
		"FYR_X=1 env -u Y fyr record list":                                 "list",
		"fyr record get FOO-1":                                             "record",
		"fyr record get":                                                   "record",
		"fyr record get --home /x":                                         "record",
		"fyr-bin record get BUG-001":                                       "",
		"fyr search x":                                                     "",
		"echo fyr record get BUG-001":                                      "",
		"fyr record add handoff --title T":                                 "",
		"fyr index && fyr record get BUG-001":                              "",
		"go run ./cmd/other record get BUG-001":                            "",
		"cat <<EOF\nfyr record get BUG-001\nEOF":                           "",
		"git log | fyr record get ADR-063":                                 "adr",
	} {
		if got := recordRead(cmd); got != want {
			t.Errorf("recordRead(%q) = %q, want %q", cmd, got, want)
		}
	}
}

// TestFirstReadsRecords: a main session's first three trail reads count a
// record verb run through Bash by its kind, beside a Read's file kind; a Bash
// step that is no record verb carries no kind and takes no slot (D17).
func TestFirstReadsRecords(t *testing.T) {
	t.Parallel()
	home, root := agyFixture(t)
	p := filepath.Join(home, ".gemini", "antigravity-cli", "conversations", "C1.db")
	db, err := sql.Open("sqlite", p)
	if err != nil {
		t.Fatal(err)
	}
	const t0 = 1791367200
	steps := [][]any{
		{14, 3, agyStepMeta(t0, "", nil)},
		{132, 3, agyStepMeta(t0+1, "run_command", map[string]string{"CommandLine": "fyr record list --open"})},
		{132, 3, agyStepMeta(t0+2, "run_command", map[string]string{"CommandLine": "ls"})},
		{132, 3, agyStepMeta(t0+3, "run_command", map[string]string{"CommandLine": "fyr record get HANDOFF-2026-10-25-1908-" + canary})},
		{132, 3, agyStepMeta(t0+4, "view_file", map[string]string{"AbsolutePath": filepath.Join(root, "AGENTS.md")})},
		{132, 3, agyStepMeta(t0+5, "view_file", map[string]string{"AbsolutePath": filepath.Join(root, ".agents", "docs", "plans", "p.md")})},
		{15, 3, agyStepMeta(t0+6, "", nil)},
	}
	if _, err := db.Exec(`DELETE FROM steps`); err != nil {
		t.Fatal(err)
	}
	for i, st := range steps {
		if _, err := db.Exec(`INSERT INTO steps VALUES (?, ?, ?, ?, NULL, NULL)`, i, st[0], st[1], st[2]); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()
	s := openT(t, filepath.Join(t.TempDir(), "metrics.db"))
	ingestT(t, s, Options{Home: home})
	sum, err := s.Show(ShowOptions{Since: time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC), Now: time.Date(2026, 10, 9, 0, 0, 0, 0, time.UTC)})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]int{"list": 1, "handoff": 1, "doc": 1}
	if len(sum.C.FirstReads) != len(want) {
		t.Errorf("first_reads %v, want %v", sum.C.FirstReads, want)
	}
	for k, n := range want {
		if sum.C.FirstReads[k] != n {
			t.Errorf("first_reads %v, want %v", sum.C.FirstReads, want)
			break
		}
	}
	var n int
	s.db.QueryRow(`SELECT count(*) FROM steps WHERE tool = 'Bash' AND target_kind IS NOT NULL`).Scan(&n)
	if n != 2 {
		t.Errorf("%d Bash steps carry a kind, want 2 (the two record verbs)", n)
	}
	var raw string
	s.db.QueryRow(`SELECT group_concat(COALESCE(target_kind, ''), ',') FROM steps`).Scan(&raw)
	if strings.Contains(raw, canary) || strings.Contains(raw, "HANDOFF-") {
		t.Errorf("a target_kind holds the command's ID: %q", raw)
	}
}

// A conversation Antigravity dated with Go's zero time and that has no steps
// is stored with no end time and a zero ingest mtime, never the zero time's
// negative milliseconds (BUG-181).
func TestAgyZeroTimeIsNoTime(t *testing.T) {
	t.Parallel()
	home, root := agyFixture(t)
	dir := filepath.Join(home, ".gemini", "antigravity-cli")
	sqliteT(t, filepath.Join(dir, "conversation_summaries.db"),
		`INSERT INTO conversation_summaries VALUES ('C3', '0001-01-01 00:00:00+00:00', '["file://`+root+`"]', '', '')`)
	sqliteT(t, filepath.Join(dir, "conversations", "C3.db"),
		"CREATE TABLE steps (`idx` integer, `step_type` integer NOT NULL DEFAULT 0, `status` integer NOT NULL DEFAULT 0, `metadata` blob, `error_details` blob, `step_payload` blob)",
		"CREATE TABLE gen_metadata (`idx` integer, `data` blob, `size` integer NOT NULL DEFAULT 0)")
	s := openT(t, filepath.Join(t.TempDir(), "metrics.db"))
	ingestT(t, s, Options{Home: home})
	var ended, mtime any
	if err := s.db.QueryRow(`SELECT ended_at FROM sessions WHERE id = 'C3'`).Scan(&ended); err != nil {
		t.Fatal(err)
	}
	if err := s.db.QueryRow(`SELECT mtime FROM ingest_state WHERE source LIKE '%C3.db'`).Scan(&mtime); err != nil {
		t.Fatal(err)
	}
	if ended != nil || mtime != int64(0) {
		t.Fatalf("ended_at %v, mtime %v; want NULL and 0", ended, mtime)
	}
}

func agyGenModel(model string, in, out, cached, ctx uint64) []byte {
	usage := cat(pbV(2, in), pbV(3, out))
	if cached > 0 {
		usage = cat(usage, pbV(5, cached))
	}
	inner := cat(pbB(4, usage), pbB(9, pbB(10, cat(pbV(1, ctx), pbV(4, 256000)))), pbB(19, []byte(model)))
	return pbB(1, inner)
}

func TestV910MetricsIngestCompactionAndKnee(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	root := filepath.Join(t.TempDir(), "proj")
	os.MkdirAll(filepath.Join(home, harness.StateDir), 0o700)
	os.MkdirAll(root, 0o755)
	if err := models.SaveCatalog(home, models.Catalog{
		UpdatedAt: "2026-11-23T00:00:00Z",
		Entries:   []models.CatalogEntry{{ID: "custom-tight", DisplayName: "Tight", Status: "active", ContextWindow: 100000}},
	}); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(home, ".gemini", "antigravity-cli")
	os.MkdirAll(filepath.Join(dir, "conversations"), 0o755)
	sqliteT(t, filepath.Join(dir, "conversation_summaries.db"),
		"CREATE TABLE conversation_summaries (`conversation_id` text, `last_modified_time` datetime NOT NULL, `workspace_uris` text NOT NULL, `agent_name` text NOT NULL DEFAULT '', `parent_conversation_id` text NOT NULL DEFAULT '')",
		`INSERT INTO conversation_summaries VALUES ('K-OVER', '2026-10-08 10:05:00+00:00', '["file://`+root+`"]', '', '')`,
		`INSERT INTO conversation_summaries VALUES ('K-UNDER', '2026-10-08 10:05:00+00:00', '["file://`+root+`"]', '', '')`,
		`INSERT INTO conversation_summaries VALUES ('K-OVR', '2026-10-08 10:05:00+00:00', '["file://`+root+`"]', '', '')`,
	)
	writeConv := func(id string, steps [][]any, gens [][]byte) {
		p := filepath.Join(dir, "conversations", id+".db")
		sqliteT(t, p,
			"CREATE TABLE steps (`idx` integer, `step_type` integer NOT NULL DEFAULT 0, `status` integer NOT NULL DEFAULT 0, `metadata` blob, `error_details` blob, `step_payload` blob)",
			"CREATE TABLE gen_metadata (`idx` integer, `data` blob, `size` integer NOT NULL DEFAULT 0)")
		db, err := sql.Open("sqlite", p)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		for i, st := range steps {
			if _, err := db.Exec(`INSERT INTO steps VALUES (?, ?, ?, ?, NULL, NULL)`, i, st[0], st[1], st[2]); err != nil {
				t.Fatal(err)
			}
		}
		for i, g := range gens {
			db.Exec(`INSERT INTO gen_metadata VALUES (?, ?, ?)`, i, g, len(g))
		}
	}
	const t0 = 1791367200
	fileArg := map[string]string{"Path": filepath.Join(root, "a.go")}
	writeConv("K-OVER", [][]any{
		{14, 3, agyStepMeta(t0, "", nil)},
		{132, 3, agyStepMeta(t0+1, "read_file", fileArg)},
		{23, 3, agyStepMeta(t0+2, "", nil)}, // Antigravity checkpoint -> compaction
		{132, 3, agyStepMeta(t0+3, "read_file", fileArg)},
		{15, 3, agyStepMeta(t0+4, "", nil)},
	}, [][]byte{agyGenModel("claude-sonnet-4-6", 1000, 100, 0, 185000)})
	writeConv("K-UNDER", [][]any{
		{14, 3, agyStepMeta(t0, "", nil)},
		{15, 3, agyStepMeta(t0+2, "", nil)},
	}, [][]byte{agyGenModel("gemini-4-neon-high", 1000, 100, 0, 250000)})
	writeConv("K-OVR", [][]any{
		{14, 3, agyStepMeta(t0, "", nil)},
		{15, 3, agyStepMeta(t0+2, "", nil)},
	}, [][]byte{agyGenModel("custom-tight", 1000, 100, 0, 62000)})

	s := openT(t, Path(home))
	ingestT(t, s, Options{Home: home})

	var compactions int
	if err := s.db.QueryRow(`SELECT count(*) FROM steps WHERE session_id = 'K-OVER' AND kind = 'compaction'`).Scan(&compactions); err != nil || compactions != 1 {
		t.Fatalf("compaction steps = %d (err=%v), want 1", compactions, err)
	}
	gotKnee := map[string]int{}
	rows, _ := s.db.Query(`SELECT session_id, count(*) FROM events WHERE kind = 'knee_exceeded' GROUP BY session_id`)
	for rows.Next() {
		var sid string
		var cnt int
		rows.Scan(&sid, &cnt)
		gotKnee[sid] = cnt
	}
	rows.Close()
	if gotKnee["K-OVER"] != 1 || gotKnee["K-UNDER"] != 0 || gotKnee["K-OVR"] != 1 {
		t.Fatalf("knee_exceeded events = %v, want K-OVER=1, K-UNDER=0, K-OVR=1", gotKnee)
	}
	// Trajectory must clear seenReads at compaction step (no false REDUNDANT_READ).
	tr, err := s.Trajectories(TrajectoryOptions{SessionID: "K-OVER"})
	if err != nil || len(tr) != 1 || strings.Contains(strings.Join(tr[0].Anomalies, ","), "REDUNDANT_READ") {
		t.Fatalf("K-OVER trajectory = %+v (err=%v), want no REDUNDANT_READ after compaction", tr, err)
	}
}

func TestV910MetricsIngestTruth(t *testing.T) {
	t.Parallel()

	evalHome := t.TempDir()
	sb, root := agyFixture(t)
	const t0 = 1791367200
	when := time.Unix(t0+60, 0).UTC()
	gitT(t, root, when, "init", "-q", "-b", "main")
	os.WriteFile(filepath.Join(root, "f.go"), []byte("package p\n"), 0o644)
	gitT(t, root, when, "add", "f.go")
	gitT(t, root, when, "commit", "-q", "-m", "work")
	markRegistered(t, evalHome, root)
	_ = os.RemoveAll(filepath.Join(root, ".agents", "docs"))
	addRecord(t, brain.Options{Home: sb, Dir: root, Now: func() time.Time { return when }},
		brain.AddInput{Kind: "handoff", ID: "HANDOFF-" + stamp(when) + "-done", Title: "Handoff — done"}, "done\n")

	os.MkdirAll(filepath.Join(root, ".agents", "scratch"), 0o755)
	sqliteT(t, filepath.Join(root, ".agents", "scratch", "search.db"),
		`CREATE TABLE vet_history(conversation_id TEXT, turn_num INT, intent TEXT, gate TEXT, score INT, raw_prompt TEXT, suggested_skills TEXT, pivot_files TEXT, subtask_count INT, directive TEXT, duration_ms INT, timed_out INT, injected_bytes INT, pivots_used_count INT, skills_loaded_count INT, created_at INT)`,
		`INSERT INTO vet_history VALUES ('C1', 1, 'TASK', 'PROCEED', 90, 'p', 'golang,fyr-bug', 'f.go', 1, 'PROCEED', 25, 0, 128, 0, 0, 1791367200)`,
	)
	dir := filepath.Join(sb, ".gemini", "antigravity-cli")
	db, err := sql.Open("sqlite", filepath.Join(dir, "conversations", "C1.db"))
	if err != nil {
		t.Fatal(err)
	}
	db.Exec(`INSERT INTO steps VALUES (98, 23, 3, ?, NULL, NULL)`, agyStepMeta(t0+20, "", nil))
	db.Exec(`INSERT INTO steps VALUES (99, 132, 3, ?, NULL, NULL)`, agyStepMeta(t0+21, "read_file", map[string]string{"Path": "/home/u/.gemini/config/skills/golang/SKILL.md"}))
	db.Exec(`INSERT INTO steps VALUES (100, 132, 3, ?, NULL, NULL)`, agyStepMeta(t0+22, "read_file", map[string]string{"Path": filepath.Join(root, "skills", "fyr-bug", "SKILL.md")}))
	db.Exec(`INSERT INTO gen_metadata VALUES (2, ?, 0)`, agyGenModel("claude-sonnet-4-6", 1000, 50, 0, 190000))
	db.Close()

	s := openT(t, Path(evalHome))
	res := ingestT(t, s, Options{Home: evalHome, Source: sb, BrainHome: sb, Label: "eval=truth", Outcome: "pass", Run: "r/truth/1"})
	if res.TurnVets != 1 || !strings.Contains(res.Line(), "1 turn_vets added") {
		t.Fatalf("Result = %+v, line=%q; want TurnVets=1", res, res.Line())
	}
	var comp, knee, repoSkill, handoffs, loaded int
	var sug string
	s.db.QueryRow(`SELECT count(*) FROM steps WHERE session_id='C1' AND kind='compaction'`).Scan(&comp)
	s.db.QueryRow(`SELECT count(*) FROM events WHERE session_id='C1' AND kind='knee_exceeded'`).Scan(&knee)
	s.db.QueryRow(`SELECT count(*) FROM steps WHERE ext_id='C1:100' AND skill IS NOT NULL`).Scan(&repoSkill)
	s.db.QueryRow(`SELECT count(*) FROM events WHERE session_id='C1' AND kind='handoff'`).Scan(&handoffs)
	s.db.QueryRow(`SELECT suggested_skills, skills_loaded_count FROM turn_vets WHERE conversation_id='C1'`).Scan(&sug, &loaded)
	if comp != 1 || knee != 1 || repoSkill != 0 || handoffs != 1 || sug != "golang,fyr-bug" || loaded != 1 {
		t.Fatalf("truth mismatch: comp=%d knee=%d repoSkill=%d handoffs=%d sug=%q loaded=%d", comp, knee, repoSkill, handoffs, sug, loaded)
	}
}

func TestAgyHeadlessWorkerLineageAndBackfill(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	root := filepath.Join(t.TempDir(), "proj")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(home, ".gemini", "antigravity-cli")
	if err := os.MkdirAll(filepath.Join(dir, "conversations"), 0o755); err != nil {
		t.Fatal(err)
	}

	wtBuilder := filepath.Join(home, ".gemini", "antigravity-cli", "worktrees", "uuid-1", "workflow-builder-abc123")
	sqliteT(t, filepath.Join(dir, "conversation_summaries.db"),
		"CREATE TABLE conversation_summaries (`conversation_id` text, `last_modified_time` datetime NOT NULL, `workspace_uris` text NOT NULL, `agent_name` text NOT NULL DEFAULT '', `parent_conversation_id` text NOT NULL DEFAULT '', `title` text NOT NULL DEFAULT '', `preview` text NOT NULL DEFAULT '')",
		`INSERT INTO conversation_summaries VALUES ('W_FINISH_BLD', '2026-10-08 10:05:00+00:00', '["file://`+root+`"]', '', '', 'Slice work', '')`,
		`INSERT INTO conversation_summaries VALUES ('W_FINISH_GEN', '2026-10-08 10:05:00+00:00', '["file://`+root+`"]', '', '', 'Task', '')`,
		`INSERT INTO conversation_summaries VALUES ('W_REVIEW_SEC', '2026-10-08 10:05:00+00:00', '["file://`+root+`"]', '', '', 'Review task (security lens) on 2026-12-25', '')`,
		`INSERT INTO conversation_summaries VALUES ('W_JUDGE_GATE', '2026-10-08 10:05:00+00:00', '["file://`+root+`"]', '', '', '', 'Evaluate the git diff and verify.stamp summary strictly against the criterion. Do NOT call any tools.')`,
		`INSERT INTO conversation_summaries VALUES ('W_WORKTREE', '2026-10-08 10:05:00+00:00', '["file://`+wtBuilder+`"]', '', '', 'Build slice', '')`,
		`INSERT INTO conversation_summaries VALUES ('M_INTERACTIVE', '2026-10-08 10:05:00+00:00', '["file://`+root+`"]', '', '', 'Help me review the gate judge and builder worker', 'Can you check why finish failed?')`,
		`INSERT INTO conversation_summaries VALUES ('S_EXPLICIT', '2026-10-08 10:05:00+00:00', '["file://`+root+`"]', 'explorer', 'M_INTERACTIVE', '', '')`,
		`INSERT INTO conversation_summaries VALUES ('M_INJECTED', '2026-10-08 10:05:00+00:00', '["file://`+root+`"]', 'rev' || char(27) || 'bad', '', 'Review task (security lens)', '')`,
		`INSERT INTO conversation_summaries VALUES ('W_BACKFILL_EMPTY', '2026-10-08 10:05:00+00:00', '["file://`+root+`"]', '', '', '', '')`,
		`INSERT INTO conversation_summaries VALUES ('W_BACKFILL_NULL', '2026-10-08 10:05:00+00:00', '["file://`+root+`"]', '', '', '', '')`,
		`INSERT INTO conversation_summaries VALUES ('W_UNCHANGED', '2026-10-08 10:05:00+00:00', '["file://`+root+`"]', '', '', '', '')`,
		`INSERT INTO conversation_summaries VALUES ('W_KEEP', '2026-10-08 10:05:00+00:00', '["file://`+root+`"]', '', '', '', '')`,
	)

	writeConv := func(id string, steps [][]any) {
		p := filepath.Join(dir, "conversations", id+".db")
		sqliteT(t, p,
			"CREATE TABLE steps (`idx` integer, `step_type` integer NOT NULL DEFAULT 0, `status` integer NOT NULL DEFAULT 0, `metadata` blob, `error_details` blob, `step_payload` blob)",
			"CREATE TABLE gen_metadata (`idx` integer, `data` blob, `size` integer NOT NULL DEFAULT 0)")
		db, err := sql.Open("sqlite", p)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		for i, st := range steps {
			if _, err := db.Exec(`INSERT INTO steps VALUES (?, ?, ?, ?, NULL, NULL)`, i, st[0], st[1], st[2]); err != nil {
				t.Fatal(err)
			}
		}
	}
	const t0 = 1791367200
	writeConv("W_FINISH_BLD", [][]any{
		{14, 3, agyStepMeta(t0, "", nil)},
		{132, 3, agyStepMeta(t0+1, "finish", map[string]any{"result": map[string]any{"slice_id": "s1", "branch": "work/s1", "status": "DONE"}})},
	})
	writeConv("W_FINISH_GEN", [][]any{
		{14, 3, agyStepMeta(t0, "", nil)},
		{132, 3, agyStepMeta(t0+1, "finish", map[string]any{"ok": true})},
	})
	writeConv("W_REVIEW_SEC", [][]any{{14, 3, agyStepMeta(t0, "", nil)}, {15, 3, agyStepMeta(t0+1, "", nil)}})
	writeConv("W_JUDGE_GATE", [][]any{{14, 3, agyStepMeta(t0, "", nil)}, {15, 3, agyStepMeta(t0+1, "", nil)}})
	writeConv("W_WORKTREE", [][]any{{14, 3, agyStepMeta(t0, "", nil)}, {15, 3, agyStepMeta(t0+1, "", nil)}})
	writeConv("M_INTERACTIVE", [][]any{
		{14, 3, agyStepMeta(t0, "", nil)},
		{132, 3, agyStepMeta(t0+1, "run_command", map[string]string{"CommandLine": "go test ./..."})},
		{15, 3, agyStepMeta(t0+2, "", nil)},
	})
	writeConv("S_EXPLICIT", [][]any{{15, 3, agyStepMeta(t0+1, "", nil)}})
	writeConv("M_INJECTED", [][]any{{14, 3, agyStepMeta(t0, "", nil)}, {132, 3, agyStepMeta(t0+1, "finish", map[string]any{"ok": true})}})
	writeConv("W_BACKFILL_EMPTY", [][]any{{132, 3, agyStepMeta(t0+1, "finish", map[string]any{"ok": true})}})
	writeConv("W_BACKFILL_NULL", [][]any{{132, 3, agyStepMeta(t0+1, "finish", map[string]any{"ok": true})}})
	writeConv("W_UNCHANGED", [][]any{{132, 3, agyStepMeta(t0+1, "finish", map[string]any{"ok": true})}})
	writeConv("W_KEEP", [][]any{{132, 3, agyStepMeta(t0+1, "finish", map[string]any{"ok": true})}})

	s := openT(t, filepath.Join(t.TempDir(), "metrics.db"))
	// Pre-seed legacy rows to verify ON CONFLICT and unchanged backfill behavior.
	unchangedPath := filepath.Join(dir, "conversations", "W_UNCHANGED.db")
	fi, err := os.Stat(unchangedPath)
	if err != nil {
		t.Fatal(err)
	}
	modMS := time.Date(2026, 10, 8, 10, 5, 0, 0, time.UTC).UnixMilli()
	for _, q := range []string{
		`INSERT INTO sessions(id, vendor, project_root, agent_type) VALUES ('W_BACKFILL_EMPTY', 'agy', '` + root + `', '')`,
		`INSERT INTO sessions(id, vendor, project_root, agent_type) VALUES ('W_BACKFILL_NULL', 'agy', '` + root + `', NULL)`,
		`INSERT INTO sessions(id, vendor, project_root, agent_type) VALUES ('W_UNCHANGED', 'agy', '` + root + `', '')`,
		`INSERT INTO steps(session_id, ext_id, ts, kind, tool) VALUES ('W_UNCHANGED', 'W_UNCHANGED:0', 1791367201000, 'tool', 'agy:finish')`,
		`INSERT INTO sessions(id, vendor, project_root, agent_type) VALUES ('W_KEEP', 'agy', '` + root + `', 'reviewer')`,
	} {
		if _, err := s.db.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if _, err := s.db.Exec(`INSERT INTO ingest_state(source, mtime, size) VALUES (?, ?, ?)`, unchangedPath, modMS, fi.Size()); err != nil {
		t.Fatal(err)
	}

	ingestT(t, s, Options{Home: home})

	want := map[string]string{
		"W_FINISH_BLD":     "builder",
		"W_FINISH_GEN":     "worker",
		"W_REVIEW_SEC":     "security",
		"W_JUDGE_GATE":     "judge",
		"W_WORKTREE":       "builder",
		"M_INTERACTIVE":    "",
		"S_EXPLICIT":       "explorer",
		"M_INJECTED":       "",
		"W_BACKFILL_EMPTY": "worker",
		"W_BACKFILL_NULL":  "worker",
		"W_UNCHANGED":      "worker",
		"W_KEEP":           "reviewer",
	}
	for id, wantAgent := range want {
		var got sql.NullString
		if err := s.db.QueryRow(`SELECT agent_type FROM sessions WHERE id = ?`, id).Scan(&got); err != nil {
			t.Fatalf("query %s: %v", id, err)
		}
		if got.String != wantAgent {
			t.Errorf("session %s agent_type = %q (valid=%v), want %q", id, got.String, got.Valid, wantAgent)
		}
	}
}

func TestAgyHeadlessWorkerPrecisionAndRecall(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	root := filepath.Join(t.TempDir(), "proj")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(home, ".gemini", "antigravity-cli")
	if err := os.MkdirAll(filepath.Join(dir, "conversations"), 0o755); err != nil {
		t.Fatal(err)
	}

	sqliteT(t, filepath.Join(dir, "conversation_summaries.db"),
		"CREATE TABLE conversation_summaries (`conversation_id` text, `last_modified_time` datetime NOT NULL, `workspace_uris` text NOT NULL, `agent_name` text NOT NULL DEFAULT '', `parent_conversation_id` text NOT NULL DEFAULT '', `title` text NOT NULL DEFAULT '', `preview` text NOT NULL DEFAULT '')",
		// Must-fail: multi-turn interactive session quoting headless review/finish markers stays main ("").
		`INSERT INTO conversation_summaries VALUES ('M_MULTI_QUOTE', '2026-10-08 10:05:00+00:00', '["file://`+root+`"]', '', '', 'Debugging Review task (security lens) prompt', 'when you are done, call the finish tool')`,
		// Must-fail: multi-turn unchanged session quoting review marker stays main on backfill.
		`INSERT INTO conversation_summaries VALUES ('M_MULTI_BACKFILL', '2026-10-08 10:05:00+00:00', '["file://`+root+`"]', '', '', 'Review task (security lens)', '')`,
		// Must-pass: single-turn preamble-prefixed headless review sessions without finish tool.
		`INSERT INTO conversation_summaries VALUES ('W_PRE_REV', '2026-10-08 10:05:00+00:00', '["file://`+root+`"]', '', '', 'Code review', 'You are a senior code reviewer. Report only: never modify source...')`,
		`INSERT INTO conversation_summaries VALUES ('W_PRE_SEC', '2026-10-08 10:05:00+00:00', '["file://`+root+`"]', '', '', 'Security review', 'You are the security reviewer. Defensive review only: never build exploits...')`,
		`INSERT INTO conversation_summaries VALUES ('W_PRE_VER', '2026-10-08 10:05:00+00:00', '["file://`+root+`"]', '', '', 'Verify run', 'You run live runtime e2e and smoke verification and record the result.')`,
		// Must-pass: finish payload with phase_loop AUDIT_SCHEMA "role" field.
		`INSERT INTO conversation_summaries VALUES ('W_AUDIT_SEC', '2026-10-08 10:05:00+00:00', '["file://`+root+`"]', '', '', 'Audit task', '')`,
		// Must-pass: project and resume lenses map to explorer (both summary text and finish payload).
		`INSERT INTO conversation_summaries VALUES ('W_LENS_PROJ_TXT', '2026-10-08 10:05:00+00:00', '["file://`+root+`"]', '', '', 'Review task (project lens)', '')`,
		`INSERT INTO conversation_summaries VALUES ('W_LENS_RES_TXT', '2026-10-08 10:05:00+00:00', '["file://`+root+`"]', '', '', 'Review task (resume lens)', '')`,
		`INSERT INTO conversation_summaries VALUES ('W_LENS_PROJ_FIN', '2026-10-08 10:05:00+00:00', '["file://`+root+`"]', '', '', 'Lens task', '')`,
		`INSERT INTO conversation_summaries VALUES ('W_LENS_RES_FIN', '2026-10-08 10:05:00+00:00', '["file://`+root+`"]', '', '', 'Lens task', '')`,
	)

	writeConv := func(id string, steps [][]any) {
		p := filepath.Join(dir, "conversations", id+".db")
		sqliteT(t, p,
			"CREATE TABLE steps (`idx` integer, `step_type` integer NOT NULL DEFAULT 0, `status` integer NOT NULL DEFAULT 0, `metadata` blob, `error_details` blob, `step_payload` blob)",
			"CREATE TABLE gen_metadata (`idx` integer, `data` blob, `size` integer NOT NULL DEFAULT 0)")
		db, err := sql.Open("sqlite", p)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		for i, st := range steps {
			if _, err := db.Exec(`INSERT INTO steps VALUES (?, ?, ?, ?, NULL, NULL)`, i, st[0], st[1], st[2]); err != nil {
				t.Fatal(err)
			}
		}
	}
	const t0 = 1791367200
	writeConv("M_MULTI_QUOTE", [][]any{
		{14, 3, agyStepMeta(t0, "", nil)},
		{15, 3, agyStepMeta(t0+1, "", nil)},
		{14, 3, agyStepMeta(t0+2, "", nil)},
		{15, 3, agyStepMeta(t0+3, "", nil)},
	})
	writeConv("M_MULTI_BACKFILL", [][]any{
		{14, 3, agyStepMeta(t0, "", nil)},
		{15, 3, agyStepMeta(t0+1, "", nil)},
		{14, 3, agyStepMeta(t0+2, "", nil)},
	})
	writeConv("W_PRE_REV", [][]any{{14, 3, agyStepMeta(t0, "", nil)}, {15, 3, agyStepMeta(t0+1, "", nil)}})
	writeConv("W_PRE_SEC", [][]any{{14, 3, agyStepMeta(t0, "", nil)}, {15, 3, agyStepMeta(t0+1, "", nil)}})
	writeConv("W_PRE_VER", [][]any{{14, 3, agyStepMeta(t0, "", nil)}, {15, 3, agyStepMeta(t0+1, "", nil)}})
	writeConv("W_AUDIT_SEC", [][]any{
		{14, 3, agyStepMeta(t0, "", nil)},
		{132, 3, agyStepMeta(t0+1, "finish", map[string]any{"result": map[string]any{"role": "security", "verdict": "CLEAR"}})},
	})
	writeConv("W_LENS_PROJ_TXT", [][]any{{14, 3, agyStepMeta(t0, "", nil)}, {15, 3, agyStepMeta(t0+1, "", nil)}})
	writeConv("W_LENS_RES_TXT", [][]any{{14, 3, agyStepMeta(t0, "", nil)}, {15, 3, agyStepMeta(t0+1, "", nil)}})
	writeConv("W_LENS_PROJ_FIN", [][]any{
		{14, 3, agyStepMeta(t0, "", nil)},
		{132, 3, agyStepMeta(t0+1, "finish", map[string]any{"lens": "project", "verdict": "APPROVE"})},
	})
	writeConv("W_LENS_RES_FIN", [][]any{
		{14, 3, agyStepMeta(t0, "", nil)},
		{132, 3, agyStepMeta(t0+1, "finish", map[string]any{"lens": "resume", "verdict": "APPROVE"})},
	})

	s := openT(t, filepath.Join(t.TempDir(), "metrics.db"))
	// Pre-seed M_MULTI_BACKFILL as unchanged with 2 user steps to verify backfill also enforces single-turn gate.
	bfPath := filepath.Join(dir, "conversations", "M_MULTI_BACKFILL.db")
	fi, err := os.Stat(bfPath)
	if err != nil {
		t.Fatal(err)
	}
	modMS := time.Date(2026, 10, 8, 10, 5, 0, 0, time.UTC).UnixMilli()
	for _, q := range []string{
		`INSERT INTO sessions(id, vendor, project_root, agent_type) VALUES ('M_MULTI_BACKFILL', 'agy', '` + root + `', '')`,
		`INSERT INTO steps(session_id, ext_id, ts, kind) VALUES ('M_MULTI_BACKFILL', 'u:0', 1791367200000, 'user')`,
		`INSERT INTO steps(session_id, ext_id, ts, kind) VALUES ('M_MULTI_BACKFILL', 'u:1', 1791367202000, 'user')`,
	} {
		if _, err := s.db.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if _, err := s.db.Exec(`INSERT INTO ingest_state(source, mtime, size) VALUES (?, ?, ?)`, bfPath, modMS, fi.Size()); err != nil {
		t.Fatal(err)
	}

	ingestT(t, s, Options{Home: home})

	want := map[string]string{
		"M_MULTI_QUOTE":    "",
		"M_MULTI_BACKFILL": "",
		"W_PRE_REV":        "reviewer",
		"W_PRE_SEC":        "security",
		"W_PRE_VER":        "verifier",
		"W_AUDIT_SEC":      "security",
		"W_LENS_PROJ_TXT":  "explorer",
		"W_LENS_RES_TXT":   "explorer",
		"W_LENS_PROJ_FIN":  "explorer",
		"W_LENS_RES_FIN":   "explorer",
	}
	for id, wantAgent := range want {
		var got sql.NullString
		if err := s.db.QueryRow(`SELECT agent_type FROM sessions WHERE id = ?`, id).Scan(&got); err != nil {
			t.Fatalf("query %s: %v", id, err)
		}
		if got.String != wantAgent {
			t.Errorf("session %s agent_type = %q (valid=%v), want %q", id, got.String, got.Valid, wantAgent)
		}
	}
}
