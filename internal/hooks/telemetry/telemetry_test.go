package telemetry

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/readledger"
	"github.com/kesokaj/fyr/internal/redact"
	"github.com/kesokaj/fyr/internal/vet"
)

func TestPrintableAndOneLineErr(t *testing.T) {
	t.Parallel()
	in := "ok\x00\x1b[31m\x7f\u202e\u2028text"
	got := Printable(in)
	if strings.ContainsAny(got, "\x00\x1b\x7f\u202e\u2028") {
		t.Fatalf("Printable left unsafe control/format runes: %q", got)
	}
	if !strings.HasPrefix(got, "ok") || !strings.HasSuffix(got, "text") {
		t.Fatalf("Printable mangled safe text: %q", got)
	}
	if OneLineErr(nil) != "unknown error" {
		t.Fatalf("OneLineErr(nil) = %q", OneLineErr(nil))
	}
	longErr := errors.New("line1\n\t" + strings.Repeat("x", 150))
	one := OneLineErr(longErr)
	if strings.Contains(one, "\n") || !strings.HasSuffix(one, "...") || len(one) > 123 {
		t.Fatalf("OneLineErr long = %q (len=%d)", one, len(one))
	}
}

func TestLedgerNoticesAndSessionStartRender(t *testing.T) {
	t.Parallel()
	unch := FormatUnchangedLedgerNotice("internal/a.go", 1, 50, "abcdef123456", 2, "1-10 func A()")
	if !strings.Contains(unch, "[UNCHANGED]") || !strings.Contains(unch, "internal/a.go") {
		t.Fatalf("unexpected unchanged notice: %s", unch)
	}
	clamped := FormatClampedLedgerNotice("internal/b.go", 600, "123456abcdef", "1-20 func B()")
	if !strings.Contains(clamped, "[CLAMPED]") || !strings.Contains(clamped, "600") {
		t.Fatalf("unexpected clamped notice: %s", clamped)
	}
	mod := FormatModifiedLedgerNotice("internal/c.go", "aaaa", "bbbb", "")
	if !strings.Contains(mod, "[MODIFIED]") {
		t.Fatalf("unexpected modified notice: %s", mod)
	}

	capStr := RenderSessionStartCapsule(&SessionStartCapsule{
		Surface: "SESSION_START",
		Date:    "2026-11-28",
		Plan:    "PLAN-1: Demo",
		Status:  SessionGitSummary{Branch: "work/demo", DirtyGoCount: 2, DirtySample: []string{"a.go", "b.go"}},
	})
	if !strings.Contains(capStr, "work/demo") || !strings.Contains(capStr, "2 dirty Go") {
		t.Fatalf("unexpected session-start capsule: %s", capStr)
	}

	if hexVal, ok := ParseFenceHexToken("=====0123456789abcdef01====="); !ok || hexVal != "0123456789abcdef01" {
		t.Fatalf("ParseFenceHexToken valid failed: (%q, %v)", hexVal, ok)
	}
	if _, ok := ParseFenceHexToken("=====nothex"); ok {
		t.Fatal("ParseFenceHexToken should reject non-hex token")
	}
}

func TestBannerDirectiveAndModelResolution(t *testing.T) {
	t.Parallel()
	if d := PreInvocationDirective(vet.Result{Gate: vet.GatePassThrough}); d != "PASS_THROUGH" {
		t.Fatalf("directive = %q, want PASS_THROUGH", d)
	}
	if d := PreInvocationDirective(vet.Result{Gate: vet.GateVetFirst}); d != "ENRICH_AND_PROCEED" {
		t.Fatalf("retired GateVetFirst directive = %q, want ENRICH_AND_PROCEED", d)
	}
	twoSubRes := vet.Result{
		Gate:     vet.GateEnrichAndProceed,
		Intent:   vet.IntentFeature,
		Subtasks: []vet.SubtaskSlice{{ID: "S1"}, {ID: "S2"}},
	}
	if d := PreInvocationDirective(twoSubRes); d != "ENRICH_AND_PROCEED" {
		t.Fatalf("2-subtask directive = %q, want ENRICH_AND_PROCEED", d)
	}
	coordRes := vet.Result{
		Gate:     vet.GateEnrichAndProceed,
		Intent:   vet.IntentFeature,
		Subtasks: []vet.SubtaskSlice{{ID: "S1"}, {ID: "S2"}, {ID: "S3"}},
	}
	if d := PreInvocationDirective(coordRes); d != "COORDINATE_SUBTASKS" {
		t.Fatalf("3-subtask directive = %q, want COORDINATE_SUBTASKS", d)
	}

	res := vet.Result{
		Gate:         vet.GateEnrichAndProceed,
		Intent:       vet.IntentTask,
		Score:        85,
		SessionModel: "claude-sonnet-4-6-high",
	}
	sysMsg, banner := BuildTurnEnvelopeWithMeta(&res, vet.SliceResult{}, vet.TurnBrainContext{}, TurnBannerMeta{SessionModelResolved: true})
	if sysMsg == "" || sysMsg != banner || res.FenceBoundary == "" {
		t.Fatalf("BuildTurnEnvelopeWithMeta produced incomplete envelope: fence=%q len=%d", res.FenceBoundary, len(sysMsg))
	}
	degraded := FormatStoreDegradedBanner(errors.New("db locked\nretry"))
	if !strings.Contains(degraded, "db locked retry") {
		t.Fatalf("unexpected degraded banner: %s", degraded)
	}

	if CleanRawModelID("auto") != "" {
		t.Fatal("auto must clean to empty")
	}
	id, _, think := ResolveModelDetails("", "claude-sonnet-4-6-high")
	if id != "claude-sonnet-4-6-high" || think != "HIGH" {
		t.Fatalf("ResolveModelDetails = (%q, %q), want high thinking", id, think)
	}
}

func TestProcessArtifactPathAtomicWriteAndProtoExtract(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	brainConv := filepath.Join(home, ".gemini", "antigravity-cli", "brain", "conv-123")
	got := ResolveProcessArtifactPathForHome(home, ConvInput{ArtifactDirectoryPath: brainConv})
	want := filepath.Join(brainConv, "fyr-process.md")
	if got != want {
		t.Fatalf("ResolveProcessArtifactPathForHome = %q, want %q", got, want)
	}
	if outside := ResolveProcessArtifactPathForHome(home, ConvInput{ArtifactDirectoryPath: t.TempDir()}); outside != "" {
		t.Fatalf("outside brain dir must be rejected, got %q", outside)
	}
	if err := WriteProcessArtifactAtomic(want, []byte("# Process\n")); err != nil {
		t.Fatalf("WriteProcessArtifactAtomic: %v", err)
	}
	if data, err := os.ReadFile(want); err != nil || string(data) != "# Process\n" {
		t.Fatalf("read written artifact: %q, %v", string(data), err)
	}

	linkPath := filepath.Join(brainConv, "link-process.md")
	if err := os.Symlink(want, linkPath); err == nil {
		if err := WriteProcessArtifactAtomic(linkPath, []byte("x")); err == nil {
			t.Fatal("WriteProcessArtifactAtomic must refuse symlink target")
		}
	}

	seen := map[string]bool{}
	markOnce := func(_, _ int, key string) bool {
		if seen[key] {
			return false
		}
		seen[key] = true
		return true
	}
	est := 900_000
	state := readledger.SessionState{GenerationID: 1, TurnCount: 3, EstTokens: est}
	full1, _ := DedupContextKneeWarning(home, "conv-1", "gemini-2.5-pro", state, func(_ string, g, tn int, k string) bool {
		return markOnce(g, tn, k)
	})
	full2, _ := DedupContextKneeWarning(home, "conv-1", "gemini-2.5-pro", state, func(_ string, g, tn int, k string) bool {
		return markOnce(g, tn, k)
	})
	if !strings.Contains(full1, "[CONTEXT_KNEE_WARNING]") || full2 != "" {
		t.Fatalf("DedupContextKneeWarning dedup failed: first=%q second=%q", full1, full2)
	}

	fakeProto := func(_ []byte) []ProtoField {
		return []ProtoField{
			{Path: []int{1, 19}, Wire: 2, Bytes: []byte("auto")},
			{Path: []int{3, 28}, Wire: 2, Bytes: []byte("claude-opus-4-6")},
			{Path: []int{1, 21}, Wire: 2, Bytes: []byte("Claude Opus 4.6")},
		}
	}
	mid, disp := ExtractGenMetadataModelInfo([]byte{1}, fakeProto)
	if mid != "claude-opus-4-6" || disp != "Claude Opus 4.6" {
		t.Fatalf("ExtractGenMetadataModelInfo = (%q, %q)", mid, disp)
	}
	if mid2, disp2 := ExtractGenMetadataModelInfo([]byte{1}, nil); mid2 != "" || disp2 != "" {
		t.Fatalf("nil parser should return empty, got (%q, %q)", mid2, disp2)
	}
}

func TestContextKneeCueSentinelAndDedup(t *testing.T) {
	t.Parallel()
	if len(ContextKneeHandoffCue) > 125 {
		t.Fatalf("ContextKneeHandoffCue len = %d, want <= 125", len(ContextKneeHandoffCue))
	}
	for _, want := range []string{"fyr checkpoint save", "/compact", "/fyr-handoff", "fresh conversation"} {
		if !strings.Contains(ContextKneeHandoffCue, want) {
			t.Fatalf("ContextKneeHandoffCue = %q, missing %q", ContextKneeHandoffCue, want)
		}
	}

	var dst string
	setBannerKneeWarning(&dst, "")
	if dst != "" {
		t.Fatalf("empty warn set dst = %q, want empty", dst)
	}
	setBannerKneeWarning(&dst, "250k tokens (>= 300K knee) — run /compact <focus>")
	if strings.Contains(dst, "/fyr-handoff") || strings.Count(dst, "/compact") != 1 {
		t.Fatalf("setBannerKneeWarning duplicated cue on /compact warning: %q", dst)
	}
	setBannerKneeWarning(&dst, "305k tokens (>= 300K knee) — run /fyr-handoff")
	if strings.Count(dst, "/fyr-handoff") != 1 {
		t.Fatalf("setBannerKneeWarning duplicated cue on /fyr-handoff warning: %q", dst)
	}
	setBannerKneeWarning(&dst, "305k tokens (>= 300K 60% model knee)")
	if !strings.Contains(dst, ContextKneeHandoffCue) || len(dst) > 220 {
		t.Fatalf("setBannerKneeWarning uncued warning = %q (len=%d)", dst, len(dst))
	}

	if got := ContextKneeSentinelKey(305_000, 300_000); got != "__knee_warn__:300000:0" {
		t.Fatalf("ContextKneeSentinelKey(305k, 300k) = %q", got)
	}
	if got := ContextKneeSentinelKey(450_000, 300_000); got != "__knee_warn__:300000:1" {
		t.Fatalf("ContextKneeSentinelKey(450k, 300k) = %q", got)
	}
	if got := ContextKneeSentinelKey(280_000, 180_000); got != "__knee_warn__:180000:1" {
		t.Fatalf("ContextKneeSentinelKey(280k, 180k) = %q", got)
	}

	home := t.TempDir()
	lowEst := 250_000
	belowFull, belowShort := DedupContextKneeWarning(home, "conv-k", "gemini-4-neon-high", readledger.SessionState{EstTokens: lowEst}, nil)
	if belowFull != "" || belowShort != "" {
		t.Fatalf("below knee emitted (%q, %q)", belowFull, belowShort)
	}
	seen := map[string]bool{}
	mark := func(_ string, _, _ int, key string) bool {
		if seen[key] {
			return false
		}
		seen[key] = true
		return true
	}
	est := 305_000
	state := readledger.SessionState{GenerationID: 0, TurnCount: 2, EstTokens: est}
	full1, short1 := DedupContextKneeWarning(home, "conv-k", "gemini-4-neon-high", state, mark)
	if !strings.Contains(full1, "[CONTEXT_KNEE_WARNING]") ||
		!strings.Contains(full1, "fyr checkpoint save") ||
		!strings.Contains(full1, "/compact") ||
		!strings.Contains(full1, "/fyr-handoff") ||
		!strings.Contains(full1, "fresh conversation") ||
		strings.Contains(full1, "(or /compact)") {
		t.Fatalf("DedupContextKneeWarning full = %q", full1)
	}
	if !strings.Contains(short1, ContextKneeHandoffCue) {
		t.Fatalf("DedupContextKneeWarning short = %q", short1)
	}
	if !seen["__knee_warn__:300000:0"] {
		t.Fatalf("expected __knee_warn__:300000:0 sentinel key, got %+v", seen)
	}
	if full2, short2 := DedupContextKneeWarning(home, "conv-k", "gemini-4-neon-high", state, mark); full2 != "" || short2 != "" {
		t.Fatalf("duplicate DedupContextKneeWarning emitted (%q, %q)", full2, short2)
	}
}

func TestDedupContextKneeWarningWithAutoContinue(t *testing.T) {
	t.Parallel()
	if len(ContextKneeAutoContinueCue) > 125 {
		t.Fatalf("ContextKneeAutoContinueCue len = %d, want <= 125", len(ContextKneeAutoContinueCue))
	}
	if ContextKneeCue(false) != ContextKneeHandoffCue {
		t.Fatalf("ContextKneeCue(false) = %q, want %q", ContextKneeCue(false), ContextKneeHandoffCue)
	}
	if ContextKneeCue(true) != ContextKneeAutoContinueCue {
		t.Fatalf("ContextKneeCue(true) = %q, want %q", ContextKneeCue(true), ContextKneeAutoContinueCue)
	}
	for _, want := range []string{"/fyr-handoff", "auto-spawn enabled", "fresh conversation", "fyr checkpoint save", "/compact"} {
		if !strings.Contains(ContextKneeAutoContinueCue, want) {
			t.Fatalf("ContextKneeAutoContinueCue = %q, missing %q", ContextKneeAutoContinueCue, want)
		}
	}

	home := t.TempDir()
	est := 305_000
	state := readledger.SessionState{GenerationID: 0, TurnCount: 2, EstTokens: est}

	fullCompat, shortCompat := DedupContextKneeWarning(home, "conv-compat", "gemini-4-neon-high", state, nil)
	fullOff, shortOff := DedupContextKneeWarningWithAutoContinue(home, "conv-off", "gemini-4-neon-high", state, nil, false)
	if fullOff != fullCompat || shortOff != shortCompat {
		t.Fatalf("autoContinue=false diverged from DedupContextKneeWarning:\n  off=(%q, %q)\n  compat=(%q, %q)", fullOff, shortOff, fullCompat, shortCompat)
	}
	if strings.Contains(fullOff, "auto-spawn enabled") || strings.Contains(shortOff, "auto-spawn enabled") {
		t.Fatalf("disabled cue must not mention auto-spawn enabled: full=%q short=%q", fullOff, shortOff)
	}
	if len(shortOff) > 220 {
		t.Fatalf("disabled short warning len = %d, want <= 220: %q", len(shortOff), shortOff)
	}

	seen := map[string]bool{}
	mark := func(_ string, _, _ int, key string) bool {
		if seen[key] {
			return false
		}
		seen[key] = true
		return true
	}
	fullOn, shortOn := DedupContextKneeWarningWithAutoContinue(home, "conv-on", "gemini-4-neon-high", state, mark, true)
	for _, want := range []string{"[CONTEXT_KNEE_WARNING]", "/fyr-handoff", "auto-spawn enabled", "fresh conversation", "fyr checkpoint save", "/compact"} {
		if !strings.Contains(fullOn, want) {
			t.Fatalf("enabled full warning missing %q: %q", want, fullOn)
		}
	}
	if !strings.Contains(shortOn, ContextKneeAutoContinueCue) {
		t.Fatalf("enabled short warning missing auto-continue cue: %q", shortOn)
	}
	if len(shortOn) > 220 {
		t.Fatalf("enabled short warning len = %d, want <= 220: %q", len(shortOn), shortOn)
	}
	if f2, s2 := DedupContextKneeWarningWithAutoContinue(home, "conv-on", "gemini-4-neon-high", state, mark, true); f2 != "" || s2 != "" {
		t.Fatalf("duplicate DedupContextKneeWarningWithAutoContinue emitted (%q, %q)", f2, s2)
	}

	for _, tc := range []struct {
		name         string
		short        string
		wantAutoHint bool
	}{
		{"disabled", shortOff, false},
		{"enabled", shortOn, true},
	} {
		b := BuildPreInvocationBannerBaseWithMeta(vet.Result{Gate: vet.GateEnrichAndProceed, Intent: vet.IntentTask}, TurnBannerMeta{
			ContextKneeWarning:   tc.short,
			SessionModelResolved: true,
		})
		if len(b.TokenKneeWarning) > 220 {
			t.Fatalf("%s TokenKneeWarning len = %d, want <= 220: %q", tc.name, len(b.TokenKneeWarning), b.TokenKneeWarning)
		}
		if b.TokenKneeWarning != tc.short {
			t.Fatalf("%s TokenKneeWarning was truncated or altered:\n  got:  %q\n  want: %q", tc.name, b.TokenKneeWarning, tc.short)
		}
		if gotAuto := strings.Contains(b.TokenKneeWarning, "auto-spawn enabled"); gotAuto != tc.wantAutoHint {
			t.Fatalf("%s TokenKneeWarning auto-spawn enabled = %v, want %v: %q", tc.name, gotAuto, tc.wantAutoHint, b.TokenKneeWarning)
		}
	}
}

func TestTelemetryFilesNoAddedSecretPatterns(t *testing.T) {
	t.Parallel()
	for _, rel := range []string{"telemetry_json.go", "process_artifact.go", "telemetry_test.go"} {
		data, err := os.ReadFile(rel)
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		for i, line := range strings.Split(string(data), "\n") {
			if redact.Redact(line) != line {
				t.Errorf("%s:%d matched secret pattern", rel, i+1)
			}
		}
	}
}

func TestSessionStartRenderGC(t *testing.T) {
	t.Parallel()
	withGC := RenderSessionStartCapsule(&SessionStartCapsule{
		Surface: "SESSION_START",
		Date:    "2026-12-15",
		GC:      "3 expired entries cleaned",
		Status:  SessionGitSummary{Branch: "main"},
	})
	if !strings.Contains(withGC, "GC:        3 expired entries cleaned\n") {
		t.Fatalf("RenderSessionStartCapsule missing aligned GC line:\n%s", withGC)
	}
	emptyGC := RenderSessionStartCapsule(&SessionStartCapsule{
		Surface: "SESSION_START",
		Date:    "2026-12-15",
		GC:      "  \t ",
		Status:  SessionGitSummary{Branch: "main"},
	})
	if strings.Contains(emptyGC, "GC:") {
		t.Fatalf("RenderSessionStartCapsule rendered blank GC line:\n%s", emptyGC)
	}
	rawWith, err := json.Marshal(SessionStartCapsule{Surface: "SESSION_START", Date: "2026-12-15", GC: "ok"})
	if err != nil || !strings.Contains(string(rawWith), `"gc":"ok"`) {
		t.Fatalf("json.Marshal with GC = (%s, %v)", rawWith, err)
	}
	rawEmpty, err := json.Marshal(SessionStartCapsule{Surface: "SESSION_START", Date: "2026-12-15"})
	if err != nil || strings.Contains(string(rawEmpty), `"gc"`) {
		t.Fatalf("json.Marshal empty GC should omit gc: (%s, %v)", rawEmpty, err)
	}
}

func TestConvModelCacheRejectsFutureClockSkew(t *testing.T) {
	t.Parallel()
	futureTS := strconv.FormatInt(time.Now().Add(10*time.Minute).Unix(), 10)
	staleTS := strconv.FormatInt(time.Now().Add(-modelDisplayCacheTTL-time.Minute).Unix(), 10)
	freshTS := strconv.FormatInt(time.Now().Add(-time.Minute).Unix(), 10)

	t.Run("conv_model", func(t *testing.T) {
		t.Parallel()
		if id, disp, ok := parseCachedConvModelValue(futureTS + "\tgemini-4-neon-high\tGemini Neon"); ok || id != "" || disp != "" {
			t.Fatalf("future clock skew cache accepted: (%q, %q, %v), want miss", id, disp, ok)
		}
		if _, _, ok := parseCachedConvModelValue(staleTS + "\tgemini-4-neon-high\tGemini Neon"); ok {
			t.Fatal("expired cache entry accepted, want miss")
		}
		if id, disp, ok := parseCachedConvModelValue(freshTS + "\tgemini-4-neon-high\tGemini Neon"); !ok || id != "gemini-4-neon-high" || disp != "Gemini Neon" {
			t.Fatalf("fresh cache entry = (%q, %q, %v), want hit", id, disp, ok)
		}
	})

	t.Run("model_display", func(t *testing.T) {
		t.Parallel()
		if disp, fresh := parseCachedModelDisplayValue(futureTS + "\tGemini Neon"); fresh || disp != "Gemini Neon" {
			t.Fatalf("future clock skew display = (%q, %v), want (Gemini Neon, false)", disp, fresh)
		}
		if disp, fresh := parseCachedModelDisplayValue(staleTS + "\tGemini Neon"); fresh || disp != "Gemini Neon" {
			t.Fatalf("expired display = (%q, %v), want (Gemini Neon, false)", disp, fresh)
		}
		if disp, fresh := parseCachedModelDisplayValue(freshTS + "\tGemini Neon"); !fresh || disp != "Gemini Neon" {
			t.Fatalf("fresh display = (%q, %v), want (Gemini Neon, true)", disp, fresh)
		}
	})
}
