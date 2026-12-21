package search

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/sqliteutil"
)

func TestCompactDBMissingAndNonRegular(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("missing_db_skipped", func(t *testing.T) {
		t.Parallel()
		dbPath := filepath.Join(t.TempDir(), "missing.db")
		rep, err := CompactDB(ctx, dbPath, CompactOptions{})
		if err != nil {
			t.Fatalf("CompactDB missing: %v", err)
		}
		if !rep.Skipped || rep.SkipReason == "" {
			t.Fatalf("CompactDB missing report = %+v, want Skipped=true with SkipReason", rep)
		}
		if _, statErr := os.Lstat(dbPath); !os.IsNotExist(statErr) {
			t.Fatalf("CompactDB missing created file %s (err=%v)", dbPath, statErr)
		}
	})

	t.Run("symlink_db_refused", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		target := filepath.Join(dir, "real.db")
		st, err := openStore(target, io.Discard)
		if err != nil {
			t.Fatal(err)
		}
		_ = st.close()
		link := filepath.Join(dir, "link.db")
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
		if _, err := CompactDB(ctx, link, CompactOptions{}); err == nil {
			t.Fatal("CompactDB on symlink succeeded, want refusal")
		}
	})

	t.Run("symlink_wal_companion_refused", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		dbPath := filepath.Join(dir, "search.db")
		st, err := openStore(dbPath, io.Discard)
		if err != nil {
			t.Fatal(err)
		}
		_ = st.close()
		other := filepath.Join(dir, "other.wal")
		if err := os.WriteFile(other, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(other, dbPath+"-wal"); err != nil {
			t.Fatal(err)
		}
		if _, err := CompactDB(ctx, dbPath, CompactOptions{}); err == nil {
			t.Fatal("CompactDB with symlink -wal succeeded, want refusal")
		}
	})

	t.Run("directory_refused", func(t *testing.T) {
		t.Parallel()
		dir := filepath.Join(t.TempDir(), "not_a_db")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if _, err := CompactDB(ctx, dir, CompactOptions{}); err == nil {
			t.Fatal("CompactDB on directory succeeded, want refusal")
		}
	})

	t.Run("cancelled_context", func(t *testing.T) {
		t.Parallel()
		dbPath := filepath.Join(t.TempDir(), "search.db")
		st, err := openStore(dbPath, io.Discard)
		if err != nil {
			t.Fatal(err)
		}
		_ = st.close()
		cctx, cancel := context.WithCancel(ctx)
		cancel()
		if _, err := CompactDB(cctx, dbPath, CompactOptions{}); err == nil {
			t.Fatal("CompactDB with cancelled context succeeded, want error")
		}
	})
}

func TestCompactDBAutoVacuumMigrationAndV15Upgrade(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "search.db")
	rawDB, err := sql.Open("sqlite", sqliteutil.DSNWithBusyTimeout(dbPath, 5000))
	if err != nil {
		t.Fatal(err)
	}
	v15Schema := strings.Replace(schemaSQL, ", updated_at INT DEFAULT 0", "", 1)
	if _, err := rawDB.Exec(v15Schema); err != nil {
		t.Fatalf("exec v15 schema: %v", err)
	}
	now := time.Unix(1_760_000_000, 0)
	day := int64(24 * 60 * 60)
	for _, stmt := range []string{
		`INSERT INTO meta(key, value) VALUES ('schema', '15')`,
		fmt.Sprintf(`INSERT INTO vet_history(conversation_id, turn_num, intent, gate, score, raw_prompt, improved_prompt, present_anchors, missing_anchors, suggested_skills, pivot_files, created_at) VALUES ('old-conv', 1, 'TASK', 'PASS_THROUGH', 80, 'p', '', '', '', '', '', %d)`, now.Unix()-31*day),
		fmt.Sprintf(`INSERT INTO vet_history(conversation_id, turn_num, intent, gate, score, raw_prompt, improved_prompt, present_anchors, missing_anchors, suggested_skills, pivot_files, created_at) VALUES ('fresh-conv', 1, 'TASK', 'PASS_THROUGH', 90, 'p', '', '', '', '', '', %d)`, now.Unix()-5*day),
	} {
		if _, err := rawDB.Exec(stmt); err != nil {
			t.Fatalf("seed v15: %v", err)
		}
	}
	var avBefore int
	if err := rawDB.QueryRow(`PRAGMA auto_vacuum`).Scan(&avBefore); err != nil || avBefore != 0 {
		t.Fatalf("seed PRAGMA auto_vacuum = (%d, %v), want 0 (NONE)", avBefore, err)
	}
	_ = rawDB.Close()

	rep, err := CompactDB(context.Background(), dbPath, CompactOptions{Now: now})
	if err != nil {
		t.Fatalf("CompactDB: %v", err)
	}
	if rep.Skipped || !rep.MigratedAutoVacuum || rep.FullVacuum || rep.Path != dbPath {
		t.Fatalf("CompactDB report = %+v, want MigratedAutoVacuum=true FullVacuum=false Skipped=false", rep)
	}

	db, err := sql.Open("sqlite", sqliteutil.DSNWithBusyTimeout(dbPath, 5000))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var avAfter int
	if err := db.QueryRow(`PRAGMA auto_vacuum`).Scan(&avAfter); err != nil || avAfter != 2 {
		t.Fatalf("post-CompactDB PRAGMA auto_vacuum = (%d, %v), want 2 (INCREMENTAL)", avAfter, err)
	}
	var ver string
	if err := db.QueryRow(`SELECT value FROM meta WHERE key = 'schema'`).Scan(&ver); err != nil || ver != "17" {
		t.Fatalf("post-CompactDB schema = (%q, %v), want 17", ver, err)
	}
	if has, err := tableHasColumn(db, "session_meta", "updated_at"); err != nil || !has {
		t.Fatalf("post-CompactDB session_meta missing updated_at (has=%v, err=%v)", has, err)
	}
	if n := count(t, db, `SELECT count(*) FROM vet_history WHERE conversation_id = 'old-conv'`); n != 0 {
		t.Errorf("old vet_history survived CompactDB: %d", n)
	}
	if n := count(t, db, `SELECT count(*) FROM vet_history WHERE conversation_id = 'fresh-conv'`); n != 1 {
		t.Errorf("fresh vet_history pruned by CompactDB: %d", n)
	}
	_ = db.Close()

	// Second call does not re-migrate auto_vacuum; FullVacuum flag propagates.
	rep2, err := CompactDB(context.Background(), dbPath, CompactOptions{FullVacuum: true, Now: now})
	if err != nil {
		t.Fatalf("CompactDB FullVacuum: %v", err)
	}
	if rep2.MigratedAutoVacuum || !rep2.FullVacuum || rep2.Skipped {
		t.Fatalf("CompactDB second report = %+v, want MigratedAutoVacuum=false FullVacuum=true", rep2)
	}
}

func TestCompactDBReclaimsDiskPages(t *testing.T) {
	t.Parallel()
	dbPath := filepath.Join(t.TempDir(), "search.db")
	st, err := openStore(dbPath, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	var av int
	if err := st.db.QueryRow(`PRAGMA auto_vacuum`).Scan(&av); err != nil || av != 2 {
		t.Fatalf("fresh store auto_vacuum = (%d, %v), want 2", av, err)
	}

	now := time.Unix(1_760_000_000, 0)
	oldTS := now.Unix() - 25*60*60
	payload := strings.Repeat("alpha beta gamma delta epsilon zeta ", 40)
	if err := st.withImmediateTx(func() error {
		for i := 0; i < 400; i++ {
			oid := fmt.Sprintf("bulk-oid-%04d", i)
			if _, err := st.db.Exec(`INSERT INTO blobs(oid, last_seen, skipped, line_count) VALUES (?, ?, 0, 10)`, oid, oldTS); err != nil {
				return err
			}
			if _, err := st.db.Exec(`INSERT INTO chunks(oid, line, heading, body, tokens) VALUES (?, 1, 'h', ?, ?)`, oid, payload, payload); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("seed bulk chunks: %v", err)
	}
	_, _ = st.db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
	_ = st.close()

	rep, err := CompactDB(context.Background(), dbPath, CompactOptions{Now: now})
	if err != nil {
		t.Fatalf("CompactDB: %v", err)
	}
	if rep.MigratedAutoVacuum || rep.Skipped {
		t.Fatalf("CompactDB report = %+v, want MigratedAutoVacuum=false Skipped=false", rep)
	}
	if rep.AfterBytes >= rep.BeforeBytes || rep.ReclaimedBytes <= 0 {
		t.Fatalf("CompactDB did not reclaim disk bytes: %+v", rep)
	}
	if rep.ReclaimedBytes != rep.BeforeBytes-rep.AfterBytes {
		t.Fatalf("ReclaimedBytes = %d, want Before-After = %d", rep.ReclaimedBytes, rep.BeforeBytes-rep.AfterBytes)
	}

	db, err := sql.Open("sqlite", sqliteutil.DSNWithBusyTimeout(dbPath, 5000))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var freelist int
	if err := db.QueryRow(`PRAGMA freelist_count`).Scan(&freelist); err != nil || freelist != 0 {
		t.Fatalf("post-CompactDB freelist_count = (%d, %v), want 0", freelist, err)
	}
	if _, err := db.Exec(`INSERT INTO chunks_fts(chunks_fts) VALUES ('integrity-check')`); err != nil {
		t.Fatalf("chunks_fts integrity-check after CompactDB: %v", err)
	}
}

func TestCheckpointWALOnly(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("missing_and_symlink", func(t *testing.T) {
		t.Parallel()
		missing := filepath.Join(t.TempDir(), "brain.db")
		rep, err := CheckpointWALOnly(ctx, missing)
		if err != nil {
			t.Fatalf("CheckpointWALOnly missing: %v", err)
		}
		if !rep.Skipped || rep.SkipReason == "" {
			t.Fatalf("CheckpointWALOnly missing report = %+v, want Skipped=true", rep)
		}
		if _, err := os.Lstat(missing); !os.IsNotExist(err) {
			t.Fatalf("CheckpointWALOnly missing created file (err=%v)", err)
		}

		dir := t.TempDir()
		target := filepath.Join(dir, "real.db")
		if err := os.WriteFile(target, []byte{}, 0o600); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(dir, "link.db")
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
		if _, err := CheckpointWALOnly(ctx, link); err == nil {
			t.Fatal("CheckpointWALOnly on symlink succeeded, want refusal")
		}
	})

	t.Run("truncates_wal_without_deleting_rows", func(t *testing.T) {
		t.Parallel()
		dbPath := filepath.Join(t.TempDir(), "brain.db")
		keeper, err := sql.Open("sqlite", sqliteutil.DSNWithBusyTimeout(dbPath, 5000))
		if err != nil {
			t.Fatal(err)
		}
		defer keeper.Close()
		if _, err := keeper.Exec(`PRAGMA wal_autocheckpoint = 0; CREATE TABLE records(id TEXT PRIMARY KEY, created_at INT, body TEXT);`); err != nil {
			t.Fatal(err)
		}
		body := strings.Repeat("brain-record-payload-", 40)
		for i := 0; i < 150; i++ {
			if _, err := keeper.Exec(`INSERT INTO records(id, created_at, body) VALUES (?, 1, ?)`, fmt.Sprintf("REC-%03d", i), body); err != nil {
				t.Fatal(err)
			}
		}
		walInfo, err := os.Stat(dbPath + "-wal")
		if err != nil || walInfo.Size() == 0 {
			t.Fatalf("expected non-empty WAL before CheckpointWALOnly, err=%v size=%v", err, walInfo)
		}

		rep, err := CheckpointWALOnly(ctx, dbPath)
		if err != nil {
			t.Fatalf("CheckpointWALOnly: %v", err)
		}
		if rep.Skipped || rep.BeforeBytes <= 0 || rep.AfterBytes >= rep.BeforeBytes || rep.ReclaimedBytes <= 0 {
			t.Fatalf("CheckpointWALOnly report = %+v, want WAL truncation reclaiming bytes", rep)
		}
		if walAfter, err := os.Stat(dbPath + "-wal"); err == nil && walAfter.Size() != 0 {
			t.Fatalf("WAL size after CheckpointWALOnly = %d, want 0", walAfter.Size())
		}
		if n := count(t, keeper, `SELECT count(*) FROM records`); n != 150 {
			t.Fatalf("CheckpointWALOnly deleted rows: got %d, want 150", n)
		}
	})
}

func TestCompactDBRefusesForeignDB(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("foreign_db_without_meta_preserved", func(t *testing.T) {
		t.Parallel()
		dbPath := filepath.Join(t.TempDir(), "brain.db")
		db, err := sql.Open("sqlite", sqliteutil.DSNWithBusyTimeout(dbPath, 5000))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`CREATE TABLE records(id TEXT PRIMARY KEY, body TEXT); INSERT INTO records VALUES ('R1', 'keep-1'), ('R2', 'keep-2'), ('R3', 'keep-3');`); err != nil {
			t.Fatal(err)
		}
		_ = db.Close()

		if _, err := CompactDB(ctx, dbPath, CompactOptions{}); err == nil {
			t.Fatal("CompactDB on foreign DB (records table, no meta) succeeded, want refusal")
		}

		verifyDB, err := sql.Open("sqlite", sqliteutil.DSNWithBusyTimeout(dbPath, 5000))
		if err != nil {
			t.Fatal(err)
		}
		defer verifyDB.Close()
		if n := count(t, verifyDB, `SELECT count(*) FROM records`); n != 3 {
			t.Fatalf("foreign DB records count = %d, want 3 preserved", n)
		}
	})

	t.Run("unreadable_corrupt_file_preserved", func(t *testing.T) {
		t.Parallel()
		dbPath := filepath.Join(t.TempDir(), "corrupt.db")
		const payload = "not-a-sqlite-database"
		if err := os.WriteFile(dbPath, []byte(payload), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := CompactDB(ctx, dbPath, CompactOptions{}); err == nil {
			t.Fatal("CompactDB on corrupt file succeeded, want refusal")
		}
		got, err := os.ReadFile(dbPath)
		if err != nil || string(got) != payload {
			t.Fatalf("corrupt file modified or deleted: content=%q err=%v", string(got), err)
		}
	})
}

func TestWALCheckpointTruncateBusyContention(t *testing.T) {
	prevBusy := busyTimeoutMS
	busyTimeoutMS = 30
	defer func() { busyTimeoutMS = prevBusy }()

	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "search.db")
	st, err := openStore(dbPath, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.Exec(`PRAGMA wal_autocheckpoint = 0`); err != nil {
		t.Fatal(err)
	}

	// Open a reader snapshot BEFORE the WAL writes so PRAGMA wal_checkpoint(TRUNCATE) returns busy=1.
	reader, err := sql.Open("sqlite", sqliteutil.DSNWithBusyTimeout(dbPath, 30))
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	rtx, err := reader.Begin()
	if err != nil {
		t.Fatal(err)
	}
	var initCnt int
	if err := rtx.QueryRow(`SELECT count(*) FROM blobs`).Scan(&initCnt); err != nil || initCnt != 0 {
		t.Fatalf("reader initial snapshot = (%d, %v), want 0", initCnt, err)
	}

	payload := strings.Repeat("wal-contention-payload-", 40)
	if err := st.withImmediateTx(func() error {
		for i := 0; i < 60; i++ {
			oid := fmt.Sprintf("wal-oid-%03d", i)
			if _, err := st.db.Exec(`INSERT INTO blobs(oid, last_seen, skipped, line_count) VALUES (?, 9999999999, 0, 1)`, oid); err != nil {
				return err
			}
			if _, err := st.db.Exec(`INSERT INTO chunks(oid, line, heading, body, tokens) VALUES (?, 1, 'h', ?, ?)`, oid, payload, payload); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	_ = st.close()

	if walFI, err := os.Stat(dbPath + "-wal"); err != nil || walFI.Size() == 0 {
		t.Fatalf("expected non-empty WAL under active reader snapshot, err=%v fi=%v", err, walFI)
	}

	if _, err := CheckpointWALOnly(ctx, dbPath); !errors.Is(err, errBusy) {
		t.Fatalf("CheckpointWALOnly under active reader snapshot = %v, want errBusy", err)
	}
	if _, err := CompactDB(ctx, dbPath, CompactOptions{}); !errors.Is(err, errBusy) {
		t.Fatalf("CompactDB under active reader snapshot = %v, want errBusy", err)
	}

	if err := rtx.Rollback(); err != nil {
		t.Fatal(err)
	}
	_ = reader.Close()

	if _, err := CheckpointWALOnly(ctx, dbPath); err != nil {
		t.Fatalf("CheckpointWALOnly after reader release: %v", err)
	}
}

func TestCompactDBContextCancellationPrompt(t *testing.T) {
	t.Parallel()
	dbPath := filepath.Join(t.TempDir(), "search.db")
	st, err := openStore(dbPath, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	_ = st.close()

	// Hold an exclusive write lock on a separate connection while busyTimeoutMS is large (10s).
	locker, err := sql.Open("sqlite", sqliteutil.DSNWithBusyTimeout(dbPath, 5000))
	if err != nil {
		t.Fatal(err)
	}
	defer locker.Close()
	if _, err := locker.Exec(`BEGIN IMMEDIATE`); err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = locker.Exec(`ROLLBACK`) }()

	cctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err = CompactDB(cctx, dbPath, CompactOptions{})
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("CompactDB with short-deadline context under write lock succeeded, want error")
	}
	if elapsed > 1500*time.Millisecond {
		t.Fatalf("CompactDB took %v to abort on short deadline (expected << busyTimeoutMS)", elapsed)
	}

	cctx2, cancel2 := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer cancel2()
	start2 := time.Now()
	_, err2 := CheckpointWALOnly(cctx2, dbPath)
	elapsed2 := time.Since(start2)
	if err2 == nil {
		t.Fatal("CheckpointWALOnly with short-deadline context under write lock succeeded, want error")
	}
	if elapsed2 > 1500*time.Millisecond {
		t.Fatalf("CheckpointWALOnly took %v to abort on short deadline", elapsed2)
	}

	// Also verify context.WithCancel aborts busy open/compact promptly (without a deadline).
	cancelCtx, cancelFn := context.WithCancel(context.Background())
	time.AfterFunc(40*time.Millisecond, cancelFn)
	start3 := time.Now()
	_, err3 := CompactDB(cancelCtx, dbPath, CompactOptions{})
	elapsed3 := time.Since(start3)
	if err3 == nil {
		t.Fatal("CompactDB with cancelled context under write lock succeeded, want error")
	}
	if elapsed3 > 1500*time.Millisecond {
		t.Fatalf("CompactDB took %v to abort on WithCancel (expected << busyTimeoutMS)", elapsed3)
	}
}

func TestOpenSearchDSNSplitsQueryOnly(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "_pragma=journal_mode(WAL)")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(dir, "search.db")
	if err := os.WriteFile(dbPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	got := openSearchDSN(dbPath)
	pathPart, queryPart, ok := strings.Cut(got, "?")
	if !ok {
		t.Fatalf("openSearchDSN(%q) missing query string: %q", dbPath, got)
	}
	if strings.Contains(pathPart, "auto_vacuum(INCREMENTAL)") {
		t.Fatalf("openSearchDSN mutated URI path instead of query: %q", got)
	}
	if !strings.HasPrefix(queryPart, "_pragma=auto_vacuum(INCREMENTAL)&_pragma=busy_timeout(") ||
		!strings.Contains(queryPart, ")&_pragma=journal_mode(WAL)") {
		t.Fatalf("openSearchDSN query = %q, want auto_vacuum(INCREMENTAL) then busy_timeout then journal_mode(WAL)", queryPart)
	}

	linkPath := filepath.Join(dir, "link.db")
	if err := os.Symlink(dbPath, linkPath); err != nil {
		t.Fatal(err)
	}
	if linkGot := openSearchDSN(linkPath); strings.Contains(linkGot, "auto_vacuum(INCREMENTAL)") {
		t.Fatalf("openSearchDSN followed symlink via os.Stat: %q", linkGot)
	}
}

func TestVacuumCompactRetriesBusyLock(t *testing.T) {
	t.Parallel()

	seedWithFreelist := func(t *testing.T, legacyAutoVacuum bool) string {
		t.Helper()
		dbPath := filepath.Join(t.TempDir(), "search.db")
		if legacyAutoVacuum {
			raw, err := sql.Open("sqlite", sqliteutil.DSNWithBusyTimeout(dbPath, 5000))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := raw.Exec(schemaSQL + `INSERT INTO meta(key, value) VALUES ('schema', '17');`); err != nil {
				t.Fatal(err)
			}
			_ = raw.Close()
			return dbPath
		}
		st, err := openStore(dbPath, io.Discard)
		if err != nil {
			t.Fatal(err)
		}
		payload := strings.Repeat("vacuum-retry-payload-", 40)
		if err := st.withImmediateTx(func() error {
			for i := 0; i < 80; i++ {
				oid := fmt.Sprintf("vr-oid-%03d", i)
				if _, err := st.db.Exec(`INSERT INTO blobs(oid, last_seen, skipped, line_count) VALUES (?, 1, 0, 1)`, oid); err != nil {
					return err
				}
				if _, err := st.db.Exec(`INSERT INTO chunks(oid, line, heading, body, tokens) VALUES (?, 1, 'h', ?, ?)`, oid, payload, payload); err != nil {
					return err
				}
			}
			_, err := st.db.Exec(`DELETE FROM chunks; DELETE FROM blobs;`)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		_ = st.close()
		return dbPath
	}

	holdWriteLock := func(t *testing.T, dbPath string, release <-chan struct{}) <-chan error {
		t.Helper()
		locker, err := sql.Open("sqlite", sqliteutil.DSNWithBusyTimeout(dbPath, 5000))
		if err != nil {
			t.Fatal(err)
		}
		locker.SetMaxOpenConns(1)
		if _, err := locker.Exec(`BEGIN IMMEDIATE`); err != nil {
			_ = locker.Close()
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() {
			<-release
			_, rerr := locker.Exec(`ROLLBACK`)
			cerr := locker.Close()
			if rerr != nil {
				done <- rerr
				return
			}
			done <- cerr
		}()
		return done
	}

	cases := []struct {
		name         string
		legacyMode   bool
		full         bool
		wantMigrated bool
	}{
		{name: "incremental_vacuum_retries_past_50ms_slice", legacyMode: false, full: false, wantMigrated: false},
		{name: "full_vacuum_retries_past_50ms_slice", legacyMode: false, full: true, wantMigrated: false},
		{name: "legacy_migration_vacuum_retries_past_50ms_slice", legacyMode: true, full: false, wantMigrated: true},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dbPath := seedWithFreelist(t, tc.legacyMode)
			// Cancellable deadline context caps per-statement SQLite busy_timeout to 50ms via sqliteBusySliceMS.
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()

			st, err := openStoreNoRebuildCtx(ctx, dbPath)
			if err != nil {
				t.Fatalf("openStoreNoRebuildCtx: %v", err)
			}
			defer st.close()

			// Hold an exclusive write lock longer than the 50ms busy_timeout slice, then release it.
			release := make(chan struct{})
			done := holdWriteLock(t, dbPath, release)
			timer := time.AfterFunc(180*time.Millisecond, func() { close(release) })
			defer timer.Stop()
			migrated, err := st.vacuumCompact(ctx, tc.full)
			if lockErr := <-done; lockErr != nil {
				t.Fatalf("release write lock: %v", lockErr)
			}
			if err != nil {
				t.Fatalf("vacuumCompact(full=%v) failed under transient 180ms write lock: %v", tc.full, err)
			}
			if migrated != tc.wantMigrated {
				t.Fatalf("migrated = %v, want %v", migrated, tc.wantMigrated)
			}
		})
	}

	t.Run("must_fail_when_lock_outlives_deadline", func(t *testing.T) {
		t.Parallel()
		dbPath := seedWithFreelist(t, false)
		openCtx, openCancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer openCancel()
		st, err := openStoreNoRebuildCtx(openCtx, dbPath)
		if err != nil {
			t.Fatalf("openStoreNoRebuildCtx: %v", err)
		}
		defer st.close()

		release := make(chan struct{})
		done := holdWriteLock(t, dbPath, release)
		shortCtx, shortCancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
		defer shortCancel()
		_, err = st.vacuumCompact(shortCtx, true)
		close(release)
		if lockErr := <-done; lockErr != nil {
			t.Fatalf("release write lock: %v", lockErr)
		}
		if err == nil {
			t.Fatal("vacuumCompact succeeded despite write lock outliving deadline, want error")
		}
		if !errors.Is(err, errBusy) && !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("vacuumCompact error = %v, want errBusy or context.DeadlineExceeded", err)
		}
	})
}
