package search

import (
	"context"
	"database/sql"
)

func (s *store) migrateFromSchema(v string) error {
	return s.migrateFromSchemaCtx(context.Background(), v)
}

func (s *store) migrateFromSchemaCtx(ctx context.Context, v string) error {
	steps := []struct {
		from, to string
		fn       func() error
	}{
		{"9", "10", s.migrateV9ToV10Tx},
		{"10", "11", s.migrateV10ToV11Tx},
		{"11", "12", s.migrateV11ToV12Tx},
		{"12", "13", s.migrateV12ToV13Tx},
		{"13", "14", s.migrateV13ToV14Tx},
		{"14", "15", s.migrateV14ToV15Tx},
		{"15", "16", s.migrateV15ToV16Tx},
		{"16", "17", s.migrateV16ToV17Tx},
	}
	matched := false
	for _, step := range steps {
		if v != step.from {
			continue
		}
		matched = true
		if err := s.withImmediateTxCtx(ctx, step.fn); err != nil {
			return err
		}
		v = step.to
	}
	if !matched {
		return staleSchemaError{v}
	}
	return nil
}

func (s *store) migrateV9ToV10() error {
	return s.withImmediateTx(s.migrateV9ToV10Tx)
}

func (s *store) migrateV10ToV11() error {
	return s.withImmediateTx(s.migrateV10ToV11Tx)
}

func (s *store) migrateV11ToV12() error {
	return s.withImmediateTx(s.migrateV11ToV12Tx)
}

func (s *store) migrateV12ToV13() error {
	return s.withImmediateTx(s.migrateV12ToV13Tx)
}

func (s *store) migrateV13ToV14() error {
	return s.withImmediateTx(s.migrateV13ToV14Tx)
}

func (s *store) migrateV14ToV15() error {
	return s.withImmediateTx(s.migrateV14ToV15Tx)
}

func (s *store) migrateV15ToV16() error {
	return s.withImmediateTx(s.migrateV15ToV16Tx)
}

func (s *store) migrateV16ToV17() error {
	return s.withImmediateTx(s.migrateV16ToV17Tx)
}

const chunksDeleteTriggerSQL = `CREATE TRIGGER chunks_ad AFTER DELETE ON chunks BEGIN
  INSERT INTO chunks_fts(chunks_fts, rowid, heading, body, tokens) VALUES ('delete', old.id, old.heading, old.body, old.tokens);
END;`

func (s *store) clearDerivedIndexTables() error {
	stmts := []string{
		`DROP TRIGGER IF EXISTS chunks_ad`,
		`INSERT INTO chunks_fts(chunks_fts) VALUES ('delete-all')`,
		`DELETE FROM chunks`,
		chunksDeleteTriggerSQL,
		`DELETE FROM refs`, `DELETE FROM symbols`, `DELETE FROM sym_refs`, `DELETE FROM files`, `DELETE FROM blobs`,
		`DELETE FROM meta WHERE key LIKE 'touched:%' OR key LIKE 'git_warm_sig:%' OR key LIKE 'git_idx_head_sig:%'`,
	}
	for _, st := range stmts {
		if _, err := s.db.Exec(st); err != nil {
			return err
		}
	}
	return nil
}

func (s *store) migrateV9ToV10Tx() error {
	var v string
	if err := s.db.QueryRow(`SELECT value FROM meta WHERE key = 'schema'`).Scan(&v); err != nil {
		return err
	}
	if v == schemaVersion || v == "10" || v == "11" || v == "12" || v == "13" || v == "14" || v == "15" || v == "16" {
		return s.ensureRefsOIDIndex()
	}
	if v != "9" {
		return staleSchemaError{v}
	}
	if err := ensureColumnDefaultZero(s.db, "blobs", "line_count"); err != nil {
		return err
	}
	if err := s.clearDerivedIndexTables(); err != nil {
		return err
	}
	if _, err := s.db.Exec(`UPDATE meta SET value = '10' WHERE key = 'schema'`); err != nil {
		return err
	}
	return s.ensureRefsOIDIndex()
}

func (s *store) migrateV10ToV11Tx() error {
	var v string
	if err := s.db.QueryRow(`SELECT value FROM meta WHERE key = 'schema'`).Scan(&v); err != nil {
		return err
	}
	if v == schemaVersion || v == "11" || v == "12" || v == "13" || v == "14" || v == "15" || v == "16" {
		return s.ensureRefsOIDIndex()
	}
	if v != "10" {
		return staleSchemaError{v}
	}
	for _, col := range []string{"duration_ms", "timed_out", "injected_bytes"} {
		if err := ensureColumnDefaultZero(s.db, "vet_history", col); err != nil {
			return err
		}
	}
	if _, err := s.db.Exec(`UPDATE meta SET value = '11' WHERE key = 'schema'`); err != nil {
		return err
	}
	return s.ensureRefsOIDIndex()
}

func (s *store) migrateV11ToV12Tx() error {
	var v string
	if err := s.db.QueryRow(`SELECT value FROM meta WHERE key = 'schema'`).Scan(&v); err != nil {
		return err
	}
	if v == schemaVersion || v == "12" || v == "13" || v == "14" || v == "15" || v == "16" {
		return s.ensureRefsOIDIndex()
	}
	if v != "11" {
		return staleSchemaError{v}
	}
	for _, col := range []string{"last_invocation_num", "last_checkpoint_offset"} {
		if err := ensureColumnDefaultZero(s.db, "session_meta", col); err != nil {
			return err
		}
	}
	if _, err := s.db.Exec(`UPDATE meta SET value = '12' WHERE key = 'schema'`); err != nil {
		return err
	}
	return s.ensureRefsOIDIndex()
}

func (s *store) migrateV12ToV13Tx() error {
	var v string
	if err := s.db.QueryRow(`SELECT value FROM meta WHERE key = 'schema'`).Scan(&v); err != nil {
		return err
	}
	if v == schemaVersion || v == "13" || v == "14" || v == "15" || v == "16" {
		return s.ensureRefsOIDIndex()
	}
	if v != "12" {
		return staleSchemaError{v}
	}
	cols := []struct {
		name string
		decl string
	}{
		{"target_path", "TEXT DEFAULT ''"},
		{"turn_num", "INT DEFAULT 0"},
		{"completed", "INT DEFAULT 0"},
		{"ts_ms", "INT DEFAULT 0"},
	}
	for _, col := range cols {
		if err := ensureColumnWithDecl(s.db, "watchdog_ring", col.name, col.decl); err != nil {
			return err
		}
	}
	if _, err := s.db.Exec(`UPDATE meta SET value = '13' WHERE key = 'schema'`); err != nil {
		return err
	}
	return s.ensureRefsOIDIndex()
}

func (s *store) migrateV13ToV14Tx() error {
	var v string
	if err := s.db.QueryRow(`SELECT value FROM meta WHERE key = 'schema'`).Scan(&v); err != nil {
		return err
	}
	if v == schemaVersion || v == "14" || v == "15" || v == "16" {
		return s.ensureRefsOIDIndex()
	}
	if v != "13" {
		return staleSchemaError{v}
	}
	for _, col := range []string{"last_reprimed_generation", "last_actual_tokens", "planned_compact_at", "planned_compactions", "emergency_compactions"} {
		if err := ensureColumnDefaultZero(s.db, "session_meta", col); err != nil {
			return err
		}
	}
	for _, col := range []struct {
		name string
		decl string
	}{
		{"last_model", "TEXT DEFAULT ''"},
		{"planned_compact_gen", "INT DEFAULT -1"},
	} {
		if err := ensureColumnWithDecl(s.db, "session_meta", col.name, col.decl); err != nil {
			return err
		}
	}
	if _, err := s.db.Exec(`UPDATE meta SET value = '14' WHERE key = 'schema'`); err != nil {
		return err
	}
	return s.ensureRefsOIDIndex()
}

func (s *store) migrateV14ToV15Tx() error {
	var v string
	if err := s.db.QueryRow(`SELECT value FROM meta WHERE key = 'schema'`).Scan(&v); err != nil {
		return err
	}
	if v == schemaVersion || v == "15" || v == "16" {
		return s.ensureRefsOIDIndex()
	}
	if v != "14" {
		return staleSchemaError{v}
	}
	if err := s.clearDerivedIndexTables(); err != nil {
		return err
	}
	if _, err := s.db.Exec(`UPDATE meta SET value = '15' WHERE key = 'schema'`); err != nil {
		return err
	}
	return s.ensureRefsOIDIndex()
}

func (s *store) migrateV15ToV16Tx() error {
	var v string
	if err := s.db.QueryRow(`SELECT value FROM meta WHERE key = 'schema'`).Scan(&v); err != nil {
		return err
	}
	if v == schemaVersion || v == "16" {
		return s.ensureRefsOIDIndex()
	}
	if v != "15" {
		return staleSchemaError{v}
	}
	if err := ensureColumnDefaultZero(s.db, "session_meta", "updated_at"); err != nil {
		return err
	}
	if _, err := s.db.Exec(`UPDATE meta SET value = '16' WHERE key = 'schema'`); err != nil {
		return err
	}
	return s.ensureRefsOIDIndex()
}

func (s *store) migrateV16ToV17Tx() error {
	var v string
	if err := s.db.QueryRow(`SELECT value FROM meta WHERE key = 'schema'`).Scan(&v); err != nil {
		return err
	}
	if v == schemaVersion {
		return s.ensureRefsOIDIndex()
	}
	if v != "16" {
		return staleSchemaError{v}
	}
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS git_cochange_files(project TEXT NOT NULL, file TEXT NOT NULL, commits INT NOT NULL, last_commit_ts INT NOT NULL, PRIMARY KEY(project, file))`,
		`CREATE TABLE IF NOT EXISTS git_cochange(project TEXT NOT NULL, file_a TEXT NOT NULL, file_b TEXT NOT NULL, co_commits INT NOT NULL, last_commit_ts INT NOT NULL, PRIMARY KEY(project, file_a, file_b))`,
		`CREATE INDEX IF NOT EXISTS git_cochange_a ON git_cochange(project, file_a)`,
		`CREATE INDEX IF NOT EXISTS git_cochange_b ON git_cochange(project, file_b)`,
		`CREATE TABLE IF NOT EXISTS git_cochange_state(project TEXT PRIMARY KEY, last_sha TEXT NOT NULL, updated_at INT NOT NULL)`,
	}
	for _, st := range stmts {
		if _, err := s.db.Exec(st); err != nil {
			return err
		}
	}
	if err := s.clearDerivedIndexTables(); err != nil {
		return err
	}
	if _, err := s.db.Exec(`UPDATE meta SET value = '17' WHERE key = 'schema'`); err != nil {
		return err
	}
	return s.ensureRefsOIDIndex()
}

func ensureColumnDefaultZero(db *sql.DB, table, col string) error {
	return ensureColumnWithDecl(db, table, col, "INT DEFAULT 0")
}

func ensureColumnWithDecl(db *sql.DB, table, col, decl string) error {
	has, err := tableHasColumn(db, table, col)
	if err != nil || has {
		return err
	}
	_, err = db.Exec(`ALTER TABLE ` + table + ` ADD COLUMN ` + col + ` ` + decl)
	return err
}

func tableHasColumn(db *sql.DB, table, col string) (bool, error) {
	rows, err := db.Query(`PRAGMA table_info(` + table + `)`)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var cid, notnull, pk int
		var name, ctype string
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			return false, err
		}
		if name == col {
			return true, nil
		}
	}
	return false, rows.Err()
}
