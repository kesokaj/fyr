package search

import (
	"context"
	"database/sql"

	"github.com/kesokaj/fyr/internal/sqliteutil"
)

// inserter holds the four insert statements, prepared once per reconcile:
// a full build runs some fifty thousand inserts.
type inserter struct{ chunk, ref, sym, symRef *sql.Stmt }

func (s *store) newInserter() (*inserter, error) {
	var in inserter
	var err error
	if in.chunk, err = s.db.Prepare(`INSERT INTO chunks(oid, line, heading, body, tokens) VALUES (?, ?, ?, ?, ?)`); err != nil {
		return nil, err
	}
	if in.ref, err = s.db.Prepare(`INSERT INTO refs(oid, line, target) VALUES (?, ?, ?)`); err != nil {
		in.close()
		return nil, err
	}
	if in.sym, err = s.db.Prepare(`INSERT INTO symbols(oid, name, recv, kind, pkg, start_line, end_line, sig, exported, body_hash) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`); err != nil {
		in.close()
		return nil, err
	}
	if in.symRef, err = s.db.Prepare(`INSERT INTO sym_refs(oid, from_sym, to_pkg, to_name, kind, confidence, weight, line) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`); err != nil {
		in.close()
		return nil, err
	}
	return &in, nil
}

func (in *inserter) close() {
	for _, st := range []*sql.Stmt{in.chunk, in.ref, in.sym, in.symRef} {
		if st != nil {
			st.Close()
		}
	}
}

func (in *inserter) content(e entry, text string) error {
	syms, srefs := extractSymbolsAndRefsForIndex(e.path, text)
	for _, c := range chunkCodeWithSymbols(e.path, text, syms) {
		if _, err := in.chunk.Exec(e.oid, c.Line, c.Heading, c.Body, splitIdentTokens(e.path, c.Heading, c.Body)); err != nil {
			return err
		}
	}
	for _, r := range parseRefs(text) {
		if _, err := in.ref.Exec(e.oid, r.Line, r.Target); err != nil {
			return err
		}
	}
	for _, sy := range syms {
		if _, err := in.sym.Exec(e.oid, sy.Name, sy.Recv, sy.Kind, sy.Pkg, sy.StartLine, sy.EndLine, sy.Sig, sy.Exported, sy.BodyHash); err != nil {
			return err
		}
	}
	for _, sr := range srefs {
		if _, err := in.symRef.Exec(e.oid, sr.FromSym, sr.ToPkg, sr.ToName, sr.Kind, sr.Confidence, sr.Weight, sr.Line); err != nil {
			return err
		}
	}
	return nil
}

// gc drops blobs no project's view references that were last seen more
// than gcAge ago, with everything derived from them (the chunks trigger
// keeps chunks_fts in step), and prunes bounded telemetry and behavioral rows
// according to ADR-005 retention windows.
func (s *store) gc(now int64) error {
	return s.gcCtx(context.Background(), now)
}

func (s *store) gcCtx(ctx context.Context, now int64) error {
	if ctx == nil {
		ctx = context.Background()
	}
	cut := now - gcAge
	old := `SELECT oid FROM blobs WHERE last_seen < ? AND oid NOT IN (SELECT oid FROM files)`
	for _, t := range []string{"chunks", "refs", "symbols", "sym_refs"} {
		if _, err := s.db.ExecContext(ctx, `DELETE FROM `+t+` WHERE oid IN (`+old+`)`, cut); err != nil {
			return err
		}
	}
	telemetryCut := now - gcTelemetryAge
	sentinelCut := now - gcCoActivitySentinelAge
	vetCut := now - gcVetHistoryAge
	sessCut := now - gcSessionMetaAge
	weakCut := now - gcCoActivityWeakAge
	maxCut := now - gcCoActivityMaxAge
	stmts := []struct {
		q    string
		args []any
	}{
		{`DELETE FROM blobs WHERE oid IN (` + old + `)`, []any{cut}},
		{`DELETE FROM read_ledger WHERE updated_at < ?`, []any{telemetryCut}},
		{`DELETE FROM read_ledger WHERE start_line = -2 AND end_line = -2 AND updated_at < ?`, []any{sentinelCut}},
		{`DELETE FROM read_ledger_stats WHERE updated_at < ?`, []any{telemetryCut}},
		{`DELETE FROM watchdog_ring WHERE ts < ?`, []any{telemetryCut}},
		{`DELETE FROM vet_history WHERE created_at < ?`, []any{vetCut}},
		{`DELETE FROM session_meta
WHERE MAX(COALESCE(updated_at, 0), COALESCE(planned_compact_at, 0)) < ?
  AND NOT EXISTS (SELECT 1 FROM read_ledger r WHERE r.conversation_id = session_meta.conversation_id)
  AND NOT EXISTS (SELECT 1 FROM vet_history v WHERE v.conversation_id = session_meta.conversation_id)
  AND NOT EXISTS (SELECT 1 FROM watchdog_ring w WHERE w.conversation_id = session_meta.conversation_id)`, []any{sessCut}},
		{`DELETE FROM co_activity WHERE (updated_at < ? AND count <= 2) OR updated_at < ?`, []any{weakCut, maxCut}},
		{`DELETE FROM co_activity
WHERE file_a = '.agents/scratch' OR file_a GLOB '.agents/scratch/*'
   OR file_b = '.agents/scratch' OR file_b GLOB '.agents/scratch/*'
   OR file_a = '.git' OR file_a GLOB '.git/*'
   OR file_b = '.git' OR file_b GLOB '.git/*'
   OR INSTR('/' || file_a || '/', '/node_modules/') > 0
   OR INSTR('/' || file_b || '/', '/node_modules/') > 0`, nil},
	}
	for _, st := range stmts {
		if _, err := s.db.ExecContext(ctx, st.q, st.args...); err != nil {
			return err
		}
	}
	return nil
}

func boolInt(b bool) int { return sqliteutil.BoolInt(b) }
