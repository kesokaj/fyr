package hooks

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/models"
	"github.com/kesokaj/fyr/internal/readledger"
	"github.com/kesokaj/fyr/internal/vet"
)

type preInvFastTestConn struct {
	inner         *hookSQLRecorder
	existingFiles int64
	onVetQuery    func()
	vetQueryOnce  sync.Once
}

func (c *preInvFastTestConn) Connect(context.Context) (driver.Conn, error) { return c, nil }
func (c *preInvFastTestConn) Driver() driver.Driver                        { return nil }
func (c *preInvFastTestConn) Prepare(string) (driver.Stmt, error)          { return nil, errors.New("unused") }
func (c *preInvFastTestConn) Close() error                                 { return nil }
func (c *preInvFastTestConn) Begin() (driver.Tx, error)                    { return nil, errors.New("unused") }

func (c *preInvFastTestConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	if strings.Contains(query, "FROM vet_history") && c.onVetQuery != nil {
		c.vetQueryOnce.Do(c.onVetQuery)
	}
	if strings.Contains(query, "FROM files") {
		return &hookSQLRows{rows: [][]driver.Value{{c.existingFiles}}}, nil
	}
	return c.inner.QueryContext(ctx, query, args)
}

func (c *preInvFastTestConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	return c.inner.ExecContext(ctx, query, args)
}

func newPreInvFastTestDB(t *testing.T, existingFiles int64, onVetQuery func()) (*sql.DB, *hookSQLRecorder) {
	t.Helper()
	rec := &hookSQLRecorder{sentinels: map[string]bool{}}
	conn := &preInvFastTestConn{inner: rec, existingFiles: existingFiles, onVetQuery: onVetQuery}
	db := sql.OpenDB(conn)
	t.Cleanup(func() { _ = db.Close() })
	return db, rec
}

func seedPreInvFastCatalogAndPolicy(t *testing.T, home string) {
	t.Helper()
	pol := models.DefaultPolicy()
	pol.AllowedModels = []string{"gemini-4-neon-high"}
	if err := models.SavePolicy(home, pol); err != nil {
		t.Fatalf("SavePolicy: %v", err)
	}
	cat := models.Catalog{
		UpdatedAt: "2026-12-28T00:00:00Z",
		Entries: []models.CatalogEntry{
			{
				ID:               "custom-xyz-99",
				DisplayName:      "Custom Model 99",
				Family:           "gemini",
				Class:            "fast",
				Tier:             "flash",
				Effort:           "low",
				Status:           "active",
				ContextWindow:    200_000,
				MetadataResolved: true,
			},
		},
	}
	if err := models.SaveCatalog(home, cat); err != nil {
		t.Fatalf("SaveCatalog: %v", err)
	}
}

func TestHandleParallelHookTurnSingleCatalogLoad(t *testing.T) {
	t.Parallel()

	t.Run("threads_preloaded_catalog_without_rereading_disk", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		dir := t.TempDir()
		seedPreInvFastCatalogAndPolicy(t, home)

		// Corrupt models.json during loadTurnHistoryCtx (after the initial catalog load,
		// before policy evaluation, context knee check, and model nudge classification).
		var corrupted atomic.Bool
		db, _ := newPreInvFastTestDB(t, 1, func() {
			corrupted.Store(true)
			_ = os.WriteFile(models.CatalogPath(home), []byte("{corrupt-after-initial-load"), 0o600)
		})
		sc := &Scope{St: &Store{SQLDB: db, Path: filepath.Join(dir, "search.db")}, Projects: []string{dir}}
		o := Options{Home: home}
		in := HookInput{
			ConversationID: "conv-single-cat",
			ModelName:      "Custom Model 99",
		}
		est := 130_000 // >= 120K 60% knee for 200K override, < 180K default knee
		state := readledger.SessionState{
			ConversationID: "conv-single-cat",
			GenerationID:   1,
			TurnCount:      1,
			EstTokens:      est,
		}
		prompt := "Design and implement a new authentication architecture across service.go"
		sysMsg, _ := HandleParallelHookTurn(context.Background(), Deps{}, o, sc, dir, in, state, prompt, prompt, time.Now())
		if !corrupted.Load() {
			t.Fatal("expected loadTurnHistoryCtx hook to run and mutate models.json")
		}
		if strings.Contains(sysMsg, "models.json unreadable") {
			t.Fatalf("evaluatePreInvocationModelPolicy re-read models.json from disk:\n%s", sysMsg)
		}
		if !strings.Contains(sysMsg, `[MODEL_POLICY_VIOLATION] session model "custom-xyz-99" blocked by policy (not_allowed)`) {
			t.Fatalf("missing catalog-resolved policy violation in:\n%s", sysMsg)
		}
		if !strings.Contains(sysMsg, "architecture/deep-debug turn on fast model") {
			t.Fatalf("missing catalog-classified fast-model nudge in:\n%s", sysMsg)
		}
		if !strings.Contains(sysMsg, "120K 60% model knee") {
			t.Fatalf("missing catalog-override 120K context knee warning in:\n%s", sysMsg)
		}
	})

	t.Run("corrupt_catalog_at_start_still_fails_closed_with_policy", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		dir := t.TempDir()
		seedPreInvFastCatalogAndPolicy(t, home)
		if err := os.WriteFile(models.CatalogPath(home), []byte("{corrupt-json"), 0o600); err != nil {
			t.Fatal(err)
		}
		db, _ := newPreInvFastTestDB(t, 1, nil)
		sc := &Scope{St: &Store{SQLDB: db}, Projects: []string{dir}}
		in := HookInput{ConversationID: "conv-corrupt-cat", ModelName: "gemini-4-neon-high"}
		state := readledger.SessionState{ConversationID: "conv-corrupt-cat", GenerationID: 1, TurnCount: 1}
		sysMsg, _ := HandleParallelHookTurn(context.Background(), Deps{}, Options{Home: home}, sc, dir, in, state, "Refactor service.go", "Refactor service.go", time.Now())
		if !strings.Contains(sysMsg, "[MODEL_POLICY_VIOLATION] models.json unreadable (") {
			t.Fatalf("corrupt catalog at turn start did not fail closed:\n%s", sysMsg)
		}
	})
}

func TestHandleParallelHookTurnReusesOpenStoreForReconcile(t *testing.T) {
	t.Parallel()

	t.Run("reuses_sc_store_without_opening_second_handle", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		dir := t.TempDir()
		db, _ := newPreInvFastTestDB(t, 1, nil)
		st := &Store{SQLDB: db, Path: filepath.Join(dir, ".agents", "scratch", "search.db")}
		sc := &Scope{St: st, Projects: []string{dir}}

		var secondOpens atomic.Int32
		var seenStore atomic.Pointer[Store]
		deps := Deps{
			OpenShortTimeoutStoreCtx: func(ctx context.Context, path string) *Store {
				secondOpens.Add(1)
				return &Store{SQLDB: db, Path: path}
			},
			MatchesGitWarmSig: func(ctx context.Context, gotSt *Store, root string) bool {
				seenStore.Store(gotSt)
				return true
			},
		}
		in := HookInput{ConversationID: "conv-reuse-st"}
		state := readledger.SessionState{ConversationID: "conv-reuse-st", GenerationID: 1, TurnCount: 1}
		ref := &hookTimeoutStoreRef{}
		ref.attach(st, dir)
		ctx := withHookTimeoutStoreRef(context.Background(), ref)
		sysMsg, _ := HandleParallelHookTurn(ctx, deps, Options{Home: home}, sc, dir, in, state, "Fix service.go", "Fix service.go", time.Now())
		if sysMsg == "" {
			t.Fatal("HandleParallelHookTurn returned empty sysMsg")
		}
		if got := secondOpens.Load(); got != 0 {
			t.Fatalf("OpenShortTimeoutStoreCtx called %d times, want 0 when sc.St.SQLDB is open and ref-counted", got)
		}
		if gotSt := seenStore.Load(); gotSt != st {
			t.Fatalf("MatchesGitWarmSig got store %p, want reused sc.St %p", gotSt, st)
		}
	})

	t.Run("does_not_share_unrefcounted_store_across_goroutine", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		dir := t.TempDir()
		db, _ := newPreInvFastTestDB(t, 1, nil)
		st := &Store{SQLDB: db, Path: filepath.Join(dir, ".agents", "scratch", "search.db")}
		sc := &Scope{St: st, Projects: []string{dir}}

		var fallbackOpens atomic.Int32
		var seenStore atomic.Pointer[Store]
		fallbackSt := &Store{SQLDB: db, Path: st.Path}
		deps := Deps{
			OpenShortTimeoutStoreCtx: func(ctx context.Context, path string) *Store {
				fallbackOpens.Add(1)
				return fallbackSt
			},
			MatchesGitWarmSig: func(ctx context.Context, gotSt *Store, root string) bool {
				seenStore.Store(gotSt)
				return true
			},
		}
		in := HookInput{ConversationID: "conv-unref-st"}
		state := readledger.SessionState{ConversationID: "conv-unref-st", GenerationID: 1, TurnCount: 1}
		// No hookTimeoutStoreRef attached (mirrors degradedBusyPreInvocationScope).
		_, _ = HandleParallelHookTurn(context.Background(), deps, Options{Home: home}, sc, dir, in, state, "Fix service.go", "Fix service.go", time.Now())
		if got := fallbackOpens.Load(); got != 1 {
			t.Fatalf("OpenShortTimeoutStoreCtx called %d times, want 1 when store is unref-counted", got)
		}
		if gotSt := seenStore.Load(); gotSt == st {
			t.Fatalf("MatchesGitWarmSig reused unref-counted sc.St %p; must open short-timeout fallback handle", gotSt)
		}
	})

	t.Run("falls_back_to_short_timeout_store_when_sqldb_nil", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		db, _ := newPreInvFastTestDB(t, 1, nil)
		var fallbackOpens, fallbackCloses atomic.Int32
		fallbackSt := &Store{
			SQLDB: db,
			Path:  filepath.Join(dir, ".agents", "scratch", "search.db"),
			CloseFn: func() error {
				fallbackCloses.Add(1)
				return nil
			},
		}
		deps := Deps{
			OpenShortTimeoutStoreCtx: func(ctx context.Context, path string) *Store {
				fallbackOpens.Add(1)
				return fallbackSt
			},
			MatchesGitWarmSig: func(ctx context.Context, gotSt *Store, root string) bool {
				return gotSt == fallbackSt
			},
		}
		out := reconcileParallelScopeSnapshot(context.Background(), deps, dir, &Store{Path: fallbackSt.Path})
		if out.fastPath {
			t.Fatalf("warm fallback unexpectedly reported fastPath=true: %+v", out)
		}
		if fallbackOpens.Load() != 1 || fallbackCloses.Load() != 1 {
			t.Fatalf("fallback opens/closes = %d/%d, want 1/1", fallbackOpens.Load(), fallbackCloses.Load())
		}
	})

	t.Run("slice_timeout_skips_post_parallel_db_writes_and_keeps_ref_alive", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		dir := t.TempDir()
		db, rec := newPreInvFastTestDB(t, 1, nil)
		var closeCount atomic.Int32
		st := &Store{
			SQLDB: db,
			Path:  filepath.Join(dir, ".agents", "scratch", "search.db"),
			CloseFn: func() error {
				closeCount.Add(1)
				return nil
			},
		}
		sc := &Scope{St: st, Projects: []string{dir}}
		ref := &hookTimeoutStoreRef{}
		ref.attach(st, dir)
		ctx := withHookTimeoutStoreRef(context.Background(), ref)

		entered := make(chan struct{})
		unblock := make(chan struct{})
		deps := Deps{
			MatchesGitWarmSig: func(sctx context.Context, _ *Store, _ string) bool {
				close(entered)
				<-unblock
				return true
			},
		}
		in := HookInput{ConversationID: "conv-slice-timeout"}
		state := readledger.SessionState{ConversationID: "conv-slice-timeout", GenerationID: 1, TurnCount: 1}
		sysMsg, _ := HandleParallelHookTurn(ctx, deps, Options{
			Home:         home,
			HookDeadline: 200 * time.Millisecond,
			BrainTurnContextCtx: func(context.Context, string, string, string, []string) vet.TurnBrainContext {
				return vet.TurnBrainContext{ADRs: []vet.MatchedRecord{{ID: "ADR-532", Kind: "adr", Status: "accepted", Title: "Budget"}}}
			},
		}, sc, dir, in, state, "Fix service.go", "Fix service.go", time.Now())
		select {
		case <-entered:
		case <-time.After(1 * time.Second):
			close(unblock)
			t.Fatal("MatchesGitWarmSig was never invoked using reused sc.St")
		}
		if !strings.Contains(sysMsg, "ADR-532") {
			t.Fatalf("timed-out slice still expected ADR-532 envelope, got:\n%s", sysMsg)
		}
		// Release the main turn's store reference while the timed-out slice goroutine is still blocked.
		releaseHookScope(ref, sc)
		if got := closeCount.Load(); got != 0 {
			t.Fatalf("store closed prematurely (%d) while timed-out reconcile goroutine still held ref", got)
		}
		close(unblock)
		deadline := time.Now().Add(2 * time.Second)
		for closeCount.Load() == 0 && time.Now().Before(deadline) {
			time.Sleep(5 * time.Millisecond)
		}
		if got := closeCount.Load(); got != 1 {
			t.Fatalf("store CloseFn calls after reconcile exit = %d, want 1", got)
		}
		rec.mu.Lock()
		vetWrites := len(rec.vetHistoryConvs)
		rec.mu.Unlock()
		if vetWrites != 0 {
			t.Fatalf("vet_history writes after slice timeout = %d, want 0", vetWrites)
		}
	})
}

func TestHandleParallelHookTurnSkipsTelemetryWritesOnLowBudget(t *testing.T) {
	t.Parallel()

	runCase := func(t *testing.T, budget time.Duration) (string, int, bool) {
		t.Helper()
		home := t.TempDir()
		dir := t.TempDir()
		brainConv := filepath.Join(home, ".gemini", "antigravity-cli", "brain", "conv-budget")
		if err := os.MkdirAll(brainConv, 0o700); err != nil {
			t.Fatal(err)
		}
		db, rec := newPreInvFastTestDB(t, 1, nil)
		sc := &Scope{St: &Store{SQLDB: db}, Projects: []string{dir}}
		dl := time.Now().Add(10 * time.Second)
		ctx, cancel := context.WithDeadline(context.Background(), dl)
		defer cancel()
		fakeNow := dl.Add(-budget)
		in := HookInput{
			ConversationID:        "conv-budget",
			ArtifactDirectoryPath: brainConv,
		}
		state := readledger.SessionState{ConversationID: "conv-budget", GenerationID: 1, TurnCount: 1}
		prompt := "Design and implement a new caching layer in service.go"
		sysMsg, _ := HandleParallelHookTurn(ctx, Deps{}, Options{Home: home, budgetNow: func() time.Time { return fakeNow }}, sc, dir, in, state, prompt, prompt, fakeNow)
		rec.mu.Lock()
		vetWrites := len(rec.vetHistoryConvs)
		rec.mu.Unlock()
		_, statErr := os.Stat(filepath.Join(brainConv, "fyr-process.md"))
		return sysMsg, vetWrites, statErr == nil
	}

	t.Run("low_budget_skips_vet_history_and_process_artifact", func(t *testing.T) {
		t.Parallel()
		sysMsg, vetWrites, hasArtifact := runCase(t, 15*time.Millisecond)
		if !strings.Contains(sysMsg, "[FYR_TURN_CONTRACT]") {
			t.Fatalf("expected turn envelope even under low budget, got:\n%s", sysMsg)
		}
		if vetWrites != 0 {
			t.Fatalf("vet_history writes under 15ms budget = %d, want 0", vetWrites)
		}
		if hasArtifact {
			t.Fatal("fyr-process.md was written despite < 25ms remaining hook budget")
		}
	})

	t.Run("sufficient_budget_persists_vet_history_and_process_artifact", func(t *testing.T) {
		t.Parallel()
		sysMsg, vetWrites, hasArtifact := runCase(t, 500*time.Millisecond)
		if !strings.Contains(sysMsg, "[FYR_TURN_CONTRACT]") {
			t.Fatalf("expected turn envelope under sufficient budget, got:\n%s", sysMsg)
		}
		if vetWrites != 1 {
			t.Fatalf("vet_history writes under 500ms budget = %d, want 1", vetWrites)
		}
		if !hasArtifact {
			t.Fatal("fyr-process.md was not written despite sufficient hook budget")
		}
	})

	t.Run("historical_domain_clock_does_not_spoof_wall_budget", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Millisecond)
		defer cancel()
		// Even if domain Now/NowFunc is pinned to 2020, budgetNow(o) must use real wall clock (not domain clock).
		o := Options{NowFunc: func() time.Time { return time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC) }}
		if hasRemainingBudgetAt(ctx, budgetNow(o), postParallelTelemetryMinBudget) {
			t.Fatal("historical domain clock spoofed remaining hook deadline budget")
		}
	})
}

func TestReconcileHookScopeViewNilDepsFailOpen(t *testing.T) {
	t.Parallel()

	t.Run("zero_value_deps_fails_open_without_panic", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		db, _ := newPreInvFastTestDB(t, 0, nil)
		st := &Store{SQLDB: db, Path: filepath.Join(dir, "search.db")}

		sc, summary, fast, err := reconcileHookScopeView(context.Background(), Deps{}, dir, st, 0)
		if err != nil {
			t.Fatalf("reconcileHookScopeView(Deps{}) err = %v, want nil", err)
		}
		if sc == nil || sc.St != st || len(sc.Projects) != 1 || sc.Projects[0] != dir {
			t.Fatalf("reconcileHookScopeView(Deps{}) scope = %+v, want root=%q", sc, dir)
		}
		if summary != "" || fast {
			t.Fatalf("reconcileHookScopeView(Deps{}) = (%q, %v), want empty/false", summary, fast)
		}
	})

	t.Run("partial_view_deps_fail_open_without_invoking_callbacks", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		db, _ := newPreInvFastTestDB(t, 0, nil)
		st := &Store{SQLDB: db, Path: filepath.Join(dir, "search.db")}

		cases := []struct {
			name string
			deps func(called *atomic.Int32) Deps
		}{
			{
				name: "missing_GitView",
				deps: func(called *atomic.Int32) Deps {
					return Deps{
						DiffCount: func(*Store, string, []Entry) (int, error) { called.Add(1); return 0, nil },
						ApplyView: func(*Store, string, []Entry) (int, error) { called.Add(1); return 0, nil },
					}
				},
			},
			{
				name: "missing_DiffCount",
				deps: func(called *atomic.Int32) Deps {
					return Deps{
						GitView:   func(string) ([]Entry, []string, error) { called.Add(1); return nil, nil, nil },
						ApplyView: func(*Store, string, []Entry) (int, error) { called.Add(1); return 0, nil },
					}
				},
			},
			{
				name: "missing_ApplyView",
				deps: func(called *atomic.Int32) Deps {
					return Deps{
						GitView:   func(string) ([]Entry, []string, error) { called.Add(1); return nil, nil, nil },
						DiffCount: func(*Store, string, []Entry) (int, error) { called.Add(1); return 0, nil },
					}
				},
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				var called atomic.Int32
				d := tc.deps(&called)
				sc, summary, fast, err := reconcileHookScopeView(context.Background(), d, dir, st, 1)
				if err != nil || sc == nil || sc.St != st || summary != "" || fast {
					t.Fatalf("%s: got (%+v, %q, %v, %v), want fail-open scope", tc.name, sc, summary, fast, err)
				}
				if got := called.Load(); got != 0 {
					t.Fatalf("%s: partial view deps invoked %d callbacks, want 0", tc.name, got)
				}
			})
		}
	})

	t.Run("launch_parallel_reconcile_warm_miss_with_nil_view_deps_does_not_panic", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		db, _ := newPreInvFastTestDB(t, 1, nil)
		st := &Store{SQLDB: db, Path: filepath.Join(dir, "search.db")}
		sc := &Scope{St: st, Projects: []string{dir}}
		ref := &hookTimeoutStoreRef{}
		ref.attach(st, dir)
		ctx := withHookTimeoutStoreRef(context.Background(), ref)

		var warmCalls atomic.Int32
		deps := Deps{
			MatchesGitWarmSig: func(context.Context, *Store, string) bool {
				warmCalls.Add(1)
				return false
			},
		}
		out := <-launchParallelScopeReconcile(ctx, deps, sc)
		if warmCalls.Load() != 1 {
			t.Fatalf("MatchesGitWarmSig calls = %d, want 1", warmCalls.Load())
		}
		if out.fastPath || out.dirtySummary != "" || len(out.leftOut) != 0 {
			t.Fatalf("warm-miss fallback with nil view deps = %+v, want empty outcome", out)
		}
	})

	t.Run("launch_parallel_reconcile_skips_partial_view_deps", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		db, _ := newPreInvFastTestDB(t, 0, nil)
		st := &Store{SQLDB: db, Path: filepath.Join(dir, "search.db")}
		sc := &Scope{St: st, Projects: []string{dir}}
		ref := &hookTimeoutStoreRef{}
		ref.attach(st, dir)
		ctx := withHookTimeoutStoreRef(context.Background(), ref)

		var viewCalls atomic.Int32
		deps := Deps{
			GitView:   func(string) ([]Entry, []string, error) { viewCalls.Add(1); return nil, nil, nil },
			DiffCount: func(*Store, string, []Entry) (int, error) { viewCalls.Add(1); return 0, nil },
			// ApplyView intentionally nil
		}
		out := <-launchParallelScopeReconcile(ctx, deps, sc)
		if viewCalls.Load() != 0 {
			t.Fatalf("partial view deps triggered %d view calls, want 0", viewCalls.Load())
		}
		if out.fastPath || out.dirtySummary != "" {
			t.Fatalf("partial view deps outcome = %+v, want empty", out)
		}
	})

	t.Run("complete_view_deps_reconciles_and_applies_view", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		db, _ := newPreInvFastTestDB(t, 1, nil)
		st := &Store{SQLDB: db, Path: filepath.Join(dir, "search.db")}

		var applied atomic.Int32
		deps := Deps{
			GitView: func(string) ([]Entry, []string, error) {
				return []Entry{{Path: "a.go", OID: "oid1", State: "modified"}}, []string{"big.bin"}, nil
			},
			DiffCount: func(*Store, string, []Entry) (int, error) { return 1, nil },
			ApplyView: func(*Store, string, []Entry) (int, error) { applied.Add(1); return 1, nil },
		}
		sc, summary, fast, err := reconcileHookScopeView(context.Background(), deps, dir, st, 1)
		if err != nil || sc == nil || fast || summary != "" {
			t.Fatalf("complete view deps = (%+v, %q, %v, %v), want applied scope", sc, summary, fast, err)
		}
		if applied.Load() != 1 || len(sc.LeftOut) != 1 || sc.LeftOut[0] != "big.bin" {
			t.Fatalf("applied=%d leftOut=%v, want 1 and [big.bin]", applied.Load(), sc.LeftOut)
		}
	})
}
