package state

import (
	"database/sql"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/brain"
	"github.com/kesokaj/fyr/internal/metrics"
	"github.com/kesokaj/fyr/internal/redact"
	"github.com/kesokaj/fyr/internal/trail"
)

const (
	migRoundTripRepoID    = "git:github.com/org/state-mig"
	migMetricsProjectRoot = "/workspace/state-mig"
)

type migV6Record struct {
	scope, repoID, id, kind, status, date, title, body, project, provenance, memoryKind string
	validity                                                                            float64
}

func TestMigratedBrainAndMetricsStateBundleDoubleImport(t *testing.T) {
	t.Parallel()
	if metrics.SchemaVersion() < MaxMetricsSchema {
		t.Fatalf("metrics.SchemaVersion() = %d, want >= %d", metrics.SchemaVersion(), MaxMetricsSchema)
	}

	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	srcHome := t.TempDir()
	srcRepo := initGitRepo(t, "https://github.com/org/state-mig.git")
	if got := brain.ResolveRepoID(srcRepo); got != migRoundTripRepoID {
		t.Fatalf("ResolveRepoID = %q, want %q", got, migRoundTripRepoID)
	}

	seedV6BrainDB(t, srcHome, srcRepo, now)
	seedV16MetricsDB(t, srcHome, now)
	assertSourceMigrationV6V16ToCurrent(t, srcHome, srcRepo, now)

	bundleDir := t.TempDir()
	noMemZip := filepath.Join(bundleDir, "no-memory.zip")
	assertNoMemoryExportExcludesPrivateData(t, srcHome, srcRepo, noMemZip, now)

	fullZip := filepath.Join(bundleDir, "with-memory.zip")
	assertFullMemoryExportBundle(t, srcHome, srcRepo, fullZip, now)

	assertImportWithoutMemoryExcludesPrivateRows(t, fullZip)
	assertFreshDestDoubleImportIdempotent(t, fullZip)
	assertMigratedSourceSelfReimportIdempotent(t, srcHome, srcRepo, fullZip)
}

func seedV6BrainDB(t *testing.T, home, scope string, now time.Time) {
	t.Helper()
	p := brain.Path(home)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatalf("mkdir brain dir: %v", err)
	}
	db, err := sql.Open("sqlite", "file:"+p)
	if err != nil {
		t.Fatalf("sql.Open v6 brain: %v", err)
	}
	defer db.Close()

	for i, ddl := range brainV6DDL() {
		if _, err := db.Exec(ddl); err != nil {
			t.Fatalf("brain v6 ddl[%d]: %v", i+1, err)
		}
	}
	if _, err := db.Exec(`PRAGMA user_version = 6`); err != nil {
		t.Fatalf("set brain user_version=6: %v", err)
	}
	if _, err := db.Exec(`SELECT count(*) FROM activity_log`); err == nil {
		t.Fatalf("v6 brain fixture unexpectedly has activity_log table")
	}

	ts := now.UTC().Format(time.RFC3339)
	for _, r := range brainV6FixtureRecords(scope) {
		if _, err := db.Exec(`INSERT INTO records(scope, repo_id, id, kind, status, date, title, body, project, provenance, memory_kind, validity, verified_at, updated)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			r.scope, r.repoID, r.id, r.kind, r.status, r.date, r.title, r.body, r.project, r.provenance, r.memoryKind, r.validity, ts, ts); err != nil {
			t.Fatalf("seed v6 brain record %s: %v", r.id, err)
		}
	}
	insertV6BrainSIMRows(t, db, ts)
}

func brainV6DDL() []string {
	return []string{
		`CREATE TABLE records(rid INTEGER PRIMARY KEY, scope TEXT NOT NULL, id TEXT NOT NULL, kind TEXT NOT NULL, status TEXT NOT NULL, date TEXT NOT NULL, title TEXT NOT NULL, body TEXT NOT NULL, project TEXT NOT NULL DEFAULT '', updated TEXT NOT NULL, UNIQUE(scope, id));
		CREATE INDEX records_kind ON records(scope, kind);
		CREATE VIRTUAL TABLE records_fts USING fts5(title, body, content='records', content_rowid='rid', ` + "token" + `ize='porter unicode61');
		CREATE TRIGGER records_ai AFTER INSERT ON records BEGIN INSERT INTO records_fts(rowid, title, body) VALUES (new.rid, new.title, new.body); END;
		CREATE TRIGGER records_ad AFTER DELETE ON records BEGIN INSERT INTO records_fts(records_fts, rowid, title, body) VALUES ('delete', old.rid, old.title, old.body); END;
		CREATE TRIGGER records_au AFTER UPDATE ON records BEGIN INSERT INTO records_fts(records_fts, rowid, title, body) VALUES ('delete', old.rid, old.title, old.body); INSERT INTO records_fts(rowid, title, body) VALUES (new.rid, new.title, new.body); END;
		CREATE TABLE meta(scope TEXT PRIMARY KEY, export_sha TEXT, last_dream TEXT);`,
		`ALTER TABLE records ADD COLUMN provenance TEXT NOT NULL DEFAULT '';`,
		`ALTER TABLE records ADD COLUMN memory_kind TEXT NOT NULL DEFAULT '';
		ALTER TABLE records ADD COLUMN validity REAL NOT NULL DEFAULT 1.0;
		ALTER TABLE records ADD COLUMN verified_at TEXT NOT NULL DEFAULT '';
		ALTER TABLE records ADD COLUMN evidence_count INTEGER NOT NULL DEFAULT 0;
		ALTER TABLE records ADD COLUMN source_sessions TEXT NOT NULL DEFAULT '';`,
		`ALTER TABLE records ADD COLUMN repo_id TEXT NOT NULL DEFAULT '';
		ALTER TABLE meta ADD COLUMN repo_id TEXT NOT NULL DEFAULT '';
		CREATE INDEX IF NOT EXISTS records_repo_id ON records(repo_id);`,
		`CREATE TABLE sim_problems(pid INTEGER PRIMARY KEY, id TEXT NOT NULL UNIQUE, root_cause TEXT NOT NULL, norm_root_cause TEXT NOT NULL, mechanism_class TEXT NOT NULL DEFAULT '', signal_id TEXT NOT NULL DEFAULT '', target_paths TEXT NOT NULL DEFAULT '', status TEXT NOT NULL DEFAULT 'active', provenance TEXT NOT NULL DEFAULT 'derived', opened_at TEXT NOT NULL, updated_at TEXT NOT NULL, opened_harness TEXT NOT NULL DEFAULT '', opened_model TEXT NOT NULL DEFAULT '');
		CREATE TABLE sim_aliases(old_id TEXT PRIMARY KEY, target_id TEXT NOT NULL, merged_at TEXT NOT NULL);
		CREATE TABLE sim_attempts(id INTEGER PRIMARY KEY AUTOINCREMENT, problem_id TEXT NOT NULL, source_kind TEXT NOT NULL, proposal_id TEXT NOT NULL DEFAULT '', commit_sha TEXT NOT NULL DEFAULT '', parent_sha TEXT NOT NULL DEFAULT '', harness_version TEXT NOT NULL DEFAULT '', proposer_model TEXT NOT NULL DEFAULT '', policy_model TEXT NOT NULL DEFAULT '', project_scope TEXT NOT NULL DEFAULT '', files_json TEXT NOT NULL DEFAULT '[]', what TEXT NOT NULL, predicted_rows TEXT NOT NULL DEFAULT '[]', predicted_signals TEXT NOT NULL DEFAULT '[]', eval_verdict TEXT NOT NULL DEFAULT 'none', fixed_rows TEXT NOT NULL DEFAULT '[]', missed_rows TEXT NOT NULL DEFAULT '[]', regressed_rows TEXT NOT NULL DEFAULT '[]', eval_passed INTEGER NOT NULL DEFAULT 0, eval_total INTEGER NOT NULL DEFAULT 0, field_status TEXT NOT NULL DEFAULT 'n/a', field_metric TEXT NOT NULL DEFAULT '', field_baseline REAL, field_observed REAL, field_models_json TEXT NOT NULL DEFAULT '[]', provenance TEXT NOT NULL DEFAULT 'derived', created_at TEXT NOT NULL, updated_at TEXT NOT NULL);
		CREATE INDEX sim_attempts_problem ON sim_attempts(problem_id, created_at DESC);
		CREATE INDEX sim_problems_signal ON sim_problems(signal_id);
		CREATE VIRTUAL TABLE sim_fts USING fts5(root_cause, target_paths, content='sim_problems', content_rowid='pid', ` + "token" + `ize='porter unicode61');
		CREATE TRIGGER sim_problems_ai AFTER INSERT ON sim_problems BEGIN INSERT INTO sim_fts(rowid, root_cause, target_paths) VALUES (new.pid, new.root_cause, new.target_paths); END;
		CREATE TRIGGER sim_problems_ad AFTER DELETE ON sim_problems BEGIN INSERT INTO sim_fts(sim_fts, rowid, root_cause, target_paths) VALUES ('delete', old.pid, old.root_cause, old.target_paths); END;
		CREATE TRIGGER sim_problems_au AFTER UPDATE ON sim_problems BEGIN INSERT INTO sim_fts(sim_fts, rowid, root_cause, target_paths) VALUES ('delete', old.pid, old.root_cause, old.target_paths); INSERT INTO sim_fts(rowid, root_cause, target_paths) VALUES (new.pid, new.root_cause, new.target_paths); END;`,
		`ALTER TABLE sim_attempts ADD COLUMN cue TEXT NOT NULL DEFAULT '';
		ALTER TABLE sim_attempts ADD COLUMN attribution TEXT NOT NULL DEFAULT '';
		ALTER TABLE sim_attempts ADD COLUMN diff_sig TEXT NOT NULL DEFAULT '';`,
	}
}

func brainV6FixtureRecords(scope string) []migV6Record {
	const d = "2026-12-20"
	return []migV6Record{
		{scope, migRoundTripRepoID, "PLAN-2026-12-20-1000-v6-rollout", "plan", "open", d, "V6 rollout plan", "- [ ] ship v7 migration", "", "", "", 1.0},
		{scope, migRoundTripRepoID, "ADR-001", "adr", "accepted", d, "Store activity log in SQLite", "Decided to move activity log to brain.db.", "", "", "", 1.0},
		{scope, migRoundTripRepoID, "BUG-001", "bug", "graduated", d, "Legacy v6 export edge case", "Pinned by state bundle round-trip test.", "", "", "", 1.0},
		{scope, migRoundTripRepoID, "HANDOFF-2026-12-20-1200-v6-close", "handoff", "", d, "V6 handoff checkpoint", "All v6 checks green.", "", "", "", 1.0},
		{scope, migRoundTripRepoID, "SPEC-demo-contract", "spec", "current", d, "Demo surface contract", "## Invariants\nTrail stays portable across migrations.", "", "", "", 1.0},
		{scope, migRoundTripRepoID, "TEST-2026-12-20-1100-v6-verify", "testing", "closed", d, "V6 verification report", "PASS across unit suite.", "", "", "", 1.0},
		{scope, migRoundTripRepoID, "CHANGE-2026-12-20-1300-v6-release", "change", "closed", d, "V6 release notes", "Shipped v6 schema.", "", "", "", 1.0},
		// Non-trail records: project memory, global proposal, global memory, global feedback.
		{scope, migRoundTripRepoID, "MEMORY-project-rule", "memory", "closed", d, "Project local rule", "type: procedural\n\nKeep private project memory out of default export.", "", "operator", "procedural", 1.0},
		{"", migRoundTripRepoID, "PROPOSAL-2026-12-20-1400-tighten-skill", "proposal", "queued", d, "Tighten skill phrasing", "Target: harness\nPrivate global proposal body.", scope, "", "", 1.0},
		{"", "", "MEMORY-global-pref", "memory", "closed", d, "Global operator preference", "type: semantic\n\nPrivate global memory body.", "", "derived", "semantic", 0.55},
		{"", migRoundTripRepoID, "FEEDBACK-2026-12-20-1410-concise", "feedback", "closed", d, "Keep replies concise", "Private global feedback body.", scope, "operator", "", 1.0},
	}
}

func insertV6BrainSIMRows(t *testing.T, db *sql.DB, ts string) {
	t.Helper()
	stmts := []struct {
		q    string
		args []any
	}{
		{
			`INSERT INTO sim_problems(id, root_cause, norm_root_cause, mechanism_class, signal_id, status, provenance, opened_at, updated_at)
			 VALUES ('SIM-P001', 'v6 sim root cause', 'v6 sim root cause', 'prompt_guidance', 'sig:global:v6_mig', 'active', 'derived', ?, ?)`,
			[]any{ts, ts},
		},
		{
			`INSERT INTO sim_problems(id, root_cause, norm_root_cause, mechanism_class, signal_id, status, provenance, opened_at, updated_at)
			 VALUES ('SIM-P002', 'v6 sim duplicate root cause', 'v6 sim duplicate root cause', 'prompt_guidance', 'sig:global:v6_mig', 'merged', 'derived', ?, ?)`,
			[]any{ts, ts},
		},
		{
			`INSERT INTO sim_aliases(old_id, target_id, merged_at) VALUES ('SIM-P002', 'SIM-P001', ?)`,
			[]any{ts},
		},
		{
			`INSERT INTO sim_attempts(problem_id, source_kind, proposal_id, commit_sha, harness_version, proposer_model, policy_model, project_scope, what, eval_verdict, eval_passed, eval_total, field_status, field_metric, field_baseline, field_observed, provenance, created_at, updated_at, cue, attribution, diff_sig)
			 VALUES ('SIM-P001', 'auto_harness_edit', 'PROPOSAL-2026-12-20-1400-tighten-skill', 'abcdef1234567', 'v11.9.0', 'gemini-4-neon-xhigh', 'gemini-4-neon-xhigh', ?, 'refine prompt', 'kept', 2, 2, 'recovered', 'v6_mig', 0.40, 0.10, 'derived', ?, ?, 'cue-v6', 'isolated', 'sig-v6')`,
			[]any{migRoundTripRepoID, ts, ts},
		},
		{
			`INSERT INTO sim_attempts(problem_id, source_kind, proposal_id, commit_sha, what, eval_verdict, field_status, provenance, created_at, updated_at)
			 VALUES ('SIM-P001', 'auto_distill', 'PROPOSAL-2026-12-20-1405-alt', '1234567abcdef', 'alt wording', 'not_kept', 'n/a', 'derived', ?, ?)`,
			[]any{ts, ts},
		},
	}
	for i, s := range stmts {
		if _, err := db.Exec(s.q, s.args...); err != nil {
			t.Fatalf("seed v6 sim stmt[%d]: %v", i, err)
		}
	}
}

func seedV16MetricsDB(t *testing.T, home string, now time.Time) {
	t.Helper()
	p := metrics.Path(home)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatalf("mkdir metrics dir: %v", err)
	}
	db, err := sql.Open("sqlite", "file:"+p)
	if err != nil {
		t.Fatalf("sql.Open v16 metrics: %v", err)
	}
	defer db.Close()

	if _, err := db.Exec(`CREATE TABLE meta(key TEXT PRIMARY KEY, value TEXT)`); err != nil {
		t.Fatalf("create meta: %v", err)
	}
	for i, ddl := range metricsV16DDL() {
		if _, err := db.Exec(ddl); err != nil {
			t.Fatalf("metrics v16 ddl[%d]: %v", i+1, err)
		}
	}
	for _, kv := range [][2]string{{"schema", "16"}, {"salt", "v16statesalt0001"}} {
		if _, err := db.Exec(`INSERT INTO meta(key, value) VALUES (?, ?)`, kv[0], kv[1]); err != nil {
			t.Fatalf("seed meta %s: %v", kv[0], err)
		}
	}
	if _, err := db.Exec(`SELECT failure_cause FROM judge_verdicts`); err == nil {
		t.Fatalf("v16 metrics fixture unexpectedly has failure_cause column")
	}
	insertV16MetricsRows(t, db, now)
}

func metricsV16DDL() []string {
	return []string{
		`CREATE TABLE sessions(id TEXT PRIMARY KEY, vendor TEXT, project_root TEXT, parent_id TEXT, agent_type TEXT, model TEXT, label TEXT, outcome TEXT, started_at INTEGER, ended_at INTEGER, cost_usd REAL, duration_ms INTEGER);
		CREATE TABLE steps(session_id TEXT, ext_id TEXT, ts INTEGER, kind TEXT, tool TEXT, skill TEXT, target_kind TEXT, is_error INTEGER, denied INTEGER, tok_in INTEGER, tok_out INTEGER, cache_read INTEGER, cache_write INTEGER, cmd_hash TEXT, PRIMARY KEY(session_id, ext_id));
		CREATE INDEX steps_ts ON steps(session_id, ts);
		CREATE TABLE step_verbs(session_id TEXT, ext_id TEXT, n INTEGER, verb TEXT, PRIMARY KEY(session_id, ext_id, n));
		CREATE TABLE events(session_id TEXT, ts INTEGER, kind TEXT, ref TEXT, value TEXT, PRIMARY KEY(session_id, kind, ref));
		CREATE TABLE ingest_state(source TEXT PRIMARY KEY, size INTEGER, mtime INTEGER, offset INTEGER);`,
		`ALTER TABLE steps ADD COLUMN context INTEGER;`,
		`CREATE TABLE trials(run TEXT PRIMARY KEY, label TEXT NOT NULL, row_version INTEGER, kind TEXT, cluster TEXT, expect TEXT, harness TEXT NOT NULL, cli TEXT, status TEXT NOT NULL, cause TEXT NOT NULL, started_at INTEGER NOT NULL, seconds INTEGER NOT NULL, session_seconds INTEGER);
		ALTER TABLE sessions ADD COLUMN run TEXT;`,
		`ALTER TABLE steps ADD COLUMN started_ms INTEGER; ALTER TABLE steps ADD COLUMN ended_ms INTEGER; ALTER TABLE steps ADD COLUMN wait_ms INTEGER;
		ALTER TABLE trials ADD COLUMN setup_seconds INTEGER; ALTER TABLE trials ADD COLUMN check_seconds INTEGER;`,
		`CREATE TABLE turn_vets(project_root TEXT NOT NULL, conversation_id TEXT NOT NULL, turn_num INTEGER NOT NULL, intent TEXT NOT NULL, gate TEXT NOT NULL, score INTEGER NOT NULL, bypassed INTEGER NOT NULL DEFAULT 0, skills_count INTEGER NOT NULL DEFAULT 0, pivots_count INTEGER NOT NULL DEFAULT 0, ledger_saved INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL, PRIMARY KEY(project_root, conversation_id, turn_num));
		CREATE TABLE work_waves(stamp TEXT NOT NULL, worker TEXT NOT NULL, project_root TEXT NOT NULL DEFAULT '', state TEXT NOT NULL, model TEXT NOT NULL DEFAULT '', step_count INTEGER NOT NULL DEFAULT 0, commits INTEGER NOT NULL DEFAULT 0, base_check TEXT NOT NULL DEFAULT '', judge_model TEXT NOT NULL DEFAULT '', judge_verdict TEXT NOT NULL DEFAULT '', updated_at INTEGER NOT NULL DEFAULT 0, setup_s INTEGER NOT NULL DEFAULT 0, agy_s INTEGER NOT NULL DEFAULT 0, check_s INTEGER NOT NULL DEFAULT 0, PRIMARY KEY(stamp, worker));`,
		`CREATE TABLE session_ratings(session_id TEXT PRIMARY KEY, project_root TEXT NOT NULL DEFAULT '', evaluated_at INTEGER NOT NULL, outcome_score INTEGER NOT NULL, token_efficiency INTEGER NOT NULL, plan_alignment TEXT NOT NULL, skill_action TEXT NOT NULL, target_skill TEXT NOT NULL DEFAULT '', summary TEXT NOT NULL DEFAULT '');
		CREATE INDEX session_ratings_eval ON session_ratings(evaluated_at);`,
		`CREATE TABLE judge_verdicts(id INTEGER PRIMARY KEY AUTOINCREMENT, ts INTEGER NOT NULL, project_root TEXT NOT NULL DEFAULT '', target TEXT NOT NULL DEFAULT '', model TEXT NOT NULL, fallback_reason TEXT NOT NULL DEFAULT '', criterion_hash TEXT NOT NULL, verdict TEXT NOT NULL);
		CREATE INDEX judge_verdicts_ts ON judge_verdicts(ts);`,
		`CREATE TABLE background_runs(id INTEGER PRIMARY KEY, ts INTEGER NOT NULL, kind TEXT NOT NULL, outcome TEXT NOT NULL, duration_ms INTEGER NOT NULL, projects_checked INTEGER NOT NULL DEFAULT 0, proposals_written INTEGER NOT NULL DEFAULT 0, ratings_written INTEGER NOT NULL DEFAULT 0, worker_ran INTEGER NOT NULL DEFAULT 0, applied INTEGER NOT NULL DEFAULT 0);
		CREATE INDEX background_runs_ts ON background_runs(ts);`,
		`ALTER TABLE sessions ADD COLUMN repo_id TEXT NOT NULL DEFAULT ''; ALTER TABLE judge_verdicts ADD COLUMN repo_id TEXT NOT NULL DEFAULT ''; ALTER TABLE judge_verdicts ADD COLUMN worker_model TEXT NOT NULL DEFAULT ''; ALTER TABLE judge_verdicts ADD COLUMN worker_session_id TEXT NOT NULL DEFAULT '';
		ALTER TABLE turn_vets ADD COLUMN repo_id TEXT NOT NULL DEFAULT ''; ALTER TABLE turn_vets ADD COLUMN directive TEXT NOT NULL DEFAULT ''; ALTER TABLE turn_vets ADD COLUMN subtask_count INTEGER NOT NULL DEFAULT 0; ALTER TABLE turn_vets ADD COLUMN duration_ms INTEGER NOT NULL DEFAULT 0; ALTER TABLE turn_vets ADD COLUMN timed_out INTEGER NOT NULL DEFAULT 0; ALTER TABLE turn_vets ADD COLUMN injected_bytes INTEGER NOT NULL DEFAULT 0; ALTER TABLE turn_vets ADD COLUMN pivots_used_count INTEGER NOT NULL DEFAULT 0; ALTER TABLE turn_vets ADD COLUMN skills_loaded_count INTEGER NOT NULL DEFAULT 0;
		ALTER TABLE session_ratings ADD COLUMN repo_id TEXT NOT NULL DEFAULT ''; CREATE INDEX IF NOT EXISTS sessions_repo_id ON sessions(repo_id);`,
		`CREATE TABLE daily_digests(day TEXT PRIMARY KEY, verdict TEXT NOT NULL, kpi_json TEXT NOT NULL, ast_json TEXT NOT NULL, preinv_json TEXT NOT NULL, actions_json TEXT NOT NULL, created_at INTEGER NOT NULL); CREATE INDEX daily_digests_created ON daily_digests(created_at);`,
		`ALTER TABLE trials ADD COLUMN policy_model TEXT NOT NULL DEFAULT '';`,
		`ALTER TABLE background_runs ADD COLUMN halt_reason TEXT NOT NULL DEFAULT ''; ALTER TABLE turn_vets ADD COLUMN suggested_skills TEXT NOT NULL DEFAULT ''; ALTER TABLE trials ADD COLUMN skill TEXT NOT NULL DEFAULT ''; ALTER TABLE trials ADD COLUMN arm TEXT NOT NULL DEFAULT ''; ALTER TABLE trials ADD COLUMN tokens INTEGER NOT NULL DEFAULT 0; ALTER TABLE trials ADD COLUMN defects INTEGER NOT NULL DEFAULT 0;
		CREATE TABLE orchestration_runs(id TEXT PRIMARY KEY, ts TEXT NOT NULL, kind TEXT NOT NULL, project_root TEXT NOT NULL DEFAULT '', repo_id TEXT NOT NULL DEFAULT '', status TEXT NOT NULL, halt_code TEXT NOT NULL DEFAULT '', units INTEGER NOT NULL DEFAULT 0, defect_rounds INTEGER NOT NULL DEFAULT 0, passed INTEGER NOT NULL DEFAULT 0, failed INTEGER NOT NULL DEFAULT 0, duration_ms INTEGER NOT NULL DEFAULT 0, worker_model TEXT NOT NULL DEFAULT '', judge_model TEXT NOT NULL DEFAULT '', verdict TEXT NOT NULL DEFAULT '');
		CREATE INDEX orchestration_runs_ts ON orchestration_runs(ts); CREATE INDEX orchestration_runs_kind_ts ON orchestration_runs(kind, ts);`,
		`ALTER TABLE judge_verdicts ADD COLUMN panel_id TEXT NOT NULL DEFAULT ''; ALTER TABLE judge_verdicts ADD COLUMN panel_round INTEGER NOT NULL DEFAULT 0; ALTER TABLE judge_verdicts ADD COLUMN panel_seat INTEGER NOT NULL DEFAULT 0; ALTER TABLE judge_verdicts ADD COLUMN consensus_policy TEXT NOT NULL DEFAULT ''; ALTER TABLE judge_verdicts ADD COLUMN row_kind TEXT NOT NULL DEFAULT 'single'; CREATE INDEX IF NOT EXISTS judge_verdicts_panel_id ON judge_verdicts(panel_id);`,
		`ALTER TABLE trials ADD COLUMN skill_loaded INTEGER NOT NULL DEFAULT -1; ALTER TABLE background_runs ADD COLUMN kickoff_bytes INTEGER NOT NULL DEFAULT 0; ALTER TABLE background_runs ADD COLUMN evidence_dropped INTEGER NOT NULL DEFAULT 0; ALTER TABLE background_runs ADD COLUMN drafts_invalid INTEGER NOT NULL DEFAULT 0; ALTER TABLE background_runs ADD COLUMN eval_sessions_saved INTEGER NOT NULL DEFAULT 0; ALTER TABLE background_runs ADD COLUMN dup_short_circuits INTEGER NOT NULL DEFAULT 0;`,
	}
}

func insertV16MetricsRows(t *testing.T, db *sql.DB, now time.Time) {
	t.Helper()
	ts := now.UnixMilli()
	iso := now.UTC().Format(time.RFC3339)
	stmts := []struct {
		q    string
		args []any
	}{
		{`INSERT INTO sessions(id, vendor, project_root, repo_id, model, outcome, run, started_at, ended_at) VALUES ('sess-v16-1', 'agy', ?, ?, 'gemini-4-neon-high', 'pass', 'eval/v16-mig/1', ?, ?)`, []any{migMetricsProjectRoot, migRoundTripRepoID, ts, ts + 5000}},
		{`INSERT INTO steps(session_id, ext_id, ts, kind, tool, skill, tok_in, cmd_hash) VALUES ('sess-v16-1', 'sess-v16-1:1', ?, 'tool', 'read_file', 'golang', 420, 'deadbeef00001111')`, []any{ts + 100}},
		{`INSERT INTO steps(session_id, ext_id, ts, kind, tool, skill, tok_in, cmd_hash) VALUES ('sess-v16-1', 'sess-v16-1:2', ?, 'tool', 'run_command', 'golang', 640, 'deadbeef00002222')`, []any{ts + 200}},
		{`INSERT INTO events(session_id, ts, kind, ref, value) VALUES ('sess-v16-1', ?, 'commit', 'abc1234', 'ok')`, []any{ts + 300}},
		{`INSERT INTO trials(run, label, harness, status, cause, started_at, seconds, policy_model, skill, arm, tokens, defects, skill_loaded) VALUES ('eval/v16-mig/1', 'eval=v16-mig', 'v11.9.0', 'pass', '', ?, 9, 'gemini-4-neon-xhigh', 'golang', 'treatment', 9800, 0, 1)`, []any{ts + 350}},
		{`INSERT INTO turn_vets(project_root, repo_id, conversation_id, turn_num, intent, gate, score, suggested_skills, created_at) VALUES (?, ?, 'conv-v16-1', 1, 'TASK', 'PROCEED', 95, 'golang', ?)`, []any{migMetricsProjectRoot, migRoundTripRepoID, ts + 360}},
		{`INSERT INTO session_ratings(session_id, project_root, repo_id, evaluated_at, outcome_score, token_efficiency, plan_alignment, skill_action, summary) VALUES ('sess-v16-1', ?, ?, ?, 5, 4, 'matched', 'none', 'Clean v16 session')`, []any{migMetricsProjectRoot, migRoundTripRepoID, ts + 370}},
		{`INSERT INTO judge_verdicts(ts, project_root, repo_id, target, model, worker_model, worker_session_id, fallback_reason, criterion_hash, verdict, row_kind) VALUES (?, ?, ?, 'work/v16-err', 'claude-opus-5-5-high', 'gemini-4-neon-high', 'sess-v16-1', '', 'hash-v16-err', 'ERROR', 'single')`, []any{ts + 400, migMetricsProjectRoot, migRoundTripRepoID}},
		{`INSERT INTO judge_verdicts(ts, project_root, repo_id, target, model, worker_model, worker_session_id, fallback_reason, criterion_hash, verdict, row_kind) VALUES (?, ?, ?, 'work/v16-fail', 'claude-opus-5-5-high', 'gemini-4-neon-high', 'sess-v16-1', '', 'hash-v16-fail', 'FAIL', 'single')`, []any{ts + 500, migMetricsProjectRoot, migRoundTripRepoID}},
		{`INSERT INTO judge_verdicts(ts, project_root, repo_id, target, model, worker_model, worker_session_id, fallback_reason, criterion_hash, verdict, row_kind) VALUES (?, ?, ?, 'work/v16-ok', 'claude-opus-5-5-high', 'gemini-4-neon-high', 'sess-v16-1', '', 'hash-v16-ok', 'PASS', 'single')`, []any{ts + 600, migMetricsProjectRoot, migRoundTripRepoID}},
		{`INSERT INTO background_runs(ts, kind, outcome, halt_reason, duration_ms, projects_checked, kickoff_bytes, dup_short_circuits) VALUES (?, 'auto', 'halted', 'BUDGET_FLOOR', 750, 1, 2048, 2)`, []any{ts + 700}},
		{`INSERT INTO orchestration_runs(id, ts, kind, project_root, repo_id, status, units, passed, failed, duration_ms, worker_model, judge_model, verdict) VALUES ('orch-v16-1', ?, 'swarm', ?, ?, 'COMPLETE', 2, 2, 0, 14000, 'gemini-4-neon-high', 'claude-opus-5-5-high', 'PASS')`, []any{iso, migMetricsProjectRoot, migRoundTripRepoID}},
	}
	for i, s := range stmts {
		if _, err := db.Exec(s.q, s.args...); err != nil {
			t.Fatalf("seed v16 metrics stmt[%d]: %v", i, err)
		}
	}
}

func assertSourceMigrationV6V16ToCurrent(t *testing.T, srcHome, srcRepo string, now time.Time) {
	t.Helper()
	bOpts := brain.Options{Home: srcHome, Dir: srcRepo, Now: func() time.Time { return now }}
	ins, err := brain.AppendActivityLog(bOpts, trail.LogEntry{
		Tag: "session", Summary: "migrated v6 store to v7", ID: "HANDOFF-2026-12-20-1200-v6-close",
	})
	if err != nil || !ins {
		t.Fatalf("brain v6->v7 AppendActivityLog = (%v, %v), want (true, nil)", ins, err)
	}
	assertBrainTableCounts(t, srcHome, MaxBrainSchema, map[string]int{
		"records": 11, "sim_problems": 2, "sim_attempts": 2, "sim_aliases": 1, "activity_log": 1,
	})

	ms, err := metrics.Open(metrics.Path(srcHome))
	if err != nil {
		t.Fatalf("metrics v16->v17 Open: %v", err)
	}
	defer ms.Close()
	assertMetricsTableCounts(t, srcHome, MaxMetricsSchema, expectedMetricsCounts())
	assertVerdictCauses(t, ms, map[string][2]string{
		"hash-v16-err":  {"ERROR", ""},
		"hash-v16-fail": {"FAIL", ""},
		"hash-v16-ok":   {"PASS", ""},
	})
}

func assertNoMemoryExportExcludesPrivateData(t *testing.T, srcHome, srcRepo, outZip string, now time.Time) {
	t.Helper()
	res, err := Export(ExportOptions{
		Home: srcHome, Dir: srcRepo, OutPath: outZip, IncludeMemory: false,
		FyrVersion: "v12.0.1-test", Now: func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("Export(IncludeMemory=false): %v", err)
	}
	m := res.Manifest
	if m.BrainSchema != MaxBrainSchema || m.MetricsSchema != MaxMetricsSchema || m.IncludeMemory || m.IncludeSIM {
		t.Fatalf("unexpected no-memory manifest header: %+v", m)
	}
	if m.Counts.BrainRecords != 7 || m.Counts.MetricsRows != 12 || m.Counts.SIMProblems != 0 || m.Counts.SIMAttempts != 0 || m.Counts.SIMAliases != 0 {
		t.Fatalf("unexpected no-memory manifest counts: %+v", m.Counts)
	}
	for _, forbidden := range []string{"memory", "proposal", "feedback"} {
		if slices.Contains(m.RecordClasses, forbidden) {
			t.Errorf("no-memory export leaked class %q in %v", forbidden, m.RecordClasses)
		}
	}
	if data, _, count := readZipEntry(t, outZip, SIMLedgerEntry); count != 3 || data != nil {
		t.Fatalf("no-memory zip entries=%d sim=%v, want 3 and nil", count, data)
	}
	brainRaw, _, _ := readZipEntry(t, outZip, BrainRecordsEntry)
	for _, leak := range []string{
		"MEMORY-project-rule", "MEMORY-global-pref", "PROPOSAL-2026-12-20-1400-tighten-skill",
		"FEEDBACK-2026-12-20-1410-concise", "SIM-P001", "migrated v6 store to v7", srcRepo,
	} {
		if strings.Contains(string(brainRaw), leak) {
			t.Errorf("no-memory brain_records.ndjson leaked %q", leak)
		}
	}
	assertMetricsNDJSONNoLeaks(t, outZip, srcRepo)
}

func assertFullMemoryExportBundle(t *testing.T, srcHome, srcRepo, outZip string, now time.Time) {
	t.Helper()
	res, err := Export(ExportOptions{
		Home: srcHome, Dir: srcRepo, OutPath: outZip, IncludeMemory: true,
		FyrVersion: "v12.0.1-test", Now: func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("Export(IncludeMemory=true): %v", err)
	}
	m := res.Manifest
	if m.BrainSchema != MaxBrainSchema || m.MetricsSchema != MaxMetricsSchema || !m.IncludeMemory || !m.IncludeSIM {
		t.Fatalf("unexpected full manifest header: %+v", m)
	}
	if m.Counts.BrainRecords != 11 || m.Counts.SIMProblems != 2 || m.Counts.SIMAttempts != 2 || m.Counts.SIMAliases != 1 || m.Counts.MetricsRows != 12 {
		t.Fatalf("unexpected full manifest counts: %+v", m.Counts)
	}
	if _, mode, count := readZipEntry(t, outZip, SIMLedgerEntry); count != 4 || mode.Perm() != 0o600 {
		t.Fatalf("full zip entries=%d sim mode=%o, want 4 and 0600", count, mode.Perm())
	}
	brainRaw, _, _ := readZipEntry(t, outZip, BrainRecordsEntry)
	if strings.Contains(string(brainRaw), "migrated v6 store to v7") {
		t.Errorf("full brain_records.ndjson leaked local-only activity_log entry")
	}
	assertMetricsNDJSONNoLeaks(t, outZip, srcRepo)
}

func assertMetricsNDJSONNoLeaks(t *testing.T, bundle, srcRepo string) {
	t.Helper()
	metricsRaw, _, _ := readZipEntry(t, bundle, MetricsSanitizedEntry)
	for _, leak := range []string{srcRepo, migMetricsProjectRoot, "deadbeef00001111", "deadbeef00002222", "v16statesalt0001"} {
		if strings.Contains(string(metricsRaw), leak) {
			t.Errorf("metrics_sanitized.ndjson leaked %q", leak)
		}
	}
}

func assertImportWithoutMemoryExcludesPrivateRows(t *testing.T, fullZip string) {
	t.Helper()
	noMemHome := t.TempDir()
	dstRepo := initGitRepo(t, "https://github.com/org/state-mig.git")
	r1, err := Import(ImportOptions{Home: noMemHome, Dir: dstRepo, BundlePath: fullZip, IncludeMemory: false})
	if err != nil {
		t.Fatalf("1st Import(IncludeMemory=false): %v", err)
	}
	if r1.Brain.Inserted != 7 || r1.SIM.Inserted != 0 || r1.Metrics.Inserted != 12 || r1.Insert != 19 || r1.Updated != 0 {
		t.Fatalf("1st Import(IncludeMemory=false) = %+v, want Brain=7 SIM=0 Metrics=12", r1)
	}
	wantBrain := map[string]int{"records": 7, "sim_problems": 0, "sim_attempts": 0, "sim_aliases": 0, "activity_log": 0}
	assertBrainTableCounts(t, noMemHome, MaxBrainSchema, wantBrain)
	r2, err := Import(ImportOptions{Home: noMemHome, Dir: dstRepo, BundlePath: fullZip, IncludeMemory: false})
	if err != nil || r2.Insert != 0 || r2.Updated != 0 || r2.SkipDuplicate != 19 || r2.Conflict != 0 {
		t.Fatalf("2nd Import(IncludeMemory=false) not idempotent: %+v, err=%v", r2, err)
	}
	assertBrainTableCounts(t, noMemHome, MaxBrainSchema, wantBrain)
	assertMetricsTableCounts(t, noMemHome, MaxMetricsSchema, expectedMetricsCounts())
}

func assertFreshDestDoubleImportIdempotent(t *testing.T, fullZip string) {
	t.Helper()
	dstHome := t.TempDir()
	dstRepo := initGitRepo(t, "https://github.com/org/state-mig.git")

	dry, err := Import(ImportOptions{Home: dstHome, Dir: dstRepo, BundlePath: fullZip, IncludeMemory: true, DryRun: true})
	if err != nil || !dry.DryRun || dry.Brain.Inserted != 11 || dry.SIM.Inserted != 5 || dry.Metrics.Inserted != 12 || dry.Insert != 28 {
		t.Fatalf("DryRun Import = %+v, err=%v", dry, err)
	}
	if entries, rerr := os.ReadDir(dstHome); rerr != nil || len(entries) != 0 {
		t.Fatalf("DryRun wrote files into dstHome: %v (%v)", entries, rerr)
	}

	r1, err := Import(ImportOptions{Home: dstHome, Dir: dstRepo, BundlePath: fullZip, IncludeMemory: true})
	if err != nil {
		t.Fatalf("1st Import(IncludeMemory=true): %v", err)
	}
	if r1.Insert != 28 || r1.Updated != 0 || r1.Conflict != 0 || r1.SkipDuplicate != 0 ||
		r1.Brain.Inserted != 11 || r1.SIM.Inserted != 5 || r1.Metrics.Inserted != 12 {
		t.Fatalf("1st Import stats = %+v, want Brain=11 SIM=5 Metrics=12 total=28", r1)
	}
	wantBrain := map[string]int{"records": 11, "sim_problems": 2, "sim_attempts": 2, "sim_aliases": 1, "activity_log": 0}
	assertBrainTableCounts(t, dstHome, MaxBrainSchema, wantBrain)
	assertMetricsTableCounts(t, dstHome, MaxMetricsSchema, expectedMetricsCounts())

	// 2nd Import of identical bundle must be strictly idempotent with zero row inflation.
	r2, err := Import(ImportOptions{Home: dstHome, Dir: dstRepo, BundlePath: fullZip, IncludeMemory: true})
	if err != nil {
		t.Fatalf("2nd Import(IncludeMemory=true): %v", err)
	}
	if r2.Insert != 0 || r2.Updated != 0 || r2.Conflict != 0 || r2.SkipDuplicate != 28 ||
		r2.Brain.Inserted != 0 || r2.Brain.Skipped != 11 ||
		r2.SIM.Inserted != 0 || r2.SIM.Skipped != 5 ||
		r2.Metrics.Inserted != 0 || r2.Metrics.Skipped != 12 {
		t.Fatalf("2nd Import stats = %+v, want all 0 insert/update and SkipDuplicate=28", r2)
	}
	assertBrainTableCounts(t, dstHome, MaxBrainSchema, wantBrain)
	assertMetricsTableCounts(t, dstHome, MaxMetricsSchema, expectedMetricsCounts())
	assertDestPostImportIntegrity(t, dstHome, dstRepo)
}

func assertDestPostImportIntegrity(t *testing.T, dstHome, dstRepo string) {
	t.Helper()
	ms, err := metrics.Open(metrics.Path(dstHome))
	if err != nil {
		t.Fatalf("open dest metrics.db: %v", err)
	}
	defer ms.Close()
	assertVerdictCauses(t, ms, map[string][2]string{
		"hash-v16-err":  {"ERROR", metrics.FailureCauseSchemaTransport},
		"hash-v16-fail": {"FAIL", ""},
		"hash-v16-ok":   {"PASS", ""},
	})

	hits, err := brain.Search(brain.Options{Home: dstHome, Dir: dstRepo}, []string{"portable"}, "", 10)
	if err != nil || len(hits) != 1 || hits[0].ID != "SPEC-demo-contract" {
		t.Fatalf("dest brain.Search after double import = (%+v, %v), want single SPEC-demo-contract", hits, err)
	}
	det, err := brain.GetSIMProblem(dstHome, "SIM-P002")
	if err != nil || det.Problem.ID != "SIM-P001" || len(det.Aliases) != 1 || len(det.Attempts) != 2 {
		t.Fatalf("dest SIM alias/attempt integrity = (%+v, %v)", det, err)
	}
	foundV6 := false
	for _, a := range det.Attempts {
		if a.ProposalID == "PROPOSAL-2026-12-20-1400-tighten-skill" &&
			a.Cue == "cue-v6" && a.Attribution == "isolated" && a.DiffSig == "sig-v6" {
			foundV6 = true
		}
	}
	if !foundV6 {
		t.Fatalf("dest SIM v6 cue/attribution/diff_sig lost: %+v", det.Attempts)
	}
}

func assertMigratedSourceSelfReimportIdempotent(t *testing.T, srcHome, srcRepo, fullZip string) {
	t.Helper()
	res, err := Import(ImportOptions{Home: srcHome, Dir: srcRepo, BundlePath: fullZip, IncludeMemory: true})
	if err != nil {
		t.Fatalf("self re-import into migrated source: %v", err)
	}
	// BUG-011: legacy ERROR verdict deduplicates against migrated source without row inflation;
	// operator-provenance memory/feedback rows in source are preserved without mutation.
	if res.Insert != 0 || res.Updated != 0 || res.Metrics.Inserted != 0 || res.Metrics.Skipped != 12 ||
		res.SIM.Inserted != 0 || res.SIM.Skipped != 5 || res.Brain.Inserted != 0 || res.OperatorPreserved != 2 {
		t.Fatalf("migrated source self re-import = %+v, want zero inserts/updates and OperatorPreserved=2", res)
	}
	assertBrainTableCounts(t, srcHome, MaxBrainSchema, map[string]int{
		"records": 11, "sim_problems": 2, "sim_attempts": 2, "sim_aliases": 1, "activity_log": 1,
	})
	assertMetricsTableCounts(t, srcHome, MaxMetricsSchema, expectedMetricsCounts())
}

func expectedMetricsCounts() map[string]int {
	return map[string]int{
		"sessions": 1, "steps": 2, "events": 1, "trials": 1, "turn_vets": 1,
		"session_ratings": 1, "judge_verdicts": 3, "background_runs": 1, "orchestration_runs": 1,
	}
}

func assertBrainTableCounts(t *testing.T, home string, wantVer int, want map[string]int) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+brain.Path(home)+"?mode=ro")
	if err != nil {
		t.Fatalf("open brain.db ro: %v", err)
	}
	defer db.Close()
	var uv int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&uv); err != nil {
		t.Fatalf("brain PRAGMA user_version: %v", err)
	}
	if uv != wantVer {
		t.Fatalf("brain user_version = %d, want %d", uv, wantVer)
	}
	for table, wantN := range want {
		var got int
		if err := db.QueryRow(`SELECT count(*) FROM ` + table).Scan(&got); err != nil {
			t.Fatalf("brain count %s: %v", table, err)
		}
		if got != wantN {
			t.Fatalf("brain table %s count = %d, want %d", table, got, wantN)
		}
	}
}

func assertMetricsTableCounts(t *testing.T, home string, wantSchema int, want map[string]int) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+metrics.Path(home)+"?mode=ro")
	if err != nil {
		t.Fatalf("open metrics.db ro: %v", err)
	}
	defer db.Close()
	var schemaStr string
	if err := db.QueryRow(`SELECT value FROM meta WHERE key = 'schema'`).Scan(&schemaStr); err != nil {
		t.Fatalf("metrics meta schema: %v", err)
	}
	if schemaStr != strconv.Itoa(wantSchema) {
		t.Fatalf("metrics schema = %q, want %d", schemaStr, wantSchema)
	}
	for table, wantN := range want {
		var got int
		if err := db.QueryRow(`SELECT count(*) FROM ` + table).Scan(&got); err != nil {
			t.Fatalf("metrics count %s: %v", table, err)
		}
		if got != wantN {
			t.Fatalf("metrics table %s count = %d, want %d", table, got, wantN)
		}
	}
}

func assertVerdictCauses(t *testing.T, ms *metrics.Store, want map[string][2]string) {
	t.Helper()
	rows, err := ms.JudgeVerdicts("", time.Time{}, time.Time{})
	if err != nil {
		t.Fatalf("JudgeVerdicts: %v", err)
	}
	if len(rows) != len(want) {
		t.Fatalf("JudgeVerdicts len = %d, want %d", len(rows), len(want))
	}
	for _, r := range rows {
		exp, ok := want[r.CriterionHash]
		if !ok {
			t.Fatalf("unexpected verdict row: %+v", r)
		}
		if r.Verdict != exp[0] || r.FailureCause != exp[1] {
			t.Errorf("verdict %s = (%q, %q), want (%q, %q)", r.CriterionHash, r.Verdict, r.FailureCause, exp[0], exp[1])
		}
	}
}

func TestMigrationRoundTripFileNoSecretNeedles(t *testing.T) {
	t.Parallel()
	// Regression guard: ensure FTS5 DDL lines in this test file never trigger
	// redact.FirstNeedle / fyr gate [secrets] "secret assignment" matches.
	raw, err := os.ReadFile("migration_roundtrip_test.go")
	if err != nil {
		t.Fatalf("read migration_roundtrip_test.go: %v", err)
	}
	for i, line := range strings.Split(string(raw), "\n") {
		if cls, hit := redact.FirstNeedle(line); hit {
			t.Errorf("migration_roundtrip_test.go:%d matched secret needle %q", i+1, cls)
		}
	}
}
