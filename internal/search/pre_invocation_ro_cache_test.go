package search

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/harness"
	"github.com/kesokaj/fyr/internal/hooks"
	"github.com/kesokaj/fyr/internal/hooks/telemetry"
)

func seedGenMetadataModelAndDisplayT(t *testing.T, dbPath, model, display string) {
	t.Helper()
	db, err := sql.Open("sqlite", DSN(dbPath))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS gen_metadata (idx INTEGER PRIMARY KEY, data BLOB)`); err != nil {
		t.Fatal(err)
	}
	var inner []byte
	if model != "" {
		inner = binary.AppendUvarint(inner, uint64((19<<3)|2))
		inner = binary.AppendUvarint(inner, uint64(len(model)))
		inner = append(inner, model...)
	}
	if display != "" {
		inner = binary.AppendUvarint(inner, uint64((21<<3)|2))
		inner = binary.AppendUvarint(inner, uint64(len(display)))
		inner = append(inner, display...)
	}
	outer := binary.AppendUvarint(nil, uint64((1<<3)|2))
	outer = binary.AppendUvarint(outer, uint64(len(inner)))
	outer = append(outer, inner...)
	if _, err := db.Exec(`DELETE FROM gen_metadata`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO gen_metadata(idx, data) VALUES (0, ?)`, outer); err != nil {
		t.Fatal(err)
	}
}

func acquireExclusiveLockT(t *testing.T, dbPath string) func() {
	t.Helper()
	db, err := sql.Open("sqlite", DSN(dbPath))
	if err != nil {
		t.Fatalf("open lock db %s: %v", dbPath, err)
	}
	conn, err := db.Conn(context.Background())
	if err != nil {
		db.Close()
		t.Fatalf("conn lock db %s: %v", dbPath, err)
	}
	if _, err := conn.ExecContext(context.Background(), `PRAGMA locking_mode=EXCLUSIVE; BEGIN EXCLUSIVE`); err != nil {
		conn.Close()
		db.Close()
		t.Fatalf("acquire exclusive lock on %s: %v", dbPath, err)
	}
	released := false
	release := func() {
		if released {
			return
		}
		released = true
		_, _ = conn.ExecContext(context.Background(), `ROLLBACK; PRAGMA locking_mode=NORMAL`)
		_ = conn.Close()
		_ = db.Close()
	}
	t.Cleanup(release)
	return release
}

func TestPreInvocationBoundedROUnderLockNoTempCopy(t *testing.T) {
	dir := setupHookRepo(t)
	home := t.TempDir()
	if err := Index(Options{Dir: dir, Home: home}, io.Discard); err != nil {
		t.Fatalf("Index: %v", err)
	}
	const convID = "conv-locked-ro"
	seedWatchdogSummaryDB(t, home)
	agyDir := filepath.Join(home, ".gemini", "antigravity-cli")
	brainDir := filepath.Join(agyDir, "brain", convID)
	convDir := filepath.Join(agyDir, "conversations")
	if err := os.MkdirAll(brainDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(convDir, 0o700); err != nil {
		t.Fatal(err)
	}
	convDBPath := filepath.Join(convDir, convID+".db")
	seedGenMetadataModelAndDisplayT(t, convDBPath, "claude-opus-5-5-high", "Claude Opus 5.5 (High)")
	summaryDBPath := filepath.Join(agyDir, "conversation_summaries.db")
	sumDB, err := sql.Open("sqlite", DSN(summaryDBPath))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sumDB.Exec(`INSERT INTO conversation_summaries VALUES (?, '2026-11-18T10:00:00Z', '[]', '', '')`, convID); err != nil {
		sumDB.Close()
		t.Fatal(err)
	}
	sumDB.Close()

	// Prime once on another conversation so OS page cache and driver init are warm.
	primeReq, _ := json.Marshal(map[string]any{
		"conversationId": "conv-lock-prime",
		"workspacePaths": []string{dir},
		"modelName":      "gemini-4-neon-high",
		"invocationNum":  0,
		"lastUserInput":  "Inspect service.go",
	})
	var primeOut bytes.Buffer
	if err := Search(Options{Dir: dir, Home: home, Hook: "pre-invocation", HookIn: bytes.NewReader(primeReq)}, &primeOut); err != nil {
		t.Fatalf("prime pre-invocation: %v", err)
	}

	// Hold true SQLITE_BUSY exclusive locks on both agy SQLite DBs (D8).
	unlockSummary := acquireExclusiveLockT(t, summaryDBPath)
	defer unlockSummary()
	unlockConv := acquireExclusiveLockT(t, convDBPath)
	defer unlockConv()

	req, _ := json.Marshal(map[string]any{
		"conversationId":        convID,
		"workspacePaths":        []string{dir},
		"artifactDirectoryPath": brainDir,
		"modelName":             "auto",
		"invocationNum":         0,
		"lastUserInput":         "Update ReconcileProjectIndex in service.go",
	})
	var out bytes.Buffer
	start := time.Now()
	if err := Search(Options{Dir: dir, Home: home, Hook: "pre-invocation", HookIn: bytes.NewReader(req)}, &out); err != nil {
		t.Fatalf("PreInvocation under lock: %v", err)
	}
	elapsed := time.Since(start)
	limit := 100 * time.Millisecond
	if defaultHookDeadline > 200*time.Millisecond {
		limit = 250 * time.Millisecond
	}
	if elapsed >= limit {
		t.Fatalf("PreInvocation under exclusive agy DB locks took %v, want < %v", elapsed, limit)
	}

	var resp PreInvocationOutput
	if err := json.Unmarshal(out.Bytes(), &resp); err != nil || len(resp.InjectSteps) == 0 {
		t.Fatalf("expected valid fail-open PreInvocation output, err=%v raw=%s", err, out.String())
	}

	// Direct telemetry check under lock fails open quickly without creating temp copy dirs.
	tStart := time.Now()
	info := telemetry.ResolvePreInvocationModelInfo(context.Background(), home, telemetry.ModelsCatalogFile{}, false, telemetry.ConvInput{
		ConversationID:        convID,
		ArtifactDirectoryPath: brainDir,
		ModelName:             "auto",
	}, telemetry.ConvDeps{
		RODSN:       hookRODSN,
		ProtoFields: searchProtoFields,
	})
	if tElapsed := time.Since(tStart); info.ID != "" || info.Display != "" || tElapsed >= limit {
		t.Fatalf("ResolvePreInvocationModelInfo under lock = (%+v, %v), want empty info in < %v", info, tElapsed, limit)
	}

	// Verify zero temp copy dirs created in brainDir or state dir after both hook and direct calls.
	for _, checkDir := range []string{brainDir, filepath.Dir(brainDir), filepath.Join(home, harness.StateDir)} {
		entries, err := os.ReadDir(checkDir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), ".fyr-conv-") || strings.HasPrefix(e.Name(), "watchdog-agy-") {
				t.Fatalf("unexpected temp copy dir %q left in %s", e.Name(), checkDir)
			}
		}
	}

	// Verify openLedgerStoreBoundedCtx respects remaining short ctx deadline under exclusive lock.
	unlockSearch := acquireExclusiveLockT(t, projectDB(dir))
	defer unlockSearch()
	shortCtx, cancel := context.WithTimeout(context.Background(), 15*time.Millisecond)
	defer cancel()
	lStart := time.Now()
	st, _, lErr := openLedgerStoreBoundedCtx(shortCtx, dir)
	lElapsed := time.Since(lStart)
	if st != nil {
		st.close()
		t.Fatal("openLedgerStoreBoundedCtx succeeded while search.db held exclusive lock")
	}
	if lErr == nil {
		t.Fatal("openLedgerStoreBoundedCtx returned nil error under exclusive lock")
	}
	if lElapsed >= limit {
		t.Fatalf("openLedgerStoreBoundedCtx under lock took %v, want < %v", lElapsed, limit)
	}
}

func TestPreInvocationMainRoleCachedTurn2(t *testing.T) {
	dir := setupHookRepo(t)
	home := t.TempDir()
	if err := Index(Options{Dir: dir, Home: home}, io.Discard); err != nil {
		t.Fatalf("Index: %v", err)
	}
	seedWatchdogSummaryDB(t, home)
	summaryDBPath := filepath.Join(home, ".gemini", "antigravity-cli", "conversation_summaries.db")

	summaryROCalls := 0
	spyDeps := hookDeps()
	baseRO := spyDeps.RODSN
	spyDeps.RODSN = func(p string) string {
		if strings.HasSuffix(p, "conversation_summaries.db") {
			summaryROCalls++
		}
		return baseRO(p)
	}
	runTurn := func(convID, prompt string) PreInvocationOutput {
		t.Helper()
		req, _ := json.Marshal(map[string]any{
			"conversationId": convID,
			"workspacePaths": []string{dir},
			"modelName":      "gemini-4-neon-high",
			"invocationNum":  1,
			"lastUserInput":  prompt,
		})
		var out bytes.Buffer
		if err := hooks.RunHook(spyDeps, toHooksOptions(Options{Dir: dir, Home: home, Hook: "pre-invocation", hookDeadline: testHookDeadline}), bytes.NewReader(req), &out); err != nil {
			t.Fatalf("PreInvocation(%s): %v", convID, err)
		}
		var resp PreInvocationOutput
		if err := json.Unmarshal(out.Bytes(), &resp); err != nil {
			t.Fatalf("unmarshal(%s): %v", convID, err)
		}
		return resp
	}

	readRole := func(convID string) string {
		t.Helper()
		st, _, err := openLedgerStore(dir)
		if err != nil {
			t.Fatal(err)
		}
		defer st.close()
		var role string
		_ = st.db.QueryRow(`SELECT COALESCE(agent_role, '') FROM session_meta WHERE conversation_id = ?`, convID).Scan(&role)
		return role
	}

	// 1. Unflushed Turn 1 (sql.ErrNoRows) must NOT pin "main"; Turn 2 detects late-arriving subagent row.
	_ = runTurn("conv-unflushed-sub", "Inspect ReconcileProjectIndex in service.go")
	if got := readRole("conv-unflushed-sub"); got != "" {
		t.Fatalf("unflushed Turn 1 pinned agent_role=%q, want empty", got)
	}
	sumDB, err := sql.Open("sqlite", DSN(summaryDBPath))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sumDB.Exec(`INSERT INTO conversation_summaries VALUES ('conv-unflushed-sub', '2026-11-18T10:00:00Z', '[]', 'reviewer', 'conv-main')`); err != nil {
		sumDB.Close()
		t.Fatal(err)
	}
	if _, err := sumDB.Exec(`INSERT INTO conversation_summaries VALUES ('conv-busy-main', '2026-11-18T10:00:00Z', '[]', '', '')`); err != nil {
		sumDB.Close()
		t.Fatal(err)
	}
	sumDB.Close()
	_ = runTurn("conv-unflushed-sub", "Check service.go error handling")
	if got := readRole("conv-unflushed-sub"); got != "reviewer" {
		t.Fatalf("Turn 2 after summary flush got agent_role=%q, want reviewer", got)
	}

	// 2. Busy Turn 1 (SQLITE_BUSY) must NOT pin "main".
	unlock := acquireExclusiveLockT(t, summaryDBPath)
	_ = runTurn("conv-busy-main", "Inspect ReconcileProjectIndex in service.go")
	unlock()
	if got := readRole("conv-busy-main"); got != "" {
		t.Fatalf("busy Turn 1 pinned agent_role=%q, want empty", got)
	}

	// 3. Confirmed main Turn 2 queries conversation_summaries.db once and persists "main".
	callsBeforeTurn2 := summaryROCalls
	_ = runTurn("conv-busy-main", "Update ReconcileProjectIndex in service.go")
	if got := readRole("conv-busy-main"); got != "main" {
		t.Fatalf("confirmed main Turn 2 got agent_role=%q, want main", got)
	}
	if summaryROCalls != callsBeforeTurn2+1 {
		t.Fatalf("confirmed main Turn 2 summaryROCalls=%d, want %d", summaryROCalls, callsBeforeTurn2+1)
	}

	// 4. Turn 3 skips conversation_summaries.db completely (zero RODSN calls even while DB exists).
	callsBeforeTurn3 := summaryROCalls
	_ = runTurn("conv-busy-main", "Verify service.go tests")
	if summaryROCalls != callsBeforeTurn3 {
		t.Fatalf("cached main Turn 3 queried conversation_summaries.db (%d -> %d), want 0 DB hits", callsBeforeTurn3, summaryROCalls)
	}
	if got := readRole("conv-busy-main"); got != "main" {
		t.Fatalf("cached main Turn 3 got agent_role=%q, want main", got)
	}
}

func TestPreInvocationConvModelCacheAndExplicitRefresh(t *testing.T) {
	dir := setupHookRepo(t)
	home := t.TempDir()
	if err := Index(Options{Dir: dir, Home: home}, io.Discard); err != nil {
		t.Fatalf("Index: %v", err)
	}
	const convID = "conv-model-cache"
	agyDir := filepath.Join(home, ".gemini", "antigravity-cli")
	brainDir := filepath.Join(agyDir, "brain", convID)
	convDir := filepath.Join(agyDir, "conversations")
	if err := os.MkdirAll(brainDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(convDir, 0o700); err != nil {
		t.Fatal(err)
	}
	convDBPath := filepath.Join(convDir, convID+".db")
	seedGenMetadataModelAndDisplayT(t, convDBPath, "custom-model-v1", "Custom\tModel\nV1\x00")

	st, _, err := openLedgerStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.close()

	roCalls := 0
	deps := telemetry.ConvDeps{
		MetaDB: st.db,
		RODSN: func(p string) string {
			roCalls++
			return hookRODSN(p)
		},
		ProtoFields: searchProtoFields,
	}

	// 1. Auto Turn 1: cache miss -> reads live <convID>.db once via RODSN and caches conv_model:<convID>.
	info1 := telemetry.ResolvePreInvocationModelInfo(context.Background(), home, telemetry.ModelsCatalogFile{}, false, telemetry.ConvInput{
		ConversationID:        convID,
		ArtifactDirectoryPath: brainDir,
		ModelName:             "auto",
	}, deps)
	if info1.ID != "custom-model-v1" || roCalls != 1 {
		t.Fatalf("Turn 1 auto = %+v (roCalls=%d), want custom-model-v1 roCalls=1", info1, roCalls)
	}
	var cachedVal string
	if err := st.db.QueryRow(`SELECT value FROM meta WHERE key = ?`, "conv_model:"+convID).Scan(&cachedVal); err != nil {
		t.Fatalf("missing conv_model:%s in meta: %v", convID, err)
	}
	parts := strings.Split(cachedVal, "\t")
	if len(parts) != 3 || parts[1] != "custom-model-v1" || strings.ContainsAny(parts[2], "\t\r\n\x00") {
		t.Fatalf("unexpected conv_model cached value %q", cachedVal)
	}

	// 2. Auto Turn 2: fresh cache hit -> returns cached (modelID, display) without touching <convID>.db!
	unlock := acquireExclusiveLockT(t, convDBPath)
	info2 := telemetry.ResolvePreInvocationModelInfo(context.Background(), home, telemetry.ModelsCatalogFile{}, false, telemetry.ConvInput{
		ConversationID:        convID,
		ArtifactDirectoryPath: brainDir,
		ModelName:             "auto",
	}, deps)
	unlock()
	if info2.ID != "custom-model-v1" || info2.Display != info1.Display || roCalls != 1 {
		t.Fatalf("Turn 2 cached auto = %+v (roCalls=%d), want %+v with roCalls=1", info2, roCalls, info1)
	}

	// 3. Explicit model (/model switch): uses in.ModelName directly and refreshes conv_model:<convID>.
	info3 := telemetry.ResolvePreInvocationModelInfo(context.Background(), home, telemetry.ModelsCatalogFile{}, false, telemetry.ConvInput{
		ConversationID:        convID,
		ArtifactDirectoryPath: brainDir,
		ModelName:             "gemini-4-neon-high",
	}, deps)
	if info3.ID != "gemini-4-neon-high" {
		t.Fatalf("Turn 3 explicit = %+v, want gemini-4-neon-high", info3)
	}
	// Auto Turn 4 must now see the refreshed model without touching <convID>.db.
	roBeforeTurn4 := roCalls
	info4 := telemetry.ResolvePreInvocationModelInfo(context.Background(), home, telemetry.ModelsCatalogFile{}, false, telemetry.ConvInput{
		ConversationID:        convID,
		ArtifactDirectoryPath: brainDir,
		ModelName:             "auto",
	}, deps)
	if info4.ID != "gemini-4-neon-high" || roCalls != roBeforeTurn4 {
		t.Fatalf("Turn 4 auto after explicit refresh = %+v (roCalls=%d vs %d), want gemini-4-neon-high without DB hit", info4, roCalls, roBeforeTurn4)
	}

	// 4. Stale conv_model (> 6h TTL): re-queries live <convID>.db via RODSN.
	staleTS := strconv.FormatInt(time.Now().Add(-7*time.Hour).Unix(), 10)
	if _, err := st.db.Exec(`UPDATE meta SET value = ? WHERE key = ?`, staleTS+"\tgemini-4-neon-high\tStale", "conv_model:"+convID); err != nil {
		t.Fatal(err)
	}
	info5 := telemetry.ResolvePreInvocationModelInfo(context.Background(), home, telemetry.ModelsCatalogFile{}, false, telemetry.ConvInput{
		ConversationID:        convID,
		ArtifactDirectoryPath: brainDir,
		ModelName:             "auto",
	}, deps)
	if info5.ID != "custom-model-v1" || roCalls != roBeforeTurn4+1 {
		t.Fatalf("Turn 5 stale TTL = %+v (roCalls=%d vs %d), want live re-read custom-model-v1", info5, roCalls, roBeforeTurn4+1)
	}

	// 5. Explicit non-catalog model with wantID != "" checks model_display:<id> first, falls back to live RODSN.
	seedGenMetadataModelAndDisplayT(t, convDBPath, "custom-noncat-2", "NonCat Display Two")
	roBeforeNonCat := roCalls
	info6 := telemetry.ResolvePreInvocationModelInfo(context.Background(), home, telemetry.ModelsCatalogFile{}, false, telemetry.ConvInput{
		ConversationID:        convID,
		ArtifactDirectoryPath: brainDir,
		ModelName:             "custom-noncat-2",
	}, deps)
	if info6.ID != "custom-noncat-2" || info6.Display != "NonCat Display Two" || roCalls != roBeforeNonCat+1 {
		t.Fatalf("non-catalog display lookup = %+v (roCalls=%d vs %d), want NonCat Display Two with 1 RODSN hit", info6, roCalls, roBeforeNonCat+1)
	}
	info7 := telemetry.ResolvePreInvocationModelInfo(context.Background(), home, telemetry.ModelsCatalogFile{}, false, telemetry.ConvInput{
		ConversationID:        convID,
		ArtifactDirectoryPath: brainDir,
		ModelName:             "custom-noncat-2",
	}, deps)
	if info7.Display != "NonCat Display Two" || roCalls != roBeforeNonCat+1 {
		t.Fatalf("cached model_display lookup = %+v (roCalls=%d vs %d), want cached NonCat Display Two", info7, roCalls, roBeforeNonCat+1)
	}
}
