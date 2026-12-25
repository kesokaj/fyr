package report

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestReportAutonomyJudgePairingBreakdown(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 25, 19, 0, 0, 0, time.UTC)

	t.Run("renders_breakdown_alongside_existing_cross_family_row", func(t *testing.T) {
		t.Parallel()
		sum := &Summary{
			Window: map[string]string{"since": "2026-12-01", "until": "2026-12-25"},
			F: WorkSummary{
				JudgePassed:         6,
				JudgeFailed:         1,
				JudgeFallback:       4,
				JudgeCrossFamily:    2,
				JudgeCrossSubfamily: 3,
				JudgeSameModel:      1,
				JudgeUnattributed:   1,
			},
		}
		var md bytes.Buffer
		if err := RenderMarkdownReport(&md, sum, nil, now); err != nil {
			t.Fatalf("RenderMarkdownReport: %v", err)
		}
		gotMD := md.String()
		if !strings.Contains(gotMD, "| Cross-family Judge (PASS / FAIL / fallback) | 6 / 1 / 4 |") {
			t.Errorf("markdown missing intact Cross-family Judge row:\n%s", gotMD)
		}
		if !strings.Contains(gotMD, "| Judge pairings (cross-family / cross-subfamily / same-model) | 2 / 3 / 1 (1 unattributed) |") {
			t.Errorf("markdown missing Judge pairings breakdown row:\n%s", gotMD)
		}

		var html bytes.Buffer
		if err := RenderReport(&html, sum, nil, now); err != nil {
			t.Fatalf("RenderReport: %v", err)
		}
		gotHTML := html.String()
		if !strings.Contains(gotHTML, "Cross-family Judge (PASS / FAIL / fallback)") {
			t.Errorf("html missing intact Cross-family Judge label")
		}
		if !strings.Contains(gotHTML, "Judge pairings (cross-family / cross-subfamily / same-model)") ||
			!strings.Contains(gotHTML, "2 / 3 / 1 (1 unattributed)") {
			t.Errorf("html missing Judge pairings breakdown")
		}
	})

	t.Run("omits_unattributed_suffix_when_zero", func(t *testing.T) {
		t.Parallel()
		sum := &Summary{
			Window: map[string]string{"since": "2026-12-01", "until": "2026-12-25"},
			F: WorkSummary{
				JudgePassed:         4,
				JudgeCrossFamily:    1,
				JudgeCrossSubfamily: 2,
				JudgeSameModel:      1,
			},
		}
		var md bytes.Buffer
		if err := RenderMarkdownReport(&md, sum, nil, now); err != nil {
			t.Fatalf("RenderMarkdownReport: %v", err)
		}
		got := md.String()
		wantRow := "| Judge pairings (cross-family / cross-subfamily / same-model) | 1 / 2 / 1 |"
		if !strings.Contains(got, wantRow) {
			t.Errorf("markdown missing %q:\n%s", wantRow, got)
		}
		if strings.Contains(got, "unattributed") {
			t.Errorf("markdown unexpectedly rendered unattributed suffix when count=0:\n%s", got)
		}
	})

	t.Run("must_fail_omits_pairing_row_when_no_pairings", func(t *testing.T) {
		t.Parallel()
		sum := &Summary{
			Window: map[string]string{"since": "2026-12-01", "until": "2026-12-25"},
			F:      WorkSummary{},
		}
		var md bytes.Buffer
		if err := RenderMarkdownReport(&md, sum, nil, now); err != nil {
			t.Fatalf("RenderMarkdownReport: %v", err)
		}
		got := md.String()
		if !strings.Contains(got, "| Cross-family Judge (PASS / FAIL / fallback) | 0 / 0 / 0 |") {
			t.Errorf("markdown missing baseline Cross-family Judge row:\n%s", got)
		}
		if strings.Contains(got, "Judge pairings (cross-family / cross-subfamily / same-model)") {
			t.Errorf("markdown rendered Judge pairings row when all pairing counts are 0:\n%s", got)
		}

		// Additive JSON omitempty check when zero vs non-zero.
		zeroJSON, err := json.Marshal(sum.F)
		if err != nil {
			t.Fatal(err)
		}
		for _, k := range []string{"judge_cross_family", "judge_cross_subfamily", "judge_same_model", "judge_unattributed"} {
			if strings.Contains(string(zeroJSON), k) {
				t.Errorf("zero WorkSummary JSON leaked omitempty key %q: %s", k, zeroJSON)
			}
		}
		nonZeroJSON, err := json.Marshal(WorkSummary{JudgeCrossFamily: 2, JudgeCrossSubfamily: 1})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(nonZeroJSON), `"judge_cross_family":2`) || !strings.Contains(string(nonZeroJSON), `"judge_cross_subfamily":1`) {
			t.Errorf("non-zero WorkSummary JSON missing pairing fields: %s", nonZeroJSON)
		}
	})
}
