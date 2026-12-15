package search

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/kesokaj/fyr/internal/sqliteutil"
)

// CompactOptions controls search.db GC and page compaction in CompactDB.
type CompactOptions struct {
	FullVacuum bool
	Now        time.Time
}

// CompactReport summarizes disk usage and vacuum work performed on a SQLite DB.
type CompactReport struct {
	Path               string
	BeforeBytes        int64
	AfterBytes         int64
	ReclaimedBytes     int64
	MigratedAutoVacuum bool
	FullVacuum         bool
	Skipped            bool
	SkipReason         string
}

// CompactDB opens the search.db at path (migrating schema if needed), prunes
// expired GC rows, upgrades legacy auto_vacuum modes to INCREMENTAL once,
// reclaims free pages, and truncates the WAL.
func CompactDB(ctx context.Context, path string, opts CompactOptions) (CompactReport, error) {
	rep, skipped, err := inspectCompactTarget(ctx, path)
	if err != nil || skipped {
		return rep, err
	}
	rep.BeforeBytes = totalDBBytes(path)
	rep.FullVacuum = opts.FullVacuum

	st, err := openStoreNoRebuildCtx(ctx, path)
	if err != nil {
		return rep, err
	}
	migrated, runErr := runCompactStore(ctx, st, opts)
	closeErr := st.close()
	if runErr != nil {
		return rep, runErr
	}
	if closeErr != nil {
		return rep, closeErr
	}
	rep.MigratedAutoVacuum = migrated
	finalizeCompactReport(&rep, path)
	return rep, nil
}

// CheckpointWALOnly runs PRAGMA wal_checkpoint(TRUNCATE) on an existing SQLite
// database at path without migrating schema or deleting any rows.
func CheckpointWALOnly(ctx context.Context, path string) (CompactReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	rep, skipped, err := inspectCompactTarget(ctx, path)
	if err != nil || skipped {
		return rep, err
	}
	rep.BeforeBytes = totalDBBytes(path)

	db, err := openDBWithRetryCtx(ctx, func() (*sql.DB, error) {
		return execWALTruncateOnce(ctx, path)
	})
	if err != nil {
		return rep, err
	}
	if err := db.Close(); err != nil {
		return rep, err
	}
	finalizeCompactReport(&rep, path)
	return rep, nil
}

func execWALTruncateOnce(ctx context.Context, path string) (*sql.DB, error) {
	if ctx != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}
	db, err := sql.Open("sqlite", sqliteutil.DSNWithBusyTimeout(path, sqliteBusySliceMS(ctx)))
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err := checkpointWALTruncateCtx(ctx, db); err != nil {
		_ = db.Close()
		return nil, err
	}
	return db, nil
}

func checkpointWALTruncateCtx(ctx context.Context, db *sql.DB) error {
	if ctx == nil {
		ctx = context.Background()
	}
	return retryBusyUntilCtx(ctx, 25*time.Millisecond, func() (bool, error) {
		var busy, logFrames, checkpointed int
		if err := db.QueryRowContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`).Scan(&busy, &logFrames, &checkpointed); err != nil {
			return isBusy(err), err
		}
		if busy == 0 {
			return false, nil
		}
		return true, fmt.Errorf("search: wal_checkpoint(TRUNCATE) blocked (busy=%d, log=%d, checkpointed=%d): %w", busy, logFrames, checkpointed, errBusy)
	})
}

func runCompactStore(ctx context.Context, st *store, opts CompactOptions) (bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	now := opts.Now
	if now.IsZero() {
		now = nowFunc()
	}
	if err := st.withImmediateTxCtx(ctx, func() error { return st.gcCtx(ctx, now.Unix()) }); err != nil {
		return false, err
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	migrated, err := st.vacuumCompact(ctx, opts.FullVacuum)
	if err != nil {
		return migrated, err
	}
	if err := checkpointWALTruncateCtx(ctx, st.db); err != nil {
		return migrated, err
	}
	return migrated, nil
}

func (s *store) autoVacuumMode() (int, error) {
	return s.autoVacuumModeCtx(context.Background())
}

func (s *store) autoVacuumModeCtx(ctx context.Context) (int, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	var mode int
	err := s.db.QueryRowContext(ctx, `PRAGMA auto_vacuum`).Scan(&mode)
	return mode, err
}

func retryVacuumStep(ctx context.Context, fn func() error) error {
	err := retryBusyUntilCtx(ctx, 25*time.Millisecond, func() (bool, error) {
		serr := fn()
		return isBusy(serr), serr
	})
	if err != nil && isBusy(err) {
		return fmt.Errorf("%w: %v", errBusy, err)
	}
	return err
}

func (s *store) vacuumCompact(ctx context.Context, full bool) (bool, error) {
	var mode int
	if err := retryVacuumStep(ctx, func() error {
		var qerr error
		mode, qerr = s.autoVacuumModeCtx(ctx)
		return qerr
	}); err != nil {
		return false, err
	}
	if mode != 2 {
		if err := retryVacuumStep(ctx, func() error {
			_, eerr := s.db.ExecContext(ctx, `PRAGMA auto_vacuum = INCREMENTAL; VACUUM;`)
			return eerr
		}); err != nil {
			return false, err
		}
		return true, nil
	}
	if full {
		return false, retryVacuumStep(ctx, func() error {
			_, eerr := s.db.ExecContext(ctx, `VACUUM`)
			return eerr
		})
	}
	return false, retryVacuumStep(ctx, func() error {
		return s.runIncrementalVacuum(ctx, `PRAGMA incremental_vacuum`)
	})
}

func (s *store) runIncrementalVacuum(ctx context.Context, pragma string) error {
	rows, err := s.db.QueryContext(ctx, pragma)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
	}
	return rows.Err()
}

func inspectCompactTarget(ctx context.Context, path string) (CompactReport, bool, error) {
	rep := CompactReport{Path: path}
	if ctx != nil && ctx.Err() != nil {
		return rep, false, ctx.Err()
	}
	if strings.TrimSpace(path) == "" {
		rep.Skipped, rep.SkipReason = true, "missing"
		return rep, true, nil
	}
	mainExists, err := statRegularOrMissing(path)
	if err != nil {
		return rep, false, err
	}
	for _, suffix := range []string{"-wal", "-shm"} {
		if _, err := statRegularOrMissing(path + suffix); err != nil {
			return rep, false, err
		}
	}
	if !mainExists {
		rep.Skipped, rep.SkipReason = true, "missing"
		return rep, true, nil
	}
	return rep, false, nil
}

func statRegularOrMissing(p string) (bool, error) {
	fi, err := os.Lstat(p)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !fi.Mode().IsRegular() {
		return false, fmt.Errorf("search: %s is not a regular file", filepath.Base(p))
	}
	return true, nil
}

func totalDBBytes(path string) int64 {
	var total int64
	for _, p := range []string{path, path + "-wal", path + "-shm"} {
		if fi, err := os.Lstat(p); err == nil && fi.Mode().IsRegular() {
			total += fi.Size()
		}
	}
	return total
}

func finalizeCompactReport(rep *CompactReport, path string) {
	rep.AfterBytes = totalDBBytes(path)
	if rep.BeforeBytes > rep.AfterBytes {
		rep.ReclaimedBytes = rep.BeforeBytes - rep.AfterBytes
	}
}
