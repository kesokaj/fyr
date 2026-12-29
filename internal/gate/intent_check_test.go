package gate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/kesokaj/fyr/internal/brain"
	"github.com/kesokaj/fyr/internal/isolate"
	"github.com/kesokaj/fyr/internal/models"
	"github.com/kesokaj/fyr/internal/search"
	"github.com/kesokaj/fyr/internal/trail"
)

func testIntentSHA256(s string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(s)))
	return hex.EncodeToString(sum[:])
}

func writeFakeIntentAgy(t *testing.T, modelsOut, usageOut, jsonOut string) string {
	t.Helper()
	binDir := filepath.Join(t.TempDir(), "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\n" +
		"if [ \"$1\" = \"models\" ]; then printf '%s' " + shSingleQuote(modelsOut) + "; exit 0; fi\n" +
		"if [ \"$1\" = \"-p\" ] && [ \"$2\" = \"/usage\" ]; then printf '%s' " + shSingleQuote(usageOut) + "; exit 0; fi\n" +
		"if [ \"$1\" = \"-p\" ]; then printf '%s\\n' " + shSingleQuote(jsonOut) + "; exit 0; fi\n" +
		"exit 1\n"
	p := filepath.Join(binDir, "agy")
	if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestCheckIntentResolutionAndTier(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("missing intent anchor and conflicting flags refuse", func(t *testing.T) {
		t.Parallel()
		repo, home := initTestGoRepo(t), t.TempDir()
		writeFile(t, filepath.Join(repo, "main.go"), "package main\nfunc Add(a, b int) int { return a - b }\nfunc main() {}\n")
		for _, opts := range []CheckIntentOptions{
			{Dir: repo, Home: home, Model: "m"},
			{Dir: repo, Home: home, Model: "m", PlanID: "PLAN-1"},
			{Dir: repo, Home: home, Model: "m", Intent: "a", IntentFile: "b.txt"},
			{Dir: repo, Home: home, Model: "m", ReadTurnIntent: func(string, string, string) (TurnIntentLookup, error) {
				return TurnIntentLookup{}, nil
			}},
		} {
			if _, err := CheckIntent(ctx, opts); !errors.Is(err, ErrRefused) {
				t.Errorf("CheckIntent(%+v) err = %v, want ErrRefused", opts, err)
			}
		}
		if _, err := CheckIntent(ctx, CheckIntentOptions{Dir: repo, Home: home, Model: "m", Intent: "ok", Tier: "light"}); !errors.Is(err, ErrRefused) {
			t.Fatalf("invalid tier err = %v, want ErrRefused", err)
		}
	})

	t.Run("symlink intent-file refused and ReadTurnIntent + tier resolution work", func(t *testing.T) {
		t.Parallel()
		repo, home := initTestGoRepo(t), t.TempDir()
		writeFile(t, filepath.Join(repo, "main.go"), "package main\nfunc Add(a, b int) int { return a - b }\nfunc main() {}\n")
		outside := filepath.Join(t.TempDir(), "outside.txt")
		writeFile(t, outside, "goal")
		sym := filepath.Join(t.TempDir(), "sym.txt")
		if err := os.Symlink(outside, sym); err == nil {
			if _, err := CheckIntent(ctx, CheckIntentOptions{Dir: repo, Home: home, Model: "m", IntentFile: sym}); !errors.Is(err, ErrRefused) {
				t.Fatalf("symlink IntentFile err = %v, want ErrRefused", err)
			}
		}

		modelsText := "claude-opus-5-5-high\tClaude Opus (High)\nclaude-sonnet-5-5-high\tClaude Sonnet (High)\n"
		usageText := "Claude and GPT models\tWeekly Limit Remaining\t50%\tx\nClaude and GPT models\tFive Hour Limit Remaining\t70%\tx\n"
		agyPath := writeFakeIntentAgy(t, modelsText, usageText, "")

		var gotReq IntentJudgeRequest
		rep, err := CheckIntent(ctx, CheckIntentOptions{
			Dir: repo, Home: home, AgyPath: agyPath, Tier: "flash", PlanID: "PLAN-7", ConvID: "conv-1", Force: true,
			ReadTurnIntent: func(root, convID, planID string) (TurnIntentLookup, error) {
				if root != repo || convID != "conv-1" || planID != "PLAN-7" {
					t.Fatalf("unexpected lookup args: %q %q %q", root, convID, planID)
				}
				return TurnIntentLookup{RawPrompt: "Fix Add", ImprovedPrompt: "[VET]\nkeep pure", PivotFiles: []string{"main.go"}, ConversationID: "conv-1", TurnNum: 2}, nil
			},
			JudgeRunner: func(_ context.Context, req IntentJudgeRequest) (IntentJudgeResult, error) {
				gotReq = req
				return IntentJudgeResult{Model: req.Model, Verdict: "ALIGNED", Confidence: "high", Summary: "ok"}, nil
			},
		})
		if err != nil || !rep.OK || rep.Model != "claude-opus-5-5-high" || gotReq.TurnNum != 2 || len(gotReq.PivotFiles) != 1 {
			t.Fatalf("deprecated tier + lookup failed: err=%v rep=%+v req=%+v", err, rep, gotReq)
		}

		intentFile := filepath.Join(t.TempDir(), "intent.txt")
		writeFile(t, intentFile, "Subtract instead of add")
		rep2, err := CheckIntent(ctx, CheckIntentOptions{
			Dir: repo, Home: home, AgyPath: agyPath, IntentFile: intentFile, Force: true,
			JudgeRunner: func(_ context.Context, req IntentJudgeRequest) (IntentJudgeResult, error) {
				return IntentJudgeResult{Model: req.Model, Verdict: "ALIGNED", Confidence: "high", Summary: "ok"}, nil
			},
		})
		if err != nil || !rep2.OK || rep2.Model != "claude-opus-5-5-high" {
			t.Fatalf("default pro + IntentFile failed: err=%v rep=%+v", err, rep2)
		}
	})
}

func TestCheckIntentCleanCacheAndForce(t *testing.T) {
	t.Parallel()
	ctx, repo, home := context.Background(), initTestGoRepo(t), t.TempDir()
	const intent = "Implement Sub in main.go"

	calls := 0
	runner := func(_ context.Context, req IntentJudgeRequest) (IntentJudgeResult, error) {
		calls++
		return IntentJudgeResult{Model: req.Model, Verdict: "ALIGNED", Confidence: "high", Summary: "matches"}, nil
	}

	// Clean tree + ignored scratch/secret files -> ALIGNED without calling judge or writing stamp.
	writeFile(t, filepath.Join(repo, ".env"), "SEC"+"RET=abc12345\n")
	writeFile(t, filepath.Join(repo, ".agents", "scratch", "note.txt"), "scratch\n")
	repClean, err := CheckIntent(ctx, CheckIntentOptions{Dir: repo, Intent: intent, JudgeRunner: runner})
	if err != nil || !repClean.OK || repClean.Verdict != "ALIGNED" || repClean.Summary != "no changes to evaluate" || repClean.Cached || repClean.StampPath != "" || calls != 0 {
		t.Fatalf("clean tree failed: err=%v calls=%d rep=%+v", err, calls, repClean)
	}
	if _, err := trail.ReadIntentStamp(repo); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("clean tree should not write stamp, got err=%v", err)
	}

	// Dirty edit -> live judge + 0600 stamp written with RFC3339Nano UTC + UpdatedAtMS.
	now := time.Date(2026, 11, 29, 1, 2, 3, 456000000, time.FixedZone("CET", 3600))
	writeFile(t, filepath.Join(repo, "main.go"), "package main\nfunc Sub(a, b int) int { return a - b }\nfunc main() {}\n")
	rep1, err := CheckIntent(ctx, CheckIntentOptions{
		Dir: repo, Home: home, Model: "m-judge", Intent: intent,
		Now: func() time.Time { return now }, JudgeRunner: runner,
	})
	if err != nil || !rep1.OK || rep1.Cached || rep1.StampPath == "" || calls != 1 {
		t.Fatalf("dirty run failed: err=%v calls=%d rep=%+v", err, calls, rep1)
	}
	fi, err := os.Lstat(rep1.StampPath)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("stamp mode = %v err=%v", fi, err)
	}
	st, err := trail.ReadIntentStamp(repo)
	if err != nil || st.UpdatedAt != now.UTC().Format(time.RFC3339Nano) || st.UpdatedAtMS != now.UnixMilli() || st.GitIndexSHA256 == "" {
		t.Fatalf("unexpected stamp: %+v err=%v", st, err)
	}

	// Second call hits cache even though untracked stamp now exists on disk.
	rep2, err := CheckIntent(ctx, CheckIntentOptions{Dir: repo, Intent: intent, JudgeRunner: runner})
	if err != nil || !rep2.OK || !rep2.Cached || calls != 1 || rep2.TreeSHA256 != rep1.TreeSHA256 {
		t.Fatalf("expected cache hit: err=%v calls=%d rep=%+v", err, calls, rep2)
	}

	// SecretShaped/scratch edits do not invalidate cache; Force bypasses cache; git add, intent change, & content edit invalidate.
	writeFile(t, filepath.Join(repo, ".env"), "SEC"+"RET=changed\n")
	writeFile(t, filepath.Join(repo, ".agents", "scratch", "note.txt"), "scratch-changed\n")
	repSec, err := CheckIntent(ctx, CheckIntentOptions{Dir: repo, Intent: intent, JudgeRunner: runner})
	if err != nil || !repSec.Cached || calls != 1 {
		t.Fatalf("SecretShaped/scratch edit invalidated cache: err=%v calls=%d rep=%+v", err, calls, repSec)
	}
	repForce, err := CheckIntent(ctx, CheckIntentOptions{Dir: repo, Home: home, Model: "m-judge", Intent: intent, Force: true, JudgeRunner: runner})
	if err != nil || repForce.Cached || calls != 2 {
		t.Fatalf("Force did not rerun: err=%v calls=%d rep=%+v", err, calls, repForce)
	}
	if repInt, err := CheckIntent(ctx, CheckIntentOptions{Dir: repo, Home: home, Model: "m-judge", Intent: "Different intent", JudgeRunner: runner}); err != nil || repInt.Cached || calls != 3 {
		t.Fatalf("changed intent did not invalidate cache: err=%v calls=%d rep=%+v", err, calls, repInt)
	}
	runGit(t, repo, "add", "main.go")
	if repIdx, err := CheckIntent(ctx, CheckIntentOptions{Dir: repo, Home: home, Model: "m-judge", Intent: "Different intent", JudgeRunner: runner}); err != nil || repIdx.Cached || calls != 4 {
		t.Fatalf("git add did not invalidate cache: err=%v calls=%d rep=%+v", err, calls, repIdx)
	}
	writeFile(t, filepath.Join(repo, "main.go"), "package main\nfunc Sub(a, b int) int { return a - b + 1 }\nfunc main() {}\n")
	if repEdit, err := CheckIntent(ctx, CheckIntentOptions{Dir: repo, Home: home, Model: "m-judge", Intent: "Different intent", JudgeRunner: runner}); err != nil || repEdit.Cached || calls != 5 {
		t.Fatalf("file edit did not invalidate cache: err=%v calls=%d rep=%+v", err, calls, repEdit)
	}

	// Corrupt or symlinked stamp refuses when not Force.
	writeFile(t, rep1.StampPath, "{corrupt")
	if _, err := CheckIntent(ctx, CheckIntentOptions{Dir: repo, Intent: "Different intent", JudgeRunner: runner}); !errors.Is(err, ErrRefused) {
		t.Fatalf("corrupt stamp err = %v, want ErrRefused", err)
	}
	_ = os.Remove(rep1.StampPath)
	symTarget := filepath.Join(t.TempDir(), "real.stamp")
	writeFile(t, symTarget, "{}")
	if err := os.Symlink(symTarget, rep1.StampPath); err == nil {
		if _, err := CheckIntent(ctx, CheckIntentOptions{Dir: repo, Intent: "Different intent", Force: true, JudgeRunner: runner}); !errors.Is(err, ErrRefused) {
			t.Fatalf("symlink stamp err = %v, want ErrRefused", err)
		}
	}
}

func TestCheckIntentPromptRedactionAndTruncation(t *testing.T) {
	t.Parallel()
	ctx, repo, home := context.Background(), initTestGoRepo(t), t.TempDir()
	realHome := t.TempDir()
	stageFakeJudgeAuth(t, realHome)
	pat := "gh" + "p_" + "ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	writeFile(t, filepath.Join(repo, "main.go"), "package main\nfunc Add(a, b int) int { return a + b }\nfunc main() {}\n")
	writeFile(t, filepath.Join(repo, "sub", "untracked.go"), "package sub\n// token "+pat+"\nfunc NewHelper() {}\n")
	writeFile(t, filepath.Join(repo, "creds.key"), "PRIVATE_SECRET_DO_NOT_READ\n")
	writeFile(t, filepath.Join(repo, ".agents", "scratch", "tmp.txt"), "SCRATCH_DO_NOT_READ\n")

	var big strings.Builder
	for range 1800 {
		big.WriteString("line-€€€-🚀-0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef\n")
	}
	writeFile(t, filepath.Join(repo, "big.txt"), big.String())
	runGit(t, repo, "add", "big.txt")
	runGit(t, repo, "commit", "-m", "add big")
	writeFile(t, filepath.Join(repo, "big.txt"), strings.ReplaceAll(big.String(), "line-", "edit-"))

	for i := range 66 {
		writeFile(t, filepath.Join(repo, "many", fmt.Sprintf("f%02d.txt", i)), "hi\n")
	}

	binDir := filepath.Join(t.TempDir(), "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	agyPath := filepath.Join(binDir, "agy")
	script := "#!/bin/sh\n" +
		"if [ \"$1\" = \"models\" ]; then printf '%s' " + shSingleQuote("m-judge\tM\n") + "; exit 0; fi\n" +
		"if [ \"$1\" = \"-p\" ]; then\n" +
		"  case \"$*\" in *" + shSingleQuote(isolate.IntentVerdictSchema) + "*) ;; *) echo 'schema mismatch' >&2; exit 41 ;; esac\n" +
		"  case \"$2\" in *\"BEGIN DATA intent-anchor\"*) ;; *) echo 'missing intent-anchor' >&2; exit 42 ;; esac\n" +
		"  case \"$2\" in *\"BEGIN DATA git-diff\"*) ;; *) echo 'missing git-diff' >&2; exit 43 ;; esac\n" +
		"  case \"$2\" in *\"BEGIN DATA untracked-files\"*) ;; *) echo 'missing untracked-files' >&2; exit 44 ;; esac\n" +
		"  case \"$2\" in *" + shSingleQuote(pat) + "*) echo 'leaked secret' >&2; exit 45 ;; esac\n" +
		"  printf '%s\\n' " + shSingleQuote(`{"conversation_id":"c1","status":"SUCCESS","structured_output":{"verdict":"ALIGNED","confidence":"high","summary":"ok","drifts":[],"course_correction":""}}`) + "\n" +
		"  exit 0\n" +
		"fi\n" +
		"exit 1\n"
	if err := os.WriteFile(agyPath, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	rep, err := CheckIntent(ctx, CheckIntentOptions{Dir: repo, Home: home, RealHome: realHome, AgyPath: agyPath, Model: "m-judge", Intent: "Update big.txt and sub/untracked.go"})
	if err != nil || !rep.OK || !rep.DiffTruncated {
		t.Fatalf("big dirty check failed: err=%v rep=%+v", err, rep)
	}
	var gotReq IntentJudgeRequest
	if _, err := CheckIntent(ctx, CheckIntentOptions{
		Dir: repo, Home: home, RealHome: realHome, AgyPath: agyPath, Model: "m-judge", Intent: "Update big.txt and sub/untracked.go", Force: true,
		JudgeRunner: func(_ context.Context, req IntentJudgeRequest) (IntentJudgeResult, error) {
			gotReq = req
			return IntentJudgeResult{Model: req.Model, Verdict: "ALIGNED", Confidence: "high", Summary: "ok"}, nil
		},
	}); err != nil {
		t.Fatalf("CheckIntent capture req failed: %v", err)
	}
	prompt, err := intentBuildJudgePrompt(gotReq)
	if err != nil {
		t.Fatalf("intentBuildJudgePrompt: %v", err)
	}
	if len(prompt) >= maxGateJudgePromptBytes || !utf8.ValidString(prompt) {
		t.Fatalf("prompt violation: len=%d valid=%v", len(prompt), utf8.ValidString(prompt))
	}
	for _, want := range []string{
		"Do NOT call any filesystem, shell, or network tools (only the structured-output finish tool if provided); judge strictly from the BEGIN DATA blocks provided below.",
		"BEGIN DATA intent-anchor", "BEGIN DATA git-diff", "BEGIN DATA untracked-files", "git diff --stat:", "NewHelper", "[redacted by fyr]",
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("prompt missing %q", want)
		}
	}
	for _, forbid := range []string{pat, "PRIVATE_SECRET_DO_NOT_READ", "SCRATCH_DO_NOT_READ", "creds.key", "Do NOT call any tools, run commands, or read files"} {
		if strings.Contains(prompt, forbid) {
			t.Errorf("prompt leaked forbidden string %q", forbid)
		}
	}
	marker := "\n... [diff truncated at 96 KiB]"
	if idx := strings.Index(prompt, marker); idx <= 0 || prompt[idx-1] != '\n' {
		t.Fatalf("truncated diff did not end at newline boundary before marker (idx=%d)", idx)
	}
	st, err := trail.ReadIntentStamp(repo)
	if err != nil || len(st.TouchedFiles) != 64 || !st.TouchedTruncated {
		t.Fatalf("expected 64 capped TouchedFiles with TouchedTruncated=true, got len=%d trunc=%v err=%v", len(st.TouchedFiles), st.TouchedTruncated, err)
	}
}

func TestCheckIntentBranchIsolationVerdictsAndRefusals(t *testing.T) {
	t.Parallel()
	ctx, repo, home := context.Background(), initTestGoRepo(t), t.TempDir()
	realHome := t.TempDir()
	stageFakeJudgeAuth(t, realHome)
	wt := addWorktreeBranch(t, repo, "feat-intent")
	writeFile(t, filepath.Join(wt, "extra.go"), "package main\nfunc Extra() {}\n")
	runGit(t, wt, "add", "extra.go")
	runGit(t, wt, "commit", "-m", "add extra")

	// Pre-seed a working-tree stamp on main; branch mode must never read or overwrite it.
	seedStamp := trail.IntentStamp{
		TreeSHA256: "seed-tree", IntentSHA256: testIntentSHA256("Do X"),
		Head: runGit(t, repo, "rev-parse", "HEAD"), Verdict: "ALIGNED", Confidence: "high", Summary: "seed",
		UpdatedAt: "2026-11-29T00:00:00Z", UpdatedAtMS: 1,
	}
	if _, err := trail.WriteIntentStamp(repo, seedStamp); err != nil {
		t.Fatal(err)
	}

	var recs []JudgeVerdictRecord
	repDrift, err := CheckIntent(ctx, CheckIntentOptions{
		Dir: repo, Home: home, Target: "feat-intent", Model: "m-judge", Intent: "Do X",
		WorkerModel: "w-model", WorkerSessionID: "w-sess", Lease: []string{"main.go"},
		RecordVerdict: func(r JudgeVerdictRecord) error { recs = append(recs, r); return nil },
		JudgeRunner: func(_ context.Context, req IntentJudgeRequest) (IntentJudgeResult, error) {
			if len(req.Lease) != 1 || req.Lease[0] != "main.go" {
				t.Fatalf("unexpected lease in request: %+v", req.Lease)
			}
			return IntentJudgeResult{Model: req.Model, Verdict: "DRIFT", Confidence: "high", Summary: "edited extra.go", Drifts: []string{"extra.go outside lease"}, CourseCorrection: "revert extra.go"}, nil
		},
	})
	if err != nil || repDrift.OK || repDrift.Verdict != "DRIFT" || repDrift.Cached || repDrift.StampPath != "" {
		t.Fatalf("branch DRIFT failed: err=%v rep=%+v", err, repDrift)
	}
	if len(recs) != 1 || recs[0].Verdict != "FAIL" || recs[0].Target != "intent:feat-intent" || recs[0].CriterionHash != testIntentSHA256("Do X") || recs[0].WorkerModel != "w-model" {
		t.Fatalf("unexpected verdict record: %+v", recs)
	}
	repAligned, err := CheckIntent(ctx, CheckIntentOptions{
		Dir: repo, Home: home, Target: "feat-intent", Model: "m-judge", Intent: "Add extra",
		RecordVerdict: func(r JudgeVerdictRecord) error { recs = append(recs, r); return nil },
		JudgeRunner: func(_ context.Context, req IntentJudgeRequest) (IntentJudgeResult, error) {
			return IntentJudgeResult{Model: req.Model, Verdict: "ALIGNED", Confidence: "high", Summary: "aligned"}, nil
		},
	})
	if err != nil || !repAligned.OK || len(recs) != 2 || recs[1].Verdict != "PASS" {
		t.Fatalf("branch ALIGNED failed: err=%v rep=%+v recs=%+v", err, repAligned, recs)
	}
	gotSeed, err := trail.ReadIntentStamp(repo)
	if err != nil || gotSeed.TreeSHA256 != "seed-tree" || gotSeed.Verdict != "ALIGNED" {
		t.Fatalf("branch mode modified working-tree stamp: %+v err=%v", gotSeed, err)
	}

	// Malformed judge output & non-zero exit/timeout fail closed as BLOCKED and never write an ALIGNED stamp.
	badAgy := writeFakeIntentAgy(t, "m-judge\tM\n", "", `{"verdict":"ALIGNED","unknown_extra":1}`)
	writeFile(t, filepath.Join(repo, "main.go"), "package main\nfunc Add(a, b int) int { return a + b + 2 }\nfunc main() {}\n")
	repBlocked, err := CheckIntent(ctx, CheckIntentOptions{
		Dir: repo, Home: home, RealHome: realHome, AgyPath: badAgy, Model: "m-judge", Intent: "Update Add",
		RecordVerdict: func(r JudgeVerdictRecord) error { recs = append(recs, r); return nil },
	})
	if err != nil || repBlocked.OK || repBlocked.Verdict != "BLOCKED" || len(recs) != 3 || recs[2].Verdict != "FAIL" {
		t.Fatalf("malformed judge did not fail closed: err=%v rep=%+v recs=%+v", err, repBlocked, recs)
	}
	if afterSt, err := trail.ReadIntentStamp(repo); err != nil || afterSt.Verdict == "ALIGNED" {
		t.Fatalf("malformed judge wrote ALIGNED stamp: %+v err=%v", afterSt, err)
	}
	errBinDir := filepath.Join(t.TempDir(), "err-bin")
	if err := os.MkdirAll(errBinDir, 0o755); err != nil {
		t.Fatal(err)
	}
	errAgy := filepath.Join(errBinDir, "agy")
	errScript := "#!/bin/sh\necho 'judge timed out' >&2\nexit 1\n"
	if err := os.WriteFile(errAgy, []byte(errScript), 0o755); err != nil {
		t.Fatal(err)
	}
	if repTimeout, err := CheckIntent(ctx, CheckIntentOptions{Dir: repo, Home: home, RealHome: realHome, AgyPath: errAgy, Model: "m-judge", Intent: "Update Add", Force: true}); err != nil || repTimeout.OK || repTimeout.Verdict != "BLOCKED" {
		t.Fatalf("timeout did not fail closed: err=%v rep=%+v", err, repTimeout)
	}

	// Real pre-exec ErrNoAuthToken refuses without touching prior stamp or calling RecordVerdict.
	authAgy := writeFakeIntentAgy(t, "claude-opus-5-5-high\tClaude\n", "Claude and GPT models\tWeekly Limit Remaining\t50%\tx\nClaude and GPT models\tFive Hour Limit Remaining\t70%\tx\n", "")
	_, err = CheckIntent(ctx, CheckIntentOptions{
		Dir: repo, Home: t.TempDir(), RealHome: t.TempDir(), AgyPath: authAgy, Model: "m-judge", Intent: "Update Add", Force: true,
		RecordVerdict: func(r JudgeVerdictRecord) error { recs = append(recs, r); return nil },
	})
	if !errors.Is(err, ErrRefused) || !errors.Is(err, isolate.ErrNoAuthToken) || len(recs) != 3 {
		t.Fatalf("ErrNoAuthToken err=%v recs=%d", err, len(recs))
	}
	if prevSt, err := trail.ReadIntentStamp(repo); err != nil || prevSt.Verdict != "BLOCKED" {
		t.Fatalf("ErrNoAuthToken touched prior stamp: %+v err=%v", prevSt, err)
	}
}

func TestIntentProductionFileLineBudget(t *testing.T) {
	t.Parallel()
	const maxLOC = 350
	for _, name := range []string{"intent_check.go", "intent_prompt.go", "intent_snapshot.go"} {
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatalf("missing split file %s: %v", name, err)
		}
		lines := strings.Count(string(data), "\n")
		if len(data) > 0 && data[len(data)-1] != '\n' {
			lines++
		}
		if lines > maxLOC {
			t.Errorf("%s has %d lines, want <= %d", name, lines, maxLOC)
		}
	}
}

func TestCheckIntentEdgeCasesAndGuards(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("clean branch mode returns ALIGNED without stamp or judge", func(t *testing.T) {
		t.Parallel()
		repo := initTestGoRepo(t)
		wt := addWorktreeBranch(t, repo, "feat-empty")
		_ = wt
		calls := 0
		rep, err := CheckIntent(ctx, CheckIntentOptions{
			Dir: repo, Target: "feat-empty", Intent: "Do nothing",
			JudgeRunner: func(context.Context, IntentJudgeRequest) (IntentJudgeResult, error) {
				calls++
				return IntentJudgeResult{}, nil
			},
		})
		if err != nil || !rep.OK || rep.Verdict != "ALIGNED" || rep.Summary != "no changes to evaluate" || rep.StampPath != "" || rep.Cached || calls != 0 {
			t.Fatalf("clean branch mode failed: err=%v calls=%d rep=%+v", err, calls, rep)
		}
		if _, err := trail.ReadIntentStamp(repo); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("clean branch mode wrote stamp: %v", err)
		}
	})

	t.Run("branch mode excludes committed .env, credentials.json, and .agents/scratch/", func(t *testing.T) {
		t.Parallel()
		r, home := initTestGoRepo(t), t.TempDir()
		wtOnly := addWorktreeBranch(t, r, "feat-excluded-only")
		writeFile(t, filepath.Join(wtOnly, ".env"), "BRANCH_ENV_ONLY=demo\n")
		writeFile(t, filepath.Join(wtOnly, "credentials.json"), "{\"client\":\"only-excluded\"}\n")
		writeFile(t, filepath.Join(wtOnly, ".agents", "scratch", "note.txt"), "scratch only note\n")
		runGit(t, wtOnly, "add", "-f", ".env", "credentials.json", ".agents/scratch/note.txt")
		runGit(t, wtOnly, "commit", "-m", "commit excluded files only")

		onlyCalls := 0
		repOnly, err := CheckIntent(ctx, CheckIntentOptions{
			Dir: r, Home: home, Target: "feat-excluded-only", Model: "m-judge", Intent: "Only excluded files",
			JudgeRunner: func(context.Context, IntentJudgeRequest) (IntentJudgeResult, error) {
				onlyCalls++
				return IntentJudgeResult{}, nil
			},
		})
		if err != nil || !repOnly.OK || repOnly.Verdict != "ALIGNED" || repOnly.Summary != "no changes to evaluate" || onlyCalls != 0 {
			t.Fatalf("excluded-only branch failed: err=%v calls=%d rep=%+v", err, onlyCalls, repOnly)
		}

		wtMixed := addWorktreeBranch(t, r, "feat-mixed-excluded")
		writeFile(t, filepath.Join(wtMixed, ".env"), "BRANCH_ENV_MIXED=demo\n")
		writeFile(t, filepath.Join(wtMixed, "credentials.json"), "{\"client\":\"mixed-excluded\"}\n")
		writeFile(t, filepath.Join(wtMixed, ".agents", "scratch", "note.txt"), "scratch mixed note\n")
		writeFile(t, filepath.Join(wtMixed, "main.go"), "package main\n\nfunc Add(a, b int) int { return a + b + 1 }\n\nfunc main() {}\n")
		runGit(t, wtMixed, "add", "-f", ".env", "credentials.json", ".agents/scratch/note.txt", "main.go")
		runGit(t, wtMixed, "commit", "-m", "commit mixed excluded and main.go")

		var gotReq IntentJudgeRequest
		repMixed, err := CheckIntent(ctx, CheckIntentOptions{
			Dir: r, Home: home, Target: "feat-mixed-excluded", Model: "m-judge", Intent: "Update Add",
			JudgeRunner: func(_ context.Context, req IntentJudgeRequest) (IntentJudgeResult, error) {
				gotReq = req
				return IntentJudgeResult{Verdict: "ALIGNED", Confidence: "high", Summary: "ok"}, nil
			},
		})
		if err != nil || !repMixed.OK || repMixed.Verdict != "ALIGNED" {
			t.Fatalf("mixed branch CheckIntent failed: err=%v rep=%+v", err, repMixed)
		}
		if !strings.Contains(gotReq.Diff, "main.go") {
			t.Fatalf("branch diff missing main.go:\n%s", gotReq.Diff)
		}
		for _, forbid := range []string{".env", "BRANCH_ENV_MIXED", "credentials.json", "mixed-excluded", ".agents/scratch", "scratch mixed note"} {
			if strings.Contains(gotReq.Diff, forbid) {
				t.Errorf("branch diff leaked excluded content/path %q:\n%s", forbid, gotReq.Diff)
			}
		}
	})

	t.Run("anchor, home, and prompt-size guard refusals", func(t *testing.T) {
		t.Parallel()
		repo, home := initTestGoRepo(t), t.TempDir()
		emptyFile := filepath.Join(t.TempDir(), "empty.txt")
		writeFile(t, emptyFile, "   \n\t ")
		if _, err := CheckIntent(ctx, CheckIntentOptions{Dir: repo, Home: home, IntentFile: emptyFile}); !errors.Is(err, ErrRefused) {
			t.Fatalf("empty IntentFile err = %v, want ErrRefused", err)
		}
		hugeFile := filepath.Join(t.TempDir(), "huge.txt")
		writeFile(t, hugeFile, strings.Repeat("a", maxIntentFileBytes+1))
		if _, err := CheckIntent(ctx, CheckIntentOptions{Dir: repo, Home: home, IntentFile: hugeFile}); !errors.Is(err, ErrRefused) {
			t.Fatalf("oversized IntentFile err = %v, want ErrRefused", err)
		}

		writeFile(t, filepath.Join(repo, "main.go"), "package main\nfunc main() { println(1) }\n")
		if _, err := CheckIntent(ctx, CheckIntentOptions{Dir: repo, Intent: "needs home"}); !errors.Is(err, ErrRefused) {
			t.Fatalf("missing Home on dirty tree err = %v, want ErrRefused", err)
		}
		hugeIntent := strings.Repeat("goal ", (maxGateJudgePromptBytes/5)+50)
		if _, err := CheckIntent(ctx, CheckIntentOptions{Dir: repo, Home: home, Model: "m", Intent: hugeIntent}); !errors.Is(err, ErrRefused) {
			t.Fatalf("oversized Intent prompt err = %v, want ErrRefused", err)
		}
	})

	t.Run("deleted tracked file, symlink/binary/32KiB untracked, nested .env, and result normalization", func(t *testing.T) {
		t.Parallel()
		r, home := initTestGoRepo(t), t.TempDir()
		writeFile(t, filepath.Join(r, "gone.txt"), "bye\n")
		writeFile(t, filepath.Join(r, "tracked.key"), "TRACKED_SECRET_OLD\n")
		runGit(t, r, "add", "gone.txt", "tracked.key")
		runGit(t, r, "commit", "-m", "add tracked files")
		if err := os.Remove(filepath.Join(r, "gone.txt")); err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(r, "tracked.key"), "TRACKED_SECRET_NEW\n")
		writeFile(t, filepath.Join(r, "sub", "code.go"), "package sub\n")
		writeFile(t, filepath.Join(r, "sub", ".env"), "NESTED_ENV_SEC"+"RET=1\n")
		writeFile(t, filepath.Join(r, "blob.bin"), string([]byte{'a', 0, 'b'}))
		writeFile(t, filepath.Join(r, "big_untracked.txt"), strings.Repeat("z", maxIntentUntrackedFileBytes+64))
		if err := os.Symlink("/etc/passwd", filepath.Join(r, "sym_untracked")); err != nil {
			t.Skipf("symlink unsupported: %v", err)
		}

		var gotReq IntentJudgeRequest
		rep, err := CheckIntent(ctx, CheckIntentOptions{
			Dir: r, Home: home, Model: "m-judge", Intent: "Clean up gone.txt and add sub",
			JudgeRunner: func(_ context.Context, req IntentJudgeRequest) (IntentJudgeResult, error) {
				gotReq = req
				var drifts []string
				for i := range 20 {
					drifts = append(drifts, fmt.Sprintf("drift-%02d", i))
				}
				return IntentJudgeResult{Verdict: "bogus", Confidence: "unsure", Summary: "line1\n  line2\x00", Drifts: drifts}, nil
			},
		})
		if err != nil {
			t.Fatalf("CheckIntent failed: %v", err)
		}
		if rep.OK || rep.Verdict != "BLOCKED" || rep.Confidence != "low" || len(rep.Drifts) != 16 || rep.Summary != "line1 line2?" {
			t.Fatalf("unexpected normalized report: %+v", rep)
		}
		for _, want := range []string{"gone.txt", "sub/code.go", "binary/unreadable untracked file", "skipped: non-regular/unreadable", "file preview truncated"} {
			if !strings.Contains(gotReq.Diff+gotReq.UntrackedPreview, want) {
				t.Errorf("request missing %q", want)
			}
		}
		for _, forbid := range []string{"TRACKED_SECRET_NEW", "NESTED_ENV_SECRET", "tracked.key"} {
			if strings.Contains(gotReq.Diff+gotReq.UntrackedPreview, forbid) {
				t.Errorf("request leaked %q", forbid)
			}
		}
		st, err := trail.ReadIntentStamp(r)
		if err != nil {
			t.Fatal(err)
		}
		foundDeleted := false
		for _, tf := range st.TouchedFiles {
			if tf.Path == "gone.txt" && tf.SHA256 == "DELETED" {
				foundDeleted = true
			}
		}
		if !foundDeleted {
			t.Fatalf("stamp missing DELETED marker for gone.txt: %+v", st.TouchedFiles)
		}
	})

	t.Run("stale stat cache does not mutate git index or invalidate DRIFT stamp", func(t *testing.T) {
		t.Parallel()
		r, home := initTestGoRepo(t), t.TempDir()
		writeFile(t, filepath.Join(r, "clean.go"), "package main\nfunc Clean() {}\n")
		writeFile(t, filepath.Join(r, "dirty.go"), "package main\nfunc Dirty() int { return 1 }\n")
		runGit(t, r, "add", "clean.go", "dirty.go")
		runGit(t, r, "commit", "-m", "add clean and dirty")

		past := time.Now().Add(-5 * time.Second)
		if err := os.Chtimes(filepath.Join(r, "clean.go"), past, past); err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(r, "dirty.go"), "package main\nfunc Dirty() int { return 2 }\n")

		readIndexSHA := func() string {
			t.Helper()
			data, err := os.ReadFile(filepath.Join(r, ".git", "index"))
			if err != nil {
				t.Fatalf("read .git/index: %v", err)
			}
			sum := sha256.Sum256(data)
			return hex.EncodeToString(sum[:])
		}
		preIdxSHA := readIndexSHA()

		calls := 0
		runner := func(_ context.Context, req IntentJudgeRequest) (IntentJudgeResult, error) {
			calls++
			return IntentJudgeResult{Model: req.Model, Verdict: "DRIFT", Confidence: "high", Summary: "dirty.go drifted"}, nil
		}
		rep1, err := CheckIntent(ctx, CheckIntentOptions{
			Dir: r, Home: home, Model: "m-judge", Intent: "Only touch clean.go",
			JudgeRunner: runner,
		})
		if err != nil || rep1.OK || rep1.Verdict != "DRIFT" || rep1.Cached || calls != 1 {
			t.Fatalf("first CheckIntent failed: err=%v calls=%d rep=%+v", err, calls, rep1)
		}

		postIdxSHA := readIndexSHA()
		if postIdxSHA != preIdxSHA {
			t.Errorf(".git/index mutated during CheckIntent: pre=%s post=%s", preIdxSHA, postIdxSHA)
		}
		st, err := trail.ReadIntentStamp(r)
		if err != nil {
			t.Fatalf("ReadIntentStamp failed: %v", err)
		}
		if st.GitIndexSHA256 != postIdxSHA {
			t.Errorf("stamp GitIndexSHA256 = %s, want %s", st.GitIndexSHA256, postIdxSHA)
		}
		if !trail.IsIntentStampLiveOnDisk(r, st) {
			t.Errorf("IsIntentStampLiveOnDisk returned false for fresh stamp %+v", st)
		}

		rep2, err := CheckIntent(ctx, CheckIntentOptions{
			Dir: r, Home: home, Model: "m-judge", Intent: "Only touch clean.go",
			JudgeRunner: runner,
		})
		if err != nil || rep2.OK || rep2.Verdict != "DRIFT" || !rep2.Cached || calls != 1 {
			t.Fatalf("second CheckIntent did not hit cache: err=%v calls=%d rep=%+v", err, calls, rep2)
		}
	})
}

func TestIntentFilesCleanOfSecretPatterns(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"intent_check.go", "intent_prompt.go", "intent_snapshot.go", "intent_check_test.go"} {
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		for i, line := range strings.Split(string(data), "\n") {
			if lineHasSecret(line) {
				t.Errorf("%s:%d matches gate secret pattern", name, i+1)
			}
		}
	}
}

func TestCheckIntentStagedRevertedAndScopeCache(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("staged-then-reverted diff alongside unstaged change", func(t *testing.T) {
		t.Parallel()
		r, home := initTestGoRepo(t), t.TempDir()
		writeFile(t, filepath.Join(r, "a.go"), "package main\n// v1\n")
		writeFile(t, filepath.Join(r, "b.go"), "package main\n// b1\n")
		runGit(t, r, "add", "a.go", "b.go")
		runGit(t, r, "commit", "-m", "seed a and b")

		// Stage a.go (v1 -> v2), revert worktree a.go back to v1, and modify b.go (b1 -> b2, unstaged).
		writeFile(t, filepath.Join(r, "a.go"), "package main\n// v2\n")
		runGit(t, r, "add", "a.go")
		writeFile(t, filepath.Join(r, "a.go"), "package main\n// v1\n")
		writeFile(t, filepath.Join(r, "b.go"), "package main\n// b2\n")

		readIdxSHA := func() string {
			t.Helper()
			data, err := os.ReadFile(filepath.Join(r, ".git", "index"))
			if err != nil {
				t.Fatalf("read .git/index: %v", err)
			}
			sum := sha256.Sum256(data)
			return hex.EncodeToString(sum[:])
		}
		preIdxSHA := readIdxSHA()

		var gotReq IntentJudgeRequest
		rep, err := CheckIntent(ctx, CheckIntentOptions{
			Dir: r, Home: home, Model: "m-judge", Intent: "Update a.go and b.go",
			JudgeRunner: func(_ context.Context, req IntentJudgeRequest) (IntentJudgeResult, error) {
				gotReq = req
				return IntentJudgeResult{Model: req.Model, Verdict: "ALIGNED", Confidence: "high", Summary: "ok"}, nil
			},
		})
		if err != nil || !rep.OK {
			t.Fatalf("CheckIntent failed: err=%v rep=%+v", err, rep)
		}
		if postIdxSHA := readIdxSHA(); postIdxSHA != preIdxSHA {
			t.Errorf(".git/index mutated: pre=%s post=%s", preIdxSHA, postIdxSHA)
		}
		if !strings.Contains(gotReq.Diff, "+// v2") {
			t.Errorf("JudgeRunner diff missing a.go staged diff (+// v2):\n%s", gotReq.Diff)
		}
		if !strings.Contains(gotReq.Diff, "+// b2") {
			t.Errorf("JudgeRunner diff missing b.go unstaged diff (+// b2):\n%s", gotReq.Diff)
		}
	})

	t.Run("scope cache key includes lease and pivotFiles", func(t *testing.T) {
		t.Parallel()
		r, home := initTestGoRepo(t), t.TempDir()
		writeFile(t, filepath.Join(r, "main.go"), "package main\nfunc main() { println(1) }\n")

		calls := 0
		runner := func(_ context.Context, req IntentJudgeRequest) (IntentJudgeResult, error) {
			calls++
			return IntentJudgeResult{Model: req.Model, Verdict: "ALIGNED", Confidence: "high", Summary: "ok"}, nil
		}

		rep1, err := CheckIntent(ctx, CheckIntentOptions{Dir: r, Home: home, Model: "m-judge", Intent: "Update main", JudgeRunner: runner})
		if err != nil || rep1.Cached || calls != 1 {
			t.Fatalf("run 1 (no lease): err=%v calls=%d rep=%+v", err, calls, rep1)
		}
		rep2, err := CheckIntent(ctx, CheckIntentOptions{Dir: r, Home: home, Model: "m-judge", Intent: "Update main", Lease: []string{"main.go"}, JudgeRunner: runner})
		if err != nil || rep2.Cached || calls != 2 {
			t.Fatalf("run 2 (lease main.go) should miss cache: err=%v calls=%d rep=%+v", err, calls, rep2)
		}
		rep3, err := CheckIntent(ctx, CheckIntentOptions{Dir: r, Home: home, Model: "m-judge", Intent: "Update main", Lease: []string{"sub/**", "main.go"}, JudgeRunner: runner})
		if err != nil || rep3.Cached || calls != 3 {
			t.Fatalf("run 3 (lease sub/**, main.go) should miss cache: err=%v calls=%d rep=%+v", err, calls, rep3)
		}
		rep4, err := CheckIntent(ctx, CheckIntentOptions{Dir: r, Home: home, Model: "m-judge", Intent: "Update main", Lease: []string{"main.go", "sub/**"}, JudgeRunner: runner})
		if err != nil || !rep4.Cached || calls != 3 {
			t.Fatalf("run 4 (same lease different order) should hit cache: err=%v calls=%d rep=%+v", err, calls, rep4)
		}
		rep5, err := CheckIntent(ctx, CheckIntentOptions{Dir: r, Home: home, Model: "m-judge", Intent: "Update main", Lease: []string{"sub/**"}, JudgeRunner: runner})
		if err != nil || rep5.Cached || calls != 4 {
			t.Fatalf("run 5 (narrower lease sub/**) should miss cache: err=%v calls=%d rep=%+v", err, calls, rep5)
		}

		pivots := []string{"main.go"}
		lookup := func(string, string, string) (TurnIntentLookup, error) {
			return TurnIntentLookup{RawPrompt: "Fix main", PivotFiles: pivots, ConversationID: "c1", TurnNum: 1}, nil
		}
		rep6, err := CheckIntent(ctx, CheckIntentOptions{Dir: r, Home: home, Model: "m-judge", ReadTurnIntent: lookup, JudgeRunner: runner})
		if err != nil || rep6.Cached || calls != 5 {
			t.Fatalf("run 6 (pivot main.go) should miss cache: err=%v calls=%d rep=%+v", err, calls, rep6)
		}
		rep7, err := CheckIntent(ctx, CheckIntentOptions{Dir: r, Home: home, Model: "m-judge", ReadTurnIntent: lookup, JudgeRunner: runner})
		if err != nil || !rep7.Cached || calls != 5 {
			t.Fatalf("run 7 (same pivot main.go) should hit cache: err=%v calls=%d rep=%+v", err, calls, rep7)
		}
		pivots = []string{"main.go", "other.go"}
		rep8, err := CheckIntent(ctx, CheckIntentOptions{Dir: r, Home: home, Model: "m-judge", ReadTurnIntent: lookup, JudgeRunner: runner})
		if err != nil || rep8.Cached || calls != 6 {
			t.Fatalf("run 8 (changed pivotFiles) should miss cache: err=%v calls=%d rep=%+v", err, calls, rep8)
		}
	})

	t.Run("mixed-case .agents/scratch paths excluded in helper and dirty CheckIntent", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		for _, p := range []string{".Agents/Scratch/secret.txt", ".AGENTS/SCRATCH/note.md", ".Agents/Scratch", "./.AGENTS/Scratch/x.txt"} {
			if !intentIsExcludedPath(p) {
				t.Errorf("intentIsExcludedPath(%q) = false, want true", p)
			}
		}

		r := initTestGoRepo(t)
		writeFile(t, filepath.Join(r, ".Agents", "Scratch", "secret.txt"), "mixed-case-scratch-one\n")
		writeFile(t, filepath.Join(r, ".AGENTS", "SCRATCH", "note.md"), "mixed-case-scratch-two\n")
		onlyCalls := 0
		repOnly, err := CheckIntent(ctx, CheckIntentOptions{
			Dir: r, Home: home, Model: "m-judge", Intent: "Only mixed-case scratch",
			JudgeRunner: func(context.Context, IntentJudgeRequest) (IntentJudgeResult, error) {
				onlyCalls++
				return IntentJudgeResult{}, nil
			},
		})
		if err != nil || !repOnly.OK || repOnly.Verdict != "ALIGNED" || repOnly.Summary != "no changes to evaluate" || onlyCalls != 0 {
			t.Fatalf("dirty mixed-case scratch only failed: err=%v calls=%d rep=%+v", err, onlyCalls, repOnly)
		}

		writeFile(t, filepath.Join(r, "main.go"), "package main\nfunc Add(a, b int) int { return a + b + 2 }\nfunc main() {}\n")
		var gotReq IntentJudgeRequest
		repMixed, err := CheckIntent(ctx, CheckIntentOptions{
			Dir: r, Home: home, Model: "m-judge", Intent: "Update Add",
			JudgeRunner: func(_ context.Context, req IntentJudgeRequest) (IntentJudgeResult, error) {
				gotReq = req
				return IntentJudgeResult{Model: req.Model, Verdict: "ALIGNED", Confidence: "high", Summary: "ok"}, nil
			},
		})
		if err != nil || !repMixed.OK || repMixed.Verdict != "ALIGNED" {
			t.Fatalf("dirty mixed CheckIntent failed: err=%v rep=%+v", err, repMixed)
		}
		if !strings.Contains(gotReq.Diff, "main.go") {
			t.Fatalf("dirty diff missing main.go:\n%s", gotReq.Diff)
		}
		for _, forbid := range []string{".Agents/Scratch", ".AGENTS/SCRATCH", "mixed-case-scratch-one", "mixed-case-scratch-two"} {
			if strings.Contains(gotReq.Diff+gotReq.UntrackedPreview, forbid) {
				t.Errorf("dirty request leaked excluded scratch %q:\ndiff=%s\nuntracked=%s", forbid, gotReq.Diff, gotReq.UntrackedPreview)
			}
		}
	})
}

func TestIntentDigestSymlinkFailsClosedOnReadlinkError(t *testing.T) {
	t.Parallel()
	boom := errors.New("readlink failed")
	gotErr := intentDigestSymlink(func(string) (string, error) { return "", boom }, "link.go")
	if !strings.HasPrefix(gotErr, "ERR:") || gotErr == "SYMLINK" {
		t.Fatalf("intentDigestSymlink(err) = %q, want ERR: prefix", gotErr)
	}
	gotOK := intentDigestSymlink(func(string) (string, error) { return "a.go", nil }, "link.go")
	wantOK := "SYMLINK:" + intentSHA256Hex("a.go")
	if gotOK != wantOK {
		t.Fatalf("intentDigestSymlink(ok) = %q, want %q", gotOK, wantOK)
	}
}

func TestCheckIntentWorkerModelCallerCrossSubfamily(t *testing.T) {
	t.Parallel()
	ctx, repo, home := context.Background(), initTestGoRepo(t), t.TempDir()
	writeFile(t, filepath.Join(repo, "main.go"), "package main\nfunc Add(a, b int) int { return a + b + 1 }\nfunc main() {}\n")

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
	agyPath := writeFakeIntentAgy(t, modelsText, usageText, "")

	runner := func(_ context.Context, req IntentJudgeRequest) (IntentJudgeResult, error) {
		return IntentJudgeResult{Model: req.Model, Verdict: "ALIGNED", Confidence: "high", Summary: "ok"}, nil
	}
	rep1, err := CheckIntent(ctx, CheckIntentOptions{
		Dir: repo, Home: home, AgyPath: agyPath, Intent: "Update Add", WorkerModel: "gemini-4-carbon-high", Force: true, JudgeRunner: runner,
	})
	if err != nil || rep1.Model != "gemini-4-argon-high" {
		t.Fatalf("carbon worker -> intent judge = (%q, %v), want gemini-4-argon-high", rep1.Model, err)
	}

	rep2, err := CheckIntent(ctx, CheckIntentOptions{
		Dir: repo, Home: home, AgyPath: agyPath,
		Env: func(k string) string {
			if k == "FYR_WORKER_MODEL" {
				return "gemini-4-argon-high"
			}
			return ""
		},
		Intent: "Update Add", Force: true, JudgeRunner: runner,
	})
	if err != nil || rep2.Model != "gemini-4-carbon-high" {
		t.Fatalf("FYR_WORKER_MODEL=argon -> intent judge = (%q, %v), want gemini-4-carbon-high", rep2.Model, err)
	}
}

func missingAntiEmbellishmentMarkers(text string) []string {
	low := strings.ToLower(text)
	needles := []string{"unrequested extras", "opportunistic refactors", "renamed wire/api shapes", "not improvements"}
	var missing []string
	for _, n := range needles {
		if !strings.Contains(low, n) {
			missing = append(missing, n)
		}
	}
	return missing
}

func TestIntentPromptConformance(t *testing.T) {
	t.Parallel()

	// Must-fail self-check on a prompt lacking anti-embellishment conformance.
	if got := missingAntiEmbellishmentMarkers("Evaluate whether changes align."); len(got) == 0 {
		t.Fatal("missingAntiEmbellishmentMarkers failed to flag bare prompt")
	}

	prompt, err := intentBuildJudgePrompt(IntentJudgeRequest{
		Intent: "Update Add only",
		Target: "main.go",
		Diff:   "diff --git a/main.go b/main.go",
	})
	if err != nil {
		t.Fatalf("intentBuildJudgePrompt: %v", err)
	}
	if missing := missingAntiEmbellishmentMarkers(prompt); len(missing) > 0 {
		t.Errorf("intentBuildJudgePrompt missing anti-embellishment markers: %v", missing)
	}
	const wantToolClause = "Do NOT call any filesystem, shell, or network tools (only the structured-output finish tool if provided); judge strictly from the BEGIN DATA blocks provided below."
	if !strings.Contains(prompt, wantToolClause) {
		t.Errorf("intentBuildJudgePrompt missing aligned tool wording %q", wantToolClause)
	}
	if strings.Contains(prompt, "Do NOT call any tools, run commands, or read files") {
		t.Errorf("intentBuildJudgePrompt retained stale tool wording")
	}

	revRaw, err := os.ReadFile(filepath.Join("..", "..", "agents", "reviewer", "agent.md"))
	if err != nil {
		t.Fatalf("read agents/reviewer/agent.md: %v", err)
	}
	if missing := missingAntiEmbellishmentMarkers(string(revRaw)); len(missing) > 0 {
		t.Errorf("agents/reviewer/agent.md missing anti-embellishment markers: %v", missing)
	}
}

func TestCheckIntentEnforcesPolicy(t *testing.T) {
	t.Parallel()
	ctx, repo, home := context.Background(), initTestGoRepo(t), t.TempDir()
	writeFile(t, filepath.Join(repo, "main.go"), "package main\nfunc Add(a, b int) int { return a - b }\nfunc main() {}\n")

	now := time.Now().UTC()
	if err := models.SaveCatalog(home, models.Catalog{
		UpdatedAt:      now.Format(time.RFC3339),
		QuotaUpdatedAt: now.Format(time.RFC3339),
		Pools:          []models.Pool{{Name: "Gemini Models", Five: 80, Week: 80}},
		Entries: []models.CatalogEntry{
			{ID: "gemini-4-carbon-high", DisplayName: "Gemini 4 Carbon (High)", Family: "gemini", Tier: "pro", Effort: "high", Status: "active"},
			{ID: "gemini-4-neon-high", DisplayName: "Gemini 4 Neon (High)", Family: "gemini", Tier: "pro", Effort: "high", Status: "active"},
			{ID: "gemini-3.8-flash-medium", DisplayName: "Gemini 3.8 Flash (Medium)", Family: "gemini", Tier: "flash", Effort: "medium", Status: "active"},
			{ID: "claude-opus-5-5-high", DisplayName: "Claude Opus 5.5 (High)", Family: "anthropic", Tier: "pro", Effort: "high", Status: "active"},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if err := models.SavePolicy(home, models.Policy{
		DisabledFamilies: []string{"anthropic", "other"},
		DisabledModels:   []string{"gemini-1*", "gemini-2*", "gemini-3*"},
		AllowedModels:    []string{"gemini-4-*", "gemini-pro-orchestrator*"},
		FailoverPolicy:   "warn",
		DiversityMode:    "cross_subfamily",
		QuotaShedding:    models.QuotaSheddingPolicy{SoftHeadroomPct: 40, HardHeadroomPct: 20},
	}); err != nil {
		t.Fatal(err)
	}

	// Must-fail: explicit blocked/alias/interactive-only/display-name models fail closed before running judge.
	for _, bad := range []string{
		"pro", "flash", "claude-opus-5-5-high", "Claude Opus 5.5 (High)",
		"gemini-3.1-pro-high", "gemini-3.8-flash-medium", "gemini-pro-orchestrator-neon",
	} {
		called := false
		_, err := CheckIntent(ctx, CheckIntentOptions{
			Dir: repo, Home: home, Intent: "Fix Add", Model: bad, Force: true,
			JudgeRunner: func(context.Context, IntentJudgeRequest) (IntentJudgeResult, error) {
				called = true
				return IntentJudgeResult{Verdict: "ALIGNED"}, nil
			},
		})
		if !errors.Is(err, ErrRefused) || called {
			t.Errorf("CheckIntent(Model=%q): err=%v called=%v, want ErrRefused with runner not called", bad, err, called)
		}
	}

	// Must-pass: explicit allowed Gemini 4 model succeeds.
	rep, err := CheckIntent(ctx, CheckIntentOptions{
		Dir: repo, Home: home, Intent: "Fix Add", Model: "gemini-4-carbon-high", Force: true,
		JudgeRunner: func(_ context.Context, req IntentJudgeRequest) (IntentJudgeResult, error) {
			return IntentJudgeResult{Model: req.Model, Verdict: "ALIGNED", Confidence: "high", Summary: "ok"}, nil
		},
	})
	if err != nil || !rep.OK || rep.Model != "gemini-4-carbon-high" {
		t.Fatalf("CheckIntent allowed explicit model failed: err=%v rep=%+v", err, rep)
	}

	// Must-pass: auto-pick with deprecated Tier="flash" picks an allowed Gemini 4 model (never Claude or Gemini 3.x).
	modelsText := "gemini-4-carbon-high\tGemini 4 Carbon (High)\ngemini-4-neon-high\tGemini 4 Neon (High)\ngemini-3.8-flash-medium\tGemini 3.8 Flash (Medium)\nclaude-opus-5-5-high\tClaude Opus 5.5 (High)\n"
	usageText := "Gemini Models\tWeekly Limit Remaining\t80%\tx\nGemini Models\tFive Hour Limit Remaining\t90%\tx\n"
	agyPath := writeFakeIntentAgy(t, modelsText, usageText, "")
	repAuto, err := CheckIntent(ctx, CheckIntentOptions{
		Dir: repo, Home: home, AgyPath: agyPath, Intent: "Fix Add", Tier: "flash", WorkerModel: "gemini-4-neon-high", Force: true,
		JudgeRunner: func(_ context.Context, req IntentJudgeRequest) (IntentJudgeResult, error) {
			return IntentJudgeResult{Model: req.Model, Verdict: "ALIGNED", Confidence: "high", Summary: "ok"}, nil
		},
	})
	if err != nil || !repAuto.OK || repAuto.Model != "gemini-4-carbon-high" {
		t.Fatalf("CheckIntent auto-pick with strict policy failed: err=%v rep=%+v", err, repAuto)
	}
}

func TestCheckIntentDeniedActionsFailsClosed(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	cases := []struct {
		name     string
		stdout   string
		exitCode int
	}{
		{
			name:   "structured_output ALIGNED overridden by denied_actions",
			stdout: `{"conversation_id":"c1","status":"SUCCESS","structured_output":{"verdict":"ALIGNED","confidence":"high","summary":"looks aligned","drifts":[],"course_correction":""},"denied_actions":[{"action":"read_file","display_name":"Read file"}]}`,
		},
		{
			name:   "response ALIGNED overridden by denied_actions",
			stdout: `{"conversation_id":"c2","status":"SUCCESS","structured_output":null,"response":"{\"verdict\":\"ALIGNED\",\"confidence\":\"high\",\"summary\":\"looks aligned\",\"drifts\":[],\"course_correction\":\"\"}","denied_actions":[{"action":"run_command","display_name":"Run shell"}]}`,
		},
		{
			name:     "nonzero exit with denied_actions still cites disallowed action and blocks",
			stdout:   `{"conversation_id":"c3","status":"SUCCESS","structured_output":{"verdict":"ALIGNED","confidence":"high","summary":"looks aligned","drifts":[],"course_correction":""},"denied_actions":[{"action":"grep_search","display_name":"Grep"}]}`,
			exitCode: 1,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			repo, home, realHome := initTestGoRepo(t), t.TempDir(), t.TempDir()
			stageFakeJudgeAuth(t, realHome)
			writeFile(t, filepath.Join(repo, "pkg", "add.go"), "package pkg\n\nfunc Add(a, b int) int { return a + b }\n// dirty\n")
			binDir := filepath.Join(t.TempDir(), "bin")
			if err := os.MkdirAll(binDir, 0o755); err != nil {
				t.Fatal(err)
			}
			agyPath := filepath.Join(binDir, "agy")
			script := "#!/bin/sh\n" +
				"if [ \"$1\" = \"models\" ]; then printf '%s' " + shSingleQuote("gemini-4-carbon-high\tGemini 4 Carbon (High)\n") + "; exit 0; fi\n" +
				"if [ \"$1\" = \"-p\" ]; then printf '%s\\n' " + shSingleQuote(tc.stdout) + "; exit " + fmt.Sprintf("%d", tc.exitCode) + "; fi\n" +
				"exit 1\n"
			if err := os.WriteFile(agyPath, []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}

			res, err := intentRunIsolatedJudge(ctx, agyPath, "gemini-4-carbon-high", "", IntentJudgeRequest{
				Home: home, RealHome: realHome, RepoDir: repo, Target: "working-tree", Intent: "Update Add", Diff: "+// dirty\n",
			})
			if err != nil {
				t.Fatalf("intentRunIsolatedJudge unexpected error: %v", err)
			}
			if res.Verdict != "BLOCKED" || !strings.Contains(res.Summary, "disallowed tool action") {
				t.Fatalf("intentRunIsolatedJudge got verdict=%q summary=%q, want BLOCKED citing disallowed tool action", res.Verdict, res.Summary)
			}

			rep, err := CheckIntent(ctx, CheckIntentOptions{
				Dir: repo, Home: home, RealHome: realHome, AgyPath: agyPath, Intent: "Update Add", Model: "gemini-4-carbon-high", Force: true,
			})
			if err != nil {
				t.Fatalf("CheckIntent unexpected error: %v", err)
			}
			if rep.OK || rep.Verdict != "BLOCKED" || !strings.Contains(rep.Summary, "disallowed tool action") {
				t.Fatalf("CheckIntent got ok=%v verdict=%q summary=%q, want ok=false BLOCKED citing disallowed tool action", rep.OK, rep.Verdict, rep.Summary)
			}
		})
	}
}

func TestCheckIntentBundlesASTContracts(t *testing.T) {
	t.Parallel()
	ctx, repo, home := context.Background(), initTestGoRepo(t), t.TempDir()
	writeFile(t, filepath.Join(repo, ".gitignore"), ".agents/scratch/*\n")
	writeFile(t, filepath.Join(repo, "pkg", "add.go"), "package pkg\n\nfunc Add(a, b int) int { return a + b }\n")
	runGit(t, repo, "add", ".gitignore", "pkg/add.go")
	runGit(t, repo, "commit", "-m", "ignore scratch and seed pkg/add.go")
	if err := search.Index(search.Options{Dir: repo, Home: home}, io.Discard); err != nil {
		t.Fatalf("search.Index: %v", err)
	}
	if _, err := brain.Add(brain.Options{Dir: repo, Home: home}, brain.AddInput{
		Kind:   "spec",
		ID:     "SPEC-intent-pkg",
		Status: "current",
		Title:  "Intent pkg spec",
		Body:   strings.NewReader("## Purpose\nCovers `pkg/add.go` and ADR-011.\n\n## Interfaces\n```text\nAdd(a, b int) int\n```\n"),
	}); err != nil {
		t.Fatalf("brain.Add spec: %v", err)
	}
	if _, err := brain.Add(brain.Options{Dir: repo, Home: home}, brain.AddInput{
		Kind:   "adr",
		ID:     "ADR-011",
		Status: "accepted",
		Title:  "Intent contract invariant",
		Body:   strings.NewReader("Covers `pkg/add.go`.\n"),
	}); err != nil {
		t.Fatalf("brain.Add adr: %v", err)
	}
	writeFile(t, filepath.Join(repo, "pkg", "add.go"), "package pkg\n\nfunc Add(a, b int) int { return a + b }\n// modified\n")

	var gotReq IntentJudgeRequest
	rep, err := CheckIntent(ctx, CheckIntentOptions{
		Dir: repo, Home: home, Intent: "Comment Add", Model: "gemini-4-carbon-high", Force: true,
		JudgeRunner: func(_ context.Context, req IntentJudgeRequest) (IntentJudgeResult, error) {
			gotReq = req
			return IntentJudgeResult{Model: req.Model, Verdict: "ALIGNED", Confidence: "high", Summary: "ok"}, nil
		},
	})
	if err != nil || !rep.OK {
		t.Fatalf("CheckIntent failed: err=%v rep=%+v", err, rep)
	}
	for _, want := range []string{"func Add(", "SPEC-intent-pkg", "ADR-011"} {
		if !strings.Contains(gotReq.ContractsContext, want) {
			t.Errorf("IntentJudgeRequest.ContractsContext missing %q:\n%s", want, gotReq.ContractsContext)
		}
	}
	prompt, err := intentBuildJudgePrompt(gotReq)
	if err != nil {
		t.Fatalf("intentBuildJudgePrompt: %v", err)
	}
	for _, want := range []string{"BEGIN DATA ast-contracts", "END DATA ast-contracts", "func Add(", "SPEC-intent-pkg", "ADR-011"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("intent prompt missing %q", want)
		}
	}

	// Must-fail/guard: oversized contracts redacted, capped at 8 KiB, and total prompt stays under 120 KiB.
	tok := "gh" + "p_" + strings.Repeat("x9y8z7w6", 5)
	rawContracts := "tok=" + tok + "\n" + strings.Repeat("func Sig() {}\n", 700)
	mat, err := intentPrepareMaterials(IntentJudgeRequest{
		Target: "working-tree", Intent: "check", ContractsContext: rawContracts,
	}, strings.Repeat("+line\n", 20000), "", "")
	if err != nil {
		t.Fatalf("intentPrepareMaterials: %v", err)
	}
	cappedPrompt, err := intentBuildJudgePrompt(IntentJudgeRequest{
		Target: "working-tree", Intent: "check",
		ContractsContext: rawContracts,
		Diff:             mat.diff, UntrackedPreview: mat.untracked,
	})
	if err != nil {
		t.Fatalf("intentBuildJudgePrompt capped: %v", err)
	}
	if len(cappedPrompt) >= maxGateJudgePromptBytes {
		t.Fatalf("intent prompt len = %d, want < %d", len(cappedPrompt), maxGateJudgePromptBytes)
	}
	if strings.Contains(cappedPrompt, tok) {
		t.Errorf("intent prompt leaked unredacted token")
	}
	if !strings.Contains(cappedPrompt, "[contracts truncated at 8 KiB]") {
		t.Errorf("intent prompt missing 8 KiB contracts truncation footer")
	}

	// Must-pass: intentNormalizeResult redacts secrets in Summary, CourseCorrection, AND Drifts.
	norm := intentNormalizeResult(IntentJudgeResult{
		Verdict:          "DRIFT",
		Confidence:       "high",
		Summary:          "leaked " + tok,
		CourseCorrection: "remove " + tok,
		Drifts:           []string{"drift token=" + tok},
	}, "m-judge", "", IntentJudgeRequest{})
	for _, field := range append([]string{norm.Summary, norm.CourseCorrection}, norm.Drifts...) {
		if strings.Contains(field, tok) {
			t.Errorf("intentNormalizeResult leaked secret token in %q", field)
		}
		if !strings.Contains(field, "[redacted by fyr]") {
			t.Errorf("intentNormalizeResult missing redaction marker in %q", field)
		}
	}
}
