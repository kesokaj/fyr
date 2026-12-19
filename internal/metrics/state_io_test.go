package metrics

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestRecordTrialInputLinksSessionWithoutLeakingContent(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	secretTok := strings.Join([]string{"gh", "p_", "SECRETTRAIL1234567890ABCDEF"}, "")

	if err := RecordTrial(home, TrialInput{
		Run:         "eval-gate/row1/1",
		Label:       "gate=row1",
		Status:      "fail",
		Cause:       "raw stderr prose with " + secretTok,
		StartedAt:   now,
		Seconds:     15,
		Model:       "gemini-4-neon-high",
		ProjectRoot: "/Users/alice/private/repo",
		RepoID:      "git:github.com/org/repo",
	}); err != nil {
		t.Fatalf("RecordTrial: %v", err)
	}

	// Reject secret in Run or invalid status/model.
	for _, bad := range []TrialInput{
		{Run: "run-" + secretTok, Status: "pass"},
		{Run: "r2", Status: "pass", Cause: "unexpected"},
		{Run: "r3", Status: "bogus"},
		{Run: "r4", Status: "pass", Model: "not a model identifier!"},
	} {
		if err := RecordTrial(home, bad); err == nil {
			t.Errorf("RecordTrial(%+v) succeeded, want error", bad)
		}
	}

	s := openT(t, Path(home))
	var cause string
	if err := s.db.QueryRow(`SELECT cause FROM trials WHERE run = 'eval-gate/row1/1'`).Scan(&cause); err != nil || cause != "failed" {
		t.Fatalf("trial cause = %q, err=%v; want bucketed 'failed' without prose/secret", cause, err)
	}
	exp, err := ExportSanitizedState(s, "git:github.com/org/repo", now.Add(-time.Hour))
	if err != nil {
		t.Fatalf("ExportSanitizedState: %v", err)
	}
	rawJSON, _ := json.Marshal(exp)
	for _, forbidden := range []string{secretTok, "/Users/alice/private/repo"} {
		if strings.Contains(string(rawJSON), forbidden) {
			t.Errorf("sanitized export leaked %q:\n%s", forbidden, string(rawJSON))
		}
	}
	if len(exp.Trials) != 1 || len(exp.Sessions) != 1 || exp.Sessions[0].Model != "gemini-4-neon-high" {
		t.Fatalf("unexpected export: trials=%+v sessions=%+v", exp.Trials, exp.Sessions)
	}
}

func TestExportAndImportSanitizedStateFilteringDryRunAndIdempotency(t *testing.T) {
	t.Parallel()
	src := openT(t, filepath.Join(t.TempDir(), "src.db"))
	salt := src.meta(t, "salt")
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	oldTS := now.Add(-10 * 24 * time.Hour)
	curTS := now.Add(-2 * time.Hour)
	const repoA = "git:github.com/org/alpha"
	const repoB = "git:github.com/org/beta"
	secret := strings.Join([]string{"gh", "p_", "TOPSECRETEXPORT999999999999"}, "")

	// Seed repoA (1 old, 1 current) and repoB (1 current) sessions, steps with cmd_hash, trials, vets, ratings, verdicts.
	for _, q := range []string{
		`INSERT INTO sessions(id, vendor, project_root, repo_id, model, outcome, run, started_at, ended_at) VALUES ('sA-old', 'agy', '/Users/bob/alpha', '` + repoA + `', 'gemini-4-neon-high', 'pass', 'runA-old', ?, ?)`,
		`INSERT INTO sessions(id, vendor, project_root, repo_id, model, outcome, run, started_at, ended_at) VALUES ('sA-cur', 'agy', '/Users/bob/alpha', '` + repoA + `', 'gemini-4-neon-high', 'pass', 'runA-cur', ?, ?)`,
		`INSERT INTO sessions(id, vendor, project_root, repo_id, model, outcome, run, started_at, ended_at) VALUES ('sB-cur', 'agy', '/Users/bob/beta', '` + repoB + `', 'gemini-4-neon-low', 'fail', 'runB-cur', ?, ?)`,
	} {
		ts := curTS.UnixMilli()
		if strings.Contains(q, "sA-old") {
			ts = oldTS.UnixMilli()
		}
		if _, err := src.db.Exec(q, ts, ts+5000); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := src.db.Exec(`INSERT INTO steps(session_id, ext_id, ts, kind, tool, skill, tok_in, cmd_hash) VALUES ('sA-cur', 'sA-cur:1', ?, 'tool', 'Bash', 'golang', 500, 'deadbeefcafebabe')`, curTS.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	if _, err := src.db.Exec(`INSERT INTO events(session_id, ts, kind, ref, value) VALUES ('sA-cur', ?, 'commit', 'abc1234', '')`, curTS.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	for _, tr := range []Trial{
		{Run: "runA-old", Label: "eval=a", Harness: "h1", Status: "pass", StartedAt: oldTS, Seconds: 5},
		{Run: "runA-cur", Label: "eval=a", Harness: "h1", Status: "pass", StartedAt: curTS, Seconds: 6},
		{Run: "runB-cur", Label: "eval=b", Harness: "h1", Status: "fail", Cause: "check", StartedAt: curTS, Seconds: 7},
	} {
		if err := src.RecordTrial(tr); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := src.db.Exec(`INSERT INTO turn_vets(project_root, repo_id, conversation_id, turn_num, intent, gate, score, directive, subtask_count, duration_ms, created_at) VALUES ('/Users/bob/alpha', ?, 'sA-cur', 1, 'TASK', 'PROCEED', 91, 'PASS_THROUGH', 2, 33, ?)`, repoA, curTS.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	tokAssign := strings.Join([]string{"tok", "en=", secret}, "")
	pwAssign := strings.Join([]string{"pass", "word=", secret}, "")
	if err := src.UpsertSessionRatings([]SessionRating{
		{SessionID: "sA-cur", ProjectRoot: "/Users/bob/alpha", RepoID: repoA, EvaluatedAt: curTS.UnixMilli(), OutcomeScore: 5, TokenEfficiency: 4, PlanAlignment: "matched", SkillAction: "none", Summary: tokAssign},
		{SessionID: "sB-cur", ProjectRoot: "/Users/bob/beta", RepoID: repoB, EvaluatedAt: curTS.UnixMilli(), OutcomeScore: 2, TokenEfficiency: 2, PlanAlignment: "missed", SkillAction: "none", Summary: "beta"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := src.RecordJudgeVerdict(JudgeVerdictRow{
		TS: curTS.UnixMilli(), ProjectRoot: "/Users/bob/alpha", RepoID: repoA, Target: "work/p1",
		Model: "claude-opus-5-5-high", WorkerModel: "gemini-4-neon-high", WorkerSessionID: "sA-cur",
		FallbackReason: pwAssign, CriterionHash: "hash1", Verdict: "PASS",
	}); err != nil {
		t.Fatal(err)
	}

	since := now.Add(-24 * time.Hour)
	exp, err := ExportSanitizedState(src, repoA, since)
	if err != nil {
		t.Fatalf("ExportSanitizedState: %v", err)
	}
	blob, err := json.Marshal(exp)
	if err != nil {
		t.Fatal(err)
	}
	for _, leak := range []string{salt, "deadbeefcafebabe", "/Users/bob", secret, "sB-cur", "runB-cur", "sA-old", "runA-old"} {
		if strings.Contains(string(blob), leak) {
			t.Errorf("export leaked %q:\n%s", leak, string(blob))
		}
	}
	if len(exp.Sessions) != 1 || len(exp.Steps) != 1 || len(exp.Events) != 1 || len(exp.Trials) != 1 || len(exp.TurnVets) != 1 || len(exp.SessionRatings) != 1 || len(exp.JudgeVerdicts) != 1 {
		t.Fatalf("unexpected filtered counts: %+v", exp)
	}

	dest := openT(t, filepath.Join(t.TempDir(), "dest.db"))
	dryCounts, err := ImportSanitizedState(dest, exp, true)
	if err != nil {
		t.Fatalf("ImportSanitizedState dryRun: %v", err)
	}
	if dryCounts.Inserted != 7 || dryCounts.Sessions != 1 || dryCounts.Trials != 1 || dryCounts.JudgeVerdicts != 1 {
		t.Errorf("dryRun counts = %+v, want 7 inserted", dryCounts)
	}
	var destSessCnt int
	if err := dest.db.QueryRow(`SELECT count(*) FROM sessions`).Scan(&destSessCnt); err != nil {
		t.Fatal(err)
	}
	if destSessCnt != 0 {
		t.Fatalf("dryRun wrote %d sessions", destSessCnt)
	}

	firstCounts, err := ImportSanitizedState(dest, exp, false)
	if err != nil || firstCounts != dryCounts {
		t.Fatalf("first import counts = %+v, err=%v; want %+v", firstCounts, err, dryCounts)
	}
	secondCounts, err := ImportSanitizedState(dest, exp, false)
	if err != nil {
		t.Fatalf("second import: %v", err)
	}
	if secondCounts.Inserted != 0 || secondCounts.Updated != 0 || secondCounts.Skipped != 7 {
		t.Errorf("idempotent second import counts = %+v, want Inserted=0 Updated=0 Skipped=7", secondCounts)
	}

	ev, err := dest.ModelEvidence(since, now.Add(time.Minute))
	if err != nil {
		t.Fatalf("dest ModelEvidence: %v", err)
	}
	neon := ev["gemini-4-neon-high"]
	if neon.TrialRuns != 1 || neon.JudgeRuns != 1 || neon.RatingRuns != 1 {
		t.Errorf("imported ModelEvidence = %+v, want 1 trial, 1 judge, 1 rating", neon)
	}
}

func TestScrubHostHomePathsEdgeCases(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"space after /home/", "/home/ dir /home/alice/work", "/home/ dir ~/work"},
		{"double slash", "/home//alice/secret", "~/secret"},
		{"newline delim", "/home/alice\nnext line", "~\nnext line"},
		{"markdown punct", "`/Users/bob` and | /Users/carol |", "`~` and | ~ |"},
	}
	for _, tc := range cases {
		if got := ScrubHostHomePaths(tc.in); got != tc.want {
			t.Errorf("%s: ScrubHostHomePaths(%q) = %q, want %q", tc.name, tc.in, got, tc.want)
		}
	}

	s := openT(t, filepath.Join(t.TempDir(), "ratings.db"))
	now := time.Date(2026, 11, 21, 3, 0, 0, 0, time.UTC)
	if _, err := s.db.Exec(
		`INSERT INTO session_ratings(session_id, project_root, repo_id, evaluated_at, outcome_score, token_efficiency, plan_alignment, skill_action, target_skill, summary)
		 VALUES ('sess-/home/alice/work', '', 'git:github.com/org/r', ?, 5, 4, 'matched', 'keep /home/alice/sk', 'golang', 'ok')`,
		now.UnixMilli(),
	); err != nil {
		t.Fatal(err)
	}
	exp, err := ExportSanitizedState(s, "", now.Add(-time.Hour))
	if err != nil {
		t.Fatalf("ExportSanitizedState: %v", err)
	}
	if exp.Schema != 16 {
		t.Fatalf("ExportSanitizedState.Schema = %d, want 16", exp.Schema)
	}
	if len(exp.SessionRatings) != 1 {
		t.Fatalf("SessionRatings = %+v, want 1 row", exp.SessionRatings)
	}
	r := exp.SessionRatings[0]
	if strings.Contains(r.SessionID, "/home/alice") || strings.Contains(r.SkillAction, "/home/alice") {
		t.Errorf("SessionRating leaked home path: %+v", r)
	}
	if r.SessionID != "sess-~/work" || r.SkillAction != "keep ~/sk" {
		t.Errorf("SessionRating = %+v, want scrubbed SessionID/SkillAction", r)
	}
}

func TestStateIOV14FieldsAndFutureSchemaRefusal(t *testing.T) {
	t.Parallel()
	src := openT(t, filepath.Join(t.TempDir(), "src.db"))
	now := time.Date(2026, 11, 22, 19, 0, 0, 0, time.UTC)

	// Must-fail: negative tokens or defects on TrialInput.
	for _, bad := range []TrialInput{
		{Run: "neg-tok", Status: "pass", Tokens: -1},
		{Run: "neg-def", Status: "pass", Defects: -1},
	} {
		if err := src.RecordTrialInput(bad); err == nil {
			t.Errorf("RecordTrialInput(%+v) succeeded, want error", bad)
		}
	}

	if err := src.RecordTrialInput(TrialInput{
		Run: "ab/1", Label: "eval=ab", Status: "pass", StartedAt: now, Seconds: 4,
		RepoID: "git:github.com/org/alpha", Model: "gemini-4-neon-high",
		Skill: "golang", Arm: "control", Tokens: 4200, Defects: 2,
	}); err != nil {
		t.Fatal(err)
	}
	if err := src.InsertBackgroundRun(BackgroundRunRow{
		TS: now.UnixMilli(), Kind: "auto", Outcome: "halted", HaltReason: "RATE_LIMIT", DurationMS: 300,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := src.db.Exec(
		`INSERT INTO turn_vets(project_root, repo_id, conversation_id, turn_num, intent, gate, score, suggested_skills, created_at) VALUES ('/Users/bob/alpha', 'git:github.com/org/alpha', 'c1', 1, 'TASK', 'PROCEED', 90, 'golang,fyr-bug', ?)`,
		now.UnixMilli(),
	); err != nil {
		t.Fatal(err)
	}
	if err := src.InsertOrchestrationRun(OrchestrationRunRow{
		ID: "orch-1", TS: now.Format(time.RFC3339), Kind: "swarm",
		ProjectRoot: "/Users/bob/alpha", RepoID: "git:github.com/org/alpha",
		Status: "COMPLETE", Units: 2, DefectRounds: 1, Passed: 2, DurationMS: 12000,
		WorkerModel: "gemini-4-neon-high", JudgeModel: "claude-opus-5-5-high", Verdict: "PASS",
	}); err != nil {
		t.Fatal(err)
	}

	exp, err := ExportSanitizedState(src, "", now.Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if exp.Schema != 16 || len(exp.OrchestrationRuns) != 1 || exp.OrchestrationRuns[0].ProjectRoot != "" {
		t.Fatalf("v16 export mismatch: %+v", exp)
	}

	dest := openT(t, filepath.Join(t.TempDir(), "dest.db"))
	// Must-fail: future schema 17 refused with ErrNewerSchema.
	if _, err := ImportSanitizedState(dest, SanitizedMetricsExport{Schema: 17}, false); !errors.Is(err, ErrNewerSchema) {
		t.Fatalf("ImportSanitizedState(schema 17) err = %v, want ErrNewerSchema", err)
	}
	c, err := ImportSanitizedState(dest, exp, false)
	if err != nil || c.OrchestrationRuns != 1 || c.BackgroundRuns != 1 || c.Trials != 1 || c.TurnVets != 1 {
		t.Fatalf("ImportSanitizedState v14 = (%+v, %v)", c, err)
	}
	// Legacy v13 payload imports cleanly.
	v13 := SanitizedMetricsExport{
		Schema:         13,
		BackgroundRuns: []BackgroundRunRow{{TS: now.Add(-time.Minute).UnixMilli(), Kind: "dream", Outcome: "pass", DurationMS: 100}},
	}
	if c13, err := ImportSanitizedState(dest, v13, false); err != nil || c13.BackgroundRuns != 1 {
		t.Fatalf("ImportSanitizedState v13 = (%+v, %v)", c13, err)
	}
}

func TestSuggestedSkills512RoundTripAndCommaTrim(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC)
	var skills20 []string
	for i := 1; i <= 20; i++ {
		skills20 = append(skills20, fmt.Sprintf("fyr-skill-name-%02d", i))
	}
	over256 := strings.Join(skills20, ",") // 359 bytes: > 256 and <= 512
	if len(over256) <= 256 || len(over256) > 512 {
		t.Fatalf("fixture over256 len = %d, want (256, 512]", len(over256))
	}

	var skills40 []string
	for i := 1; i <= 40; i++ {
		skills40 = append(skills40, fmt.Sprintf("fyr-skill-name-%02d", i))
	}
	over512 := strings.Join(skills40, ",") // 719 bytes: > 512
	if len(over512) <= 512 {
		t.Fatalf("fixture over512 len = %d, want > 512", len(over512))
	}

	// Verify ingest normalization trims cleanly on comma boundaries at 512 bytes.
	norm := normalizeSuggestedSkillsCSV(over512)
	if len(norm) > 512 || len(norm) <= 256 {
		t.Fatalf("normalizeSuggestedSkillsCSV len = %d, want (256, 512]", len(norm))
	}
	wantSet := map[string]bool{}
	for _, sk := range skills40 {
		wantSet[sk] = true
	}
	for _, tok := range strings.Split(norm, ",") {
		if !wantSet[tok] {
			t.Fatalf("normalizeSuggestedSkillsCSV truncated token mid-name: %q in %q", tok, norm)
		}
	}

	// Round-trip both >256-byte and >512-byte suggested_skills through export and import.
	src := openT(t, filepath.Join(t.TempDir(), "src.db"))
	for i, sk := range []string{over256, over512} {
		if _, err := src.db.Exec(
			`INSERT INTO turn_vets(project_root, repo_id, conversation_id, turn_num, intent, gate, score, suggested_skills, created_at) VALUES ('/p/a', 'git:github.com/org/alpha', 'c-long', ?, 'TASK', 'PROCEED', 90, ?, ?)`,
			i+1, sk, now.UnixMilli(),
		); err != nil {
			t.Fatal(err)
		}
	}

	exp, err := ExportSanitizedState(src, "", now.Add(-time.Hour))
	if err != nil {
		t.Fatalf("ExportSanitizedState: %v", err)
	}
	if len(exp.TurnVets) != 2 {
		t.Fatalf("exported TurnVets = %d, want 2", len(exp.TurnVets))
	}
	if exp.TurnVets[0].SuggestedSkills != over256 {
		t.Errorf("exported >256 suggested_skills = %q (len %d), want exact %q (len %d)", exp.TurnVets[0].SuggestedSkills, len(exp.TurnVets[0].SuggestedSkills), over256, len(over256))
	}
	if exp.TurnVets[1].SuggestedSkills != norm {
		t.Errorf("exported >512 suggested_skills = %q (len %d), want comma-trimmed %q (len %d)", exp.TurnVets[1].SuggestedSkills, len(exp.TurnVets[1].SuggestedSkills), norm, len(norm))
	}

	dest := openT(t, filepath.Join(t.TempDir(), "dest.db"))
	if _, err := ImportSanitizedState(dest, exp, false); err != nil {
		t.Fatalf("ImportSanitizedState: %v", err)
	}
	var got1, got2 string
	if err := dest.db.QueryRow(`SELECT suggested_skills FROM turn_vets WHERE conversation_id = 'c-long' AND turn_num = 1`).Scan(&got1); err != nil {
		t.Fatal(err)
	}
	if err := dest.db.QueryRow(`SELECT suggested_skills FROM turn_vets WHERE conversation_id = 'c-long' AND turn_num = 2`).Scan(&got2); err != nil {
		t.Fatal(err)
	}
	if got1 != over256 {
		t.Errorf("imported >256 suggested_skills = %q (len %d), want exact %q (len %d)", got1, len(got1), over256, len(over256))
	}
	if got2 != norm {
		t.Errorf("imported >512 suggested_skills = %q (len %d), want comma-trimmed %q (len %d)", got2, len(got2), norm, len(norm))
	}

	// Direct import of an untrimmed >512 payload must also trim cleanly on comma boundaries.
	rawPayload := SanitizedMetricsExport{
		Schema: 14,
		TurnVets: []SanitizedTurnVet{{
			RepoID: "git:github.com/org/alpha", ConversationID: "c-raw", TurnNum: 1,
			Intent: "TASK", Gate: "PROCEED", Score: 90, SuggestedSkills: over512, CreatedAt: now.UnixMilli(),
		}},
	}
	if _, err := ImportSanitizedState(dest, rawPayload, false); err != nil {
		t.Fatalf("ImportSanitizedState raw >512: %v", err)
	}
	var gotRaw string
	if err := dest.db.QueryRow(`SELECT suggested_skills FROM turn_vets WHERE conversation_id = 'c-raw' AND turn_num = 1`).Scan(&gotRaw); err != nil {
		t.Fatal(err)
	}
	if gotRaw != norm {
		t.Errorf("imported raw >512 suggested_skills = %q (len %d), want comma-trimmed %q (len %d)", gotRaw, len(gotRaw), norm, len(norm))
	}
}

func TestExportSanitizedStateUnixSecondsSinceFilter(t *testing.T) {
	t.Parallel()
	src := openT(t, filepath.Join(t.TempDir(), "src.db"))
	since := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	const repo = "git:github.com/org/sec"
	oldSec := since.Add(-2 * time.Hour).Unix()
	curSec := since.Add(2 * time.Hour).Unix()
	curStartOnlySec := since.Add(3 * time.Hour).Unix()
	curMS := since.Add(4 * time.Hour).UnixMilli()

	if _, err := src.db.Exec(`INSERT INTO sessions(id, vendor, project_root, repo_id, started_at, ended_at) VALUES
		('s-old-sec', 'agy', '/p/a', ?, ?, ?),
		('s-cur-sec', 'agy', '/p/a', ?, ?, ?),
		('s-start-only-sec', 'agy', '/p/a', ?, ?, NULL),
		('s-cur-ms', 'agy', '/p/a', ?, ?, ?),
		('s-zero', 'agy', '/p/a', ?, 0, 0),
		('s-null', 'agy', '/p/a', ?, NULL, NULL)`,
		repo, oldSec, oldSec+60,
		repo, curSec, curSec+60,
		repo, curStartOnlySec,
		repo, curMS, curMS+60000,
		repo, repo,
	); err != nil {
		t.Fatal(err)
	}

	exp, err := ExportSanitizedState(src, repo, since)
	if err != nil {
		t.Fatalf("ExportSanitizedState: %v", err)
	}
	var gotIDs []string
	for _, s := range exp.Sessions {
		gotIDs = append(gotIDs, s.ID)
	}
	slices.Sort(gotIDs)
	wantIDs := []string{"s-cur-ms", "s-cur-sec", "s-start-only-sec"}
	if !slices.Equal(gotIDs, wantIDs) {
		t.Fatalf("exported session IDs = %v, want %v", gotIDs, wantIDs)
	}
}

func insertAtomicMetricsBatchT(t *testing.T, s *Store, idx int, ts time.Time) {
	t.Helper()
	tx, err := s.db.Begin()
	if err != nil {
		t.Fatalf("begin batch %d: %v", idx, err)
	}
	ms := ts.UnixMilli()
	sid := fmt.Sprintf("sess-%03d", idx)
	run := fmt.Sprintf("run-%03d", idx)
	oid := fmt.Sprintf("orch-%03d", idx)
	const repo = "git:github.com/org/snap"
	stmts := []struct {
		q    string
		args []any
	}{
		{`INSERT INTO sessions(id, vendor, project_root, repo_id, model, outcome, run, started_at, ended_at) VALUES (?, 'agy', '/p', ?, 'gemini-4-neon-high', 'pass', ?, ?, ?)`, []any{sid, repo, run, ms, ms + 1000}},
		{`INSERT INTO steps(session_id, ext_id, ts, kind, tool) VALUES (?, ?, ?, 'tool', 'Bash')`, []any{sid, sid + ":1", ms}},
		{`INSERT INTO events(session_id, ts, kind, ref, value) VALUES (?, ?, 'commit', ?, '')`, []any{sid, ms, sid}},
		{`INSERT INTO trials(run, label, harness, status, cause, started_at, seconds) VALUES (?, 'eval=s', 'h1', 'pass', '', ?, 5)`, []any{run, ms}},
		{`INSERT INTO turn_vets(project_root, repo_id, conversation_id, turn_num, intent, gate, score, created_at) VALUES ('/p', ?, ?, 1, 'TASK', 'PROCEED', 90, ?)`, []any{repo, sid, ms}},
		{`INSERT INTO session_ratings(session_id, project_root, repo_id, evaluated_at, outcome_score, token_efficiency, plan_alignment, skill_action, target_skill, summary) VALUES (?, '/p', ?, ?, 5, 5, 'matched', 'none', '', 'ok')`, []any{sid, repo, ms}},
		{`INSERT INTO judge_verdicts(ts, project_root, repo_id, target, model, fallback_reason, criterion_hash, verdict) VALUES (?, '/p', ?, ?, 'claude-opus-5-5-high', '', 'h', 'PASS')`, []any{ms, repo, sid}},
		{`INSERT INTO background_runs(ts, kind, outcome, duration_ms, projects_checked, proposals_written, ratings_written, worker_ran, applied) VALUES (?, 'dream', 'pass', 100, 1, 0, 0, 0, 0)`, []any{ms}},
		{`INSERT INTO orchestration_runs(id, ts, kind, project_root, repo_id, status, units, defect_rounds, passed, failed, duration_ms) VALUES (?, ?, 'swarm', '/p', ?, 'COMPLETE', 1, 0, 1, 0, 500)`, []any{oid, ts.UTC().Format(time.RFC3339), repo}},
	}
	for _, st := range stmts {
		if _, err := tx.Exec(st.q, st.args...); err != nil {
			_ = tx.Rollback()
			t.Fatalf("batch %d exec %q: %v", idx, st.q, err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit batch %d: %v", idx, err)
	}
}

func TestExportSanitizedStateTransactionalSnapshot(t *testing.T) {
	t.Parallel()
	dbPath := filepath.Join(t.TempDir(), "snap.db")
	writer := openT(t, dbPath)
	reader := openT(t, dbPath)
	base := time.Date(2026, 11, 24, 10, 0, 0, 0, time.UTC)
	insertAtomicMetricsBatchT(t, writer, 0, base)

	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer close(done)
		for i := 1; i <= 25; i++ {
			insertAtomicMetricsBatchT(t, writer, i, base.Add(time.Duration(i)*time.Second))
		}
	}()

	exports := 0
	for {
		exp, err := ExportSanitizedState(reader, "", time.Time{})
		if err != nil {
			t.Fatalf("ExportSanitizedState during concurrent writes: %v", err)
		}
		exports++
		n := len(exp.Sessions)
		if len(exp.Steps) != n || len(exp.Events) != n || len(exp.Trials) != n ||
			len(exp.TurnVets) != n || len(exp.SessionRatings) != n || len(exp.JudgeVerdicts) != n ||
			len(exp.BackgroundRuns) != n || len(exp.OrchestrationRuns) != n {
			t.Fatalf("torn cross-table snapshot on export #%d: sessions=%d steps=%d events=%d trials=%d vets=%d ratings=%d verdicts=%d bg=%d orch=%d",
				exports, n, len(exp.Steps), len(exp.Events), len(exp.Trials),
				len(exp.TurnVets), len(exp.SessionRatings), len(exp.JudgeVerdicts),
				len(exp.BackgroundRuns), len(exp.OrchestrationRuns))
		}
		select {
		case <-done:
			wg.Wait()
		default:
			runtime.Gosched()
			continue
		}
		break
	}

	// Deterministic pinned-conn snapshot check: verifies all 9 table helpers
	// read strictly from the caller's pinned DEFERRED snapshot conn (while the
	// concurrent writer loop above exercises ExportSanitizedState's own BEGIN DEFERRED).
	ctx := context.Background()
	conn, err := reader.db.Conn(ctx)
	if err != nil {
		t.Fatalf("reader Conn: %v", err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, `BEGIN DEFERRED`); err != nil {
		t.Fatalf("BEGIN DEFERRED: %v", err)
	}
	defer func() { _, _ = conn.ExecContext(ctx, `ROLLBACK`) }()
	var anchored int
	if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM sessions`).Scan(&anchored); err != nil {
		t.Fatalf("anchor snapshot: %v", err)
	}
	insertAtomicMetricsBatchT(t, writer, 99, base.Add(99*time.Second))
	snap, err := exportSanitizedStateConn(ctx, conn, "", time.Time{})
	if err != nil {
		t.Fatalf("exportSanitizedStateConn: %v", err)
	}
	if len(snap.Sessions) != anchored || len(snap.Steps) != anchored || len(snap.Events) != anchored ||
		len(snap.Trials) != anchored || len(snap.TurnVets) != anchored || len(snap.SessionRatings) != anchored ||
		len(snap.JudgeVerdicts) != anchored || len(snap.BackgroundRuns) != anchored || len(snap.OrchestrationRuns) != anchored {
		t.Fatalf("pinned conn snapshot leaked post-anchor write (anchored=%d): sessions=%d steps=%d events=%d trials=%d vets=%d ratings=%d verdicts=%d bg=%d orch=%d",
			anchored, len(snap.Sessions), len(snap.Steps), len(snap.Events), len(snap.Trials),
			len(snap.TurnVets), len(snap.SessionRatings), len(snap.JudgeVerdicts),
			len(snap.BackgroundRuns), len(snap.OrchestrationRuns))
	}
}

type pragmaFailQueryer struct {
	inner sqlQueryer
	err   error
}

func (p pragmaFailQueryer) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if strings.HasPrefix(strings.TrimSpace(query), "PRAGMA table_info(") {
		return nil, p.err
	}
	return p.inner.QueryContext(ctx, query, args...)
}

func TestSchemaTableColsErrorAndCtxPropagation(t *testing.T) {
	t.Parallel()
	s := openT(t, filepath.Join(t.TempDir(), "cols.db"))
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)

	// Must-pass: allowlisted table returns expected columns with nil error.
	cols, err := schemaTableCols(context.Background(), s.db, "trials")
	if err != nil || !cols["skill_loaded"] || !cols["started_at"] {
		t.Fatalf("schemaTableCols(trials) = (%v, %v), want skill_loaded & started_at", cols, err)
	}
	// Must-fail: unsupported table name is refused before querying.
	if _, err := schemaTableCols(context.Background(), s.db, "sessions"); err == nil {
		t.Errorf("schemaTableCols(sessions) = nil, want unsupported table error")
	}

	// Must-fail: PRAGMA table_info error must propagate instead of silently dropping
	// orchestration_runs rows or zeroing optional columns.
	errBoom := errors.New("injected pragma failure")
	fq := pragmaFailQueryer{inner: s.db, err: errBoom}
	if _, err := schemaTableCols(context.Background(), fq, "trials"); !errors.Is(err, errBoom) {
		t.Errorf("schemaTableCols PRAGMA err = %v, want %v", err, errBoom)
	}
	if _, err := exportSanitizedTrials(context.Background(), fq, "", 0); !errors.Is(err, errBoom) {
		t.Errorf("exportSanitizedTrials PRAGMA err = %v, want %v", err, errBoom)
	}
	if _, err := exportSanitizedTurnVets(context.Background(), fq, "", 0); !errors.Is(err, errBoom) {
		t.Errorf("exportSanitizedTurnVets PRAGMA err = %v, want %v", err, errBoom)
	}
	if _, err := exportSanitizedVerdicts(context.Background(), fq, "", 0); !errors.Is(err, errBoom) {
		t.Errorf("exportSanitizedVerdicts PRAGMA err = %v, want %v", err, errBoom)
	}
	if _, err := exportSanitizedOrchestrationRuns(context.Background(), fq, "", time.Time{}); !errors.Is(err, errBoom) {
		t.Errorf("exportSanitizedOrchestrationRuns PRAGMA err = %v, want %v", err, errBoom)
	}
	if _, err := queryBackgroundRuns(context.Background(), fq, time.Time{}, time.Time{}); !errors.Is(err, errBoom) {
		t.Errorf("queryBackgroundRuns PRAGMA err = %v, want %v", err, errBoom)
	}

	// Must-fail: canceled context must fail schemaTableCols and callers cleanly.
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := schemaTableCols(cctx, s.db, "trials"); !errors.Is(err, context.Canceled) {
		t.Errorf("schemaTableCols canceled ctx err = %v, want context.Canceled", err)
	}
	if _, err := exportSanitizedOrchestrationRuns(cctx, s.db, "", time.Time{}); !errors.Is(err, context.Canceled) {
		t.Errorf("exportSanitizedOrchestrationRuns canceled ctx err = %v, want context.Canceled", err)
	}
	if _, err := queryBackgroundRuns(cctx, s.db, time.Time{}, time.Time{}); !errors.Is(err, context.Canceled) {
		t.Errorf("queryBackgroundRuns canceled ctx err = %v, want context.Canceled", err)
	}
	if _, err := exportSanitizedStateConn(cctx, s.db, "", time.Time{}); !errors.Is(err, context.Canceled) {
		t.Errorf("exportSanitizedStateConn canceled ctx err = %v, want context.Canceled", err)
	}

	// Must-pass: valid TrialSkillLoadStats works; closed DB must return error instead of (0,0,nil).
	if err := s.RecordTrial(Trial{
		Run: "r-skill-1", Label: "eval=a", Harness: "h1", Status: "pass",
		StartedAt: now, Seconds: 3, SkillLoaded: 1,
	}); err != nil {
		t.Fatal(err)
	}
	loaded, checked, err := s.TrialSkillLoadStats("", now.Add(-time.Hour), now.Add(time.Hour))
	if err != nil || loaded != 1 || checked != 1 {
		t.Fatalf("TrialSkillLoadStats = (%d, %d, %v), want (1, 1, nil)", loaded, checked, err)
	}
	closed := openT(t, filepath.Join(t.TempDir(), "closed.db"))
	if err := closed.Close(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := closed.TrialSkillLoadStats("", now.Add(-time.Hour), now.Add(time.Hour)); err == nil {
		t.Errorf("TrialSkillLoadStats on closed DB = nil, want non-nil error")
	}
}

func TestExportSanitizedStateClipsRepoIDCriterionHashAndTrialsMS(t *testing.T) {
	t.Parallel()
	s := openT(t, filepath.Join(t.TempDir(), "clip.db"))
	base := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	ms := base.UnixMilli()

	longRepo := "git:github.com/org/" + strings.Repeat("r", 300)
	longHash := strings.Repeat("h", 200)
	secretTok := strings.Join([]string{"gh", "p_", "POISONEDREPOID1234567890ABCD"}, "")
	homeRepo := "/Users/alice/private/repo"

	// Insert raw rows directly to simulate poisoned/unclipped local DB contents.
	stmts := []struct {
		q    string
		args []any
	}{
		{`INSERT INTO sessions(id, vendor, project_root, repo_id, model, outcome, run, started_at, ended_at) VALUES ('s-long', 'agy', '/p', ?, 'gemini-4-neon-high', 'pass', 'run-at', ?, ?)`, []any{longRepo, ms, ms}},
		{`INSERT INTO sessions(id, vendor, project_root, repo_id, model, outcome, run, started_at, ended_at) VALUES ('s-sec', 'agy', '/p', ?, 'gemini-4-neon-high', 'pass', 'run-old', ?, ?)`, []any{secretTok, ms - 1, ms - 1}},
		{`INSERT INTO sessions(id, vendor, project_root, repo_id, model, outcome, run, started_at, ended_at) VALUES ('s-home', 'agy', '/p', ?, 'gemini-4-neon-high', 'pass', '', ?, ?)`, []any{homeRepo, ms, ms}},
		{`INSERT INTO trials(run, label, harness, status, cause, started_at, seconds) VALUES ('run-old', 'eval=t', 'h1', 'pass', '', ?, 2)`, []any{ms - 1}},
		{`INSERT INTO trials(run, label, harness, status, cause, started_at, seconds) VALUES ('run-at', 'eval=t', 'h1', 'pass', '', ?, 2)`, []any{ms}},
		{`INSERT INTO turn_vets(project_root, repo_id, conversation_id, turn_num, intent, gate, score, created_at) VALUES ('/p', ?, 's-long', 1, 'TASK', 'PROCEED', 90, ?)`, []any{longRepo, ms}},
		{`INSERT INTO turn_vets(project_root, repo_id, conversation_id, turn_num, intent, gate, score, created_at) VALUES ('/p', ?, 's-sec', 1, 'TASK', 'PROCEED', 90, ?)`, []any{secretTok, ms}},
		{`INSERT INTO session_ratings(session_id, project_root, repo_id, evaluated_at, outcome_score, token_efficiency, plan_alignment, skill_action, target_skill, summary) VALUES ('s-long', '/p', ?, ?, 5, 5, 'matched', 'none', '', 'ok')`, []any{longRepo, ms}},
		{`INSERT INTO session_ratings(session_id, project_root, repo_id, evaluated_at, outcome_score, token_efficiency, plan_alignment, skill_action, target_skill, summary) VALUES ('s-sec', '/p', ?, ?, 5, 5, 'matched', 'none', '', 'ok')`, []any{secretTok, ms}},
		{`INSERT INTO judge_verdicts(ts, project_root, repo_id, target, model, fallback_reason, criterion_hash, verdict) VALUES (?, '/p', ?, 't1', 'claude-opus-5-5-high', '', ?, 'PASS')`, []any{ms, longRepo, longHash}},
		{`INSERT INTO judge_verdicts(ts, project_root, repo_id, target, model, fallback_reason, criterion_hash, verdict) VALUES (?, '/p', ?, 't2', 'claude-opus-5-5-high', '', ?, 'PASS')`, []any{ms, secretTok, secretTok}},
	}
	for _, st := range stmts {
		if _, err := s.db.Exec(st.q, st.args...); err != nil {
			t.Fatalf("seed %q: %v", st.q, err)
		}
	}

	// Exact millisecond since filter: ms-1 trial/session excluded, ms trial included.
	exp, err := ExportSanitizedState(s, "", base)
	if err != nil {
		t.Fatalf("ExportSanitizedState: %v", err)
	}
	raw, err := json.Marshal(exp)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{secretTok, "/Users/alice/"} {
		if strings.Contains(string(raw), forbidden) {
			t.Errorf("export leaked %q:\n%s", forbidden, string(raw))
		}
	}
	if len(exp.Trials) != 1 || exp.Trials[0].Run != "run-at" || exp.Trials[0].StartedAt != ms {
		t.Errorf("trials at exact ms since = %+v, want only run-at (%d)", exp.Trials, ms)
	}
	for _, sess := range exp.Sessions {
		if len(sess.RepoID) > 256 {
			t.Errorf("session %s RepoID len=%d, want <= 256", sess.ID, len(sess.RepoID))
		}
		if sess.ID == "s-home" && sess.RepoID != "~/private/repo" {
			t.Errorf("session s-home RepoID = %q, want ~/private/repo", sess.RepoID)
		}
	}
	for _, tv := range exp.TurnVets {
		if len(tv.RepoID) > 256 {
			t.Errorf("turn_vet %s RepoID len=%d, want <= 256", tv.ConversationID, len(tv.RepoID))
		}
	}
	for _, rt := range exp.SessionRatings {
		if len(rt.RepoID) > 256 {
			t.Errorf("rating %s RepoID len=%d, want <= 256", rt.SessionID, len(rt.RepoID))
		}
	}
	for _, v := range exp.JudgeVerdicts {
		if len(v.RepoID) > 256 {
			t.Errorf("verdict %s RepoID len=%d, want <= 256", v.Target, len(v.RepoID))
		}
		if len(v.CriterionHash) > 128 {
			t.Errorf("verdict %s CriterionHash len=%d, want <= 128", v.Target, len(v.CriterionHash))
		}
	}
}
