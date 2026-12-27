package gate

import (
	"context"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/models"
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
