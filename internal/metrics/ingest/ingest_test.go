package ingest

import (
	"bytes"
	"database/sql"
	"encoding/binary"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/sqliteutil"
)

func TestOptionsValidateMustPassAndMustFail(t *testing.T) {
	t.Parallel()
	passCases := []Options{
		{Home: "/h"},
		{Home: "/h", Source: "/sb", Label: "eval=row1"},
		{Home: "/h", Source: "/sb", Label: "eval=row1", Outcome: "pass", Run: "r1"},
		{Home: "/h", Source: "/sb", Label: "eval=row1", Outcome: "fail"},
		{Home: "/h", Source: "/sb", Label: "eval=row1", Outcome: "error"},
	}
	for _, tc := range passCases {
		if err := tc.Validate(); err != nil {
			t.Errorf("Validate(%+v) unexpected error: %v", tc, err)
		}
	}
	failCases := []Options{
		{Source: "/sb"},
		{Source: "/sb", Label: "badlabel"},
		{Source: "/sb", Label: "=val"},
		{Source: "/sb", Label: "k="},
		{Source: "/sb", Label: "k=v", Outcome: "bogus"},
		{Label: "k=v"},
		{Outcome: "pass"},
		{Run: "r1"},
		{Source: "/sb", Label: "k=v", Run: "bad\nrun"},
		{Source: "/sb", Label: "k=v", Run: strings.Repeat("x", 121)},
	}
	for _, tc := range failCases {
		if err := tc.Validate(); err == nil {
			t.Errorf("Validate(%+v) = nil, want error", tc)
		}
	}
}

func TestVerbHeredocAndRecordReadMustPassAndMustFail(t *testing.T) {
	t.Parallel()
	if got := Verb("git -C repo add -A && go run ./cmd/fyr metrics show --json"); !reflect.DeepEqual(got, []string{"git add -A", "fyr metrics show --json"}) {
		t.Errorf("Verb(go run fyr) = %v", got)
	}
	if got := Verb("go run ./other/tool -v file.go"); !reflect.DeepEqual(got, []string{"go run -v"}) {
		t.Errorf("Verb(go run unknown) = %v", got)
	}
	if got := Verb("gh secret123 --bad_Flag"); !reflect.DeepEqual(got, []string{"gh"}) {
		t.Errorf("Verb(unlisted subcommand/flag) = %v", got)
	}
	if got := Verb("cat <<'EOF'\nrm -rf /nope\nEOF\necho ok"); !reflect.DeepEqual(got, []string{"cat", "echo"}) {
		t.Errorf("Verb(heredoc) = %v", got)
	}
	if got := Verb("cat <<\nrm -rf /unterminated"); !reflect.DeepEqual(got, []string{"cat"}) {
		t.Errorf("Verb(unparsed heredoc) = %v", got)
	}
	if got := Verb("case $x in a|b) git status;; esac; (ls -la 2>&1) # ignored"); !reflect.DeepEqual(got, []string{"git status", "ls -la"}) {
		t.Errorf("Verb(case+subshell+comment) = %v", got)
	}
	if got := RecordRead("fyr --home /tmp/h record get ADR-001"); got != "adr" {
		t.Errorf("RecordRead(get ADR) = %q, want adr", got)
	}
	if got := RecordRead("go run ./cmd/fyr record list"); got != "list" {
		t.Errorf("RecordRead(list) = %q, want list", got)
	}
	if got := RecordRead("fyr record get UNKNOWN-1"); got != "record" {
		t.Errorf("RecordRead(unknown id) = %q, want record", got)
	}
	if got := RecordRead("fyr search foo"); got != "" {
		t.Errorf("RecordRead(non-record) = %q, want empty", got)
	}
}

func TestWaveStampAndSessionModelNormalization(t *testing.T) {
	t.Parallel()
	enc := EncodeWaveStamp("eval=row1", "2026-11-28-01")
	lbl, raw := DecodeWaveStamp(enc)
	if lbl != "eval=row1" || raw != "2026-11-28-01" {
		t.Errorf("DecodeWaveStamp(%q) = (%q, %q)", enc, lbl, raw)
	}
	if l2, r2 := DecodeWaveStamp("2026-11-28-01"); l2 != "" || r2 != "2026-11-28-01" {
		t.Errorf("DecodeWaveStamp(plain) = (%q, %q)", l2, r2)
	}
	if got := NormalizeSessionModel("gemini-4-neon", map[string]bool{"gemini-4-neon": true, "gemini-4-neon-high": true}); got != "gemini-4-neon-high" {
		t.Errorf("NormalizeSessionModel = %q", got)
	}
	if got := HookDenialKind("[CLAMPED] too big"); got != "clamped" {
		t.Errorf("HookDenialKind(clamped) = %q", got)
	}
	if got := HookDenialKind("normal error"); got != "" {
		t.Errorf("HookDenialKind(normal) = %q", got)
	}
}

func TestHeredocDelimsArms(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		line     string
		unparsed bool
	}{
		{"cat <<< word", false},
		{"cat <<'EOF", true},
		{"cat <<''", true},
		{"cat << ;", true},
	} {
		ds, unparsed := heredocDelims(c.line)
		if ds != nil || unparsed != c.unparsed {
			t.Errorf("heredocDelims(%q) = %v, %v; want none, %v", c.line, ds, unparsed, c.unparsed)
		}
	}
}

func TestIsAssignmentIdentBounds(t *testing.T) {
	t.Parallel()
	cases := []struct {
		in   string
		want bool
	}{
		{"A=1", true},
		{"_a9=val", true},
		{"FOO_BAR=baz", true},
		{"z0=", true},
		{"9A=1", false},
		{"=1", false},
		{"NOEQ", false},
		{"a-b=1", false},
		{"a.b=1", false},
	}
	for _, tc := range cases {
		if got := isAssignment(tc.in); got != tc.want {
			t.Errorf("isAssignment(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

func TestSD125ReadVetHistoryRowsOrderAndLedger(t *testing.T) {
	t.Parallel()
	sdb := filepath.Join(t.TempDir(), "search.db")
	db, err := sql.Open("sqlite", sqliteutil.DSN(sdb))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, q := range []string{
		`CREATE TABLE vet_history(conversation_id TEXT, turn_num INT, intent TEXT, gate TEXT, score INT, raw_prompt TEXT, suggested_skills TEXT, pivot_files TEXT, created_at INT)`,
		`CREATE TABLE read_ledger_stats(conversation_id TEXT, turn_num INT, saved_count INT)`,
		"INSERT INTO vet_history VALUES ('C1\x1b', 2, 'FIX', 'PROCEED', 80, 'p2', '', '', 200)",
		"INSERT INTO vet_history VALUES ('C1\x1b', 1, 'FIX', 'PROCEED', 70, 'p1', '', '', 100)",
		"INSERT INTO read_ledger_stats VALUES (' C1\x1b ', 99, 5)",
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	ledger, err := readLedgerSavings(db)
	if err != nil {
		t.Fatalf("readLedgerSavings: %v", err)
	}
	vets, err := (Deps{}).readVetHistoryRows(db, "/proj", "repo:proj", ledger)
	if err != nil || len(vets) != 2 {
		t.Fatalf("readVetHistoryRows len=%d err=%v", len(vets), err)
	}
	if vets[0].turnNum != 1 || vets[1].turnNum != 2 || vets[1].ledger != 5 || vets[0].convID != "C1?" {
		t.Fatalf("vets order/ledger = %+v", vets)
	}
}

func openTestMetricsIngestDB(t *testing.T) *sql.DB {
	t.Helper()
	p := filepath.Join(t.TempDir(), "metrics.db")
	db, err := sql.Open("sqlite", sqliteutil.DSN(p))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	for _, q := range []string{
		`CREATE TABLE meta(key TEXT PRIMARY KEY, value TEXT)`,
		`CREATE TABLE sessions(id TEXT PRIMARY KEY, vendor TEXT, project_root TEXT, repo_id TEXT NOT NULL DEFAULT '', parent_id TEXT, agent_type TEXT, model TEXT, label TEXT, outcome TEXT, started_at INTEGER, ended_at INTEGER, cost_usd REAL, duration_ms INTEGER, run TEXT)`,
		`CREATE TABLE steps(session_id TEXT, ext_id TEXT, ts INTEGER, kind TEXT, tool TEXT, skill TEXT, target_kind TEXT, is_error INTEGER, denied INTEGER, tok_in INTEGER, tok_out INTEGER, cache_read INTEGER, cache_write INTEGER, cmd_hash TEXT, context INTEGER, started_ms INTEGER, ended_ms INTEGER, wait_ms INTEGER, PRIMARY KEY(session_id, ext_id))`,
		`CREATE TABLE step_verbs(session_id TEXT, ext_id TEXT, n INTEGER, verb TEXT, PRIMARY KEY(session_id, ext_id, n))`,
		`CREATE TABLE events(session_id TEXT, ts INTEGER, kind TEXT, ref TEXT, value TEXT, PRIMARY KEY(session_id, kind, ref))`,
		`CREATE TABLE ingest_state(source TEXT PRIMARY KEY, size INTEGER, mtime INTEGER, offset INTEGER)`,
		`CREATE TABLE turn_vets(project_root TEXT NOT NULL, repo_id TEXT NOT NULL DEFAULT '', conversation_id TEXT NOT NULL, turn_num INTEGER NOT NULL, intent TEXT NOT NULL, gate TEXT NOT NULL, score INTEGER NOT NULL, bypassed INTEGER NOT NULL DEFAULT 0, skills_count INTEGER NOT NULL DEFAULT 0, pivots_count INTEGER NOT NULL DEFAULT 0, ledger_saved INTEGER NOT NULL DEFAULT 0, directive TEXT NOT NULL DEFAULT '', subtask_count INTEGER NOT NULL DEFAULT 0, duration_ms INTEGER NOT NULL DEFAULT 0, timed_out INTEGER NOT NULL DEFAULT 0, injected_bytes INTEGER NOT NULL DEFAULT 0, pivots_used_count INTEGER NOT NULL DEFAULT 0, skills_loaded_count INTEGER NOT NULL DEFAULT 0, suggested_skills TEXT NOT NULL DEFAULT '', created_at INTEGER NOT NULL, PRIMARY KEY(project_root, conversation_id, turn_num))`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	return db
}

func pbVarintIngest(n int, v uint64) []byte {
	return binary.AppendUvarint(binary.AppendUvarint(nil, uint64(n<<3)), v)
}

func pbBytesIngest(n int, b []byte) []byte {
	out := binary.AppendUvarint(nil, uint64(n<<3|2))
	out = binary.AppendUvarint(out, uint64(len(b)))
	return append(out, b...)
}

func genBlobIngest(model string, tokIn, cacheRead, used uint64) []byte {
	usage := bytes.Join([][]byte{pbVarintIngest(2, tokIn), pbVarintIngest(3, 20), pbVarintIngest(5, cacheRead)}, nil)
	parts := [][]byte{pbBytesIngest(4, usage), pbBytesIngest(19, []byte(model))}
	if used > 0 {
		parts = append(parts, pbBytesIngest(9, pbBytesIngest(10, pbVarintIngest(1, used))))
	}
	return pbBytesIngest(1, bytes.Join(parts, nil))
}

func stepMetaTimeIngest(sec uint64) []byte {
	return pbBytesIngest(1, pbVarintIngest(1, sec))
}

func writeAgyConvDBIngest(t *testing.T, dir, id string, steps [][]any, gens [][]byte) string {
	t.Helper()
	p := filepath.Join(dir, "conversations", id+".db")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", sqliteutil.DSN(p))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, q := range []string{
		`CREATE TABLE steps(idx INTEGER, step_type INTEGER NOT NULL DEFAULT 0, status INTEGER NOT NULL DEFAULT 0, metadata BLOB, error_details BLOB, step_payload BLOB)`,
		`CREATE TABLE gen_metadata(idx INTEGER, data BLOB, size INTEGER NOT NULL DEFAULT 0)`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	for _, s := range steps {
		if _, err := db.Exec(`INSERT INTO steps VALUES (?, ?, ?, ?, NULL, NULL)`, s[0], s[1], s[2], s[3]); err != nil {
			t.Fatal(err)
		}
	}
	for i, g := range gens {
		if _, err := db.Exec(`INSERT INTO gen_metadata VALUES (?, ?, ?)`, i, g, len(g)); err != nil {
			t.Fatal(err)
		}
	}
	return p
}

func TestAgyCheckpointCompactionFallbackAndNoOverwriteSearchDB(t *testing.T) {
	t.Parallel()
	mdb := openTestMetricsIngestDB(t)
	src := t.TempDir()
	tmp := t.TempDir()
	deps := Deps{DB: mdb, StorePath: filepath.Join(t.TempDir(), "metrics.db")}
	const t0 = 1791367200

	// Session 1 (gemini-4-neon-high, budget=500k, 85%=425k):
	// step 2 checkpoint after gen0 (424,999 < 425k => planned);
	// step 4 checkpoint after gen1 (425,000 >= 425k via tokIn+cacheRead fallback => emergency).
	src1 := writeAgyConvDBIngest(t, src, "CONV-SPLIT", [][]any{
		{0, AgyUser, 3, stepMetaTimeIngest(t0)},
		{1, AgyReply, 3, stepMetaTimeIngest(t0 + 1)},
		{2, AgyCheckpoint, 3, stepMetaTimeIngest(t0 + 2)},
		{3, AgyReply, 3, stepMetaTimeIngest(t0 + 3)},
		{4, AgyCheckpoint, 3, stepMetaTimeIngest(t0 + 4)},
	}, [][]byte{
		genBlobIngest("gemini-4-neon-high", 1000, 0, 424999),
		genBlobIngest("gemini-4-neon-high", 25000, 400000, 0),
	})
	c1 := AgyConv{ID: "CONV-SPLIT", Root: "/work/p", Modified: time.Unix(t0+10, 0).UnixMilli()}
	if err := deps.IngestAgyConversationWithOverrides(src, c1, src1, tmp, Options{}, nil); err != nil {
		t.Fatalf("IngestAgyConversationWithOverrides CONV-SPLIT: %v", err)
	}

	var k1, v1, k2, v2 string
	if err := mdb.QueryRow(`SELECT kind, value FROM events WHERE session_id = 'CONV-SPLIT' AND ref = 'agy_step:2'`).Scan(&k1, &v1); err != nil || k1 != "compaction_planned" || v1 != "1" {
		t.Fatalf("agy_step:2 = (%q, %q, %v), want (compaction_planned, 1)", k1, v1, err)
	}
	if err := mdb.QueryRow(`SELECT kind, value FROM events WHERE session_id = 'CONV-SPLIT' AND ref = 'agy_step:4'`).Scan(&k2, &v2); err != nil || k2 != "compaction_emergency" || v2 != "1" {
		t.Fatalf("agy_step:4 = (%q, %q, %v), want (compaction_emergency, 1)", k2, v2, err)
	}

	// Session 2: pre-existing ref='search_db' compaction event MUST NOT be overwritten or get agy_step:% rows.
	if _, err := mdb.Exec(`INSERT INTO events(session_id, ts, kind, ref, value) VALUES ('CONV-AUTH', 1000, 'compaction_planned', 'search_db', '2')`); err != nil {
		t.Fatal(err)
	}
	src2 := writeAgyConvDBIngest(t, src, "CONV-AUTH", [][]any{
		{0, AgyUser, 3, stepMetaTimeIngest(t0)},
		{1, AgyReply, 3, stepMetaTimeIngest(t0 + 1)},
		{7, AgyCheckpoint, 3, stepMetaTimeIngest(t0 + 2)},
	}, [][]byte{
		genBlobIngest("claude-sonnet-4-6", 1000, 0, 290000),
	})
	c2 := AgyConv{ID: "CONV-AUTH", Root: "/work/p", Modified: time.Unix(t0+10, 0).UnixMilli()}
	if err := deps.IngestAgyConversationWithOverrides(src, c2, src2, tmp, Options{}, nil); err != nil {
		t.Fatalf("IngestAgyConversationWithOverrides CONV-AUTH: %v", err)
	}

	var authKind, authVal string
	if err := mdb.QueryRow(`SELECT kind, value FROM events WHERE session_id = 'CONV-AUTH' AND ref = 'search_db'`).Scan(&authKind, &authVal); err != nil || authKind != "compaction_planned" || authVal != "2" {
		t.Fatalf("search_db event mutated: (%q, %q, %v)", authKind, authVal, err)
	}
	var fallbackCnt int
	if err := mdb.QueryRow(`SELECT count(*) FROM events WHERE session_id = 'CONV-AUTH' AND ref LIKE 'agy_step:%'`).Scan(&fallbackCnt); err != nil || fallbackCnt != 0 {
		t.Fatalf("expected 0 agy_step fallback rows when search_db exists, got %d (err=%v)", fallbackCnt, err)
	}

	// Session 3: gpt-oss-120b (128k budget, 85%=108,800) boundary + pre-reply checkpoint (0 tokens => planned).
	src3 := writeAgyConvDBIngest(t, src, "CONV-GPT", [][]any{
		{0, AgyUser, 3, stepMetaTimeIngest(t0)},
		{1, AgyCheckpoint, 3, stepMetaTimeIngest(t0 + 1)},
		{2, AgyReply, 3, stepMetaTimeIngest(t0 + 2)},
		{3, AgyCheckpoint, 3, stepMetaTimeIngest(t0 + 3)},
		{4, AgyReply, 3, stepMetaTimeIngest(t0 + 4)},
		{5, AgyCheckpoint, 3, stepMetaTimeIngest(t0 + 5)},
	}, [][]byte{
		genBlobIngest("gpt-oss-120b", 1000, 0, 108799),
		genBlobIngest("gpt-oss-120b", 1000, 0, 108800),
	})
	c3 := AgyConv{ID: "CONV-GPT", Root: "/work/p", Modified: time.Unix(t0+10, 0).UnixMilli()}
	if err := deps.IngestAgyConversationWithOverrides(src, c3, src3, tmp, Options{}, nil); err != nil {
		t.Fatalf("IngestAgyConversationWithOverrides CONV-GPT: %v", err)
	}
	for _, want := range []struct {
		ref, kind string
	}{
		{"agy_step:1", "compaction_planned"},
		{"agy_step:3", "compaction_planned"},
		{"agy_step:5", "compaction_emergency"},
	} {
		var gotKind string
		if err := mdb.QueryRow(`SELECT kind FROM events WHERE session_id = 'CONV-GPT' AND ref = ?`, want.ref).Scan(&gotKind); err != nil || gotKind != want.kind {
			t.Fatalf("CONV-GPT %s kind = (%q, %v), want %q", want.ref, gotKind, err, want.kind)
		}
	}
}
