package report

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestComputeSignalTransitionsAndInfoFiltering(t *testing.T) {
	t.Parallel()
	prev := &DailyDigest{
		Day: "2026-11-27",
		Signals: []DigestAction{
			{SignalID: "sig:global:a", Severity: "high"},
			{SignalID: "sig:global:b", Severity: "medium"},
			{SignalID: "sig:global:info_old", Severity: SeverityInfo},
		},
	}
	cur := []DigestAction{
		{SignalID: "sig:global:a", Severity: "high"},
		{SignalID: "sig:global:c", Severity: "medium"},
		{SignalID: "sig:global:info_new", Severity: SeverityInfo},
	}
	newReg, resolved, persistHigh := ComputeSignalTransitions(cur, prev)
	if !reflect.DeepEqual(newReg, []string{"sig:global:c"}) {
		t.Errorf("newReg = %v, want [sig:global:c]", newReg)
	}
	if !reflect.DeepEqual(resolved, []string{"sig:global:b"}) {
		t.Errorf("resolved = %v, want [sig:global:b]", resolved)
	}
	if !reflect.DeepEqual(persistHigh, []string{"sig:global:a"}) {
		t.Errorf("persistHigh = %v, want [sig:global:a]", persistHigh)
	}
	n, r, p := ComputeSignalTransitions(cur, nil)
	if n != nil || r != nil || p != nil {
		t.Errorf("nil prev should return nil slices, got %v %v %v", n, r, p)
	}
	if got := ClipPrintable("  gemini-4-neon-xhigh \n ", TrialTextLimit); got != "gemini-4-neon-xhigh" {
		t.Errorf("ClipPrintable = %q, want gemini-4-neon-xhigh", got)
	}
}

func TestDailyDigestFailOpenIOAndRender(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	d := DailyDigest{
		Day:     "2026-11-28",
		Verdict: VerdictSteady,
		Signals: []DigestAction{{SignalID: "sig:global:info_1", Severity: SeverityInfo, Rule: "model_shift", ActionScope: ScopeProposeOnly, Summary: "info note"}},
	}
	if err := WriteLatestDailyDigest("", d); err == nil {
		t.Fatal("WriteLatestDailyDigest empty home succeeded, want error")
	}
	if err := WriteLatestDailyDigest(home, d); err != nil {
		t.Fatalf("WriteLatestDailyDigest: %v", err)
	}
	got, err := ReadLatestDailyDigest(home)
	if err != nil || got == nil || got.Day != d.Day {
		t.Fatalf("ReadLatestDailyDigest = %+v, %v", got, err)
	}
	txt := RenderDailyDigestText(*got)
	if !strings.Contains(txt, "Daily Health Digest (2026-11-28): steady") || !strings.Contains(txt, "Info:") {
		t.Errorf("unexpected digest text:\n%s", txt)
	}
	var js bytes.Buffer
	if err := RenderDailyDigestJSON(&js, *got); err != nil || !strings.Contains(js.String(), `"day": "2026-11-28"`) {
		t.Errorf("RenderDailyDigestJSON = %v, %q", err, js.String())
	}
	p := LatestDailyDigestPath(home)
	target := filepath.Join(home, "outside.json")
	if err := os.WriteFile(target, []byte(`{"day":"2026-11-28"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(p)
	if err := os.Symlink(target, p); err != nil {
		t.Skip(err)
	}
	if sym, err := ReadLatestDailyDigest(home); err != nil || sym != nil {
		t.Errorf("symlink digest = %+v, %v; want nil, nil", sym, err)
	}
}

func TestPreInvRegressionThresholdAndBaselineMetadata(t *testing.T) {
	t.Parallel()
	fPtr := func(v float64) *float64 { return &v }
	// Positive day-over-day timeout delta BELOW MinTimeoutRatePct (5%) must NOT regress.
	belowMin := DailyDigest{
		Day:               "2026-12-28",
		PreInvocation:     PreInvocationSnapshot{TurnVets: 100, TimedOutTurns: 1, TimeoutRatePct: fPtr(1.0)},
		PreInvocationDiff: PreInvocationDiff{HasPrevious: true, TimeoutRatePctDelta: fPtr(1.0)},
	}
	if got := ComputeDigestVerdict(belowMin); got == VerdictRegress {
		t.Fatalf("below-threshold timeout delta flipped verdict to %q", got)
	}
	// Nil current TimeoutRatePct with positive delta must NOT regress.
	nilCur := DailyDigest{
		Day:               "2026-12-28",
		PreInvocationDiff: PreInvocationDiff{HasPrevious: true, TimeoutRatePctDelta: fPtr(2.0)},
	}
	if got := ComputeDigestVerdict(nilCur); got == VerdictRegress {
		t.Fatalf("nil current timeout rate with positive delta flipped verdict to %q", got)
	}
	// At or above MinTimeoutRatePct with positive delta MUST regress.
	atMin := DailyDigest{
		Day:               "2026-12-28",
		PreInvocation:     PreInvocationSnapshot{TurnVets: 20, TimedOutTurns: 1, TimeoutRatePct: fPtr(MinTimeoutRatePct)},
		PreInvocationDiff: PreInvocationDiff{HasPrevious: true, TimeoutRatePctDelta: fPtr(0.5)},
	}
	if got := ComputeDigestVerdict(atMin); got != VerdictRegress {
		t.Fatalf("at-threshold timeout delta verdict = %q, want %q", got, VerdictRegress)
	}
	// AssembleDailyDigest populates PreviousDay and baseline windows when PrevDigest is present, and omits when nil.
	curSum := &Summary{Window: map[string]string{"since": "2026-12-21", "until": "2026-12-28"}}
	prevSum := &Summary{Window: map[string]string{"since": "2026-12-14", "until": "2026-12-21"}}
	prev := &DailyDigest{Day: "2026-12-27"}
	withPrev := AssembleDailyDigest(DigestInput{Day: "2026-12-28", CurSum: curSum, PrevSum: prevSum, PrevDigest: prev})
	if withPrev.PreviousDay != "2026-12-27" || withPrev.PreInvocationDiff.BaselineDay != "2026-12-27" ||
		withPrev.PreInvocationDiff.BaselineWindow != "day_over_day" || withPrev.ASTDiff.BaselineDay != "2026-12-27" ||
		withPrev.Rolling7d.Window != "2026-12-21..2026-12-28" || withPrev.Rolling7d.BaselineWindow != "2026-12-14..2026-12-21" {
		t.Fatalf("withPrev baseline metadata mismatch: %+v", withPrev)
	}
	noPrev := AssembleDailyDigest(DigestInput{Day: "2026-12-28", CurSum: curSum, PrevSum: prevSum})
	if noPrev.PreviousDay != "" || noPrev.PreInvocationDiff.BaselineDay != "" || noPrev.ASTDiff.BaselineDay != "" {
		t.Fatalf("noPrev unexpectedly set baseline day: %+v", noPrev)
	}
}

func TestStructuralRegressionDeltaRecovery(t *testing.T) {
	t.Parallel()
	prev := &DailyDigest{Day: "2026-12-27"}
	prev.ASTSnapshot.LargeFilesOver350 = 10
	prev.ASTSnapshot.HiddenCouplingEditPairs = 5
	act := DigestAppliedAction{SignalID: "sig:global:structural_regression_delta", ReportDate: "2026-12-27"}
	cur := &Summary{}
	cur.Health.Structural.LargeFilesOver350 = 9
	cur.Health.Structural.HiddenCouplingEditPairs = 5
	if got := EvaluateActionRecovery(act, cur, prev, "2026-12-28", 3, nil); got != StatusRecovered {
		t.Fatalf("improved large_files recovery = %q, want %q", got, StatusRecovered)
	}
	active := []DigestAction{{Rule: "structural_regression_delta", Severity: "medium"}}
	if got := EvaluateActionRecovery(act, cur, prev, "2026-12-28", 3, active); got != StatusStillRegressing {
		t.Fatalf("active structural_regression_delta recovery = %q, want %q", got, StatusStillRegressing)
	}
}
