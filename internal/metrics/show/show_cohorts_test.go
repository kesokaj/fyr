package show

import (
	"database/sql"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/sqliteutil"
)

func TestShowWhereAndBeforeCutoffUnixSecondsSymmetry(t *testing.T) {
	t.Parallel()
	db, err := sql.Open("sqlite", sqliteutil.DSN(filepath.Join(t.TempDir(), "metrics.db")))
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.Exec(`CREATE TABLE sessions(
		id TEXT PRIMARY KEY, vendor TEXT, project_root TEXT, parent_id TEXT,
		agent_type TEXT, model TEXT, label TEXT, outcome TEXT, run TEXT,
		started_at INTEGER, ended_at INTEGER, cost_usd REAL
	)`); err != nil {
		t.Fatalf("create sessions: %v", err)
	}

	cutoff := time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC)
	now := cutoff.AddDate(0, 0, 5)
	preSec := cutoff.Add(-24 * time.Hour).Unix()
	postSec := cutoff.Add(2 * time.Hour).Unix()
	postEndSec := cutoff.Add(3 * time.Hour).Unix()
	postMS := cutoff.Add(4 * time.Hour).UnixMilli()
	afterSec := now.Add(time.Hour).Unix()

	if _, err := db.Exec(`INSERT INTO sessions(id, vendor, project_root, started_at, ended_at) VALUES
		('PRE_SEC', 'agy', '/proj/a', ?, ?),
		('POST_SEC', 'agy', '/proj/a', ?, ?),
		('POST_END_SEC', 'agy', '/proj/a', NULL, ?),
		('POST_MS', 'agy', '/proj/a', ?, ?),
		('AFTER_SEC', 'agy', '/proj/a', ?, ?),
		('ZERO', 'agy', '/proj/a', 0, 0),
		('NULLS', 'agy', '/proj/a', NULL, NULL),
		('LOW_RAW', 'agy', '/proj/a', 99999999, 99999999)`,
		preSec, preSec+60,
		postSec, postSec+60,
		postEndSec,
		postMS, postMS+60000,
		afterSec, afterSec+60,
	); err != nil {
		t.Fatalf("seed sessions: %v", err)
	}

	postQ, postArgs := ShowQuery(Options{}, cutoff, now)
	postRows, err := SessionsIn(db, postQ, postArgs)
	if err != nil {
		t.Fatalf("SessionsIn(ShowQuery): %v", err)
	}
	var postIDs []string
	for _, s := range postRows {
		postIDs = append(postIDs, s.ID)
	}
	slices.Sort(postIDs)
	wantPost := []string{"POST_END_SEC", "POST_MS", "POST_SEC"}
	if !slices.Equal(postIDs, wantPost) {
		t.Fatalf("ShowQuery matched %v, want %v", postIDs, wantPost)
	}

	preQ, preArgs := beforeCutoffShowQuery(Options{}, cutoff)
	preRows, err := SessionsIn(db, preQ, preArgs)
	if err != nil {
		t.Fatalf("SessionsIn(beforeCutoffShowQuery): %v", err)
	}
	var preIDs []string
	for _, s := range preRows {
		preIDs = append(preIDs, s.ID)
	}
	slices.Sort(preIDs)
	wantPre := []string{"LOW_RAW", "PRE_SEC"}
	if !slices.Equal(preIDs, wantPre) {
		t.Fatalf("beforeCutoffShowQuery matched %v, want %v", preIDs, wantPre)
	}
}
