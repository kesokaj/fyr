package gate

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/brain"
	"github.com/kesokaj/fyr/internal/conversations"
	"github.com/kesokaj/fyr/internal/models"
)

const testEnvCSRFName = "ANTIGRAVITY_CSRF_" + "TOKEN"

func spawnTestEnv(extra map[string]string) func(string) string {
	base := map[string]string{
		"ANTIGRAVITY_LS_ADDRESS":      "127.0.0.1:41234",
		testEnvCSRFName:               "tok-unit-test-999",
		"ANTIGRAVITY_PROJECT_ID":      "proj-test-1",
		"ANTIGRAVITY_CONVERSATION_ID": "conv-parent-11112222",
	}
	for k, v := range extra {
		if v == "" {
			delete(base, k)
		} else {
			base[k] = v
		}
	}
	return func(k string) string { return base[k] }
}

func spawnTestEnableProject(t *testing.T, home, repo string, mutate func(*conversations.ContinuationConfig)) {
	t.Helper()
	cfg := conversations.DefaultContinuationConfig()
	enabled := true
	canon := conversations.CanonicalProjectRoot(repo)
	cfg.Projects = map[string]conversations.ContinuationProjectConfig{
		canon: {Enabled: &enabled},
	}
	if mutate != nil {
		mutate(&cfg)
	}
	if err := conversations.SaveContinuationConfig(home, cfg); err != nil {
		t.Fatalf("SaveContinuationConfig: %v", err)
	}
}

func spawnTestSeedCatalog(t *testing.T, home string) {
	t.Helper()
	now := time.Now().UTC()
	cat := models.Catalog{
		UpdatedAt:      now.Format(time.RFC3339),
		QuotaUpdatedAt: now.Format(time.RFC3339),
		Entries: []models.CatalogEntry{
			{
				ID:          "gemini-4-neon-high",
				DisplayName: "Gemini 4 Neon High",
				Family:      "gemini",
				Tier:        "pro",
				Effort:      "high",
				Status:      "active",
			},
			{
				ID:          "gemini-4-flash-high",
				DisplayName: "Gemini 4 Flash High",
				Family:      "gemini",
				Tier:        "flash",
				Effort:      "high",
				Status:      "active",
			},
		},
		Pools: []models.Pool{
			{Name: "Gemini Models", Five: 90, Week: 80},
		},
	}
	if err := models.SaveCatalog(home, cat); err != nil {
		t.Fatalf("SaveCatalog: %v", err)
	}
}

func spawnTestAddHandoff(t *testing.T, home, repo, title, body string) string {
	t.Helper()
	id, err := brain.Add(
		brain.Options{Home: home, Dir: repo},
		brain.AddInput{
			Kind:  "handoff",
			Title: title,
			Body:  strings.NewReader(body),
		},
	)
	if err != nil {
		t.Fatalf("brain.Add handoff: %v", err)
	}
	return id
}

func spawnTestAddPlan(t *testing.T, home, repo, id, title, body string) string {
	t.Helper()
	gotID, err := brain.Add(
		brain.Options{Home: home, Dir: repo},
		brain.AddInput{
			Kind:  "plan",
			ID:    id,
			Title: title,
			Body:  strings.NewReader(body),
		},
	)
	if err != nil {
		t.Fatalf("brain.Add plan: %v", err)
	}
	return gotID
}

type spawnMockLS struct {
	srv          *httptest.Server
	addr         string
	createCalls  atomic.Int32
	archiveCalls atomic.Int32
	lastCreate   conversations.CreateRequest
	lastCSRF     string
	lastPath     string
	createStatus int
	createBody   string
	archiveErr   bool
	returnID     string
}

func newSpawnMockLS(t *testing.T, returnID string) *spawnMockLS {
	t.Helper()
	m := &spawnMockLS{returnID: returnID, createStatus: http.StatusOK}
	m.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.lastCSRF = r.Header.Get("x-antigravity-csrf-token")
		m.lastPath = r.URL.Path
		raw, _ := io.ReadAll(r.Body)
		switch r.URL.Path {
		case "/product.v1.ConversationService/CreateConversation":
			m.createCalls.Add(1)
			_ = json.Unmarshal(raw, &m.lastCreate)
			if m.createStatus != http.StatusOK {
				w.WriteHeader(m.createStatus)
				_, _ = w.Write([]byte(m.createBody))
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(conversations.CreateResponse{
				Conversation: conversations.Conversation{ID: m.returnID},
			})
		case "/product.v1.ConversationService/UpdateConversation":
			m.archiveCalls.Add(1)
			if m.archiveErr {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte(`{"code":"internal","message":"archive failed"}`))
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(m.srv.Close)
	m.addr = strings.TrimPrefix(m.srv.URL, "http://")
	return m
}

func TestSpawnGuards(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("unwrap kickoff fence", func(t *testing.T) {
		body := "# Handoff\n\n## Kickoff\n\n```text\nDo Phase 2.\nNever: /fyr-release v1.0.0\n```\n\n## Done\n"
		got := unwrapKickoffFence(extractKickoffSection(body))
		if got != "Do Phase 2.\nNever: /fyr-release v1.0.0" {
			t.Fatalf("unexpected unwrapped kickoff: %q", got)
		}
		tilde := "## Kickoff\n\n~~~md\nDo Phase 3.\n~~~\n"
		if got := unwrapKickoffFence(extractKickoffSection(tilde)); got != "Do Phase 3." {
			t.Fatalf("unexpected tilde kickoff: %q", got)
		}
		raw := "## Kickoff\n\nPlain kickoff text.\n"
		if got := unwrapKickoffFence(extractKickoffSection(raw)); got != "Plain kickoff text." {
			t.Fatalf("unexpected raw kickoff: %q", got)
		}
	})

	t.Run("worker mode linked worktree and work branch", func(t *testing.T) {
		repo := initTestGoRepo(t)
		home := t.TempDir()
		spawnTestEnableProject(t, home, repo, nil)
		spawnTestSeedCatalog(t, home)

		wt := addWorktreeBranch(t, repo, "feat-linked")
		res, err := Spawn(ctx, SpawnOptions{
			Dir:         wt,
			Home:        home,
			StdinPrompt: "Continue Phase 2",
			Getenv:      spawnTestEnv(nil),
			DryRun:      true,
		})
		if err == nil || res.ExitCode != SpawnExitGuard || res.Code != SpawnCodeWorkerMode {
			t.Fatalf("linked worktree want worker_mode(4), got exit=%d code=%s err=%v", res.ExitCode, res.Code, err)
		}

		runGit(t, repo, "checkout", "-b", "work/slice-a")
		res, err = Spawn(ctx, SpawnOptions{
			Dir:         repo,
			Home:        home,
			StdinPrompt: "Continue Phase 2",
			Getenv:      spawnTestEnv(nil),
			DryRun:      true,
		})
		if err == nil || res.ExitCode != SpawnExitGuard || res.Code != SpawnCodeWorkerMode {
			t.Fatalf("work/ branch want worker_mode(4), got exit=%d code=%s err=%v", res.ExitCode, res.Code, err)
		}
	})

	t.Run("worker mode env role and brief markers", func(t *testing.T) {
		repo := initTestGoRepo(t)
		home := t.TempDir()
		spawnTestEnableProject(t, home, repo, nil)
		spawnTestSeedCatalog(t, home)

		cases := []struct {
			name string
			opts SpawnOptions
		}{
			{
				name: "FYR_CHILD=1",
				opts: SpawnOptions{
					Dir: repo, Home: home, StdinPrompt: "Continue Phase 2",
					Getenv: spawnTestEnv(map[string]string{"FYR_CHILD": "1"}), DryRun: true,
				},
			},
			{
				name: "FYR_EVAL_MODEL set",
				opts: SpawnOptions{
					Dir: repo, Home: home, StdinPrompt: "Continue Phase 2",
					Getenv: spawnTestEnv(map[string]string{"FYR_EVAL_MODEL": "gemini-4-neon-high"}), DryRun: true,
				},
			},
			{
				name: "non-main session agent_role",
				opts: SpawnOptions{
					Dir: repo, Home: home, StdinPrompt: "Continue Phase 2",
					Getenv:           spawnTestEnv(nil),
					SessionAgentRole: func(string, string) string { return "builder" },
					DryRun:           true,
				},
			},
			{
				name: "kickoff Project: this clone",
				opts: SpawnOptions{
					Dir: repo, Home: home, StdinPrompt: "Project: this clone. Do Phase 2a.",
					Getenv: spawnTestEnv(nil), DryRun: true,
				},
			},
			{
				name: "kickoff as a worker",
				opts: SpawnOptions{
					Dir: repo, Home: home, StdinPrompt: "Run Phase 2a only, as a worker.",
					Getenv: spawnTestEnv(nil), DryRun: true,
				},
			},
			{
				name: "kickoff standing approvals with work/",
				opts: SpawnOptions{
					Dir: repo, Home: home, StdinPrompt: "Standing approvals: commit on branch work/slice-1.",
					Getenv: spawnTestEnv(nil), DryRun: true,
				},
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				res, err := Spawn(ctx, tc.opts)
				if err == nil || res.ExitCode != SpawnExitGuard || res.Code != SpawnCodeWorkerMode {
					t.Fatalf("%s: want worker_mode(4), got exit=%d code=%s err=%v", tc.name, res.ExitCode, res.Code, err)
				}
			})
		}

		// Must-pass: AllowEvalModel + main agent_role + Never: work/ clause passes.
		res, err := Spawn(ctx, SpawnOptions{
			Dir:              repo,
			Home:             home,
			StdinPrompt:      "Continue Phase 2.\nStanding approvals: tests.\nNever: touch work/ branches.\n",
			Getenv:           spawnTestEnv(map[string]string{"FYR_EVAL_MODEL": "gemini-4-neon-high"}),
			AllowEvalModel:   true,
			SessionAgentRole: func(string, string) string { return "main" },
			DryRun:           true,
		})
		if err != nil || !res.OK {
			t.Fatalf("expected must-pass with AllowEvalModel+main role, got err=%v res=%+v", err, res)
		}
	})

	t.Run("release locks and directives", func(t *testing.T) {
		repo := initTestGoRepo(t)
		home := t.TempDir()
		spawnTestEnableProject(t, home, repo, nil)
		spawnTestSeedCatalog(t, home)
		scratch := filepath.Join(repo, ".agents", "scratch")
		if err := os.MkdirAll(scratch, 0o700); err != nil {
			t.Fatal(err)
		}

		// Regular release.lock refuses.
		relLock := filepath.Join(scratch, "release.lock")
		writeFile(t, relLock, "locked\n")
		res, err := Spawn(ctx, SpawnOptions{
			Dir: repo, Home: home, StdinPrompt: "Continue Phase 2",
			Getenv: spawnTestEnv(nil), DryRun: true,
		})
		if err == nil || res.ExitCode != SpawnExitGuard || res.Code != SpawnCodeReleaseGuard {
			t.Fatalf("release.lock want release_guard(4), got exit=%d code=%s err=%v", res.ExitCode, res.Code, err)
		}
		_ = os.Remove(relLock)

		// Symlink preflight.lock refuses (dangling symlink too via Lstat).
		preLock := filepath.Join(scratch, "preflight.lock")
		if err := os.Symlink("/nonexistent/target", preLock); err != nil {
			t.Skipf("symlink unsupported: %v", err)
		}
		res, err = Spawn(ctx, SpawnOptions{
			Dir: repo, Home: home, StdinPrompt: "Continue Phase 2",
			Getenv: spawnTestEnv(nil), DryRun: true,
		})
		if err == nil || res.ExitCode != SpawnExitGuard || res.Code != SpawnCodeReleaseGuard {
			t.Fatalf("symlink preflight.lock want release_guard(4), got exit=%d code=%s err=%v", res.ExitCode, res.Code, err)
		}
		_ = os.Remove(preLock)

		// Kickoff targeting /fyr-release or git tag v1.2.3 refuses.
		for _, bad := range []string{
			"Done when: run /fyr-release v1.2.3",
			"Next: /fyr-release",
			"Run git tag -a v2.0.0 -m release",
			"Run git tag v2.0.0",
		} {
			res, err = Spawn(ctx, SpawnOptions{
				Dir: repo, Home: home, StdinPrompt: bad,
				Getenv: spawnTestEnv(nil), DryRun: true,
			})
			if err == nil || res.ExitCode != SpawnExitGuard || res.Code != SpawnCodeReleaseGuard {
				t.Fatalf("prompt %q want release_guard(4), got exit=%d code=%s err=%v", bad, res.ExitCode, res.Code, err)
			}
		}

		// Never: /fyr-release and prose file path skills/fyr-release/SKILL.md pass.
		res, err = Spawn(ctx, SpawnOptions{
			Dir:         repo,
			Home:        home,
			StdinPrompt: "Edit skills/fyr-release/SKILL.md docs.\nNever: run /fyr-release v1.2.3 or git tag v1.2.3.\n",
			Getenv:      spawnTestEnv(nil),
			DryRun:      true,
		})
		if err != nil || !res.OK {
			t.Fatalf("Never clause + skill path should pass, got err=%v res=%+v", err, res)
		}
	})

	t.Run("secret prompt paths and symlinks refused", func(t *testing.T) {
		repo := initTestGoRepo(t)
		home := t.TempDir()
		spawnTestEnableProject(t, home, repo, nil)
		spawnTestSeedCatalog(t, home)
		tmp := t.TempDir()

		for _, name := range []string{".env", ".env.prod", "cert.pem", "server.KEY", "dev.tfvars", "state.tfstate"} {
			p := filepath.Join(tmp, name)
			writeFile(t, p, "Continue Phase 2\n")
			res, err := Spawn(ctx, SpawnOptions{
				Dir: repo, Home: home, PromptFile: p,
				Getenv: spawnTestEnv(nil), DryRun: true,
			})
			if err == nil || res.ExitCode != SpawnExitGuard || res.Code != SpawnCodeSecretPath {
				t.Fatalf("secret path %s want secret_path(4), got exit=%d code=%s err=%v", name, res.ExitCode, res.Code, err)
			}
		}

		realFile := filepath.Join(tmp, "kickoff.txt")
		writeFile(t, realFile, "Continue Phase 2\n")
		linkFile := filepath.Join(tmp, "kickoff-link.txt")
		if err := os.Symlink(realFile, linkFile); err == nil {
			res, err := Spawn(ctx, SpawnOptions{
				Dir: repo, Home: home, PromptFile: linkFile,
				Getenv: spawnTestEnv(nil), DryRun: true,
			})
			if err == nil || res.ExitCode != SpawnExitGuard || res.Code != SpawnCodeSecretPath {
				t.Fatalf("symlink prompt file want secret_path(4), got exit=%d code=%s err=%v", res.ExitCode, res.Code, err)
			}
		}
	})

	t.Run("dirty tree and guarded allow-dirty", func(t *testing.T) {
		repo := initTestGoRepo(t)
		home := t.TempDir()
		spawnTestEnableProject(t, home, repo, nil)
		spawnTestSeedCatalog(t, home)
		writeFile(t, filepath.Join(repo, ".gitignore"), ".agents/scratch/\n")
		runGit(t, repo, "add", ".gitignore")
		runGit(t, repo, "commit", "-m", "ignore scratch")

		// Modify tracked file -> dirty tree refused without --allow-dirty.
		writeFile(t, filepath.Join(repo, "dirty.txt"), "v1\n")
		res, err := Spawn(ctx, SpawnOptions{
			Dir: repo, Home: home, StdinPrompt: "Continue Phase 2",
			Getenv: spawnTestEnv(nil), DryRun: true,
		})
		if err == nil || res.ExitCode != SpawnExitGuard || res.Code != SpawnCodeDirtyTree {
			t.Fatalf("dirty tree without allow-dirty want dirty_tree(4), got exit=%d code=%s err=%v", res.ExitCode, res.Code, err)
		}

		// --allow-dirty without handoff or compact ledger still refused.
		res, err = Spawn(ctx, SpawnOptions{
			Dir: repo, Home: home, StdinPrompt: "Continue Phase 2", AllowDirty: true,
			Getenv: spawnTestEnv(nil), DryRun: true,
		})
		if err == nil || res.ExitCode != SpawnExitGuard || res.Code != SpawnCodeDirtyTree {
			t.Fatalf("allow-dirty without anchor want dirty_tree(4), got exit=%d code=%s err=%v", res.ExitCode, res.Code, err)
		}

		// Symlink compact ledger does NOT satisfy anchor.
		scratch := filepath.Join(repo, ".agents", "scratch")
		_ = os.MkdirAll(scratch, 0o700)
		target := filepath.Join(t.TempDir(), "real.md")
		writeFile(t, target, "# Compact\n")
		symLedger := filepath.Join(scratch, "compact-ledger-sym.md")
		if err := os.Symlink(target, symLedger); err == nil {
			res, err = Spawn(ctx, SpawnOptions{
				Dir: repo, Home: home, StdinPrompt: "Continue Phase 2", AllowDirty: true,
				Getenv: spawnTestEnv(nil), DryRun: true,
			})
			if err == nil || res.ExitCode != SpawnExitGuard || res.Code != SpawnCodeDirtyTree {
				t.Fatalf("symlink compact ledger want dirty_tree(4), got exit=%d code=%s err=%v", res.ExitCode, res.Code, err)
			}
			_ = os.Remove(symLedger)
		}

		// Regular compact-*.md satisfies anchor and produces dirty_tree_sha.
		writeFile(t, filepath.Join(scratch, "compact-ledger-1.md"), "# Compact Ledger\n")
		res1, err := Spawn(ctx, SpawnOptions{
			Dir: repo, Home: home, StdinPrompt: "Continue Phase 2", AllowDirty: true,
			Getenv: spawnTestEnv(nil), DryRun: true,
		})
		if err != nil || !res1.OK || res1.DirtyTreeSHA == "" {
			t.Fatalf("allow-dirty with compact ledger want ok+sha, got err=%v res=%+v", err, res1)
		}
		writeFile(t, filepath.Join(repo, "dirty.txt"), "v2\n")
		res2, err := Spawn(ctx, SpawnOptions{
			Dir: repo, Home: home, StdinPrompt: "Continue Phase 2", AllowDirty: true,
			Getenv: spawnTestEnv(nil), DryRun: true,
		})
		if err != nil || !res2.OK || res2.DirtyTreeSHA == res1.DirtyTreeSHA {
			t.Fatalf("dirty_tree_sha should change on edit: sha1=%s sha2=%s err=%v", res1.DirtyTreeSHA, res2.DirtyTreeSHA, err)
		}
	})

	t.Run("plan checkbox digest and nothing queued", func(t *testing.T) {
		repo := initTestGoRepo(t)
		home := t.TempDir()
		if got := spawnPlanCheckboxDigest(home, repo); got != "none" {
			t.Fatalf("zero open plans want 'none', got %q", got)
		}
		spawnTestAddPlan(t, home, repo, "PLAN-2026-12-14-0100-alpha", "Alpha",
			"# Plan\n\n- [ ] Task A\n```md\n- [ ] Ignored in fence\n```\n~~~\n- [ ] Ignored in tilde\n~~~\n")
		d1 := spawnPlanCheckboxDigest(home, repo)
		if d1 == "" || d1 == "none" {
			t.Fatalf("expected non-empty digest, got %q", d1)
		}
		// Ticking a checkbox changes the digest.
		newBody := "# Plan\n\n- [x] Task A\n- [ ] Task B\n"
		if err := brain.Edit(brain.Options{Home: home, Dir: repo}, brain.EditInput{
			ID: "PLAN-2026-12-14-0100-alpha", Body: strings.NewReader(newBody),
		}); err != nil {
			t.Fatal(err)
		}
		d2 := spawnPlanCheckboxDigest(home, repo)
		if d2 == d1 {
			t.Fatalf("checkbox digest did not change after ticking task")
		}

		for _, nq := range []string{"", "   \n\t ", "Nothing queued", "nothing queued — all phases done."} {
			if !spawnIsNothingQueued(nq) {
				t.Fatalf("expected nothing_queued for %q", nq)
			}
		}
		if spawnIsNothingQueued("Implement the Nothing queued guard in spawn_guards.go") {
			t.Fatalf("task mentioning Nothing queued should not trip guard")
		}
	})
}

func TestSpawnModel(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := initTestGoRepo(t)

	t.Run("explicit flag overrides role and policy", func(t *testing.T) {
		home := t.TempDir()
		pol := conversations.EffectiveContinuationPolicy{ModelPolicy: "explicit", DefaultRole: "planner"}
		m, src, err := spawnResolveModel(ctx, home, repo, "conv-1", pol, SpawnOptions{Model: "custom-model-1", Role: "explorer"})
		if err != nil || m != "custom-model-1" || src != "flag" {
			t.Fatalf("got (%q, %q, %v), want (custom-model-1, flag, nil)", m, src, err)
		}
	})

	t.Run("role flag picks from cached catalog", func(t *testing.T) {
		home := t.TempDir()
		spawnTestSeedCatalog(t, home)
		pol := conversations.EffectiveContinuationPolicy{ModelPolicy: "inherit", DefaultRole: "planner"}
		m, src, err := spawnResolveModel(ctx, home, repo, "conv-1", pol, SpawnOptions{
			Role:             "explorer",
			SessionLastModel: func(string, string) string { return "gemini-4-neon-high" },
		})
		if err != nil || m != "gemini-4-flash-high" || !strings.HasPrefix(src, "role:") {
			t.Fatalf("role explorer got (%q, %q, %v), want gemini-4-flash-high", m, src, err)
		}
	})

	t.Run("inherit reads session last_model then falls back to catalog", func(t *testing.T) {
		home := t.TempDir()
		spawnTestSeedCatalog(t, home)
		pol := conversations.EffectiveContinuationPolicy{ModelPolicy: "inherit", DefaultRole: "planner"}

		m, src, err := spawnResolveModel(ctx, home, repo, "conv-1", pol, SpawnOptions{
			SessionLastModel: func(string, string) string { return "claude-opus-5-5-high" },
		})
		if err != nil || m != "claude-opus-5-5-high" || src != "inherit" {
			t.Fatalf("inherit hit got (%q, %q, %v)", m, src, err)
		}

		m, src, err = spawnResolveModel(ctx, home, repo, "conv-1", pol, SpawnOptions{
			SessionLastModel: func(string, string) string { return "" },
		})
		if err != nil || m != "gemini-4-neon-high" || !strings.HasPrefix(src, "pick:") {
			t.Fatalf("inherit fallback got (%q, %q, %v), want gemini-4-neon-high", m, src, err)
		}
	})

	t.Run("explicit policy and missing catalog fail closed without flash", func(t *testing.T) {
		home := t.TempDir()
		polExplicit := conversations.EffectiveContinuationPolicy{ModelPolicy: "explicit", DefaultRole: "planner"}
		m, _, err := spawnResolveModel(ctx, home, repo, "conv-1", polExplicit, SpawnOptions{})
		if !errors.Is(err, ErrSpawnModelMissing) || m != "" {
			t.Fatalf("explicit without default want ErrSpawnModelMissing, got (%q, %v)", m, err)
		}

		polExplicit.DefaultModel = "gemini-4-neon-high"
		m, src, err := spawnResolveModel(ctx, home, repo, "conv-1", polExplicit, SpawnOptions{})
		if err != nil || m != "gemini-4-neon-high" || src != "default_model" {
			t.Fatalf("explicit with default got (%q, %q, %v)", m, src, err)
		}

		// Empty home (no models.json) under pick policy -> fail closed, NEVER "flash".
		polPick := conversations.EffectiveContinuationPolicy{ModelPolicy: "pick", DefaultRole: "planner"}
		m, _, err = spawnResolveModel(ctx, home, repo, "conv-1", polPick, SpawnOptions{})
		if !errors.Is(err, ErrSpawnModelMissing) || m != "" {
			t.Fatalf("missing catalog want ErrSpawnModelMissing, got (%q, %v)", m, err)
		}
	})
}

func TestSpawn(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("happy path with handoff and loopback httptest server", func(t *testing.T) {
		repo := initTestGoRepo(t)
		home := t.TempDir()
		spawnTestEnableProject(t, home, repo, nil)
		spawnTestSeedCatalog(t, home)
		handoffID := spawnTestAddHandoff(t, home, repo, "Phase 1 done",
			"## Summary\nDone.\n\n## Kickoff\n\n```text\nExecute Phase 2a of PLAN-2026-12-14-0001.\n```\n")
		ls := newSpawnMockLS(t, "conv-child-99998888")

		res, err := Spawn(ctx, SpawnOptions{
			Dir:           repo,
			Home:          home,
			HandoffID:     handoffID,
			EnvironmentID: "env-42",
			Tags:          []string{"auto"},
			Getenv:        spawnTestEnv(map[string]string{"ANTIGRAVITY_LS_ADDRESS": ls.addr}),
		})
		if err != nil || !res.OK || res.ExitCode != SpawnExitOK || res.Code != SpawnCodeOK {
			t.Fatalf("happy spawn failed: err=%v res=%+v", err, res)
		}
		if res.ConversationID != "conv-child-99998888" || res.ConversationLink != "conversation://conv-child-99998888" {
			t.Fatalf("unexpected conversation id/link: %+v", res)
		}
		if res.Hop != 1 || res.MaxHops != 6 || res.Model != "gemini-4-neon-high" {
			t.Fatalf("unexpected hop/model: %+v", res)
		}
		if ls.createCalls.Load() != 1 || ls.archiveCalls.Load() != 0 {
			t.Fatalf("calls create=%d archive=%d", ls.createCalls.Load(), ls.archiveCalls.Load())
		}
		if ls.lastCSRF != "tok-unit-test-999" || ls.lastCreate.EnvironmentID != "env-42" || ls.lastCreate.ProjectID != "proj-test-1" {
			t.Fatalf("unexpected wire request: csrf=%q req=%+v", ls.lastCSRF, ls.lastCreate)
		}
		wantHeader := "[FYR_AUTO_HANDOFF hop=1/6 root=conv-par parent=conv-par handoff=" + handoffID + "]\nExecute Phase 2a of PLAN-2026-12-14-0001."
		if len(ls.lastCreate.Prompt) != 1 || ls.lastCreate.Prompt[0].Text != wantHeader {
			t.Fatalf("unexpected prompt:\ngot:  %q\nwant: %q", ls.lastCreate.Prompt, wantHeader)
		}
		chains, found, err := conversations.LoadContinuationChains(home)
		if err != nil || !found || len(chains.Nodes) != 1 || chains.Nodes[0].ConversationID != "conv-child-99998888" {
			t.Fatalf("chains not persisted: found=%t err=%v chains=%+v", found, err, chains)
		}
		if _, err := os.Stat(conversations.ContinuationLogPath(home)); err != nil {
			t.Fatalf("continuation.log missing: %v", err)
		}
	})

	t.Run("dry run makes no HTTP call and does not mutate chains", func(t *testing.T) {
		repo := initTestGoRepo(t)
		home := t.TempDir()
		spawnTestEnableProject(t, home, repo, nil)
		spawnTestSeedCatalog(t, home)
		ls := newSpawnMockLS(t, "conv-never-called")

		res, err := Spawn(ctx, SpawnOptions{
			Dir:         repo,
			Home:        home,
			StdinPrompt: "Continue Phase 2",
			DryRun:      true,
			Getenv:      spawnTestEnv(map[string]string{"ANTIGRAVITY_LS_ADDRESS": ls.addr}),
		})
		if err != nil || !res.OK || !res.DryRun || res.ExitCode != SpawnExitOK {
			t.Fatalf("dry-run failed: err=%v res=%+v", err, res)
		}
		if ls.createCalls.Load() != 0 {
			t.Fatalf("dry-run called CreateConversation")
		}
		if _, found, err := conversations.LoadContinuationChains(home); err != nil || found {
			t.Fatalf("dry-run mutated chains: found=%t err=%v", found, err)
		}
	})

	t.Run("disabled and missing env return exit 3 fallback", func(t *testing.T) {
		repo := initTestGoRepo(t)
		home := t.TempDir()
		spawnTestSeedCatalog(t, home)

		res, err := Spawn(ctx, SpawnOptions{
			Dir: repo, Home: home, StdinPrompt: "Continue Phase 2", Getenv: spawnTestEnv(nil),
		})
		if err == nil || res.ExitCode != SpawnExitFallback || res.Code != SpawnCodeDisabled || !res.FallbackManual {
			t.Fatalf("disabled want exit 3 fallback, got exit=%d code=%s fb=%t err=%v", res.ExitCode, res.Code, res.FallbackManual, err)
		}

		spawnTestEnableProject(t, home, repo, nil)
		res, err = Spawn(ctx, SpawnOptions{
			Dir: repo, Home: home, StdinPrompt: "Continue Phase 2",
			Getenv: spawnTestEnv(map[string]string{testEnvCSRFName: "", "ANTIGRAVITY_PROJECT_ID": ""}),
		})
		if err == nil || res.ExitCode != SpawnExitFallback || res.Code != SpawnCodeMissingEnv || !res.FallbackManual {
			t.Fatalf("missing env want exit 3 missing_env, got exit=%d code=%s err=%v", res.ExitCode, res.Code, err)
		}
		if !strings.Contains(res.Message, "ANTIGRAVITY_CSRF_TOKEN") || !strings.Contains(res.Message, "ANTIGRAVITY_PROJECT_ID") {
			t.Fatalf("missing_env should name missing vars: %q", res.Message)
		}
	})

	t.Run("usage errors bare spawn mutually exclusive non-loopback control chars", func(t *testing.T) {
		repo := initTestGoRepo(t)
		home := t.TempDir()
		spawnTestEnableProject(t, home, repo, nil)
		spawnTestSeedCatalog(t, home)

		cases := []struct {
			name string
			opts SpawnOptions
		}{
			{"bare spawn", SpawnOptions{Dir: repo, Home: home, Getenv: spawnTestEnv(nil)}},
			{"multiple inputs", SpawnOptions{Dir: repo, Home: home, HandoffID: "HANDOFF-1", StdinPrompt: "hi", Getenv: spawnTestEnv(nil)}},
			{"non-loopback", SpawnOptions{Dir: repo, Home: home, StdinPrompt: "hi", Getenv: spawnTestEnv(map[string]string{"ANTIGRAVITY_LS_ADDRESS": "example.com:443"})}},
			{"env id control char", SpawnOptions{Dir: repo, Home: home, StdinPrompt: "hi", EnvironmentID: "env\n1", Getenv: spawnTestEnv(nil)}},
			{"model control char", SpawnOptions{Dir: repo, Home: home, StdinPrompt: "hi", Model: "m\r1", Getenv: spawnTestEnv(nil)}},
		}
		for _, tc := range cases {
			res, err := Spawn(ctx, tc.opts)
			if err == nil || res.ExitCode != SpawnExitUsage || res.Code != SpawnCodeUsage {
				t.Fatalf("%s want usage(2), got exit=%d code=%s err=%v", tc.name, res.ExitCode, res.Code, err)
			}
		}
	})

	t.Run("sandbox blocked 403 and conn refused scrub CSRF", func(t *testing.T) {
		repo := initTestGoRepo(t)
		home := t.TempDir()
		spawnTestEnableProject(t, home, repo, nil)
		spawnTestSeedCatalog(t, home)
		csrfVal := "csrf-marker-xyz-777"

		ls := newSpawnMockLS(t, "conv-x")
		ls.createStatus = http.StatusForbidden
		ls.createBody = "not allowed for HTTP " + csrfVal

		res, err := Spawn(ctx, SpawnOptions{
			Dir: repo, Home: home, StdinPrompt: "Continue Phase 2",
			Getenv: spawnTestEnv(map[string]string{"ANTIGRAVITY_LS_ADDRESS": ls.addr, testEnvCSRFName: csrfVal}),
		})
		if err == nil || res.ExitCode != SpawnExitFallback || res.Code != SpawnCodeSandboxBlocked || !res.FallbackManual {
			t.Fatalf("403 want sandbox_blocked(3), got exit=%d code=%s fb=%t err=%v", res.ExitCode, res.Code, res.FallbackManual, err)
		}
		if strings.Contains(res.Message, csrfVal) || strings.Contains(err.Error(), csrfVal) {
			t.Fatalf("CSRF value leaked in error: %q", res.Message)
		}

		// Closed loopback server -> ECONNREFUSED -> sandbox_blocked.
		lsClosed := newSpawnMockLS(t, "conv-y")
		lsClosed.srv.Close()
		res, err = Spawn(ctx, SpawnOptions{
			Dir: repo, Home: home, StdinPrompt: "Continue Phase 2",
			Getenv: spawnTestEnv(map[string]string{"ANTIGRAVITY_LS_ADDRESS": lsClosed.addr, testEnvCSRFName: csrfVal}),
		})
		if err == nil || res.ExitCode != SpawnExitFallback || res.Code != SpawnCodeSandboxBlocked || !res.FallbackManual {
			t.Fatalf("conn refused want sandbox_blocked(3), got exit=%d code=%s err=%v", res.ExitCode, res.Code, err)
		}
	})

	t.Run("missing handoff wrong kind and prompt file happy path", func(t *testing.T) {
		repo := initTestGoRepo(t)
		home := t.TempDir()
		spawnTestEnableProject(t, home, repo, nil)
		spawnTestSeedCatalog(t, home)
		planID := spawnTestAddPlan(t, home, repo, "PLAN-2026-12-14-0200-test", "Test", "- [ ] box\n")

		res, err := Spawn(ctx, SpawnOptions{
			Dir: repo, Home: home, HandoffID: "HANDOFF-missing", Getenv: spawnTestEnv(nil), DryRun: true,
		})
		if err == nil || res.ExitCode != SpawnExitGuard || res.Code != SpawnCodeMissingHandoff {
			t.Fatalf("missing handoff want missing_handoff(4), got exit=%d code=%s err=%v", res.ExitCode, res.Code, err)
		}
		res, err = Spawn(ctx, SpawnOptions{
			Dir: repo, Home: home, HandoffID: planID, Getenv: spawnTestEnv(nil), DryRun: true,
		})
		if err == nil || res.ExitCode != SpawnExitGuard || res.Code != SpawnCodeMissingHandoff {
			t.Fatalf("plan id want missing_handoff(4), got exit=%d code=%s err=%v", res.ExitCode, res.Code, err)
		}

		pf := filepath.Join(t.TempDir(), "prompt.txt")
		writeFile(t, pf, "Execute Phase 2b.\n")
		res, err = Spawn(ctx, SpawnOptions{
			Dir: repo, Home: home, PromptFile: pf, Getenv: spawnTestEnv(nil), DryRun: true,
		})
		if err != nil || !res.OK || !strings.Contains(res.PromptPreview, "handoff=none]") {
			t.Fatalf("prompt file happy failed: err=%v res=%+v", err, res)
		}
	})

	t.Run("double spawn hop cap and stall detection", func(t *testing.T) {
		repo := initTestGoRepo(t)
		home := t.TempDir()
		spawnTestEnableProject(t, home, repo, func(cfg *conversations.ContinuationConfig) {
			cfg.MaxHops = 2
		})
		spawnTestSeedCatalog(t, home)
		ls := newSpawnMockLS(t, "conv-hop-1")

		// Hop 1 succeeds.
		res1, err := Spawn(ctx, SpawnOptions{
			Dir: repo, Home: home, StdinPrompt: "Continue Phase 2",
			Getenv: spawnTestEnv(map[string]string{
				"ANTIGRAVITY_LS_ADDRESS":      ls.addr,
				"ANTIGRAVITY_CONVERSATION_ID": "conv-root-0001",
			}),
		})
		if err != nil || !res1.OK || res1.Hop != 1 {
			t.Fatalf("hop 1 failed: err=%v res=%+v", err, res1)
		}

		// Double-spawn from same parent refused.
		resDup, err := Spawn(ctx, SpawnOptions{
			Dir: repo, Home: home, StdinPrompt: "Continue Phase 2",
			Getenv: spawnTestEnv(map[string]string{
				"ANTIGRAVITY_LS_ADDRESS":      ls.addr,
				"ANTIGRAVITY_CONVERSATION_ID": "conv-root-0001",
			}),
		})
		if err == nil || resDup.ExitCode != SpawnExitGuard || resDup.Code != SpawnCodeAlreadySpawned {
			t.Fatalf("double spawn want already_spawned(4), got exit=%d code=%s err=%v", resDup.ExitCode, resDup.Code, err)
		}

		// Hop 2 from conv-hop-1 with zero progress -> stalled.
		resStall, err := Spawn(ctx, SpawnOptions{
			Dir: repo, Home: home, StdinPrompt: "Continue Phase 3",
			Getenv: spawnTestEnv(map[string]string{
				"ANTIGRAVITY_LS_ADDRESS":      ls.addr,
				"ANTIGRAVITY_CONVERSATION_ID": "conv-hop-1",
			}),
		})
		if err == nil || resStall.ExitCode != SpawnExitGuard || resStall.Code != SpawnCodeStalled {
			t.Fatalf("zero progress hop 2 want stalled(4), got exit=%d code=%s err=%v", resStall.ExitCode, resStall.Code, err)
		}

		// Make git progress -> hop 2 succeeds.
		writeFile(t, filepath.Join(repo, "progress.txt"), "done\n")
		runGit(t, repo, "add", "progress.txt")
		runGit(t, repo, "commit", "-m", "progress")
		ls.returnID = "conv-hop-2"
		res2, err := Spawn(ctx, SpawnOptions{
			Dir: repo, Home: home, StdinPrompt: "Continue Phase 3",
			Getenv: spawnTestEnv(map[string]string{
				"ANTIGRAVITY_LS_ADDRESS":      ls.addr,
				"ANTIGRAVITY_CONVERSATION_ID": "conv-hop-1",
			}),
		})
		if err != nil || !res2.OK || res2.Hop != 2 || res2.RootConversationID != "conv-root-0001" {
			t.Fatalf("hop 2 failed: err=%v res=%+v", err, res2)
		}

		// Hop 3 exceeds max_hops=2 -> max_hops.
		writeFile(t, filepath.Join(repo, "progress2.txt"), "done2\n")
		runGit(t, repo, "add", "progress2.txt")
		runGit(t, repo, "commit", "-m", "progress 2")
		resCap, err := Spawn(ctx, SpawnOptions{
			Dir: repo, Home: home, StdinPrompt: "Continue Phase 4",
			Getenv: spawnTestEnv(map[string]string{
				"ANTIGRAVITY_LS_ADDRESS":      ls.addr,
				"ANTIGRAVITY_CONVERSATION_ID": "conv-hop-2",
			}),
		})
		if err == nil || resCap.ExitCode != SpawnExitGuard || resCap.Code != SpawnCodeMaxHops {
			t.Fatalf("hop 3 want max_hops(4), got exit=%d code=%s err=%v", resCap.ExitCode, resCap.Code, err)
		}
	})

	t.Run("redaction scrubs prompt title and tags before marshal", func(t *testing.T) {
		repo := initTestGoRepo(t)
		home := t.TempDir()
		spawnTestEnableProject(t, home, repo, nil)
		spawnTestSeedCatalog(t, home)
		ls := newSpawnMockLS(t, "conv-redacted-1")

		sampleTok := "gh" + "p_" + strings.Repeat("a", 36)
		res, err := Spawn(ctx, SpawnOptions{
			Dir:         repo,
			Home:        home,
			Title:       "Title with " + sampleTok,
			Tags:        []string{"tag-" + sampleTok},
			StdinPrompt: "Continue Phase 2 with token " + sampleTok + "\nClean line.",
			Getenv:      spawnTestEnv(map[string]string{"ANTIGRAVITY_LS_ADDRESS": ls.addr}),
		})
		if err != nil || !res.OK || !res.Redacted {
			t.Fatalf("redaction spawn failed: err=%v res=%+v", err, res)
		}
		if strings.Contains(ls.lastCreate.Title, sampleTok) ||
			strings.Contains(strings.Join(ls.lastCreate.Tags, ","), sampleTok) ||
			strings.Contains(ls.lastCreate.Prompt[0].Text, sampleTok) {
			t.Fatalf("raw token leaked in CreateRequest: %+v", ls.lastCreate)
		}
	})

	t.Run("parent archival success and non-fatal archive failure", func(t *testing.T) {
		repo := initTestGoRepo(t)
		home := t.TempDir()
		spawnTestEnableProject(t, home, repo, nil)
		spawnTestSeedCatalog(t, home)
		ls := newSpawnMockLS(t, "conv-arch-ok")

		res, err := Spawn(ctx, SpawnOptions{
			Dir: repo, Home: home, StdinPrompt: "Continue Phase 2", ArchiveParent: true,
			Getenv: spawnTestEnv(map[string]string{
				"ANTIGRAVITY_LS_ADDRESS":      ls.addr,
				"ANTIGRAVITY_CONVERSATION_ID": "conv-arch-parent-1",
			}),
		})
		if err != nil || !res.OK || !res.ParentArchived || res.Warning != "" {
			t.Fatalf("archive ok failed: err=%v res=%+v", err, res)
		}
		if ls.archiveCalls.Load() != 1 {
			t.Fatalf("expected 1 archive call, got %d", ls.archiveCalls.Load())
		}

		// Archive failure keeps exit 0 + conversation link + warning.
		ls.returnID = "conv-arch-warn"
		ls.archiveErr = true
		res2, err := Spawn(ctx, SpawnOptions{
			Dir: repo, Home: home, StdinPrompt: "Continue Phase 2", ArchiveParent: true,
			Getenv: spawnTestEnv(map[string]string{
				"ANTIGRAVITY_LS_ADDRESS":      ls.addr,
				"ANTIGRAVITY_CONVERSATION_ID": "conv-arch-parent-2",
			}),
		})
		if err != nil || !res2.OK || res2.ExitCode != SpawnExitOK || res2.ConversationID != "conv-arch-warn" {
			t.Fatalf("archive error must not lose spawned link: err=%v res=%+v", err, res2)
		}
		if res2.ParentArchived || res2.Warning == "" {
			t.Fatalf("expected ParentArchived=false and Warning set, got %+v", res2)
		}
	})

	t.Run("corrupt config fails closed with exit 1", func(t *testing.T) {
		repo := initTestGoRepo(t)
		home := t.TempDir()
		cfgPath := conversations.ContinuationConfigPath(home)
		_ = os.MkdirAll(filepath.Dir(cfgPath), 0o700)
		writeFile(t, cfgPath, "{bad json")

		res, err := Spawn(ctx, SpawnOptions{
			Dir: repo, Home: home, StdinPrompt: "Continue Phase 2", Getenv: spawnTestEnv(nil),
		})
		if err == nil || res.ExitCode != SpawnExitError || res.Code != SpawnCodeAPIError {
			t.Fatalf("corrupt config want api_error(1), got exit=%d code=%s err=%v", res.ExitCode, res.Code, err)
		}
	})

	t.Run("sentinel disable allow-dirty with handoff nothing-queued handoff model-unavailable and HTTP 500", func(t *testing.T) {
		repo := initTestGoRepo(t)
		home := t.TempDir()
		spawnTestEnableProject(t, home, repo, nil)

		// Missing catalog in Spawn -> model_unavailable (exit 4).
		res, err := Spawn(ctx, SpawnOptions{
			Dir: repo, Home: home, StdinPrompt: "Continue Phase 2", Getenv: spawnTestEnv(nil), DryRun: true,
		})
		if err == nil || res.ExitCode != SpawnExitGuard || res.Code != SpawnCodeModelUnavailable {
			t.Fatalf("missing catalog want model_unavailable(4), got exit=%d code=%s err=%v", res.ExitCode, res.Code, err)
		}

		spawnTestSeedCatalog(t, home)

		// Project sentinel overrides enabled config -> disabled (exit 3).
		projSent := conversations.ContinuationProjectSentinelPath(repo)
		writeFile(t, projSent, "stop\n")
		res, err = Spawn(ctx, SpawnOptions{
			Dir: repo, Home: home, StdinPrompt: "Continue Phase 2", Getenv: spawnTestEnv(nil), DryRun: true,
		})
		if err == nil || res.ExitCode != SpawnExitFallback || res.Code != SpawnCodeDisabled || !res.FallbackManual {
			t.Fatalf("sentinel want disabled(3), got exit=%d code=%s fb=%t err=%v", res.ExitCode, res.Code, res.FallbackManual, err)
		}
		_ = os.Remove(projSent)

		// Handoff whose Kickoff is "Nothing queued" -> nothing_queued (exit 4).
		nqID := spawnTestAddHandoff(t, home, repo, "All done", "## Kickoff\n\n```text\nNothing queued.\n```\n")
		res, err = Spawn(ctx, SpawnOptions{
			Dir: repo, Home: home, HandoffID: nqID, Getenv: spawnTestEnv(nil), DryRun: true,
		})
		if err == nil || res.ExitCode != SpawnExitGuard || res.Code != SpawnCodeNothingQueued {
			t.Fatalf("nothing queued handoff want nothing_queued(4), got exit=%d code=%s err=%v", res.ExitCode, res.Code, err)
		}

		// Verified handoff satisfies --allow-dirty even without a compact ledger.
		okID := spawnTestAddHandoff(t, home, repo, "Phase 2 ready", "## Kickoff\n\n```text\nDo Phase 2.\n```\n")
		writeFile(t, filepath.Join(repo, "wip.txt"), "wip\n")
		res, err = Spawn(ctx, SpawnOptions{
			Dir: repo, Home: home, HandoffID: okID, AllowDirty: true, Getenv: spawnTestEnv(nil), DryRun: true,
		})
		if err != nil || !res.OK || res.DirtyTreeSHA == "" {
			t.Fatalf("allow-dirty with verified handoff failed: err=%v res=%+v", err, res)
		}

		// HTTP 500 -> api_error (exit 1) with CSRF scrubbed.
		ls := newSpawnMockLS(t, "conv-500")
		ls.createStatus = http.StatusInternalServerError
		csrfVal := "csrf-marker-500-abc"
		ls.createBody = `{"code":"internal","message":"boom ` + csrfVal + `"}`
		res, err = Spawn(ctx, SpawnOptions{
			Dir: repo, Home: home, HandoffID: okID, AllowDirty: true,
			Getenv: spawnTestEnv(map[string]string{"ANTIGRAVITY_LS_ADDRESS": ls.addr, testEnvCSRFName: csrfVal}),
		})
		if err == nil || res.ExitCode != SpawnExitError || res.Code != SpawnCodeAPIError {
			t.Fatalf("HTTP 500 want api_error(1), got exit=%d code=%s err=%v", res.ExitCode, res.Code, err)
		}
		if strings.Contains(res.Message, csrfVal) {
			t.Fatalf("CSRF value leaked on 500: %q", res.Message)
		}
	})
}
