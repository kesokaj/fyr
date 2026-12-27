package gate

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/isolate"
	"github.com/kesokaj/fyr/internal/models"
	"github.com/kesokaj/fyr/internal/search"
)

func TestFallbackGateJudgeOnErrorValidationAndCanonicalID(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	home := t.TempDir()
	cat := models.Catalog{
		UpdatedAt: time.Now().UTC().Format(time.RFC3339),
		Entries: []models.CatalogEntry{
			{ID: "claude-opus-5-5-high", DisplayName: "Claude Opus 5.5 (High)", Family: "anthropic", Tier: "pro", Effort: "high", Status: "active"},
			{ID: "gemini-4-argon-high", DisplayName: "Gemini 4 Argon (High)", Family: "gemini", Tier: "pro", Effort: "high", Status: "active"},
		},
	}
	if err := models.SaveCatalog(home, cat); err != nil {
		t.Fatalf("SaveCatalog: %v", err)
	}

	t.Run("rejects control-char candidate and deduplicates display-name alias before selecting canonical alternate", func(t *testing.T) {
		t.Parallel()
		var gotModel string
		res, err := fallbackGateJudgeOnError(ctx, GateOptions{
			Home: home,
			PanelResolver: func(context.Context, models.ResolveRoleOptions, int, []string) (models.PanelPickResult, error) {
				return models.PanelPickResult{Seats: []models.PanelSeatPick{
					{Seat: 1, Pick: models.RolePick{Model: "Claude Opus 5.5 (High)", FallbackReason: "same_alias"}},
					{Seat: 2, Pick: models.RolePick{Model: "\ngemini-4-argon-high", FallbackReason: "bad_ctrl"}},
					{Seat: 3, Pick: models.RolePick{Model: "Gemini 4 Argon (High)", FallbackReason: "alt_alias"}},
				}}, nil
			},
			JudgeRunner: func(_ context.Context, req JudgeRequest) (JudgeResult, error) {
				gotModel = req.ResolvedModel
				return JudgeResult{Verdict: "PASS", Reason: "ok"}, nil
			},
		}, home, "agy", "gemini-4-neon-high", "", JudgeRequest{}, JudgeResult{
			Verdict: "ERROR",
			Model:   "claude-opus-5-5-high",
			Reason:  "parse error",
		})
		if err != nil {
			t.Fatalf("fallbackGateJudgeOnError: %v", err)
		}
		if res.Verdict != "PASS" {
			t.Fatalf("Verdict = %q, want PASS (%+v)", res.Verdict, res)
		}
		if gotModel != "gemini-4-argon-high" || res.Model != "gemini-4-argon-high" {
			t.Fatalf("resolved fallback model = (%q, %q), want canonical gemini-4-argon-high", gotModel, res.Model)
		}
		if res.FallbackReason == "" || res.FallbackReason == "bad_ctrl" || res.FallbackReason == "same_alias" {
			t.Fatalf("FallbackReason = %q, want alt_alias preserved", res.FallbackReason)
		}
	})

	t.Run("rejects only control-char candidate without retrying", func(t *testing.T) {
		t.Parallel()
		calls := 0
		orig := JudgeResult{Verdict: "ERROR", Model: "claude-opus-5-5-high", Reason: "parse error"}
		res, err := fallbackGateJudgeOnError(ctx, GateOptions{
			Home: home,
			PanelResolver: func(context.Context, models.ResolveRoleOptions, int, []string) (models.PanelPickResult, error) {
				return models.PanelPickResult{Seats: []models.PanelSeatPick{
					{Seat: 1, Pick: models.RolePick{Model: "\ngemini-4-argon-high"}},
				}}, nil
			},
			JudgeRunner: func(_ context.Context, _ JudgeRequest) (JudgeResult, error) {
				calls++
				return JudgeResult{Verdict: "PASS"}, nil
			},
		}, home, "agy", "gemini-4-neon-high", "", JudgeRequest{}, orig)
		if err != nil {
			t.Fatalf("fallbackGateJudgeOnError: %v", err)
		}
		if calls != 0 || res.Verdict != "ERROR" {
			t.Fatalf("control-char candidate should not run: calls=%d res=%+v", calls, res)
		}
	})

	t.Run("canonicalizes display-name orig.Model for self-dedup and panel seat canonicalization", func(t *testing.T) {
		t.Parallel()
		var gotModel string
		res, err := fallbackGateJudgeOnError(ctx, GateOptions{
			Home: home,
			PanelResolver: func(context.Context, models.ResolveRoleOptions, int, []string) (models.PanelPickResult, error) {
				return models.PanelPickResult{Seats: []models.PanelSeatPick{
					{Seat: 1, Pick: models.RolePick{Model: "claude-opus-5-5-high"}},
					{Seat: 2, Pick: models.RolePick{Model: "gemini-4-argon-high"}},
				}}, nil
			},
			JudgeRunner: func(_ context.Context, req JudgeRequest) (JudgeResult, error) {
				gotModel = req.ResolvedModel
				return JudgeResult{Verdict: "PASS", Reason: "ok"}, nil
			},
		}, home, "agy", "gemini-4-neon-high", "", JudgeRequest{}, JudgeResult{
			Verdict: "ERROR",
			Model:   "Claude Opus 5.5 (High)",
			Reason:  "parse error",
		})
		if err != nil || res.Verdict != "PASS" || gotModel != "gemini-4-argon-high" {
			t.Fatalf("display-name orig.Model dedup failed: err=%v got=%q res=%+v", err, gotModel, res)
		}
		seats := []models.PanelSeatPick{
			{Seat: 1, Pick: models.RolePick{Model: "Claude Opus 5.5 (High)"}},
			{Seat: 2, Pick: models.RolePick{Model: "Gemini 4 Argon (High)"}},
			{Seat: 3, Pick: models.RolePick{Model: "gemini-4-argon-high"}},
		}
		if err := panelValidateResolvedSeats(home, seats); err != nil {
			t.Fatalf("panelValidateResolvedSeats: %v", err)
		}
		if seats[0].Pick.Model != "claude-opus-5-5-high" || seats[1].Pick.Model != "gemini-4-argon-high" {
			t.Fatalf("panelValidateResolvedSeats did not canonicalize seats: %+v", seats)
		}
	})
}

func TestBuildGateJudgePromptBudgetAndTruncated(t *testing.T) {
	t.Run("under budget keeps contracts and reports diffTruncated false", func(t *testing.T) {
		prompt, truncated, err := buildGateJudgePrompt(JudgeRequest{
			Criterion:        "verify fix",
			StampSummary:     "ok=true",
			Diff:             "+func Small() {}\n",
			ContractsContext: "func Small()",
		})
		if err != nil {
			t.Fatalf("buildGateJudgePrompt: %v", err)
		}
		if truncated {
			t.Fatalf("diffTruncated = true, want false")
		}
		if !strings.Contains(prompt, "BEGIN DATA ast-contracts") || !strings.Contains(prompt, "BEGIN DATA git-diff") {
			t.Fatalf("prompt missing expected fences")
		}
	})

	t.Run("oversized bare diff without contracts or prior block refuses instead of shrinking", func(t *testing.T) {
		bareHuge := strings.Repeat("+func bare() {}\n", 8000) // ~128 KiB > 120 KiB
		prompt, truncated, err := buildGateJudgePrompt(JudgeRequest{
			Criterion:    "verify bare diff",
			StampSummary: "ok=true",
			Diff:         bareHuge,
		})
		if !errors.Is(err, ErrRefused) {
			t.Fatalf("err = %v, want ErrRefused", err)
		}
		if prompt != "" || truncated {
			t.Fatalf("got promptLen=%d truncated=%v, want empty and false", len(prompt), truncated)
		}
	})

	t.Run("drops optional ast-contracts first when removing contracts fits under cap without truncating diff", func(t *testing.T) {
		// ~117 KiB diff fits alone under 120 KiB, but overflows when combined with ~6 KiB contracts.
		fitDiff := strings.Repeat("+func fitLine() {}\n", 6200)
		contracts := strings.Repeat("func ContractItem() {}\n", 280)
		prompt, truncated, err := buildGateJudgePrompt(JudgeRequest{
			Criterion:        "verify fit",
			StampSummary:     "ok=true",
			Diff:             fitDiff,
			ContractsContext: contracts,
		})
		if err != nil {
			t.Fatalf("buildGateJudgePrompt: %v", err)
		}
		if truncated {
			t.Fatalf("diffTruncated = true, want false when dropping contracts makes full diff fit")
		}
		if len(prompt) >= maxGateJudgePromptBytes {
			t.Fatalf("prompt len = %d, want < %d", len(prompt), maxGateJudgePromptBytes)
		}
		if strings.Contains(prompt, "BEGIN DATA ast-contracts") {
			t.Fatalf("expected optional ast-contracts to be dropped before shrinking diff")
		}
		if strings.Contains(prompt, "[diff truncated for panel deliberation budget]") {
			t.Fatalf("diff should not be truncated when dropping contracts fits under cap")
		}
		if !strings.Contains(prompt, fitDiff) {
			t.Fatalf("full diff missing after dropping optional ast-contracts")
		}
	})

	t.Run("shrinks diff and returns diffTruncated true when still over budget after dropping contracts", func(t *testing.T) {
		bigDiff := strings.Repeat("+func overflowLine() {}\n", 5400) // ~129.6 KiB
		contracts := strings.Repeat("func ContractItem() {}\n", 200)
		prior := panelBuildPriorRoundBlock(PanelRoundOutcome{
			Round: 1,
			Seats: []PanelSeatOutcome{{Seat: 1, Verdict: "FAIL", Reason: "check boundary"}},
		})
		prompt, truncated, err := buildGateJudgePrompt(JudgeRequest{
			Criterion:        "verify overflow",
			StampSummary:     "ok=true",
			Diff:             bigDiff,
			ContractsContext: contracts,
			PriorRoundBlock:  prior,
		})
		if err != nil {
			t.Fatalf("buildGateJudgePrompt: %v", err)
		}
		if !truncated {
			t.Fatalf("diffTruncated = false, want true")
		}
		if len(prompt) >= maxGateJudgePromptBytes {
			t.Fatalf("prompt len = %d, want < %d", len(prompt), maxGateJudgePromptBytes)
		}
		if strings.Contains(prompt, "BEGIN DATA ast-contracts") {
			t.Fatalf("expected optional ast-contracts dropped before shrinking diff")
		}
		if !strings.Contains(prompt, "[diff truncated for panel deliberation budget]") {
			t.Fatalf("expected panel truncation footer in shrunk prompt")
		}
		if !strings.Contains(prompt, "BEGIN DATA prior-panel-round") {
			t.Fatalf("expected prior-panel-round fence preserved")
		}
	})

	t.Run("refuses when non-diff prompt overhead exceeds cap instead of sending empty diff", func(t *testing.T) {
		hugeCriterion := strings.Repeat("c", maxGateJudgePromptBytes)
		prompt, truncated, err := buildGateJudgePrompt(JudgeRequest{
			Criterion:       hugeCriterion,
			StampSummary:    "ok=true",
			Diff:            "+func tiny() {}\n",
			PriorRoundBlock: "prior",
		})
		if !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "even without diff") {
			t.Fatalf("err = %v, want ErrRefused mentioning 'even without diff'", err)
		}
		if prompt != "" || truncated {
			t.Fatalf("got promptLen=%d truncated=%v, want empty and false", len(prompt), truncated)
		}
	})

	t.Run("oversized bare diff refuses consistently in single-judge mode even with contracts", func(t *testing.T) {
		bareHuge := strings.Repeat("+func bare() {}\n", 8000) // ~128 KiB > 120 KiB
		prompt, truncated, err := buildGateJudgePrompt(JudgeRequest{
			Criterion:        "verify bare diff with contracts",
			StampSummary:     "ok=true",
			Diff:             bareHuge,
			ContractsContext: "func Bare()",
		})
		if !errors.Is(err, ErrRefused) {
			t.Fatalf("err = %v, want ErrRefused", err)
		}
		if prompt != "" || truncated {
			t.Fatalf("got promptLen=%d truncated=%v, want empty and false", len(prompt), truncated)
		}
	})

	t.Run("refuses when multi-byte leading UTF-8 rune shrinks to empty diff", func(t *testing.T) {
		f := search.New("prefix", "€diff", "suffix")
		emptyFence := f.Data("git-diff", "branch", "")
		const truncFooter = "\n... [diff truncated for panel deliberation budget]"
		// Leave exact budget=2 bytes so 3-byte UTF-8 rune '€' truncates to empty string.
		prefixLen := (maxGateJudgePromptBytes - 1) - len(emptyFence) - len(truncFooter) - 1 - 2
		if prefixLen <= 0 {
			t.Fatalf("invalid prefixLen %d", prefixLen)
		}
		prefix := strings.Repeat("p", prefixLen)
		shrunk, err := panelShrinkPromptDiff(f, prefix, "€leading-multibyte", "")
		if !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "even without diff") {
			t.Fatalf("err = %v, shrunk=%q; want ErrRefused mentioning 'even without diff'", err, shrunk)
		}
	})

	t.Run("propagates diffTruncated through execIsolatedJudge and panelRunDeliberation", func(t *testing.T) {
		origExec := isolate.JudgeExecFunc
		defer func() { isolate.JudgeExecFunc = origExec }()
		var calls atomic.Int32
		isolate.JudgeExecFunc = func(_ context.Context, opts isolate.JudgeExecOptions) (isolate.JudgeExecOutput, error) {
			if len(opts.Prompt) >= maxGateJudgePromptBytes {
				return isolate.JudgeExecOutput{}, errors.New("prompt exceeded cap")
			}
			n := calls.Add(1)
			// Calls 2,3,4 are panel round 1: force 1 PASS / 1 FAIL / 1 ERROR split so round 2 adds PriorRoundBlock.
			if n == 3 {
				return isolate.JudgeExecOutput{Stdout: `{"verdict":"FAIL","reason":"` + strings.Repeat("dissent ", 60) + `"}`}, nil
			}
			if n == 4 {
				return isolate.JudgeExecOutput{}, errors.New("round1 transient seat error")
			}
			return isolate.JudgeExecOutput{
				Stdout: `{"verdict":"PASS","reason":"ok"}`,
			}, nil
		}

		prior := panelBuildPriorRoundBlock(PanelRoundOutcome{
			Round: 1,
			Seats: []PanelSeatOutcome{{Seat: 1, Verdict: "FAIL", Reason: "check boundary"}},
		})
		bigDiff := strings.Repeat("+func panelLine() {}\n", 6000) // ~126 KiB
		singleReq := JudgeRequest{
			Criterion:        "verify propagation",
			StampSummary:     "ok=true",
			Diff:             bigDiff,
			ContractsContext: "func PanelLine()",
			PriorRoundBlock:  prior,
		}
		res, err := execIsolatedJudge(context.Background(), "agy", "claude-opus-5-5-high", "", singleReq, "ERROR")
		if err != nil {
			t.Fatalf("execIsolatedJudge: %v", err)
		}
		if !res.DiffTruncated {
			t.Fatalf("execIsolatedJudge DiffTruncated = false, want true")
		}

		// Round 1 fits after dropping contracts; Round 2 adds PriorRoundBlock and triggers panel diff truncation.
		fitDiff := strings.Repeat("+func panelLine() {}\n", 5800) // 121800 B: fits Round 1 without prior, overflows Round 2 with prior
		panelReq := JudgeRequest{
			Criterion:        "verify propagation",
			StampSummary:     "ok=true",
			Diff:             fitDiff,
			ContractsContext: "func PanelLine()",
		}
		pickRes := models.PanelPickResult{
			Role: "judge",
			Seats: []models.PanelSeatPick{
				{Seat: 1, Pick: models.RolePick{Model: "claude-opus-5-5-high"}},
				{Seat: 2, Pick: models.RolePick{Model: "gemini-4-carbon-high"}},
				{Seat: 3, Pick: models.RolePick{Model: "gemini-4-hydrogen-high"}},
			},
		}
		panelRep, err := panelRunDeliberation(
			context.Background(),
			GateOptions{Home: t.TempDir(), Judge: "verify propagation", PanelConsensus: ConsensusTwoOfThree},
			gateTarget{mainRoot: t.TempDir()},
			"agy",
			pickRes,
			panelReq,
		)
		if err != nil {
			t.Fatalf("panelRunDeliberation: %v", err)
		}
		if !panelRep.DiffTruncated {
			t.Fatalf("JudgePanelReport.DiffTruncated = false, want true")
		}
	})
}

func TestJudgeVerdictRecordPopulatesFailureCause(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	tgt := gateTarget{mainRoot: t.TempDir()}

	t.Run("single emitJudgeVerdictRecord populates failure_cause and json tag", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name      string
			res       JudgeResult
			wantCause string
			wantJSON  bool
		}{
			{
				name:      "pass_empty",
				res:       JudgeResult{Model: "claude-opus-5-5-high", Verdict: "PASS"},
				wantCause: "",
				wantJSON:  false,
			},
			{
				name:      "fail_semantic",
				res:       JudgeResult{Model: "claude-opus-5-5-high", Verdict: "FAIL", DeniedActions: false},
				wantCause: "semantic",
				wantJSON:  true,
			},
			{
				name:      "fail_denied_actions",
				res:       JudgeResult{Model: "claude-opus-5-5-high", Verdict: "FAIL", DeniedActions: true},
				wantCause: "denied_actions",
				wantJSON:  true,
			},
			{
				name:      "error_schema_transport",
				res:       JudgeResult{Model: "claude-opus-5-5-high", Verdict: "ERROR"},
				wantCause: "schema_transport",
				wantJSON:  true,
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				var got []JudgeVerdictRecord
				opts := GateOptions{
					Target: "work/slice-2a",
					Judge:  "verify criterion",
					RecordVerdict: func(rec JudgeVerdictRecord) error {
						got = append(got, rec)
						return nil
					},
				}
				if err := emitJudgeVerdictRecord(ctx, opts, tgt, tc.res); err != nil {
					t.Fatalf("emitJudgeVerdictRecord: %v", err)
				}
				if len(got) != 1 {
					t.Fatalf("recorded len = %d, want 1", len(got))
				}
				if got[0].FailureCause != tc.wantCause {
					t.Fatalf("FailureCause = %q, want %q", got[0].FailureCause, tc.wantCause)
				}
				raw, err := json.Marshal(got[0])
				if err != nil {
					t.Fatalf("json.Marshal: %v", err)
				}
				hasKey := strings.Contains(string(raw), `"failure_cause"`)
				if hasKey != tc.wantJSON {
					t.Fatalf("json %s has failure_cause=%v, want %v", string(raw), hasKey, tc.wantJSON)
				}
			})
		}
	})

	t.Run("panel seats and panel_final obey D6 aggregation", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name           string
			rep            JudgePanelReport
			wantSeatCauses []string
			wantFinalCause string
		}{
			{
				name: "pass_panel_empty",
				rep: JudgePanelReport{
					PanelID: "p-pass", Consensus: ConsensusTwoOfThree, Tries: 1, Verdict: "PASS",
					Rounds: []PanelRoundOutcome{{
						Round: 1,
						Seats: []PanelSeatOutcome{
							{Seat: 1, Model: "m1", Verdict: "PASS"},
							{Seat: 2, Model: "m2", Verdict: "PASS"},
							{Seat: 3, Model: "m3", Verdict: "PASS"},
						},
					}},
				},
				wantSeatCauses: []string{"", "", ""},
				wantFinalCause: "",
			},
			{
				name: "fail_semantic_with_error_seat",
				rep: JudgePanelReport{
					PanelID: "p-sem", Consensus: ConsensusTwoOfThree, Tries: 1, Verdict: "FAIL",
					Rounds: []PanelRoundOutcome{{
						Round: 1,
						Seats: []PanelSeatOutcome{
							{Seat: 1, Model: "m1", Verdict: "FAIL"},
							{Seat: 2, Model: "m2", Verdict: "FAIL"},
							{Seat: 3, Model: "m3", Verdict: "ERROR"},
						},
					}},
				},
				wantSeatCauses: []string{"semantic", "semantic", "schema_transport"},
				wantFinalCause: "semantic",
			},
			{
				name: "fail_denied_actions_in_prior_round_wins_over_semantic",
				rep: JudgePanelReport{
					PanelID: "p-denied", Consensus: ConsensusTwoOfThree, Tries: 2, Verdict: "FAIL",
					Rounds: []PanelRoundOutcome{
						{
							Round: 1,
							Seats: []PanelSeatOutcome{
								{Seat: 1, Model: "m1", Verdict: "FAIL", DeniedActions: true},
								{Seat: 2, Model: "m2", Verdict: "PASS"},
								{Seat: 3, Model: "m3", Verdict: "PASS"},
							},
						},
						{
							Round: 2,
							Seats: []PanelSeatOutcome{
								{Seat: 1, Model: "m1", Verdict: "FAIL"},
								{Seat: 2, Model: "m2", Verdict: "FAIL"},
								{Seat: 3, Model: "m3", Verdict: "PASS"},
							},
						},
					},
				},
				wantSeatCauses: []string{"denied_actions", "", "", "semantic", "semantic", ""},
				wantFinalCause: "denied_actions",
			},
			{
				name: "escalate_final_is_empty_even_with_denied_and_error_seats",
				rep: JudgePanelReport{
					PanelID: "p-esc", Consensus: ConsensusThreeOfThree, Tries: 2, Verdict: "ESCALATE",
					Rounds: []PanelRoundOutcome{{
						Round: 1,
						Seats: []PanelSeatOutcome{
							{Seat: 1, Model: "m1", Verdict: "FAIL", DeniedActions: true},
							{Seat: 2, Model: "m2", Verdict: "ERROR"},
							{Seat: 3, Model: "m3", Verdict: "PASS"},
						},
					}},
				},
				wantSeatCauses: []string{"denied_actions", "schema_transport", ""},
				wantFinalCause: "",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				var got []JudgeVerdictRecord
				opts := GateOptions{
					Target: "work/slice-2a",
					Judge:  "verify panel",
					RecordVerdict: func(rec JudgeVerdictRecord) error {
						got = append(got, rec)
						return nil
					},
				}
				if err := panelEmitVerdictRecords(ctx, opts, tgt, tc.rep, ""); err != nil {
					t.Fatalf("panelEmitVerdictRecords: %v", err)
				}
				if len(got) != len(tc.wantSeatCauses)+1 {
					t.Fatalf("recorded len = %d, want %d", len(got), len(tc.wantSeatCauses)+1)
				}
				for i, want := range tc.wantSeatCauses {
					if got[i].RowKind != "panel_seat" || got[i].FailureCause != want {
						t.Errorf("seat[%d] kind=%q FailureCause=%q, want panel_seat / %q", i, got[i].RowKind, got[i].FailureCause, want)
					}
				}
				finalRec := got[len(got)-1]
				if finalRec.RowKind != "panel_final" || finalRec.FailureCause != tc.wantFinalCause {
					t.Errorf("panel_final kind=%q FailureCause=%q, want panel_final / %q", finalRec.RowKind, finalRec.FailureCause, tc.wantFinalCause)
				}
			})
		}
	})
}
