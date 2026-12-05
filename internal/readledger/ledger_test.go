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
