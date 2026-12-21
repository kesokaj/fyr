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

func TestImpactAndRouteDriftDetectors(t *testing.T) {
	t.Parallel()
	// Protobuf field 4 (tool call arguments) mentioning [IMPACT] must NOT trigger HasImpactAdvisory.
	argOnlyMeta := encodeProtoBytes(4, encodeProtoBytes(3, []byte(`{"CommandLine":"echo [IMPACT]"}`)))
	if HasImpactAdvisory(argOnlyMeta) {
		t.Fatal("HasImpactAdvisory false positive on field 4 tool arguments")
	}
	// Hook output in field 34.5 MUST trigger HasImpactAdvisory.
	hookMeta := append(argOnlyMeta, encodeProtoBytes(34, encodeProtoBytes(5, []byte("[IMPACT] internal/a.go -> docs: TDD.md")))...)
	if !HasImpactAdvisory(hookMeta) {
		t.Fatal("HasImpactAdvisory missed protobuf field 34.5 [IMPACT]")
	}
	gapPayload := encodeProtoBytes(1, []byte("[IMPACT_GAP] edited a.go with unvisited linked impact: TDD.md"))
	if !HasImpactGap(gapPayload) {
		t.Fatal("HasImpactGap missed protobuf [IMPACT_GAP]")
	}
	if HasImpactGap(encodeProtoBytes(1, []byte("ordinary system message"))) {
		t.Fatal("HasImpactGap false positive on plain system message")
	}
	for _, sample := range []string{
		"docs/api.md:19  route-drift  documented route GET:/v1/accounts has no matching code handler",
		"web/app.js:12  client-route-drift  client route GET:/v1/accounts has no matching code handler",
		`{"rule":"route-drift","where":"openapi.yaml"}`,
		`{"rule": "client-route-drift", "where": "web/app.js"}`,
	} {
		if !HasRouteDriftOutput(encodeProtoBytes(2, []byte(sample))) {
			t.Fatalf("HasRouteDriftOutput missed %q", sample)
		}
	}
	if HasRouteDriftOutput(encodeProtoBytes(2, []byte("check: 0 findings (docs 0, specs 0, requirements 0, traces 0)"))) {
		t.Fatal("HasRouteDriftOutput false positive on clean fyr check output")
	}
	if !isFyrCheckCommand("fyr index && fyr check") || isFyrCheckCommand("echo route-drift") {
		t.Fatal("isFyrCheckCommand classification wrong")
	}
}

func TestReadAgyStepsPayloadAndLegacyFallback(t *testing.T) {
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
	if _, err := db.Exec(`INSERT INTO steps VALUES (1, ?, 3, ?, NULL, ?), (2, ?, 3, NULL, NULL, ?)`,
		AgyTool,
		encodeProtoBytes(34, encodeProtoBytes(5, []byte("[IMPACT] a.go -> b.go"))),
		encodeProtoBytes(2, []byte("docs/api.md:1  route-drift  documented route GET:/v1/x has no matching code handler")),
		AgySystem,
		encodeProtoBytes(1, []byte("[IMPACT_GAP] unvisited TDD.md")),
	); err != nil {
		t.Fatal(err)
	}
	steps, _, err := readAgySteps(db)
	if err != nil || len(steps) != 2 {
		t.Fatalf("readAgySteps(modern) = (%d, %v), want (2, nil)", len(steps), err)
	}
	if !HasImpactAdvisory(steps[0].meta) || !HasRouteDriftOutput(steps[0].payload) || !HasImpactGap(steps[1].payload) {
		t.Fatalf("unexpected decoded step markers: %+v", steps)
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
