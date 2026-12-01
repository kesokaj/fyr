package readledger

import (
	"context"
	"errors"
	"path/filepath"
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
