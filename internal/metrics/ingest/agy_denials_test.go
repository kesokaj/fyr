package ingest

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/kesokaj/fyr/internal/sqliteutil"
)

func encodeProtoBytes(fieldNum int, data []byte) []byte {
	var out []byte
	appendVarint := func(v int) {
		for v >= 0x80 {
			out = append(out, byte(v&0x7f)|0x80)
			v >>= 7
		}
		out = append(out, byte(v))
	}
	appendVarint((fieldNum << 3) | 2)
	appendVarint(len(data))
	return append(out, data...)
}

func encodeRunCommandPayload(cmdLine, output string) []byte {
	inField := encodeProtoBytes(1, encodeProtoBytes(2, []byte(cmdLine)))
	outField := encodeProtoBytes(2, encodeProtoBytes(1, []byte(output)))
	return encodeProtoBytes(140, append(inField, outField...))
}

func TestImpactAndRouteDriftDetectors(t *testing.T) {
	t.Parallel()
	// Protobuf field 4 (tool args) and unrelated field 10 mentioning [IMPACT] must NOT trigger.
	argOnlyMeta := encodeProtoBytes(4, encodeProtoBytes(3, []byte(`{"CommandLine":"echo [IMPACT]"}`)))
	otherMeta := encodeProtoBytes(10, []byte("[IMPACT] unrelated metadata"))
	if HasImpactAdvisory(argOnlyMeta) || HasImpactAdvisory(otherMeta) {
		t.Fatal("HasImpactAdvisory false positive outside hook field [34, 5]")
	}
	// Hook output in exact path [34, 5] MUST trigger HasImpactAdvisory.
	hookMeta := append(argOnlyMeta, encodeProtoBytes(34, encodeProtoBytes(5, []byte("[IMPACT] internal/a.go -> docs: TDD.md")))...)
	if !HasImpactAdvisory(hookMeta) {
		t.Fatal("HasImpactAdvisory missed protobuf field [34, 5] [IMPACT]")
	}

	// [IMPACT_GAP] outside path [114, 1] must NOT trigger; exact path [114, 1] MUST trigger.
	if HasImpactGap(encodeProtoBytes(1, []byte("[IMPACT_GAP] wrong field"))) {
		t.Fatal("HasImpactGap false positive outside path [114, 1]")
	}
	gapPayload := encodeProtoBytes(114, encodeProtoBytes(1, []byte("Stop hook blocked termination: [IMPACT_GAP] unvisited TDD.md")))
	if !HasImpactGap(gapPayload) {
		t.Fatal("HasImpactGap missed protobuf path [114, 1]")
	}
	if HasImpactGap(encodeProtoBytes(114, encodeProtoBytes(1, []byte("ordinary system message")))) {
		t.Fatal("HasImpactGap false positive on plain system message")
	}

	// Route-drift marker in CommandLine input [140, 1, 2] MUST NOT trigger when stdout is clean.
	cmdLineOnly := encodeRunCommandPayload(`echo "  route-drift  " && fyr check`, "check: 0 findings (docs 0, specs 0, requirements 0, traces 0)")
	if HasRouteDriftOutput(cmdLineOnly) {
		t.Fatal("HasRouteDriftOutput false positive on CommandLine input [140, 1, 2]")
	}
	for _, sample := range []string{
		"docs/api.md:19  route-drift  documented route GET:/v1/accounts has no matching code handler",
		"web/app.js:12  client-route-drift  client route GET:/v1/accounts has no matching code handler",
		`{"rule":"route-drift","where":"openapi.yaml"}`,
		`{"rule": "client-route-drift", "where": "web/app.js"}`,
	} {
		if !HasRouteDriftOutput(encodeRunCommandPayload("fyr check", sample)) {
			t.Fatalf("HasRouteDriftOutput missed stdout sample %q", sample)
		}
	}
	if !isFyrCheckCommand("fyr index && fyr check") || isFyrCheckCommand("echo route-drift") {
		t.Fatal("isFyrCheckCommand classification wrong")
	}
}

func TestReadAgyStepsPayloadLegacyAndEventPersistence(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	// 1. Modern schema with step_payload + AgySystem (101) + AgyTool (132).
	modernPath := filepath.Join(dir, "modern.db")
	db, err := sql.Open("sqlite", sqliteutil.DSN(modernPath))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE steps (idx INT, step_type INT, status INT, metadata BLOB, error_details BLOB, step_payload BLOB)`); err != nil {
		t.Fatal(err)
	}
	bashCallMeta := append(
		encodeProtoBytes(4, append(encodeProtoBytes(2, []byte("run_command")), encodeProtoBytes(3, []byte(`{"CommandLine":"fyr check"}`))...)),
		encodeProtoBytes(34, encodeProtoBytes(5, []byte("[IMPACT] a.go -> b.go")))...,
	)
	if _, err := db.Exec(`INSERT INTO steps VALUES (1, ?, 3, ?, NULL, ?), (2, ?, 3, NULL, NULL, ?)`,
		AgyTool,
		bashCallMeta,
		encodeRunCommandPayload("fyr check", "docs/api.md:1  route-drift  documented route GET:/v1/x has no matching code handler"),
		AgySystem,
		encodeProtoBytes(114, encodeProtoBytes(1, []byte("Stop hook blocked termination: [IMPACT_GAP] unvisited TDD.md"))),
	); err != nil {
		t.Fatal(err)
	}
	steps, _, err := readAgySteps(db)
	if err != nil || len(steps) != 2 {
		t.Fatalf("readAgySteps(modern) = (%d, %v), want (2, nil)", len(steps), err)
	}

	// Verify Writer.agySteps persists impact_advisory, impact_gap, and route_drift rows end-to-end.
	mdb, err := sql.Open("sqlite", sqliteutil.DSN(filepath.Join(dir, "metrics.db")))
	if err != nil {
		t.Fatal(err)
	}
	defer mdb.Close()
	if _, err := mdb.Exec(`
		CREATE TABLE sessions (id TEXT PRIMARY KEY, vendor TEXT, project_root TEXT, repo_id TEXT, parent_id TEXT, agent_type TEXT, label TEXT, outcome TEXT, started_at INT, ended_at INT, run TEXT);
		CREATE TABLE steps (session_id TEXT, ext_id TEXT, ts INT, kind TEXT, tool TEXT, skill TEXT, target_kind TEXT, is_error INT, denied INT, cmd_hash TEXT, started_ms INT, ended_ms INT, wait_ms INT, PRIMARY KEY(session_id, ext_id));
		CREATE TABLE step_verbs (session_id TEXT, ext_id TEXT, n INT, verb TEXT, PRIMARY KEY(session_id, ext_id, n));
		CREATE TABLE events (session_id TEXT, ts INT, kind TEXT, ref TEXT, value TEXT, PRIMARY KEY(session_id, kind, ref));
	`); err != nil {
		t.Fatal(err)
	}
	tx, err := mdb.Begin()
	if err != nil {
		t.Fatal(err)
	}
	w := &Writer{tx: tx, salt: "test"}
	conv := AgyConv{ID: "sess-1", Root: dir}
	w.AgySession(conv)
	w.agySteps(conv, steps)
	if w.err != nil {
		t.Fatalf("Writer.agySteps: %v", w.err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	gotKinds := map[string]string{}
	rows, err := mdb.Query(`SELECT kind, value FROM events WHERE session_id = 'sess-1'`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			t.Fatal(err)
		}
		gotKinds[k] = v
	}
	for k, want := range map[string]string{"impact_advisory": "impact", "impact_gap": "gap", "route_drift": "drift"} {
		if gotKinds[k] != want {
			t.Fatalf("events[%q] = %q, want %q; all=%v", k, gotKinds[k], want, gotKinds)
		}
	}

	// 2. Legacy schema without step_payload must still read cleanly.
	legacyPath := filepath.Join(dir, "legacy.db")
	ldb, err := sql.Open("sqlite", sqliteutil.DSN(legacyPath))
	if err != nil {
		t.Fatal(err)
	}
	defer ldb.Close()
	if _, err := ldb.Exec(`CREATE TABLE steps (idx INT, step_type INT, status INT, metadata BLOB, error_details BLOB)`); err != nil {
		t.Fatal(err)
	}
	if _, err := ldb.Exec(`INSERT INTO steps VALUES (1, ?, 3, ?, NULL)`, AgyTool, encodeProtoBytes(34, encodeProtoBytes(5, []byte("[IMPACT] a.go")))); err != nil {
		t.Fatal(err)
	}
	lsteps, _, err := readAgySteps(ldb)
	if err != nil || len(lsteps) != 1 || !HasImpactAdvisory(lsteps[0].meta) {
		t.Fatalf("readAgySteps(legacy) = (%+v, %v)", lsteps, err)
	}
}
