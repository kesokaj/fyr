package search

import (
	"database/sql"
	"errors"
	"os"
	"strings"

	"github.com/kesokaj/fyr/internal/readledger"
)

// StampPlannedCompact opens dir's project search.db and stamps planned_compact_gen = generation_id
// and planned_compact_at = nowUnix on convID's session_meta row, returning that generation_id.
func StampPlannedCompact(dir, convID string, nowUnix int64) (int, error) {
	st, _, err := openLedgerStore(dir)
	if err != nil {
		return 0, err
	}
	defer st.close()

	id := readledger.NormalizeConvID(convID)
	var genID int
	err = st.withImmediateTx(func() error {
		qErr := st.db.QueryRow(`SELECT generation_id FROM session_meta WHERE conversation_id = ?`, id).Scan(&genID)
		if errors.Is(qErr, sql.ErrNoRows) {
			genID = 0
			_, iErr := st.db.Exec(
				`INSERT INTO session_meta(conversation_id, generation_id, last_transcript_bytes, turn_count, est_tokens, planned_compact_gen, planned_compact_at, updated_at) VALUES (?, 0, 0, 0, 0, 0, ?, ?)`,
				id, nowUnix, nowUnix,
			)
			return iErr
		}
		if qErr != nil {
			return qErr
		}
		_, uErr := st.db.Exec(
			`UPDATE session_meta SET planned_compact_gen = generation_id, planned_compact_at = ?, updated_at = ? WHERE conversation_id = ?`,
			nowUnix, nowUnix, id,
		)
		return uErr
	})
	if err != nil {
		return 0, err
	}
	return genID, nil
}

// HotReadLedgerFiles returns up to limit distinct non-sentinel (start_line >= 0) resolved_path
// values for convID in its current generation, ordered by hit_count DESC, updated_at DESC.
// Returns an empty slice without error when search.db is absent.
func HotReadLedgerFiles(dir, convID string, limit int) ([]string, error) {
	if limit <= 0 {
		return []string{}, nil
	}
	db, ok, err := openCompactStateReadDB(dir)
	if err != nil {
		return nil, err
	}
	if !ok {
		return []string{}, nil
	}
	defer db.Close()

	id := readledger.NormalizeConvID(convID)
	genID, _ := readledger.CurrentGeneration(db, id)
	rows, err := db.Query(
		`SELECT resolved_path FROM read_ledger
		 WHERE conversation_id = ? AND generation_id = ? AND start_line >= 0 AND resolved_path != ''
		 GROUP BY resolved_path
		 ORDER BY MAX(hit_count) DESC, MAX(updated_at) DESC, resolved_path ASC
		 LIMIT ?`,
		id, genID, limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []string{}
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// LatestConversationID returns the most recent conversation_id from session_meta
// (falling back to read_ledger and vet_history), or "" when absent.
func LatestConversationID(dir string) string {
	db, ok, err := openCompactStateReadDB(dir)
	if err != nil || !ok {
		return ""
	}
	defer db.Close()

	if id := latestSessionMetaConvID(db); id != "" {
		return id
	}
	for _, q := range []string{
		`SELECT conversation_id FROM read_ledger WHERE conversation_id != '' ORDER BY updated_at DESC, rowid DESC LIMIT 1`,
		`SELECT conversation_id FROM vet_history WHERE conversation_id != '' ORDER BY created_at DESC, rowid DESC LIMIT 1`,
	} {
		var id string
		if err := db.QueryRow(q).Scan(&id); err == nil && id != "" {
			return id
		}
	}
	return ""
}

func latestSessionMetaConvID(db *sql.DB) string {
	plannedExpr := "0"
	if has, err := tableHasColumn(db, "session_meta", "planned_compact_at"); err == nil && has {
		plannedExpr = "COALESCE(sm.planned_compact_at, 0)"
	}
	q := `SELECT sm.conversation_id FROM session_meta sm
		WHERE sm.conversation_id != ''
		ORDER BY MAX(
			COALESCE((SELECT MAX(vh.created_at) FROM vet_history vh WHERE vh.conversation_id = sm.conversation_id), 0),
			COALESCE((SELECT MAX(rl.updated_at) FROM read_ledger rl WHERE rl.conversation_id = sm.conversation_id), 0),
			` + plannedExpr + `
		) DESC, sm.rowid DESC
		LIMIT 1`
	var id string
	if err := db.QueryRow(q).Scan(&id); err != nil {
		return ""
	}
	return id
}

// SessionLastModel returns session_meta.last_model for convID in dir's search.db,
// or "" when search.db, table, column, or row is absent.
func SessionLastModel(dir, convID string) string {
	return readSessionMetaColumn(dir, convID, "last_model")
}

// SessionAgentRole returns session_meta.agent_role for convID in dir's search.db,
// or "" when search.db, table, column, or row is absent.
func SessionAgentRole(dir, convID string) string {
	return readSessionMetaColumn(dir, convID, "agent_role")
}

func readSessionMetaColumn(dir, convID, col string) string {
	var q string
	switch col {
	case "last_model":
		q = `SELECT COALESCE(last_model, '') FROM session_meta WHERE conversation_id = ?`
	case "agent_role":
		q = `SELECT COALESCE(agent_role, '') FROM session_meta WHERE conversation_id = ?`
	default:
		return ""
	}
	db, ok, err := openCompactStateReadDB(dir)
	if err != nil || !ok {
		return ""
	}
	defer db.Close()

	has, err := tableHasColumn(db, "session_meta", col)
	if err != nil || !has {
		return ""
	}
	var val string
	if err := db.QueryRow(q, readledger.NormalizeConvID(convID)).Scan(&val); err != nil {
		return ""
	}
	return strings.TrimSpace(val)
}

func openCompactStateReadDB(dir string) (*sql.DB, bool, error) {
	if strings.TrimSpace(dir) == "" {
		dir = "."
	}
	root := dir
	if gitRoot, _, ok := findGitRootFast(dir); ok {
		root = gitRoot
	}
	if err := checkScratchNoSymlinks(root); err != nil {
		return nil, false, err
	}
	db, _, err := openReadOnlySearchDB("", root)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return db, true, nil
}
