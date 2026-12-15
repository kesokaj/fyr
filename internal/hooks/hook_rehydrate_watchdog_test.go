package hooks

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/gc"
	"github.com/kesokaj/fyr/internal/hooks/telemetry"
	"github.com/kesokaj/fyr/internal/readledger"
	"github.com/kesokaj/fyr/internal/sqliteutil"
	"github.com/kesokaj/fyr/internal/trail"
)

func TestMain(m *testing.M) {
	for _, kv := range os.Environ() {
		if k, _, _ := strings.Cut(kv, "="); strings.HasPrefix(k, "GIT_") {
			os.Unsetenv(k)
		}
	}
	os.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	os.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	os.Exit(m.Run())
}

func runRehydrateTestGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	full := append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@localhost"}, args...)
	out, err := exec.Command("git", full...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestBuildCompactRehydrateSectionReftable(t *testing.T) {
	t.Parallel()
	repo := t.TempDir()
	runRehydrateTestGit(t, repo, "init", "-q", "--ref-format=reftable")
	runRehydrateTestGit(t, repo, "checkout", "-q", "-b", "feat/reftable-rehydrate")
	if err := os.WriteFile(filepath.Join(repo, "a.go"), []byte("package main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runRehydrateTestGit(t, repo, "add", "a.go")
	runRehydrateTestGit(t, repo, "commit", "-qm", "init")

	got := BuildCompactRehydrateSection(repo, "conv-reftable", 1, "")
	if !strings.Contains(got, "LiveTree: branch=feat/reftable-rehydrate") || strings.Contains(got, "branch=unknown") {
		t.Fatalf("reftable branch rehydration failed:\n%s", got)
	}

	runRehydrateTestGit(t, repo, "checkout", "-q", "--detach", "HEAD")
	wantSHA := runRehydrateTestGit(t, repo, "rev-parse", "--verify", "--short=8", "HEAD")
	if len(wantSHA) != 8 {
		t.Fatalf("unexpected short SHA %q", wantSHA)
	}
	gotDetached := BuildCompactRehydrateSection(repo, "conv-reftable", 1, "")
	if !strings.Contains(gotDetached, "LiveTree: branch="+wantSHA) || strings.Contains(gotDetached, "branch=unknown") {
		t.Fatalf("reftable detached HEAD rehydration failed (want branch=%s):\n%s", wantSHA, gotDetached)
	}
}

type watchdogThrashStub struct {
	mu        sync.Mutex
	sentinels map[string]bool
}

func newWatchdogThrashDB(t *testing.T) (*sql.DB, *watchdogThrashStub) {
	t.Helper()
	stub := &watchdogThrashStub{sentinels: map[string]bool{}}
	db := sql.OpenDB(stub)
	t.Cleanup(func() { _ = db.Close() })
	return db, stub
}

func (s *watchdogThrashStub) Connect(context.Context) (driver.Conn, error) { return s, nil }
func (s *watchdogThrashStub) Driver() driver.Driver                        { return nil }
func (s *watchdogThrashStub) Prepare(string) (driver.Stmt, error)          { return nil, errors.New("unused") }
func (s *watchdogThrashStub) Close() error                                 { return nil }
func (s *watchdogThrashStub) Begin() (driver.Tx, error)                    { return nil, errors.New("unused") }

func (s *watchdogThrashStub) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	switch {
	case strings.Contains(query, "COALESCE(agent_role"):
		return &watchdogThrashRows{cols: []string{"r", "n", "tc", "turn"}, rows: [][]driver.Value{{"builder", "builder", int64(8), int64(1)}}}, nil
	case strings.Contains(query, "SELECT generation_id, turn_count FROM session_meta"):
		return &watchdogThrashRows{cols: []string{"g", "t"}, rows: [][]driver.Value{{int64(1), int64(1)}}}, nil
	case strings.Contains(query, "FROM watchdog_ring"):
		return watchdogRingQueryRows(query), nil
	case strings.Contains(query, "FROM read_ledger") && len(args) >= 3:
		return s.sentinelQueryRows(args), nil
	default:
		return &watchdogThrashRows{cols: []string{"v"}}, nil
	}
}

func (s *watchdogThrashStub) sentinelQueryRows(args []driver.NamedValue) driver.Rows {
	key := fmt.Sprintf("%v|%v|%v", args[0].Value, args[1].Value, args[2].Value)
	s.mu.Lock()
	hit := s.sentinels[key]
	s.mu.Unlock()
	if hit {
		return &watchdogThrashRows{cols: []string{"v"}, rows: [][]driver.Value{{int64(1)}}}
	}
	return &watchdogThrashRows{cols: []string{"v"}}
}

func watchdogRingQueryRows(query string) driver.Rows {
	switch {
	case strings.Contains(query, "manage_task"):
		return &watchdogThrashRows{cols: []string{"c", "m"}, rows: [][]driver.Value{{int64(0), int64(0)}}}
	case strings.Contains(query, "arg_hash"):
		return &watchdogThrashRows{
			cols: []string{"t", "h", "e"},
			rows: [][]driver.Value{
				{"run_command", "h4", int64(1)},
				{"write_or_edit", "w4", int64(0)},
				{"run_command", "h3", int64(1)},
				{"write_or_edit", "w3", int64(0)},
			},
		}
	case strings.Contains(query, "MAX(seq)"):
		return &watchdogThrashRows{cols: []string{"m"}, rows: [][]driver.Value{{int64(0)}}}
	case strings.Contains(query, "COUNT(*)"):
		return &watchdogThrashRows{cols: []string{"c"}, rows: [][]driver.Value{{int64(0)}}}
	case strings.Contains(query, "tool, completed, is_error"):
		return &watchdogThrashRows{cols: []string{"t", "c", "e"}, rows: thrashCycleRows(4)}
	default:
		return &watchdogThrashRows{cols: []string{"v"}}
	}
}

func thrashCycleRows(cycles int) [][]driver.Value {
	rows := make([][]driver.Value, 0, cycles*2)
	for i := 0; i < cycles; i++ {
		rows = append(rows,
			[]driver.Value{"write_or_edit", int64(1), int64(0)},
			[]driver.Value{"run_command", int64(1), int64(1)},
		)
	}
	return rows
}

func (s *watchdogThrashStub) ExecContext(_ context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	if strings.Contains(query, "INTO read_ledger") && len(args) >= 3 {
		key := fmt.Sprintf("%v|%v|%v", args[0].Value, args[1].Value, args[2].Value)
		s.mu.Lock()
		existed := s.sentinels[key]
		s.sentinels[key] = true
		s.mu.Unlock()
		if existed {
			return driver.RowsAffected(0), nil
		}
	}
	return driver.RowsAffected(1), nil
}

type watchdogThrashRows struct {
	cols []string
	rows [][]driver.Value
	idx  int
}

func (r *watchdogThrashRows) Columns() []string { return r.cols }
func (r *watchdogThrashRows) Close() error      { return nil }
func (r *watchdogThrashRows) Next(dest []driver.Value) error {
	if r.idx >= len(r.rows) {
		return io.EOF
	}
	copy(dest, r.rows[r.idx])
	r.idx++
	return nil
}

type watchdogExemptCase struct {
	name string
	cmd  string
	want bool
}

func watchdogExemptTestCases() []watchdogExemptCase {
	return []watchdogExemptCase{
		{name: "bare git-check", cmd: "fyr git-check", want: true},
		{name: "bare check-intent", cmd: "fyr check-intent", want: true},
		{name: "check-intent json", cmd: "fyr check-intent --json", want: true},
		{name: "dir check-intent", cmd: "fyr --dir /repo check-intent", want: true},
		{name: "home=val check-intent", cmd: "fyr --home=/tmp/h check-intent", want: true},
		{name: "checkpoint save single quotes", cmd: "fyr checkpoint save --next 'phase 2'", want: true},
		{name: "checkpoint save single-quoted var literal", cmd: "fyr checkpoint save --next '$HOME'", want: true},
		{name: "checkpoint show", cmd: "fyr checkpoint show", want: true},
		{name: "dash-C checkpoint clear", cmd: "fyr -C /repo checkpoint clear", want: true},
		{name: "chained git status and check-intent", cmd: "git status && fyr check-intent", want: true},
		{name: "cmdsub dollar-paren", cmd: "fyr check-intent $(id)", want: false},
		{name: "double-quoted var", cmd: `fyr checkpoint save --next "$HOME"`, want: false},
		{name: "unquoted var", cmd: `fyr checkpoint save --next $HOME`, want: false},
		{name: "braced var", cmd: `fyr checkpoint save --next ${HOME}`, want: false},
		{name: "double-quoted backtick", cmd: "fyr checkpoint save --next \"`id`\"", want: false},
		{name: "chained non-exempt echo", cmd: "fyr check-intent && echo hi", want: false},
		{name: "fyr install", cmd: "fyr install", want: false},
		{name: "fyr verify", cmd: "fyr verify", want: false},
		{name: "bare fyr", cmd: "fyr", want: false},
		{name: "missing dir flag val", cmd: "fyr --dir check-intent", want: false},
	}
}

func TestWatchdogExemptRecoveryCommands(t *testing.T) {
	t.Parallel()
	for _, tc := range watchdogExemptTestCases() {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := IsWatchdogExemptBash(map[string]any{"CommandLine": tc.cmd})
			if got != tc.want {
				t.Errorf("IsWatchdogExemptBash(%q) = %v, want %v", tc.cmd, got, tc.want)
			}
		})
	}
	t.Run("store churn breaker exempts recovery cmds after 4 thrash cycles", verifyWatchdogChurnBreakerExempt)
}

func verifyWatchdogChurnBreakerExempt(t *testing.T) {
	t.Parallel()
	repo, home := t.TempDir(), t.TempDir()
	runRehydrateTestGit(t, repo, "init", "-q")
	db, stub := newWatchdogThrashDB(t)
	st := &Store{SQLDB: db}
	deps := Deps{OpenLedgerStore: func(string) (*Store, string, error) { return st, repo, nil }}
	ctx, opts := context.Background(), Options{Home: home}

	for _, cmd := range []string{"fyr check-intent", "fyr checkpoint save --next 'recover'"} {
		in := HookInput{ConversationID: "conv-thrash", ToolCall: HookToolCall{Name: "run_command", Args: map[string]any{"CommandLine": cmd}}}
		wd, _, _ := evaluateWatchdogPreCtx(ctx, deps, opts, repo, in)
		if !wd.active || !wd.exempt || wd.denyReason != "" {
			t.Fatalf("evaluateWatchdogPreCtx(%q) = %+v, want active=true exempt=true denyReason=\"\"", cmd, wd)
		}
		evalIn := watchdogEvalInput{convID: "conv-thrash", dir: repo, root: repo, normTool: "run_command", ringTool: "run_command", role: "builder", toolCalls: 8, turnNum: 1, exempt: wd.exempt}
		if deny, _, _ := evaluateWatchdogBreach(ctx, st, evalIn); deny != "" {
			t.Fatalf("evaluateWatchdogBreach(%q) = %q, want empty", cmd, deny)
		}
	}

	blockedIn := HookInput{ConversationID: "conv-thrash", ToolCall: HookToolCall{Name: "run_command", Args: map[string]any{"CommandLine": "go test ./..."}}}
	if wdBlocked, _, _ := evaluateWatchdogPreCtx(ctx, deps, opts, repo, blockedIn); wdBlocked.exempt || !strings.Contains(wdBlocked.denyReason, "[CHURN_BREAKER]") {
		t.Fatalf("evaluateWatchdogPreCtx(go test ./...) = %+v, want exempt=false and [CHURN_BREAKER]", wdBlocked)
	}

	stub.mu.Lock()
	stub.sentinels = map[string]bool{}
	stub.mu.Unlock()
	if churnDeny, _ := churnEvaluateBreach(ctx, st, watchdogEvalInput{convID: "conv-thrash", dir: repo, root: repo, normTool: "run_command", ringTool: "run_command", role: "builder", toolCalls: 8, turnNum: 1, exempt: false}); !strings.Contains(churnDeny, "[CHURN_BREAKER]") {
		t.Fatalf("churnEvaluateBreach(exempt=false) = %q, want [CHURN_BREAKER]", churnDeny)
	}
}

func TestCompactionSessionMetaUpdatedAt(t *testing.T) {
	t.Parallel()
	dbPath := filepath.Join(t.TempDir(), "search.db")
	db, err := sql.Open("sqlite", sqliteutil.DSNWithBusyTimeout(dbPath, 5000))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	const ddl = `CREATE TABLE session_meta(conversation_id TEXT PRIMARY KEY, generation_id INT, last_transcript_bytes INT, turn_count INT, est_tokens INT, agent_role TEXT DEFAULT '', agent_name TEXT DEFAULT '', tool_calls INT DEFAULT 0, last_invocation_num INT DEFAULT 0, last_checkpoint_offset INT DEFAULT 0, last_reprimed_generation INT DEFAULT 0, last_actual_tokens INT DEFAULT 0, last_model TEXT DEFAULT '', planned_compact_gen INT DEFAULT -1, planned_compact_at INT DEFAULT 0, planned_compactions INT DEFAULT 0, emergency_compactions INT DEFAULT 0, updated_at INT DEFAULT 0);`
	if _, err := db.Exec(ddl); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	const now1 = int64(1_760_000_123)
	scan := TranscriptScan{CurBytes: 512, Ok: true}
	if _, err := applyTranscriptScanCtx(ctx, db, now1, "conv-upd", "hello", scan, sessionMetaRow{}, sessionMetaRow{}); err != nil {
		t.Fatalf("applyTranscriptScanCtx: %v", err)
	}
	var updatedAt int64
	if err := db.QueryRow(`SELECT updated_at FROM session_meta WHERE conversation_id = 'conv-upd'`).Scan(&updatedAt); err != nil || updatedAt != now1 {
		t.Fatalf("updated_at after applyTranscriptScanCtx = (%d, %v), want %d", updatedAt, err, now1)
	}
	if _, err := db.Exec(`UPDATE session_meta SET updated_at = 1 WHERE conversation_id = 'conv-upd'`); err != nil {
		t.Fatal(err)
	}
	markReprimedGenerationCtx(ctx, db, "conv-upd", 1)
	if err := db.QueryRow(`SELECT updated_at FROM session_meta WHERE conversation_id = 'conv-upd'`).Scan(&updatedAt); err != nil || updatedAt <= 1 {
		t.Fatalf("updated_at after markReprimedGenerationCtx = (%d, %v), want > 1", updatedAt, err)
	}
	// genID <= 0 must not overwrite updated_at.
	if _, err := db.Exec(`UPDATE session_meta SET updated_at = 2 WHERE conversation_id = 'conv-upd'`); err != nil {
		t.Fatal(err)
	}
	markReprimedGenerationCtx(ctx, db, "conv-upd", 0)
	if err := db.QueryRow(`SELECT updated_at FROM session_meta WHERE conversation_id = 'conv-upd'`).Scan(&updatedAt); err != nil || updatedAt != 2 {
		t.Fatalf("updated_at after markReprimedGenerationCtx(0) = (%d, %v), want 2", updatedAt, err)
	}
}

func TestSessionMetaUpdatedAtWriters(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, _ := openPhase1TestStore(t, t.TempDir())

	nowUnix := int64(1_760_001_000)
	d := Deps{Now: func() time.Time { return time.Unix(nowUnix, 0) }}
	wd := watchdogPreState{
		active:    true,
		ringTool:  "read_file",
		argHash:   "h1",
		role:      "builder",
		agentName: "builder",
		turnNum:   1,
	}
	in := HookInput{ConversationID: "conv-wd", ToolCall: HookToolCall{ID: "tc-1"}}

	// 1. Watchdog INSERT stamps updated_at = ts.
	recordWatchdogAllowWithStore(ctx, d, st, "", in, wd)
	var gotUpd int64
	var gotCalls int
	if err := st.SQLDB.QueryRow(`SELECT updated_at, tool_calls FROM session_meta WHERE conversation_id = 'conv-wd'`).Scan(&gotUpd, &gotCalls); err != nil || gotUpd != 1_760_001_000 || gotCalls != 1 {
		t.Fatalf("watchdog insert session_meta = (upd=%d, calls=%d, err=%v), want (1760001000, 1)", gotUpd, gotCalls, err)
	}

	// 2. Watchdog ON CONFLICT DO UPDATE refreshes updated_at = ts.
	nowUnix = 1_760_002_000
	in.ToolCall.ID = "tc-2"
	recordWatchdogAllowWithStore(ctx, d, st, "", in, wd)
	if err := st.SQLDB.QueryRow(`SELECT updated_at, tool_calls FROM session_meta WHERE conversation_id = 'conv-wd'`).Scan(&gotUpd, &gotCalls); err != nil || gotUpd != 1_760_002_000 || gotCalls != 2 {
		t.Fatalf("watchdog update session_meta = (upd=%d, calls=%d, err=%v), want (1760002000, 2)", gotUpd, gotCalls, err)
	}

	// 3. resolvePreInvocationSubagentCtx INSERT stamps updated_at.
	nowUnix = 1_760_003_000
	sub := resolvePreInvocationSubagentCtx(ctx, d, "", st, "conv-sub-ins", "you run **live runtime e2e tests**")
	if sub.role != "verifier" || !sub.lightweight {
		t.Fatalf("resolvePreInvocationSubagentCtx insert = %+v, want role=verifier lightweight=true", sub)
	}
	var role string
	if err := st.SQLDB.QueryRow(`SELECT agent_role, updated_at FROM session_meta WHERE conversation_id = 'conv-sub-ins'`).Scan(&role, &gotUpd); err != nil || role != "verifier" || gotUpd != 1_760_003_000 {
		t.Fatalf("subagent insert session_meta = (role=%q, upd=%d, err=%v), want (verifier, 1760003000)", role, gotUpd, err)
	}

	// 4. resolvePreInvocationSubagentCtx ON CONFLICT DO UPDATE refreshes updated_at.
	if _, err := st.SQLDB.Exec(`INSERT INTO session_meta(conversation_id, generation_id, last_transcript_bytes, turn_count, est_tokens, agent_role, updated_at) VALUES ('conv-sub-upd', 1, 100, 2, 50, '', 100)`); err != nil {
		t.Fatal(err)
	}
	nowUnix = 1_760_004_000
	sub2 := resolvePreInvocationSubagentCtx(ctx, d, "", st, "conv-sub-upd", "you run **live runtime e2e tests**")
	if sub2.role != "verifier" || !sub2.lightweight {
		t.Fatalf("resolvePreInvocationSubagentCtx update = %+v, want role=verifier lightweight=true", sub2)
	}
	if err := st.SQLDB.QueryRow(`SELECT agent_role, updated_at FROM session_meta WHERE conversation_id = 'conv-sub-upd'`).Scan(&role, &gotUpd); err != nil || role != "verifier" || gotUpd != 1_760_004_000 {
		t.Fatalf("subagent update session_meta = (role=%q, upd=%d, err=%v), want (verifier, 1760004000)", role, gotUpd, err)
	}
}

func seedCompactLedgerAndManifest(t *testing.T, repo, convID, body string) string {
	t.Helper()
	ledgerPath, err := trail.WriteCompactLedger(repo, convID, []byte(body))
	if err != nil {
		t.Fatalf("WriteCompactLedger: %v", err)
	}
	otherPath := filepath.Join(repo, ".agents", "scratch", "keep-other.md")
	if err := os.WriteFile(otherPath, []byte("keep\n"), 0o600); err != nil {
		t.Fatalf("write sibling scratch file: %v", err)
	}
	for _, target := range []string{ledgerPath, otherPath} {
		if err := gc.MarkFile(repo, target, gc.ManifestEntry{Producer: "checkpoint", TTL: gc.TTLDraft, ConvID: convID}); err != nil {
			t.Fatalf("MarkFile(%s): %v", target, err)
		}
	}
	return ledgerPath
}

func assertCompactLedgerState(t *testing.T, repo, ledgerPath string, wantRemoved bool) {
	t.Helper()
	_, err := os.Lstat(ledgerPath)
	if wantRemoved && !os.IsNotExist(err) {
		t.Fatalf("compact ledger %s still present: err=%v", ledgerPath, err)
	}
	if !wantRemoved && err != nil {
		t.Fatalf("expected compact ledger %s intact: %v", ledgerPath, err)
	}
	if _, err := os.Lstat(filepath.Join(repo, ".agents", "scratch", "keep-other.md")); err != nil {
		t.Fatalf("sibling scratch file missing: %v", err)
	}
	m, found, err := gc.ReadManifest(repo)
	if err != nil || !found {
		t.Fatalf("ReadManifest = (found=%v, err=%v), want found=true", found, err)
	}
	_, hasLedger := m.Entries[filepath.Base(ledgerPath)]
	if wantRemoved && hasLedger {
		t.Fatalf("manifest still contains consumed ledger %s", filepath.Base(ledgerPath))
	}
	if !wantRemoved && !hasLedger {
		t.Fatalf("manifest unexpectedly dropped %s", filepath.Base(ledgerPath))
	}
	if _, hasSibling := m.Entries["keep-other.md"]; !hasSibling {
		t.Fatalf("manifest lost sibling entry keep-other.md")
	}
}

func TestMarkReprimedGenerationCtxContract(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st, _ := openPhase1TestStore(t, t.TempDir())

	for _, tc := range []struct {
		name string
		ctx  context.Context
		db   *sql.DB
		conv string
		gen  int
	}{
		{"nil db", ctx, nil, "conv-nil", 1},
		{"nil ctx", nil, st.SQLDB, "conv-nil-ctx", 1},
		{"genID=0", ctx, st.SQLDB, "conv-zero", 0},
		{"genID=-2", ctx, st.SQLDB, "conv-neg", -2},
		{"missing row", ctx, st.SQLDB, "conv-missing", 1},
	} {
		if markReprimedGenerationCtx(tc.ctx, tc.db, tc.conv, tc.gen) {
			t.Fatalf("markReprimedGenerationCtx(%s) = true, want false", tc.name)
		}
	}

	if _, err := st.SQLDB.Exec(`INSERT INTO session_meta(conversation_id, generation_id, last_reprimed_generation, updated_at) VALUES ('conv-ok', 2, 0, 1)`); err != nil {
		t.Fatal(err)
	}
	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	if markReprimedGenerationCtx(canceledCtx, st.SQLDB, "conv-ok", 2) {
		t.Fatal("markReprimedGenerationCtx(canceled ctx) = true, want false")
	}
	var reprimed int
	if err := st.SQLDB.QueryRow(`SELECT last_reprimed_generation FROM session_meta WHERE conversation_id = 'conv-ok'`).Scan(&reprimed); err != nil || reprimed != 0 {
		t.Fatalf("canceled ctx mutated row: reprimed=%d err=%v", reprimed, err)
	}
	if !markReprimedGenerationCtx(ctx, st.SQLDB, "conv-ok", 2) {
		t.Fatal("markReprimedGenerationCtx(valid) = false, want true")
	}
	if err := st.SQLDB.QueryRow(`SELECT last_reprimed_generation FROM session_meta WHERE conversation_id = 'conv-ok'`).Scan(&reprimed); err != nil || reprimed != 2 {
		t.Fatalf("last_reprimed_generation = %d (err=%v), want 2", reprimed, err)
	}
	_ = st.SQLDB.Close()
	if markReprimedGenerationCtx(ctx, st.SQLDB, "conv-ok", 3) {
		t.Fatal("markReprimedGenerationCtx(closed db) = true, want false")
	}
}

func TestRemoveConsumedCompactLedgerSymlinkAndManifest(t *testing.T) {
	t.Parallel()
	t.Run("removes regular ledger and cleans manifest while keeping sibling", func(t *testing.T) {
		t.Parallel()
		repo := t.TempDir()
		ledgerPath := seedCompactLedgerAndManifest(t, repo, "conv-clean", "# Compact Ledger\n- Plan: P1\n")
		removeConsumedCompactLedger(repo, "conv-clean")
		assertCompactLedgerState(t, repo, ledgerPath, true)
	})
	t.Run("cleans stale manifest entry when file already absent", func(t *testing.T) {
		t.Parallel()
		repo := t.TempDir()
		ledgerPath := seedCompactLedgerAndManifest(t, repo, "conv-stale", "# Compact Ledger\n")
		_ = os.Remove(ledgerPath)
		removeConsumedCompactLedger(repo, "conv-stale")
		assertCompactLedgerState(t, repo, ledgerPath, true)
	})
	t.Run("empty root is safe no-op", func(t *testing.T) {
		t.Parallel()
		removeConsumedCompactLedger("   ", "conv-empty")
	})
	t.Run("refuses symlink, dangling symlink, symlinked scratch dir, and directory", func(t *testing.T) {
		t.Parallel()
		repo, outside := t.TempDir(), t.TempDir()
		_ = os.MkdirAll(filepath.Join(repo, ".agents", "scratch"), 0o700)
		victim := filepath.Join(outside, "victim.txt")
		_ = os.WriteFile(victim, []byte("secret"), 0o600)
		link := trail.CompactLedgerPath(repo, "conv-sym")
		dangling := trail.CompactLedgerPath(repo, "conv-dangling")
		if err := os.Symlink(victim, link); err != nil {
			t.Skipf("symlink unsupported: %v", err)
		}
		_ = os.Symlink(filepath.Join(outside, "missing"), dangling)
		dirLedger := trail.CompactLedgerPath(repo, "conv-dir")
		_ = os.MkdirAll(dirLedger, 0o700)

		removeConsumedCompactLedger(repo, "conv-sym")
		removeConsumedCompactLedger(repo, "conv-dangling")
		removeConsumedCompactLedger(repo, "conv-dir")
		if data, err := os.ReadFile(victim); err != nil || string(data) != "secret" {
			t.Fatalf("symlink target altered: data=%q err=%v", data, err)
		}
		for _, p := range []string{link, dangling} {
			if fi, err := os.Lstat(p); err != nil || fi.Mode()&os.ModeSymlink == 0 {
				t.Fatalf("symlink %s unexpectedly changed: fi=%v err=%v", p, fi, err)
			}
		}
		if fi, err := os.Lstat(dirLedger); err != nil || !fi.IsDir() {
			t.Fatalf("directory at ledger path altered: fi=%v err=%v", fi, err)
		}

		// Symlinked .agents/scratch must never be traversed.
		repo2, victimDir := t.TempDir(), filepath.Join(outside, "scratch-real")
		_ = os.MkdirAll(filepath.Join(repo2, ".agents"), 0o700)
		_ = os.MkdirAll(victimDir, 0o700)
		victimLedger := filepath.Join(victimDir, "compact-ledger-conv-dirsym.md")
		_ = os.WriteFile(victimLedger, []byte("keep"), 0o600)
		_ = os.Symlink(victimDir, filepath.Join(repo2, ".agents", "scratch"))
		removeConsumedCompactLedger(repo2, "conv-dirsym")
		if _, err := os.Stat(victimLedger); err != nil {
			t.Fatalf("file inside symlinked scratch dir deleted: %v", err)
		}
	})
}

func TestCompactLedgerCleanupAcrossAllRehydratePaths(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	const body = "# Compact Ledger\n- Phase: Phase 2B compact test\n"
	seedRow := func(t *testing.T, st *Store, convID string) {
		t.Helper()
		if _, err := st.SQLDB.Exec(
			`INSERT INTO session_meta(conversation_id, generation_id, last_transcript_bytes, turn_count, est_tokens, last_reprimed_generation) VALUES (?, 1, 0, 1, 0, 0)`,
			convID,
		); err != nil {
			t.Fatal(err)
		}
	}
	subInfo := preInvocationSubagentInfo{role: "reviewer", name: "reviewer", lightweight: true}

	t.Run("mid-turn rehydrate injects once and cleans ledger on DB success", func(t *testing.T) {
		t.Parallel()
		repo := makePhase1GitRepo(t)
		subdir := filepath.Join(repo, "sub")
		_ = os.MkdirAll(subdir, 0o700)
		st, _ := openPhase1TestStore(t, repo)
		opts := Options{Home: t.TempDir()}

		if _, _, err := CheckTurnOrMidTurnWithStore(ctx, Deps{}, st, HookInput{ConversationID: "conv-mid"}, "continue"); err != nil {
			t.Fatalf("initial CheckTurnOrMidTurnWithStore: %v", err)
		}
		if _, err := st.SQLDB.Exec(`UPDATE session_meta SET generation_id = 1, last_reprimed_generation = 0 WHERE conversation_id = 'conv-mid'`); err != nil {
			t.Fatal(err)
		}
		ledgerPath := seedCompactLedgerAndManifest(t, repo, "conv-mid", body)

		inSkip := HookInput{ConversationID: "conv-mid", ContinuationActive: true, LastUserInput: "continue"}
		st1, skip1, err := CheckTurnOrMidTurnWithStore(ctx, Deps{}, st, inSkip, "continue")
		if err != nil || !skip1 || !st1.Compacted {
			t.Fatalf("CheckTurnOrMidTurnWithStore = (%+v, %v, %v), want Compacted=true skip=true", st1, skip1, err)
		}
		if got := buildMidTurnRehydrateCtx(ctx, opts, st, subdir, repo, inSkip, st1); !strings.Contains(got, "[FYR_COMPACT_REHYDRATE gen=1]") || !strings.Contains(got, "Phase 2B compact test") {
			t.Fatalf("buildMidTurnRehydrateCtx missing capsule:\n%s", got)
		}
		assertCompactLedgerState(t, repo, ledgerPath, true)

		st2, skip2, err := CheckTurnOrMidTurnWithStore(ctx, Deps{}, st, inSkip, "continue")
		if err != nil || !skip2 || st2.Compacted {
			t.Fatalf("post-rehydrate CheckTurnOrMidTurnWithStore = (%+v, %v, %v), want Compacted=false skip=true", st2, skip2, err)
		}
		if msg2 := buildMidTurnSkipMessageCtx(ctx, opts, st, subdir, repo, inSkip, st2); strings.Contains(msg2, "[FYR_COMPACT_REHYDRATE") {
			t.Fatalf("duplicate [FYR_COMPACT_REHYDRATE] injected:\n%s", msg2)
		}
	})

	t.Run("parallel turn and subagent clean ledger via sc.Projects root on DB success", func(t *testing.T) {
		t.Parallel()
		for _, kind := range []string{"turn", "subagent"} {
			t.Run(kind, func(t *testing.T) {
				t.Parallel()
				repo := makePhase1GitRepo(t)
				subdir := filepath.Join(repo, "pkg")
				_ = os.MkdirAll(subdir, 0o700)
				st, _ := openPhase1TestStore(t, repo)
				convID := "conv-" + kind
				seedRow(t, st, convID)
				ledgerPath := seedCompactLedgerAndManifest(t, repo, convID, body)
				sc := &Scope{St: st, Projects: []string{repo}}
				state := readledger.SessionState{ConversationID: convID, GenerationID: 1, TurnCount: 1, Compacted: true}
				in := HookInput{ConversationID: convID, LastUserInput: "Update pkg/a.go"}
				opts := Options{Home: t.TempDir()}

				var sysMsg string
				if kind == "turn" {
					sysMsg, _ = HandleParallelHookTurn(ctx, Deps{}, opts, sc, subdir, in, state, "Update pkg/a.go", "Update pkg/a.go", time.Now())
				} else {
					sysMsg, _ = handleLightweightSubagentTurn(ctx, Deps{}, opts, sc, subdir, in, state, subInfo, "Update pkg/a.go", "Update pkg/a.go", time.Now())
				}
				if !strings.Contains(sysMsg, "[FYR_COMPACT_REHYDRATE gen=1]") || !strings.Contains(sysMsg, "Phase 2B compact test") {
					t.Fatalf("%s path missing capsule:\n%s", kind, sysMsg)
				}
				assertCompactLedgerState(t, repo, ledgerPath, true)
			})
		}
	})

	t.Run("all paths keep ledger intact on DB failure and never delete symlink target", func(t *testing.T) {
		t.Parallel()
		for _, pathKind := range []string{"mid", "turn", "subagent"} {
			for _, mode := range []string{"missing_row", "closed_db", "canceled_ctx"} {
				t.Run(pathKind+"/"+mode, func(t *testing.T) {
					t.Parallel()
					repo := makePhase1GitRepo(t)
					st, _ := openPhase1TestStore(t, repo)
					convID := "conv-" + pathKind + "-" + mode
					ledgerPath := seedCompactLedgerAndManifest(t, repo, convID, body)
					sc := &Scope{St: st, Projects: []string{repo}}
					state := readledger.SessionState{ConversationID: convID, GenerationID: 1, TurnCount: 1, Compacted: true}
					in := HookInput{ConversationID: convID, LastUserInput: "Continue service.go"}
					opts := Options{Home: t.TempDir()}
					callCtx := ctx
					switch mode {
					case "closed_db":
						_ = st.SQLDB.Close()
					case "canceled_ctx":
						seedRow(t, st, convID)
						var cancel context.CancelFunc
						callCtx, cancel = context.WithCancel(ctx)
						cancel()
					}
					switch pathKind {
					case "mid":
						if got := buildMidTurnRehydrateCtx(callCtx, opts, st, repo, repo, in, state); !strings.Contains(got, "[FYR_COMPACT_REHYDRATE gen=1]") {
							t.Fatalf("expected fail-open capsule, got %q", got)
						}
					case "turn":
						completeTurnCompactionReprime(callCtx, sc, repo, in, state, telemetry.TurnBannerMeta{CompactedGeneration: 1}, "non-empty")
					case "subagent":
						_, _ = handleLightweightSubagentTurn(callCtx, Deps{}, opts, sc, repo, in, state, subInfo, "Continue service.go", "Continue service.go", time.Now())
					}
					assertCompactLedgerState(t, repo, ledgerPath, false)
				})
			}

			t.Run(pathKind+"/symlink_target_safe", func(t *testing.T) {
				t.Parallel()
				repo, outside := makePhase1GitRepo(t), t.TempDir()
				_ = os.MkdirAll(filepath.Join(repo, ".agents", "scratch"), 0o700)
				victim := filepath.Join(outside, "victim.txt")
				_ = os.WriteFile(victim, []byte("do-not-delete"), 0o600)
				convID := "conv-sym-" + pathKind
				link := trail.CompactLedgerPath(repo, convID)
				if err := os.Symlink(victim, link); err != nil {
					t.Skipf("symlink unsupported: %v", err)
				}
				st, _ := openPhase1TestStore(t, repo)
				seedRow(t, st, convID)
				sc := &Scope{St: st, Projects: []string{repo}}
				state := readledger.SessionState{ConversationID: convID, GenerationID: 1, TurnCount: 1, Compacted: true}
				in := HookInput{ConversationID: convID, LastUserInput: "Continue service.go"}
				opts := Options{Home: t.TempDir()}
				switch pathKind {
				case "mid":
					_ = buildMidTurnRehydrateCtx(ctx, opts, st, repo, repo, in, state)
				case "turn":
					_, _ = HandleParallelHookTurn(ctx, Deps{}, opts, sc, repo, in, state, "Continue service.go", "Continue service.go", time.Now())
				case "subagent":
					_, _ = handleLightweightSubagentTurn(ctx, Deps{}, opts, sc, repo, in, state, subInfo, "Continue service.go", "Continue service.go", time.Now())
				}
				if data, err := os.ReadFile(victim); err != nil || string(data) != "do-not-delete" {
					t.Fatalf("victim file altered via symlink: data=%q err=%v", data, err)
				}
				if fi, err := os.Lstat(link); err != nil || fi.Mode()&os.ModeSymlink == 0 {
					t.Fatalf("symlink unexpectedly removed: fi=%v err=%v", fi, err)
				}
			})
		}
	})
}
