package search

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/kesokaj/fyr/internal/trail"
)

func TestStampPlannedCompact(t *testing.T) {
	t.Parallel()
	root := newRepo(t)

	// Missing session_meta row inserts generation_id=0 and planned_compact_gen=0.
	gen, err := StampPlannedCompact(root, "conv-a", 1764430001)
	if err != nil {
		t.Fatalf("StampPlannedCompact(insert): %v", err)
	}
	if gen != 0 {
		t.Fatalf("StampPlannedCompact(insert) gen = %d, want 0", gen)
	}
	db := openDB(t, root)
	var gotGen, plannedGen int
	var plannedAt int64
	if err := db.QueryRow(`SELECT generation_id, planned_compact_gen, planned_compact_at FROM session_meta WHERE conversation_id = 'conv-a'`).Scan(&gotGen, &plannedGen, &plannedAt); err != nil {
		t.Fatalf("query conv-a: %v", err)
	}
	if gotGen != 0 || plannedGen != 0 || plannedAt != 1764430001 {
		t.Fatalf("conv-a = (gen=%d, planned=%d, at=%d), want (0, 0, 1764430001)", gotGen, plannedGen, plannedAt)
	}

	// Existing row preserves generation_id and updates planned_compact_gen = generation_id.
	if _, err := db.Exec(`UPDATE session_meta SET generation_id = 3, turn_count = 7, last_model = 'gemini-test' WHERE conversation_id = 'conv-a'`); err != nil {
		t.Fatal(err)
	}
	gen, err = StampPlannedCompact(root, "conv-a", 1764430123)
	if err != nil || gen != 3 {
		t.Fatalf("StampPlannedCompact(update) = (%d, %v), want (3, nil)", gen, err)
	}
	var turnCount int
	var model string
	if err := db.QueryRow(`SELECT generation_id, turn_count, last_model, planned_compact_gen, planned_compact_at FROM session_meta WHERE conversation_id = 'conv-a'`).Scan(&gotGen, &turnCount, &model, &plannedGen, &plannedAt); err != nil {
		t.Fatal(err)
	}
	if gotGen != 3 || turnCount != 7 || model != "gemini-test" || plannedGen != 3 || plannedAt != 1764430123 {
		t.Fatalf("updated conv-a = (%d, %d, %q, %d, %d)", gotGen, turnCount, model, plannedGen, plannedAt)
	}

	// Blank convID normalizes to "default".
	if gen, err := StampPlannedCompact(root, "  ", 1764430200); err != nil || gen != 0 {
		t.Fatalf("StampPlannedCompact(blank) = (%d, %v), want (0, nil)", gen, err)
	}
	if n := count(t, db, `SELECT count(*) FROM session_meta WHERE conversation_id = 'default' AND planned_compact_gen = 0`); n != 1 {
		t.Fatalf("default row count = %d, want 1", n)
	}

	// Must-fail: outside git checkout and symlinked scratch.
	if _, err := StampPlannedCompact(t.TempDir(), "c1", 100); err == nil {
		t.Fatal("StampPlannedCompact outside git checkout succeeded")
	}
	symRepo := newRepo(t)
	_ = os.MkdirAll(filepath.Join(symRepo, ".agents"), 0o755)
	if err := os.Symlink(t.TempDir(), filepath.Join(symRepo, ".agents", "scratch")); err == nil {
		if _, err := StampPlannedCompact(symRepo, "c1", 100); !errors.Is(err, trail.ErrStampSymlink) {
			t.Fatalf("StampPlannedCompact(symlink scratch) = %v, want ErrStampSymlink", err)
		}
	}
}

func TestHotReadLedgerFilesAndLatestConversationID(t *testing.T) {
	t.Parallel()
	root := newRepo(t)

	// Missing DB returns empty slice and empty string without creating search.db.
	hot, err := HotReadLedgerFiles(root, "conv-1", 5)
	if err != nil || len(hot) != 0 {
		t.Fatalf("HotReadLedgerFiles(missing DB) = (%v, %v), want ([], nil)", hot, err)
	}
	if got := LatestConversationID(root); got != "" {
		t.Fatalf("LatestConversationID(missing DB) = %q, want empty", got)
	}
	if _, err := os.Lstat(projectDB(root)); !os.IsNotExist(err) {
		t.Fatalf("read-only compact_state helpers created search.db: %v", err)
	}

	st, err := openStore(projectDB(root), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	defer st.close()

	// Empty DB returns empty LatestConversationID and empty HotReadLedgerFiles.
	if got := LatestConversationID(root); got != "" {
		t.Fatalf("LatestConversationID(empty DB) = %q, want empty", got)
	}

	// Seed session_meta + read_ledger across generations, sentinels, and hit counts.
	// Insert conv-1 first (rowid=1) and conv-old second (rowid=2) to ensure timestamp ordering beats rowid.
	for _, q := range []string{
		`INSERT INTO session_meta(conversation_id, generation_id, last_transcript_bytes, turn_count, est_tokens) VALUES ('conv-1', 2, 200, 3, 50)`,
		`INSERT INTO session_meta(conversation_id, generation_id, last_transcript_bytes, turn_count, est_tokens) VALUES ('conv-old', 0, 100, 1, 25)`,
		`INSERT INTO read_ledger(conversation_id, generation_id, resolved_path, start_line, end_line, sha256, turn_num, hit_count, updated_at) VALUES ('conv-1', 2, '/r/sentinel.go', -5, -5, '', 1, 99, 700)`,
		`INSERT INTO read_ledger(conversation_id, generation_id, resolved_path, start_line, end_line, sha256, turn_num, hit_count, updated_at) VALUES ('conv-1', 1, '/r/prevgen.go', 1, 20, 's0', 1, 50, 700)`,
		`INSERT INTO read_ledger(conversation_id, generation_id, resolved_path, start_line, end_line, sha256, turn_num, hit_count, updated_at) VALUES ('conv-old', 0, '/r/otherconv.go', 1, 20, 's1', 1, 50, 50)`,
		`INSERT INTO read_ledger(conversation_id, generation_id, resolved_path, start_line, end_line, sha256, turn_num, hit_count, updated_at) VALUES ('conv-1', 2, '/r/top.go', 0, 0, 's2', 1, 1, 100)`,
		`INSERT INTO read_ledger(conversation_id, generation_id, resolved_path, start_line, end_line, sha256, turn_num, hit_count, updated_at) VALUES ('conv-1', 2, '/r/top.go', 1, 40, 's2', 2, 5, 200)`,
		`INSERT INTO read_ledger(conversation_id, generation_id, resolved_path, start_line, end_line, sha256, turn_num, hit_count, updated_at) VALUES ('conv-1', 2, '/r/second.go', 1, 30, 's3', 2, 3, 400)`,
		`INSERT INTO read_ledger(conversation_id, generation_id, resolved_path, start_line, end_line, sha256, turn_num, hit_count, updated_at) VALUES ('conv-1', 2, '/r/tie_new.go', 1, 10, 's4', 2, 3, 500)`,
		`INSERT INTO read_ledger(conversation_id, generation_id, resolved_path, start_line, end_line, sha256, turn_num, hit_count, updated_at) VALUES ('conv-1', 2, '/r/low.go', 1, 10, 's5', 2, 1, 600)`,
	} {
		if _, err := st.db.Exec(q); err != nil {
			t.Fatalf("seed (%s): %v", q, err)
		}
	}

	hot, err = HotReadLedgerFiles(root, "conv-1", 3)
	if err != nil {
		t.Fatalf("HotReadLedgerFiles: %v", err)
	}
	wantHot := []string{"/r/top.go", "/r/tie_new.go", "/r/second.go"}
	if len(hot) != len(wantHot) {
		t.Fatalf("HotReadLedgerFiles = %v, want %v", hot, wantHot)
	}
	for i := range wantHot {
		if hot[i] != wantHot[i] {
			t.Fatalf("HotReadLedgerFiles[%d] = %q, want %q (all: %v)", i, hot[i], wantHot[i], hot)
		}
	}
	if zeroHot, err := HotReadLedgerFiles(root, "conv-1", 0); err != nil || len(zeroHot) != 0 {
		t.Fatalf("HotReadLedgerFiles(limit=0) = (%v, %v), want empty", zeroHot, err)
	}
	if got := LatestConversationID(root); got != "conv-1" {
		t.Fatalf("LatestConversationID(session_meta+read_ledger) = %q, want conv-1", got)
	}

	// If conv-old gets newer vet_history activity, LatestConversationID prefers conv-old.
	if _, err := st.db.Exec(`INSERT INTO vet_history(conversation_id, turn_num, intent, gate, score, raw_prompt, improved_prompt, present_anchors, missing_anchors, suggested_skills, pivot_files, created_at) VALUES ('conv-old', 1, 'TASK', 'PASS_THROUGH', 90, 'p', '', '', '', '', '', 2000)`); err != nil {
		t.Fatal(err)
	}
	if got := LatestConversationID(root); got != "conv-old" {
		t.Fatalf("LatestConversationID(newer vet_history) = %q, want conv-old", got)
	}

	// Higher planned_compact_at on conv-1 beats conv-old's vet_history.
	if _, err := st.db.Exec(`UPDATE session_meta SET planned_compact_at = 3000 WHERE conversation_id = 'conv-1'`); err != nil {
		t.Fatal(err)
	}
	if got := LatestConversationID(root); got != "conv-1" {
		t.Fatalf("LatestConversationID(newer planned_compact_at) = %q, want conv-1", got)
	}

	// Fallback when session_meta is empty -> read_ledger (conv-1 has updated_at=700 > 50) -> vet_history (conv-old).
	if _, err := st.db.Exec(`DELETE FROM session_meta`); err != nil {
		t.Fatal(err)
	}
	if got := LatestConversationID(root); got != "conv-1" {
		t.Fatalf("LatestConversationID(read_ledger fallback) = %q, want conv-1", got)
	}
	if _, err := st.db.Exec(`DELETE FROM read_ledger`); err != nil {
		t.Fatal(err)
	}
	if got := LatestConversationID(root); got != "conv-old" {
		t.Fatalf("LatestConversationID(vet_history fallback) = %q, want conv-old", got)
	}
}
