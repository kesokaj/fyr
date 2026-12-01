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
