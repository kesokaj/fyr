package metrics

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/brain"
	"github.com/kesokaj/fyr/internal/harness"
	"github.com/kesokaj/fyr/internal/models"
)

func agyGenModel(model string, in, out, cached, ctx uint64) []byte {
	usage := cat(pbV(2, in), pbV(3, out))
	if cached > 0 {
		usage = cat(usage, pbV(5, cached))
	}
	inner := cat(pbB(4, usage), pbB(9, pbB(10, cat(pbV(1, ctx), pbV(4, 256000)))), pbB(19, []byte(model)))
	return pbB(1, inner)
}

func TestV910MetricsIngestCompactionAndKnee(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	root := filepath.Join(t.TempDir(), "proj")
	os.MkdirAll(filepath.Join(home, harness.StateDir), 0o700)
	os.MkdirAll(root, 0o755)
	if err := models.SaveCatalog(home, models.Catalog{
		UpdatedAt: "2026-11-23T00:00:00Z",
		Entries:   []models.CatalogEntry{{ID: "custom-tight", DisplayName: "Tight", Status: "active", ContextWindow: 100000}},
	}); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(home, ".gemini", "antigravity-cli")
	os.MkdirAll(filepath.Join(dir, "conversations"), 0o755)
	sqliteT(t, filepath.Join(dir, "conversation_summaries.db"),
		"CREATE TABLE conversation_summaries (`conversation_id` text, `last_modified_time` datetime NOT NULL, `workspace_uris` text NOT NULL, `agent_name` text NOT NULL DEFAULT '', `parent_conversation_id` text NOT NULL DEFAULT '')",
		`INSERT INTO conversation_summaries VALUES ('K-OVER', '2026-10-08 10:05:00+00:00', '["file://`+root+`"]', '', '')`,
		`INSERT INTO conversation_summaries VALUES ('K-UNDER', '2026-10-08 10:05:00+00:00', '["file://`+root+`"]', '', '')`,
		`INSERT INTO conversation_summaries VALUES ('K-OVR', '2026-10-08 10:05:00+00:00', '["file://`+root+`"]', '', '')`,
	)
	writeConv := func(id string, steps [][]any, gens [][]byte) {
		p := filepath.Join(dir, "conversations", id+".db")
		sqliteT(t, p,
			"CREATE TABLE steps (`idx` integer, `step_type` integer NOT NULL DEFAULT 0, `status` integer NOT NULL DEFAULT 0, `metadata` blob, `error_details` blob, `step_payload` blob)",
			"CREATE TABLE gen_metadata (`idx` integer, `data` blob, `size` integer NOT NULL DEFAULT 0)")
		db, err := sql.Open("sqlite", p)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		for i, st := range steps {
			if _, err := db.Exec(`INSERT INTO steps VALUES (?, ?, ?, ?, NULL, NULL)`, i, st[0], st[1], st[2]); err != nil {
				t.Fatal(err)
			}
		}
		for i, g := range gens {
			db.Exec(`INSERT INTO gen_metadata VALUES (?, ?, ?)`, i, g, len(g))
		}
	}
	const t0 = 1791367200
	fileArg := map[string]string{"Path": filepath.Join(root, "a.go")}
	writeConv("K-OVER", [][]any{
		{14, 3, agyStepMeta(t0, "", nil)},
		{132, 3, agyStepMeta(t0+1, "read_file", fileArg)},
		{23, 3, agyStepMeta(t0+2, "", nil)}, // Antigravity checkpoint -> compaction
		{132, 3, agyStepMeta(t0+3, "read_file", fileArg)},
		{15, 3, agyStepMeta(t0+4, "", nil)},
	}, [][]byte{agyGenModel("claude-sonnet-4-6", 1000, 100, 0, 185000)})
	writeConv("K-UNDER", [][]any{
		{14, 3, agyStepMeta(t0, "", nil)},
		{15, 3, agyStepMeta(t0+2, "", nil)},
	}, [][]byte{agyGenModel("gemini-4-neon-high", 1000, 100, 0, 250000)})
	writeConv("K-OVR", [][]any{
		{14, 3, agyStepMeta(t0, "", nil)},
		{15, 3, agyStepMeta(t0+2, "", nil)},
	}, [][]byte{agyGenModel("custom-tight", 1000, 100, 0, 62000)})

	s := openT(t, Path(home))
	ingestT(t, s, Options{Home: home})

	var compactions int
	if err := s.db.QueryRow(`SELECT count(*) FROM steps WHERE session_id = 'K-OVER' AND kind = 'compaction'`).Scan(&compactions); err != nil || compactions != 1 {
		t.Fatalf("compaction steps = %d (err=%v), want 1", compactions, err)
	}
	gotKnee := map[string]int{}
	rows, _ := s.db.Query(`SELECT session_id, count(*) FROM events WHERE kind = 'knee_exceeded' GROUP BY session_id`)
	for rows.Next() {
		var sid string
		var cnt int
		rows.Scan(&sid, &cnt)
		gotKnee[sid] = cnt
	}
	rows.Close()
	if gotKnee["K-OVER"] != 1 || gotKnee["K-UNDER"] != 0 || gotKnee["K-OVR"] != 1 {
		t.Fatalf("knee_exceeded events = %v, want K-OVER=1, K-UNDER=0, K-OVR=1", gotKnee)
	}
	// Trajectory must clear seenReads at compaction step (no false REDUNDANT_READ).
	tr, err := s.Trajectories(TrajectoryOptions{SessionID: "K-OVER"})
	if err != nil || len(tr) != 1 || strings.Contains(strings.Join(tr[0].Anomalies, ","), "REDUNDANT_READ") {
		t.Fatalf("K-OVER trajectory = %+v (err=%v), want no REDUNDANT_READ after compaction", tr, err)
	}
}

func TestV910MetricsIngestTruth(t *testing.T) {
	t.Parallel()

	evalHome := t.TempDir()
	sb, root := agyFixture(t)
	const t0 = 1791367200
	when := time.Unix(t0+60, 0).UTC()
	gitT(t, root, when, "init", "-q", "-b", "main")
	os.WriteFile(filepath.Join(root, "f.go"), []byte("package p\n"), 0o644)
	gitT(t, root, when, "add", "f.go")
	gitT(t, root, when, "commit", "-q", "-m", "work")
	markRegistered(t, evalHome, root)
	_ = os.RemoveAll(filepath.Join(root, ".agents", "docs"))
	addRecord(t, brain.Options{Home: sb, Dir: root, Now: func() time.Time { return when }},
		brain.AddInput{Kind: "handoff", ID: "HANDOFF-" + stamp(when) + "-done", Title: "Handoff — done"}, "done\n")

	os.MkdirAll(filepath.Join(root, ".agents", "scratch"), 0o755)
	sqliteT(t, filepath.Join(root, ".agents", "scratch", "search.db"),
		`CREATE TABLE vet_history(conversation_id TEXT, turn_num INT, intent TEXT, gate TEXT, score INT, raw_prompt TEXT, suggested_skills TEXT, pivot_files TEXT, subtask_count INT, directive TEXT, duration_ms INT, timed_out INT, injected_bytes INT, pivots_used_count INT, skills_loaded_count INT, created_at INT)`,
		`INSERT INTO vet_history VALUES ('C1', 1, 'TASK', 'PROCEED', 90, 'p', 'golang,fyr-bug', 'f.go', 1, 'PROCEED', 25, 0, 128, 0, 0, 1791367200)`,
	)
	dir := filepath.Join(sb, ".gemini", "antigravity-cli")
	db, err := sql.Open("sqlite", filepath.Join(dir, "conversations", "C1.db"))
	if err != nil {
		t.Fatal(err)
	}
	db.Exec(`INSERT INTO steps VALUES (98, 23, 3, ?, NULL, NULL)`, agyStepMeta(t0+20, "", nil))
	db.Exec(`INSERT INTO steps VALUES (99, 132, 3, ?, NULL, NULL)`, agyStepMeta(t0+21, "read_file", map[string]string{"Path": "/home/u/.gemini/config/skills/golang/SKILL.md"}))
	db.Exec(`INSERT INTO steps VALUES (100, 132, 3, ?, NULL, NULL)`, agyStepMeta(t0+22, "read_file", map[string]string{"Path": filepath.Join(root, "skills", "fyr-bug", "SKILL.md")}))
	db.Exec(`INSERT INTO gen_metadata VALUES (2, ?, 0)`, agyGenModel("claude-sonnet-4-6", 1000, 50, 0, 190000))
	db.Close()

	s := openT(t, Path(evalHome))
	res := ingestT(t, s, Options{Home: evalHome, Source: sb, BrainHome: sb, Label: "eval=truth", Outcome: "pass", Run: "r/truth/1"})
	if res.TurnVets != 1 || !strings.Contains(res.Line(), "1 turn_vets added") {
		t.Fatalf("Result = %+v, line=%q; want TurnVets=1", res, res.Line())
	}
	var comp, knee, repoSkill, handoffs, loaded int
	var sug string
	s.db.QueryRow(`SELECT count(*) FROM steps WHERE session_id='C1' AND kind='compaction'`).Scan(&comp)
	s.db.QueryRow(`SELECT count(*) FROM events WHERE session_id='C1' AND kind='knee_exceeded'`).Scan(&knee)
	s.db.QueryRow(`SELECT count(*) FROM steps WHERE ext_id='C1:100' AND skill IS NOT NULL`).Scan(&repoSkill)
	s.db.QueryRow(`SELECT count(*) FROM events WHERE session_id='C1' AND kind='handoff'`).Scan(&handoffs)
	s.db.QueryRow(`SELECT suggested_skills, skills_loaded_count FROM turn_vets WHERE conversation_id='C1'`).Scan(&sug, &loaded)
	if comp != 1 || knee != 1 || repoSkill != 0 || handoffs != 1 || sug != "golang,fyr-bug" || loaded != 1 {
		t.Fatalf("truth mismatch: comp=%d knee=%d repoSkill=%d handoffs=%d sug=%q loaded=%d", comp, knee, repoSkill, handoffs, sug, loaded)
	}
}

func TestAgyHeadlessWorkerLineageAndBackfill(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	root := filepath.Join(t.TempDir(), "proj")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(home, ".gemini", "antigravity-cli")
	if err := os.MkdirAll(filepath.Join(dir, "conversations"), 0o755); err != nil {
		t.Fatal(err)
	}

	wtBuilder := filepath.Join(home, ".gemini", "antigravity-cli", "worktrees", "uuid-1", "workflow-builder-abc123")
	sqliteT(t, filepath.Join(dir, "conversation_summaries.db"),
		"CREATE TABLE conversation_summaries (`conversation_id` text, `last_modified_time` datetime NOT NULL, `workspace_uris` text NOT NULL, `agent_name` text NOT NULL DEFAULT '', `parent_conversation_id` text NOT NULL DEFAULT '', `title` text NOT NULL DEFAULT '', `preview` text NOT NULL DEFAULT '')",
		`INSERT INTO conversation_summaries VALUES ('W_FINISH_BLD', '2026-10-08 10:05:00+00:00', '["file://`+root+`"]', '', '', 'Slice work', '')`,
		`INSERT INTO conversation_summaries VALUES ('W_FINISH_GEN', '2026-10-08 10:05:00+00:00', '["file://`+root+`"]', '', '', 'Task', '')`,
		`INSERT INTO conversation_summaries VALUES ('W_REVIEW_SEC', '2026-10-08 10:05:00+00:00', '["file://`+root+`"]', '', '', 'Review task (security lens) on 2026-12-25', '')`,
		`INSERT INTO conversation_summaries VALUES ('W_JUDGE_GATE', '2026-10-08 10:05:00+00:00', '["file://`+root+`"]', '', '', '', 'Evaluate the git diff and verify.stamp summary strictly against the criterion. Do NOT call any tools.')`,
		`INSERT INTO conversation_summaries VALUES ('W_WORKTREE', '2026-10-08 10:05:00+00:00', '["file://`+wtBuilder+`"]', '', '', 'Build slice', '')`,
		`INSERT INTO conversation_summaries VALUES ('M_INTERACTIVE', '2026-10-08 10:05:00+00:00', '["file://`+root+`"]', '', '', 'Help me review the gate judge and builder worker', 'Can you check why finish failed?')`,
		`INSERT INTO conversation_summaries VALUES ('S_EXPLICIT', '2026-10-08 10:05:00+00:00', '["file://`+root+`"]', 'explorer', 'M_INTERACTIVE', '', '')`,
		`INSERT INTO conversation_summaries VALUES ('M_INJECTED', '2026-10-08 10:05:00+00:00', '["file://`+root+`"]', 'rev' || char(27) || 'bad', '', 'Review task (security lens)', '')`,
		`INSERT INTO conversation_summaries VALUES ('W_BACKFILL_EMPTY', '2026-10-08 10:05:00+00:00', '["file://`+root+`"]', '', '', '', '')`,
		`INSERT INTO conversation_summaries VALUES ('W_BACKFILL_NULL', '2026-10-08 10:05:00+00:00', '["file://`+root+`"]', '', '', '', '')`,
		`INSERT INTO conversation_summaries VALUES ('W_UNCHANGED', '2026-10-08 10:05:00+00:00', '["file://`+root+`"]', '', '', '', '')`,
		`INSERT INTO conversation_summaries VALUES ('W_KEEP', '2026-10-08 10:05:00+00:00', '["file://`+root+`"]', '', '', '', '')`,
	)

	writeConv := func(id string, steps [][]any) {
		p := filepath.Join(dir, "conversations", id+".db")
		sqliteT(t, p,
			"CREATE TABLE steps (`idx` integer, `step_type` integer NOT NULL DEFAULT 0, `status` integer NOT NULL DEFAULT 0, `metadata` blob, `error_details` blob, `step_payload` blob)",
			"CREATE TABLE gen_metadata (`idx` integer, `data` blob, `size` integer NOT NULL DEFAULT 0)")
		db, err := sql.Open("sqlite", p)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		for i, st := range steps {
			if _, err := db.Exec(`INSERT INTO steps VALUES (?, ?, ?, ?, NULL, NULL)`, i, st[0], st[1], st[2]); err != nil {
				t.Fatal(err)
			}
		}
	}
	const t0 = 1791367200
	writeConv("W_FINISH_BLD", [][]any{
		{14, 3, agyStepMeta(t0, "", nil)},
		{132, 3, agyStepMeta(t0+1, "finish", map[string]any{"result": map[string]any{"slice_id": "s1", "branch": "work/s1", "status": "DONE"}})},
	})
	writeConv("W_FINISH_GEN", [][]any{
		{14, 3, agyStepMeta(t0, "", nil)},
		{132, 3, agyStepMeta(t0+1, "finish", map[string]any{"ok": true})},
	})
	writeConv("W_REVIEW_SEC", [][]any{{14, 3, agyStepMeta(t0, "", nil)}, {15, 3, agyStepMeta(t0+1, "", nil)}})
	writeConv("W_JUDGE_GATE", [][]any{{14, 3, agyStepMeta(t0, "", nil)}, {15, 3, agyStepMeta(t0+1, "", nil)}})
	writeConv("W_WORKTREE", [][]any{{14, 3, agyStepMeta(t0, "", nil)}, {15, 3, agyStepMeta(t0+1, "", nil)}})
	writeConv("M_INTERACTIVE", [][]any{
		{14, 3, agyStepMeta(t0, "", nil)},
		{132, 3, agyStepMeta(t0+1, "run_command", map[string]string{"CommandLine": "go test ./..."})},
		{15, 3, agyStepMeta(t0+2, "", nil)},
	})
	writeConv("S_EXPLICIT", [][]any{{15, 3, agyStepMeta(t0+1, "", nil)}})
	writeConv("M_INJECTED", [][]any{{14, 3, agyStepMeta(t0, "", nil)}, {132, 3, agyStepMeta(t0+1, "finish", map[string]any{"ok": true})}})
	writeConv("W_BACKFILL_EMPTY", [][]any{{132, 3, agyStepMeta(t0+1, "finish", map[string]any{"ok": true})}})
	writeConv("W_BACKFILL_NULL", [][]any{{132, 3, agyStepMeta(t0+1, "finish", map[string]any{"ok": true})}})
	writeConv("W_UNCHANGED", [][]any{{132, 3, agyStepMeta(t0+1, "finish", map[string]any{"ok": true})}})
	writeConv("W_KEEP", [][]any{{132, 3, agyStepMeta(t0+1, "finish", map[string]any{"ok": true})}})

	s := openT(t, filepath.Join(t.TempDir(), "metrics.db"))
	// Pre-seed legacy rows to verify ON CONFLICT and unchanged backfill behavior.
	unchangedPath := filepath.Join(dir, "conversations", "W_UNCHANGED.db")
	fi, err := os.Stat(unchangedPath)
	if err != nil {
		t.Fatal(err)
	}
	modMS := time.Date(2026, 10, 8, 10, 5, 0, 0, time.UTC).UnixMilli()
	for _, q := range []string{
		`INSERT INTO sessions(id, vendor, project_root, agent_type) VALUES ('W_BACKFILL_EMPTY', 'agy', '` + root + `', '')`,
		`INSERT INTO sessions(id, vendor, project_root, agent_type) VALUES ('W_BACKFILL_NULL', 'agy', '` + root + `', NULL)`,
		`INSERT INTO sessions(id, vendor, project_root, agent_type) VALUES ('W_UNCHANGED', 'agy', '` + root + `', '')`,
		`INSERT INTO steps(session_id, ext_id, ts, kind, tool) VALUES ('W_UNCHANGED', 'W_UNCHANGED:0', 1791367201000, 'tool', 'agy:finish')`,
		`INSERT INTO sessions(id, vendor, project_root, agent_type) VALUES ('W_KEEP', 'agy', '` + root + `', 'reviewer')`,
	} {
		if _, err := s.db.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if _, err := s.db.Exec(`INSERT INTO ingest_state(source, mtime, size) VALUES (?, ?, ?)`, unchangedPath, modMS, fi.Size()); err != nil {
		t.Fatal(err)
	}

	ingestT(t, s, Options{Home: home})

	want := map[string]string{
		"W_FINISH_BLD":     "builder",
		"W_FINISH_GEN":     "worker",
		"W_REVIEW_SEC":     "security",
		"W_JUDGE_GATE":     "judge",
		"W_WORKTREE":       "builder",
		"M_INTERACTIVE":    "",
		"S_EXPLICIT":       "explorer",
		"M_INJECTED":       "",
		"W_BACKFILL_EMPTY": "worker",
		"W_BACKFILL_NULL":  "worker",
		"W_UNCHANGED":      "worker",
		"W_KEEP":           "reviewer",
	}
	for id, wantAgent := range want {
		var got sql.NullString
		if err := s.db.QueryRow(`SELECT agent_type FROM sessions WHERE id = ?`, id).Scan(&got); err != nil {
			t.Fatalf("query %s: %v", id, err)
		}
		if got.String != wantAgent {
			t.Errorf("session %s agent_type = %q (valid=%v), want %q", id, got.String, got.Valid, wantAgent)
		}
	}
}

func TestAgyHeadlessWorkerPrecisionAndRecall(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	root := filepath.Join(t.TempDir(), "proj")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(home, ".gemini", "antigravity-cli")
	if err := os.MkdirAll(filepath.Join(dir, "conversations"), 0o755); err != nil {
		t.Fatal(err)
	}

	sqliteT(t, filepath.Join(dir, "conversation_summaries.db"),
		"CREATE TABLE conversation_summaries (`conversation_id` text, `last_modified_time` datetime NOT NULL, `workspace_uris` text NOT NULL, `agent_name` text NOT NULL DEFAULT '', `parent_conversation_id` text NOT NULL DEFAULT '', `title` text NOT NULL DEFAULT '', `preview` text NOT NULL DEFAULT '')",
		// Must-fail: multi-turn interactive session quoting headless review/finish markers stays main ("").
		`INSERT INTO conversation_summaries VALUES ('M_MULTI_QUOTE', '2026-10-08 10:05:00+00:00', '["file://`+root+`"]', '', '', 'Debugging Review task (security lens) prompt', 'when you are done, call the finish tool')`,
		// Must-fail: multi-turn unchanged session quoting review marker stays main on backfill.
		`INSERT INTO conversation_summaries VALUES ('M_MULTI_BACKFILL', '2026-10-08 10:05:00+00:00', '["file://`+root+`"]', '', '', 'Review task (security lens)', '')`,
		// Must-pass: single-turn preamble-prefixed headless review sessions without finish tool.
		`INSERT INTO conversation_summaries VALUES ('W_PRE_REV', '2026-10-08 10:05:00+00:00', '["file://`+root+`"]', '', '', 'Code review', 'You are a senior code reviewer. Report only: never modify source...')`,
		`INSERT INTO conversation_summaries VALUES ('W_PRE_SEC', '2026-10-08 10:05:00+00:00', '["file://`+root+`"]', '', '', 'Security review', 'You are the security reviewer. Defensive review only: never build exploits...')`,
		`INSERT INTO conversation_summaries VALUES ('W_PRE_VER', '2026-10-08 10:05:00+00:00', '["file://`+root+`"]', '', '', 'Verify run', 'You run live runtime e2e and smoke verification and record the result.')`,
		// Must-pass: finish payload with phase_loop AUDIT_SCHEMA "role" field.
		`INSERT INTO conversation_summaries VALUES ('W_AUDIT_SEC', '2026-10-08 10:05:00+00:00', '["file://`+root+`"]', '', '', 'Audit task', '')`,
		// Must-pass: project and resume lenses map to explorer (both summary text and finish payload).
		`INSERT INTO conversation_summaries VALUES ('W_LENS_PROJ_TXT', '2026-10-08 10:05:00+00:00', '["file://`+root+`"]', '', '', 'Review task (project lens)', '')`,
		`INSERT INTO conversation_summaries VALUES ('W_LENS_RES_TXT', '2026-10-08 10:05:00+00:00', '["file://`+root+`"]', '', '', 'Review task (resume lens)', '')`,
		`INSERT INTO conversation_summaries VALUES ('W_LENS_PROJ_FIN', '2026-10-08 10:05:00+00:00', '["file://`+root+`"]', '', '', 'Lens task', '')`,
		`INSERT INTO conversation_summaries VALUES ('W_LENS_RES_FIN', '2026-10-08 10:05:00+00:00', '["file://`+root+`"]', '', '', 'Lens task', '')`,
	)

	writeConv := func(id string, steps [][]any) {
		p := filepath.Join(dir, "conversations", id+".db")
		sqliteT(t, p,
			"CREATE TABLE steps (`idx` integer, `step_type` integer NOT NULL DEFAULT 0, `status` integer NOT NULL DEFAULT 0, `metadata` blob, `error_details` blob, `step_payload` blob)",
			"CREATE TABLE gen_metadata (`idx` integer, `data` blob, `size` integer NOT NULL DEFAULT 0)")
		db, err := sql.Open("sqlite", p)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		for i, st := range steps {
			if _, err := db.Exec(`INSERT INTO steps VALUES (?, ?, ?, ?, NULL, NULL)`, i, st[0], st[1], st[2]); err != nil {
				t.Fatal(err)
			}
		}
	}
	const t0 = 1791367200
	writeConv("M_MULTI_QUOTE", [][]any{
		{14, 3, agyStepMeta(t0, "", nil)},
		{15, 3, agyStepMeta(t0+1, "", nil)},
		{14, 3, agyStepMeta(t0+2, "", nil)},
		{15, 3, agyStepMeta(t0+3, "", nil)},
	})
	writeConv("M_MULTI_BACKFILL", [][]any{
		{14, 3, agyStepMeta(t0, "", nil)},
		{15, 3, agyStepMeta(t0+1, "", nil)},
		{14, 3, agyStepMeta(t0+2, "", nil)},
	})
	writeConv("W_PRE_REV", [][]any{{14, 3, agyStepMeta(t0, "", nil)}, {15, 3, agyStepMeta(t0+1, "", nil)}})
	writeConv("W_PRE_SEC", [][]any{{14, 3, agyStepMeta(t0, "", nil)}, {15, 3, agyStepMeta(t0+1, "", nil)}})
	writeConv("W_PRE_VER", [][]any{{14, 3, agyStepMeta(t0, "", nil)}, {15, 3, agyStepMeta(t0+1, "", nil)}})
	writeConv("W_AUDIT_SEC", [][]any{
		{14, 3, agyStepMeta(t0, "", nil)},
		{132, 3, agyStepMeta(t0+1, "finish", map[string]any{"result": map[string]any{"role": "security", "verdict": "CLEAR"}})},
	})
	writeConv("W_LENS_PROJ_TXT", [][]any{{14, 3, agyStepMeta(t0, "", nil)}, {15, 3, agyStepMeta(t0+1, "", nil)}})
	writeConv("W_LENS_RES_TXT", [][]any{{14, 3, agyStepMeta(t0, "", nil)}, {15, 3, agyStepMeta(t0+1, "", nil)}})
	writeConv("W_LENS_PROJ_FIN", [][]any{
		{14, 3, agyStepMeta(t0, "", nil)},
		{132, 3, agyStepMeta(t0+1, "finish", map[string]any{"lens": "project", "verdict": "APPROVE"})},
	})
	writeConv("W_LENS_RES_FIN", [][]any{
		{14, 3, agyStepMeta(t0, "", nil)},
		{132, 3, agyStepMeta(t0+1, "finish", map[string]any{"lens": "resume", "verdict": "APPROVE"})},
	})

	s := openT(t, filepath.Join(t.TempDir(), "metrics.db"))
	// Pre-seed M_MULTI_BACKFILL as unchanged with 2 user steps to verify backfill also enforces single-turn gate.
	bfPath := filepath.Join(dir, "conversations", "M_MULTI_BACKFILL.db")
	fi, err := os.Stat(bfPath)
	if err != nil {
		t.Fatal(err)
	}
	modMS := time.Date(2026, 10, 8, 10, 5, 0, 0, time.UTC).UnixMilli()
	for _, q := range []string{
		`INSERT INTO sessions(id, vendor, project_root, agent_type) VALUES ('M_MULTI_BACKFILL', 'agy', '` + root + `', '')`,
		`INSERT INTO steps(session_id, ext_id, ts, kind) VALUES ('M_MULTI_BACKFILL', 'u:0', 1791367200000, 'user')`,
		`INSERT INTO steps(session_id, ext_id, ts, kind) VALUES ('M_MULTI_BACKFILL', 'u:1', 1791367202000, 'user')`,
	} {
		if _, err := s.db.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if _, err := s.db.Exec(`INSERT INTO ingest_state(source, mtime, size) VALUES (?, ?, ?)`, bfPath, modMS, fi.Size()); err != nil {
		t.Fatal(err)
	}

	ingestT(t, s, Options{Home: home})

	want := map[string]string{
		"M_MULTI_QUOTE":    "",
		"M_MULTI_BACKFILL": "",
		"W_PRE_REV":        "reviewer",
		"W_PRE_SEC":        "security",
		"W_PRE_VER":        "verifier",
		"W_AUDIT_SEC":      "security",
		"W_LENS_PROJ_TXT":  "explorer",
		"W_LENS_RES_TXT":   "explorer",
		"W_LENS_PROJ_FIN":  "explorer",
		"W_LENS_RES_FIN":   "explorer",
	}
	for id, wantAgent := range want {
		var got sql.NullString
		if err := s.db.QueryRow(`SELECT agent_type FROM sessions WHERE id = ?`, id).Scan(&got); err != nil {
			t.Fatalf("query %s: %v", id, err)
		}
		if got.String != wantAgent {
			t.Errorf("session %s agent_type = %q (valid=%v), want %q", id, got.String, got.Valid, wantAgent)
		}
	}
}
