package show

import (
	"database/sql"
	"path/filepath"
	"slices"
	"testing"
	"time"

	r "github.com/kesokaj/fyr/internal/metrics/report"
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

func TestDoDClosedFyrCloseAndNonMainExclusion(t *testing.T) {
	t.Parallel()
	since := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	now := since.Add(24 * time.Hour)
	sum := NewSummary(since, now)

	cases := []struct {
		sess   Sess
		steps  []Stp
		events []SessEvent
	}{
		{
			// Main session closed by bare `fyr close` (normalized by ingest.Verb).
			sess:   Sess{ID: "m-close-bare", Vendor: "agy"},
			steps:  []Stp{{Ext: "1", Kind: "tool", Tool: "Bash", Verbs: []string{"fyr close"}}},
			events: []SessEvent{{Kind: "commit", Ref: "c1"}},
		},
		{
			// Main session closed by flag-bearing `fyr close --id --title --body-file`.
			sess:   Sess{ID: "m-close-flags", Vendor: "agy"},
			steps:  []Stp{{Ext: "2", Kind: "tool", Tool: "Bash", Verbs: []string{"fyr close --id --title --body-file"}}},
			events: []SessEvent{{Kind: "commit", Ref: "c2"}},
		},
		{
			// Must-fail: `fyr record add --title` (ingest.Verb strips positional args) must NOT trigger isClosingVerb.
			sess:   Sess{ID: "m-record-other", Vendor: "agy"},
			steps:  []Stp{{Ext: "3", Kind: "tool", Tool: "Bash", Verbs: []string{"fyr record add --title"}}},
			events: []SessEvent{{Kind: "commit", Ref: "c3"}},
		},
		{
			// Must-fail: failed, denied, or --help/-h `fyr close` must NOT credit closure.
			sess: Sess{ID: "m-close-bad", Vendor: "agy"},
			steps: []Stp{
				{Ext: "4", Kind: "tool", Tool: "Bash", IsErr: true, Verbs: []string{"fyr close --id"}},
				{Ext: "5", Kind: "tool", Tool: "Bash", Denied: true, Verbs: []string{"fyr close --id"}},
				{Ext: "6", Kind: "tool", Tool: "Bash", Verbs: []string{"fyr close --help"}},
				{Ext: "6b", Kind: "tool", Tool: "Bash", Verbs: []string{"fyr close -h"}},
			},
			events: []SessEvent{{Kind: "commit", Ref: "c4"}},
		},
		{
			// Must-exclude: headless worker (Parent=="" but Agent!="").
			sess:   Sess{ID: "w-headless", Vendor: "agy", Agent: "reviewer"},
			steps:  []Stp{{Ext: "7", Kind: "tool", Tool: "Bash", Verbs: []string{"fyr close --id"}}},
			events: []SessEvent{{Kind: "commit", Ref: "c5"}, {Kind: "handoff", Ref: "h5"}},
		},
		{
			// Must-exclude: subagent (Parent!="").
			sess:   Sess{ID: "s-child", Vendor: "agy", Parent: "m-close-bare", Agent: "explorer"},
			events: []SessEvent{{Kind: "commit", Ref: "c6"}, {Kind: "handoff", Ref: "h6"}},
		},
	}
	for _, tc := range cases {
		sum.Add(tc.sess, tc.steps)
		sum.AddSessionEvents(tc.sess, tc.events)
	}
	got := sum.A.DoDClosed["agy"]
	if got.Closed != 2 || got.Ambiguous != 0 || got.Of != 4 {
		t.Fatalf("DoDClosed = %+v, want Closed=2 Ambiguous=0 Of=4", got)
	}
	if sum.Sessions["agy"] != 4 {
		t.Fatalf("Sessions[agy] = %d, want 4 (headless worker must be excluded)", sum.Sessions["agy"])
	}
	if sum.Subagents["agy"]["reviewer"] != 1 || sum.Subagents["agy"]["explorer"] != 1 {
		t.Fatalf("Subagents[agy] = %+v, want reviewer=1 explorer=1", sum.Subagents["agy"])
	}
	if isClosingVerb("fyr record add --title") || isClosingVerb("fyr record add handoff --title") {
		t.Fatalf("isClosingVerb must reject fyr record add verbs")
	}
	if !HasClosingStep(cases[0].steps) || !HasClosingStep(cases[1].steps) {
		t.Fatalf("HasClosingStep must accept successful fyr close steps")
	}
	if HasClosingStep(cases[2].steps) || HasClosingStep(cases[3].steps) {
		t.Fatalf("HasClosingStep must reject non-closing or failed/help steps")
	}
	if !IsMainSession(cases[0].sess) || IsMainSession(cases[4].sess) || IsMainSession(cases[5].sess) {
		t.Fatalf("IsMainSession mismatch for main/headless/subagent")
	}
}

func TestConvVetsWithBlankRemainder(t *testing.T) {
	t.Parallel()
	sb := &SecondBrainAcc{
		ByConv: map[string][2]int{"m1": {2, 1}},
	}
	sb.SB.TurnVets = 5
	sb.SB.TimedOutTurns = 3
	got := convVetsWithBlankRemainder(sb)
	if got["m1"] != [2]int{2, 1} || got[""] != [2]int{3, 2} {
		t.Fatalf("convVetsWithBlankRemainder = %+v, want m1=[2 1] ''=[3 2]", got)
	}
}

func TestBuildAgentRolesAccountsUnlinkedTurnVets(t *testing.T) {
	t.Parallel()
	all := []Sess{
		{ID: "m1", Vendor: "agy"},
		{ID: "r1", Vendor: "agy", Parent: "m1", Agent: "reviewer"},
	}
	steps := map[string][]Stp{
		"m1": {{Ext: "1", Kind: "tool", Tool: "Read"}},
		"r1": {{Ext: "2", Kind: "tool", Tool: "Bash"}},
	}

	// Case 1: all convVets match in-window sessions -> zero extra "unlinked" row, order preserved.
	matchedOnly := BuildAgentRoles(all, steps, map[string][2]int{
		"m1": {3, 1},
		"r1": {2, 0},
	})
	if len(matchedOnly) != 2 || matchedOnly[0].Role != "main" || matchedOnly[1].Role != "reviewer" {
		t.Fatalf("matched-only roles = %+v, want [main reviewer] with zero unlinked row", matchedOnly)
	}

	// Case 2: unmatched convVets (out-of-window ID + blank ID) reconcile into "unlinked" row.
	withUnlinked := BuildAgentRoles(all, steps, map[string][2]int{
		"m1":         {3, 1},
		"r1":         {2, 0},
		"out-of-win": {4, 2},
		"":           {1, 1},
	})
	if len(withUnlinked) != 3 {
		t.Fatalf("roles len = %d (%+v), want 3", len(withUnlinked), withUnlinked)
	}
	if withUnlinked[0].Role != "main" || withUnlinked[1].Role != "reviewer" || withUnlinked[2].Role != "unlinked" {
		t.Fatalf("role order = [%s %s %s], want [main reviewer unlinked]",
			withUnlinked[0].Role, withUnlinked[1].Role, withUnlinked[2].Role)
	}
	u := withUnlinked[2]
	if u.Sessions != 0 || u.TurnVets != 5 || u.TimedOutTurns != 3 || u.TimeoutRatePct == nil || *u.TimeoutRatePct != 60 {
		t.Fatalf("unlinked row = %+v, want Sessions=0 TurnVets=5 TimedOutTurns=3 TimeoutRatePct=60", u)
	}
	var sumVets, sumTimed int
	for _, row := range withUnlinked {
		sumVets += row.TurnVets
		sumTimed += row.TimedOutTurns
	}
	if sumVets != 10 || sumTimed != 4 {
		t.Fatalf("reconciled sums = (%d, %d), want (10, 4)", sumVets, sumTimed)
	}

	// Case 3: no sessions in window, only unmatched turn_vets -> still emits "unlinked" row.
	onlyUnlinked := BuildAgentRoles(nil, nil, map[string][2]int{"orphan": {2, 1}})
	if len(onlyUnlinked) != 1 || onlyUnlinked[0].Role != "unlinked" || onlyUnlinked[0].TurnVets != 2 || onlyUnlinked[0].TimedOutTurns != 1 {
		t.Fatalf("onlyUnlinked = %+v, want single unlinked row (2, 1)", onlyUnlinked)
	}
}

func TestSummarizeCohortExcludesHeadlessWorkers(t *testing.T) {
	t.Parallel()
	d := Deps{}
	all := []Sess{
		{ID: "m1", Vendor: "agy", Root: "/proj/a"},
		{ID: "w1", Vendor: "agy", Root: "/proj/a", Agent: "reviewer"},
		{ID: "s1", Vendor: "agy", Root: "/proj/a", Parent: "m1", Agent: "builder"},
	}
	cm := d.summarizeCohort(all, nil, nil, "2026-12-01", "2026-12-25", Options{}, "")
	if cm.Sessions != 1 {
		t.Fatalf("summarizeCohort Sessions = %d, want 1 (headless worker and subagent excluded)", cm.Sessions)
	}
}

func TestClassifyModelFamilyExcludesSyntheticLabels(t *testing.T) {
	t.Parallel()
	cases := []struct {
		model string
		want  string
	}{
		{"orchestrator(gemini-4-neon-high)", ""},
		{"ORCHESTRATOR(claude-opus-4-6)", ""},
		{"  orchestrator(gpt-5)  ", ""},
		{"panel:2/3", ""},
		{"PANEL:gemini+claude", ""},
		{"", ""},
		{"   ", ""},
		{"unknown", ""},
		{"  UNKNOWN  ", ""},
		{"gemini-4-neon-high", "gemini"},
		{"claude-opus-4-6", "anthropic"},
		{"gpt-5", "other"},
	}
	for _, tc := range cases {
		if got := ClassifyModelFamily(tc.model); got != tc.want {
			t.Errorf("ClassifyModelFamily(%q) = %q, want %q", tc.model, got, tc.want)
		}
	}
	if SameModelFamily("gemini-4-neon-high", "orchestrator(gemini-4-neon-high)") {
		t.Fatalf("SameModelFamily must return false for orchestrator(...) synthetic label")
	}
	if SameModelFamily("panel:2/3", "panel:2/3") {
		t.Fatalf("SameModelFamily must return false for panel:... synthetic label")
	}
	if SameModelFamily("unknown", "unknown") {
		t.Fatalf("SameModelFamily must return false for unknown sentinel labels")
	}
	var ws r.WorkSummary
	AddWaveWorkerCounts(&ws, "PASS", "unknown", "PASS", "unknown", "PASS")
	if ws.JudgeFallback != 0 {
		t.Fatalf("AddWaveWorkerCounts(unknown, unknown) JudgeFallback = %d, want 0", ws.JudgeFallback)
	}
}

func TestDoDClosedExcludesOneTurnZeroToolMainProbes(t *testing.T) {
	t.Parallel()
	since := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	now := since.Add(24 * time.Hour)
	sum := NewSummary(since, now)

	cases := []struct {
		sess   Sess
		steps  []Stp
		events []SessEvent
	}{
		{
			// Excluded: 1-turn user + assistant reply, 0 tools, no commit/ambiguous/handoff.
			sess: Sess{ID: "probe-assistant", Vendor: "agy"},
			steps: []Stp{
				{Ext: "u1", Kind: "user"},
				{Ext: "a1", Kind: "assistant"},
			},
		},
		{
			// Excluded: 1-turn user + generation reply (multiple generations), 0 tools, no commit/ambiguous/handoff.
			sess: Sess{ID: "probe-generation", Vendor: "agy"},
			steps: []Stp{
				{Ext: "u2", Kind: "user"},
				{Ext: "g1", Kind: "generation"},
				{Ext: "g2", Kind: "generation"},
			},
		},
		{
			// Included: 0-step synthetic fixture (preserves TestShowOutcomeFromEvents).
			sess: Sess{ID: "synthetic-zero-steps", Vendor: "agy"},
		},
		{
			// Included: 1-turn zero-tool session with commit event.
			sess: Sess{ID: "one-turn-commit", Vendor: "agy"},
			steps: []Stp{
				{Ext: "u3", Kind: "user"},
				{Ext: "a3", Kind: "assistant"},
			},
			events: []SessEvent{{Kind: "commit", Ref: "c1"}},
		},
		{
			// Included: 1-turn zero-tool session with ambiguous commit event.
			sess: Sess{ID: "one-turn-ambiguous", Vendor: "agy"},
			steps: []Stp{
				{Ext: "u4", Kind: "user"},
				{Ext: "a4", Kind: "assistant"},
			},
			events: []SessEvent{{Kind: "commit", Value: "ambiguous", Ref: "c2"}},
		},
		{
			// Included: 1-turn zero-tool session with handoff event.
			sess: Sess{ID: "one-turn-handoff", Vendor: "agy"},
			steps: []Stp{
				{Ext: "u5", Kind: "user"},
				{Ext: "g5", Kind: "generation"},
			},
			events: []SessEvent{{Kind: "handoff", Ref: "h1"}},
		},
		{
			// Included: 1-turn session that used a tool.
			sess: Sess{ID: "one-turn-tool", Vendor: "agy"},
			steps: []Stp{
				{Ext: "u6", Kind: "user"},
				{Ext: "t6", Kind: "tool", Tool: "Read"},
				{Ext: "a6", Kind: "assistant"},
			},
		},
		{
			// Included: multi-turn zero-tool session (userSteps == 2).
			sess: Sess{ID: "two-turn-zero-tool", Vendor: "agy"},
			steps: []Stp{
				{Ext: "u7", Kind: "user"},
				{Ext: "a7", Kind: "assistant"},
				{Ext: "u8", Kind: "user"},
				{Ext: "a8", Kind: "assistant"},
			},
		},
		{
			// Included: 1-turn session with no reply step (replySteps == 0).
			sess: Sess{ID: "one-turn-no-reply", Vendor: "agy"},
			steps: []Stp{
				{Ext: "u9", Kind: "user"},
			},
		},
	}

	for _, tc := range cases {
		sum.Add(tc.sess, tc.steps)
		sum.AddSessionEvents(tc.sess, tc.events)
	}
	got := sum.A.DoDClosed["agy"]
	if got.Of != 7 || got.Closed != 0 || got.Ambiguous != 0 {
		t.Fatalf("DoDClosed = %+v, want Of=7 Closed=0 Ambiguous=0 (only the 2 one-turn zero-tool probes excluded)", got)
	}
}

func TestNormJudgeVerdictAndCauseNumbers(t *testing.T) {
	t.Parallel()
	cases := []struct {
		raw  string
		want string
	}{
		{"PASS", "PASS"},
		{"  pass ", "PASS"},
		{"FAIL", "FAIL"},
		{"FAIL_VERIFY", "FAIL"},
		{"ERROR", ""},
		{"error", ""},
		{"ESCALATE", ""},
		{"", ""},
	}
	for _, tc := range cases {
		if got := NormJudgeVerdict(tc.raw); got != tc.want {
			t.Errorf("NormJudgeVerdict(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}

	var ws r.WorkSummary
	AddWaveWorkerCounts(&ws, "PASS", "gemini-4-neon-high", "PASS", "claude-opus-5-5-high", "ERROR")
	AddWaveWorkerCounts(&ws, "FAIL", "gemini-4-neon-high", "PASS", "claude-opus-5-5-high", "FAIL")
	if ws.JudgePassed != 0 || ws.JudgeFailed != 1 {
		t.Fatalf("AddWaveWorkerCounts ERROR/FAIL = (passed=%d failed=%d), want (0, 1)", ws.JudgePassed, ws.JudgeFailed)
	}

	sum := NewSummary(time.Unix(0, 0), time.Unix(86400, 0))
	sum.F.JudgePassed = 3
	sum.F.JudgeFailed = 2
	sum.F.JudgeError = 4
	sum.F.JudgeDenied = 1
	sum.F.JudgeSemantic = 1
	nums := sum.Numbers()
	if nums["F.judge_passed"] != 3 || nums["F.judge_failed"] != 2 ||
		nums["F.judge_error"] != 4 || nums["F.judge_denied"] != 1 || nums["F.judge_semantic"] != 1 {
		t.Fatalf("Numbers judge counters mismatch: passed=%v failed=%v error=%v denied=%v semantic=%v",
			nums["F.judge_passed"], nums["F.judge_failed"], nums["F.judge_error"], nums["F.judge_denied"], nums["F.judge_semantic"])
	}
}
