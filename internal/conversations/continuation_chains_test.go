package conversations

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestContinuationChainsPersistenceLookupAndPrune(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	baseTime := time.Date(2026, 12, 14, 16, 0, 0, 0, time.UTC)

	// Missing chains.json returns found=false, empty store, no error.
	st, found, err := LoadContinuationChains(home)
	if err != nil || found || len(st.Nodes) != 0 {
		t.Fatalf("missing chains = (%+v, %v, %v)", st, found, err)
	}

	// Record root -> child1 -> child2.
	n1 := ChainNode{
		ConversationID:       "conv-1",
		RootConversationID:   "conv-root",
		ParentConversationID: "conv-root",
		ProjectRoot:          "/repo/a",
		HandoffID:            "HANDOFF-1",
		PlanID:               "PLAN-1",
		Hop:                  1,
		MaxHops:              6,
		GitHead:              "abc111",
		PlanCheckboxDigest:   "dig1",
		Model:                "gemini-4-neon-high",
		CreatedAt:            baseTime,
	}
	st.Record(n1, baseTime)
	if err := SaveContinuationChains(home, st); err != nil {
		t.Fatalf("SaveContinuationChains(n1): %v", err)
	}

	// Verify 0600 permissions on chains.json.
	info, err := os.Stat(ContinuationChainsPath(home))
	if err != nil {
		t.Fatalf("stat chains.json: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("chains.json perm = %o, want 0600", perm)
	}

	n2 := ChainNode{
		ConversationID:       "conv-2",
		RootConversationID:   "conv-root",
		ParentConversationID: "conv-1",
		ProjectRoot:          "/repo/a",
		HandoffID:            "HANDOFF-2",
		Hop:                  2,
		MaxHops:              6,
		GitHead:              "abc222",
		Model:                "gemini-4-neon-high",
		CreatedAt:            baseTime.Add(time.Minute),
	}
	st.Record(n2, baseTime.Add(time.Minute))
	if err := SaveContinuationChains(home, st); err != nil {
		t.Fatalf("SaveContinuationChains(n2): %v", err)
	}

	loaded, found, err := LoadContinuationChains(home)
	if err != nil || !found || len(loaded.Nodes) != 2 {
		t.Fatalf("LoadContinuationChains = (%d nodes, %v, %v)", len(loaded.Nodes), found, err)
	}

	// Lookup by ConvID and by ParentConvID (double-spawn detection).
	got, ok := loaded.FindByConvID("conv-2")
	if !ok || got.RootConversationID != "conv-root" || got.Hop != 2 {
		t.Fatalf("FindByConvID(conv-2) = (%+v, %v)", got, ok)
	}
	if _, ok := loaded.FindByConvID("missing"); ok {
		t.Error("FindByConvID(missing) = true, want false")
	}
	child, ok := loaded.FindByParentConvID("conv-1")
	if !ok || child.ConversationID != "conv-2" {
		t.Fatalf("FindByParentConvID(conv-1) = (%+v, %v)", child, ok)
	}
	if _, ok := loaded.FindByParentConvID("conv-2"); ok {
		t.Error("FindByParentConvID(conv-2) = true, want false")
	}

	// 30-day retention pruning drops stale entries, keeps fresh entries.
	stale := ChainNode{
		ConversationID:       "conv-stale",
		RootConversationID:   "conv-stale-root",
		ParentConversationID: "conv-stale-root",
		ProjectRoot:          "/repo/a",
		Hop:                  1,
		MaxHops:              6,
		Model:                "gemini-4-neon-high",
		CreatedAt:            baseTime.Add(-31 * 24 * time.Hour),
	}
	loaded.Record(stale, baseTime.Add(2*time.Minute))
	if err := SaveContinuationChains(home, loaded); err != nil {
		t.Fatalf("SaveContinuationChains(stale): %v", err)
	}
	stAfterStale, _, err := LoadContinuationChains(home)
	if err != nil {
		t.Fatalf("LoadContinuationChains(after stale): %v", err)
	}
	if _, ok := stAfterStale.FindByConvID("conv-stale"); ok {
		t.Error("stale node (>30d) survived pruning")
	}
	if _, ok := stAfterStale.FindByConvID("conv-1"); !ok {
		t.Error("fresh node conv-1 was unexpectedly pruned")
	}

	// 1,000-node cap keeps the newest 1,000 entries.
	capStore := ChainStore{Version: 1}
	for i := range 1025 {
		capStore.Nodes = append(capStore.Nodes, ChainNode{
			ConversationID: fmt.Sprintf("c-%04d", i),
			CreatedAt:      baseTime.Add(time.Duration(i) * time.Second),
		})
	}
	capStore.Prune(baseTime.Add(2000 * time.Second))
	if len(capStore.Nodes) != contMaxChainNodes {
		t.Fatalf("pruned len = %d, want %d", len(capStore.Nodes), contMaxChainNodes)
	}
	if _, ok := capStore.FindByConvID("c-0000"); ok {
		t.Error("oldest entry c-0000 should have been pruned")
	}
	if _, ok := capStore.FindByConvID("c-1024"); !ok {
		t.Error("newest entry c-1024 should have been kept")
	}
}

func TestContinuationChainsLockLogAndSymlinkRefusal(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	now := time.Date(2026, 12, 14, 16, 5, 0, 0, time.UTC)

	// Non-blocking flock reports held=true when already locked, then succeeds after unlock.
	unlock, held, err := AcquireContinuationLock(home, true)
	if err != nil || held || unlock == nil {
		t.Fatalf("first AcquireContinuationLock = (%v, %v, %v)", unlock != nil, held, err)
	}
	unlock2, held2, err2 := AcquireContinuationLock(home, true)
	if err2 != nil || !held2 || unlock2 != nil {
		t.Fatalf("contended AcquireContinuationLock = (%v, %v, %v), want held=true", unlock2 != nil, held2, err2)
	}
	unlock()

	unlock3, held3, err3 := AcquireContinuationLock(home, true)
	if err3 != nil || held3 || unlock3 == nil {
		t.Fatalf("re-acquire after unlock = (%v, %v, %v)", unlock3 != nil, held3, err3)
	}
	unlock3()

	// AppendContinuationLog sanitizes control chars and PruneContinuationLog drops >30d lines.
	if err := AppendContinuationLog(home, now.Add(-31*24*time.Hour), "old-entry"); err != nil {
		t.Fatalf("AppendContinuationLog(old): %v", err)
	}
	if err := AppendContinuationLog(home, now, "spawned\nconv-9\tmodel=gemini"); err != nil {
		t.Fatalf("AppendContinuationLog(new): %v", err)
	}
	if err := PruneContinuationLog(home, now); err != nil {
		t.Fatalf("PruneContinuationLog: %v", err)
	}
	logBytes, err := os.ReadFile(ContinuationLogPath(home))
	if err != nil {
		t.Fatalf("read continuation.log: %v", err)
	}
	logText := string(logBytes)
	if strings.Contains(logText, "old-entry") {
		t.Errorf("old log entry survived 30d prune: %q", logText)
	}
	if !strings.Contains(logText, "spawned conv-9 model=gemini") {
		t.Errorf("sanitized log entry missing: %q", logText)
	}

	// Symlinked continuation dir and symlinked chains.json are refused.
	symDirHome := t.TempDir()
	cDir := ContinuationDir(symDirHome)
	_ = os.MkdirAll(filepath.Dir(cDir), 0o700)
	if err := os.Symlink(t.TempDir(), cDir); err == nil {
		if _, _, err := LoadContinuationChains(symDirHome); err == nil {
			t.Error("LoadContinuationChains on symlinked dir succeeded, want error")
		}
		if err := SaveContinuationChains(symDirHome, ChainStore{Version: 1}); err == nil {
			t.Error("SaveContinuationChains on symlinked dir succeeded, want error")
		}
	}

	symFileHome := t.TempDir()
	_ = os.MkdirAll(ContinuationDir(symFileHome), 0o700)
	realFile := filepath.Join(t.TempDir(), "chains.json")
	_ = os.WriteFile(realFile, []byte(`{"version":1,"nodes":[]}`), 0o600)
	if err := os.Symlink(realFile, ContinuationChainsPath(symFileHome)); err == nil {
		if _, _, err := LoadContinuationChains(symFileHome); err == nil {
			t.Error("LoadContinuationChains on symlinked chains.json succeeded, want error")
		}
	}
}
