package worker

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/kesokaj/fyr/internal/harness"
	"github.com/kesokaj/fyr/internal/models"
)

func installFakeModelsAgy(t *testing.T, listed string) {
	t.Helper()
	bin := t.TempDir()
	script := "#!/bin/sh\nif [ \"$1\" = \"models\" ]; then\nprintf '%s' " + shellSingleQuote(listed) + "\nexit 0\nfi\nexit 1\n"
	if err := os.WriteFile(filepath.Join(bin, "agy"), []byte(script), 0o755); err != nil {
		t.Fatalf("write fake agy: %v", err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func shellSingleQuote(s string) string {
	out := "'"
	for _, r := range s {
		if r == '\'' {
			out += "'\"'\"'"
		} else {
			out += string(r)
		}
	}
	return out + "'"
}

func TestWorkerRejectsPolicyBlockedModels(t *testing.T) {
	const listed = "gemini-4-carbon-high\tGemini 4 Carbon (High)\n" +
		"gemini-3.1-pro-low\tGemini 3.1 Pro (Low)\n" +
		"claude-opus-5-5-high\tClaude Opus 5.5 (High)\n" +
		"gemini-pro-orchestrator-neon\tGemini Pro Orchestrator (Neon)\n"
	installFakeModelsAgy(t, listed)

	t.Run("no policy file still rejects tier aliases and interactive-only IDs", func(t *testing.T) {
		home := t.TempDir()
		for _, alias := range []string{"pro", "flash", "flash_lite", "flash-lite", "inherit", "gemini-pro-orchestrator-neon"} {
			o := &Options{Home: home, Model: alias}
			if err := checkModels(context.Background(), o, nil); !errors.Is(err, models.ErrPolicyBlocked) {
				t.Errorf("checkModels(--model %q) = %v, want ErrPolicyBlocked", alias, err)
			}
			ks := []Kickoff{{Path: "k.md", Model: alias}}
			if err := checkModels(context.Background(), &Options{Home: home}, ks); !errors.Is(err, models.ErrPolicyBlocked) {
				t.Errorf("checkModels(Kickoff.Model %q) = %v, want ErrPolicyBlocked", alias, err)
			}
			ksJudge := []Kickoff{{Path: "k.md", JudgeModel: alias}}
			if err := checkModels(context.Background(), &Options{Home: home}, ksJudge); !errors.Is(err, models.ErrPolicyBlocked) {
				t.Errorf("checkModels(Kickoff.JudgeModel %q) = %v, want ErrPolicyBlocked", alias, err)
			}
		}
	})

	t.Run("policy disabled_families, disabled_models, and allowed_models block explicit models", func(t *testing.T) {
		home := t.TempDir()
		pol := models.DefaultPolicy()
		pol.DisabledFamilies = []string{"anthropic"}
		pol.DisabledModels = []string{"gemini-3.*"}
		pol.AllowedModels = []string{"gemini-4-*"}
		if err := models.SavePolicy(home, pol); err != nil {
			t.Fatalf("SavePolicy: %v", err)
		}

		cases := []struct {
			name string
			opt  Options
			ks   []Kickoff
		}{
			{"opt disabled_model", Options{Home: home, Model: "gemini-3.1-pro-low"}, nil},
			{"opt disabled_family", Options{Home: home, Model: "claude-opus-5-5-high"}, nil},
			{"kickoff Model disabled_model", Options{Home: home}, []Kickoff{{Path: "a.md", Model: "gemini-3.1-pro-low"}}},
			{"kickoff JudgeModel disabled_family", Options{Home: home}, []Kickoff{{Path: "a.md", JudgeModel: "claude-opus-5-5-high"}}},
			{"kickoff JudgeModel disabled_model", Options{Home: home}, []Kickoff{{Path: "a.md", JudgeModel: "gemini-3.1-pro-low"}}},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				opt := tc.opt
				err := checkModels(context.Background(), &opt, tc.ks)
				if !errors.Is(err, models.ErrPolicyBlocked) {
					t.Fatalf("checkModels = %v, want ErrPolicyBlocked", err)
				}
			})
		}

		// Must-pass: concrete allowed model passes policy and listing check.
		okOpt := Options{Home: home, Model: "gemini-4-carbon-high"}
		okKs := []Kickoff{{Path: "ok.md", Model: "gemini-4-carbon-high", JudgeModel: "gemini-4-carbon-high"}}
		if err := checkModels(context.Background(), &okOpt, okKs); err != nil {
			t.Fatalf("checkModels allowed concrete model = %v, want nil", err)
		}

		// Auto model resolves to policy-allowed model.
		autoOpt := Options{Home: home, Model: "auto"}
		autoKs := []Kickoff{{Path: "auto.md", Model: "auto", Files: []string{"internal/a.go"}, Text: "implement feature"}}
		if err := checkModels(context.Background(), &autoOpt, autoKs); err != nil {
			t.Fatalf("checkModels auto = %v, want nil", err)
		}
		if autoOpt.Model != "gemini-4-carbon-high" || autoKs[0].Model != "gemini-4-carbon-high" {
			t.Fatalf("auto picked opt=%q kickoff=%q, want gemini-4-carbon-high", autoOpt.Model, autoKs[0].Model)
		}
	})

	t.Run("allowed_models only blocks unlisted-by-allowlist concrete model", func(t *testing.T) {
		home := t.TempDir()
		pol := models.DefaultPolicy()
		pol.AllowedModels = []string{"gemini-4-*"}
		if err := models.SavePolicy(home, pol); err != nil {
			t.Fatalf("SavePolicy: %v", err)
		}
		opt := Options{Home: home, Model: "gemini-3.1-pro-low"}
		if err := checkModels(context.Background(), &opt, nil); !errors.Is(err, models.ErrPolicyBlocked) {
			t.Fatalf("checkModels not_allowed = %v, want ErrPolicyBlocked", err)
		}
	})

	t.Run("corrupt models-policy.json fails closed", func(t *testing.T) {
		home := t.TempDir()
		if err := os.MkdirAll(filepath.Join(home, harness.StateDir), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(home, harness.StateDir, "models-policy.json"), []byte("{corrupt"), 0o600); err != nil {
			t.Fatal(err)
		}
		opt := Options{Home: home, Model: "gemini-4-carbon-high"}
		if err := checkModels(context.Background(), &opt, nil); err == nil {
			t.Fatalf("checkModels with corrupt policy = nil, want error")
		}
		unpinnedOpt := Options{Home: home}
		if err := checkModels(context.Background(), &unpinnedOpt, nil); err == nil {
			t.Fatalf("checkModels unpinned with corrupt policy = nil, want error")
		}
	})

	t.Run("unpinned worker run fails closed under restrictive policy", func(t *testing.T) {
		home := t.TempDir()
		pol := models.DefaultPolicy()
		pol.AllowedModels = []string{"gemini-4-*"}
		if err := models.SavePolicy(home, pol); err != nil {
			t.Fatalf("SavePolicy: %v", err)
		}
		cases := []struct {
			name string
			opt  Options
			ks   []Kickoff
		}{
			{"no models at all", Options{Home: home}, []Kickoff{{Path: "k.md"}}},
			{"judge model auto without kickoff or opt model", Options{Home: home}, []Kickoff{{Path: "k.md", JudgeModel: "auto"}}},
			{"concrete judge model without kickoff or opt model", Options{Home: home}, []Kickoff{{Path: "k.md", JudgeModel: "gemini-4-carbon-high"}}},
			{"multi-kickoff batch with second kickoff unpinned", Options{Home: home}, []Kickoff{
				{Path: "k1.md", Model: "gemini-4-carbon-high"},
				{Path: "k2.md"},
			}},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				opt := tc.opt
				ks := append([]Kickoff(nil), tc.ks...)
				err := checkModels(context.Background(), &opt, ks)
				if !errors.Is(err, models.ErrPolicyBlocked) {
					t.Fatalf("checkModels(%s) = %v, want ErrPolicyBlocked", tc.name, err)
				}
			})
		}

		// Must-pass: option --model pins unpinned kickoffs under restrictive policy.
		pinnedOpt := Options{Home: home, Model: "gemini-4-carbon-high"}
		pinnedKs := []Kickoff{{Path: "k1.md", JudgeModel: "auto"}, {Path: "k2.md"}}
		if err := checkModels(context.Background(), &pinnedOpt, pinnedKs); err != nil {
			t.Fatalf("checkModels with pinned --model = %v, want nil", err)
		}
		// Must-pass: every kickoff pinned with allowed model passes without --model.
		allPinnedOpt := Options{Home: home}
		allPinnedKs := []Kickoff{
			{Path: "k1.md", Model: "gemini-4-carbon-high", JudgeModel: "auto"},
			{Path: "k2.md", Model: "gemini-4-carbon-high"},
		}
		if err := checkModels(context.Background(), &allPinnedOpt, allPinnedKs); err != nil {
			t.Fatalf("checkModels with all kickoffs pinned = %v, want nil", err)
		}
	})
}
