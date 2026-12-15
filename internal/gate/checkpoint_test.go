package gate

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/kesokaj/fyr/internal/brain"
	"github.com/kesokaj/fyr/internal/gc"
	"github.com/kesokaj/fyr/internal/search"
	"github.com/kesokaj/fyr/internal/sqliteutil"
	"github.com/kesokaj/fyr/internal/trail"
)

func seedCheckpointSearchDB(t *testing.T, repo, convID string, genID int, paths []string) {
	t.Helper()
	if _, err := search.StampPlannedCompact(repo, convID, 1764430000); err != nil {
		t.Fatalf("StampPlannedCompact init: %v", err)
	}
	dbPath := filepath.Join(repo, ".agents", "scratch", "search.db")
	db, err := sql.Open("sqlite", sqliteutil.DSN(dbPath))
	if err != nil {
		t.Fatalf("open search.db: %v", err)
	}
	defer db.Close()

	if _, err := db.Exec(`UPDATE session_meta SET generation_id = ?, planned_compact_gen = -1, planned_compact_at = 0 WHERE conversation_id = ?`, genID, convID); err != nil {
		t.Fatalf("update session_meta: %v", err)
	}
	// Seed sentinel, prior generation, and ranked current-generation entries.
	if _, err := db.Exec(`INSERT INTO read_ledger(conversation_id, generation_id, resolved_path, start_line, end_line, sha256, turn_num, hit_count, updated_at) VALUES (?, ?, ?, -5, -5, '', 1, 999, 9999)`, convID, genID, filepath.Join(repo, "sentinel.go")); err != nil {
		t.Fatalf("insert sentinel: %v", err)
	}
	if genID > 0 {
		if _, err := db.Exec(`INSERT INTO read_ledger(conversation_id, generation_id, resolved_path, start_line, end_line, sha256, turn_num, hit_count, updated_at) VALUES (?, ?, ?, 1, 10, 'old', 1, 500, 9999)`, convID, genID-1, filepath.Join(repo, "oldgen.go")); err != nil {
			t.Fatalf("insert prev gen: %v", err)
		}
	}
	for i, p := range paths {
		hits := len(paths) + 10 - i
		if _, err := db.Exec(
			`INSERT INTO read_ledger(conversation_id, generation_id, resolved_path, start_line, end_line, sha256, turn_num, hit_count, updated_at) VALUES (?, ?, ?, 1, 20, ?, 1, ?, ?)`,
			convID, genID, p, fmt.Sprintf("sha-%d", i), hits, int64(1000+i),
		); err != nil {
			t.Fatalf("insert hot file %s: %v", p, err)
		}
	}
}

func TestSaveCheckpointAutoHarvestAndStamp(t *testing.T) {
	t.Parallel()
	repo := initTestGoRepo(t)
	writeFile(t, filepath.Join(repo, ".gitignore"), ".agents/scratch/*\nignored.txt\n")
	runGit(t, repo, "add", ".gitignore")
	runGit(t, repo, "commit", "-m", "add gitignore")
	baseHead := runGit(t, repo, "rev-parse", "--short=8", "HEAD")

	runGit(t, repo, "checkout", "-b", "feat/precompact")
	writeFile(t, filepath.Join(repo, "branch_only.go"), "package main\n\nfunc BranchHelper() {}\n")
	runGit(t, repo, "add", "branch_only.go")
	runGit(t, repo, "commit", "-m", "branch commit")
	headShort := runGit(t, repo, "rev-parse", "--short=8", "HEAD")

	home := t.TempDir()
	bo := brain.Options{Home: home, Dir: repo, Now: fixedNow}
	olderPlan, err := brain.Add(bo, brain.AddInput{
		Kind:  "plan",
		Title: "Older Plan",
		Body:  strings.NewReader("### Phase 1 — Old\n- [ ] Old box\n"),
	})
	if err != nil {
		t.Fatal(err)
	}
	laterNow := func() time.Time { return fixedNow().Add(time.Hour) }
	newestPlan, err := brain.Add(brain.Options{Home: home, Dir: repo, Now: laterNow}, brain.AddInput{
		Kind:  "plan",
		Title: "Controlled Pre-Compaction",
		Body: strings.NewReader(
			"### Phase 1 — Done (after: none)\n- [x] Finished task\n\n" +
				"### Phase 2B — Gate Engine & CLI (after: Phase 1)\n- [ ] Wire checkpoint save verb\n- [ ] Second box\n",
		),
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := Verify(context.Background(), VerifyOptions{Dir: repo, Now: fixedNow}); err != nil {
		t.Fatalf("Verify: %v", err)
	}

	// Dirty tracked + untracked non-ignored + ignored file.
	writeFile(t, filepath.Join(repo, "main.go"), "package main\n\nfunc Add(a, b int) int { return a + b }\n\nfunc main() {}\n// edited\n")
	writeFile(t, filepath.Join(repo, "notes_untracked.txt"), "draft\n")
	writeFile(t, filepath.Join(repo, "ignored.txt"), "ignore-me\n")

	// Seed 10 hot read_ledger files for conv-auto (plus sentinel and oldgen).
	hotPaths := make([]string, 10)
	for i := range hotPaths {
		hotPaths[i] = filepath.Join(repo, fmt.Sprintf("hot_%02d.go", i))
	}
	seedCheckpointSearchDB(t, repo, "conv-auto", 2, hotPaths)

	saveNow := time.Date(2026, 11, 29, 17, 15, 0, 0, time.UTC)
	res, err := SaveCheckpoint(CheckpointSaveOptions{
		Dir:       repo,
		Home:      home,
		Next:      "Run checkpoint tests",
		Decisions: []string{"Keep cmd/fyr at 35 files"},
		DeadEnds:  []string{"Avoid direct sqlite import in gate"},
		Now:       func() time.Time { return saveNow },
	})
	if err != nil {
		t.Fatalf("SaveCheckpoint: %v", err)
	}
	if !res.OK || res.ConversationID != "conv-auto" || res.GenerationID != 2 {
		t.Fatalf("unexpected result metadata: %+v", res)
	}
	if res.Branch != "feat/precompact" || res.Head != headShort || res.PlanID != newestPlan {
		t.Fatalf("harvested git/plan mismatch: got=%+v want head=%s plan=%s", res, headShort, newestPlan)
	}
	if !strings.Contains(res.ActivePhase, "Phase 2B") || res.NextBox != "Wire checkpoint save verb" {
		t.Fatalf("unexpected phase/box: phase=%q box=%q", res.ActivePhase, res.NextBox)
	}
	if !strings.Contains(strings.ToLower(res.VerifyStatus), "stale") {
		t.Fatalf("expected stale verify status after main.go edit, got %q", res.VerifyStatus)
	}
	if !strings.HasPrefix(res.CompactCommand, "/compact ") || !strings.Contains(res.CompactCommand, "Run checkpoint tests") {
		t.Fatalf("unexpected CompactCommand: %q", res.CompactCommand)
	}

	raw, ok, err := trail.ReadCompactLedger(repo, "conv-auto")
	if err != nil || !ok {
		t.Fatalf("ReadCompactLedger: ok=%v err=%v", ok, err)
	}
	fi, err := os.Lstat(res.LedgerPath)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("ledger file perm=%v err=%v; want 0600", fi, err)
	}
	text := string(raw)
	for _, want := range []string{
		"Conversation: conv-auto",
		"Branch: feat/precompact",
		"Head: " + headShort,
		"Plan: " + newestPlan,
		"Phase 2B",
		"Next Box: Wire checkpoint save verb",
		"Run checkpoint tests",
		"Keep cmd/fyr at 35 files",
		"Avoid direct sqlite import in gate",
		"main.go",
		"notes_untracked.txt",
		"hot_00.go",
		"hot_07.go",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("ledger missing %q:\n%s", want, text)
		}
	}
	for _, forbid := range []string{"ignored.txt", "sentinel.go", "oldgen.go", "hot_08.go", "hot_09.go", olderPlan} {
		if strings.Contains(text, forbid) {
			t.Errorf("ledger unexpectedly included %q:\n%s", forbid, text)
		}
	}

	// Verify StampPlannedCompact updated search.db.
	db, err := sql.Open("sqlite", sqliteutil.DSN(filepath.Join(repo, ".agents", "scratch", "search.db")))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var plannedGen int
	var plannedAt int64
	if err := db.QueryRow(`SELECT planned_compact_gen, planned_compact_at FROM session_meta WHERE conversation_id = 'conv-auto'`).Scan(&plannedGen, &plannedAt); err != nil {
		t.Fatal(err)
	}
	if plannedGen != 2 || plannedAt != saveNow.Unix() {
		t.Fatalf("session_meta planned=(%d, %d), want (2, %d)", plannedGen, plannedAt, saveNow.Unix())
	}

	// Explicit --plan and --base harvest committed branch changes and default fallback convID when search.db absent.
	resBase, err := SaveCheckpoint(CheckpointSaveOptions{
		Dir:    repo,
		Home:   home,
		ConvID: "explicit-conv",
		PlanID: olderPlan,
		Base:   baseHead,
		Next:   "Check older plan",
		Now:    func() time.Time { return saveNow },
	})
	if err != nil {
		t.Fatalf("SaveCheckpoint(explicit base/plan): %v", err)
	}
	if resBase.PlanID != olderPlan || !strings.Contains(resBase.Content, "branch_only.go") {
		t.Fatalf("explicit base/plan expected %s and branch_only.go, got:\n%s", olderPlan, resBase.Content)
	}
}

func TestSaveCheckpointDefaultConvIDFreshVerifyAndFileCap(t *testing.T) {
	t.Parallel()
	repo := initTestGoRepo(t)
	writeFile(t, filepath.Join(repo, ".gitignore"), ".agents/scratch/*\n")
	runGit(t, repo, "add", ".gitignore")
	runGit(t, repo, "commit", "-m", "gitignore")
	if _, err := Verify(context.Background(), VerifyOptions{Dir: repo, Now: fixedNow}); err != nil {
		t.Fatalf("Verify: %v", err)
	}
	// Create 25 untracked non-Go files so verify.stamp stays fresh and ModifiedFiles caps at 20.
	for i := range 25 {
		writeFile(t, filepath.Join(repo, fmt.Sprintf("note_%02d.txt", i)), "x\n")
	}
	res, err := SaveCheckpoint(CheckpointSaveOptions{
		Dir:  repo,
		Next: "Continue",
		Now:  fixedNow,
	})
	if err != nil {
		t.Fatalf("SaveCheckpoint: %v", err)
	}
	if res.ConversationID != "default" {
		t.Fatalf("ConversationID = %q, want default", res.ConversationID)
	}
	if !strings.Contains(strings.ToLower(res.VerifyStatus), "fresh") && !strings.Contains(strings.ToLower(res.VerifyStatus), "pass") {
		t.Fatalf("expected fresh/pass VerifyStatus, got %q", res.VerifyStatus)
	}
	if strings.Contains(res.Content, "note_20.txt") {
		t.Fatalf("expected <= 20 modified/untracked files, found note_20.txt in:\n%s", res.Content)
	}
}

func TestSaveCheckpointRedactionAndTruncation(t *testing.T) {
	t.Parallel()
	repo := initTestGoRepo(t)
	writeFile(t, filepath.Join(repo, ".gitignore"), ".agents/scratch/*\n")
	runGit(t, repo, "add", ".gitignore")
	runGit(t, repo, "commit", "-m", "add gitignore")
	home := t.TempDir()
	bo := brain.Options{Home: home, Dir: repo, Now: fixedNow}

	secPlan := "ghp" + "_" + strings.Repeat("b", 36)
	secNext := "sk" + "-" + strings.Repeat("a", 36)
	secDec := "Bear" + "er " + "tok_" + strings.Repeat("c", 20)
	secDead := "pass" + "word=" + "hunter2secret"

	if _, err := brain.Add(bo, brain.AddInput{
		Kind:  "plan",
		Title: "Plan " + secPlan,
		Body:  strings.NewReader("### Phase 1: Auth " + secPlan + "\n- [ ] Rotate " + secPlan + "\n"),
	}); err != nil {
		t.Fatal(err)
	}

	var decisions, deadEnds []string
	for i := range 12 {
		decisions = append(decisions, fmt.Sprintf("DEC_%02d_%s", i, strings.Repeat("d", 140)))
		deadEnds = append(deadEnds, fmt.Sprintf("DEAD_%02d_%s", i, strings.Repeat("e", 140)))
	}
	decisions[0] = "Use env " + secDec
	deadEnds[0] = "Tried " + secDead

	res, err := SaveCheckpoint(CheckpointSaveOptions{
		Dir:       repo,
		Home:      home,
		ConvID:    "conv-redact",
		Next:      "Fix token " + secNext + " and finish " + strings.Repeat("n", 300),
		Decisions: decisions,
		DeadEnds:  deadEnds,
		Now:       fixedNow,
	})
	if err != nil {
		t.Fatalf("SaveCheckpoint: %v", err)
	}
	if len(res.Content) > trail.CompactLedgerMaxBytes {
		t.Fatalf("ledger length %d > %d", len(res.Content), trail.CompactLedgerMaxBytes)
	}
	if !utf8.ValidString(res.Content) {
		t.Fatal("ledger content invalid UTF-8")
	}
	for _, secret := range []string{secPlan, secNext, secDec, secDead} {
		if strings.Contains(res.Content, secret) {
			t.Errorf("ledger leaked unredacted secret %q:\n%s", secret, res.Content)
		}
		if strings.Contains(res.CompactCommand, secret) {
			t.Errorf("CompactCommand leaked unredacted secret %q: %q", secret, res.CompactCommand)
		}
	}
	if !strings.Contains(res.Content, "[redacted by fyr]") {
		t.Errorf("expected redaction marker in ledger:\n%s", res.Content)
	}
}

func TestShowAndClearCheckpointAndRefusals(t *testing.T) {
	t.Parallel()
	repo := initTestGoRepo(t)
	writeFile(t, filepath.Join(repo, ".gitignore"), ".agents/scratch/*\n")
	runGit(t, repo, "add", ".gitignore")
	runGit(t, repo, "commit", "-m", "add gitignore")

	// Missing ledger returns Found=false without error.
	missing, err := ShowCheckpoint(repo, "conv-x")
	if err != nil || missing.Found {
		t.Fatalf("ShowCheckpoint(missing) = (%+v, %v), want Found=false, nil", missing, err)
	}
	if _, err := SaveCheckpoint(CheckpointSaveOptions{Dir: repo, ConvID: "conv-x", Next: "Step 1", Now: fixedNow}); err != nil {
		t.Fatal(err)
	}
	shown, err := ShowCheckpoint(repo, "conv-x")
	if err != nil || !shown.Found || !strings.Contains(shown.Content, "Step 1") {
		t.Fatalf("ShowCheckpoint(existing) = (%+v, %v)", shown, err)
	}
	cleared, err := ClearCheckpoint(repo, "conv-x")
	if err != nil || !cleared.Found {
		t.Fatalf("ClearCheckpoint(existing) = (%+v, %v), want Found=true, nil", cleared, err)
	}
	after, err := ShowCheckpoint(repo, "conv-x")
	if err != nil || after.Found {
		t.Fatalf("ShowCheckpoint(after clear) = (%+v, %v), want Found=false", after, err)
	}
	again, err := ClearCheckpoint(repo, "conv-x")
	if err != nil || again.Found {
		t.Fatalf("ClearCheckpoint(idempotent) = (%+v, %v), want Found=false, nil", again, err)
	}

	// Must-fail refusals: non-git, missing plan, bad base, traversal convID.
	if _, err := SaveCheckpoint(CheckpointSaveOptions{Dir: t.TempDir(), Next: "x"}); !errors.Is(err, ErrRefused) {
		t.Fatalf("SaveCheckpoint(non-git) err = %v, want ErrRefused", err)
	}
	if _, err := SaveCheckpoint(CheckpointSaveOptions{Dir: repo, PlanID: "PLAN-missing"}); !errors.Is(err, ErrRefused) {
		t.Fatalf("SaveCheckpoint(missing plan) err = %v, want ErrRefused", err)
	}
	for _, badBase := range []string{"-evil", "refs/heads/no-such-branch"} {
		if _, err := SaveCheckpoint(CheckpointSaveOptions{Dir: repo, Base: badBase}); !errors.Is(err, ErrRefused) {
			t.Fatalf("SaveCheckpoint(base=%q) err = %v, want ErrRefused", badBase, err)
		}
	}
	for _, badConv := range []string{"../../etc/passwd", "a/b", `a\b`} {
		if _, err := SaveCheckpoint(CheckpointSaveOptions{Dir: repo, ConvID: badConv}); !errors.Is(err, ErrRefused) {
			t.Fatalf("SaveCheckpoint(conv=%q) err = %v, want ErrRefused", badConv, err)
		}
		if _, err := ShowCheckpoint(repo, badConv); !errors.Is(err, ErrRefused) {
			t.Fatalf("ShowCheckpoint(conv=%q) err = %v, want ErrRefused", badConv, err)
		}
		if _, err := ClearCheckpoint(repo, badConv); !errors.Is(err, ErrRefused) {
			t.Fatalf("ClearCheckpoint(conv=%q) err = %v, want ErrRefused", badConv, err)
		}
	}

	// Symlink refusals: symlinked ledger target and symlinked .agents/scratch.
	outside := filepath.Join(t.TempDir(), "outside.md")
	writeFile(t, outside, "untouched")
	scratch := filepath.Join(repo, ".agents", "scratch")
	if err := os.MkdirAll(scratch, 0o755); err != nil {
		t.Fatal(err)
	}
	symLedger := trail.CompactLedgerPath(repo, "sym-conv")
	if err := os.Symlink(outside, symLedger); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	for _, fn := range []func() error{
		func() error {
			_, err := SaveCheckpoint(CheckpointSaveOptions{Dir: repo, ConvID: "sym-conv", Next: "x"})
			return err
		},
		func() error { _, err := ShowCheckpoint(repo, "sym-conv"); return err },
		func() error { _, err := ClearCheckpoint(repo, "sym-conv"); return err },
	} {
		err := fn()
		if !errors.Is(err, ErrRefused) || !errors.Is(err, trail.ErrStampSymlink) {
			t.Fatalf("symlink ledger target err = %v, want ErrRefused+ErrStampSymlink", err)
		}
	}
	if b, _ := os.ReadFile(outside); string(b) != "untouched" {
		t.Fatalf("outside target modified via symlink: %q", string(b))
	}

	// Symlinked .agents/scratch refuses cleanly.
	symRepo := initTestGoRepo(t)
	_ = os.MkdirAll(filepath.Join(symRepo, ".agents"), 0o755)
	if err := os.Symlink(t.TempDir(), filepath.Join(symRepo, ".agents", "scratch")); err != nil {
		t.Fatal(err)
	}
	if _, err := SaveCheckpoint(CheckpointSaveOptions{Dir: symRepo, ConvID: "c1"}); !errors.Is(err, ErrRefused) || !errors.Is(err, trail.ErrStampSymlink) {
		t.Fatalf("SaveCheckpoint(symlink scratch) = %v, want ErrRefused+ErrStampSymlink", err)
	}
	if _, err := ShowCheckpoint(symRepo, "c1"); !errors.Is(err, ErrRefused) || !errors.Is(err, trail.ErrStampSymlink) {
		t.Fatalf("ShowCheckpoint(symlink scratch) = %v, want ErrRefused+ErrStampSymlink", err)
	}
	if _, err := ClearCheckpoint(symRepo, "c1"); !errors.Is(err, ErrRefused) || !errors.Is(err, trail.ErrStampSymlink) {
		t.Fatalf("ClearCheckpoint(symlink scratch) = %v, want ErrRefused+ErrStampSymlink", err)
	}
}

func TestCheckpointBrainDBAuthoritativeOverTrail(t *testing.T) {
	t.Parallel()
	repo := initTestGoRepo(t)
	writeFile(t, filepath.Join(repo, ".gitignore"), ".agents/scratch/*\n")
	writeFile(t, filepath.Join(repo, ".agents", "trail.jsonl"),
		`{"date":"2026-11-29","id":"PLAN-stale-trail","kind":"plan","status":"open","title":"Stale Trail","updated":"2026-11-29T10:00:00Z","body":"### Phase 1\n- [ ] Stale box\n"}`+"\n")
	runGit(t, repo, "add", ".gitignore", ".agents/trail.jsonl")
	runGit(t, repo, "commit", "-m", "seed trail")

	absentHome := t.TempDir()
	resFallback, err := SaveCheckpoint(CheckpointSaveOptions{Dir: repo, Home: absentHome, ConvID: "fb", Now: fixedNow})
	if err != nil || resFallback.PlanID != "PLAN-stale-trail" {
		t.Fatalf("trail fallback when brain.db absent = (%+v, %v), want PLAN-stale-trail", resFallback, err)
	}

	authHome := t.TempDir()
	if _, err := brain.Add(brain.Options{Home: authHome, Dir: repo, Now: fixedNow}, brain.AddInput{
		Kind: "plan", Title: "Closed Plan", Body: strings.NewReader("### Phase 1\n- [x] Done\n"),
	}); err != nil {
		t.Fatal(err)
	}
	resAuth, err := SaveCheckpoint(CheckpointSaveOptions{Dir: repo, Home: authHome, ConvID: "auth", Now: fixedNow})
	if err != nil {
		t.Fatalf("SaveCheckpoint(authHome): %v", err)
	}
	if resAuth.PlanID != "" || strings.Contains(resAuth.Content, "PLAN-stale-trail") {
		t.Fatalf("brain.db exists yet harvested stale trail plan: %+v", resAuth)
	}
	if _, err := SaveCheckpoint(CheckpointSaveOptions{Dir: repo, Home: authHome, ConvID: "auth-id", PlanID: "PLAN-stale-trail", Now: fixedNow}); !errors.Is(err, ErrRefused) {
		t.Fatalf("SaveCheckpoint(explicit stale trail id) err = %v, want ErrRefused", err)
	}
}

func TestCheckpointCompareRecordDesc(t *testing.T) {
	t.Parallel()
	mk := func(id, upd string) brain.Record { return brain.Record{ID: id, Date: "2026-11-29", Updated: upd} }
	cases := []struct {
		name string
		a, b brain.Record
		want int
	}{
		{"fractional_seconds_newer", mk("PLAN-1", "2026-11-29T10:00:00.123Z"), mk("PLAN-2", "2026-11-29T10:00:00Z"), -1},
		{"mixed_timezone_offsets", mk("PLAN-1", "2026-11-29T10:00:00Z"), mk("PLAN-2", "2026-11-29T11:30:00+02:00"), -1},
		{"equal_instant_id_tiebreak", mk("PLAN-b", "2026-11-29T10:00:00Z"), mk("PLAN-a", "2026-11-29T12:00:00+02:00"), -1},
		{"valid_ahead_of_invalid", mk("PLAN-1", "not-a-time"), mk("PLAN-2", "2026-11-29T10:00:00Z"), 1},
		{"both_invalid_string_desc", mk("PLAN-1", "b-raw"), mk("PLAN-2", "a-raw"), -1},
	}
	for _, tc := range cases {
		if got := checkpointCompareRecordDesc(tc.a, tc.b); got != tc.want {
			t.Errorf("%s: got %d, want %d", tc.name, got, tc.want)
		}
		if rev := checkpointCompareRecordDesc(tc.b, tc.a); rev != -tc.want {
			t.Errorf("%s: reverse got %d, want %d", tc.name, rev, -tc.want)
		}
	}
}

func TestCheckpointRejectsPoisonedDBConvID(t *testing.T) {
	t.Parallel()
	repo := initTestGoRepo(t)
	writeFile(t, filepath.Join(repo, ".gitignore"), ".agents/scratch/*\n")
	runGit(t, repo, "add", ".gitignore")
	runGit(t, repo, "commit", "-m", "add gitignore")
	if _, err := search.StampPlannedCompact(repo, "ok-conv", 1764430000); err != nil {
		t.Fatalf("StampPlannedCompact init: %v", err)
	}
	dbPath := filepath.Join(repo, ".agents", "scratch", "search.db")
	db, err := sql.Open("sqlite", sqliteutil.DSN(dbPath))
	if err != nil {
		t.Fatalf("open search.db: %v", err)
	}
	if _, err := db.Exec(`UPDATE session_meta SET conversation_id = '../escape' WHERE conversation_id = 'ok-conv'`); err != nil {
		_ = db.Close()
		t.Fatalf("poison session_meta: %v", err)
	}
	_ = db.Close()

	if _, err := SaveCheckpoint(CheckpointSaveOptions{Dir: repo, Home: t.TempDir(), Next: "x", Now: fixedNow}); !errors.Is(err, ErrRefused) {
		t.Errorf("SaveCheckpoint with poisoned DB convID err = %v, want ErrRefused", err)
	}
	if _, err := ShowCheckpoint(repo, ""); !errors.Is(err, ErrRefused) {
		t.Errorf("ShowCheckpoint with poisoned DB convID err = %v, want ErrRefused", err)
	}
	if _, err := ClearCheckpoint(repo, ""); !errors.Is(err, ErrRefused) {
		t.Errorf("ClearCheckpoint with poisoned DB convID err = %v, want ErrRefused", err)
	}
}

func TestCheckpointGCLabelingAndFailOpen(t *testing.T) {
	t.Parallel()
	repo := initTestGoRepo(t)
	writeFile(t, filepath.Join(repo, ".gitignore"), ".agents/scratch/*\n")
	runGit(t, repo, "add", ".gitignore")
	runGit(t, repo, "commit", "-m", "add gitignore")

	if _, err := SaveCheckpoint(CheckpointSaveOptions{Dir: repo, ConvID: "conv-gc-1", Next: "One", Now: fixedNow}); err != nil {
		t.Fatalf("SaveCheckpoint(conv-gc-1): %v", err)
	}
	if _, err := SaveCheckpoint(CheckpointSaveOptions{Dir: repo, ConvID: "conv-gc-2", Next: "Two", Now: fixedNow}); err != nil {
		t.Fatalf("SaveCheckpoint(conv-gc-2): %v", err)
	}
	m, found, err := gc.ReadManifest(repo)
	if err != nil || !found {
		t.Fatalf("ReadManifest after SaveCheckpoint = (%v, %v)", found, err)
	}
	entry, ok := m.Entries["compact-ledger-conv-gc-1.md"]
	if !ok {
		t.Fatalf("manifest missing compact-ledger-conv-gc-1.md: %+v", m.Entries)
	}
	if entry.Producer != "checkpoint" || entry.TTL != gc.TTLDraft || entry.ConvID != "conv-gc-1" || entry.Keep {
		t.Fatalf("unexpected manifest entry: %+v", entry)
	}

	if _, err := ClearCheckpoint(repo, "conv-gc-1"); err != nil {
		t.Fatalf("ClearCheckpoint(conv-gc-1): %v", err)
	}
	m, found, err = gc.ReadManifest(repo)
	if err != nil || !found {
		t.Fatalf("ReadManifest after ClearCheckpoint = (%v, %v)", found, err)
	}
	if _, ok := m.Entries["compact-ledger-conv-gc-1.md"]; ok {
		t.Fatalf("manifest still contains cleared compact-ledger-conv-gc-1.md: %+v", m.Entries)
	}
	if _, ok := m.Entries["compact-ledger-conv-gc-2.md"]; !ok {
		t.Fatalf("manifest dropped unrelated compact-ledger-conv-gc-2.md: %+v", m.Entries)
	}

	// Corrupt manifest must fail-open on both SaveCheckpoint and ClearCheckpoint.
	writeFile(t, gc.ManifestPath(repo), "{corrupt")
	if _, err := SaveCheckpoint(CheckpointSaveOptions{Dir: repo, ConvID: "conv-gc-3", Next: "Three", Now: fixedNow}); err != nil {
		t.Fatalf("SaveCheckpoint(corrupt manifest) failed, want fail-open: %v", err)
	}
	if _, ok, err := trail.ReadCompactLedger(repo, "conv-gc-3"); err != nil || !ok {
		t.Fatalf("ReadCompactLedger(conv-gc-3) = (%v, %v), want true, nil", ok, err)
	}
	if _, err := ClearCheckpoint(repo, "conv-gc-3"); err != nil {
		t.Fatalf("ClearCheckpoint(corrupt manifest) failed, want fail-open: %v", err)
	}

	// Symlinked manifest must fail-open without touching target.
	outside := filepath.Join(t.TempDir(), "outside-manifest.json")
	writeFile(t, outside, "untouched")
	_ = os.Remove(gc.ManifestPath(repo))
	if err := os.Symlink(outside, gc.ManifestPath(repo)); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	if _, err := SaveCheckpoint(CheckpointSaveOptions{Dir: repo, ConvID: "conv-gc-4", Next: "Four", Now: fixedNow}); err != nil {
		t.Fatalf("SaveCheckpoint(symlink manifest) failed, want fail-open: %v", err)
	}
	if b, _ := os.ReadFile(outside); string(b) != "untouched" {
		t.Fatalf("outside target modified via symlinked manifest: %q", string(b))
	}
}
