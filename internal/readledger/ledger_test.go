package readledger

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCurrentGenerationCtx(t *testing.T) {
	t.Parallel()
	db := openTestLedgerDB(t, filepath.Join(t.TempDir(), "ledger.db"))
	t.Cleanup(func() { _ = db.Close() })

	if _, err := db.Exec(`INSERT INTO session_meta(conversation_id, generation_id, last_transcript_bytes, turn_count, est_tokens) VALUES (?, ?, 0, ?, 0)`, "conv-active", 3, 7); err != nil {
		t.Fatalf("seed conv-active: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO session_meta(conversation_id, generation_id, last_transcript_bytes, turn_count, est_tokens) VALUES (?, ?, 0, ?, 0)`, "conv-zero-turn", 2, 0); err != nil {
		t.Fatalf("seed conv-zero-turn: %v", err)
	}

	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	expiredCtx, expireCancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer expireCancel()

	closedDB := openTestLedgerDB(t, filepath.Join(t.TempDir(), "closed.db"))
	_ = closedDB.Close()

	cases := []struct {
		name     string
		ctx      context.Context
		useDB    string
		convID   string
		wantGen  int
		wantTurn int
		wantErr  error
		anyErr   bool
	}{
		{"existing row", context.Background(), "live", "conv-active", 3, 7, nil, false},
		{"zero turn clamped to 1", context.Background(), "live", "conv-zero-turn", 2, 1, nil, false},
		{"missing row returns defaults", context.Background(), "live", "conv-missing", 0, 1, nil, false},
		{"nil ctx normalized", nil, "live", "conv-active", 3, 7, nil, false},
		{"nil db returns defaults", context.Background(), "nil", "conv-active", 0, 1, nil, false},
		{"pre-canceled ctx fails before db", canceledCtx, "closed", "conv-active", 0, 1, context.Canceled, false},
		{"expired deadline returns deadline exceeded", expiredCtx, "live", "conv-active", 0, 1, context.DeadlineExceeded, false},
		{"closed db returns query error", context.Background(), "closed", "conv-active", 0, 1, nil, true},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			targetDB := db
			switch tc.useDB {
			case "nil":
				targetDB = nil
			case "closed":
				targetDB = closedDB
			}
			gen, turn, err := CurrentGenerationCtx(tc.ctx, targetDB, tc.convID)
			if gen != tc.wantGen || turn != tc.wantTurn {
				t.Errorf("CurrentGenerationCtx(%q) = (%d, %d, %v), want (%d, %d)", tc.convID, gen, turn, err, tc.wantGen, tc.wantTurn)
			}
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Errorf("CurrentGenerationCtx(%q) err = %v, want errors.Is(_, %v)", tc.convID, err, tc.wantErr)
				}
			} else if tc.anyErr {
				if err == nil {
					t.Errorf("CurrentGenerationCtx(%q) err = nil, want non-nil DB error", tc.convID)
				}
			} else if err != nil {
				t.Errorf("CurrentGenerationCtx(%q) unexpected err = %v", tc.convID, err)
			}
		})
	}

	if gen, turn := CurrentGeneration(db, "conv-active"); gen != 3 || turn != 7 {
		t.Errorf("CurrentGeneration(conv-active) = (%d, %d), want (3, 7)", gen, turn)
	}
	if gen, turn := CurrentGeneration(db, "conv-zero-turn"); gen != 2 || turn != 1 {
		t.Errorf("CurrentGeneration(conv-zero-turn) = (%d, %d), want (2, 1)", gen, turn)
	}
	if gen, turn := CurrentGeneration(db, "conv-missing"); gen != 0 || turn != 1 {
		t.Errorf("CurrentGeneration(conv-missing) = (%d, %d), want (0, 1)", gen, turn)
	}
	if gen, turn := CurrentGeneration(nil, "conv-active"); gen != 0 || turn != 1 {
		t.Errorf("CurrentGeneration(nil) = (%d, %d), want (0, 1)", gen, turn)
	}
}

func TestSmallFileUnchangedAdvisoryVsLargeFileHardDeny(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	db := openTestLedgerDB(t, filepath.Join(dir, "ledger.db"))
	t.Cleanup(func() { _ = db.Close() })
	st := testSQLiteStore{db: db}
	h := Hooks{Now: func() time.Time { return time.Unix(1700000100, 0) }}

	// Small file (<= 250 lines and <= 12 KiB): 2nd unchanged read allows with 1-line advisory.
	smallPath := filepath.Join(dir, "small.go")
	if err := os.WriteFile(smallPath, []byte("package small\n\nfunc Hello() int { return 1 }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	d1, err := CheckAndRecordResolvedRead(st, h, dir, "conv-small", CanonicalizePath("", smallPath), 1, 3, 1)
	if err != nil || !d1.Allowed || d1.Reason != "" {
		t.Fatalf("small 1st read = (%+v, %v), want Allowed with empty reason", d1, err)
	}
	d2, err := CheckAndRecordResolvedRead(st, h, dir, "conv-small", CanonicalizePath("", smallPath), 1, 3, 2)
	if err != nil || !d2.Allowed || !strings.Contains(d2.Reason, "[UNCHANGED_NOTE]") || strings.Contains(d2.Reason, "\n") {
		t.Fatalf("small 2nd unchanged read = (%+v, %v), want Allowed with 1-line [UNCHANGED_NOTE] advisory", d2, err)
	}

	// Over 250 lines (even < 12 KiB): 2nd unchanged read hard-denies with [UNCHANGED].
	var overLines strings.Builder
	overLines.WriteString("package big\n")
	for i := 2; i <= 260; i++ {
		fmt.Fprintf(&overLines, "// l%d\n", i)
	}
	bigLinesPath := filepath.Join(dir, "big_lines.go")
	if err := os.WriteFile(bigLinesPath, []byte(overLines.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	if dec, err := CheckAndRecordResolvedRead(st, h, dir, "conv-big-lines", CanonicalizePath("", bigLinesPath), 1, 260, 1); err != nil || !dec.Allowed {
		t.Fatalf("big_lines 1st = (%+v, %v)", dec, err)
	}
	if dec, err := CheckAndRecordResolvedRead(st, h, dir, "conv-big-lines", CanonicalizePath("", bigLinesPath), 1, 260, 2); err != nil || dec.Allowed || !strings.HasPrefix(dec.Reason, "[UNCHANGED]") {
		t.Fatalf("big_lines 2nd = (%+v, %v), want hard deny [UNCHANGED]", dec, err)
	}

	// Over 12 KiB (even <= 250 lines): 2nd unchanged read hard-denies with [UNCHANGED].
	bigBytesPath := filepath.Join(dir, "big_bytes.txt")
	if err := os.WriteFile(bigBytesPath, []byte(strings.Repeat("x", 13000)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if dec, err := CheckAndRecordResolvedRead(st, h, dir, "conv-big-bytes", CanonicalizePath("", bigBytesPath), 1, 1, 1); err != nil || !dec.Allowed {
		t.Fatalf("big_bytes 1st = (%+v, %v)", dec, err)
	}
	if dec, err := CheckAndRecordResolvedRead(st, h, dir, "conv-big-bytes", CanonicalizePath("", bigBytesPath), 1, 1, 2); err != nil || dec.Allowed || !strings.HasPrefix(dec.Reason, "[UNCHANGED]") {
		t.Fatalf("big_bytes 2nd = (%+v, %v), want hard deny [UNCHANGED]", dec, err)
	}

	// Sanitize control/BiDi characters in display path for small-file advisory and fallback notice.
	adv := formatSmallUnchangedAdvisory(dir, filepath.Join(dir, "bad\nline\u202e.go"), 1, 5, 2)
	if strings.ContainsAny(adv, "\n\r\u202e") {
		t.Errorf("formatSmallUnchangedAdvisory leaked control/bidi runes: %q", adv)
	}
}

func TestUpsertCapsulePivotsTxCtx(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	db := openTestLedgerDB(t, filepath.Join(dir, "ledger.db"))
	t.Cleanup(func() { _ = db.Close() })
	st := testSQLiteStore{db: db}
	fixedNow := func() time.Time { return time.Unix(1700000200, 0) }
	pivots := []ResolvedCapsulePivot{
		{Resolved: "/repo/a.go", SumHex: "aaaa1111", Start: 1, End: 25},
		{Resolved: "/repo/b.go", SumHex: "bbbb2222", Start: 10, End: 40},
	}

	countRows := func(convID string) int {
		t.Helper()
		var n int
		if err := db.QueryRow(`SELECT count(*) FROM read_ledger WHERE conversation_id = ?`, convID).Scan(&n); err != nil {
			t.Fatalf("count read_ledger(%s): %v", convID, err)
		}
		return n
	}

	// Must-pass: normal context upserts all resolved pivots (range row + file-level row per pivot).
	if err := UpsertCapsulePivotsTxCtx(context.Background(), st, fixedNow, "conv-normal", 2, pivots); err != nil {
		t.Fatalf("UpsertCapsulePivotsTxCtx(normal): %v", err)
	}
	if got := countRows("conv-normal"); got != 4 {
		t.Fatalf("conv-normal rows = %d, want 4", got)
	}

	// Must-pass: backwards-compatible wrapper UpsertCapsulePivotsTx still seeds rows.
	if err := UpsertCapsulePivotsTx(st, fixedNow, "conv-compat", 3, pivots[:1]); err != nil {
		t.Fatalf("UpsertCapsulePivotsTx(compat): %v", err)
	}
	if got := countRows("conv-compat"); got != 2 {
		t.Fatalf("conv-compat rows = %d, want 2", got)
	}

	// Must-fail: pre-canceled ctx aborts before DB and writes zero rows.
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	closedDB := openTestLedgerDB(t, filepath.Join(dir, "closed.db"))
	_ = closedDB.Close()
	if err := UpsertCapsulePivotsTxCtx(canceledCtx, testSQLiteStore{db: closedDB}, fixedNow, "conv-canceled", 1, pivots); !errors.Is(err, context.Canceled) {
		t.Fatalf("UpsertCapsulePivotsTxCtx(canceled) err = %v, want context.Canceled", err)
	}

	// Must-fail: expired deadline ctx returns DeadlineExceeded and writes zero rows.
	expiredCtx, expireCancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer expireCancel()
	if err := UpsertCapsulePivotsTxCtx(expiredCtx, st, fixedNow, "conv-expired", 1, pivots); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("UpsertCapsulePivotsTxCtx(expired) err = %v, want context.DeadlineExceeded", err)
	}
	if got := countRows("conv-expired"); got != 0 {
		t.Fatalf("conv-expired rows = %d, want 0", got)
	}

	// Must-pass: runImmediateTxCtx invokes WithImmediateTxCtx with caller ctx (not WithImmediateTx).
	type ctxKey struct{}
	taggedCtx := context.WithValue(context.Background(), ctxKey{}, "trace-1")
	spyPass := &ctxSpyLedgerStore{testSQLiteStore: st}
	if err := UpsertCapsulePivotsTxCtx(taggedCtx, spyPass, fixedNow, "conv-spy-pass", 4, pivots[:1]); err != nil {
		t.Fatalf("UpsertCapsulePivotsTxCtx(spyPass): %v", err)
	}
	if spyPass.withTxCtxCalls != 1 || spyPass.withTxCalls != 0 || spyPass.gotCtx != taggedCtx {
		t.Fatalf("spyPass calls=(ctx:%d, plain:%d) gotCtx=%v, want (1, 0, taggedCtx)", spyPass.withTxCtxCalls, spyPass.withTxCalls, spyPass.gotCtx)
	}
	if got := countRows("conv-spy-pass"); got != 2 {
		t.Fatalf("conv-spy-pass rows = %d, want 2", got)
	}

	// Must-fail: mid-tx cancellation after BEGIN IMMEDIATE rolls back in-tx writes and persists zero rows.
	midCtx, midCancel := context.WithCancel(context.Background())
	spyCancel := &ctxSpyLedgerStore{
		testSQLiteStore: st,
		onBegin: func() {
			if _, err := db.Exec(`INSERT INTO read_ledger(conversation_id, generation_id, resolved_path, start_line, end_line, sha256, turn_num, hit_count, updated_at) VALUES (?, 0, '/repo/pre.go', 1, 10, 'deadbeef', 1, 1, 1700000200)`, "conv-mid-cancel"); err != nil {
				t.Errorf("seed in-tx sentinel row: %v", err)
			}
			midCancel()
		},
	}
	if err := UpsertCapsulePivotsTxCtx(midCtx, spyCancel, fixedNow, "conv-mid-cancel", 5, pivots); !errors.Is(err, context.Canceled) {
		t.Fatalf("UpsertCapsulePivotsTxCtx(mid-tx cancel) err = %v, want context.Canceled", err)
	}
	if spyCancel.withTxCtxCalls != 1 || spyCancel.withTxCalls != 0 || spyCancel.gotCtx != midCtx {
		t.Fatalf("spyCancel calls=(ctx:%d, plain:%d) gotCtx=%v, want (1, 0, midCtx)", spyCancel.withTxCtxCalls, spyCancel.withTxCalls, spyCancel.gotCtx)
	}
	if got := countRows("conv-mid-cancel"); got != 0 {
		t.Fatalf("conv-mid-cancel rows = %d after rollback, want 0", got)
	}

	// Must-fail: direct upsertStampCtx honors canceled ctx without persisting rows.
	if err := upsertStampCtx(canceledCtx, db, "conv-stamp-canceled", 0, "/repo/c.go", 1, 10, "cccc3333", 1, 1700000200); !errors.Is(err, context.Canceled) {
		t.Fatalf("upsertStampCtx(canceled) err = %v, want context.Canceled", err)
	}
	if got := countRows("conv-stamp-canceled"); got != 0 {
		t.Fatalf("conv-stamp-canceled rows = %d, want 0", got)
	}
}

type ctxSpyLedgerStore struct {
	testSQLiteStore
	withTxCtxCalls int
	withTxCalls    int
	gotCtx         context.Context
	onBegin        func()
}

func (s *ctxSpyLedgerStore) WithImmediateTx(fn func() error) error {
	s.withTxCalls++
	return s.testSQLiteStore.WithImmediateTx(fn)
}

func (s *ctxSpyLedgerStore) WithImmediateTxCtx(ctx context.Context, fn func() error) error {
	s.withTxCtxCalls++
	s.gotCtx = ctx
	return s.testSQLiteStore.WithImmediateTxCtx(ctx, func() error {
		if s.onBegin != nil {
			s.onBegin()
		}
		return fn()
	})
}

func TestUpsertStampCtxPropagatesDeleteError(t *testing.T) {
	t.Parallel()
	db := openTestLedgerDB(t, filepath.Join(t.TempDir(), "ledger.db"))
	t.Cleanup(func() { _ = db.Close() })

	if err := upsertStampCtx(context.Background(), db, "conv-del", 0, "/repo/a.go", 1, 20, "aaaa1111", 1, 1700000300); err != nil {
		t.Fatalf("seed initial stamp: %v", err)
	}
	if _, err := db.Exec(`CREATE TRIGGER block_read_ledger_delete BEFORE DELETE ON read_ledger BEGIN SELECT RAISE(ABORT, 'blocked coalescing delete'); END;`); err != nil {
		t.Fatalf("create BEFORE DELETE trigger: %v", err)
	}

	// Must-fail: overlapping range triggers coalescing DELETE; non-context SQL error must propagate.
	err := upsertStampCtx(context.Background(), db, "conv-del", 0, "/repo/a.go", 15, 35, "aaaa1111", 2, 1700000301)
	if err == nil || !strings.Contains(err.Error(), "blocked coalescing delete") {
		t.Fatalf("upsertStampCtx with BEFORE DELETE ABORT trigger err = %v, want error containing 'blocked coalescing delete'", err)
	}
	var rangeCount int
	if err := db.QueryRow(`SELECT count(*) FROM read_ledger WHERE conversation_id = 'conv-del' AND start_line > 0`).Scan(&rangeCount); err != nil {
		t.Fatalf("count range rows after failed delete: %v", err)
	}
	if rangeCount != 1 {
		t.Fatalf("range rows after failed coalescing delete = %d, want 1", rangeCount)
	}

	// Must-pass: once trigger is removed, coalescing DELETE + INSERT succeeds cleanly.
	if _, err := db.Exec(`DROP TRIGGER block_read_ledger_delete`); err != nil {
		t.Fatalf("drop trigger: %v", err)
	}
	if err := upsertStampCtx(context.Background(), db, "conv-del", 0, "/repo/a.go", 15, 35, "aaaa1111", 2, 1700000302); err != nil {
		t.Fatalf("upsertStampCtx after dropping trigger: %v", err)
	}
	var gotStart, gotEnd int
	if err := db.QueryRow(`SELECT start_line, end_line FROM read_ledger WHERE conversation_id = 'conv-del' AND start_line > 0`).Scan(&gotStart, &gotEnd); err != nil {
		t.Fatalf("query coalesced row: %v", err)
	}
	if gotStart != 1 || gotEnd != 35 {
		t.Fatalf("coalesced range = [%d,%d], want [1,35]", gotStart, gotEnd)
	}
}

func TestCoalesceStampRangeCtxPropagatesSelectError(t *testing.T) {
	t.Parallel()
	db := openTestLedgerDB(t, filepath.Join(t.TempDir(), "ledger-select-err.db"))
	t.Cleanup(func() { _ = db.Close() })

	if _, err := db.Exec(`DROP TABLE read_ledger`); err != nil {
		t.Fatalf("drop read_ledger: %v", err)
	}
	// Must-fail: non-context SQL error from coalescing SELECT must propagate instead of returning nil.
	_, _, err := coalesceStampRangeCtx(context.Background(), db, "conv-sel", 0, "/repo/a.go", 1, 20, "aaaa1111")
	if err == nil || !strings.Contains(err.Error(), "no such table") {
		t.Fatalf("coalesceStampRangeCtx on missing table err = %v, want 'no such table'", err)
	}
}
