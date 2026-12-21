package search

import (
	"bytes"
	"fmt"
	"io"
	"math"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestBuildSymbolBody(t *testing.T) {
	t.Parallel()
	root := newRepo(t)
	home := t.TempDir()

	writeFile(t, root, "internal/auth/service.go", `package auth

type Store struct {
	prefix string
}

// VerifyToken validates session token signatures.
func VerifyToken(tok string) bool {
	return len(tok) > 8
}

// Save stores a normalized token key.
func (s *Store) Save(key, val string) string {
	return s.prefix + key + "=" + val
}

func token(raw string) string {
	return "lower:" + raw
}

func Token(raw string) string {
	return "upper:" + raw
}

func internalHelper() int {
	return 42
}

func LargeBody() int {
	total := 0
	total += 1
	total += 2
	total += 3
	total += 4
	total += 5
	total += 6
	total += 7
	total += 8
	total += 9
	total += 10
	total += 11
	total += 12
	total += 13
	total += 14
	return total
}
`)
	writeFile(t, root, "docs/guide.md", "# Auth Guide\n\nIntro text.\n\n## Token Rotation\n\nRotate keys weekly.\n")
	commitAll(t, root, "seed symbol body fixture")

	// 1. Single symbol fetch.
	out := mustSearch(t, Options{Dir: root, Home: home, Symbol: "internal/auth/service.go", Words: []string{"VerifyToken"}})
	for _, want := range []string{
		"# symbol: internal/auth/service.go (VerifyToken, budget: 2000 tokens)",
		"[Symbol] internal/auth/service.go:8-10 (VerifyToken)  func",
		"8: func VerifyToken(tok string) bool {",
		"9: \treturn len(tok) > 8",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("single symbol output missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "internalHelper") || strings.Contains(out, "(truncated at budget)") {
		t.Errorf("single symbol output leaked extra symbol or unexpected truncation:\n%s", out)
	}

	// 2. Batched multi-symbol fetch (D21): FILE SymA Recv.Method.
	out = mustSearch(t, Options{Dir: root, Home: home, Symbol: "internal/auth/service.go", Words: []string{"VerifyToken", "Store.Save"}})
	for _, want := range []string{
		"# symbol: internal/auth/service.go (VerifyToken, Store.Save, budget: 2000 tokens)",
		"(VerifyToken)  func",
		"(Store.Save)  method",
		"return s.prefix + key",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("batched symbol output missing %q:\n%s", want, out)
		}
	}

	// 3. Exact case-sensitive preferred over case-insensitive; fallback works when exact absent.
	outExact := mustSearch(t, Options{Dir: root, Home: home, Symbol: "internal/auth/service.go", Words: []string{"Token"}})
	if !strings.Contains(outExact, `"upper:"`) || strings.Contains(outExact, `"lower:"`) {
		t.Errorf("exact case match failed:\n%s", outExact)
	}
	outFold := mustSearch(t, Options{Dir: root, Home: home, Symbol: "internal/auth/service.go", Words: []string{"verifytoken"}})
	if !strings.Contains(outFold, "(VerifyToken)") {
		t.Errorf("case-insensitive fallback failed:\n%s", outFold)
	}

	// 4. Empty nameFilters -> exported declarations in StartLine ASC order (omitting unexported).
	outExp := mustSearch(t, Options{Dir: root, Home: home, Symbol: "internal/auth/service.go"})
	if !strings.Contains(outExp, "(exported, budget: 2000 tokens)") || !strings.Contains(outExp, "(Store)") || !strings.Contains(outExp, "(VerifyToken)") {
		t.Errorf("exported default missing expected symbols:\n%s", outExp)
	}
	if strings.Contains(outExp, "internalHelper") {
		t.Errorf("exported default should omit unexported internalHelper:\n%s", outExp)
	}
	if strings.Index(outExp, "(Store)") > strings.Index(outExp, "(VerifyToken)") {
		t.Errorf("exported default not in StartLine ASC order:\n%s", outExp)
	}

	// 5. Markdown file headings work when no symbols are marked exported.
	outMD := mustSearch(t, Options{Dir: root, Home: home, Symbol: "docs/guide.md"})
	if !strings.Contains(outMD, "Auth Guide") || !strings.Contains(outMD, "Token Rotation") {
		t.Errorf("markdown symbol body failed:\n%s", outMD)
	}

	// 6. Budget truncation fits <= budget*4 bytes and emits truncation marker cleanly.
	outTrunc := mustSearch(t, Options{Dir: root, Home: home, Symbol: "internal/auth/service.go", Words: []string{"LargeBody"}, Budget: 50})
	if len(outTrunc) > 200 {
		t.Errorf("truncated output len=%d > 200 bytes:\n%s", len(outTrunc), outTrunc)
	}
	if !strings.Contains(outTrunc, "... (truncated at budget)") {
		t.Errorf("truncated output missing marker:\n%s", outTrunc)
	}

	// 7. Must-fail cases: missing file, unmatched symbol, mutually exclusive modes.
	if _, err := runSearch(t, Options{Dir: root, Home: home, Symbol: "internal/auth/missing.go"}); err == nil || !strings.Contains(err.Error(), "no indexed symbols for") {
		t.Errorf("missing file err=%v, want 'no indexed symbols for'", err)
	}
	if _, err := runSearch(t, Options{Dir: root, Home: home, Symbol: "internal/auth/service.go", Words: []string{"NoSuchSymbol"}}); err == nil || !strings.Contains(err.Error(), "no symbol matching NoSuchSymbol") || !strings.Contains(err.Error(), "fyr ast --skeleton") {
		t.Errorf("unmatched symbol err=%v, want 'no symbol matching' + skeleton hint", err)
	}
	if _, err := runSearch(t, Options{Dir: root, Home: home, Symbol: "internal/auth/service.go", Skeleton: "internal/auth/service.go"}); err == nil || !IsUsage(err) {
		t.Errorf("symbol+skeleton err=%v, want usage error", err)
	}
	if _, err := runSearch(t, Options{Dir: root, Home: home, Symbol: "internal/auth/service.go", Slice: "VerifyToken"}); err == nil || !IsUsage(err) {
		t.Errorf("symbol+slice err=%v, want usage error", err)
	}
}

func TestPreInvocationZeroMatchSliceEmitsEmpty(t *testing.T) {
	t.Parallel()
	root := newRepo(t)
	home := t.TempDir()

	writeFile(t, root, "internal/hooks/clamp.go", `package hooks

// ClampOversizedRead clamps large file reads and emits a skeleton summary.
func ClampOversizedRead(path string, lineCount int) string {
	if lineCount > 400 {
		return "clamped skeleton for " + path
	}
	return "allow"
}
`)
	writeFile(t, root, "internal/util/file_io.go", `package util

func ReadFileBuffer(path string) string   { return path }
func WriteFileAtomic(path string) error   { _ = path; return nil }
func FormatFilePath(path string) string   { return path }
func BuildFileSkeleton(path string) error { _ = path; return nil }
`)
	commitAll(t, root, "seed hook zero-match and conceptual slice")

	// Zero-match hook slice must emit 0 bytes even when active files populate the graph (D20).
	var hookEmpty bytes.Buffer
	err := BuildContextSlice(Options{
		Dir:         root,
		Home:        home,
		Slice:       "sounds good please continue",
		Hook:        "pre-invocation",
		ActiveFiles: map[string]bool{"internal/util/file_io.go": true},
		Hops:        1,
		Budget:      600,
	}, &hookEmpty)
	if err != nil {
		t.Fatalf("BuildContextSlice hook zero-match: %v", err)
	}
	if hookEmpty.Len() != 0 {
		t.Errorf("PreInvocation zero-match slice emitted %d bytes, want 0:\n%s", hookEmpty.Len(), hookEmpty.String())
	}

	// CLI slice (Hook == "") retains fallback output when active files exist.
	var cliFallback bytes.Buffer
	err = BuildContextSlice(Options{
		Dir:         root,
		Home:        home,
		Slice:       "sounds good please continue",
		ActiveFiles: map[string]bool{"internal/util/file_io.go": true},
		Hops:        1,
		Budget:      600,
	}, &cliFallback)
	if err != nil {
		t.Fatalf("BuildContextSlice CLI fallback: %v", err)
	}
	if cliFallback.Len() == 0 {
		t.Errorf("CLI slice fallback unexpectedly empty")
	}

	// Conceptual query with generic stopword "file" hits ClampOversizedRead at Hop 0, not *File* distractors.
	var conceptBuf bytes.Buffer
	err = BuildContextSlice(Options{
		Dir:    root,
		Home:   home,
		Slice:  "clamp large file skeleton",
		Hops:   2,
		Budget: 1200,
	}, &conceptBuf)
	if err != nil {
		t.Fatalf("BuildContextSlice conceptual: %v", err)
	}
	syms := parseSliceRankedSymbols(conceptBuf.String())
	if len(syms) == 0 || syms[0] != "ClampOversizedRead" {
		t.Errorf("conceptual slice top symbol = %v, want ClampOversizedRead first:\n%s", syms, conceptBuf.String())
	}
	for _, bad := range []string{"ReadFileBuffer", "WriteFileAtomic", "FormatFilePath"} {
		if strings.Contains(conceptBuf.String(), "[Hop 0]") && slices.Contains(syms[:min(3, len(syms))], bad) {
			t.Errorf("generic stopword 'file' hijacked top-3 slice with %s:\n%s", bad, conceptBuf.String())
		}
	}

	// Hook mode with a real conceptual match still emits non-empty capsule.
	var hookMatch bytes.Buffer
	err = BuildContextSlice(Options{
		Dir:    root,
		Home:   home,
		Slice:  "clamp large file skeleton",
		Hook:   "pre-invocation",
		Hops:   1,
		Budget: 600,
	}, &hookMatch)
	if err != nil {
		t.Fatalf("BuildContextSlice hook conceptual match: %v", err)
	}
	if !strings.Contains(hookMatch.String(), "ClampOversizedRead") {
		t.Errorf("hook conceptual match missing ClampOversizedRead:\n%s", hookMatch.String())
	}
}

func TestMultiWordSingleArgSearch(t *testing.T) {
	t.Parallel()
	root := newRepo(t)
	home := t.TempDir()

	writeFile(t, root, "internal/guard/adjacent.go", "package guard\n\n// enforce grep nudge policy on broad calls\nfunc GuardAdjacent() {}\n")
	writeFile(t, root, "internal/guard/separated.go", "package guard\n\n// broad grep calls emit a helpful nudge banner\nfunc GuardSeparated() {}\n")
	writeFile(t, root, "internal/guard/reversed.go", "package guard\n\n// nudge agents away from grep scans\nfunc GuardReversed() {}\n")
	commitAll(t, root, "seed multi-word search")

	singleArg := mustSearch(t, Options{Dir: root, Home: home, Words: []string{"grep nudge"}})
	multiArg := mustSearch(t, Options{Dir: root, Home: home, Words: []string{"grep", "nudge"}})
	if !strings.Contains(singleArg, "adjacent.go") || !strings.Contains(singleArg, "separated.go") || !strings.Contains(singleArg, "reversed.go") {
		t.Errorf("single-arg multi-word search missed separated/reversed matches:\n%s", singleArg)
	}
	if strings.Count(singleArg, ".go:") != strings.Count(multiArg, ".go:") {
		t.Errorf("single-arg hits != multi-arg hits:\nsingle:\n%s\nmulti:\n%s", singleArg, multiArg)
	}

	// Inner-quoted arg preserves exact adjacent phrase.
	exactPhrase := mustSearch(t, Options{Dir: root, Home: home, Words: []string{`"grep nudge"`}})
	if !strings.Contains(exactPhrase, "adjacent.go") {
		t.Errorf("inner-quoted exact phrase missed adjacent.go:\n%s", exactPhrase)
	}
	if strings.Contains(exactPhrase, "separated.go") || strings.Contains(exactPhrase, "reversed.go") {
		t.Errorf("inner-quoted exact phrase matched non-adjacent files:\n%s", exactPhrase)
	}

	// Empty quotes and operator chars must remain safe.
	for _, w := range [][]string{{`""`}, {`"   "`}, {`"`}, {"grep   nudge"}, {"NOT OR *"}} {
		if _, err := runSearch(t, Options{Dir: root, Home: home, Words: w}); err != nil {
			t.Errorf("words %q returned error: %v", w, err)
		}
	}
}

type retrievalBenchCase struct {
	name       string
	lang       string
	query      string
	grepTerm   string
	goldSymbol string
}

func TestRetrievalQualityAndTokenBudget(t *testing.T) {
	// Not t.Parallel(): measures wall-clock WarmP95Latency without CPU contention from parallel git tests.

	// Validate metric helpers (must-pass + must-fail) per review-standards § 2.
	if hit, rr := evalHitAt5AndRR([]string{"Alpha", "Beta"}, "Alpha"); !hit || rr != 1.0 {
		t.Fatalf("rank-1 metric got hit=%v rr=%.2f, want true 1.00", hit, rr)
	}
	if hit, rr := evalHitAt5AndRR([]string{"A", "B", "Target"}, "Target"); !hit || math.Abs(rr-1.0/3.0) > 1e-6 {
		t.Fatalf("rank-3 metric got hit=%v rr=%.4f, want true 0.3333", hit, rr)
	}
	if hit, rr := evalHitAt5AndRR([]string{"A", "B", "C", "D", "E", "Target"}, "Target"); hit || rr != 0 {
		t.Fatalf("rank-6 metric must fail Hit@5: got hit=%v rr=%.2f", hit, rr)
	}
	if sav := evalTokenSavings(250, 1000); math.Abs(sav-0.75) > 1e-6 {
		t.Fatalf("evalTokenSavings(250, 1000) = %.4f, want 0.75", sav)
	}
	if sav := evalTokenSavings(1000, 1000); sav != 0 {
		t.Fatalf("evalTokenSavings(1000, 1000) = %.4f, want 0", sav)
	}
	if p95 := evalP95Duration([]time.Duration{5 * time.Millisecond, 20 * time.Millisecond, 10 * time.Millisecond}); p95 != 20*time.Millisecond {
		t.Fatalf("evalP95Duration = %v, want 20ms", p95)
	}

	root, files := seedRetrievalBenchmarkRepo(t)
	home := t.TempDir()

	// Cold index + warm scope + warm-up query so WarmP95Latency measures warm queries.
	if err := Index(Options{Dir: root, Home: home}, io.Discard); err != nil {
		t.Fatalf("Index: %v", err)
	}
	sc, err := prepare(Options{Dir: root, Home: home}, io.Discard)
	if err != nil {
		t.Fatalf("prepare: %v", err)
	}
	defer sc.close()
	var warmBuf bytes.Buffer
	if err := sc.buildContextSlice(Options{Dir: root, Home: home, Slice: "ReconcilePaymentLedger", Hops: 2, Budget: 600}, &warmBuf); err != nil {
		t.Fatalf("warm-up slice: %v", err)
	}

	cases := []retrievalBenchCase{
		// 4 Go queries (2 exact + 2 conceptual with stopwords/body semantics)
		{name: "go-exact-ledger", lang: "go", query: "ReconcilePaymentLedger", grepTerm: "ReconcilePaymentLedger", goldSymbol: "ReconcilePaymentLedger"},
		{name: "go-concept-clamp", lang: "go", query: "clamp large file skeleton", grepTerm: "skeleton", goldSymbol: "ClampOversizedRead"},
		{name: "go-concept-backoff", lang: "go", query: "exponential backoff jitter deadletter", grepTerm: "jitter", goldSymbol: "ScheduleRetryAttempt"},
		{name: "go-exact-method", lang: "go", query: "TokenBucket.AllowRequest", grepTerm: "AllowRequest", goldSymbol: "TokenBucket.AllowRequest"},
		// 4 TypeScript queries (2 exact method/arrow + 2 conceptual)
		{name: "ts-exact-method", lang: "ts", query: "AuthSessionManager.rotateRefreshToken", grepTerm: "rotateRefreshToken", goldSymbol: "AuthSessionManager.rotateRefreshToken"},
		{name: "ts-exact-arrow", lang: "ts", query: "parseWebhookSignature", grepTerm: "parseWebhookSignature", goldSymbol: "parseWebhookSignature"},
		{name: "ts-concept-debounce", lang: "ts", query: "debounce search input throttle", grepTerm: "debounce", goldSymbol: "createSearchDebouncer"},
		{name: "ts-concept-currency", lang: "ts", query: "currency minor units rounding invoice", grepTerm: "rounding", goldSymbol: "computeInvoiceSubtotal"},
		// 4 Python queries (2 exact func/method + 2 conceptual)
		{name: "py-exact-func", lang: "py", query: "flush_parquet_partition", grepTerm: "flush_parquet_partition", goldSymbol: "flush_parquet_partition"},
		{name: "py-exact-method", lang: "py", query: "RateLimiter.acquire_permit", grepTerm: "acquire_permit", goldSymbol: "RateLimiter.acquire_permit"},
		{name: "py-concept-redact", lang: "py", query: "redact secret credential line", grepTerm: "credential", goldSymbol: "scrub_sensitive_payload"},
		{name: "py-concept-anomaly", lang: "py", query: "sliding window anomaly zscore", grepTerm: "zscore", goldSymbol: "detect_metric_spike"},
	}

	var hitsAt5 int
	var sumRR float64
	var totalASTBytes, totalGrepBytes int
	durations := make([]time.Duration, 0, len(cases))

	for _, tc := range cases {
		var buf bytes.Buffer
		start := time.Now()
		err := sc.buildContextSlice(Options{
			Dir:    root,
			Home:   home,
			Slice:  tc.query,
			Hops:   2,
			Budget: 500,
		}, &buf)
		elapsed := time.Since(start)
		if err != nil {
			t.Fatalf("%s: BuildContextSlice: %v", tc.name, err)
		}
		durations = append(durations, elapsed)

		out := buf.String()
		ranked := parseSliceRankedSymbols(out)
		hit, rr := evalHitAt5AndRR(ranked, tc.goldSymbol)
		if hit {
			hitsAt5++
		}
		sumRR += rr

		grepOut := simulateGrepPlusFullFileReads(root, files, tc.grepTerm)
		totalASTBytes += len(out)
		totalGrepBytes += len(grepOut)
		t.Logf("%-20s [%s] hit@5=%-5v rr=%.2f ast=%4dB grep=%5dB latency=%v top3=%v",
			tc.name, tc.lang, hit, rr, len(out), len(grepOut), elapsed.Round(time.Microsecond), ranked[:min(3, len(ranked))])
	}

	hitRate := float64(hitsAt5) / float64(len(cases))
	mrr := sumRR / float64(len(cases))
	savings := evalTokenSavings(totalASTBytes/4, totalGrepBytes/4)
	p95 := evalP95Duration(durations)
	t.Logf("BENCH SUMMARY (12 queries): Hit@5=%.3f (>=0.85) MRR=%.3f (>=0.70) TokenSavings=%.3f (>=0.60) WarmP95=%v (<%v)",
		hitRate, mrr, savings, p95.Round(time.Microsecond), retrievalBenchWarmP95Budget)

	if hitRate < 0.85 {
		t.Errorf("Hit@5 = %.3f, want >= 0.85", hitRate)
	}
	if mrr < 0.70 {
		t.Errorf("MRR = %.3f, want >= 0.70", mrr)
	}
	if savings < 0.60 {
		t.Errorf("TokenSavings = %.3f (ast=%dB vs grep=%dB), want >= 0.60", savings, totalASTBytes, totalGrepBytes)
	}
	if p95 >= retrievalBenchWarmP95Budget {
		t.Errorf("WarmP95Latency = %v, want < %v", p95, retrievalBenchWarmP95Budget)
	}
}

func parseSliceRankedSymbols(out string) []string {
	var syms []string
	seen := map[string]bool{}
	for _, line := range strings.Split(out, "\n") {
		if !strings.HasPrefix(line, "[Hop ") {
			continue
		}
		l := strings.IndexByte(line, '(')
		r := strings.IndexByte(line, ')')
		if l < 0 || r <= l+1 {
			continue
		}
		sym := strings.TrimSpace(line[l+1 : r])
		if cut, _, ok := strings.Cut(sym, " snippet "); ok {
			sym = cut
		}
		if sym != "" && !seen[sym] {
			seen[sym] = true
			syms = append(syms, sym)
		}
	}
	return syms
}

func evalHitAt5AndRR(ranked []string, gold string) (bool, float64) {
	limit := min(5, len(ranked))
	for i := 0; i < limit; i++ {
		if ranked[i] == gold || strings.HasSuffix(ranked[i], "."+gold) {
			return true, 1.0 / float64(i+1)
		}
	}
	return false, 0
}

func evalTokenSavings(astTokens, grepTokens int) float64 {
	if grepTokens <= 0 {
		return 0
	}
	return 1.0 - float64(astTokens)/float64(grepTokens)
}

func evalP95Duration(xs []time.Duration) time.Duration {
	if len(xs) == 0 {
		return 0
	}
	cp := slices.Clone(xs)
	slices.Sort(cp)
	idx := int(math.Ceil(0.95*float64(len(cp)))) - 1
	idx = max(0, min(idx, len(cp)-1))
	return cp[idx]
}

func seedRetrievalBenchmarkRepo(t *testing.T) (string, map[string]string) {
	t.Helper()
	root := newRepo(t)
	files := map[string]string{}

	padGo := func(prefix string, n int) string {
		var b strings.Builder
		for i := 1; i <= n; i++ {
			fmt.Fprintf(&b, "func %sAux%02d(v string, n int) string {\n\tif len(v) > n && n > 0 {\n\t\treturn v[:n]\n\t}\n\treturn v\n}\n\n", prefix, i)
		}
		return b.String()
	}
	padTS := func(prefix string, n int) string {
		var b strings.Builder
		for i := 1; i <= n; i++ {
			fmt.Fprintf(&b, "export function %sAux%02d(v: string, n: number): string {\n  return `${v}:${n}`;\n}\n\n", prefix, i)
		}
		return b.String()
	}
	padPy := func(prefix string, n int) string {
		var b strings.Builder
		for i := 1; i <= n; i++ {
			fmt.Fprintf(&b, "def %s_aux_%02d(val: str, limit: int) -> str:\n    return val[:limit] if limit > 0 else val\n\n", prefix, i)
		}
		return b.String()
	}

	// Go files (4 target modules + distractor file helpers)
	files["internal/ledger/reconcile.go"] = "package ledger\n\n" + padGo("Ledger", 18) + `
func ReconcilePaymentLedger(accountID string, delta int64) error {
	return applyAccountDelta(accountID, delta)
}
func applyAccountDelta(accountID string, delta int64) error { _ = accountID; _ = delta; return nil }
`
	files["internal/hooks/clamp.go"] = "package hooks\n\n" + padGo("Clamp", 18) + `
// ClampOversizedRead clamps large file reads and builds an outline skeleton.
func ClampOversizedRead(path string, totalLines int) string {
	if totalLines > 400 {
		return "clamp large file skeleton: " + path
	}
	return "allow"
}
`
	files["internal/retry/scheduler.go"] = "package retry\n\n" + padGo("Retry", 18) + `
// ScheduleRetryAttempt applies exponential backoff with jitter before deadletter routing.
func ScheduleRetryAttempt(jobID string, attempt int) int {
	delay := (1 << attempt) + len(jobID)
	if attempt > 5 {
		return -1 // route to deadletter queue
	}
	return delay
}
`
	files["internal/ratelimit/bucket.go"] = "package ratelimit\n\n" + padGo("Bucket", 18) + `
type TokenBucket struct{ remaining int }

func (b *TokenBucket) AllowRequest(cost int) bool {
	if b.remaining < cost {
		return false
	}
	b.remaining -= cost
	return true
}
`
	files["internal/util/file_distractors.go"] = "package util\n\n" + padGo("FileUtil", 14) + `
func ReadFileBuffer(p string) string { return p }
func WriteFileAtomic(p string) error { _ = p; return nil }
func FormatFileLine(p string) string { return p }
func BuildFileSkeleton(p string) string { return p }
`

	// TypeScript files (4 modules: class methods, arrow-const, conceptual)
	files["web/src/auth_session.ts"] = padTS("authSession", 18) + `
export class AuthSessionManager {
  rotateRefreshToken(sessionId: string, ttlSec: number): string {
    return sessionId + ":" + String(ttlSec);
  }
  revokeSession(sessionId: string): boolean {
    return sessionId.length > 0;
  }
}
`
	files["web/src/webhooks.ts"] = padTS("webhook", 18) + `
export const parseWebhookSignature = (header: string, signingKey: string): boolean => {
  return header.startsWith("v1=") && signingKey.length > 0;
};
`
	files["web/src/search_box.ts"] = padTS("searchBox", 18) + `
// Creates a debounce throttle controller for live search input queries.
export function createSearchDebouncer(delayMs: number): number {
  const debounceWindow = delayMs > 0 ? delayMs : 150;
  return debounceWindow;
}
`
	files["web/src/invoice.ts"] = padTS("invoice", 18) + `
// Calculates currency minor units with half-up rounding for invoice subtotals.
export function computeInvoiceSubtotal(minorUnits: number, taxBps: number): number {
  const roundingDelta = Math.round((minorUnits * taxBps) / 10000);
  return minorUnits + roundingDelta;
}
`

	// Python files (4 modules: func, class method, conceptual with stopwords)
	files["pipeline/sink.py"] = padPy("sink_stage", 18) + `
def flush_parquet_partition(series_id: str, rows: int) -> str:
    return f"{series_id}:{rows}"
`
	files["pipeline/limiter.py"] = padPy("limiter_stage", 18) + `
class RateLimiter:
    def acquire_permit(self, tenant: str, tokens: int) -> bool:
        return len(tenant) > 0 and tokens > 0
`
	files["pipeline/privacy.py"] = padPy("privacy_stage", 18) + `
def scrub_sensitive_payload(raw_line: str) -> str:
    """Redact secret credential tokens from an input log line."""
    if "credential" in raw_line or "secret" in raw_line:
        return "[REDACTED]"
    return raw_line
`
	files["pipeline/anomaly.py"] = padPy("anomaly_stage", 18) + `
def detect_metric_spike(samples: list, threshold: float) -> bool:
    """Compute sliding window anomaly zscore over numeric samples."""
    if len(samples) < 2:
        return False
    return float(samples[-1]) > threshold
`

	writeFile(t, root, "go.mod", "module example.com/bench\n\ngo 1.24\n")
	for rel, content := range files {
		writeFile(t, root, rel, content)
	}
	commitAll(t, root, "seed 12-query retrieval benchmark repo")
	return root, files
}
