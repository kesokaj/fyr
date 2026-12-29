package hooks

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/hooks/telemetry"
	"github.com/kesokaj/fyr/internal/readledger"
	"github.com/kesokaj/fyr/internal/vet"
)

func TestClampBrainStepOutputAndWideDocRange(t *testing.T) {
	t.Parallel()
	repo := makePhase1GitRepo(t)
	st, dbPath := openPhase1TestStore(t, repo)
	home := t.TempDir()
	ctx := context.Background()

	d := Deps{
		Now:       func() time.Time { return time.Unix(1700000200, 0) },
		ProjectDB: func(r string) string { return filepath.Join(r, ".agents", "scratch", "search.db") },
		ResolveSessionLedgerDir: func(sessionDir, _ string) string {
			return sessionDir
		},
		OpenSessionLedgerStore: func(_, _ string) (*Store, string, error) {
			return &Store{SQLDB: st.SQLDB, Path: dbPath, CloseFn: func() error { return nil }}, repo, nil
		},
		CheckAndRecordResolvedRead: func(s *Store, root, convID, resolved string, start, end, turn int) (readledger.ReadDecision, error) {
			return readledger.CheckAndRecordResolvedRead(s, readledger.Hooks{
				Now: func() time.Time { return time.Unix(1700000200, 0) },
			}, root, convID, resolved, start, end, turn)
		},
	}

	callRead := func(convID string, args map[string]any) HookDecisionOutput {
		t.Helper()
		var buf bytes.Buffer
		in := HookInput{
			ConversationID: convID,
			WorkspacePaths: []string{repo},
			ToolCall:       HookToolCall{Name: "read_file", Args: args},
		}
		if err := handlePreToolReadCtx(ctx, d, home, repo, st, repo, in, &buf); err != nil {
			t.Fatalf("handlePreToolReadCtx(%+v): %v", args, err)
		}
		var dec HookDecisionOutput
		if err := json.Unmarshal(buf.Bytes(), &dec); err != nil {
			t.Fatalf("unmarshal %q: %v", buf.String(), err)
		}
		return dec
	}

	// Build a >=32 KiB, >=600-line step output.txt with a runtime-constructed synthetic credential.
	synthPrefix := strings.Join([]string{"gh", "p_"}, "")
	synthVal := synthPrefix + strings.Repeat("Z9aB", 9)
	synthEnvKey := strings.Join([]string{"GITHUB", "TOKEN"}, "_")
	var stepBuf strings.Builder
	stepBuf.WriteString(synthEnvKey + "=" + synthVal + "\n")
	for i := 2; i <= 900; i++ {
		fmt.Fprintf(&stepBuf, "step output line %04d %s\n", i, strings.Repeat("x", 40))
	}

	// 1. Symlink-free brain step output.txt: unranged read clamps with redacted 12-line skeleton, retry passes.
	stepOut := filepath.Join(home, ".gemini", "antigravity-cli", "brain", "conv-step", ".system_generated", "steps", "42", "output.txt")
	if err := os.MkdirAll(filepath.Dir(stepOut), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stepOut, []byte(stepBuf.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	dStep1 := callRead("conv-brain-1", map[string]any{"Path": stepOut})
	if dStep1.Decision != "deny" || !strings.HasPrefix(dStep1.Reason, "[CLAMPED]\n") {
		t.Fatalf("1st unranged brain step output = %+v, want deny [CLAMPED]", dStep1)
	}
	if strings.Contains(dStep1.Reason, synthVal) {
		t.Fatalf("brain step output skeleton leaked synthetic value:\n%s", dStep1.Reason)
	}
	if !strings.Contains(dStep1.Reason, "[redacted by fyr]") || !strings.Contains(dStep1.Reason, "L1  ") {
		t.Fatalf("brain step output skeleton missing redacted 12-line fallback:\n%s", dStep1.Reason)
	}
	// Immediate retry passes because ClampOnceSentinelLine was stamped.
	if dStep2 := callRead("conv-brain-1", map[string]any{"Path": stepOut}); dStep2.Decision != "allow" {
		t.Fatalf("immediate retry brain step output = %+v, want allow", dStep2)
	}
	// Explicit bounded reads (<=800 lines) of symlink-free step output pass; >800 lines clamps one-shot.
	if dStepRange := callRead("conv-brain-ranged", map[string]any{"Path": stepOut, "StartLine": 1, "EndLine": 50}); dStepRange.Decision != "allow" {
		t.Fatalf("small ranged brain step output = %+v, want allow", dStepRange)
	}
	if dStepBounded := callRead("conv-brain-bounded-620", map[string]any{"Path": stepOut, "StartLine": 1, "EndLine": 620}); dStepBounded.Decision != "allow" {
		t.Fatalf("bounded 620-line brain step output = %+v, want allow", dStepBounded)
	}
	if dStep800 := callRead("conv-brain-bounded-800", map[string]any{"Path": stepOut, "StartLine": 1, "EndLine": 800}); dStep800.Decision != "allow" {
		t.Fatalf("bounded 800-line brain step output = %+v, want allow", dStep800)
	}
	if dStepWide := callRead("conv-brain-wide", map[string]any{"Path": stepOut, "StartLine": 1, "EndLine": 850}); dStepWide.Decision != "deny" || !strings.HasPrefix(dStepWide.Reason, "[CLAMPED]\n") {
		t.Fatalf(">800-line ranged brain step output = %+v, want deny [CLAMPED]", dStepWide)
	}
	if dStepWideRetry := callRead("conv-brain-wide", map[string]any{"Path": stepOut, "StartLine": 1, "EndLine": 850}); dStepWideRetry.Decision != "allow" {
		t.Fatalf(">800-line ranged brain step output retry = %+v, want allow", dStepWideRetry)
	}

	// 1b. Multi-line PEM block (>12 lines) with BEGIN/END falling strictly between sampled indices
	// MUST NOT leak raw key body lines into [CLAMPED] notices, and control bytes MUST be sanitized.
	pemDash := strings.Repeat("-", 5)
	pemOpen := pemDash + strings.Join([]string{"BEG", "IN RSA ", "PRI", "VATE K", "EY"}, "") + pemDash
	pemClose := pemDash + strings.Join([]string{"E", "ND RSA ", "PRI", "VATE K", "EY"}, "") + pemDash
	pemMarker := strings.Join([]string{"MIIEowIBAAKCAQEA", "SYNTHETICPEMBODY"}, "")
	var pemBuf strings.Builder
	pemBuf.WriteString("step header \x1b[31mctrl\x00\u202e line 0001\n")
	for i := 2; i <= 19; i++ {
		fmt.Fprintf(&pemBuf, "pem preamble line %04d %s\n", i, strings.Repeat("p", 40))
	}
	pemBuf.WriteString(pemOpen + "\n")
	for i := 21; i <= 80; i++ {
		fmt.Fprintf(&pemBuf, "%s%04d%s\n", pemMarker, i, strings.Repeat("Q", 20))
	}
	pemBuf.WriteString(pemClose + "\n")
	for i := 82; i <= 650; i++ {
		fmt.Fprintf(&pemBuf, "pem epilogue line %04d %s\n", i, strings.Repeat("y", 40))
	}
	pemOut := filepath.Join(home, ".gemini", "antigravity-cli", "brain", "conv-step", ".system_generated", "steps", "43", "output.txt")
	if err := os.MkdirAll(filepath.Dir(pemOut), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pemOut, []byte(pemBuf.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	dPem := callRead("conv-brain-pem", map[string]any{"Path": pemOut})
	if dPem.Decision != "deny" || !strings.HasPrefix(dPem.Reason, "[CLAMPED]\n") {
		t.Fatalf("multi-line PEM brain step output = %+v, want deny [CLAMPED]", dPem)
	}
	if strings.Contains(dPem.Reason, pemMarker) || strings.Contains(dPem.Reason, "SYNTHETICPEMBODY") {
		t.Fatalf("multi-line PEM skeleton leaked private-key body line:\n%s", dPem.Reason)
	}
	if strings.ContainsAny(dPem.Reason, "\x1b\x00\u202e") {
		t.Fatalf("multi-line PEM notice retained raw control bytes: %q", dPem.Reason)
	}
	// Direct buildClampSkeleton check on a >12-line PEM block + control bytes.
	var shortPem strings.Builder
	shortPem.WriteString(pemOpen + "\n")
	for i := 1; i <= 20; i++ {
		fmt.Fprintf(&shortPem, "%s%02d\n", pemMarker, i)
	}
	shortPem.WriteString(pemClose + "\n")
	shortPem.WriteString("after \x1b[31m\x00\u202e ok\n")
	skelPem := buildClampSkeleton("output.txt", shortPem.String())
	if strings.Contains(skelPem, pemMarker) || !strings.Contains(skelPem, "[redacted by fyr") {
		t.Fatalf("buildClampSkeleton(PEM) leaked body or missed marker:\n%s", skelPem)
	}
	if strings.ContainsAny(skelPem, "\x1b\x00\u202e") {
		t.Fatalf("buildClampSkeleton(PEM) retained raw control bytes: %q", skelPem)
	}

	// 2. Symlinked output.txt and symlinked step directory both fail open (allow, not clamped).
	stepsBase := filepath.Join(home, ".gemini", "antigravity-cli", "brain", "conv-step", ".system_generated", "steps")
	symStepDir := filepath.Join(stepsBase, "99")
	if err := os.MkdirAll(symStepDir, 0o700); err != nil {
		t.Fatal(err)
	}
	symOut := filepath.Join(symStepDir, "output.txt")
	if err := os.Symlink(stepOut, symOut); err != nil {
		t.Fatal(err)
	}
	if dSym := callRead("conv-brain-sym", map[string]any{"Path": symOut}); dSym.Decision != "allow" {
		t.Fatalf("symlinked brain step output = %+v, want allow fail-open", dSym)
	}
	symDirLink := filepath.Join(stepsBase, "100")
	if err := os.Symlink(filepath.Join(stepsBase, "42"), symDirLink); err != nil {
		t.Fatal(err)
	}
	if dSymDir := callRead("conv-brain-symdir", map[string]any{"Path": filepath.Join(symDirLink, "output.txt")}); dSymDir.Decision != "allow" {
		t.Fatalf("symlinked brain step dir = %+v, want allow fail-open", dSymDir)
	}

	// 3. Non-brain outside paths are refused by the brain guard (allowed without clamping or ledger writes).
	otherBrain := filepath.Join(home, ".gemini", "antigravity-cli", "brain", "conv-step", ".system_generated", "steps", "42", "other.txt")
	outsideFile := filepath.Join(t.TempDir(), "outside.txt")
	for _, p := range []string{otherBrain, outsideFile} {
		if err := os.WriteFile(p, []byte(stepBuf.String()), 0o600); err != nil {
			t.Fatal(err)
		}
		if dec := callRead("conv-outside", map[string]any{"Path": p}); dec.Decision != "allow" {
			t.Fatalf("non-brain outside path %q = %+v, want allow without clamp", p, dec)
		}
	}
	var outLedger int
	if err := st.SQLDB.QueryRow(`SELECT COUNT(*) FROM read_ledger WHERE conversation_id = 'conv-outside'`).Scan(&outLedger); err != nil || outLedger != 0 {
		t.Fatalf("non-brain outside paths wrote %d read_ledger rows, want 0", outLedger)
	}

	// 4. Wide explicit range (EndLine - StartLine + 1 > 600) on >=32 KiB .md/.txt/.log clamps one-shot.
	for _, ext := range []string{".md", ".txt", ".log"} {
		name := "wide_doc" + ext
		var doc strings.Builder
		for i := 1; i <= 700; i++ {
			fmt.Fprintf(&doc, "line %04d %s\n", i, strings.Repeat("a", 45))
		}
		if err := os.WriteFile(filepath.Join(repo, name), []byte(doc.String()), 0o600); err != nil {
			t.Fatal(err)
		}
		convWide := "conv-wide-" + ext
		d1 := callRead(convWide, map[string]any{"Path": name, "StartLine": 1, "EndLine": 601})
		if d1.Decision != "deny" || !strings.HasPrefix(d1.Reason, "[CLAMPED]\n") {
			t.Fatalf("%s span=601 1st call = %+v, want deny [CLAMPED]", name, d1)
		}
		if d2 := callRead(convWide, map[string]any{"Path": name, "StartLine": 1, "EndLine": 601}); d2.Decision != "allow" {
			t.Fatalf("%s span=601 retry = %+v, want allow", name, d2)
		}
		if d600 := callRead("conv-exact600-"+ext, map[string]any{"Path": name, "StartLine": 1, "EndLine": 600}); d600.Decision != "allow" {
			t.Fatalf("%s span=600 = %+v, want allow", name, d600)
		}
		if dOff := callRead("conv-byteoff-"+ext, map[string]any{"Path": name, "StartLine": 1, "EndLine": 700, "ByteOffset": 2048}); dOff.Decision != "allow" {
			t.Fatalf("%s ByteOffset continuation = %+v, want allow", name, dOff)
		}
		if dOpen := callRead("conv-open-"+ext, map[string]any{"Path": name, "StartLine": 1}); dOpen.Decision != "allow" {
			t.Fatalf("%s open-ended StartLine=1 = %+v, want allow", name, dOpen)
		}
	}

	// 5. Negative controls: <32 KiB .md and >=32 KiB .go with wide explicit span 1..700 MUST NOT clamp.
	var smallDoc strings.Builder
	for i := 1; i <= 700; i++ {
		fmt.Fprintf(&smallDoc, "l%d\n", i)
	}
	if len(smallDoc.String()) >= clampSkeletonMinBytes {
		t.Fatalf("smallDoc unexpectedly >= 32 KiB: %d", len(smallDoc.String()))
	}
	if err := os.WriteFile(filepath.Join(repo, "small_many_lines.md"), []byte(smallDoc.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	if dSmall := callRead("conv-small-md", map[string]any{"Path": "small_many_lines.md", "StartLine": 1, "EndLine": 700}); dSmall.Decision != "allow" {
		t.Fatalf("<32 KiB .md span=700 = %+v, want allow", dSmall)
	}
	var bigGo strings.Builder
	bigGo.WriteString("package main\n\n")
	for i := 1; i <= 700; i++ {
		fmt.Fprintf(&bigGo, "func BigFn%03d() string { return %q }\n", i, strings.Repeat("g", 32))
	}
	if err := os.WriteFile(filepath.Join(repo, "big_code.go"), []byte(bigGo.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	if dGo := callRead("conv-big-go", map[string]any{"Path": "big_code.go", "StartLine": 1, "EndLine": 700}); dGo.Decision != "allow" {
		t.Fatalf(">=32 KiB .go span=700 = %+v, want allow", dGo)
	}
}

func TestClassifyModelNudgeReleaseEffortOneShot(t *testing.T) {
	t.Parallel()
	repo := makePhase1GitRepo(t)
	st, _ := openPhase1TestStore(t, repo)
	home := t.TempDir()

	// Must-fire on xhigh and max with IntentRelease (one-shot per generation).
	for _, eff := range []string{"xhigh", "max"} {
		sent, tip := telemetry.ClassifyModelNudge("anthropic", "pro", eff, vet.Result{Intent: vet.IntentRelease})
		if sent == "" || !strings.HasPrefix(tip, "model tip:") {
			t.Errorf("telemetry.ClassifyModelNudge(%s, RELEASE) = (%q, %q), want non-empty sentinel and model tip", eff, sent, tip)
		}
	}

	// Negative controls: lower effort or non-release intent or orchestrator must not fire.
	for _, tc := range []struct {
		name   string
		fam    string
		tier   string
		eff    string
		intent vet.IntentMode
	}{
		{"high release", "anthropic", "pro", "high", vet.IntentRelease},
		{"medium release", "google", "pro", "medium", vet.IntentRelease},
		{"xhigh task", "openai", "pro", "xhigh", vet.IntentTask},
		{"max feature", "anthropic", "pro", "max", vet.IntentFeature},
	} {
		if sent, tip := telemetry.ClassifyModelNudge(tc.fam, tc.tier, tc.eff, vet.Result{Intent: tc.intent}); sent != "" || tip != "" {
			t.Errorf("%s: telemetry.ClassifyModelNudge = (%q, %q), want empty", tc.name, sent, tip)
		}
	}

	// One-shot behavior via telemetry.SuggestSessionModelNudgeWithCatalog (gen 0 fires once, suppresses 2nd, re-arms gen 1).
	cat, hasCat := loadHookCatalog(home)
	markOnce := func(cid string, gID, tNum int, key string) bool {
		return MarkSessionSentinelOnce(st.SQLDB, cid, gID, tNum, key)
	}
	relRes := vet.Result{Intent: vet.IntentRelease}
	tip1 := telemetry.SuggestSessionModelNudgeWithCatalog(cat, hasCat, "conv-rel-nudge", 0, 1, "gpt-5.4-xhigh", relRes, markOnce)
	if !strings.HasPrefix(tip1, "model tip:") {
		t.Fatalf("1st xhigh release nudge = %q, want model tip", tip1)
	}
	if tip2 := telemetry.SuggestSessionModelNudgeWithCatalog(cat, hasCat, "conv-rel-nudge", 0, 2, "gpt-5.4-xhigh", relRes, markOnce); tip2 != "" {
		t.Fatalf("2nd xhigh release nudge in same gen = %q, want empty", tip2)
	}
	if tipGen1 := telemetry.SuggestSessionModelNudgeWithCatalog(cat, hasCat, "conv-rel-nudge", 1, 3, "gpt-5.4-xhigh", relRes, markOnce); !strings.HasPrefix(tipGen1, "model tip:") {
		t.Fatalf("gen=1 xhigh release nudge = %q, want re-armed model tip", tipGen1)
	}
	if tipOrch := telemetry.SuggestSessionModelNudgeWithCatalog(cat, hasCat, "conv-rel-orch", 0, 1, "gemini-pro-orchestrator", relRes, markOnce); tipOrch != "" {
		t.Fatalf("orchestrator release nudge = %q, want empty", tipOrch)
	}
}

func TestHasMultilineBlockMarker(t *testing.T) {
	t.Parallel()
	dashes5 := strings.Repeat("-", 5)
	cases := []struct {
		name string
		in   string
		want bool
	}{
		{"five dashes alone", dashes5, true},
		{"five dashes embedded", "prefix" + dashes5 + "suffix", true},
		{"lowercase", strings.Join([]string{"pri", "vate", " ", "key"}, ""), true},
		{"uppercase", strings.Join([]string{"PRI", "VATE", " ", "KEY"}, ""), true},
		{"mixed case embedded", "abc " + strings.Join([]string{"PrI", "vAtE", " ", "KeY"}, "") + " xyz", true},
		{"leading spaces", "   " + strings.Join([]string{"pri", "vate", " ", "key"}, ""), true},
		{"kelvin sign fold", "hdr " + strings.Join([]string{"PRI", "VATE", " ", "\u212aEY"}, ""), true},
		{"empty", "", false},
		{"four dashes", strings.Repeat("-", 4), false},
		{"double space", strings.Join([]string{"pri", "vate", "  ", "key"}, ""), false},
		{"underscore", strings.Join([]string{"pri", "vate", "_", "key"}, ""), false},
		{"tab", strings.Join([]string{"pri", "vate", "\t", "key"}, ""), false},
		{"concatenated", strings.Join([]string{"pri", "vate", "key"}, ""), false},
		{"reversed words", "key private", false},
		{"public word", "public key", false},
		{"short right", "private k", false},
		{"short left", "privat key", false},
		{"trailing space", "some text ", false},
		{"trailing space after left", "private ", false},
		{"incomplete kelvin fold", "private \u212ae", false},
	}
	for _, tc := range cases {
		if got := hasMultilineBlockMarker(tc.in); got != tc.want {
			t.Errorf("%s: hasMultilineBlockMarker(%q) = %v, want %v", tc.name, tc.in, got, tc.want)
		}
	}
}

func TestBuildClampSkeletonFastPathAndMultilineBlocks(t *testing.T) {
	t.Parallel()
	pemDash := strings.Repeat("-", 5)

	t.Run("fast-path redacts long-line secret past byte 72 and strips control bytes", func(t *testing.T) {
		synthHead := strings.Join([]string{"sk", "-"}, "")
		synthTok := synthHead + strings.Repeat("A1b2", 9)
		var buf strings.Builder
		fmt.Fprintf(&buf, "%s %s \x1b[31m\x00\u202e\n", strings.Repeat("a", 65), synthTok)
		for i := 2; i <= 2000; i++ {
			fmt.Fprintf(&buf, "plain log line %04d %s\n", i, strings.Repeat("x", 20))
		}
		text := buf.String()
		if hasMultilineBlockMarker(text) {
			t.Fatalf("clean 2000-line fixture unexpectedly triggered multi-line marker")
		}
		skel := buildClampSkeleton("output.txt", text)
		if strings.Contains(skel, synthHead+"A1b2") || strings.Contains(skel, synthTok) {
			t.Fatalf("fast-path skeleton leaked secret prefix or value:\n%s", skel)
		}
		if !strings.Contains(skel, "[redacted by fyr]") {
			t.Fatalf("fast-path skeleton missing redaction marker:\n%s", skel)
		}
		if strings.ContainsAny(skel, "\x1b\x00\u202e") {
			t.Fatalf("fast-path skeleton retained raw control bytes: %q", skel)
		}
		if !strings.Contains(skel, "L1  ") {
			t.Fatalf("fast-path skeleton missing L1 line prefix:\n%s", skel)
		}
	})

	t.Run("orphan dash-bounded PEM close between sampled indices redacts body", func(t *testing.T) {
		bodyMarker := strings.Join([]string{"MIIBIjANBgkqhkiG9w0BAQEFAAOCAQ8A", "ORPHANCERTBODY"}, "")
		orphanClose := pemDash + strings.Join([]string{"E", "ND CERT", "IFICATE"}, "") + pemDash
		var buf strings.Builder
		for i := 1; i <= 15; i++ {
			fmt.Fprintf(&buf, "preamble line %04d %s\n", i, strings.Repeat("p", 32))
		}
		for i := 16; i <= 60; i++ {
			fmt.Fprintf(&buf, "%s%04d%s\n", bodyMarker, i, strings.Repeat("Q", 16))
		}
		buf.WriteString(orphanClose + "\n")
		for i := 62; i <= 450; i++ {
			fmt.Fprintf(&buf, "epilogue line %04d %s\n", i, strings.Repeat("y", 32))
		}
		skel := buildClampSkeleton("output.txt", buf.String())
		if strings.Contains(skel, bodyMarker) || strings.Contains(skel, "ORPHANCERTBODY") {
			t.Fatalf("orphan PEM close skeleton leaked body line:\n%s", skel)
		}
		var shortBuf strings.Builder
		for i := 1; i <= 20; i++ {
			fmt.Fprintf(&shortBuf, "%s%02d%s\n", bodyMarker, i, strings.Repeat("Q", 16))
		}
		shortBuf.WriteString(orphanClose + "\nafter\n")
		shortSkel := buildClampSkeleton("output.txt", shortBuf.String())
		if strings.Contains(shortSkel, bodyMarker) || !strings.Contains(shortSkel, "[redacted by fyr") {
			t.Fatalf("short orphan PEM close skeleton leaked body or missed marker:\n%s", shortSkel)
		}
	})

	t.Run("orphan dash-free close between sampled indices redacts body", func(t *testing.T) {
		bodyMarker := strings.Join([]string{"MIIEowIBAAKCAQEA", "ORPHANDASHLESSBODY"}, "")
		orphanClose := strings.Join([]string{"E", "nd Rsa Pri", "vate ", "Key"}, "")
		var buf strings.Builder
		for i := 1; i <= 15; i++ {
			fmt.Fprintf(&buf, "preamble line %04d %s\n", i, strings.Repeat("p", 32))
		}
		for i := 16; i <= 60; i++ {
			fmt.Fprintf(&buf, "%s%04d%s\n", bodyMarker, i, strings.Repeat("Q", 16))
		}
		buf.WriteString(orphanClose + "\n")
		for i := 62; i <= 450; i++ {
			fmt.Fprintf(&buf, "epilogue line %04d %s\n", i, strings.Repeat("y", 32))
		}
		skel := buildClampSkeleton("output.txt", buf.String())
		if strings.Contains(skel, bodyMarker) || strings.Contains(skel, "ORPHANDASHLESSBODY") {
			t.Fatalf("orphan dash-free close skeleton leaked body line:\n%s", skel)
		}
		var shortBuf strings.Builder
		for i := 1; i <= 20; i++ {
			fmt.Fprintf(&shortBuf, "%s%02d%s\n", bodyMarker, i, strings.Repeat("Q", 16))
		}
		shortBuf.WriteString(orphanClose + "\nafter\n")
		shortSkel := buildClampSkeleton("output.txt", shortBuf.String())
		if strings.Contains(shortSkel, bodyMarker) || !strings.Contains(shortSkel, "[redacted by fyr") {
			t.Fatalf("short orphan dash-free close skeleton leaked body or missed marker:\n%s", shortSkel)
		}
	})

	t.Run("dash-free mixed-case block between sampled indices redacts body", func(t *testing.T) {
		bodyMarker := strings.Join([]string{"MIIEowIBAAKCAQEA", "DASHLESSKEYBODY"}, "")
		openLine := strings.Join([]string{"Beg", "in Rsa Pri", "vate ", "Key"}, "")
		closeLine := strings.Join([]string{"E", "nd Rsa Pri", "vate ", "Key"}, "")
		var buf strings.Builder
		for i := 1; i <= 19; i++ {
			fmt.Fprintf(&buf, "preamble line %04d %s\n", i, strings.Repeat("p", 32))
		}
		buf.WriteString(openLine + "\n")
		for i := 21; i <= 80; i++ {
			fmt.Fprintf(&buf, "%s%04d%s\n", bodyMarker, i, strings.Repeat("Q", 16))
		}
		buf.WriteString(closeLine + "\n")
		for i := 82; i <= 450; i++ {
			fmt.Fprintf(&buf, "epilogue line %04d %s\n", i, strings.Repeat("y", 32))
		}
		skel := buildClampSkeleton("output.txt", buf.String())
		if strings.Contains(skel, bodyMarker) || strings.Contains(skel, "DASHLESSKEYBODY") {
			t.Fatalf("dash-free block skeleton leaked body line:\n%s", skel)
		}
		var shortBuf strings.Builder
		shortBuf.WriteString(openLine + "\n")
		for i := 1; i <= 20; i++ {
			fmt.Fprintf(&shortBuf, "%s%02d%s\n", bodyMarker, i, strings.Repeat("Q", 16))
		}
		shortBuf.WriteString(closeLine + "\nafter\n")
		shortSkel := buildClampSkeleton("output.txt", shortBuf.String())
		if strings.Contains(shortSkel, bodyMarker) || !strings.Contains(shortSkel, "[redacted by fyr") {
			t.Fatalf("short dash-free block skeleton leaked body or missed marker:\n%s", shortSkel)
		}
	})

	t.Run("symbol branch redacts secrets once and sanitizes control bytes", func(t *testing.T) {
		synthVal := strings.Join([]string{"gh", "p_"}, "") + strings.Repeat("Z9aB", 9)
		synthEnv := strings.Join([]string{"GITHUB", "TOKEN"}, "_")
		var md strings.Builder
		fmt.Fprintf(&md, "# Section %s=%s \x1b[31m\x00\u202e\nbody line\n", synthEnv, synthVal)
		for i := 2; i <= 50; i++ {
			fmt.Fprintf(&md, "## Heading %02d\nbody text %02d\n", i, i)
		}
		skel := buildClampSkeleton("notes.md", md.String())
		if strings.Contains(skel, synthVal) {
			t.Fatalf("symbol skeleton leaked secret value:\n%s", skel)
		}
		if !strings.Contains(skel, "[redacted by fyr]") {
			t.Fatalf("symbol skeleton missing redaction marker:\n%s", skel)
		}
		if strings.ContainsAny(skel, "\x1b\x00\u202e") {
			t.Fatalf("symbol skeleton retained raw control bytes: %q", skel)
		}
		if !strings.Contains(skel, "Heading 02") {
			t.Fatalf("symbol skeleton missing non-secret heading:\n%s", skel)
		}
	})

	t.Run("symbol branch redacts tab-delimited credentials before Printable sanitization", func(t *testing.T) {
		bearerTok := strings.Repeat("B7c8", 8)
		passVal := strings.Repeat("P9q2", 6)
		bearerWord := strings.Join([]string{"Bear", "er"}, "")
		passFlag := strings.Join([]string{"--pass", "word"}, "")
		var md strings.Builder
		fmt.Fprintf(&md, "# Auth %s\t%s\nbody 1\n", bearerWord, bearerTok)
		fmt.Fprintf(&md, "## CLI %s\t%s\nbody 2\n", passFlag, passVal)
		for i := 3; i <= 50; i++ {
			fmt.Fprintf(&md, "## Heading %02d\nbody text %02d\n", i, i)
		}
		skel := buildClampSkeleton("notes.md", md.String())
		if strings.Contains(skel, bearerTok) {
			t.Fatalf("symbol skeleton leaked tab-delimited auth header value:\n%s", skel)
		}
		if strings.Contains(skel, passVal) {
			t.Fatalf("symbol skeleton leaked tab-delimited CLI credential:\n%s", skel)
		}
		if !strings.Contains(skel, "[redacted by fyr]") {
			t.Fatalf("symbol skeleton missing redaction marker:\n%s", skel)
		}
		if !strings.Contains(skel, "Heading 03") {
			t.Fatalf("symbol skeleton missing non-secret heading:\n%s", skel)
		}
	})
}
