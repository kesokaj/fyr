package metrics

import (
	"database/sql"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/kesokaj/fyr/internal/search"
)

// IngestedThrough returns the latest ingested mtime recorded in metrics.db's
// ingest_state table for convID, or the zero time when absent or when
// metrics.db does not exist. It is strictly read-only and never creates or
// mutates metrics.db or its WAL/SHM sidecars.
func IngestedThrough(home, convID string) (time.Time, error) {
	if !metricsRetValidConvID(convID) {
		return time.Time{}, nil
	}
	var out time.Time
	err := withMetricsRetCopy(home, func(db *sql.DB) error {
		var rerr error
		out, rerr = metricsRetQueryIngestMtime(db, metricsRetCandidateSources(home, convID))
		return rerr
	})
	return out, err
}

// LoadIngestedMap reads all ingest_state rows with mtime > 0 from one read-only
// snapshot copy of metrics.db, mapping each conversation ID (extracted from
// .../conversations/<id>.db) to its maximum ingested UTC timestamp.
func LoadIngestedMap(home string) (map[string]time.Time, error) {
	out := map[string]time.Time{}
	err := withMetricsRetCopy(home, func(db *sql.DB) error {
		return metricsRetQueryIngestMap(db, out)
	})
	return out, err
}

func withMetricsRetCopy(home string, fn func(*sql.DB) error) error {
	dbPath := Path(home)
	if _, err := os.Lstat(dbPath); errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(filepath.Dir(dbPath), "metrics-ret-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	db, err := search.OpenCopy(filepath.Dir(dbPath), filepath.Base(dbPath), tmp)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer db.Close()
	return fn(db)
}

func metricsRetValidConvID(id string) bool {
	return id != "" && id != "." && id != ".." && !strings.ContainsAny(id, `/\`)
}

func metricsRetConvIDFromSource(src string) (string, bool) {
	if filepath.Base(filepath.Dir(src)) != "conversations" {
		return "", false
	}
	id, ok := strings.CutSuffix(filepath.Base(src), ".db")
	if !ok || !metricsRetValidConvID(id) {
		return "", false
	}
	return id, true
}

func metricsRetCandidateSources(home, convID string) []string {
	rel := filepath.Join(".gemini", "antigravity-cli", "conversations", convID+".db")
	first := filepath.Join(home, rel)
	out := []string{first}
	if realHome, err := filepath.EvalSymlinks(home); err == nil {
		if alt := filepath.Join(realHome, rel); alt != first {
			out = append(out, alt)
		}
	}
	return out
}

func metricsRetHasIngestTable(db *sql.DB) (bool, error) {
	var hasTable int
	err := db.QueryRow(
		`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'ingest_state'`,
	).Scan(&hasTable)
	return hasTable > 0, err
}

func metricsRetQueryIngestMtime(db *sql.DB, sources []string) (time.Time, error) {
	ok, err := metricsRetHasIngestTable(db)
	if err != nil || !ok {
		return time.Time{}, err
	}
	var best int64
	for _, src := range sources {
		var mtime sql.NullInt64
		err := db.QueryRow(`SELECT mtime FROM ingest_state WHERE source = ?`, src).Scan(&mtime)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return time.Time{}, err
		}
		if mtime.Valid && mtime.Int64 > best {
			best = mtime.Int64
		}
	}
	if best <= 0 {
		return time.Time{}, nil
	}
	return time.UnixMilli(best).UTC(), nil
}

func metricsRetQueryIngestMap(db *sql.DB, out map[string]time.Time) error {
	ok, err := metricsRetHasIngestTable(db)
	if err != nil || !ok {
		return err
	}
	rows, err := db.Query(`SELECT source, mtime FROM ingest_state WHERE mtime > 0`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var src string
		var mtime int64
		if err := rows.Scan(&src, &mtime); err != nil {
			return err
		}
		id, valid := metricsRetConvIDFromSource(src)
		if !valid || mtime <= 0 {
			continue
		}
		ts := time.UnixMilli(mtime).UTC()
		if cur, exists := out[id]; !exists || ts.After(cur) {
			out[id] = ts
		}
	}
	return rows.Err()
}
