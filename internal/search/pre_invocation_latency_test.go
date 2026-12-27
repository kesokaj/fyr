package search

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"fmt"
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

func TestPreInvocationWarmLatencyUnder40ms(t *testing.T) {
	dir := newRepo(t)
	home := t.TempDir()
	for pkgIdx := 0; pkgIdx < 6; pkgIdx++ {
		for fileIdx := 0; fileIdx < 6; fileIdx++ {
			rel := fmt.Sprintf("internal/pkg%d/mod%d.go", pkgIdx, fileIdx)
			src := fmt.Sprintf("package pkg%d\n\nfunc HandleSlice%d_%d(input string) (string, error) {\n\treturn input, nil\n}\n", pkgIdx, pkgIdx, fileIdx)
			writeFile(t, dir, rel, src)
		}
	}
	writeFile(t, dir, "service.go", hookSampleServiceSrc)
	commitAll(t, dir, "populate warm latency fixture")

	if err := Index(Options{Dir: dir, Home: home}, io.Discard); err != nil {
		t.Fatalf("Index: %v", err)
	}

	makePayload := func(convID string) []byte {
		b, _ := json.Marshal(map[string]any{
			"conversationId": convID,
			"workspacePaths": []string{dir},
			"modelName":      "gemini-4-neon-high",
			"invocationNum":  1,
			"lastUserInput":  "Update ReconcileProjectIndex in service.go to validate empty root and run go test",
		})
		return b
	}

	// Prime SQLite driver / OS page cache once, then measure a fresh Turn-0 conversation.
	var primeOut bytes.Buffer
	if err := Search(Options{Dir: dir, Home: home, Hook: "pre-invocation", HookIn: bytes.NewReader(makePayload("conv-warm-prime"))}, &primeOut); err != nil {
		t.Fatalf("prime pre-invocation: %v", err)
	}

	//Forbid git subprocesses by putting an empty PATH during the warm Turn-0 measurement!
	t.Setenv("PATH", t.TempDir())
	payload := makePayload("conv-warm-turn0")
	var out bytes.Buffer
	start := time.Now()
	if err := Search(Options{Dir: dir, Home: home, Hook: "pre-invocation", HookIn: bytes.NewReader(payload)}, &out); err != nil {
		t.Fatalf("warm Turn-0 pre-invocation: %v", err)
	}
	warmLimit := 40 * time.Millisecond
	if defaultHookDeadline > 200*time.Millisecond {
		warmLimit = 200 * time.Millisecond // -race adds overhead under go test -race ./... contention
	}
	elapsed := time.Since(start)
	if elapsed >= warmLimit {
		t.Fatalf("warm Turn-0 PreInvocation took %v, want < %v", elapsed, warmLimit)
	}

	var resp PreInvocationOutput
	if err := json.Unmarshal(out.Bytes(), &resp); err != nil || len(resp.InjectSteps) != 1 || resp.InjectSteps[0].SystemMessage == nil {
		t.Fatalf("unmarshal warm output: err=%v raw=%s", err, out.String())
	}
	sysMsg := resp.InjectSteps[0].SystemMessage.SystemMessage
	if !strings.Contains(sysMsg, "Targets:   service.go") || strings.Contains(sysMsg, "AstSlice:") {
		t.Errorf("warm Turn-0 expected lean Targets without routine AstSlice:\n%s", sysMsg)
	}

	st, _, err := openLedgerStore(dir)
	if err != nil {
		t.Fatalf("openLedgerStore: %v", err)
	}
	defer st.close()
	rows, err := st.listConversationVetHistory("conv-warm-turn0", 5)
	if err != nil || len(rows) != 1 {
		t.Fatalf("listConversationVetHistory: err=%v rows=%+v", err, rows)
	}
	if rows[0].InjectedBytes != len(sysMsg) || rows[0].TimedOut || rows[0].DurationMS < 0 || rows[0].DurationMS >= int(warmLimit.Milliseconds()) {
		t.Errorf("unexpected v11 vet_history metrics: %+v (want InjectedBytes=%d, TimedOut=false, DurationMS<%d)", rows[0], len(sysMsg), warmLimit.Milliseconds())
	}
}

func TestVetHistoryV11TimeoutApprovalDedupAndKneeDedup(t *testing.T) {
	dir := setupHookRepo(t)
	home := t.TempDir()
	if err := Index(Options{Dir: dir, Home: home}, io.Discard); err != nil {
		t.Fatalf("Index: %v", err)
	}
	transcript := filepath.Join(t.TempDir(), "transcript.jsonl")
	// 1,240,000 bytes => 310K tokens (>= 300K 60% knee for gemini-4-neon-high).
	if err := os.WriteFile(transcript, bytes.Repeat([]byte("a"), 1_240_000), 0o600); err != nil {
		t.Fatal(err)
	}

	runPreInv := func(convID, prompt string, extra int) PreInvocationOutput {
		t.Helper()
		if extra > 0 {
			if err := os.WriteFile(transcript, bytes.Repeat([]byte("a"), 1_240_000+extra), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		req, _ := json.Marshal(map[string]any{
			"conversationId": convID,
			"workspacePaths": []string{dir},
			"transcriptPath": transcript,
			"modelName":      "gemini-4-neon-high",
			"invocationNum":  0,
			"lastUserInput":  prompt,
		})
		var out bytes.Buffer
		if err := Search(Options{Dir: dir, Home: home, Hook: "pre-invocation", HookIn: bytes.NewReader(req)}, &out); err != nil {
			t.Fatalf("pre-invocation(%q): %v", prompt, err)
		}
		var resp PreInvocationOutput
		if err := json.Unmarshal(out.Bytes(), &resp); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		return resp
	}

	// 1. Turn 1 above 300K knee emits [CONTEXT_KNEE_WARNING] once.
	r1 := runPreInv("conv-dedup-v11", "Inspect ReconcileProjectIndex in service.go", 0)
	if len(r1.InjectSteps) == 0 || !strings.Contains(r1.InjectSteps[0].SystemMessage.SystemMessage, "300K 60% model knee") {
		t.Fatalf("Turn 1 expected 300K knee warning, got %+v", r1)
	}

	// 2. Consecutive short IntentApproval ("go all approved") turns in the same knee bucket:
	//    - do NOT repeat [CONTEXT_KNEE_WARNING] (so PASS_THROUGH returns empty InjectSteps)
	//    - collapse into a single vet_history row instead of inserting duplicate rows!
	for i := 1; i <= 3; i++ {
		rApp := runPreInv("conv-dedup-v11", "go all approved", i*1000)
		if len(rApp.InjectSteps) != 0 {
			t.Fatalf("approval turn #%d repeated knee banner on no-op pass-through (%+v)", i, rApp.InjectSteps)
		}
	}

	st, _, err := openLedgerStore(dir)
	if err != nil {
		t.Fatalf("openLedgerStore: %v", err)
	}
	rows, err := st.listConversationVetHistory("conv-dedup-v11", 10)
	st.close()
	if err != nil || len(rows) != 2 {
		t.Fatalf("expected 2 vet_history rows (1 question + 1 collapsed approval), got len=%d err=%v rows=%+v", len(rows), err, rows)
	}
	if rows[1].Intent != IntentApproval || rows[1].InjectedBytes != 0 {
		t.Errorf("collapsed approval row = %+v, want Intent=APPROVAL InjectedBytes=0", rows[1])
	}

	// 3. Hard deadline timeout records best-effort timed_out = 1 in vet_history cleanly.
	done := make(chan struct{})
	defer func() { <-done }()
	reqTimeout, _ := json.Marshal(map[string]any{
		"conversationId": "conv-timeout-v11",
		"workspacePaths": []string{dir},
		"invocationNum":  1,
		"lastUserInput":  "Fix ReconcileProjectIndex in service.go",
	})
	var tOut bytes.Buffer
	err = Search(Options{
		Dir:          dir,
		Home:         home,
		Hook:         "pre-invocation",
		HookIn:       bytes.NewReader(reqTimeout),
		hookDeadline: 40 * time.Millisecond,
		hookDispatch: func(ctx context.Context, _ Options, _ string, _ string, _ HookInput, _ io.Writer) error {
			defer close(done)
			<-ctx.Done()
			return ctx.Err()
		},
	}, &tOut)
	if err != nil {
		t.Fatalf("timeout Search error: %v", err)
	}
	st2, _, err := openLedgerStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st2.close()
	tRows, err := st2.listConversationVetHistory("conv-timeout-v11", 5)
	if err != nil || len(tRows) != 1 || !tRows[0].TimedOut || tRows[0].DurationMS < 35 || tRows[0].InjectedBytes != 0 {
		t.Fatalf("timeout vet_history row = %+v, err=%v; want 1 row with TimedOut=true DurationMS>=35 InjectedBytes=0", tRows, err)
	}
}

func TestWarmSigInvalidatesOnUntrackedSubdirFileEdit(t *testing.T) {
	dir := newRepo(t)
	home := t.TempDir()
	writeFile(t, dir, "service.go", hookSampleServiceSrc)
	commitAll(t, dir, "init")
	if err := Index(Options{Dir: dir, Home: home}, io.Discard); err != nil {
		t.Fatalf("Index: %v", err)
	}
	st, _, err := openLedgerStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.close()
	st.saveGitWarmSig(dir)

	subFile := filepath.Join(dir, "untrackedpkg", "nested", "a.go")
	writeFile(t, dir, "untrackedpkg/nested/a.go", "package nested\nfunc One() {}\n")
	if st.matchesGitWarmSig(context.Background(), dir) {
		t.Fatalf("warm sig matched after creating untracked subdirectory file")
	}
	st.saveGitWarmSig(dir)
	if !st.matchesGitWarmSig(context.Background(), dir) {
		t.Fatalf("warm sig failed to match freshly saved untracked subdirectory file")
	}
	time.Sleep(5 * time.Millisecond)
	if err := os.WriteFile(subFile, []byte("package nested\nfunc OneRenamedForMoreBytes() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if st.matchesGitWarmSig(context.Background(), dir) {
		t.Fatalf("warm sig stayed valid after editing %s inside untracked subdirectory", subFile)
	}
}

func TestGitWarmSigHandlesOver128Dirs(t *testing.T) {
	dir := newRepo(t)
	home := t.TempDir()
	for i := 0; i < 160; i++ {
		rel := fmt.Sprintf("internal/d%03d/mod.go", i)
		writeFile(t, dir, rel, fmt.Sprintf("package d%03d\nfunc fn%d() int { return %d }\n", i, i, i))
	}
	commitAll(t, dir, "160 directories")
	if err := Index(Options{Dir: dir, Home: home}, io.Discard); err != nil {
		t.Fatalf("Index: %v", err)
	}
	sig, ok := computeGitWarmSignature(dir)
	if !ok || sig == "" {
		t.Fatalf("computeGitWarmSignature on 160 dirs = (%q, %v), want non-empty, true", sig, ok)
	}
	st, _, err := openLedgerStore(dir)
	if err != nil {
		t.Fatalf("openLedgerStore: %v", err)
	}
	defer st.close()
	st.saveGitWarmSig(dir)
	if !st.matchesGitWarmSig(context.Background(), dir) {
		t.Fatalf("matchesGitWarmSig = false after saveGitWarmSig on 160 dirs")
	}
}

func TestGitWarmSigSkipsTrackedAgentsScratch(t *testing.T) {
	dir := newRepo(t)
	home := t.TempDir()
	writeFile(t, dir, ".agents/rules/r.md", "# Rule\n")
	writeFile(t, dir, ".agents/scratch/.gitkeep", "")
	writeFile(t, dir, "service.go", hookSampleServiceSrc)
	commitAll(t, dir, "scaffolded with .agents/scratch")
	if err := Index(Options{Dir: dir, Home: home}, io.Discard); err != nil {
		t.Fatalf("Index: %v", err)
	}
	for i := 0; i < 300; i++ {
		writeFile(t, dir, fmt.Sprintf(".agents/scratch/tmp/f%03d.txt", i), "x\n")
	}
	if err := os.MkdirAll(filepath.Join(dir, ".agents/scratch/sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "service.go"), filepath.Join(dir, ".agents/scratch/sub/sym")); err != nil {
		t.Fatal(err)
	}
	sig, ok := computeGitWarmSignature(dir)
	if !ok || sig == "" {
		t.Fatalf("computeGitWarmSignature with busy .agents/scratch = (%q, %v), want non-empty, true", sig, ok)
	}
	st, _, err := openLedgerStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.close()
	st.saveGitWarmSig(dir)
	if !st.matchesGitWarmSig(context.Background(), dir) {
		t.Fatal("matchesGitWarmSig = false right after saveGitWarmSig")
	}
	writeFile(t, dir, ".agents/scratch/more/extra.txt", "y\n")
	if !st.matchesGitWarmSig(context.Background(), dir) {
		t.Fatal("matchesGitWarmSig invalidated by untracked file in .agents/scratch")
	}
	writeFile(t, dir, ".agents/rules/extra.md", "# Extra\n")
	if st.matchesGitWarmSig(context.Background(), dir) {
		t.Fatal("matchesGitWarmSig stayed valid after adding untracked file in .agents/rules")
	}
}

func TestPreInvocationBoundedLatencyLargeRepo(t *testing.T) {
	dir := newRepo(t)
	home := t.TempDir()
	for pkgIdx := 0; pkgIdx < 40; pkgIdx++ {
		for fileIdx := 0; fileIdx < 4; fileIdx++ {
			rel := fmt.Sprintf("internal/mod%02d/part%d.go", pkgIdx, fileIdx)
			src := fmt.Sprintf("package mod%02d\n\nfunc Worker%02d_%d(v int) int {\n\treturn helper%02d_%d(v)\n}\n\nfunc helper%02d_%d(v int) int {\n\treturn v + 1\n}\n", pkgIdx, pkgIdx, fileIdx, pkgIdx, fileIdx, pkgIdx, fileIdx)
			writeFile(t, dir, rel, src)
		}
	}
	writeFile(t, dir, "service.go", hookSampleServiceSrc)
	commitAll(t, dir, "large repo fixture")
	if err := Index(Options{Dir: dir, Home: home}, io.Discard); err != nil {
		t.Fatalf("Index: %v", err)
	}

	makePayload := func(convID, prompt string) []byte {
		b, _ := json.Marshal(map[string]any{
			"conversationId": convID,
			"workspacePaths": []string{dir},
			"modelName":      "gemini-4-neon-high",
			"invocationNum":  1,
			"lastUserInput":  prompt,
		})
		return b
	}

	var primeOut bytes.Buffer
	if err := Search(Options{Dir: dir, Home: home, Hook: "pre-invocation", HookIn: bytes.NewReader(makePayload("conv-large-prime", "Update ReconcileProjectIndex in service.go"))}, &primeOut); err != nil {
		t.Fatalf("prime: %v", err)
	}

	t.Setenv("PATH", t.TempDir())
	warmLimit := 40 * time.Millisecond
	if defaultHookDeadline > 200*time.Millisecond {
		warmLimit = defaultHookDeadline / 2 // absorb parallel go test -race ./... CPU contention
	}

	// 1. Targeted prompt hits ReconcileProjectIndex quickly with non-empty capsule.
	var out bytes.Buffer
	start := time.Now()
	if err := Search(Options{Dir: dir, Home: home, Hook: "pre-invocation", HookIn: bytes.NewReader(makePayload("conv-large-hit", "Update ReconcileProjectIndex in service.go to validate empty root and run go test"))}, &out); err != nil {
		t.Fatalf("warm hit: %v", err)
	}
	if elapsed := time.Since(start); elapsed >= warmLimit {
		t.Fatalf("warm hit PreInvocation took %v, want < %v", elapsed, warmLimit)
	}
	var resp PreInvocationOutput
	if err := json.Unmarshal(out.Bytes(), &resp); err != nil || len(resp.InjectSteps) != 1 || resp.InjectSteps[0].SystemMessage == nil {
		t.Fatalf("unmarshal warm hit: err=%v raw=%s", err, out.String())
	}
	if !strings.Contains(resp.InjectSteps[0].SystemMessage.SystemMessage, "Targets:   service.go") || strings.Contains(resp.InjectSteps[0].SystemMessage.SystemMessage, "AstSlice:") {
		t.Errorf("warm hit expected lean Targets without routine AstSlice:\n%s", resp.InjectSteps[0].SystemMessage.SystemMessage)
	}

	// 2. Approval/trivial prompt stays fast and PASS_THROUGH (empty InjectSteps).
	var appOut bytes.Buffer
	appStart := time.Now()
	if err := Search(Options{Dir: dir, Home: home, Hook: "pre-invocation", HookIn: bytes.NewReader(makePayload("conv-large-app", "go all approved"))}, &appOut); err != nil {
		t.Fatalf("approval: %v", err)
	}
	if elapsed := time.Since(appStart); elapsed >= warmLimit {
		t.Fatalf("approval PreInvocation took %v, want < %v", elapsed, warmLimit)
	}
	var appResp PreInvocationOutput
	if err := json.Unmarshal(appOut.Bytes(), &appResp); err != nil {
		t.Fatalf("unmarshal approval: %v", err)
	}
	if len(appResp.InjectSteps) != 0 {
		t.Errorf("approval expected PASS_THROUGH empty InjectSteps, got %+v", appResp)
	}

	// 3. Off-topic conversational question stays fast with zero false AST pivots.
	offLimit := warmLimit
	if defaultHookDeadline > 200*time.Millisecond {
		// FTS5 fallback executes inside modernc.org/sqlite under -d=checkptr when -race is active.
		offLimit = defaultHookDeadline
	}
	var offOut bytes.Buffer
	offStart := time.Now()
	if err := Search(Options{Dir: dir, Home: home, Hook: "pre-invocation", HookIn: bytes.NewReader(makePayload("conv-large-off", "Why did the dog bark loudly at midnight yesterday?"))}, &offOut); err != nil {
		t.Fatalf("off-topic: %v", err)
	}
	if elapsed := time.Since(offStart); elapsed >= offLimit {
		t.Fatalf("off-topic PreInvocation took %v, want < %v", elapsed, offLimit)
	}

	st, _, err := openLedgerStore(dir)
	if err != nil {
		t.Fatalf("openLedgerStore: %v", err)
	}
	defer st.close()
	rows, err := st.listConversationVetHistory("conv-large-hit", 5)
	if err != nil || len(rows) != 1 || rows[0].TimedOut || rows[0].InjectedBytes <= 0 {
		t.Fatalf("conv-large-hit vet_history = %+v, err=%v; want TimedOut=false InjectedBytes>0", rows, err)
	}
	offRows, err := st.listConversationVetHistory("conv-large-off", 5)
	if err != nil || len(offRows) != 1 || offRows[0].TimedOut || len(offRows[0].PivotFiles) != 0 {
		t.Fatalf("conv-large-off vet_history = %+v, err=%v; want TimedOut=false PivotFiles=[]", offRows, err)
	}
}

func TestBoundedSymGraphPriorityHopsAndSingleWordFTS(t *testing.T) {
	dir := newRepo(t)
	home := t.TempDir()

	// 1. Active file with 85 symbols must not starve prompt symbol UniqueTargetSymbol or its caller.
	var helpers strings.Builder
	helpers.WriteString("package app\n\n")
	for i := 0; i < 85; i++ {
		fmt.Fprintf(&helpers, "func Helper%02d() int { return %d }\n", i, i)
	}
	writeFile(t, dir, "a_active.go", helpers.String())
	writeFile(t, dir, "z_target.go", "package app\n\n// Backpressure telemetry coordinator handles queue draining.\nfunc UniqueTargetSymbol() int {\n\treturn 42\n}\n")
	writeFile(t, dir, "z_caller.go", "package app\n\nfunc InvokeTargetAlpha() int {\n\treturn UniqueTargetSymbol()\n}\n")

	// 2. 4-file 3-hop chain for --hops 3 verification.
	writeFile(t, dir, "hop_a.go", "package app\nfunc ChainHopZero() int { return ChainHopOne() }\n")
	writeFile(t, dir, "hop_b.go", "package app\nfunc ChainHopOne() int { return ChainHopTwo() }\n")
	writeFile(t, dir, "hop_c.go", "package app\nfunc ChainHopTwo() int { return ChainHopThree() }\n")
	writeFile(t, dir, "hop_d.go", "package app\nfunc ChainHopThree() int { return 7 }\n")

	commitAll(t, dir, "priority hops and single-word fts fixture")
	if err := Index(Options{Dir: dir, Home: home}, io.Discard); err != nil {
		t.Fatalf("Index: %v", err)
	}

	sc, err := prepareHookScope(dir)
	if err != nil {
		t.Fatalf("prepareHookScope: %v", err)
	}
	defer sc.close()

	g, err := sc.loadBoundedSymGraph("Update UniqueTargetSymbol", map[string]bool{"a_active.go": true}, 2)
	if err != nil {
		t.Fatalf("loadBoundedSymGraph: %v", err)
	}
	if len(g.ByPath["z_caller.go"]) == 0 {
		t.Fatalf("bounded graph starved z_caller.go; loaded paths=%v", mapKeysSlice(g.ByPath))
	}

	// Single conceptual non-symbol word matches comment via 1-word FTS seeding.
	var singleBuf bytes.Buffer
	if err := BuildContextSlice(Options{Dir: dir, Home: home, Slice: "backpressure", Hops: 1, Budget: 600}, &singleBuf); err != nil {
		t.Fatalf("BuildContextSlice 1-word: %v", err)
	}
	if !strings.Contains(singleBuf.String(), "UniqueTargetSymbol") {
		t.Errorf("1-word FTS --slice missed UniqueTargetSymbol:\n%s", singleBuf.String())
	}

	// --hops 3 routes cleanly without error and emits full 0..2 hop slice.
	var hopsBuf bytes.Buffer
	if err := BuildContextSlice(Options{Dir: dir, Home: home, Slice: "ChainHopZero", Hops: 3, Budget: 1200}, &hopsBuf); err != nil {
		t.Fatalf("BuildContextSlice hops=3: %v", err)
	}
	for _, want := range []string{"ChainHopZero", "ChainHopOne", "ChainHopTwo"} {
		if !strings.Contains(hopsBuf.String(), want) {
			t.Errorf("--hops 3 slice missing %q:\n%s", want, hopsBuf.String())
		}
	}

	// Leading >12 stopwords must not crowd out trailing symbol or path seed tokens.
	stopCandidates := []string{
		"the", "and", "for", "with", "from", "that", "this", "what", "when", "where",
		"which", "who", "why", "how", "are", "was", "were", "have", "has", "had",
		"will", "would", "could", "should", "can", "not", "but", "into", "about",
		"there", "their", "then", "than", "your", "our",
	}
	var stops []string
	for _, w := range stopCandidates {
		if ftsFallbackStopwords[w] {
			stops = append(stops, w)
			if len(stops) == maxBoundedQueryTerms+3 {
				break
			}
		}
	}
	if len(stops) <= maxBoundedQueryTerms {
		t.Fatalf("need >%d stopwords for test, got %d", maxBoundedQueryTerms, len(stops))
	}
	stopPrefix := strings.Join(stops, " ")
	gStop, err := sc.loadBoundedSymGraph(stopPrefix+" UniqueTargetSymbol", nil, 1)
	if err != nil {
		t.Fatalf("loadBoundedSymGraph stopwords symbol: %v", err)
	}
	if len(gStop.ByPath["z_target.go"]) == 0 || len(gStop.ByPath["z_caller.go"]) == 0 {
		t.Fatalf("leading stopwords crowded out target/caller; paths=%v", mapKeysSlice(gStop.ByPath))
	}
	gFileStop, err := sc.loadBoundedSymGraph(stopPrefix+" hop_d.go", nil, 0)
	if err != nil {
		t.Fatalf("loadBoundedSymGraph stopwords file: %v", err)
	}
	if len(gFileStop.ByPath["hop_d.go"]) == 0 {
		t.Fatalf("leading stopwords crowded out hop_d.go file seed; paths=%v", mapKeysSlice(gFileStop.ByPath))
	}
	gSlug, err := sc.loadBoundedSymGraph(".agents/skills/auto-distilled-uniquetargetsymbol-run", nil, 1)
	if err != nil {
		t.Fatalf("loadBoundedSymGraph compound slug: %v", err)
	}
	if len(gSlug.ByPath["z_target.go"]) == 0 || len(gSlug.ByPath["z_caller.go"]) == 0 {
		t.Fatalf("compound slug missed target/caller; paths=%v", mapKeysSlice(gSlug.ByPath))
	}
}

func mapKeysSlice[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func TestGitWarmSigSupportsReftable(t *testing.T) {
	dir := newRepo(t)
	home := t.TempDir()
	writeFile(t, dir, "service.go", hookSampleServiceSrc)
	commitAll(t, dir, "init reftable fixture")
	if err := Index(Options{Dir: dir, Home: home}, io.Discard); err != nil {
		t.Fatalf("Index: %v", err)
	}
	gitDir := filepath.Join(dir, ".git")
	if err := os.WriteFile(filepath.Join(gitDir, "HEAD"), []byte("ref: refs/heads/.invalid\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rtDir := filepath.Join(gitDir, "reftable")
	if err := os.MkdirAll(rtDir, 0o755); err != nil {
		t.Fatal(err)
	}
	listPath := filepath.Join(rtDir, "tables.list")
	if err := os.WriteFile(listPath, []byte("0x000000000001-0x000000000002-11111111.ref\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sig1, ok := computeGitWarmSignature(dir)
	if !ok || sig1 == "" {
		t.Fatalf("computeGitWarmSignature on reftable = (%q, %v), want non-empty, true", sig1, ok)
	}
	st, _, err := openLedgerStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.close()
	st.saveGitWarmSig(dir)
	if !st.matchesGitWarmSig(context.Background(), dir) {
		t.Fatal("matchesGitWarmSig = false after saving reftable warm sig")
	}
	if err := os.WriteFile(listPath, []byte("0x000000000001-0x000000000003-22222222.ref\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sig2, ok := computeGitWarmSignature(dir)
	if !ok || sig2 == sig1 {
		t.Fatalf("reftable mutation gave (%q, %v), want different sig from %q", sig2, ok, sig1)
	}
	if st.matchesGitWarmSig(context.Background(), dir) {
		t.Fatal("matchesGitWarmSig stayed true after tables.list change")
	}
	if err := os.Remove(listPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "service.go"), listPath); err != nil {
		t.Fatal(err)
	}
	if _, ok := computeGitWarmSignature(dir); ok {
		t.Fatal("symlink tables.list succeeded, want false")
	}
	if err := os.Remove(listPath); err != nil {
		t.Fatal(err)
	}
	if _, ok := computeGitWarmSignature(dir); ok {
		t.Fatal("missing tables.list succeeded, want false")
	}
}

func TestBoundedSymGraphQueryPlansUseIndexes(t *testing.T) {
	expanded := expandBoundedSymbolTerms([]string{"internal/search/reconcile.go"})
	for _, forbidden := range []string{"internal", "search", "internal/search/reconcile.go"} {
		for _, tok := range expanded {
			if tok == forbidden {
				t.Fatalf("expandBoundedSymbolTerms included %q in %v", forbidden, expanded)
			}
		}
	}
	if !sliceContainsString(expanded, "reconcile") {
		t.Fatalf("expandBoundedSymbolTerms missing basename stem reconcile in %v", expanded)
	}
	dir := newRepo(t)
	home := t.TempDir()
	writeFile(t, dir, "internal/sub/sample.go", "package sub\n\nfunc MyCustomReconcileHelper() int { return HelperLeaf() }\nfunc HelperLeaf() int { return 7 }\n")
	commitAll(t, dir, "bounded sql fixture")
	if err := Index(Options{Dir: dir, Home: home}, io.Discard); err != nil {
		t.Fatalf("Index: %v", err)
	}
	st, _, err := openLedgerStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.close()
	assertQueryPlanUses(t, st, "SELECT f.project, f.path, sy.oid FROM symbols sy CROSS JOIN files f ON f.oid = sy.oid WHERE f.project IN (?) AND sy.oid IN (?)", []any{dir, "x"}, "symbols_oid", "files_oid")
	assertQueryPlanUses(t, st, "SELECT f.path, r.oid FROM sym_refs r CROSS JOIN files f ON f.oid = r.oid WHERE f.project IN (?) AND r.oid IN (?)", []any{dir, "x"}, "sym_refs_oid", "files_oid")
	assertQueryPlanUses(t, st, "SELECT f.path, r.oid FROM sym_refs r CROSS JOIN files f ON f.oid = r.oid WHERE f.project IN (?) AND r.to_name IN (?) ORDER BY f.path, r.line LIMIT 400", []any{dir, "x"}, "sym_refs_to_name", "files_oid")
	assertQueryPlanUses(t, st, "SELECT DISTINCT f.path, sy.oid FROM symbols sy CROSS JOIN files f ON f.oid = sy.oid WHERE f.project IN (?) AND sy.name IN (?)", []any{dir, "x"}, "symbols_name", "files_oid")
	assertQueryPlanSingle(t, st, "SELECT DISTINCT name FROM symbols", "COVERING INDEX symbols_name")
	assertFTSFallbackQueryPlan(t, st, dir)
	sc := &scope{st: st, projects: []string{dir}}
	g, err := sc.loadBoundedSymGraph("customreconcile", nil, 1)
	if err != nil {
		t.Fatalf("loadBoundedSymGraph fallback: %v", err)
	}
	if len(g.ByName["MyCustomReconcileHelper"]) == 0 {
		t.Fatalf("lowercase substring fallback missed MyCustomReconcileHelper: syms=%d", len(g.Syms))
	}
}

func explainQueryPlan(t *testing.T, st *store, query string, args ...any) []string {
	t.Helper()
	rows, err := st.db.Query("EXPLAIN QUERY PLAN "+query, args...)
	if err != nil {
		t.Fatalf("EXPLAIN QUERY PLAN %s: %v", query, err)
	}
	defer rows.Close()
	var lines []string
	for rows.Next() {
		var id, parent, notused int
		var detail string
		if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
			t.Fatal(err)
		}
		lines = append(lines, detail)
	}
	return lines
}

func assertQueryPlanUses(t *testing.T, st *store, query string, args []any, wantFirst, wantSecond string) {
	t.Helper()
	lines := explainQueryPlan(t, st, query, args...)
	if len(lines) < 2 || !strings.Contains(lines[0], wantFirst) || !strings.Contains(lines[1], wantSecond) {
		t.Fatalf("query plan = %v, want outer %q then %q", lines, wantFirst, wantSecond)
	}
}

func assertQueryPlanSingle(t *testing.T, st *store, query, want string) {
	t.Helper()
	lines := explainQueryPlan(t, st, query)
	if len(lines) < 1 || !strings.Contains(lines[0], want) {
		t.Fatalf("query plan = %v, want %q in first row", lines, want)
	}
}

func assertFTSFallbackQueryPlan(t *testing.T, st *store, dir string) {
	t.Helper()
	q := `WITH m AS MATERIALIZED (
			SELECT rowid AS id, bm25(chunks_fts, 5.0, 1.0, 1.0) AS score
			FROM chunks_fts WHERE chunks_fts MATCH ?
			ORDER BY score LIMIT ?
		)
		SELECT f.path, c.line, c.heading, c.body
		FROM m
		JOIN chunks c ON c.id = m.id
		JOIN files f ON f.oid = c.oid
		WHERE f.project IN (?)
		ORDER BY m.score`
	lines := explainQueryPlan(t, st, q, `"sample"`, ftsFallbackLimit*8, dir)
	wantOrder := []string{"MATERIALIZE m", "SCAN chunks_fts", "SCAN m", "SEARCH c", "SEARCH f"}
	wi := 0
	for _, line := range lines {
		if wi < len(wantOrder) && strings.Contains(line, wantOrder[wi]) {
			wi++
		}
	}
	if wi != len(wantOrder) {
		t.Fatalf("fts fallback query plan = %#v, want ordered substrings %v (matched %d/%d)", lines, wantOrder, wi, len(wantOrder))
	}
}

func sliceContainsString(xs []string, want string) bool {
	for _, x := range xs {
		if x == want {
			return true
		}
	}
	return false
}

func TestBoundedSymGraphHop1ScopesToPrioritySymbol(t *testing.T) {
	dir := newRepo(t)
	home := t.TempDir()
	writeFile(t, dir, "target.go", "package sample\n\nfunc PriorityTargetFunc() int { return TargetCallee() }\nfunc NonPriorityHelper() { CloseAll() }\n")
	writeFile(t, dir, "callee.go", "package sample\n\nfunc TargetCallee() int { return 42 }\n")
	writeFile(t, dir, "caller.go", "package sample\n\nfunc PriorityCaller() int { return PriorityTargetFunc() }\n")
	writeFile(t, dir, "hub.go", "package sample\n\nfunc CloseAll() {}\n")
	for i := 1; i <= 5; i++ {
		writeFile(t, dir, fmt.Sprintf("noise%d.go", i), fmt.Sprintf("package sample\n\nfunc Noise%d() { CloseAll() }\n", i))
	}
	commitAll(t, dir, "priority hop1 scope fixture")
	if err := Index(Options{Dir: dir, Home: home}, io.Discard); err != nil {
		t.Fatalf("Index: %v", err)
	}
	st, _, err := openLedgerStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.close()
	sc := &scope{st: st, projects: []string{dir}}
	g, err := sc.loadBoundedSymGraph("Modify PriorityTargetFunc in target.go", nil, 1)
	if err != nil {
		t.Fatalf("loadBoundedSymGraph: %v", err)
	}
	for _, want := range []string{"target.go", "callee.go", "caller.go"} {
		if len(g.ByPath[want]) == 0 {
			t.Errorf("hop1 graph missing %s; got %v", want, mapKeysSlice(g.ByPath))
		}
	}
	for _, unwanted := range []string{"hub.go", "noise1.go", "noise2.go", "noise3.go", "noise4.go", "noise5.go"} {
		if len(g.ByPath[unwanted]) > 0 {
			t.Errorf("hop1 graph leaked unrelated CloseAll file %s; got %v", unwanted, mapKeysSlice(g.ByPath))
		}
	}
}

func TestExtractFTSFallbackWordsStripsPathDirs(t *testing.T) {
	words := extractFTSFallbackWords("Update ReconcileProjectIndex in internal/search/reconcile.go")
	for _, want := range []string{"reconcileprojectindex", "reconcile"} {
		if !sliceContainsString(words, want) {
			t.Fatalf("extractFTSFallbackWords missing %q in %v", want, words)
		}
	}
	for _, forbidden := range []string{"internal", "search"} {
		if sliceContainsString(words, forbidden) {
			t.Fatalf("extractFTSFallbackWords included path dir %q in %v", forbidden, words)
		}
	}
}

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

	// Verify zero temp copy dirs created in brainDir or state dir.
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

	// Direct telemetry check: CopyDB must never be called even when provided.
	copyCalls := 0
	_ = telemetry.ResolvePreInvocationModelInfo(context.Background(), home, telemetry.ModelsCatalogFile{}, false, telemetry.ConvInput{
		ConversationID:        convID,
		ArtifactDirectoryPath: brainDir,
		ModelName:             "auto",
	}, telemetry.ConvDeps{
		CopyDB: func(d, name, tmp string) (string, error) {
			copyCalls++
			return copyDB(d, name, tmp)
		},
		RODSN:       hookRODSN,
		ProtoFields: searchProtoFields,
	})
	if copyCalls != 0 {
		t.Fatalf("ResolvePreInvocationModelInfo invoked CopyDB %d times, want 0", copyCalls)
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
	copyCalls := 0
	deps := telemetry.ConvDeps{
		MetaDB: st.db,
		CopyDB: func(d, name, tmp string) (string, error) {
			copyCalls++
			return copyDB(d, name, tmp)
		},
		RODSN: func(p string) string {
			roCalls++
			return hookRODSN(p)
		},
		ProtoFields: searchProtoFields,
	}

	// 1. Auto Turn 1: cache miss -> reads live <convID>.db once via RODSN (0 CopyDB) and caches conv_model:<convID>.
	info1 := telemetry.ResolvePreInvocationModelInfo(context.Background(), home, telemetry.ModelsCatalogFile{}, false, telemetry.ConvInput{
		ConversationID:        convID,
		ArtifactDirectoryPath: brainDir,
		ModelName:             "auto",
	}, deps)
	if info1.ID != "custom-model-v1" || roCalls != 1 || copyCalls != 0 {
		t.Fatalf("Turn 1 auto = %+v (roCalls=%d copyCalls=%d), want custom-model-v1 roCalls=1 copyCalls=0", info1, roCalls, copyCalls)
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
