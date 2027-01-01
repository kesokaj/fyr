package gate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"go/parser"
	"go/token"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/kesokaj/fyr/internal/brain"
	"github.com/kesokaj/fyr/internal/harness"
	"github.com/kesokaj/fyr/internal/isolate"
	"github.com/kesokaj/fyr/internal/models"
	"github.com/kesokaj/fyr/internal/search"
)

func shSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func writeFakeGateAgy(t *testing.T, binDir, modelsText, usageText, verdictJSON string) string {
	t.Helper()
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	agyPath := filepath.Join(binDir, "agy")
	script := "#!/bin/sh\n" +
		"if [ \"$1\" = \"models\" ]; then\n" +
		"  printf '%s' " + shSingleQuote(modelsText) + "\n" +
		"  exit 0\n" +
		"fi\n" +
		"if [ \"$1\" = \"-p\" ] && [ \"$2\" = \"/usage\" ]; then\n" +
		"  printf '%s' " + shSingleQuote(usageText) + "\n" +
		"  exit 0\n" +
		"fi\n" +
		"if [ \"$1\" = \"-p\" ]; then\n" +
		"  case \"$*\" in *\"--output-format json\"*) ;; *) echo 'missing --output-format json' >&2; exit 40 ;; esac\n" +
		"  case \"$*\" in *--json-schema*) ;; *) echo 'missing --json-schema' >&2; exit 41 ;; esac\n" +
		"  case \"$*\" in *\"BEGIN DATA\"*) ;; *) echo 'missing BEGIN DATA fence' >&2; exit 42 ;; esac\n" +
		"  case \"$*\" in *\"Mul(a, b int)\"*) ;; *) echo 'missing diff' >&2; exit 43 ;; esac\n" +
		"  printf '%s\\n' " + shSingleQuote("{\"conversation_id\":\"c1\",\"status\":\"SUCCESS\",\"structured_output\":"+verdictJSON+"}") + "\n" +
		"  exit 0\n" +
		"fi\n" +
		"exit 1\n"
	if err := os.WriteFile(agyPath, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return agyPath
}

func TestGateJudgeCrossFamily(t *testing.T) {
	t.Parallel()
	realHome := t.TempDir()
	stageFakeJudgeAuth(t, realHome)
	ctx := context.Background()
	repo := initTestGoRepo(t)
	wt := addWorktreeBranch(t, repo, "feat-judge")
	writeFile(t, filepath.Join(wt, "pkg", "mul.go"), "package pkg\n\nfunc Mul(a, b int) int { return a * b }\n")
	runGit(t, wt, "add", "pkg/mul.go")
	runGit(t, wt, "commit", "-m", "add Mul")

	modelsText := "gemini-4-carbon-high\tGemini 4 Carbon (High)\n" +
		"claude-opus-5-5-high\tClaude Opus 5.5 (High)\n"
	healthyUsage := "Gemini Models\tWeekly Limit Remaining\t80%\tx\n" +
		"Gemini Models\tFive Hour Limit Remaining\t90%\tx\n" +
		"Claude and GPT models\tWeekly Limit Remaining\t50%\tx\n" +
		"Claude and GPT models\tFive Hour Limit Remaining\t70%\tx\n"

	t.Run("PASS with healthy cross-family Anthropic and RecordVerdict", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		binDir := filepath.Join(t.TempDir(), "bin")
		agyPath := writeFakeGateAgy(t, binDir, modelsText, healthyUsage, `{"verdict":"PASS","reason":"Mul matches spec"}`)

		var recorded []JudgeVerdictRecord
		const crit = "Mul returns a * b in pkg/mul.go"
		rep, err := Gate(ctx, GateOptions{
			Dir:           repo,
			Target:        wt,
			Home:          home,
			RealHome:      realHome,
			AgyPath:       agyPath,
			Lease:         []string{"pkg/**"},
			Judge:         crit,
			RecordVerdict: func(r JudgeVerdictRecord) error { recorded = append(recorded, r); return nil },
		})
		if err != nil || !rep.OK {
			t.Fatalf("Gate PASS failed: err=%v rep=%+v", err, rep)
		}
		if rep.JudgeModel != "claude-opus-5-5-high" || rep.JudgeVerdict != "PASS" || rep.JudgeFallback != "" {
			t.Errorf("unexpected judge report fields: %+v", rep)
		}
		if len(recorded) != 1 {
			t.Fatalf("expected 1 verdict record, got %d", len(recorded))
		}
		sum := sha256.Sum256([]byte(crit))
		wantHash := hex.EncodeToString(sum[:])
		rec := recorded[0]
		if rec.Model != "claude-opus-5-5-high" || rec.Verdict != "PASS" || rec.CriterionHash != wantHash || rec.TS <= 0 {
			t.Errorf("unexpected verdict record: %+v (want hash %s)", rec, wantHash)
		}
	})

	t.Run("FAIL records verdict and fails gate", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		binDir := filepath.Join(t.TempDir(), "bin")
		agyPath := writeFakeGateAgy(t, binDir, modelsText, healthyUsage, `{"verdict":"FAIL","reason":"overflow not handled"}`)

		var recorded []JudgeVerdictRecord
		rep, err := Gate(ctx, GateOptions{
			Dir:           repo,
			Target:        wt,
			Home:          home,
			RealHome:      realHome,
			AgyPath:       agyPath,
			Lease:         []string{"pkg/**"},
			Judge:         "Mul handles overflow",
			RecordVerdict: func(r JudgeVerdictRecord) error { recorded = append(recorded, r); return nil },
		})
		if !errors.Is(err, ErrFailed) || rep.OK {
			t.Fatalf("expected ErrFailed, got err=%v rep=%+v", err, rep)
		}
		if rep.JudgeModel != "claude-opus-5-5-high" || rep.JudgeVerdict != "FAIL" || !hasFinding(rep, "judge", "overflow not handled") {
			t.Errorf("expected judge finding and FAIL verdict, got %+v", rep)
		}
		if len(recorded) != 1 || recorded[0].Verdict != "FAIL" {
			t.Errorf("expected 1 FAIL verdict record, got %+v", recorded)
		}
	})

	t.Run("missing-pool refusal when agy models empty or agy absent", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		binDir := filepath.Join(t.TempDir(), "bin")
		agyPath := writeFakeGateAgy(t, binDir, "", healthyUsage, `{"verdict":"PASS","reason":"unused"}`)

		called := false
		_, err := Gate(ctx, GateOptions{
			Dir:           repo,
			Target:        wt,
			Home:          home,
			RealHome:      realHome,
			AgyPath:       agyPath,
			Lease:         []string{"pkg/**"},
			Judge:         "Mul exists",
			RecordVerdict: func(JudgeVerdictRecord) error { called = true; return nil },
		})
		if !errors.Is(err, ErrRefused) {
			t.Fatalf("empty agy models: expected ErrRefused, got %v", err)
		}
		if called {
			t.Errorf("RecordVerdict should not run on ErrRefused")
		}

		missingAgy := filepath.Join(t.TempDir(), "no-agy-here", "agy")
		if _, err := Gate(ctx, GateOptions{Dir: repo, Target: wt, Home: home, RealHome: realHome, AgyPath: missingAgy, Judge: "Mul exists"}); !errors.Is(err, ErrRefused) {
			t.Fatalf("missing agy binary: expected ErrRefused, got %v", err)
		}
	})

	t.Run("quota <30%/20% falls back to Gemini", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name, five, week string
		}{
			{"five hour < 30%", "25%", "50%"},
			{"weekly < 20%", "50%", "15%"},
		} {
			home := t.TempDir()
			binDir := filepath.Join(t.TempDir(), "bin")
			lowUsage := "Gemini Models\tWeekly Limit Remaining\t80%\tx\n" +
				"Gemini Models\tFive Hour Limit Remaining\t90%\tx\n" +
				"Claude and GPT models\tWeekly Limit Remaining\t" + tc.week + "\tx\n" +
				"Claude and GPT models\tFive Hour Limit Remaining\t" + tc.five + "\tx\n"
			agyPath := writeFakeGateAgy(t, binDir, modelsText, lowUsage, `{"verdict":"PASS","reason":"gemini fallback ok"}`)

			var recorded []JudgeVerdictRecord
			rep, err := Gate(ctx, GateOptions{
				Dir:           repo,
				Target:        wt,
				Home:          home,
				RealHome:      realHome,
				AgyPath:       agyPath,
				Lease:         []string{"pkg/**"},
				Judge:         "Mul exists",
				RecordVerdict: func(r JudgeVerdictRecord) error { recorded = append(recorded, r); return nil },
			})
			if err != nil || !rep.OK {
				t.Fatalf("%s: Gate failed: err=%v rep=%+v", tc.name, err, rep)
			}
			if rep.JudgeModel != "gemini-4-carbon-high" || rep.JudgeVerdict != "PASS" || !strings.Contains(rep.JudgeFallback, "Gemini") {
				t.Errorf("%s: expected Gemini fallback, got %+v", tc.name, rep)
			}
			if len(recorded) != 1 || recorded[0].Model != "gemini-4-carbon-high" || recorded[0].FallbackReason == "" {
				t.Errorf("%s: unexpected verdict record: %+v", tc.name, recorded)
			}
		}
	})

	t.Run("Land forwards judge options", func(t *testing.T) {
		t.Parallel()
		repoLand := initTestGoRepo(t)
		wtLand := filepath.Join(t.TempDir(), "wt-land-judge")
		runGit(t, repoLand, "worktree", "add", "-b", "branch-judge-land", wtLand, "main")
		writeFile(t, filepath.Join(wtLand, "sub.go"), "package main\n\nfunc Sub(a, b int) int { return a - b }\n")
		runGit(t, wtLand, "add", "sub.go")
		runGit(t, wtLand, "commit", "-m", "add Sub")
		runGit(t, repoLand, "worktree", "remove", wtLand)

		home := t.TempDir()
		var gotReq JudgeRequest
		var recorded []JudgeVerdictRecord
		lRep, err := Land(ctx, LandOptions{
			Dir:        repoLand,
			Branch:     "branch-judge-land",
			Home:       home,
			RealHome:   realHome,
			Lease:      []string{"sub.go"},
			Judge:      "Sub returns a - b",
			JudgeModel: "explicit-judge",
			JudgeRunner: func(_ context.Context, req JudgeRequest) (JudgeResult, error) {
				gotReq = req
				return JudgeResult{Model: req.ExplicitModel, Verdict: "PASS", Reason: "ok"}, nil
			},
			RecordVerdict: func(r JudgeVerdictRecord) error { recorded = append(recorded, r); return nil },
		})
		if err != nil || !lRep.OK || lRep.Gate == nil || lRep.Gate.JudgeVerdict != "PASS" {
			t.Fatalf("Land with judge failed: err=%v rep=%+v", err, lRep)
		}
		if gotReq.Criterion != "Sub returns a - b" || gotReq.ExplicitModel != "explicit-judge" || len(recorded) != 1 {
			t.Errorf("Land did not forward judge options: req=%+v recorded=%+v", gotReq, recorded)
		}
	})

	t.Run("nonzero exit with empty stdout surfaces stderr not empty judge response", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		binDir := filepath.Join(t.TempDir(), "bin")
		if err := os.MkdirAll(binDir, 0o755); err != nil {
			t.Fatal(err)
		}
		script := "#!/bin/sh\n" +
			"if [ \"$1\" = \"models\" ]; then\n" +
			"  printf '%s' " + shSingleQuote(modelsText) + "\n" +
			"  exit 0\n" +
			"fi\n" +
			"if [ \"$1\" = \"-p\" ] && [ \"$2\" = \"/usage\" ]; then\n" +
			"  printf '%s' " + shSingleQuote(healthyUsage) + "\n" +
			"  exit 0\n" +
			"fi\n" +
			"if [ \"$1\" = \"-p\" ]; then\n" +
			"  echo 'Error: --json-schema failed' >&2\n" +
			"  exit 1\n" +
			"fi\n" +
			"exit 1\n"
		agyPath := filepath.Join(binDir, "agy")
		if err := os.WriteFile(agyPath, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}

		rep, err := Gate(ctx, GateOptions{
			Dir:      repo,
			Target:   wt,
			Home:     home,
			RealHome: realHome,
			AgyPath:  agyPath,
			Lease:    []string{"pkg/**"},
			Judge:    "Mul exists",
		})
		if !errors.Is(err, ErrFailed) || rep.OK {
			t.Fatalf("expected ErrFailed, got err=%v rep=%+v", err, rep)
		}
		if rep.JudgeVerdict != "ERROR" {
			t.Errorf("expected JudgeVerdict ERROR on nonzero exit, got %+v", rep)
		}
		if !hasFinding(rep, "judge-infra", "Error: --json-schema failed") {
			t.Errorf("expected stderr message in judge-infra finding, got %+v", rep.Findings)
		}
		if hasFinding(rep, "judge-infra", "empty judge response") {
			t.Errorf("stderr should not be masked by empty judge response: %+v", rep.Findings)
		}
	})

	t.Run("stale verify.stamp on main notes head mismatch instead of ok=true", func(t *testing.T) {
		t.Parallel()
		repo2 := initTestGoRepo(t)
		wt2 := addWorktreeBranch(t, repo2, "feat-stale-stamp")
		writeFile(t, filepath.Join(wt2, "pkg", "mul.go"), "package pkg\n\nfunc Mul(a, b int) int { return a * b }\n")
		runGit(t, wt2, "add", "pkg/mul.go")
		runGit(t, wt2, "commit", "-m", "add Mul")

		mainHead := runGit(t, repo2, "rev-parse", "HEAD")
		wtHead := runGit(t, wt2, "rev-parse", "HEAD")
		if mainHead == "" || wtHead == "" || mainHead == wtHead {
			t.Fatalf("expected distinct heads, main=%q wt=%q", mainHead, wtHead)
		}
		if _, err := WriteStamp(repo2, Stamp{
			TreeSHA256: "deadbeef",
			UpdatedAt:  "2026-11-19T00:00:00Z",
			Branch:     "main",
			Head:       mainHead,
			OK:         true,
		}); err != nil {
			t.Fatalf("WriteStamp: %v", err)
		}

		home := t.TempDir()
		binDir := filepath.Join(t.TempDir(), "bin")
		if err := os.MkdirAll(binDir, 0o755); err != nil {
			t.Fatal(err)
		}
		wantNote := "verify.stamp: missing for head " + wtHead + " (found stamp for head=" + mainHead + " ok=true)"
		script := "#!/bin/sh\n" +
			"if [ \"$1\" = \"models\" ]; then\n" +
			"  printf '%s' " + shSingleQuote(modelsText) + "\n" +
			"  exit 0\n" +
			"fi\n" +
			"if [ \"$1\" = \"-p\" ] && [ \"$2\" = \"/usage\" ]; then\n" +
			"  printf '%s' " + shSingleQuote(healthyUsage) + "\n" +
			"  exit 0\n" +
			"fi\n" +
			"if [ \"$1\" = \"-p\" ]; then\n" +
			"  case \"$2\" in *\"" + wantNote + "\"*) ;; *) echo 'missing head-mismatch note in prompt' >&2; exit 44 ;; esac\n" +
			"  case \"$2\" in *\"ok=true treeSha256=\"*) echo 'stale main stamp reported as ok=true' >&2; exit 45 ;; esac\n" +
			"  printf '%s\\n' " + shSingleQuote(`{"conversation_id":"c1","status":"SUCCESS","structured_output":{"verdict":"PASS","reason":"checked"}}`) + "\n" +
			"  exit 0\n" +
			"fi\n" +
			"exit 1\n"
		agyPath := filepath.Join(binDir, "agy")
		if err := os.WriteFile(agyPath, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}

		rep, err := Gate(ctx, GateOptions{
			Dir:      repo2,
			Target:   wt2,
			Home:     home,
			RealHome: realHome,
			AgyPath:  agyPath,
			Lease:    []string{"pkg/**"},
			Judge:    "Mul returns a * b",
		})
		if err != nil || !rep.OK {
			t.Fatalf("Gate with stale main stamp failed: err=%v rep=%+v", err, rep)
		}

		var gotReq JudgeRequest
		rep2, err := Gate(ctx, GateOptions{
			Dir:      repo2,
			Target:   wt2,
			Home:     home,
			RealHome: realHome,
			AgyPath:  agyPath,
			Lease:    []string{"pkg/**"},
			Judge:    "Mul returns a * b",
			JudgeRunner: func(_ context.Context, req JudgeRequest) (JudgeResult, error) {
				gotReq = req
				return JudgeResult{Model: "claude-opus-5-5-high", Verdict: "PASS", Reason: "ok"}, nil
			},
		})
		if err != nil || !rep2.OK {
			t.Fatalf("Gate JudgeRunner failed: err=%v rep=%+v", err, rep2)
		}
		prompt, _, err := buildGateJudgePrompt(gotReq)
		if err != nil {
			t.Fatalf("buildGateJudgePrompt: %v", err)
		}
		const wantToolClause = "Do NOT call any filesystem, shell, or network tools (only the structured-output finish tool if provided); judge strictly from the BEGIN DATA blocks provided below."
		if gotReq.StampSummary != wantNote || !strings.Contains(prompt, wantToolClause) || !strings.Contains(prompt, wantNote) || strings.Contains(prompt, "ok=true treeSha256=") {
			t.Fatalf("verify-stamp fence leaked stale main stamp as ok=true: summary=%q prompt=%s", gotReq.StampSummary, prompt)
		}
	})

	t.Run("denied_actions envelope surfaces disallowed tool and stderr", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		binDir := filepath.Join(t.TempDir(), "bin")
		if err := os.MkdirAll(binDir, 0o755); err != nil {
			t.Fatal(err)
		}
		deniedEnv := `{"conversation_id":"c5","status":"SUCCESS","response":"","denied_actions":[{"action":"command","display_name":"Bash"}]}`
		script := "#!/bin/sh\n" +
			"if [ \"$1\" = \"models\" ]; then\n" +
			"  printf '%s' " + shSingleQuote(modelsText) + "\n" +
			"  exit 0\n" +
			"fi\n" +
			"if [ \"$1\" = \"-p\" ] && [ \"$2\" = \"/usage\" ]; then\n" +
			"  printf '%s' " + shSingleQuote(healthyUsage) + "\n" +
			"  exit 0\n" +
			"fi\n" +
			"if [ \"$1\" = \"-p\" ]; then\n" +
			"  echo 'jetski: no output produced — tool permission denied' >&2\n" +
			"  printf '%s\\n' " + shSingleQuote(deniedEnv) + "\n" +
			"  exit 0\n" +
			"fi\n" +
			"exit 1\n"
		agyPath := filepath.Join(binDir, "agy")
		if err := os.WriteFile(agyPath, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}

		rep, err := Gate(ctx, GateOptions{
			Dir:      repo,
			Target:   wt,
			Home:     home,
			RealHome: realHome,
			AgyPath:  agyPath,
			Lease:    []string{"pkg/**"},
			Judge:    "Mul exists",
		})
		if !errors.Is(err, ErrFailed) || rep.OK {
			t.Fatalf("expected ErrFailed, got err=%v rep=%+v", err, rep)
		}
		if !hasFinding(rep, "judge", "judge attempted disallowed tool action(s): Bash") {
			t.Errorf("expected denied tool action error in judge finding, got %+v", rep.Findings)
		}
		if !hasFinding(rep, "judge", "jetski: no output produced") {
			t.Errorf("expected stderr message alongside parse error in judge finding, got %+v", rep.Findings)
		}
	})
}

func TestGatePackageDeps(t *testing.T) {
	t.Parallel()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".go") {
			continue
		}
		f, err := parser.ParseFile(fset, e.Name(), nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s: %v", e.Name(), err)
		}
		for _, imp := range f.Imports {
			p := strings.Trim(imp.Path.Value, `"`)
			if p == "modernc.org/sqlite" || strings.Contains(p, "internal/metrics") {
				t.Errorf("%s imports forbidden package %q", e.Name(), p)
			}
		}
	}
}

func TestGateJudgeTruncationAndHomeValidation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := initTestGoRepo(t)
	wt := addWorktreeBranch(t, repo, "feat-judge-big")

	var big strings.Builder
	for i := range 1800 {
		big.WriteString("line-€€€-🚀-0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef\n")
		_ = i
	}
	writeFile(t, filepath.Join(wt, "big.txt"), big.String())
	writeFile(t, filepath.Join(wt, "z_tail.txt"), "tail file beyond 96 KiB\n")
	runGit(t, wt, "add", "big.txt", "z_tail.txt")
	runGit(t, wt, "commit", "-m", "add >140 KiB utf8 diff")

	t.Run("empty Home returns ErrRefused without reading HOME env (IN90)", func(t *testing.T) {
		t.Parallel()
		decoyHome := t.TempDir()
		_, err := Gate(ctx, GateOptions{
			Dir:      repo,
			Target:   wt,
			RealHome: decoyHome,
			Env: func(k string) string {
				if k == "HOME" {
					return decoyHome
				}
				return ""
			},
			MaxLines:   5000,
			Judge:      "big diff ok",
			JudgeModel: "explicit-judge",
			JudgeRunner: func(_ context.Context, _ JudgeRequest) (JudgeResult, error) {
				t.Fatal("JudgeRunner should not run when Home is empty")
				return JudgeResult{}, nil
			},
		})
		if !errors.Is(err, ErrRefused) {
			t.Fatalf("expected ErrRefused for empty Home, got %v", err)
		}
	})

	t.Run("refuses >140 KiB diff at preflight before JudgeExecFunc or RecordVerdict", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		binDir := filepath.Join(t.TempDir(), "bin")
		agyPath := writeFakeGateAgy(t, binDir, "claude-opus-5-5-high\tClaude\n", "", `{"verdict":"PASS","reason":"ok"}`)

		verdicts := 0
		_, err := Gate(ctx, GateOptions{
			Dir:        repo,
			Target:     wt,
			Home:       home,
			RealHome:   t.TempDir(),
			AgyPath:    agyPath,
			MaxLines:   5000,
			Judge:      "big diff ok",
			JudgeModel: "explicit-judge",
			RecordVerdict: func(JudgeVerdictRecord) error {
				verdicts++
				return nil
			},
		})
		if !errors.Is(err, ErrRefused) || errors.Is(err, isolate.ErrNoAuthToken) {
			t.Fatalf("expected ErrRefused for >140 KiB diff before JudgeExecFunc, got %v", err)
		}
		msg := err.Error()
		if !strings.Contains(msg, "96 KiB") || !strings.Contains(msg, "split") || !strings.Contains(msg, "review") {
			t.Fatalf("expected actionable 96 KiB split/review refusal, got %q", msg)
		}
		if verdicts != 0 {
			t.Fatalf("RecordVerdict called %d times, want 0", verdicts)
		}
	})

	t.Run("small diff leaves DiffTruncated false and oversized criterion refuses before JudgeExecFunc", func(t *testing.T) {
		t.Parallel()
		repoSmall := initTestGoRepo(t)
		wtSmall := addWorktreeBranch(t, repoSmall, "feat-judge-small")
		writeFile(t, filepath.Join(wtSmall, "pkg", "small.go"), "package pkg\n")
		runGit(t, wtSmall, "add", "pkg/small.go")
		runGit(t, wtSmall, "commit", "-m", "small")

		home := t.TempDir()
		realHome := t.TempDir()
		stageFakeJudgeAuth(t, realHome)
		agyPath := writeFakeIntentAgy(t, "claude-opus-5-5-high\tClaude\n", "", `{"conversation_id":"c1","status":"SUCCESS","structured_output":{"verdict":"PASS","reason":"ok"}}`)

		rep, err := Gate(ctx, GateOptions{
			Dir:        repoSmall,
			Target:     wtSmall,
			Home:       home,
			RealHome:   realHome,
			AgyPath:    agyPath,
			Judge:      "small ok",
			JudgeModel: "explicit-judge",
		})
		if err != nil || !rep.OK || rep.DiffTruncated || rep.JudgeVerdict != "PASS" {
			t.Fatalf("small diff failed: err=%v rep=%+v", err, rep)
		}

		_, err = Gate(ctx, GateOptions{
			Dir:        repoSmall,
			Target:     wtSmall,
			Home:       home,
			RealHome:   t.TempDir(),
			AgyPath:    agyPath,
			Judge:      strings.Repeat("c", maxGateJudgePromptBytes),
			JudgeModel: "explicit-judge",
		})
		if !errors.Is(err, ErrRefused) || errors.Is(err, isolate.ErrNoAuthToken) {
			t.Fatalf("expected ErrRefused before JudgeExecFunc on oversized prompt, err=%v", err)
		}
	})

	t.Run("truncateUTF8Newline aligns multi-byte runes and newlines", func(t *testing.T) {
		t.Parallel()
		raw := []byte("alpha\n€€🚀\nomega\n")
		// Cut inside the 4-byte 🚀 rune (starts at index 12: "alpha\n" (6) + "€€" (6) = 12).
		got := truncateUTF8Newline(raw, 14)
		if !utf8.Valid(got) || string(got) != "alpha\n" {
			t.Fatalf("truncateUTF8Newline(14) = %q (valid=%v), want %q", got, utf8.Valid(got), "alpha\n")
		}
		// Single-line multi-byte input falls back to rune boundary without newline.
		single := []byte("abc€🚀")
		gotSingle := truncateUTF8Newline(single, 8)
		if !utf8.Valid(gotSingle) || string(gotSingle) != "abc€" {
			t.Fatalf("truncateUTF8Newline(single, 8) = %q, want %q", gotSingle, "abc€")
		}
		// firstLineCompact aligns multi-byte UTF-8 truncation without splitting runes.
		gotCompact := firstLineCompact("abc€🚀\nsecond line", 8)
		if !utf8.ValidString(gotCompact) || gotCompact != "abc€..." {
			t.Fatalf("firstLineCompact = %q (valid=%v), want %q", gotCompact, utf8.ValidString(gotCompact), "abc€...")
		}
	})
}

func makeExactDiffWorktree(t *testing.T, repo, branch string, targetDiffBytes int) string {
	t.Helper()
	ctx := context.Background()
	wt := addWorktreeBranch(t, repo, branch)
	// Measure git diff header overhead with a single 1-line payload, then pad to exact targetDiffBytes.
	writeFile(t, filepath.Join(wt, "payload.txt"), "x\n")
	runGit(t, wt, "add", "payload.txt")
	runGit(t, wt, "commit", "-m", "probe diff overhead")
	probe, err := gitBytes(ctx, repo, "diff", "--no-color", "--no-ext-diff", "main.."+branch)
	if err != nil {
		t.Fatalf("probe diff: %v", err)
	}
	overhead := len(probe) - len("+x\n")
	rem := targetDiffBytes - overhead
	if rem < 10 {
		t.Fatalf("targetDiffBytes=%d too small for overhead=%d", targetDiffBytes, overhead)
	}
	var b strings.Builder
	const lineBodyLen = 100
	// Each full line adds '+' + lineBodyLen + '\n' = 102 bytes to git diff output.
	for rem > lineBodyLen+2 {
		b.WriteString(strings.Repeat("a", lineBodyLen))
		b.WriteByte('\n')
		rem -= lineBodyLen + 2
	}
	if rem >= 2 {
		b.WriteString(strings.Repeat("b", rem-2))
		b.WriteByte('\n')
	}
	writeFile(t, filepath.Join(wt, "payload.txt"), b.String())
	runGit(t, wt, "add", "payload.txt")
	runGit(t, wt, "commit", "--amend", "-m", "exact diff size")
	got, err := gitBytes(ctx, repo, "diff", "--no-color", "--no-ext-diff", "main.."+branch)
	if err != nil {
		t.Fatalf("measure diff: %v", err)
	}
	// Account for digit-width change in @@ -0,0 +1,N @@ header if line count shifted.
	if delta := len(got) - targetDiffBytes; delta != 0 {
		content := b.String()
		if delta > 0 {
			content = content[:len(content)-delta-1] + "\n"
		} else {
			content = content[:len(content)-1] + strings.Repeat("c", -delta) + "\n"
		}
		writeFile(t, filepath.Join(wt, "payload.txt"), content)
		runGit(t, wt, "add", "payload.txt")
		runGit(t, wt, "commit", "--amend", "-m", "exact diff size adjusted")
		got, err = gitBytes(ctx, repo, "diff", "--no-color", "--no-ext-diff", "main.."+branch)
		if err != nil {
			t.Fatalf("remeasure diff: %v", err)
		}
	}
	if len(got) != targetDiffBytes {
		t.Fatalf("constructed diff len=%d, want exact %d", len(got), targetDiffBytes)
	}
	return wt
}

func TestGateJudgeOversizedDiffPreflight(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("diff over 96 KiB refuses before JudgeRunner, isolate.JudgeExecFunc, and RecordVerdict", func(t *testing.T) {
		t.Parallel()
		repo := initTestGoRepo(t)
		home := t.TempDir()
		agyPath := writeFakeGateAgy(t, filepath.Join(t.TempDir(), "bin"), "claude-opus-5-5-high\tClaude\n", "", `{"verdict":"PASS","reason":"ok"}`)
		wtOver := makeExactDiffWorktree(t, repo, "feat-diff-over", maxGateJudgeDiffBytes+1)

		runnerCalls, verdictCalls := 0, 0
		_, err := Gate(ctx, GateOptions{
			Dir: repo, Target: wtOver, Home: home, RealHome: t.TempDir(), AgyPath: agyPath, MaxLines: 5000,
			Judge: "check oversized", JudgeModel: "explicit-judge",
			JudgeRunner: func(_ context.Context, _ JudgeRequest) (JudgeResult, error) {
				runnerCalls++
				return JudgeResult{Verdict: "PASS", Reason: "ok"}, nil
			},
			RecordVerdict: func(JudgeVerdictRecord) error {
				verdictCalls++
				return nil
			},
		})
		if !errors.Is(err, ErrRefused) {
			t.Fatalf("JudgeRunner path: expected ErrRefused, got %v", err)
		}
		msg := err.Error()
		if !strings.Contains(msg, "96 KiB") || !strings.Contains(msg, "split") || !strings.Contains(msg, "review") {
			t.Fatalf("unexpected refusal message %q", msg)
		}
		if runnerCalls != 0 || verdictCalls != 0 {
			t.Fatalf("expected 0 runner/verdict calls, got runner=%d verdict=%d", runnerCalls, verdictCalls)
		}

		// Also verify default isolate.JudgeExecFunc path without custom JudgeRunner.
		_, err = Gate(ctx, GateOptions{
			Dir: repo, Target: wtOver, Home: home, RealHome: t.TempDir(), AgyPath: agyPath, MaxLines: 5000,
			Judge: "check oversized default", JudgeModel: "explicit-judge",
			RecordVerdict: func(JudgeVerdictRecord) error {
				verdictCalls++
				return nil
			},
		})
		if !errors.Is(err, ErrRefused) || errors.Is(err, isolate.ErrNoAuthToken) || verdictCalls != 0 {
			t.Fatalf("default isolate path: err=%v verdictCalls=%d", err, verdictCalls)
		}
	})

	t.Run("diff exactly 96 KiB succeeds normally", func(t *testing.T) {
		t.Parallel()
		repo := initTestGoRepo(t)
		home := t.TempDir()
		agyPath := writeFakeGateAgy(t, filepath.Join(t.TempDir(), "bin"), "claude-opus-5-5-high\tClaude\n", "", `{"verdict":"PASS","reason":"ok"}`)
		wtExact := makeExactDiffWorktree(t, repo, "feat-diff-exact", maxGateJudgeDiffBytes)
		runnerCalls, verdictCalls := 0, 0
		rep, err := Gate(ctx, GateOptions{
			Dir: repo, Target: wtExact, Home: home, RealHome: t.TempDir(), AgyPath: agyPath, MaxLines: 5000,
			Judge: "check exact 96 KiB", JudgeModel: "explicit-judge",
			JudgeRunner: func(_ context.Context, req JudgeRequest) (JudgeResult, error) {
				runnerCalls++
				if len(req.Diff) != maxGateJudgeDiffBytes || req.DiffTruncated {
					t.Errorf("unexpected req diff len=%d truncated=%v", len(req.Diff), req.DiffTruncated)
				}
				return JudgeResult{Verdict: "PASS", Reason: "ok"}, nil
			},
			RecordVerdict: func(JudgeVerdictRecord) error {
				verdictCalls++
				return nil
			},
		})
		if err != nil || !rep.OK || rep.DiffTruncated {
			t.Fatalf("exact 96 KiB diff failed: err=%v rep=%+v", err, rep)
		}
		if runnerCalls != 1 || verdictCalls != 1 {
			t.Fatalf("exact 96 KiB calls: runner=%d verdict=%d, want 1/1", runnerCalls, verdictCalls)
		}
	})
}

func TestGateJudgeOversizedDiffRefusesBeforeModelResolution(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := initTestGoRepo(t)
	wtOver := makeExactDiffWorktree(t, repo, "feat-diff-over-preflight", maxGateJudgeDiffBytes+1)
	tgt, err := resolveGateTarget(ctx, GateOptions{Dir: repo, Target: wtOver})
	if err != nil {
		t.Fatalf("resolveGateTarget: %v", err)
	}

	home := t.TempDir()
	binDir := filepath.Join(t.TempDir(), "bin")
	marker := filepath.Join(t.TempDir(), "agy.called")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	agyPath := filepath.Join(binDir, "agy")
	script := "#!/bin/sh\necho called > " + shSingleQuote(marker) + "\nexit 99\n"
	if err := os.WriteFile(agyPath, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	_, err = EvaluateJudge(ctx, GateOptions{
		Dir: repo, Target: wtOver, Home: home, RealHome: t.TempDir(), AgyPath: agyPath, Judge: "check oversized before pool lookup",
	}, tgt)
	if !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "96 KiB") {
		t.Fatalf("expected 96 KiB ErrRefused before model resolution, got %v", err)
	}
	if _, statErr := os.Stat(marker); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("agy was invoked before >96 KiB diff refusal (stat err=%v)", statErr)
	}
	modelsPath := filepath.Join(home, harness.StateDir, "models.json")
	if _, statErr := os.Stat(modelsPath); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("models.json was written before >96 KiB diff refusal (stat err=%v)", statErr)
	}
}

func stageFakeJudgeAuth(t *testing.T, realHome string) string {
	t.Helper()
	p := filepath.Join(realHome, filepath.FromSlash(isolate.TokenRel))
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("fake-auth-fixture\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestV910GateRelayIsolateAndWorkflows(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := initTestGoRepo(t)
	wt := addWorktreeBranch(t, repo, "feat-v910-gate")
	writeFile(t, filepath.Join(wt, "pkg", "v910.go"), "package pkg\n\nfunc V910() int { return 910 }\n")
	runGit(t, wt, "add", "pkg/v910.go")
	runGit(t, wt, "commit", "-m", "add V910")

	t.Run("F-030 missing auth fails fast with ErrRefused and zero verdict rows", func(t *testing.T) {
		t.Parallel()
		realHome := t.TempDir()
		home := t.TempDir()
		binDir := filepath.Join(t.TempDir(), "bin")
		marker := filepath.Join(t.TempDir(), "agy-spawned")
		if err := os.MkdirAll(binDir, 0o755); err != nil {
			t.Fatal(err)
		}
		modelsText := "claude-opus-5-5-high\tClaude Opus 5.5 (High)\n"
		script := "#!/bin/sh\n" +
			"if [ \"$1\" = \"models\" ]; then printf '%s' " + shSingleQuote(modelsText) + "; exit 0; fi\n" +
			"if [ \"$1\" = \"-p\" ] && [ \"$2\" = \"/usage\" ]; then printf 'Claude and GPT models\\tWeekly Limit Remaining\\t50%%\\tx\\nClaude and GPT models\\tFive Hour Limit Remaining\\t70%%\\tx\\n'; exit 0; fi\n" +
			"echo ran > " + shSingleQuote(marker) + "\nsleep 10\n"
		agyPath := filepath.Join(binDir, "agy")
		if err := os.WriteFile(agyPath, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}

		var recorded []JudgeVerdictRecord
		start := time.Now()
		_, err := Gate(ctx, GateOptions{
			Dir:           repo,
			Target:        wt,
			Home:          home,
			RealHome:      realHome,
			AgyPath:       agyPath,
			Lease:         []string{"pkg/**"},
			Judge:         "V910 returns 910",
			JudgeModel:    "claude-opus-5-5-high",
			RecordVerdict: func(r JudgeVerdictRecord) error { recorded = append(recorded, r); return nil },
		})
		elapsed := time.Since(start)
		if !errors.Is(err, ErrRefused) || !errors.Is(err, isolate.ErrNoAuthToken) {
			t.Fatalf("missing auth err = %v, want ErrRefused wrapping isolate.ErrNoAuthToken", err)
		}
		if elapsed >= time.Second {
			t.Fatalf("missing auth took %s, want < 1s", elapsed)
		}
		if len(recorded) != 0 {
			t.Fatalf("missing auth wrote %d bogus verdict rows: %+v", len(recorded), recorded)
		}
		if _, statErr := os.Stat(marker); !os.IsNotExist(statErr) {
			t.Fatalf("agy was spawned despite missing auth")
		}

		// Symlinked auth file in explicit RealHome must also fail fast with ErrRefused and zero verdict rows.
		symHome := t.TempDir()
		realTarget := filepath.Join(t.TempDir(), "real-auth")
		writeFile(t, realTarget, "fake-auth-fixture\n")
		symAuth := filepath.Join(symHome, filepath.FromSlash(isolate.TokenRel))
		if err := os.MkdirAll(filepath.Dir(symAuth), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(realTarget, symAuth); err != nil {
			t.Fatal(err)
		}
		_, err = Gate(ctx, GateOptions{
			Dir:           repo,
			Target:        wt,
			Home:          t.TempDir(),
			RealHome:      symHome,
			AgyPath:       agyPath,
			Lease:         []string{"pkg/**"},
			Judge:         "V910 returns 910",
			JudgeModel:    "claude-opus-5-5-high",
			RecordVerdict: func(r JudgeVerdictRecord) error { recorded = append(recorded, r); return nil },
		})
		if !errors.Is(err, ErrRefused) || !errors.Is(err, isolate.ErrNoAuthToken) || len(recorded) != 0 {
			t.Fatalf("symlink auth err=%v recorded=%d, want ErrRefused+ErrNoAuthToken and 0 rows", err, len(recorded))
		}
	})

	t.Run("F-030 explicit RealHome threads into isolate.JudgeExecOptions and passes with regular auth", func(t *testing.T) {
		t.Parallel()
		decoyHome := t.TempDir()
		explicitReal := t.TempDir()
		stageFakeJudgeAuth(t, explicitReal)
		home := t.TempDir()
		binDir := filepath.Join(t.TempDir(), "bin")
		modelsText := "claude-opus-5-5-high\tClaude Opus 5.5 (High)\n"
		usageText := "Claude and GPT models\tWeekly Limit Remaining\t50%\tx\nClaude and GPT models\tFive Hour Limit Remaining\t70%\tx\n"
		script := "#!/bin/sh\n" +
			"if [ \"$1\" = \"models\" ]; then printf '%s' " + shSingleQuote(modelsText) + "; exit 0; fi\n" +
			"if [ \"$1\" = \"-p\" ] && [ \"$2\" = \"/usage\" ]; then printf '%s' " + shSingleQuote(usageText) + "; exit 0; fi\n" +
			"printf '{\"conversation_id\":\"c-v910\",\"status\":\"SUCCESS\",\"structured_output\":{\"verdict\":\"PASS\",\"reason\":\"real home ok\"}}\\n'\n"
		if err := os.MkdirAll(binDir, 0o755); err != nil {
			t.Fatal(err)
		}
		agyPath := filepath.Join(binDir, "agy")
		if err := os.WriteFile(agyPath, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}

		var recorded []JudgeVerdictRecord
		rep, err := Gate(ctx, GateOptions{
			Dir:      repo,
			Target:   wt,
			Home:     home,
			RealHome: explicitReal,
			AgyPath:  agyPath,
			Env: func(k string) string {
				if k == "HOME" {
					return decoyHome
				}
				return ""
			},
			Lease:           []string{"pkg/**"},
			Judge:           "V910 returns 910",
			JudgeModel:      "claude-opus-5-5-high",
			WorkerModel:     "gemini-4-carbon-high",
			WorkerSessionID: "sess-v910",
			RecordVerdict:   func(r JudgeVerdictRecord) error { recorded = append(recorded, r); return nil },
		})
		if err != nil || !rep.OK || rep.JudgeVerdict != "PASS" {
			t.Fatalf("Gate with explicit RealHome failed: err=%v rep=%+v", err, rep)
		}
		if len(recorded) != 1 || recorded[0].WorkerModel != "gemini-4-carbon-high" || recorded[0].WorkerSessionID != "sess-v910" {
			t.Fatalf("unexpected recorded attribution: %+v", recorded)
		}
	})

	t.Run("F-033 LandReport.Detail populated on gate, verify, conflict, and refusal failures", func(t *testing.T) {
		t.Parallel()
		landRepo := initTestGoRepo(t)
		home := t.TempDir()

		// 1. Gate finding failure populates Detail.
		wtGate := filepath.Join(t.TempDir(), "wt-gate-fail")
		runGit(t, landRepo, "worktree", "add", "-b", "br-gate-fail", wtGate, "main")
		writeFile(t, filepath.Join(wtGate, "outside.go"), "package main\nfunc Out() {}\n")
		runGit(t, wtGate, "add", "outside.go")
		runGit(t, wtGate, "commit", "-m", "outside")
		runGit(t, landRepo, "worktree", "remove", wtGate)
		lRep, err := Land(ctx, LandOptions{Dir: landRepo, Branch: "br-gate-fail", Home: home, Lease: []string{"pkg/**"}})
		if !errors.Is(err, ErrFailed) || !strings.Contains(lRep.Detail, "[lease]") || !strings.Contains(lRep.Detail, "outside.go") {
			t.Fatalf("gate failure Detail = %q (err=%v), want [lease] outside.go", lRep.Detail, err)
		}

		// 2. Verify failing step populates Detail with step name and detail.
		wtVer := filepath.Join(t.TempDir(), "wt-ver-fail")
		runGit(t, landRepo, "worktree", "add", "-b", "br-ver-fail", wtVer, "main")
		writeFile(t, filepath.Join(wtVer, "bad_test.go"), "package main\n\nimport \"testing\"\n\nfunc TestBadV910(t *testing.T) { t.Fatal(\"v910 boom\") }\n")
		runGit(t, wtVer, "add", "bad_test.go")
		runGit(t, wtVer, "commit", "-m", "broken test")
		runGit(t, landRepo, "worktree", "remove", wtVer)
		lRep, err = Land(ctx, LandOptions{Dir: landRepo, Branch: "br-ver-fail", Home: home})
		if !errors.Is(err, ErrFailed) || !strings.Contains(lRep.Detail, "verify go-test failed") {
			t.Fatalf("verify failure Detail = %q (err=%v), want verify go-test failed", lRep.Detail, err)
		}

		// 3. Merge conflict populates Detail.
		wtConf := filepath.Join(t.TempDir(), "wt-conflict")
		runGit(t, landRepo, "worktree", "add", "-b", "br-conflict", wtConf, "main")
		writeFile(t, filepath.Join(wtConf, "main.go"), "package main\n\nfunc main() { println(\"branch\") }\n")
		runGit(t, wtConf, "add", "main.go")
		runGit(t, wtConf, "commit", "-m", "branch edit")
		runGit(t, landRepo, "worktree", "remove", wtConf)
		writeFile(t, filepath.Join(landRepo, "main.go"), "package main\n\nfunc main() { println(\"main\") }\n")
		runGit(t, landRepo, "add", "main.go")
		runGit(t, landRepo, "commit", "-m", "main edit")
		lRep, err = Land(ctx, LandOptions{Dir: landRepo, Branch: "br-conflict", Home: home})
		if !errors.Is(err, ErrFailed) || !strings.Contains(lRep.Detail, "squash merge failed") {
			t.Fatalf("merge conflict Detail = %q (err=%v), want squash merge failed", lRep.Detail, err)
		}

		// 4. Dirty main refusal populates Detail.
		writeFile(t, filepath.Join(landRepo, "dirty.txt"), "uncommitted\n")
		lRep, err = Land(ctx, LandOptions{Dir: landRepo, Branch: "br-conflict", Home: home})
		if !errors.Is(err, ErrRefused) || !strings.Contains(lRep.Detail, "dirty") {
			t.Fatalf("dirty main Detail = %q (err=%v), want dirty refusal", lRep.Detail, err)
		}
		_ = os.Remove(filepath.Join(landRepo, "dirty.txt"))
	})

	t.Run("F-033 lease refuses patterns matching .agents/trail.jsonl while allowing safe globs", func(t *testing.T) {
		t.Parallel()
		for _, bad := range []string{
			".agents/trail.jsonl",
			"./.agents/trail.jsonl",
			".agents/trail.*",
			".agents/*",
			".agents/**",
			".agents",
			".agents/",
			"**",
			"**/*.jsonl",
		} {
			if _, err := ParseLease("Files: " + bad); !errors.Is(err, ErrRefused) {
				t.Errorf("ParseLease(%q) err = %v, want ErrRefused", bad, err)
			}
			if _, err := Gate(ctx, GateOptions{Dir: repo, Target: wt, Lease: []string{bad}}); !errors.Is(err, ErrRefused) {
				t.Errorf("Gate(Lease=%q) err = %v, want ErrRefused", bad, err)
			}
		}
		for _, okPat := range []string{"docs/**", "*.go", ".agents/rules/**", ".agents/eval/**", "pkg/**"} {
			if got, err := ParseLease("Files: " + okPat); err != nil || len(got) != 1 {
				t.Errorf("ParseLease(%q) = %v, err=%v; want allowed", okPat, got, err)
			}
		}
	})
}

func TestGateJudgeWorkerModelCallerCrossSubfamily(t *testing.T) {
	t.Parallel()
	realHome := t.TempDir()
	stageFakeJudgeAuth(t, realHome)
	ctx := context.Background()
	repo := initTestGoRepo(t)
	wt := addWorktreeBranch(t, repo, "feat-subfamily-judge")
	writeFile(t, filepath.Join(wt, "pkg", "mul.go"), "package pkg\n\nfunc Mul(a, b int) int { return a * b }\n")
	runGit(t, wt, "add", "pkg/mul.go")
	runGit(t, wt, "commit", "-m", "add Mul")

	home := t.TempDir()
	pol := models.DefaultPolicy()
	pol.DiversityMode = "cross_subfamily"
	pol.DisabledFamilies = []string{"anthropic"}
	if err := models.SavePolicy(home, pol); err != nil {
		t.Fatalf("SavePolicy: %v", err)
	}
	modelsText := "gemini-4-carbon-high\tGemini 4 Carbon (High)\n" +
		"gemini-4-argon-high\tGemini 4 Argon (High)\n" +
		"claude-opus-5-5-high\tClaude Opus 5.5 (High)\n"
	usageText := "Gemini Models\tWeekly Limit Remaining\t80%\tx\nGemini Models\tFive Hour Limit Remaining\t90%\tx\n"
	binDir := filepath.Join(t.TempDir(), "bin")
	agyPath := writeFakeGateAgy(t, binDir, modelsText, usageText, `{"verdict":"PASS","reason":"ok"}`)

	rep1, err := Gate(ctx, GateOptions{
		Dir: repo, Target: wt, Home: home, RealHome: realHome, AgyPath: agyPath, Lease: []string{"pkg/**"},
		Judge: "Mul returns a*b", WorkerModel: "gemini-4-carbon-high",
	})
	if err != nil || rep1.JudgeModel != "gemini-4-argon-high" {
		t.Fatalf("carbon worker -> judge = (%q, %v), want gemini-4-argon-high", rep1.JudgeModel, err)
	}

	rep2, err := Gate(ctx, GateOptions{
		Dir: repo, Target: wt, Home: home, RealHome: realHome, AgyPath: agyPath,
		Env: func(k string) string {
			if k == "FYR_WORKER_MODEL" {
				return "gemini-4-argon-high"
			}
			return ""
		},
		Lease: []string{"pkg/**"},
		Judge: "Mul returns a*b",
	})
	if err != nil || rep2.JudgeModel != "gemini-4-carbon-high" {
		t.Fatalf("FYR_WORKER_MODEL=argon -> judge = (%q, %v), want gemini-4-carbon-high", rep2.JudgeModel, err)
	}
}

func TestGateJudgeEnforcesPolicy(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := initTestGoRepo(t)
	wt := addWorktreeBranch(t, repo, "feat-judge-policy")
	writeFile(t, filepath.Join(wt, "pkg", "mul.go"), "package pkg\n\nfunc Mul(a, b int) int { return a * b }\n")
	runGit(t, wt, "add", "pkg/mul.go")
	runGit(t, wt, "commit", "-m", "add Mul")

	home := t.TempDir()
	now := time.Now().UTC()
	if err := models.SaveCatalog(home, models.Catalog{
		UpdatedAt:      now.Format(time.RFC3339),
		QuotaUpdatedAt: now.Format(time.RFC3339),
		Entries: []models.CatalogEntry{
			{ID: "gemini-4-carbon-high", DisplayName: "Gemini 4 Carbon (High)", Family: "gemini", Tier: "pro", Effort: "high", Status: "active"},
			{ID: "claude-opus-5-5-high", DisplayName: "Claude Opus 5.5 (High)", Family: "anthropic", Tier: "pro", Effort: "high", Status: "active"},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if err := models.SavePolicy(home, models.Policy{
		DisabledFamilies: []string{"anthropic", "other"},
		DisabledModels:   []string{"gemini-3*"},
		AllowedModels:    []string{"gemini-4-*", "gemini-pro-orchestrator*"},
		FailoverPolicy:   "warn",
		DiversityMode:    "cross_subfamily",
		QuotaShedding:    models.QuotaSheddingPolicy{SoftHeadroomPct: 40, HardHeadroomPct: 20},
	}); err != nil {
		t.Fatal(err)
	}

	for _, bad := range []string{"pro", "flash", "claude-opus-5-5-high", "Claude Opus 5.5 (High)", "gemini-3.1-pro-high", "gemini-pro-orchestrator-neon"} {
		called := false
		_, err := Gate(ctx, GateOptions{
			Dir: repo, Target: wt, Home: home, Lease: []string{"pkg/**"},
			Judge: "Mul returns a*b", JudgeModel: bad,
			JudgeRunner: func(context.Context, JudgeRequest) (JudgeResult, error) {
				called = true
				return JudgeResult{Verdict: "PASS"}, nil
			},
		})
		if !errors.Is(err, ErrRefused) || called {
			t.Errorf("JudgeModel=%q: err=%v called=%v, want ErrRefused with runner not called", bad, err, called)
		}
	}

	rep, err := Gate(ctx, GateOptions{
		Dir: repo, Target: wt, Home: home, Lease: []string{"pkg/**"},
		Judge: "Mul returns a*b", JudgeModel: "gemini-4-carbon-high",
		JudgeRunner: func(_ context.Context, req JudgeRequest) (JudgeResult, error) {
			return JudgeResult{Model: "gemini-4-carbon-high", Verdict: "PASS", Reason: "ok"}, nil
		},
	})
	if err != nil || !rep.OK || rep.JudgeModel != "gemini-4-carbon-high" {
		t.Fatalf("allowed JudgeModel failed: err=%v rep=%+v", err, rep)
	}
}

func TestGateJudgeContractsBundlingAndPromptBudget(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("extract changed paths filters traversal scratch and dev null", func(t *testing.T) {
		t.Parallel()
		diff := strings.Join([]string{
			"diff --git a/pkg/add.go b/pkg/add.go",
			"--- a/pkg/add.go",
			"+++ b/pkg/add.go",
			"@@ -1 +1 @@",
			"+++ not-a-file-path",
			"--- also-not-a-file-path",
			"diff --git a/pkg/old.go b/dev/null",
			"--- a/pkg/old.go",
			"+++ /dev/null",
			"diff --git a/.agents/scratch/tmp.go b/.agents/scratch/tmp.go",
			"+++ b/.agents/scratch/tmp.go",
			"+++ b/../escape.go",
		}, "\n")
		got := judgeContractsExtractPaths(diff, "+++ untracked: pkg/new.go (12 bytes)\n")
		want := []string{"pkg/add.go", "pkg/new.go", "pkg/old.go"}
		if strings.Join(got, ",") != strings.Join(want, ",") {
			t.Fatalf("judgeContractsExtractPaths = %v, want %v", got, want)
		}
	})

	t.Run("indexed repo bundles AST contracts SPEC and ADR in EvaluateJudge and panelPrepareBaseRequest", func(t *testing.T) {
		t.Parallel()
		repo := initTestGoRepo(t)
		home := t.TempDir()
		writeFile(t, filepath.Join(repo, ".gitignore"), ".agents/scratch/*\n")
		writeFile(t, filepath.Join(repo, "pkg", "add.go"), "package pkg\n\nfunc Add(a, b int) int { return a + b }\n")
		runGit(t, repo, "add", ".gitignore", "pkg/add.go")
		runGit(t, repo, "commit", "-m", "ignore scratch and seed pkg/add.go")
		if err := search.Index(search.Options{Dir: repo, Home: home}, io.Discard); err != nil {
			t.Fatalf("search.Index: %v", err)
		}
		if _, err := brain.Add(brain.Options{Dir: repo, Home: home}, brain.AddInput{
			Kind:   "spec",
			ID:     "SPEC-demo-pkg",
			Status: "current",
			Title:  "Demo pkg spec",
			Body:   strings.NewReader("## Purpose\nCovers `pkg/add.go` and ADR-009.\n\n## Interfaces\n```text\nAdd(a, b int) int\n```\n\n## Invariants\n- `Add` stays pure.\n\n## Faults\n| Trigger | Observable result | Retry | Action |\n| --- | --- | --- | --- |\n| overflow | wraps | no | check |\n"),
		}); err != nil {
			t.Fatalf("brain.Add spec: %v", err)
		}
		if _, err := brain.Add(brain.Options{Dir: repo, Home: home}, brain.AddInput{
			Kind:   "adr",
			ID:     "ADR-009",
			Status: "accepted",
			Title:  "Keep pkg arithmetic deterministic",
			Body:   strings.NewReader("Covers `pkg/add.go`.\n"),
		}); err != nil {
			t.Fatalf("brain.Add adr: %v", err)
		}

		wt := addWorktreeBranch(t, repo, "feat-contracts")
		writeFile(t, filepath.Join(wt, "pkg", "add.go"), "package pkg\n\nfunc Add(a, b int) int { return a + b + 0 }\n")
		runGit(t, wt, "add", "pkg/add.go")
		runGit(t, wt, "commit", "-m", "touch Add")

		tgt, err := resolveGateTarget(ctx, GateOptions{Dir: repo, Target: wt})
		if err != nil {
			t.Fatalf("resolveGateTarget: %v", err)
		}

		var gotEvalReq JudgeRequest
		_, err = EvaluateJudge(ctx, GateOptions{
			Dir: repo, Target: wt, Home: home, Judge: "check Add", JudgeModel: "gemini-4-carbon-high",
			JudgeRunner: func(_ context.Context, req JudgeRequest) (JudgeResult, error) {
				gotEvalReq = req
				return JudgeResult{Model: "gemini-4-carbon-high", Verdict: "PASS", Reason: "ok"}, nil
			},
		}, tgt)
		if err != nil {
			t.Fatalf("EvaluateJudge: %v", err)
		}
		panelReq, _, err := panelPrepareBaseRequest(ctx, home, GateOptions{
			Dir: repo, Target: wt, Home: home, Judge: "check Add",
		}, tgt)
		if err != nil {
			t.Fatalf("panelPrepareBaseRequest: %v", err)
		}
		for name, req := range map[string]JudgeRequest{"EvaluateJudge": gotEvalReq, "panelPrepareBaseRequest": panelReq} {
			if len(req.ContractsContext) == 0 || len(req.ContractsContext) > maxGateJudgeContractsBytes {
				t.Fatalf("%s ContractsContext len = %d, want (0, %d]", name, len(req.ContractsContext), maxGateJudgeContractsBytes)
			}
			for _, want := range []string{"func Add(", "SPEC-demo-pkg", "ADR-009"} {
				if !strings.Contains(req.ContractsContext, want) {
					t.Errorf("%s ContractsContext missing %q:\n%s", name, want, req.ContractsContext)
				}
			}
			prompt, _, err := buildGateJudgePrompt(req)
			if err != nil {
				t.Fatalf("%s buildGateJudgePrompt: %v", name, err)
			}
			for _, want := range []string{"BEGIN DATA ast-contracts", "END DATA ast-contracts", "func Add(", "SPEC-demo-pkg", "ADR-009"} {
				if !strings.Contains(prompt, want) {
					t.Errorf("%s prompt missing %q", name, want)
				}
			}
		}
	})

	t.Run("unindexed repo fails open without creating search.db", func(t *testing.T) {
		t.Parallel()
		repo := initTestGoRepo(t)
		home := t.TempDir()
		wt := addWorktreeBranch(t, repo, "feat-unindexed")
		writeFile(t, filepath.Join(wt, "pkg", "add.go"), "package pkg\n\nfunc Add(a, b int) int { return a + b }\n// note\n")
		runGit(t, wt, "add", "pkg/add.go")
		runGit(t, wt, "commit", "-m", "touch Add")

		tgt, err := resolveGateTarget(ctx, GateOptions{Dir: repo, Target: wt})
		if err != nil {
			t.Fatalf("resolveGateTarget: %v", err)
		}
		panelReq, _, err := panelPrepareBaseRequest(ctx, home, GateOptions{Dir: repo, Target: wt, Home: home, Judge: "check"}, tgt)
		if err != nil {
			t.Fatalf("panelPrepareBaseRequest: %v", err)
		}
		if panelReq.ContractsContext != "" {
			t.Fatalf("expected empty ContractsContext on unindexed repo, got %q", panelReq.ContractsContext)
		}
		for _, root := range []string{repo, wt} {
			if _, statErr := os.Lstat(filepath.Join(root, ".agents", "scratch", "search.db")); !errors.Is(statErr, os.ErrNotExist) {
				t.Errorf("unindexed repo unexpectedly created search.db under %s: err=%v", root, statErr)
			}
		}
	})

	t.Run("redacts secrets caps at 8 KiB and honors 120 KiB prompt budget with shrinkage", func(t *testing.T) {
		t.Parallel()
		fakeTok := strings.Join([]string{"gh", "p_"}, "") + strings.Repeat("a1b2c3d4", 5)
		hugeContracts := "tok=" + fakeTok + "\n" + strings.Repeat("func ContractLine() {}\n", 600)
		bigDiff := strings.Repeat("+func diffLine() {}\n", 6100) // ~122 KiB raw diff
		prior := panelBuildPriorRoundBlock(PanelRoundOutcome{
			Round: 1,
			Seats: []PanelSeatOutcome{{Seat: 1, Verdict: "FAIL", Reason: "check boundary"}},
		})

		// Standalone contracts truncation under budget redacts secrets and caps at 8 KiB.
		smallPrompt, smallTrunc, err := buildGateJudgePrompt(JudgeRequest{
			Criterion:        "verify contracts",
			StampSummary:     "ok=true",
			Diff:             "+func small() {}\n",
			ContractsContext: hugeContracts,
		})
		if err != nil {
			t.Fatalf("standalone contracts prompt: %v", err)
		}
		if smallTrunc {
			t.Errorf("standalone contracts prompt: diffTruncated = true, want false")
		}
		if strings.Contains(smallPrompt, fakeTok) {
			t.Errorf("standalone contracts prompt: leaked unredacted token into prompt")
		}
		if !strings.Contains(smallPrompt, "BEGIN DATA ast-contracts") || !strings.Contains(smallPrompt, "END DATA ast-contracts") {
			t.Errorf("standalone contracts prompt: missing ast-contracts fence")
		}
		if !strings.Contains(smallPrompt, "[contracts truncated at 8 KiB]") {
			t.Errorf("standalone contracts prompt: expected 8 KiB contracts truncation footer")
		}

		// Single judge drops optional ast-contracts when removing contracts makes the full diff fit.
		fitDiff := strings.Repeat("+func diffLine() {}\n", 5800) // ~116 KiB: fits alone, overflows with 8 KiB contracts
		singlePrompt, singleTrunc, err := buildGateJudgePrompt(JudgeRequest{
			Criterion:        "verify contracts",
			StampSummary:     "ok=true",
			Diff:             fitDiff,
			ContractsContext: hugeContracts,
		})
		if err != nil {
			t.Fatalf("single judge with contracts overflow: buildGateJudgePrompt: %v", err)
		}
		if singleTrunc {
			t.Errorf("single judge with contracts overflow: diffTruncated = true, want false")
		}
		if len(singlePrompt) >= maxGateJudgePromptBytes {
			t.Fatalf("single judge with contracts overflow: prompt len = %d, want < %d", len(singlePrompt), maxGateJudgePromptBytes)
		}
		if strings.Contains(singlePrompt, fakeTok) {
			t.Errorf("single judge with contracts overflow: leaked unredacted token into prompt")
		}
		if strings.Contains(singlePrompt, "BEGIN DATA ast-contracts") || strings.Contains(singlePrompt, "END DATA ast-contracts") {
			t.Errorf("single judge with contracts overflow: expected optional ast-contracts dropped")
		}
		if strings.Contains(singlePrompt, "[diff truncated for panel deliberation budget]") {
			t.Errorf("single judge with contracts overflow: unexpected panel diff truncation footer")
		}

		// Single judge still refuses an oversized bare diff consistently even when contracts were provided.
		if _, _, err := buildGateJudgePrompt(JudgeRequest{
			Criterion:        "verify contracts",
			StampSummary:     "ok=true",
			Diff:             bigDiff,
			ContractsContext: hugeContracts,
		}); !errors.Is(err, ErrRefused) {
			t.Fatalf("single judge oversized bare diff with contracts: err = %v, want ErrRefused", err)
		}

		// Panel judge drops optional ast-contracts first, then shrinks diff for panel deliberation budget.
		prompt, diffTruncated, err := buildGateJudgePrompt(JudgeRequest{
			Criterion:        "verify contracts",
			StampSummary:     "ok=true",
			Diff:             bigDiff,
			ContractsContext: hugeContracts,
			PriorRoundBlock:  prior,
		})
		if err != nil {
			t.Fatalf("panel judge with contracts and prior round overflow: buildGateJudgePrompt: %v", err)
		}
		if !diffTruncated {
			t.Errorf("panel judge with contracts and prior round overflow: diffTruncated = false, want true")
		}
		if len(prompt) >= maxGateJudgePromptBytes {
			t.Fatalf("panel judge with contracts and prior round overflow: prompt len = %d, want < %d", len(prompt), maxGateJudgePromptBytes)
		}
		if strings.Contains(prompt, fakeTok) {
			t.Errorf("panel judge with contracts and prior round overflow: leaked unredacted token into prompt")
		}
		if strings.Contains(prompt, "BEGIN DATA ast-contracts") || strings.Contains(prompt, "END DATA ast-contracts") {
			t.Errorf("panel judge with contracts and prior round overflow: expected optional ast-contracts dropped before shrinking diff")
		}
		if !strings.Contains(prompt, "[diff truncated for panel deliberation budget]") {
			t.Errorf("panel judge with contracts and prior round overflow: expected panel diff truncation footer")
		}

		// Must-pass: buildGateJudgePrompt also redacts secrets in Diff, Criterion, and StampSummary.
		secPrompt, _, err := buildGateJudgePrompt(JudgeRequest{
			Criterion:    "check " + fakeTok,
			StampSummary: "stamp " + fakeTok,
			Diff:         "+const k = \"" + fakeTok + "\"\n",
		})
		if err != nil {
			t.Fatalf("secPrompt buildGateJudgePrompt: %v", err)
		}
		if strings.Contains(secPrompt, fakeTok) {
			t.Errorf("buildGateJudgePrompt leaked unredacted token from Diff/Criterion/StampSummary")
		}
		if !strings.Contains(secPrompt, "[redacted by fyr]") {
			t.Errorf("buildGateJudgePrompt missing redaction marker")
		}
	})
}

func TestJudgeContractsCleanPathSinglePrefixAndCleanBeforeScratch(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		raw     string
		stripAB bool
		want    string
	}{
		{name: "strips single a/ preserving nested b/", raw: "a/b/foo.go", stripAB: true, want: "b/foo.go"},
		{name: "strips single b/ preserving nested a/", raw: "b/a/foo.go", stripAB: true, want: "a/foo.go"},
		{name: "strips single a/ preserving nested a/", raw: "a/a/foo.go", stripAB: true, want: "a/foo.go"},
		{name: "preserves a/b/foo.go when stripAB false", raw: "a/b/foo.go", stripAB: false, want: "a/b/foo.go"},
		{name: "cleans dotted relative path", raw: "./pkg/add.go", stripAB: false, want: "pkg/add.go"},
		{name: "rejects dot-normalized scratch file", raw: ".agents/./scratch/x.go", stripAB: false, want: ""},
		{name: "rejects dot-normalized scratch file with stripAB", raw: "a/.agents/./scratch/x.go", stripAB: true, want: ""},
		{name: "rejects double-slash scratch file", raw: "./.agents//scratch/x.go", stripAB: false, want: ""},
		{name: "rejects dot-normalized scratch dir", raw: ".agents/./scratch", stripAB: false, want: ""},
		{name: "rejects parent traversal", raw: "pkg/../secret.go", stripAB: false, want: ""},
		{name: "rejects absolute path after stripAB", raw: "a//etc/passwd", stripAB: true, want: ""},
		{name: "rejects dot-normalized dev/null", raw: "./dev/null", stripAB: false, want: ""},
		{name: "rejects bare dot", raw: "././", stripAB: false, want: ""},
		{name: "rejects a/dev/null", raw: "a/dev/null", stripAB: true, want: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := judgeContractsCleanPath(tc.raw, tc.stripAB); got != tc.want {
				t.Fatalf("judgeContractsCleanPath(%q, %v) = %q, want %q", tc.raw, tc.stripAB, got, tc.want)
			}
		})
	}
}

func TestBuildGateJudgePromptAndStrictVerdictGuards(t *testing.T) {
	t.Parallel()
	const wantClause = "Do NOT call any filesystem, shell, or network tools (only the structured-output finish tool if provided); judge strictly from the BEGIN DATA blocks provided below."
	prompt, _, err := buildGateJudgePrompt(JudgeRequest{
		Criterion:    "verify fix",
		StampSummary: "ok=true",
		Diff:         "+func Fix() {}\n",
	})
	if err != nil {
		t.Fatalf("buildGateJudgePrompt: %v", err)
	}
	if !strings.Contains(prompt, wantClause) {
		t.Errorf("buildGateJudgePrompt missing aligned tool wording %q:\n%s", wantClause, prompt)
	}
	if strings.Contains(prompt, "Do NOT call any tools, run commands, or read files") {
		t.Errorf("buildGateJudgePrompt retained stale tool wording:\n%s", prompt)
	}

	deniedOut := isolate.JudgeExecOutput{
		Stdout: `{"conversation_id":"c1","status":"SUCCESS","structured_output":{"verdict":"PASS","reason":"ok"},"denied_actions":[{"action":"read_file","display_name":"Read"}]}`,
	}
	deniedRes := buildIsolatedJudgeResult("m-judge", "", JudgeRequest{}, deniedOut, nil, "ERROR")
	if !deniedRes.DeniedActions || deniedRes.Verdict != "FAIL" || !strings.Contains(deniedRes.Reason, "disallowed tool action") {
		t.Errorf("denied_actions precedence broken: got %+v", deniedRes)
	}

	doubleJSONOut := isolate.JudgeExecOutput{
		Stdout: `{"verdict":"PASS","reason":"ok"}{"verdict":"PASS","reason":"ok"}`,
	}
	doubleRes := buildIsolatedJudgeResult("m-judge", "", JudgeRequest{}, doubleJSONOut, nil, "FAIL")
	if doubleRes.Verdict != "FAIL" || !strings.Contains(doubleRes.Reason, "trailing tokens") {
		t.Errorf("strict trailing-token rejection broken: got %+v", doubleRes)
	}
}

func TestGateJudgeParseErrorFallbackAndNoRetryOnDeniedActions(t *testing.T) {
	t.Parallel()
	realHome := t.TempDir()
	stageFakeJudgeAuth(t, realHome)
	ctx := context.Background()
	repo := initTestGoRepo(t)
	wt := addWorktreeBranch(t, repo, "feat-judge-err-fb")
	writeFile(t, filepath.Join(wt, "pkg", "mul.go"), "package pkg\n\nfunc Mul(a, b int) int { return a * b }\n")
	runGit(t, wt, "add", "pkg/mul.go")
	runGit(t, wt, "commit", "-m", "add Mul")

	modelsText := "gemini-4-carbon-high\tGemini 4 Carbon (High)\n" +
		"gemini-4-argon-high\tGemini 4 Argon (High)\n" +
		"claude-opus-5-5-high\tClaude Opus 5.5 (High)\n"
	healthyUsage := "Gemini Models\tWeekly Limit Remaining\t80%\tx\n" +
		"Gemini Models\tFive Hour Limit Remaining\t90%\tx\n" +
		"Claude and GPT models\tWeekly Limit Remaining\t50%\tx\n" +
		"Claude and GPT models\tFive Hour Limit Remaining\t70%\tx\n"

	setupAgy := func(t *testing.T) (string, string) {
		t.Helper()
		home := t.TempDir()
		binDir := filepath.Join(t.TempDir(), "bin")
		agyPath := writeFakeGateAgy(t, binDir, modelsText, healthyUsage, `{"verdict":"PASS","reason":"unused"}`)
		return home, agyPath
	}

	writeModelRoutedAgy := func(t *testing.T, primaryOut, altOut string) string {
		t.Helper()
		binDir := filepath.Join(t.TempDir(), "bin")
		if err := os.MkdirAll(binDir, 0o755); err != nil {
			t.Fatal(err)
		}
		agyPath := filepath.Join(binDir, "agy")
		script := "#!/bin/sh\n" +
			"if [ \"$1\" = \"models\" ]; then printf '%s' " + shSingleQuote(modelsText) + "; exit 0; fi\n" +
			"if [ \"$1\" = \"-p\" ] && [ \"$2\" = \"/usage\" ]; then printf '%s' " + shSingleQuote(healthyUsage) + "; exit 0; fi\n" +
			"if [ \"$1\" = \"-p\" ]; then\n" +
			"  case \"$*\" in\n" +
			"    *claude-opus-5-5-high*) printf '%s\\n' " + shSingleQuote(primaryOut) + "; exit 0 ;;\n" +
			"    *) printf '%s\\n' " + shSingleQuote(altOut) + "; exit 0 ;;\n" +
			"  esac\n" +
			"fi\n" +
			"exit 1\n"
		if err := os.WriteFile(agyPath, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		return agyPath
	}

	twoSeatPanel := func(primary, alt string, calls *int, gotOpts *models.ResolveRoleOptions, gotSeats *int) func(context.Context, models.ResolveRoleOptions, int, []string) (models.PanelPickResult, error) {
		return func(_ context.Context, ro models.ResolveRoleOptions, seats int, _ []string) (models.PanelPickResult, error) {
			*calls++
			if gotOpts != nil {
				*gotOpts = ro
			}
			if gotSeats != nil {
				*gotSeats = seats
			}
			return models.PanelPickResult{
				Seats: []models.PanelSeatPick{
					{Seat: 1, Pick: models.RolePick{Model: primary}},
					{Seat: 2, Pick: models.RolePick{Model: alt}},
				},
			}, nil
		}
	}

	t.Run("parse error falls back once to alternate seat and passes", func(t *testing.T) {
		t.Parallel()
		home, agyPath := setupAgy(t)
		var runnerCalls, panelCalls, gotSeats int
		var gotPanelOpts models.ResolveRoleOptions
		var gotModels []string
		var recorded []JudgeVerdictRecord

		rep, err := Gate(ctx, GateOptions{
			Dir:           repo,
			Target:        wt,
			Home:          home,
			RealHome:      realHome,
			AgyPath:       agyPath,
			Lease:         []string{"pkg/**"},
			Judge:         "Mul returns a * b",
			WorkerModel:   "gemini-4-neon-high",
			PanelResolver: twoSeatPanel("claude-opus-5-5-high", "gemini-4-argon-high", &panelCalls, &gotPanelOpts, &gotSeats),
			JudgeRunner: func(_ context.Context, req JudgeRequest) (JudgeResult, error) {
				runnerCalls++
				gotModels = append(gotModels, req.ResolvedModel)
				if runnerCalls == 1 {
					return JudgeResult{Verdict: "ERROR", Reason: "invalid judge JSON"}, nil
				}
				return JudgeResult{Verdict: "PASS", Reason: "verified on fallback seat"}, nil
			},
			RecordVerdict: func(r JudgeVerdictRecord) error { recorded = append(recorded, r); return nil },
		})
		if err != nil || !rep.OK {
			t.Fatalf("expected PASS after fallback, got err=%v rep=%+v", err, rep)
		}
		if runnerCalls != 2 || panelCalls != 1 || gotSeats != 2 {
			t.Fatalf("calls runner=%d panel=%d seats=%d, want 2/1/2", runnerCalls, panelCalls, gotSeats)
		}
		if gotPanelOpts.CallerModel != "gemini-4-neon-high" || gotPanelOpts.Role != "judge" {
			t.Fatalf("panel resolver opts = %+v, want CallerModel=gemini-4-neon-high Role=judge", gotPanelOpts)
		}
		if len(gotModels) != 2 || gotModels[0] != "claude-opus-5-5-high" || gotModels[1] != "gemini-4-argon-high" {
			t.Fatalf("runner models = %v, want [claude-opus-5-5-high gemini-4-argon-high]", gotModels)
		}
		if rep.JudgeModel != "gemini-4-argon-high" || rep.JudgeVerdict != "PASS" {
			t.Fatalf("unexpected report judge fields: %+v", rep)
		}
		if !strings.Contains(rep.JudgeFallback, "parse_error_fallback:claude-opus-5-5-high") {
			t.Fatalf("JudgeFallback = %q, want parse_error_fallback:claude-opus-5-5-high", rep.JudgeFallback)
		}
		if len(recorded) != 1 || recorded[0].Model != "gemini-4-argon-high" || recorded[0].Verdict != "PASS" ||
			!strings.Contains(recorded[0].FallbackReason, "parse_error_fallback:claude-opus-5-5-high") {
			t.Fatalf("unexpected recorded verdict: %+v", recorded)
		}
	})

	t.Run("fallback also errors fails closed with ERROR and judge-infra", func(t *testing.T) {
		t.Parallel()
		home, agyPath := setupAgy(t)
		var runnerCalls, panelCalls int
		var recorded []JudgeVerdictRecord

		rep, err := Gate(ctx, GateOptions{
			Dir:           repo,
			Target:        wt,
			Home:          home,
			RealHome:      realHome,
			AgyPath:       agyPath,
			Lease:         []string{"pkg/**"},
			Judge:         "Mul returns a * b",
			PanelResolver: twoSeatPanel("claude-opus-5-5-high", "gemini-4-argon-high", &panelCalls, nil, nil),
			JudgeRunner: func(_ context.Context, _ JudgeRequest) (JudgeResult, error) {
				runnerCalls++
				return JudgeResult{Verdict: "ERROR", Reason: "empty judge response"}, nil
			},
			RecordVerdict: func(r JudgeVerdictRecord) error { recorded = append(recorded, r); return nil },
		})
		if !errors.Is(err, ErrFailed) || rep.OK {
			t.Fatalf("expected ErrFailed, got err=%v rep=%+v", err, rep)
		}
		if !strings.Contains(err.Error(), "judge error:") {
			t.Fatalf("err = %q, want prefix 'judge error:'", err.Error())
		}
		if runnerCalls != 2 || panelCalls != 1 {
			t.Fatalf("calls runner=%d panel=%d, want 2/1 (at most 1 retry)", runnerCalls, panelCalls)
		}
		if rep.JudgeVerdict != "ERROR" || rep.JudgeModel != "gemini-4-argon-high" {
			t.Fatalf("unexpected judge report: %+v", rep)
		}
		if !strings.Contains(rep.JudgeFallback, "parse_error_fallback:claude-opus-5-5-high") {
			t.Fatalf("JudgeFallback = %q, want parse_error_fallback:claude-opus-5-5-high", rep.JudgeFallback)
		}
		if !hasFinding(rep, "judge-infra", "empty judge response") || hasFinding(rep, "judge", "") {
			t.Fatalf("findings = %+v, want only check=judge-infra", rep.Findings)
		}
		if len(recorded) != 1 || recorded[0].Verdict != "ERROR" {
			t.Fatalf("recorded = %+v, want 1 ERROR record", recorded)
		}
	})

	t.Run("explicit JudgeModel skips fallback and returns ERROR with judge-infra", func(t *testing.T) {
		t.Parallel()
		home, agyPath := setupAgy(t)
		var runnerCalls, panelCalls int

		rep, err := Gate(ctx, GateOptions{
			Dir:        repo,
			Target:     wt,
			Home:       home,
			RealHome:   realHome,
			AgyPath:    agyPath,
			Lease:      []string{"pkg/**"},
			Judge:      "Mul returns a * b",
			JudgeModel: "gemini-4-carbon-high",
			PanelResolver: func(context.Context, models.ResolveRoleOptions, int, []string) (models.PanelPickResult, error) {
				panelCalls++
				return models.PanelPickResult{}, errors.New("PanelResolver must not be called on explicit JudgeModel")
			},
			JudgeRunner: func(_ context.Context, _ JudgeRequest) (JudgeResult, error) {
				runnerCalls++
				return JudgeResult{Verdict: "ERROR", Reason: "judge timeout"}, nil
			},
		})
		if !errors.Is(err, ErrFailed) || rep.OK {
			t.Fatalf("expected ErrFailed, got err=%v rep=%+v", err, rep)
		}
		if runnerCalls != 1 || panelCalls != 0 {
			t.Fatalf("calls runner=%d panel=%d, want 1/0", runnerCalls, panelCalls)
		}
		if rep.JudgeVerdict != "ERROR" || rep.JudgeModel != "gemini-4-carbon-high" || rep.JudgeFallback != "" {
			t.Fatalf("unexpected judge report: %+v", rep)
		}
		if !hasFinding(rep, "judge-infra", "judge timeout") || hasFinding(rep, "judge", "") {
			t.Fatalf("findings = %+v, want check=judge-infra", rep.Findings)
		}
	})

	t.Run("ErrJudgeDeniedActions never retries and remains FAIL with check judge", func(t *testing.T) {
		t.Parallel()
		home, agyPath := setupAgy(t)
		var runnerCalls, panelCalls int

		rep, err := Gate(ctx, GateOptions{
			Dir:      repo,
			Target:   wt,
			Home:     home,
			RealHome: realHome,
			AgyPath:  agyPath,
			Lease:    []string{"pkg/**"},
			Judge:    "Mul returns a * b",
			PanelResolver: func(context.Context, models.ResolveRoleOptions, int, []string) (models.PanelPickResult, error) {
				panelCalls++
				return models.PanelPickResult{}, errors.New("PanelResolver must not be called on ErrJudgeDeniedActions")
			},
			JudgeRunner: func(_ context.Context, _ JudgeRequest) (JudgeResult, error) {
				runnerCalls++
				return JudgeResult{}, isolate.ErrJudgeDeniedActions
			},
		})
		if !errors.Is(err, ErrFailed) || rep.OK {
			t.Fatalf("expected ErrFailed, got err=%v rep=%+v", err, rep)
		}
		if runnerCalls != 1 || panelCalls != 0 {
			t.Fatalf("ErrJudgeDeniedActions retried: runner=%d panel=%d, want 1/0", runnerCalls, panelCalls)
		}
		if rep.JudgeVerdict != "FAIL" || rep.JudgeFallback != "" {
			t.Fatalf("unexpected judge report on denied actions: %+v", rep)
		}
		if !hasFinding(rep, "judge", "disallowed tool action") || hasFinding(rep, "judge-infra", "") {
			t.Fatalf("findings = %+v, want check=judge (not judge-infra)", rep.Findings)
		}

		// Also verify isolated exec path with denied_actions envelope never retries.
		deniedAgy := writeModelRoutedAgy(
			t,
			`{"conversation_id":"c-den","status":"SUCCESS","structured_output":{"verdict":"PASS","reason":"ok"},"denied_actions":[{"action":"command","display_name":"Bash"}]}`,
			`{"conversation_id":"c-alt","status":"SUCCESS","structured_output":{"verdict":"PASS","reason":"unexpected retry"}}`,
		)
		rep2, err2 := Gate(ctx, GateOptions{
			Dir:      repo,
			Target:   wt,
			Home:     home,
			RealHome: realHome,
			AgyPath:  deniedAgy,
			Lease:    []string{"pkg/**"},
			Judge:    "Mul returns a * b",
		})
		if !errors.Is(err2, ErrFailed) || rep2.OK || strings.Contains(rep2.JudgeFallback, "parse_error_fallback:") {
			t.Fatalf("isolated denied_actions: err=%v rep=%+v, want ErrFailed without retry", err2, rep2)
		}
		if rep2.JudgeVerdict != "FAIL" || !hasFinding(rep2, "judge", "disallowed tool action") || hasFinding(rep2, "judge-infra", "") {
			t.Fatalf("isolated denied_actions report = %+v, want FAIL + check=judge", rep2)
		}

		// DeniedActions=true on JudgeResult must also force FAIL and skip retry even if runner sent Verdict=ERROR.
		runnerCalls, panelCalls = 0, 0
		rep3, err3 := Gate(ctx, GateOptions{
			Dir:      repo,
			Target:   wt,
			Home:     home,
			RealHome: realHome,
			AgyPath:  agyPath,
			Lease:    []string{"pkg/**"},
			Judge:    "Mul returns a * b",
			PanelResolver: func(context.Context, models.ResolveRoleOptions, int, []string) (models.PanelPickResult, error) {
				panelCalls++
				return models.PanelPickResult{}, errors.New("PanelResolver must not be called on DeniedActions=true")
			},
			JudgeRunner: func(_ context.Context, _ JudgeRequest) (JudgeResult, error) {
				runnerCalls++
				return JudgeResult{Verdict: "ERROR", DeniedActions: true, Reason: "disallowed tool action"}, nil
			},
		})
		if !errors.Is(err3, ErrFailed) || rep3.OK || runnerCalls != 1 || panelCalls != 0 {
			t.Fatalf("DeniedActions=true result: err=%v rep=%+v runner=%d panel=%d", err3, rep3, runnerCalls, panelCalls)
		}
		if rep3.JudgeVerdict != "FAIL" || !hasFinding(rep3, "judge", "disallowed tool action") || hasFinding(rep3, "judge-infra", "") {
			t.Fatalf("DeniedActions=true report = %+v, want FAIL + check=judge", rep3)
		}
	})

	t.Run("semantic FAIL never retries and remains FAIL with check judge", func(t *testing.T) {
		t.Parallel()
		home, agyPath := setupAgy(t)
		var runnerCalls, panelCalls int

		rep, err := Gate(ctx, GateOptions{
			Dir:      repo,
			Target:   wt,
			Home:     home,
			RealHome: realHome,
			AgyPath:  agyPath,
			Lease:    []string{"pkg/**"},
			Judge:    "Mul returns a * b",
			PanelResolver: func(context.Context, models.ResolveRoleOptions, int, []string) (models.PanelPickResult, error) {
				panelCalls++
				return models.PanelPickResult{}, errors.New("PanelResolver must not be called on semantic FAIL")
			},
			JudgeRunner: func(_ context.Context, _ JudgeRequest) (JudgeResult, error) {
				runnerCalls++
				return JudgeResult{Verdict: "FAIL", Reason: "overflow bug"}, nil
			},
		})
		if !errors.Is(err, ErrFailed) || rep.OK {
			t.Fatalf("expected ErrFailed, got err=%v rep=%+v", err, rep)
		}
		if !strings.Contains(err.Error(), "judge failed:") {
			t.Fatalf("err = %q, want 'judge failed:'", err.Error())
		}
		if runnerCalls != 1 || panelCalls != 0 {
			t.Fatalf("semantic FAIL retried: runner=%d panel=%d, want 1/0", runnerCalls, panelCalls)
		}
		if rep.JudgeVerdict != "FAIL" || !hasFinding(rep, "judge", "overflow bug") || hasFinding(rep, "judge-infra", "") {
			t.Fatalf("unexpected judge report on semantic FAIL: %+v", rep)
		}
	})

	t.Run("legacy JudgeRunner without PanelResolver skips fallback", func(t *testing.T) {
		t.Parallel()
		home, agyPath := setupAgy(t)
		runnerCalls := 0
		rep, err := Gate(ctx, GateOptions{
			Dir:      repo,
			Target:   wt,
			Home:     home,
			RealHome: realHome,
			AgyPath:  agyPath,
			Lease:    []string{"pkg/**"},
			Judge:    "Mul returns a * b",
			JudgeRunner: func(_ context.Context, _ JudgeRequest) (JudgeResult, error) {
				runnerCalls++
				return JudgeResult{Verdict: "ERROR", Reason: "mock parse error"}, nil
			},
		})
		if !errors.Is(err, ErrFailed) || rep.OK || runnerCalls != 1 {
			t.Fatalf("legacy JudgeRunner: err=%v rep=%+v calls=%d, want ErrFailed & 1 call", err, rep, runnerCalls)
		}
		if rep.JudgeVerdict != "ERROR" || !hasFinding(rep, "judge-infra", "mock parse error") {
			t.Fatalf("legacy JudgeRunner report = %+v, want ERROR + check=judge-infra", rep)
		}
	})

	t.Run("isolated judge parse error uses default ResolveRolePanelWithOptions once", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		fbAgy := writeModelRoutedAgy(
			t,
			"not valid json",
			`{"conversation_id":"c-fb","status":"SUCCESS","structured_output":{"verdict":"PASS","reason":"alt model ok"}}`,
		)

		rep, err := Gate(ctx, GateOptions{
			Dir:         repo,
			Target:      wt,
			Home:        home,
			RealHome:    realHome,
			AgyPath:     fbAgy,
			Lease:       []string{"pkg/**"},
			Judge:       "Mul returns a * b",
			WorkerModel: "gemini-4-neon-high",
		})
		if err != nil || !rep.OK {
			t.Fatalf("isolated parse-error fallback failed: err=%v rep=%+v", err, rep)
		}
		if rep.JudgeModel == "claude-opus-5-5-high" || !strings.Contains(rep.JudgeFallback, "parse_error_fallback:claude-opus-5-5-high") {
			t.Fatalf("unexpected fallback report: %+v", rep)
		}
	})

	t.Run("canceled parent context skips fallback judge retry", func(t *testing.T) {
		t.Parallel()
		home, agyPath := setupAgy(t)
		cctx, cancel := context.WithCancel(context.Background())
		var runnerCalls, panelCalls int

		rep, err := Gate(cctx, GateOptions{
			Dir:      repo,
			Target:   wt,
			Home:     home,
			RealHome: realHome,
			AgyPath:  agyPath,
			Lease:    []string{"pkg/**"},
			Judge:    "Mul returns a * b",
			PanelResolver: func(context.Context, models.ResolveRoleOptions, int, []string) (models.PanelPickResult, error) {
				panelCalls++
				return models.PanelPickResult{Seats: []models.PanelSeatPick{
					{Seat: 1, Pick: models.RolePick{Model: "gemini-4-argon-high"}},
				}}, nil
			},
			JudgeRunner: func(_ context.Context, _ JudgeRequest) (JudgeResult, error) {
				runnerCalls++
				cancel()
				return JudgeResult{Verdict: "ERROR", Reason: "context canceled"}, nil
			},
		})
		if !errors.Is(err, ErrFailed) || rep.OK {
			t.Fatalf("canceled ctx result: err=%v rep=%+v", err, rep)
		}
		if runnerCalls != 1 || panelCalls != 0 {
			t.Fatalf("canceled ctx retried fallback: runner=%d panel=%d, want 1/0", runnerCalls, panelCalls)
		}
		if strings.Contains(rep.JudgeFallback, "parse_error_fallback:") {
			t.Fatalf("canceled ctx mislabeled JudgeFallback=%q", rep.JudgeFallback)
		}
	})

	t.Run("fallback deduplicates model case-insensitively and preserves seat fallback reason", func(t *testing.T) {
		t.Parallel()
		home, agyPath := setupAgy(t)
		var modelsSeen []string
		rep, err := Gate(ctx, GateOptions{
			Dir:      repo,
			Target:   wt,
			Home:     home,
			RealHome: realHome,
			AgyPath:  agyPath,
			Lease:    []string{"pkg/**"},
			Judge:    "Mul returns a * b",
			PanelResolver: func(context.Context, models.ResolveRoleOptions, int, []string) (models.PanelPickResult, error) {
				return models.PanelPickResult{Seats: []models.PanelSeatPick{
					{Seat: 1, Pick: models.RolePick{Model: "CLAUDE-OPUS-5-5-HIGH"}},
					{Seat: 2, Pick: models.RolePick{Model: "gemini-4-argon-high", FallbackReason: "seat_quota_shift"}},
				}}, nil
			},
			JudgeRunner: func(_ context.Context, req JudgeRequest) (JudgeResult, error) {
				modelsSeen = append(modelsSeen, req.ResolvedModel)
				if len(modelsSeen) == 1 {
					return JudgeResult{Verdict: "ERROR", Reason: "parse failure"}, nil
				}
				return JudgeResult{Verdict: "PASS", Reason: "alt ok"}, nil
			},
		})
		if err != nil || !rep.OK {
			t.Fatalf("expected fallback PASS, got err=%v rep=%+v", err, rep)
		}
		if len(modelsSeen) != 2 || modelsSeen[1] != "gemini-4-argon-high" {
			t.Fatalf("modelsSeen = %v, want alternate gemini-4-argon-high", modelsSeen)
		}
		if !strings.Contains(rep.JudgeFallback, "seat_quota_shift") {
			t.Fatalf("JudgeFallback = %q, want seat_quota_shift preserved", rep.JudgeFallback)
		}
	})

	t.Run("isolated judge denied_actions paired with error or non-SUCCESS fails closed without retry", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name   string
			stdout string
		}{
			{
				name:   "denied_actions_with_error_status",
				stdout: `{"conversation_id":"c-den1","status":"ERROR","denied_actions":[{"action":"run_command","display_name":"Run Command"}]}`,
			},
			{
				name:   "denied_actions_with_error_string",
				stdout: `{"conversation_id":"c-den2","status":"FAILED","error":"tool denied","denied_actions":[{"action":"read_file","display_name":"Read File"}]}`,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				home := t.TempDir()
				deniedAgy := writeModelRoutedAgy(
					t,
					tc.stdout,
					`{"conversation_id":"c-alt","status":"SUCCESS","structured_output":{"verdict":"PASS","reason":"unexpected retry"}}`,
				)
				rep, err := Gate(ctx, GateOptions{
					Dir:         repo,
					Target:      wt,
					Home:        home,
					RealHome:    realHome,
					AgyPath:     deniedAgy,
					Lease:       []string{"pkg/**"},
					Judge:       "Mul returns a * b",
					WorkerModel: "gemini-4-neon-high",
				})
				if !errors.Is(err, ErrFailed) || rep.OK {
					t.Fatalf("%s: expected ErrFailed, got err=%v rep=%+v", tc.name, err, rep)
				}
				if strings.Contains(rep.JudgeFallback, "parse_error_fallback:") {
					t.Fatalf("%s: retried denied_actions: fallback=%q", tc.name, rep.JudgeFallback)
				}
				if rep.JudgeVerdict != "FAIL" || hasFinding(rep, "judge-infra", "") {
					t.Fatalf("%s: report = %+v, want FAIL without judge-infra", tc.name, rep)
				}
			})
		}
	})
}

func TestGateOptionsAgyPathEnvParallelSeam(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	modelsText := "gemini-4-carbon-high\tGemini 4 Carbon (High)\n" +
		"gemini-4-argon-high\tGemini 4 Argon (High)\n" +
		"gemini-4-hydrogen-high\tGemini 4 Hydrogen (High)\n"
	usageText := "Gemini Models\tWeekly Limit Remaining\t80%\tx\n" +
		"Gemini Models\tFive Hour Limit Remaining\t90%\tx\n"

	seedCrossSubfamilyHome := func(t *testing.T) string {
		t.Helper()
		home := t.TempDir()
		pol := models.DefaultPolicy()
		pol.DiversityMode = "cross_subfamily"
		pol.DisabledFamilies = []string{"anthropic"}
		if err := models.SavePolicy(home, pol); err != nil {
			t.Fatalf("SavePolicy: %v", err)
		}
		return home
	}

	envMap := func(m map[string]string) func(string) string {
		return func(k string) string { return m[k] }
	}

	t.Run("concurrent isolated GateOptions single judge and panel injection", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name        string
			workerModel string
			workerSess  string
			wantModel   string
			verdictJSON string
			wantOK      bool
		}{
			{
				name:        "worker-A PASS",
				workerModel: "gemini-4-carbon-high",
				workerSess:  "sess-seam-A",
				wantModel:   "gemini-4-argon-high",
				verdictJSON: `{"verdict":"PASS","reason":"seam A ok"}`,
				wantOK:      true,
			},
			{
				name:        "worker-B FAIL",
				workerModel: "gemini-4-argon-high",
				workerSess:  "sess-seam-B",
				wantModel:   "gemini-4-carbon-high",
				verdictJSON: `{"verdict":"FAIL","reason":"seam B fail"}`,
				wantOK:      false,
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				repo, wt, _ := setupPanelTestRepo(t, "feat-seam")
				home := seedCrossSubfamilyHome(t)
				realHome := t.TempDir()
				stageFakeJudgeAuth(t, realHome)
				agyPath := writeFakeGateAgy(t, filepath.Join(t.TempDir(), "bin"), modelsText, usageText, tc.verdictJSON)

				var recorded []JudgeVerdictRecord
				rep, err := Gate(ctx, GateOptions{
					Dir:           repo,
					Target:        wt,
					Home:          home,
					RealHome:      realHome,
					AgyPath:       agyPath,
					Env:           envMap(map[string]string{"FYR_WORKER_MODEL": tc.workerModel, "FYR_WORKER_SESSION": tc.workerSess}),
					Lease:         []string{"pkg/**"},
					Judge:         "Mul returns a * b",
					RecordVerdict: func(r JudgeVerdictRecord) error { recorded = append(recorded, r); return nil },
				})
				if tc.wantOK {
					if err != nil || !rep.OK {
						t.Fatalf("Gate PASS failed: err=%v rep=%+v", err, rep)
					}
				} else if !errors.Is(err, ErrFailed) || rep.OK {
					t.Fatalf("Gate FAIL expected ErrFailed, got err=%v rep=%+v", err, rep)
				}
				if rep.JudgeModel != tc.wantModel {
					t.Errorf("JudgeModel = %q, want %q", rep.JudgeModel, tc.wantModel)
				}
				if len(recorded) != 1 || recorded[0].WorkerModel != tc.workerModel || recorded[0].WorkerSessionID != tc.workerSess {
					t.Errorf("unexpected verdict attribution: %+v", recorded)
				}
			})
		}

		t.Run("panel honors AgyPath RealHome and Env", func(t *testing.T) {
			t.Parallel()
			repo, wt, _ := setupPanelTestRepo(t, "feat-seam-panel")
			home := seedCrossSubfamilyHome(t)
			realHome := t.TempDir()
			stageFakeJudgeAuth(t, realHome)
			agyPath := writeFakeGateAgy(t, filepath.Join(t.TempDir(), "bin"), modelsText, usageText, `{"verdict":"PASS","reason":"panel seam ok"}`)

			var recorded []JudgeVerdictRecord
			rep, err := Gate(ctx, GateOptions{
				Dir:           repo,
				Target:        wt,
				Home:          home,
				RealHome:      realHome,
				AgyPath:       agyPath,
				Env:           envMap(map[string]string{"FYR_WORKER_MODEL": "gemini-4-carbon-high", "FYR_WORKER_SESSION": "sess-panel"}),
				Lease:         []string{"pkg/**"},
				Judge:         "Mul returns a * b",
				JudgePanel:    true,
				RecordVerdict: func(r JudgeVerdictRecord) error { recorded = append(recorded, r); return nil },
			})
			if err != nil || !rep.OK || rep.JudgePanel == nil || rep.JudgePanel.Verdict != "PASS" {
				t.Fatalf("panel seam failed: err=%v rep=%+v", err, rep)
			}
			final := recorded[len(recorded)-1]
			if final.RowKind != "panel_final" || final.WorkerModel != "gemini-4-carbon-high" || final.WorkerSessionID != "sess-panel" {
				t.Errorf("panel_final attribution = %+v", final)
			}
		})

		t.Run("must-fail missing AgyPath and missing auth RealHome refuse", func(t *testing.T) {
			t.Parallel()
			repo, wt, home := setupPanelTestRepo(t, "feat-seam-fail")
			missingAgy := filepath.Join(t.TempDir(), "no-such-bin", "agy")
			if _, err := Gate(ctx, GateOptions{
				Dir: repo, Target: wt, Home: home, RealHome: t.TempDir(), AgyPath: missingAgy,
				Lease: []string{"pkg/**"}, Judge: "Mul returns a * b",
			}); !errors.Is(err, ErrRefused) {
				t.Fatalf("missing AgyPath err = %v, want ErrRefused", err)
			}
			agyPath := writeFakeGateAgy(t, filepath.Join(t.TempDir(), "bin"), modelsText, usageText, `{"verdict":"PASS","reason":"unused"}`)
			if _, err := Gate(ctx, GateOptions{
				Dir: repo, Target: wt, Home: home, RealHome: t.TempDir(), AgyPath: agyPath,
				Lease: []string{"pkg/**"}, Judge: "Mul returns a * b", JudgeModel: "gemini-4-carbon-high",
			}); !errors.Is(err, ErrRefused) || !errors.Is(err, isolate.ErrNoAuthToken) {
				t.Fatalf("missing auth RealHome err = %v, want ErrRefused+ErrNoAuthToken", err)
			}
		})
	})

	t.Run("concurrent isolated CheckIntentOptions AgyPath RealHome and Env injection", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name        string
			workerModel string
			workerSess  string
			wantModel   string
		}{
			{"intent-A", "gemini-4-carbon-high", "intent-sess-A", "gemini-4-argon-high"},
			{"intent-B", "gemini-4-argon-high", "intent-sess-B", "gemini-4-carbon-high"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				repo := initTestGoRepo(t)
				writeFile(t, filepath.Join(repo, "main.go"), "package main\nfunc Add(a, b int) int { return a + b + 1 }\nfunc main() {}\n")
				home := seedCrossSubfamilyHome(t)
				realHome := t.TempDir()
				stageFakeJudgeAuth(t, realHome)
				agyPath := writeFakeIntentAgy(t, modelsText, usageText, `{"conversation_id":"c1","status":"SUCCESS","structured_output":{"verdict":"ALIGNED","confidence":"high","summary":"ok","drifts":[],"course_correction":""}}`)

				var recorded []JudgeVerdictRecord
				rep, err := CheckIntent(ctx, CheckIntentOptions{
					Dir:           repo,
					Home:          home,
					RealHome:      realHome,
					AgyPath:       agyPath,
					Env:           envMap(map[string]string{"FYR_WORKER_MODEL": tc.workerModel, "FYR_WORKER_SESSION": tc.workerSess}),
					Intent:        "Update Add",
					Force:         true,
					RecordVerdict: func(r JudgeVerdictRecord) error { recorded = append(recorded, r); return nil },
				})
				if err != nil || !rep.OK || rep.Model != tc.wantModel {
					t.Fatalf("CheckIntent seam failed: err=%v rep=%+v (want model %s)", err, rep, tc.wantModel)
				}
				if len(recorded) != 1 || recorded[0].WorkerModel != tc.workerModel || recorded[0].WorkerSessionID != tc.workerSess {
					t.Errorf("unexpected intent verdict attribution: %+v", recorded)
				}
			})
		}

		t.Run("must-fail CheckIntent missing AgyPath refuses", func(t *testing.T) {
			t.Parallel()
			repo := initTestGoRepo(t)
			writeFile(t, filepath.Join(repo, "main.go"), "package main\nfunc Add(a, b int) int { return a + b + 1 }\nfunc main() {}\n")
			missingAgy := filepath.Join(t.TempDir(), "no-agy", "agy")
			if _, err := CheckIntent(ctx, CheckIntentOptions{
				Dir: repo, Home: t.TempDir(), RealHome: t.TempDir(), AgyPath: missingAgy,
				Intent: "Update Add", Force: true,
			}); !errors.Is(err, ErrRefused) {
				t.Fatalf("CheckIntent missing AgyPath err = %v, want ErrRefused", err)
			}
		})
	})

	t.Run("clean fallback when AgyPath RealHome and Env are unset", func(t *testing.T) {
		t.Parallel()
		// Nil Env falls back to os.Getenv without panicking.
		if got, want := resolveGateEnv(nil, "PATH"), os.Getenv("PATH"); got != want {
			t.Errorf("resolveGateEnv(nil, PATH) = %q, want %q", got, want)
		}
		// Explicit Env overrides os.Getenv even for empty return.
		if got := resolveGateEnv(envMap(map[string]string{"FYR_WORKER_MODEL": "m-override"}), "FYR_WORKER_MODEL"); got != "m-override" {
			t.Errorf("resolveGateEnv(override) = %q, want m-override", got)
		}
		// RealHome precedence: explicit RealHome > Env("HOME") > os.UserHomeDir().
		if got := resolveRealHomeWithEnv("/explicit/home", envMap(map[string]string{"HOME": "/env/home"})); got != "/explicit/home" {
			t.Errorf("resolveRealHomeWithEnv explicit = %q, want /explicit/home", got)
		}
		if got := resolveRealHomeWithEnv("", envMap(map[string]string{"HOME": "/env/home"})); got != "/env/home" {
			t.Errorf("resolveRealHomeWithEnv env HOME = %q, want /env/home", got)
		}
		if got := resolveRealHomeWithEnv("", envMap(map[string]string{})); got != "" {
			t.Errorf("resolveRealHomeWithEnv empty env HOME = %q, want empty", got)
		}
		wantHome, _ := os.UserHomeDir()
		if got := resolveRealHomeWithEnv("", nil); got != strings.TrimSpace(wantHome) {
			t.Errorf("resolveRealHomeWithEnv nil = %q, want %q", got, strings.TrimSpace(wantHome))
		}
		// Empty AgyPath falls back to exec.LookPath("agy").
		gotPath, gotErr := resolveGateAgyPath("")
		wantPath, wantErr := exec.LookPath("agy")
		if gotPath != wantPath || (gotErr == nil) != (wantErr == nil) {
			t.Errorf("resolveGateAgyPath('') = (%q, %v), want (%q, %v)", gotPath, gotErr, wantPath, wantErr)
		}
	})
}

func TestGateJudgeErrorFailureCauseBucketsAndPolicyPreflight(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("judgeFailureCause classifies all ERROR buckets and preserves legacy fallback", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name    string
			verdict string
			denied  bool
			reason  string
			want    string
		}{
			{"pass_empty", "PASS", false, "ok", ""},
			{"escalate_empty", "ESCALATE", true, "timeout", ""},
			{"fail_semantic", "FAIL", false, "missing test", "semantic"},
			{"fail_denied", "FAIL", true, "judge attempted disallowed tool action(s): Bash", "denied_actions"},
			{"error_empty_compat", "ERROR", false, "", "schema_transport"},
			{"error_unclassified_compat", "ERROR", false, "unexpected transport blip", "schema_transport"},
			{"error_policy_disabled_family", "ERROR", false, `judge model unavailable: model blocked by policy (disabled_family): model "claude-opus-5-5-high" belongs to disabled family "anthropic"`, "policy_blocked"},
			{"error_policy_interactive_only", "ERROR", false, `interactive-only model "gemini-pro-orchestrator-neon" is not allowed in headless mode`, "policy_blocked"},
			{"error_policy_tier_alias", "ERROR", false, `bare tier alias "pro" is forbidden`, "policy_blocked"},
			{"error_policy_cli_check", "ERROR", false, "fyr models policy check exited 1", "policy_blocked"},
			{"error_timeout_after", "ERROR", false, "judge timed out after 3m0s", "timeout"},
			{"error_timeout_deadline", "ERROR", false, "context deadline exceeded", "timeout"},
			{"error_timeout_short", "ERROR", false, "judge timeout", "timeout"},
			{"error_malformed_json", "ERROR", false, "invalid judge JSON: unexpected EOF", "malformed_verdict"},
			{"error_malformed_empty", "ERROR", false, "empty judge response", "malformed_verdict"},
			{"error_malformed_trailing", "ERROR", false, "unexpected trailing tokens in judge JSON", "malformed_verdict"},
			{"error_malformed_structured_output", "ERROR", false, "empty structured_output in judge response", "malformed_verdict"},
			{"error_malformed_verdict_val", "ERROR", false, `invalid judge verdict "MAYBE"`, "malformed_verdict"},
			{"error_malformed_seat_verdict", "ERROR", false, `invalid seat verdict "BOGUS"`, "malformed_verdict"},
			{"error_runner_exit", "ERROR", false, "judge exit 1", "runner_error"},
			{"error_runner_exit_status", "ERROR", false, "exit status 2", "runner_error"},
			{"error_runner_agy_status", "ERROR", false, "judge agy status ERROR: upstream 503", "runner_error"},
			{"error_runner_agy_error", "ERROR", false, "judge agy error: sandbox crashed", "runner_error"},
			{"error_runner_json_schema", "ERROR", false, "Error: --json-schema failed", "runner_error"},
			{"error_runner_canceled", "ERROR", false, "context canceled", "runner_error"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				if got := judgeFailureCause(tc.verdict, tc.denied, tc.reason); got != tc.want {
					t.Errorf("judgeFailureCause(%q, %v, %q) = %q, want %q", tc.verdict, tc.denied, tc.reason, got, tc.want)
				}
			})
		}
	})

	t.Run("headless policy preflight wraps ErrPolicyBlocked and emits policy_blocked verdict", func(t *testing.T) {
		t.Parallel()
		repo, wt, home := setupPanelTestRepo(t, "feat-policy-preflight")
		if err := models.SavePolicy(home, models.Policy{
			DisabledFamilies: []string{"anthropic", "other"},
			DisabledModels:   []string{"gemini-3*"},
			AllowedModels:    []string{"gemini-4-*"},
			FailoverPolicy:   "strict",
			DiversityMode:    "cross_subfamily",
			QuotaShedding:    models.QuotaSheddingPolicy{SoftHeadroomPct: 40, HardHeadroomPct: 20},
		}); err != nil {
			t.Fatal(err)
		}

		for _, bad := range []string{"claude-opus-5-5-high", "gemini-3.1-pro-high", "gemini-pro-orchestrator-neon", "pro"} {
			var recorded []JudgeVerdictRecord
			called := false
			rep, err := Gate(ctx, GateOptions{
				Dir: repo, Target: wt, Home: home, Lease: []string{"pkg/**"},
				Judge: "Mul ok", JudgeModel: bad,
				JudgeRunner: func(context.Context, JudgeRequest) (JudgeResult, error) {
					called = true
					return JudgeResult{Verdict: "PASS"}, nil
				},
				RecordVerdict: func(r JudgeVerdictRecord) error {
					recorded = append(recorded, r)
					return nil
				},
			})
			if !errors.Is(err, ErrRefused) || !errors.Is(err, models.ErrPolicyBlocked) || called {
				t.Fatalf("JudgeModel=%q: err=%v called=%v, want ErrRefused+ErrPolicyBlocked with runner skipped", bad, err, called)
			}
			if rep.JudgeVerdict != "ERROR" {
				t.Errorf("JudgeModel=%q: rep.JudgeVerdict=%q, want ERROR", bad, rep.JudgeVerdict)
			}
			if len(recorded) != 1 || recorded[0].Verdict != "ERROR" || recorded[0].FailureCause != "policy_blocked" || recorded[0].Model != bad {
				t.Fatalf("JudgeModel=%q: recorded=%+v, want 1 ERROR/policy_blocked record", bad, recorded)
			}
		}

		// Auto-resolved headless judge when all agy-listed models are blocked by policy must also fail closed and record policy_blocked.
		blockedAgy := writeFakeGateAgy(t, filepath.Join(t.TempDir(), "bin"), "claude-opus-5-5-high\tClaude Opus 5.5 (High)\n", "", `{"verdict":"PASS","reason":"unused"}`)
		var autoRecs []JudgeVerdictRecord
		_, err := Gate(ctx, GateOptions{
			Dir: repo, Target: wt, Home: home, RealHome: t.TempDir(), AgyPath: blockedAgy,
			Lease: []string{"pkg/**"}, Judge: "Mul ok",
			RecordVerdict: func(r JudgeVerdictRecord) error {
				autoRecs = append(autoRecs, r)
				return nil
			},
		})
		if !errors.Is(err, ErrRefused) || !errors.Is(err, models.ErrPolicyBlocked) {
			t.Fatalf("auto policy-blocked err=%v, want ErrRefused+ErrPolicyBlocked", err)
		}
		if len(autoRecs) != 1 || autoRecs[0].Verdict != "ERROR" || autoRecs[0].FailureCause != "policy_blocked" || autoRecs[0].Model == "" {
			t.Fatalf("auto policy-blocked recorded=%+v, want 1 ERROR/policy_blocked record with non-empty Model", autoRecs)
		}

		// Corrupt models-policy.json fails fast at preflight before invoking agy.
		corruptHome := t.TempDir()
		polPath := filepath.Join(corruptHome, harness.StateDir, "models-policy.json")
		writeFile(t, polPath, "{not valid json\n")
		marker := filepath.Join(t.TempDir(), "agy-ran")
		spyAgy := filepath.Join(t.TempDir(), "agy")
		writeFile(t, spyAgy, "#!/bin/sh\necho ran > "+shSingleQuote(marker)+"\nexit 0\n")
		if err := os.Chmod(spyAgy, 0o755); err != nil {
			t.Fatal(err)
		}
		if _, err := Gate(ctx, GateOptions{
			Dir: repo, Target: wt, Home: corruptHome, RealHome: t.TempDir(), AgyPath: spyAgy,
			Lease: []string{"pkg/**"}, Judge: "Mul ok",
		}); !errors.Is(err, ErrRefused) {
			t.Fatalf("corrupt policy err=%v, want ErrRefused", err)
		}
		if _, statErr := os.Stat(marker); !os.IsNotExist(statErr) {
			t.Fatalf("agy was invoked despite corrupt models-policy.json")
		}
	})

	t.Run("Gate emits timeout runner_error malformed_verdict and schema_transport failure_cause", func(t *testing.T) {
		t.Parallel()
		repo, wt, home := setupPanelTestRepo(t, "feat-error-causes")
		realHome := t.TempDir()
		stageFakeJudgeAuth(t, realHome)

		runnerCases := []struct {
			name      string
			runner    func(context.Context, JudgeRequest) (JudgeResult, error)
			wantCause string
		}{
			{
				name: "timeout_err",
				runner: func(context.Context, JudgeRequest) (JudgeResult, error) {
					return JudgeResult{}, context.DeadlineExceeded
				},
				wantCause: "timeout",
			},
			{
				name: "runner_opaque_err",
				runner: func(context.Context, JudgeRequest) (JudgeResult, error) {
					return JudgeResult{}, errors.New("sandbox exploded")
				},
				wantCause: "runner_error",
			},
			{
				name: "malformed_verdict_result",
				runner: func(context.Context, JudgeRequest) (JudgeResult, error) {
					return JudgeResult{Verdict: "ERROR", Reason: "invalid judge JSON: bad token"}, nil
				},
				wantCause: "malformed_verdict",
			},
			{
				name: "empty_error_compat_schema_transport",
				runner: func(context.Context, JudgeRequest) (JudgeResult, error) {
					return JudgeResult{Verdict: "ERROR"}, nil
				},
				wantCause: "schema_transport",
			},
		}
		for _, tc := range runnerCases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				var recorded []JudgeVerdictRecord
				rep, err := Gate(ctx, GateOptions{
					Dir: repo, Target: wt, Home: home, RealHome: realHome, Lease: []string{"pkg/**"},
					Judge: "Mul ok", JudgeModel: "gemini-4-carbon-high",
					JudgeRunner: tc.runner,
					RecordVerdict: func(r JudgeVerdictRecord) error {
						recorded = append(recorded, r)
						return nil
					},
				})
				if !errors.Is(err, ErrFailed) || rep.OK || rep.JudgeVerdict != "ERROR" {
					t.Fatalf("Gate(%s) = (err=%v, rep=%+v), want ErrFailed+ERROR", tc.name, err, rep)
				}
				if len(recorded) != 1 || recorded[0].FailureCause != tc.wantCause {
					t.Fatalf("Gate(%s) recorded=%+v, want FailureCause=%q", tc.name, recorded, tc.wantCause)
				}
			})
		}

		// Isolated fake agy: nonzero exit -> runner_error; invalid JSON on exit 0 -> malformed_verdict.
		for _, tc := range []struct {
			name      string
			script    string
			wantCause string
		}{
			{
				name:      "isolated_nonzero_exit_runner_error",
				script:    "echo 'boom crash' >&2; exit 2",
				wantCause: "runner_error",
			},
			{
				name:      "isolated_invalid_json_malformed_verdict",
				script:    "printf 'not-json\\n'; exit 0",
				wantCause: "malformed_verdict",
			},
			{
				name:      "isolated_agy_status_error_runner_error",
				script:    `printf '{"conversation_id":"c1","status":"ERROR","error":"upstream 503"}\n'; exit 0`,
				wantCause: "runner_error",
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				binDir := filepath.Join(t.TempDir(), "bin")
				if err := os.MkdirAll(binDir, 0o755); err != nil {
					t.Fatal(err)
				}
				agyPath := filepath.Join(binDir, "agy")
				fullScript := "#!/bin/sh\nif [ \"$1\" = \"-p\" ]; then\n  " + tc.script + "\nfi\nexit 1\n"
				if err := os.WriteFile(agyPath, []byte(fullScript), 0o755); err != nil {
					t.Fatal(err)
				}
				var recorded []JudgeVerdictRecord
				rep, err := Gate(ctx, GateOptions{
					Dir: repo, Target: wt, Home: t.TempDir(), RealHome: realHome, AgyPath: agyPath,
					Lease: []string{"pkg/**"}, Judge: "Mul ok", JudgeModel: "gemini-4-carbon-high",
					RecordVerdict: func(r JudgeVerdictRecord) error {
						recorded = append(recorded, r)
						return nil
					},
				})
				if !errors.Is(err, ErrFailed) || rep.OK || rep.JudgeVerdict != "ERROR" {
					t.Fatalf("Gate(%s) = (err=%v, rep=%+v), want ErrFailed+ERROR", tc.name, err, rep)
				}
				if len(recorded) != 1 || recorded[0].FailureCause != tc.wantCause {
					t.Fatalf("Gate(%s) recorded=%+v, want FailureCause=%q", tc.name, recorded, tc.wantCause)
				}
			})
		}
	})

	t.Run("panel seats classify timeout runner_error malformed_verdict and empty ERROR", func(t *testing.T) {
		t.Parallel()
		repo, wt, home := setupPanelTestRepo(t, "feat-panel-error-causes")
		var recorded []JudgeVerdictRecord
		rep, err := Gate(ctx, GateOptions{
			Dir: repo, Target: wt, Home: home, Lease: []string{"pkg/**"},
			Judge: "Mul ok", JudgePanel: true,
			JudgeModels: []string{"gemini-4-neon-high", "gemini-4-carbon-high", "gemini-4-hydrogen-high"},
			JudgeRunner: func(_ context.Context, req JudgeRequest) (JudgeResult, error) {
				switch req.Seat {
				case 1:
					return JudgeResult{}, context.DeadlineExceeded
				case 2:
					return JudgeResult{}, errors.New("seat subprocess crashed")
				default:
					return JudgeResult{Verdict: "BOGUS"}, nil
				}
			},
			RecordVerdict: func(r JudgeVerdictRecord) error {
				recorded = append(recorded, r)
				return nil
			},
		})
		if !errors.Is(err, ErrFailed) || rep.OK || rep.JudgePanel == nil || rep.JudgePanel.Verdict != "ESCALATE" {
			t.Fatalf("panel error seats: err=%v rep=%+v", err, rep)
		}
		gotRound1 := map[int]string{}
		var finalRec *JudgeVerdictRecord
		for i := range recorded {
			r := &recorded[i]
			if r.RowKind == "panel_seat" && r.PanelRound == 1 {
				gotRound1[r.PanelSeat] = r.FailureCause
			}
			if r.RowKind == "panel_final" {
				finalRec = r
			}
		}
		if gotRound1[1] != "timeout" || gotRound1[2] != "runner_error" || gotRound1[3] != "malformed_verdict" {
			t.Fatalf("round 1 seat failure causes = %v, want {1:timeout 2:runner_error 3:malformed_verdict}", gotRound1)
		}
		if finalRec == nil || finalRec.Verdict != "ESCALATE" || finalRec.FailureCause != "" {
			t.Fatalf("panel_final = %+v, want ESCALATE with empty FailureCause", finalRec)
		}
	})
}
