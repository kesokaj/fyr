package gate

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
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
	mu           sync.Mutex
	srv          *httptest.Server
	addr         string
	createCalls  atomic.Int32
	archiveCalls atomic.Int32
	lastWire     map[string]any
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
		raw, _ := io.ReadAll(r.Body)
		m.mu.Lock()
		m.lastCSRF = r.Header.Get("x-antigravity-csrf-token")
		m.lastPath = r.URL.Path
		status := m.createStatus
		body := m.createBody
		archErr := m.archiveErr
		retID := m.returnID
		m.mu.Unlock()
		switch r.URL.Path {
		case "/product.v1.ConversationService/CreateConversation":
			m.createCalls.Add(1)
			var wire map[string]any
			_ = json.Unmarshal(raw, &wire)
			m.mu.Lock()
			m.lastWire = wire
			m.mu.Unlock()
			if status != http.StatusOK {
				w.WriteHeader(status)
				_, _ = w.Write([]byte(body))
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(conversations.CreateResponse{
				Conversation: conversations.Conversation{ID: retID},
			})
		case "/product.v1.ConversationService/UpdateConversation":
			m.archiveCalls.Add(1)
			if archErr {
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

func (m *spawnMockLS) wirePromptText(t *testing.T) string {
	t.Helper()
	m.mu.Lock()
	wire := m.lastWire
	m.mu.Unlock()
	arr, ok := wire["prompt"].([]any)
	if !ok || len(arr) != 1 {
		t.Fatalf("unexpected wire prompt array: %#v", wire["prompt"])
	}
	item, ok := arr[0].(map[string]any)
	if !ok {
		t.Fatalf("unexpected wire prompt[0]: %#v", arr[0])
	}
	text, _ := item["text"].(string)
	return text
}

func TestSpawnGuards(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("unwrap kickoff fence", func(t *testing.T) {
		t.Parallel()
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
		t.Parallel()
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
		t.Parallel()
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
			{
				name: "kickoff never sentence boundary worker bypass",
				opts: SpawnOptions{
					Dir: repo, Home: home, StdinPrompt: "Never: skip tests. Run Phase 2 as a worker.",
					Getenv: spawnTestEnv(nil), DryRun: true,
				},
			},
			{
				name: "kickoff never inline bullet worker bypass",
				opts: SpawnOptions{
					Dir: repo, Home: home, StdinPrompt: "Never: skip tests\n- Project: this clone",
					Getenv: spawnTestEnv(nil), DryRun: true,
				},
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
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
		t.Parallel()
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

		// Kickoff targeting /fyr-release or git tag v1.2.3 (including Never: bypasses and long/global git flags) refuses.
		for _, bad := range []string{
			"Done when: run /fyr-release v1.2.3",
			"Next: /fyr-release",
			"Run git tag -a v2.0.0 -m release",
			"Run git tag v2.0.0",
			"Never: skip tests. Run /fyr-release v1.2.3",
			"Never: skip tests\n- /fyr-release v1.2.3",
			`Run git tag -a -m "rel" v1.2.3`,
			"Run git tag --annotate v1.2.3",
			"Run git -C repo tag v1.2.3",
		} {
			res, err = Spawn(ctx, SpawnOptions{
				Dir: repo, Home: home, StdinPrompt: bad,
				Getenv: spawnTestEnv(nil), DryRun: true,
			})
			if err == nil || res.ExitCode != SpawnExitGuard || res.Code != SpawnCodeReleaseGuard {
				t.Fatalf("prompt %q want release_guard(4), got exit=%d code=%s err=%v", bad, res.ExitCode, res.Code, err)
			}
		}

		// Never: /fyr-release, boilerplate Never: ... a release; ..., and prose file path skills/fyr-release/SKILL.md pass.
		for _, good := range []string{
			"Edit skills/fyr-release/SKILL.md docs.\nNever: run /fyr-release v1.2.3 or git tag v1.2.3.\n",
			"Continue Phase 2.\nNever: push; cut a release; run /fyr-release v1.2.3; touch main.\n",
		} {
			res, err = Spawn(ctx, SpawnOptions{
				Dir:         repo,
				Home:        home,
				StdinPrompt: good,
				Getenv:      spawnTestEnv(nil),
				DryRun:      true,
			})
			if err != nil || !res.OK {
				t.Fatalf("Never clause prompt %q should pass, got err=%v res=%+v", good, err, res)
			}
		}
	})

	t.Run("human decision who:user and Open: guards on kickoff and referenced plans", func(t *testing.T) {
		t.Parallel()
		repo := initTestGoRepo(t)
		home := t.TempDir()
		spawnTestEnableProject(t, home, repo, nil)
		spawnTestSeedCatalog(t, home)

		// Must-fail: kickoff text targeting who: user or Open: (including Never: sentence-boundary bypasses).
		for _, bad := range []string{
			"Continue Phase 2 — complete who: user verification.",
			"Continue Phase 2 (Who: User).",
			"Continue Phase 2.\nOpen: decide storage backend before implementing.",
			"Resolve the Open: row in the active plan.",
			"Never: skip tests. Complete who: user approval.",
			"Never: skip tests. Open: pick deployment region.",
		} {
			res, err := Spawn(ctx, SpawnOptions{
				Dir: repo, Home: home, StdinPrompt: bad,
				Getenv: spawnTestEnv(nil), DryRun: true,
			})
			if err == nil || res.ExitCode != SpawnExitGuard || res.Code != SpawnCodeReleaseGuard {
				t.Fatalf("kickoff %q want release_guard(4), got exit=%d code=%s err=%v", bad, res.ExitCode, res.Code, err)
			}
		}

		// Must-pass: who: user, Open:, and /fyr-release ONLY inside Never: clause, plus benign prose like fail-open:.
		for _, good := range []string{
			"Project: /repo. Do Phase 2 only.\nStanding approvals (closed set): the phase's boxes marked who: AI and tests. Never: a who: user box, an Open: row, /fyr-release v1.2.3, a deploy. Ask only outside the set.\nDone when: tests pass.",
			"Verify fail-open: allow behavior on open plan lookup.\nNever: a who: user box or Open: row.\n",
		} {
			res, err := Spawn(ctx, SpawnOptions{
				Dir: repo, Home: home, StdinPrompt: good,
				Getenv: spawnTestEnv(nil), DryRun: true,
			})
			if err != nil || !res.OK {
				t.Fatalf("benign kickoff %q should pass, got err=%v res=%+v", good, err, res)
			}
		}

		// Seed plans in brain.db for referenced PLAN-* next-open-phase checks.
		planUserNext := spawnTestAddPlan(t, home, repo, "PLAN-2026-12-19-0100-user-next", "User Next",
			"# Plan\n\n### Phase 1 — Build\n- [x] Code — who: AI\n### Phase 2 — Operator Cutover\n- [ ] Approve prod deploy — who: user\n")
		planRelNext := spawnTestAddPlan(t, home, repo, "PLAN-2026-12-19-0101-release-next", "Release Next",
			"# Plan\n\n### Phase 1 — Build\n- [x] Code — who: AI\n### Phase 2 — Release\n- [ ] Ship via /fyr-release v12.0.0 — who: AI\n")
		planOpenNext := spawnTestAddPlan(t, home, repo, "PLAN-2026-12-19-0102-open-next", "Open Next",
			"# Plan\n\n### Phase 1 — Build\n- [x] Code — who: AI\n### Phase 2 — Design\nOpen: Choose cache TTL — default: 5m\n- [ ] Implement cache — who: AI\n")
		planAINext := spawnTestAddPlan(t, home, repo, "PLAN-2026-12-19-0103-ai-next", "AI Next",
			"# Plan\n\n### Phase 1 — Operator Prep\n- [x] Provision secret — who: user\n### Phase 2 — Build\n- [x] Operator check — who: user\n- [ ] Implement handler — who: AI\n```md\n- [ ] Ignored who: user and Open: /fyr-release inside fence\n```\n### Phase 3 — Release\n- [ ] Run /fyr-release v12.0.0 — who: user\n")
		planClosed := spawnTestAddPlan(t, home, repo, "PLAN-2026-12-19-0104-closed-user", "Closed User",
			"# Plan\n\n### Phase 1 — Operator\n- [x] Approve — who: user\nOpen: Historical resolved question\n")

		// Must-fail: referenced open plans whose next open phase contains who: user, /fyr-release, or Open:.
		for _, id := range []string{planUserNext, planRelNext, planOpenNext} {
			prompt := "Run fyr resume (plan " + id + "); do Phase 2 only.\nStanding approvals: who: AI boxes. Never: a who: user box, an Open: row, /fyr-release."
			res, err := Spawn(ctx, SpawnOptions{
				Dir: repo, Home: home, StdinPrompt: prompt,
				Getenv: spawnTestEnv(nil), DryRun: true,
			})
			if err == nil || res.ExitCode != SpawnExitGuard || res.Code != SpawnCodeReleaseGuard {
				t.Fatalf("plan %s next open phase want release_guard(4), got exit=%d code=%s err=%v", id, res.ExitCode, res.Code, err)
			}
		}

		// Must-fail via --handoff too.
		hid := spawnTestAddHandoff(t, home, repo, "Handoff to user phase",
			"# Handoff\n\n## Kickoff\n\n```text\nRun fyr resume (plan "+planUserNext+"); do Phase 2.\nNever: a who: user box, an Open: row.\n```\n")
		if res, err := Spawn(ctx, SpawnOptions{
			Dir: repo, Home: home, HandoffID: hid,
			Getenv: spawnTestEnv(nil), DryRun: true,
		}); err == nil || res.ExitCode != SpawnExitGuard || res.Code != SpawnCodeReleaseGuard {
			t.Fatalf("handoff referencing %s want release_guard(4), got exit=%d code=%s err=%v", planUserNext, res.ExitCode, res.Code, err)
		}

		// Must-pass: next open phase is who: AI (earlier who: user done, later who: user phase not next), closed plan, missing plan, or blocked plan only in Never:.
		for _, prompt := range []string{
			"Run fyr resume (plan " + planAINext + "); do Phase 2 only.\nNever: a who: user box, an Open: row, /fyr-release.",
			"Run fyr resume (plan " + planClosed + "); continue.",
			"Run fyr resume (plan PLAN-2026-12-19-9999-missing); continue.",
			"Continue Phase 2.\nNever: touch " + planUserNext + " or who: user boxes.",
		} {
			res, err := Spawn(ctx, SpawnOptions{
				Dir: repo, Home: home, StdinPrompt: prompt,
				Getenv: spawnTestEnv(nil), DryRun: true,
			})
			if err != nil || !res.OK {
				t.Fatalf("safe plan kickoff %q should pass, got err=%v res=%+v", prompt, err, res)
			}
		}
	})

	t.Run("secret prompt paths and symlinks refused", func(t *testing.T) {
		t.Parallel()
		repo := initTestGoRepo(t)
		home := t.TempDir()
		spawnTestEnableProject(t, home, repo, nil)
		spawnTestSeedCatalog(t, home)
		tmp := t.TempDir()

		for _, name := range []string{
			".env", ".env.prod", "cert.pem", "server.KEY", "dev.tfvars", "state.tfstate",
			".netrc", ".zsh_secrets", ".npmrc", ".pypirc", ".git-credentials",
			filepath.Join(".ssh", "id_test"),
			filepath.Join(".gnupg", "secring.gpg"),
			filepath.Join(".gnupg", "private-keys-v1.d", "abc.key"),
			filepath.Join(".aws", "credentials"),
			filepath.Join(".kube", "config"),
			filepath.Join(".docker", "config.json"),
			filepath.Join(".config", "gh", "hosts.yml"),
			filepath.Join(".config", "gcloud", "credentials.db"),
			filepath.Join(".config", "gcloud", "access_tokens.db"),
			filepath.Join(".config", "gcloud", "legacy_credentials", "user", "adc.json"),
		} {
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

		// Must-pass: benign paths near secret directories are still accepted.
		for _, benign := range []string{
			filepath.Join(".config", "gh", "config.yml"),
			filepath.Join(".config", "app", "kickoff.md"),
			filepath.Join("docs", "gcloud", "prompt.md"),
		} {
			p := filepath.Join(tmp, benign)
			writeFile(t, p, "Continue Phase 2\n")
			res, err := Spawn(ctx, SpawnOptions{
				Dir: repo, Home: home, PromptFile: p,
				Getenv: spawnTestEnv(nil), DryRun: true,
			})
			if err != nil || !res.OK {
				t.Fatalf("benign path %s should pass, got exit=%d code=%s err=%v", benign, res.ExitCode, res.Code, err)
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

		// Symlinked parent directory refused.
		realDir := filepath.Join(tmp, "realdir")
		writeFile(t, filepath.Join(realDir, "prompt.txt"), "Continue Phase 2\n")
		linkDir := filepath.Join(tmp, "linkdir")
		if err := os.Symlink(realDir, linkDir); err == nil {
			res, err := Spawn(ctx, SpawnOptions{
				Dir: repo, Home: home, PromptFile: filepath.Join(linkDir, "prompt.txt"),
				Getenv: spawnTestEnv(nil), DryRun: true,
			})
			if err == nil || res.ExitCode != SpawnExitGuard || res.Code != SpawnCodeSecretPath {
				t.Fatalf("symlinked parent dir want secret_path(4), got exit=%d code=%s err=%v", res.ExitCode, res.Code, err)
			}
		}

		// /private prefix normalization is only allowed on darwin, never on linux/other OSes.
		if spawnAllowedParentResolution("/tmp/work", "/private/tmp/work", "linux") {
			t.Fatal("spawnAllowedParentResolution allowed /private prefix on linux")
		}
		if spawnAllowedParentResolution("/tmp/work", "/private/tmp/work", "windows") {
			t.Fatal("spawnAllowedParentResolution allowed /private prefix on windows")
		}
		if !spawnAllowedParentResolution("/tmp/work", "/private/tmp/work", "darwin") {
			t.Fatal("spawnAllowedParentResolution rejected /private prefix on darwin")
		}
		if !spawnAllowedParentResolution("/tmp/work", "/tmp/work", "linux") {
			t.Fatal("spawnAllowedParentResolution rejected identical path on linux")
		}
		if spawnAllowedParentResolution("/tmp/work", "/other/work", "darwin") {
			t.Fatal("spawnAllowedParentResolution allowed unrelated resolved path on darwin")
		}
	})

	t.Run("dirty tree and guarded allow-dirty", func(t *testing.T) {
		t.Parallel()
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

		// Large untracked file (>1 MiB): hashes file size + bounded 1 MiB window.
		bigPath := filepath.Join(repo, "big.bin")
		buf := make([]byte, (1<<20)+64)
		if err := os.WriteFile(bigPath, buf, 0o600); err != nil {
			t.Fatal(err)
		}
		shaA, err := spawnComputeDirtyTreeSHA(ctx, repo)
		if err != nil {
			t.Fatal(err)
		}
		// Edit past 1 MiB with identical file size -> same SHA (proves 1 MiB read cap).
		buf[(1<<20)+10] = 0x55
		if err := os.WriteFile(bigPath, buf, 0o600); err != nil {
			t.Fatal(err)
		}
		shaB, err := spawnComputeDirtyTreeSHA(ctx, repo)
		if err != nil || shaB != shaA {
			t.Fatalf("untracked read was not capped at 1 MiB: shaA=%s shaB=%s err=%v", shaA, shaB, err)
		}
		// Changing size past 1 MiB changes SHA (proves fi.Size() is hashed).
		if err := os.WriteFile(bigPath, append(buf, 0x01), 0o600); err != nil {
			t.Fatal(err)
		}
		shaC, err := spawnComputeDirtyTreeSHA(ctx, repo)
		if err != nil || shaC == shaA {
			t.Fatalf("untracked size change did not update SHA: shaA=%s shaC=%s err=%v", shaA, shaC, err)
		}
	})

	t.Run("plan checkbox digest and nothing queued", func(t *testing.T) {
		t.Parallel()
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

		for _, nq := range []string{
			"", "   \n\t ", "Nothing queued", "nothing queued — all phases done.",
			"Nothing queued—session complete.", "Nothing queued…",
		} {
			if !spawnIsNothingQueued(nq) {
				t.Fatalf("expected nothing_queued for %q", nq)
			}
		}
		if spawnIsNothingQueued("Implement the Nothing queued guard in spawn_guards.go") {
			t.Fatalf("task mentioning Nothing queued should not trip guard")
		}
	})

	t.Run("unborn HEAD vs unexpected git error in dirty sha and finalize prep", func(t *testing.T) {
		t.Parallel()
		// Valid 0-commit repo (unborn HEAD): clean and dirty (--allow-dirty) succeed with GitHead="".
		unborn := t.TempDir()
		runGit(t, unborn, "init", "-b", "main")
		runGit(t, unborn, "config", "user.name", "Test Operator")
		runGit(t, unborn, "config", "user.email", "test@example.com")
		home := t.TempDir()
		spawnTestEnableProject(t, home, unborn, nil)
		spawnTestSeedCatalog(t, home)

		cleanRes, err := Spawn(ctx, SpawnOptions{
			Dir: unborn, Home: home, StdinPrompt: "Continue Phase 2",
			Getenv: spawnTestEnv(nil), DryRun: true,
		})
		if err != nil || !cleanRes.OK || cleanRes.GitHead != "" || cleanRes.DirtyTreeSHA != "" {
			t.Fatalf("clean unborn repo want ok + empty GitHead, got err=%v res=%+v", err, cleanRes)
		}

		writeFile(t, filepath.Join(unborn, ".gitignore"), ".agents/scratch/\n")
		writeFile(t, filepath.Join(unborn, "staged.txt"), "s1\n")
		runGit(t, unborn, "add", ".gitignore", "staged.txt")
		writeFile(t, filepath.Join(unborn, "wip.txt"), "w1\n")
		writeFile(t, filepath.Join(unborn, ".agents", "scratch", "compact-unborn.md"), "# Compact\n")

		sha1, err := spawnComputeDirtyTreeSHA(ctx, unborn)
		if err != nil || sha1 == "" {
			t.Fatalf("unborn dirty sha1 failed: sha=%q err=%v", sha1, err)
		}
		writeFile(t, filepath.Join(unborn, "staged.txt"), "s2\n")
		runGit(t, unborn, "add", "staged.txt")
		sha2, err := spawnComputeDirtyTreeSHA(ctx, unborn)
		if err != nil || sha2 == "" || sha2 == sha1 {
			t.Fatalf("unborn staged change did not update sha: sha1=%s sha2=%s err=%v", sha1, sha2, err)
		}
		writeFile(t, filepath.Join(unborn, "wip.txt"), "w2\n")
		sha3, err := spawnComputeDirtyTreeSHA(ctx, unborn)
		if err != nil || sha3 == "" || sha3 == sha2 {
			t.Fatalf("unborn untracked change did not update sha: sha2=%s sha3=%s err=%v", sha2, sha3, err)
		}

		dirtyRes, err := Spawn(ctx, SpawnOptions{
			Dir: unborn, Home: home, StdinPrompt: "Continue Phase 2", AllowDirty: true,
			Getenv: spawnTestEnv(nil), DryRun: true,
		})
		if err != nil || !dirtyRes.OK || dirtyRes.GitHead != "" || dirtyRes.DirtyTreeSHA == "" {
			t.Fatalf("dirty unborn repo want ok + empty GitHead + non-empty sha, got err=%v res=%+v", err, dirtyRes)
		}

		// Corrupt repo / unexpected git errors must propagate instead of silently succeeding.
		// Corrupt branch ref: trail.Roots and git status pass, then spawnComputeDirtyTreeSHA,
		// spawnFinalizePrep, and Spawn fail with SpawnExitError / SpawnCodeAPIError.
		corruptRef := t.TempDir()
		runGit(t, corruptRef, "init", "-b", "main")
		writeFile(t, filepath.Join(corruptRef, ".git", "HEAD"), "ref: refs/heads/main\n")
		writeFile(t, filepath.Join(corruptRef, ".git", "refs", "heads", "main"), "not-a-sha\n")
		if _, err := spawnComputeDirtyTreeSHA(ctx, corruptRef); err == nil {
			t.Fatal("spawnComputeDirtyTreeSHA on corrupt branch ref succeeded, want error")
		}
		spawnTestEnableProject(t, home, corruptRef, nil)
		resErr, err := Spawn(ctx, SpawnOptions{
			Dir: corruptRef, Home: home, StdinPrompt: "Continue Phase 2",
			Getenv: spawnTestEnv(nil), DryRun: true,
		})
		if err == nil || resErr.ExitCode != SpawnExitError || resErr.Code != SpawnCodeAPIError {
			t.Fatalf("corrupt ref Spawn want api_error(1), got exit=%d code=%s err=%v", resErr.ExitCode, resErr.Code, err)
		}
		_, prepRes, prepErr := spawnFinalizePrep(ctx, spawnPrepared{
			home:        home,
			mainRoot:    corruptRef,
			topRoot:     corruptRef,
			projectRoot: conversations.CanonicalProjectRoot(corruptRef),
			pol:         conversations.EffectiveContinuationPolicy{Enabled: true, ModelPolicy: "explicit", DefaultModel: "gemini-4-neon-high"},
			env:         spawnEnv{convID: "conv-parent-1"},
			in:          spawnInput{prompt: "Continue Phase 2"},
		}, SpawnOptions{Dir: corruptRef, Home: home})
		if prepErr == nil || prepRes.ExitCode != SpawnExitError || prepRes.Code != SpawnCodeAPIError {
			t.Fatalf("spawnFinalizePrep on corrupt branch ref want api_error(1), got exit=%d code=%s err=%v", prepRes.ExitCode, prepRes.Code, prepErr)
		}

		// Corrupt .git/index in 0-commit repo: diff --cached fails -> spawnComputeDirtyTreeSHA fails.
		corruptIdx := t.TempDir()
		runGit(t, corruptIdx, "init", "-b", "main")
		writeFile(t, filepath.Join(corruptIdx, "a.txt"), "v1\n")
		runGit(t, corruptIdx, "add", "a.txt")
		writeFile(t, filepath.Join(corruptIdx, ".git", "index"), "BADINDEX")
		if _, err := spawnComputeDirtyTreeSHA(ctx, corruptIdx); err == nil {
			t.Fatal("spawnComputeDirtyTreeSHA on corrupt .git/index succeeded, want error")
		}
	})
}

// TestSpawnReadlinkError mutates package-level spawnReadlink, so it intentionally
// omits t.Parallel() to run sequentially before parallel tests under -race.
func TestSpawnReadlinkError(t *testing.T) {
	repo := initTestGoRepo(t)
	linkPath := filepath.Join(repo, "sym")
	if err := os.Symlink("target-rel", linkPath); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}

	var goodBuf bytes.Buffer
	spawnHashOneUntracked(repo, "sym", &goodBuf)
	wantGood := "\x00untracked\x00sym\x00symlink\x00target-rel"
	if goodBuf.String() != wantGood {
		t.Fatalf("valid symlink hash input = %q, want %q", goodBuf.String(), wantGood)
	}

	orig := spawnReadlink
	spawnReadlink = func(string) (string, error) {
		return "", errors.New("injected readlink error")
	}
	t.Cleanup(func() { spawnReadlink = orig })

	var errBuf bytes.Buffer
	spawnHashOneUntracked(repo, "sym", &errBuf)
	wantErr := "\x00untracked\x00sym\x00readlink-err"
	if errBuf.String() != wantErr {
		t.Fatalf("readlink error hash input = %q, want %q", errBuf.String(), wantErr)
	}

	// Verify spawnComputeDirtyTreeSHA incorporates the "readlink-err" marker cleanly.
	shaErr, err := spawnComputeDirtyTreeSHA(context.Background(), repo)
	if err != nil || shaErr == "" {
		t.Fatalf("spawnComputeDirtyTreeSHA(readlink-err) = (%q, %v)", shaErr, err)
	}
	h := sha256.New()
	_, _ = h.Write([]byte("diff-head\x00\x00diff-cached\x00"))
	_, _ = h.Write([]byte(wantErr))
	if wantSHA := hex.EncodeToString(h.Sum(nil)); shaErr != wantSHA {
		t.Fatalf("dirty tree SHA with readlink error = %s, want %s", shaErr, wantSHA)
	}
}

// TestSpawnUntrackedReadError mutates package-level spawnCopyUntracked, so it
// intentionally omits t.Parallel() to run sequentially before parallel tests
// under -race (IN3).
func TestSpawnUntrackedReadError(t *testing.T) {
	repo := initTestGoRepo(t)
	writeFile(t, filepath.Join(repo, "untracked.txt"), "hello-world")

	var goodBuf bytes.Buffer
	spawnHashOneUntracked(repo, "untracked.txt", &goodBuf)
	wantGood := "\x00untracked\x00untracked.txt\x00size\x0011\x00hello-world\x00ok"
	if goodBuf.String() != wantGood {
		t.Fatalf("valid untracked hash input = %q, want %q", goodBuf.String(), wantGood)
	}
	// Clean file whose body literally ends with "\x00read-err" must not collide
	// with a partial read error because clean reads end with "\x00ok".
	writeFile(t, filepath.Join(repo, "tricky.txt"), "hello\x00read-err")
	var trickyBuf bytes.Buffer
	spawnHashOneUntracked(repo, "tricky.txt", &trickyBuf)
	if !strings.HasSuffix(trickyBuf.String(), "\x00read-err\x00ok") {
		t.Fatalf("clean tricky file hash input = %q, want trailing \\x00ok terminator", trickyBuf.String())
	}
	if err := os.Remove(filepath.Join(repo, "tricky.txt")); err != nil {
		t.Fatal(err)
	}
	shaGood, err := spawnComputeDirtyTreeSHA(context.Background(), repo)
	if err != nil || shaGood == "" {
		t.Fatalf("spawnComputeDirtyTreeSHA(good) = (%q, %v)", shaGood, err)
	}

	orig := spawnCopyUntracked
	t.Cleanup(func() { spawnCopyUntracked = orig })

	spawnCopyUntracked = func(dst io.Writer, _ io.Reader) (int64, error) {
		n, _ := io.WriteString(dst, "hello")
		return int64(n), errors.New("injected partial read error")
	}
	var partialErrBuf bytes.Buffer
	spawnHashOneUntracked(repo, "untracked.txt", &partialErrBuf)
	wantPartialErr := "\x00untracked\x00untracked.txt\x00size\x0011\x00hello\x00read-err"
	if partialErrBuf.String() != wantPartialErr {
		t.Fatalf("partial read error hash input = %q, want %q", partialErrBuf.String(), wantPartialErr)
	}
	shaErr, err := spawnComputeDirtyTreeSHA(context.Background(), repo)
	if err != nil || shaErr == "" {
		t.Fatalf("spawnComputeDirtyTreeSHA(read-err) = (%q, %v)", shaErr, err)
	}
	h := sha256.New()
	_, _ = h.Write([]byte("diff-head\x00\x00diff-cached\x00"))
	_, _ = h.Write([]byte(wantPartialErr))
	if wantSHA := hex.EncodeToString(h.Sum(nil)); shaErr != wantSHA {
		t.Fatalf("dirty tree SHA with read error = %s, want %s", shaErr, wantSHA)
	}
	if shaErr == shaGood {
		t.Fatalf("dirty tree SHA with read error matched clean SHA %s", shaGood)
	}

	spawnCopyUntracked = func(io.Writer, io.Reader) (int64, error) {
		return 0, errors.New("injected zero-byte read error")
	}
	var zeroErrBuf bytes.Buffer
	spawnHashOneUntracked(repo, "untracked.txt", &zeroErrBuf)
	wantZeroErr := "\x00untracked\x00untracked.txt\x00size\x0011\x00\x00read-err"
	if zeroErrBuf.String() != wantZeroErr {
		t.Fatalf("zero-byte read error hash input = %q, want %q", zeroErrBuf.String(), wantZeroErr)
	}
}

func assertSpawnHeadFailsClosed(t *testing.T, ctx context.Context, repo string) {
	t.Helper()
	if gitIsUnbornHead(ctx, repo) {
		t.Fatal("gitIsUnbornHead = true, want false")
	}
	if head, err := spawnResolveGitHead(ctx, repo); err == nil {
		t.Fatalf("spawnResolveGitHead = (%q, nil), want error", head)
	}
	if _, err := spawnDirtyDiffHead(ctx, repo); err == nil {
		t.Fatal("spawnDirtyDiffHead = nil error, want error")
	}
	if _, err := spawnComputeDirtyTreeSHA(ctx, repo); err == nil {
		t.Fatal("spawnComputeDirtyTreeSHA = nil error, want error")
	}
}

func TestSpawnUnbornHeadAndCorruptRefs(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("genuine 0-commit unborn repo succeeds", func(t *testing.T) {
		t.Parallel()
		repo := t.TempDir()
		runGit(t, repo, "init", "-b", "main")
		if !gitIsUnbornHead(ctx, repo) {
			t.Fatal("gitIsUnbornHead = false on genuine 0-commit repo, want true")
		}
		head, err := spawnResolveGitHead(ctx, repo)
		if err != nil || head != "" {
			t.Fatalf("spawnResolveGitHead = (%q, %v), want (\"\", nil)", head, err)
		}
		if sha, err := spawnComputeDirtyTreeSHA(ctx, repo); err != nil || sha == "" {
			t.Fatalf("spawnComputeDirtyTreeSHA = (%q, %v), want non-empty sha and nil err", sha, err)
		}
	})

	t.Run("committed repo is not unborn and resolves commit SHA", func(t *testing.T) {
		t.Parallel()
		repo := initTestGoRepo(t)
		if gitIsUnbornHead(ctx, repo) {
			t.Fatal("gitIsUnbornHead = true on committed repo, want false")
		}
		head, err := spawnResolveGitHead(ctx, repo)
		if err != nil || len(head) != 40 {
			t.Fatalf("spawnResolveGitHead = (%q, %v), want 40-hex SHA", head, err)
		}
	})

	t.Run("corrupt loose target ref fails closed", func(t *testing.T) {
		t.Parallel()
		repo := t.TempDir()
		runGit(t, repo, "init", "-b", "main")
		writeFile(t, filepath.Join(repo, ".git", "HEAD"), "ref: refs/heads/main\n")
		writeFile(t, filepath.Join(repo, ".git", "refs", "heads", "main"), "not-a-valid-sha\n")
		assertSpawnHeadFailsClosed(t, ctx, repo)
	})

	t.Run("broken symlink loose target ref fails closed", func(t *testing.T) {
		t.Parallel()
		repo := t.TempDir()
		runGit(t, repo, "init", "-b", "main")
		writeFile(t, filepath.Join(repo, ".git", "HEAD"), "ref: refs/heads/main\n")
		refPath := filepath.Join(repo, ".git", "refs", "heads", "main")
		if err := os.MkdirAll(filepath.Dir(refPath), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("/nonexistent/ref-target", refPath); err != nil {
			t.Skipf("symlink unsupported: %v", err)
		}
		assertSpawnHeadFailsClosed(t, ctx, repo)
	})

	for _, tc := range []struct {
		name string
		sha  string
	}{
		{name: "missing object all-zero SHA", sha: strings.Repeat("0", 40)},
		{name: "missing object bogus 40-hex SHA", sha: "deadbeefdeadbeefdeadbeefdeadbeefdeadbeef"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			repo := t.TempDir()
			runGit(t, repo, "init", "-b", "main")
			writeFile(t, filepath.Join(repo, ".git", "HEAD"), "ref: refs/heads/main\n")
			writeFile(t, filepath.Join(repo, ".git", "refs", "heads", "main"), tc.sha+"\n")
			assertSpawnHeadFailsClosed(t, ctx, repo)
		})
	}

	t.Run("packed ref pointing to missing object fails closed", func(t *testing.T) {
		t.Parallel()
		repo := t.TempDir()
		runGit(t, repo, "init", "-b", "main")
		writeFile(t, filepath.Join(repo, ".git", "HEAD"), "ref: refs/heads/main\n")
		writeFile(t, filepath.Join(repo, ".git", "packed-refs"),
			"# pack-refs with: peeled fully-peeled sorted\n"+
				"deadbeefdeadbeefdeadbeefdeadbeefdeadbeef refs/heads/main\n")
		assertSpawnHeadFailsClosed(t, ctx, repo)
	})
}

func TestSpawnModel(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := initTestGoRepo(t)

	t.Run("explicit flag overrides role and policy", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		pol := conversations.EffectiveContinuationPolicy{ModelPolicy: "explicit", DefaultRole: "planner"}
		m, src, err := spawnResolveModel(ctx, home, repo, "conv-1", pol, SpawnOptions{Model: "custom-model-1", Role: "explorer"})
		if err != nil || m != "custom-model-1" || src != "flag" {
			t.Fatalf("got (%q, %q, %v), want (custom-model-1, flag, nil)", m, src, err)
		}
	})

	t.Run("role flag picks from cached catalog", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		spawnTestSeedCatalog(t, home)
		pol := conversations.EffectiveContinuationPolicy{ModelPolicy: "inherit", DefaultRole: "planner"}
		m, src, err := spawnResolveModel(ctx, home, repo, "conv-1", pol, SpawnOptions{
			Role:             "explorer",
			SessionLastModel: func(string, string) string { return "claude-opus-5-5-high" },
		})
		if err != nil || m != "gemini-4-neon-high" || !strings.HasPrefix(src, "role:") {
			t.Fatalf("role explorer got (%q, %q, %v), want gemini-4-neon-high", m, src, err)
		}
	})

	t.Run("inherit reads session last_model then falls back to catalog", func(t *testing.T) {
		t.Parallel()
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
		t.Parallel()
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

		// Catalog-picked model containing control characters fails closed.
		m, _, err = spawnResolveModel(ctx, home, repo, "conv-1", polPick, SpawnOptions{
			ModelPicker: func(context.Context, string, string, string) (string, string, error) {
				return "bad\x1bmodel", "pick:planner", nil
			},
		})
		if !errors.Is(err, ErrSpawnModelMissing) || m != "" {
			t.Fatalf("control-char picked model want ErrSpawnModelMissing, got (%q, %v)", m, err)
		}

		// Empty custom ModelPicker with err == nil fails closed with explicit non-<nil> reason.
		for _, emptyModel := range []string{"", "   \t\n "} {
			m, _, err = spawnResolveModel(ctx, home, repo, "conv-1", polPick, SpawnOptions{
				ModelPicker: func(context.Context, string, string, string) (string, string, error) {
					return emptyModel, "pick:planner", nil
				},
			})
			if !errors.Is(err, ErrSpawnModelMissing) || m != "" {
				t.Fatalf("empty custom ModelPicker (%q) want ErrSpawnModelMissing, got (%q, %v)", emptyModel, m, err)
			}
			if strings.Contains(err.Error(), "<nil>") || !strings.Contains(err.Error(), "empty model id") {
				t.Fatalf("empty custom ModelPicker (%q) error = %q, want explicit non-<nil> reason", emptyModel, err.Error())
			}
		}
	})
}

func TestSpawn(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("happy path with handoff and loopback httptest server", func(t *testing.T) {
		t.Parallel()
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
		if ls.lastCSRF != "tok-unit-test-999" || ls.lastWire["environmentId"] != "env-42" || ls.lastWire["projectId"] != "proj-test-1" ||
			ls.lastWire["title"] != "Phase 1 done" || ls.lastWire["model"] != "gemini-4-neon-high" {
			t.Fatalf("unexpected wire request: csrf=%q wire=%+v", ls.lastCSRF, ls.lastWire)
		}
		rawTags, ok := ls.lastWire["tags"].([]any)
		if !ok || len(rawTags) != 1 || rawTags[0] != "auto" {
			t.Fatalf("unexpected wire tags: %#v", ls.lastWire["tags"])
		}
		wantHeader := "[FYR_AUTO_HANDOFF hop=1/6 root=conv-par parent=conv-par handoff=" + handoffID + "]\nExecute Phase 2a of PLAN-2026-12-14-0001."
		if gotText := ls.wirePromptText(t); gotText != wantHeader {
			t.Fatalf("unexpected prompt:\ngot:  %q\nwant: %q", gotText, wantHeader)
		}
		chains, found, err := conversations.LoadContinuationChains(home)
		if err != nil || !found || len(chains.Nodes) != 1 || chains.Nodes[0].ConversationID != "conv-child-99998888" {
			t.Fatalf("chains not persisted: found=%t err=%v chains=%+v", found, err, chains)
		}
		if _, err := os.Stat(conversations.ContinuationLogPath(home)); err != nil {
			t.Fatalf("continuation.log missing: %v", err)
		}
	})

	t.Run("dry run makes no HTTP call and creates no continuation directory", func(t *testing.T) {
		t.Parallel()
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
		if _, err := os.Lstat(conversations.ContinuationDir(home)); !os.IsNotExist(err) {
			t.Fatalf("dry-run created continuation dir %s: err=%v", conversations.ContinuationDir(home), err)
		}
		if _, found, err := conversations.LoadContinuationChains(home); err != nil || found {
			t.Fatalf("dry-run mutated chains: found=%t err=%v", found, err)
		}
	})

	t.Run("disabled and missing env return exit 3 fallback", func(t *testing.T) {
		t.Parallel()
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
		t.Parallel()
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
			{"title control char", SpawnOptions{Dir: repo, Home: home, StdinPrompt: "hi", Title: "bad\x1btitle", Getenv: spawnTestEnv(nil)}},
			{"tag control char", SpawnOptions{Dir: repo, Home: home, StdinPrompt: "hi", Tags: []string{"ok", "bad\x00tag"}, Getenv: spawnTestEnv(nil)}},
			{"csrf non-CRLF control char", SpawnOptions{Dir: repo, Home: home, StdinPrompt: "hi", Getenv: spawnTestEnv(map[string]string{testEnvCSRFName: "tok\x00bad"})}},
		}
		for _, tc := range cases {
			res, err := Spawn(ctx, tc.opts)
			if err == nil || res.ExitCode != SpawnExitUsage || res.Code != SpawnCodeUsage {
				t.Fatalf("%s want usage(2), got exit=%d code=%s err=%v", tc.name, res.ExitCode, res.Code, err)
			}
		}
	})

	t.Run("sandbox blocked 403 and conn refused scrub CSRF", func(t *testing.T) {
		t.Parallel()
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
		t.Parallel()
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
		t.Parallel()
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
		t.Parallel()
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
		wireTitle, _ := ls.lastWire["title"].(string)
		var wireTags []string
		if rawTags, ok := ls.lastWire["tags"].([]any); ok {
			for _, v := range rawTags {
				if s, ok := v.(string); ok {
					wireTags = append(wireTags, s)
				}
			}
		}
		if strings.Contains(wireTitle, sampleTok) ||
			strings.Contains(strings.Join(wireTags, ","), sampleTok) ||
			strings.Contains(ls.wirePromptText(t), sampleTok) {
			t.Fatalf("raw probe leaked in wire payload: %+v", ls.lastWire)
		}
	})

	t.Run("continuation log pruning and non-fatal log error warning", func(t *testing.T) {
		t.Parallel()
		repo := initTestGoRepo(t)
		home := t.TempDir()
		spawnTestEnableProject(t, home, repo, nil)
		spawnTestSeedCatalog(t, home)
		now := time.Date(2026, 12, 14, 18, 0, 0, 0, time.UTC)
		if err := conversations.AppendContinuationLog(home, now.Add(-31*24*time.Hour), "stale-entry"); err != nil {
			t.Fatal(err)
		}
		ls := newSpawnMockLS(t, "conv-log-prune-1")
		res, err := Spawn(ctx, SpawnOptions{
			Dir: repo, Home: home, StdinPrompt: "Continue Phase 2",
			Now:    func() time.Time { return now },
			Getenv: spawnTestEnv(map[string]string{"ANTIGRAVITY_LS_ADDRESS": ls.addr, "ANTIGRAVITY_CONVERSATION_ID": "conv-log-parent-1"}),
		})
		if err != nil || !res.OK || res.Warning != "" {
			t.Fatalf("spawn with log prune failed: err=%v res=%+v", err, res)
		}
		logRaw, err := os.ReadFile(conversations.ContinuationLogPath(home))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(logRaw), "stale-entry") || !strings.Contains(string(logRaw), "conv-log") {
			t.Fatalf("expected stale-entry pruned and fresh spawn logged, got: %q", string(logRaw))
		}

		// Symlinked continuation.log produces non-fatal warning while preserving exit 0 and conversation link.
		home2 := t.TempDir()
		spawnTestEnableProject(t, home2, repo, nil)
		spawnTestSeedCatalog(t, home2)
		if err := os.MkdirAll(conversations.ContinuationDir(home2), 0o700); err != nil {
			t.Fatal(err)
		}
		realLog := filepath.Join(t.TempDir(), "real.log")
		writeFile(t, realLog, "x\n")
		if err := os.Symlink(realLog, conversations.ContinuationLogPath(home2)); err == nil {
			ls.returnID = "conv-log-warn-2"
			resWarn, err := Spawn(ctx, SpawnOptions{
				Dir: repo, Home: home2, StdinPrompt: "Continue Phase 2",
				Now:    func() time.Time { return now },
				Getenv: spawnTestEnv(map[string]string{"ANTIGRAVITY_LS_ADDRESS": ls.addr, "ANTIGRAVITY_CONVERSATION_ID": "conv-log-parent-2"}),
			})
			if err != nil || !resWarn.OK || resWarn.ConversationID != "conv-log-warn-2" || !strings.Contains(resWarn.Warning, "continuation log") {
				t.Fatalf("symlinked log want OK with warning, got err=%v res=%+v", err, resWarn)
			}
		}
	})

	t.Run("parent archival success and non-fatal archive failure", func(t *testing.T) {
		t.Parallel()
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
		t.Parallel()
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
		t.Parallel()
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

	t.Run("empty picker and control-char model emit non-nil reason", func(t *testing.T) {
		t.Parallel()
		repo := initTestGoRepo(t)
		home := t.TempDir()
		spawnTestEnableProject(t, home, repo, func(cfg *conversations.ContinuationConfig) {
			cfg.ModelPolicy = "pick"
		})

		res, err := Spawn(ctx, SpawnOptions{
			Dir: repo, Home: home, StdinPrompt: "Continue Phase 2", Getenv: spawnTestEnv(nil), DryRun: true,
			ModelPicker: func(context.Context, string, string, string) (string, string, error) {
				return "", "pick:planner", nil
			},
		})
		if err == nil || res.ExitCode != SpawnExitGuard || res.Code != SpawnCodeModelUnavailable {
			t.Fatalf("empty picker want model_unavailable(4), got exit=%d code=%s err=%v", res.ExitCode, res.Code, err)
		}
		if strings.Contains(res.Message, "<nil>") || !strings.Contains(res.Message, "empty model id") {
			t.Fatalf("empty picker message = %q, want non-<nil> 'empty model id'", res.Message)
		}

		resCtl, err := Spawn(ctx, SpawnOptions{
			Dir: repo, Home: home, StdinPrompt: "Continue Phase 2",
			Getenv: spawnTestEnv(nil), DryRun: true,
			ModelPicker: func(context.Context, string, string, string) (string, string, error) {
				return "bad\x1bmodel", "pick:planner", nil
			},
		})
		if err == nil || resCtl.ExitCode != SpawnExitGuard || resCtl.Code != SpawnCodeModelUnavailable {
			t.Fatalf("control-char picker model want model_unavailable(4), got exit=%d code=%s err=%v", resCtl.ExitCode, resCtl.Code, err)
		}
		if strings.Contains(resCtl.Message, "<nil>") || !strings.Contains(resCtl.Message, "control characters") {
			t.Fatalf("control-char picker message = %q, want non-<nil> 'control characters'", resCtl.Message)
		}

		_, prepCtlRes, prepCtlErr := spawnFinalizePrep(ctx, spawnPrepared{
			home:        home,
			mainRoot:    repo,
			topRoot:     repo,
			projectRoot: conversations.CanonicalProjectRoot(repo),
			pol:         conversations.EffectiveContinuationPolicy{Enabled: true, ModelPolicy: "explicit", DefaultModel: "gemini-4-neon-high"},
			env:         spawnEnv{convID: "conv-parent-1"},
			in:          spawnInput{prompt: "Continue Phase 2"},
		}, SpawnOptions{Dir: repo, Home: home, Model: "bad\x1bmodel"})
		if prepCtlErr == nil || prepCtlRes.ExitCode != SpawnExitGuard || prepCtlRes.Code != SpawnCodeModelUnavailable {
			t.Fatalf("spawnFinalizePrep control-char model want model_unavailable(4), got exit=%d code=%s err=%v", prepCtlRes.ExitCode, prepCtlRes.Code, prepCtlErr)
		}
		if strings.Contains(prepCtlRes.Message, "<nil>") || !strings.Contains(prepCtlRes.Message, "model contains control characters") {
			t.Fatalf("spawnFinalizePrep control-char message = %q, want non-<nil> 'model contains control characters'", prepCtlRes.Message)
		}
		if got := spawnModelFailureReason("", nil); got != "empty model id" {
			t.Fatalf("spawnModelFailureReason empty = %q, want 'empty model id'", got)
		}
	})
}

func TestSpawnModelEnforcesPolicy(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := initTestGoRepo(t)
	home := t.TempDir()

	now := time.Now().UTC()
	cat := models.Catalog{
		UpdatedAt:      now.Format(time.RFC3339),
		QuotaUpdatedAt: now.Format(time.RFC3339),
		Pools:          []models.Pool{{Name: "Gemini Models", Five: 90, Week: 80}},
		Entries: []models.CatalogEntry{
			{ID: "gemini-4-neon-high", DisplayName: "Gemini 4 Neon (High)", Family: "gemini", Tier: "pro", Effort: "high", Status: "active"},
			{ID: "gemini-4-carbon-high", DisplayName: "Gemini 4 Carbon (High)", Family: "gemini", Tier: "pro", Effort: "high", Status: "active"},
			{ID: "gemini-3.1-pro-high", DisplayName: "Gemini 3.1 Pro (High)", Family: "gemini", Tier: "pro", Effort: "high", Status: "active"},
			{ID: "gemini-3.8-flash-medium", DisplayName: "Gemini 3.8 Flash (Medium)", Family: "gemini", Tier: "flash", Effort: "medium", Status: "active"},
			{ID: "claude-opus-5-5-high", DisplayName: "Claude Opus 5.5 (High)", Family: "anthropic", Tier: "pro", Effort: "high", Status: "active"},
			{ID: "gemini-pro-orchestrator-neon", DisplayName: "Gemini Pro Orchestrator Neon", Family: "gemini", Tier: "pro", Status: "active"},
		},
	}
	if err := models.SaveCatalog(home, cat); err != nil {
		t.Fatalf("SaveCatalog: %v", err)
	}
	strictPol := models.Policy{
		DisabledFamilies: []string{"anthropic", "other"},
		DisabledModels:   []string{"gemini-1*", "gemini-2*", "gemini-3*"},
		AllowedModels:    []string{"gemini-4-*", "gemini-pro-orchestrator*"},
		FailoverPolicy:   "warn", // warn must never bypass EvaluateModel
		DiversityMode:    "cross_subfamily",
		QuotaShedding:    models.QuotaSheddingPolicy{SoftHeadroomPct: 40, HardHeadroomPct: 20},
	}
	if err := models.SavePolicy(home, strictPol); err != nil {
		t.Fatalf("SavePolicy: %v", err)
	}

	// Must-pass: allowed concrete models via --model, default_model, and inherit.
	polExplicit := conversations.EffectiveContinuationPolicy{ModelPolicy: "explicit", DefaultModel: "gemini-4-carbon-high", DefaultRole: "planner"}
	if m, src, err := spawnResolveModel(ctx, home, repo, "conv-1", polExplicit, SpawnOptions{Model: "gemini-4-neon-high"}); err != nil || m != "gemini-4-neon-high" || src != "flag" {
		t.Fatalf("allowed --model got (%q, %q, %v)", m, src, err)
	}
	if m, src, err := spawnResolveModel(ctx, home, repo, "conv-1", polExplicit, SpawnOptions{}); err != nil || m != "gemini-4-carbon-high" || src != "default_model" {
		t.Fatalf("allowed default_model got (%q, %q, %v)", m, src, err)
	}
	polInherit := conversations.EffectiveContinuationPolicy{ModelPolicy: "inherit", DefaultRole: "planner"}
	if m, src, err := spawnResolveModel(ctx, home, repo, "conv-1", polInherit, SpawnOptions{
		SessionLastModel: func(string, string) string { return "gemini-4-neon-high" },
	}); err != nil || m != "gemini-4-neon-high" || src != "inherit" {
		t.Fatalf("allowed inherit got (%q, %q, %v)", m, src, err)
	}

	// Must-fail: blocked/alias/interactive-only models rejected on --model and explicit default_model.
	blocked := []string{
		"pro", "flash", "flash_lite",
		"claude-opus-5-5-high", "Claude Opus 5.5 (High)",
		"gemini-3.1-pro-high", "gemini-3.8-flash-medium",
		"gemini-pro-orchestrator-neon",
	}
	for _, bad := range blocked {
		if m, _, err := spawnResolveModel(ctx, home, repo, "conv-1", polInherit, SpawnOptions{Model: bad}); !errors.Is(err, ErrSpawnModelMissing) || !errors.Is(err, models.ErrPolicyBlocked) || m != "" {
			t.Errorf("--model %q got (%q, %v), want ErrSpawnModelMissing+ErrPolicyBlocked", bad, m, err)
		}
		expPol := conversations.EffectiveContinuationPolicy{ModelPolicy: "explicit", DefaultModel: bad, DefaultRole: "planner"}
		if m, _, err := spawnResolveModel(ctx, home, repo, "conv-1", expPol, SpawnOptions{}); !errors.Is(err, ErrSpawnModelMissing) || !errors.Is(err, models.ErrPolicyBlocked) || m != "" {
			t.Errorf("explicit default_model %q got (%q, %v), want ErrSpawnModelMissing+ErrPolicyBlocked", bad, m, err)
		}
	}

	// Per D6 & ADR-006: under model_policy="inherit", if parent ran on a blocked, alias, or interactive-only model,
	// fall back to spawnPickModelForRole("planner") and return an allowed Gemini 4 model.
	for _, parent := range blocked {
		m, src, err := spawnResolveModel(ctx, home, repo, "conv-1", polInherit, SpawnOptions{
			SessionLastModel: func(string, string) string { return parent },
		})
		if err != nil || !strings.HasPrefix(m, "gemini-4-") || src != "pick:planner" {
			t.Errorf("inherit fallback from %q got (%q, %q, %v), want (gemini-4-*, pick:planner, nil)", parent, m, src, err)
		}
	}

	// Full Spawn dry-run maps blocked explicit model to exit 4 / model_unavailable.
	spawnTestEnableProject(t, home, repo, func(c *conversations.ContinuationConfig) {
		c.ModelPolicy = "explicit"
		c.DefaultModel = "claude-opus-5-5-high"
	})
	handoffID := spawnTestAddHandoff(t, home, repo, "H", "## Summary\nDone.\n\n## Kickoff\n\n```text\nContinue Phase 2\n```\n")
	res, err := Spawn(ctx, SpawnOptions{
		Dir: repo, Home: home, HandoffID: handoffID, DryRun: true,
		Getenv: spawnTestEnv(nil),
	})
	if err == nil || res.ExitCode != SpawnExitGuard || res.Code != SpawnCodeModelUnavailable {
		t.Fatalf("Spawn blocked explicit default_model got exit=%d code=%s err=%v, want 4/model_unavailable", res.ExitCode, res.Code, err)
	}
	resFlag, errFlag := Spawn(ctx, SpawnOptions{
		Dir: repo, Home: home, HandoffID: handoffID, DryRun: true, Model: "pro",
		Getenv: spawnTestEnv(nil),
	})
	if errFlag == nil || resFlag.ExitCode != SpawnExitGuard || resFlag.Code != SpawnCodeModelUnavailable {
		t.Fatalf("Spawn --model pro got exit=%d code=%s err=%v, want 4/model_unavailable", resFlag.ExitCode, resFlag.Code, errFlag)
	}
}

func TestSpawnModelCatalogFormatAndCustomPickerHardening(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo := initTestGoRepo(t)

	t.Run("corrupt and symlinked catalog fail closed across explicit, inherit, eval, and custom picker", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		catPath := models.CatalogPath(home)
		writeFile(t, catPath, "{corrupt")

		polExplicit := conversations.EffectiveContinuationPolicy{ModelPolicy: "explicit", DefaultModel: "gemini-4-neon-high", DefaultRole: "planner"}
		if m, _, err := spawnResolveModel(ctx, home, repo, "conv-1", polExplicit, SpawnOptions{Model: "gemini-4-neon-high"}); !errors.Is(err, ErrSpawnModelMissing) || !strings.Contains(err.Error(), "load model catalog") || m != "" {
			t.Fatalf("corrupt catalog --model = (%q, %v), want ErrSpawnModelMissing+load model catalog", m, err)
		}
		if m, _, err := spawnResolveModel(ctx, home, repo, "conv-1", polExplicit, SpawnOptions{}); !errors.Is(err, ErrSpawnModelMissing) || !strings.Contains(err.Error(), "load model catalog") || m != "" {
			t.Fatalf("corrupt catalog default_model = (%q, %v), want ErrSpawnModelMissing+load model catalog", m, err)
		}
		polInherit := conversations.EffectiveContinuationPolicy{ModelPolicy: "inherit", DefaultRole: "planner"}
		if m, _, err := spawnResolveModel(ctx, home, repo, "conv-1", polInherit, SpawnOptions{
			SessionLastModel: func(string, string) string { return "gemini-4-neon-high" },
		}); !errors.Is(err, ErrSpawnModelMissing) || !strings.Contains(err.Error(), "load model catalog") || m != "" {
			t.Fatalf("corrupt catalog inherit = (%q, %v), want ErrSpawnModelMissing+load model catalog", m, err)
		}
		polPick := conversations.EffectiveContinuationPolicy{ModelPolicy: "pick", DefaultRole: "planner"}
		if m, _, err := spawnResolveModel(ctx, home, repo, "conv-1", polPick, SpawnOptions{
			ModelPicker: func(context.Context, string, string, string) (string, string, error) {
				return "gemini-4-neon-high", "custom", nil
			},
		}); !errors.Is(err, ErrSpawnModelMissing) || !strings.Contains(err.Error(), "load model catalog") || m != "" {
			t.Fatalf("corrupt catalog custom picker = (%q, %v), want ErrSpawnModelMissing+load model catalog", m, err)
		}
		if id, dec := spawnEvalHeadlessModel(home, models.DefaultPolicy(), "gemini-4-neon-high"); dec.Allowed || dec.Rule != "catalog_error" || id != "" {
			t.Fatalf("spawnEvalHeadlessModel corrupt catalog = (%q, %+v), want disallowed catalog_error", id, dec)
		}

		symHome := t.TempDir()
		realCat := filepath.Join(t.TempDir(), "real-models.json")
		writeFile(t, realCat, `{"entries":[]}`)
		symCat := models.CatalogPath(symHome)
		if err := os.MkdirAll(filepath.Dir(symCat), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(realCat, symCat); err == nil {
			if m, _, err := spawnResolveModel(ctx, symHome, repo, "conv-1", polExplicit, SpawnOptions{Model: "gemini-4-neon-high"}); !errors.Is(err, ErrSpawnModelMissing) || !strings.Contains(err.Error(), "load model catalog") || m != "" {
				t.Fatalf("symlink catalog --model = (%q, %v), want ErrSpawnModelMissing+load model catalog", m, err)
			}
		}
	})

	t.Run("missing catalog enforces ModelIDRe after DisplayName resolution", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		pol := models.DefaultPolicy()
		pol.DisabledModels = []string{"gemini-3*"}
		if err := models.SavePolicy(home, pol); err != nil {
			t.Fatalf("SavePolicy: %v", err)
		}
		polInherit := conversations.EffectiveContinuationPolicy{ModelPolicy: "inherit", DefaultRole: "planner"}
		for _, bad := range []string{
			"Gemini 3.8 Flash (Medium)",
			"--flag-inject",
			"-x",
			"bad model",
			strings.Repeat("a", 65),
		} {
			if m, _, err := spawnResolveModel(ctx, home, repo, "conv-1", polInherit, SpawnOptions{Model: bad}); !errors.Is(err, ErrSpawnModelMissing) || !errors.Is(err, models.ErrPolicyBlocked) || m != "" {
				t.Errorf("missing catalog --model %q = (%q, %v), want ErrSpawnModelMissing+ErrPolicyBlocked", bad, m, err)
			}
			expPol := conversations.EffectiveContinuationPolicy{ModelPolicy: "explicit", DefaultModel: bad, DefaultRole: "planner"}
			if m, _, err := spawnResolveModel(ctx, home, repo, "conv-1", expPol, SpawnOptions{}); !errors.Is(err, ErrSpawnModelMissing) || !errors.Is(err, models.ErrPolicyBlocked) || m != "" {
				t.Errorf("missing catalog default_model %q = (%q, %v), want ErrSpawnModelMissing+ErrPolicyBlocked", bad, m, err)
			}
		}
		// Inheriting an unresolved DisplayName without a catalog must not succeed.
		if m, _, err := spawnResolveModel(ctx, home, repo, "conv-1", polInherit, SpawnOptions{
			SessionLastModel: func(string, string) string { return "Gemini 3.8 Flash (Medium)" },
		}); !errors.Is(err, ErrSpawnModelMissing) || m != "" {
			t.Fatalf("inherit unresolved DisplayName without catalog = (%q, %v), want ErrSpawnModelMissing", m, err)
		}
		// Must-pass: concrete allowed model succeeds when catalog is missing.
		if m, src, err := spawnResolveModel(ctx, home, repo, "conv-1", polInherit, SpawnOptions{
			SessionLastModel: func(string, string) string { return "gemini-4-neon-high" },
		}); err != nil || m != "gemini-4-neon-high" || src != "inherit" {
			t.Fatalf("inherit concrete allowed without catalog = (%q, %q, %v), want gemini-4-neon-high/inherit", m, src, err)
		}
	})

	t.Run("custom ModelPicker validated via spawnRequireAllowedModel and resolves DisplayName", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		now := time.Now().UTC()
		cat := models.Catalog{
			UpdatedAt:      now.Format(time.RFC3339),
			QuotaUpdatedAt: now.Format(time.RFC3339),
			Pools:          []models.Pool{{Name: "Gemini Models", Five: 90, Week: 80}},
			Entries: []models.CatalogEntry{
				{ID: "gemini-4-neon-high", DisplayName: "Gemini 4 Neon (High)", Family: "gemini", Tier: "pro", Effort: "high", Status: "active"},
				{ID: "gemini-3.8-flash-medium", DisplayName: "Gemini 3.8 Flash (Medium)", Family: "gemini", Tier: "flash", Effort: "medium", Status: "active"},
				{ID: "claude-opus-5-5-high", DisplayName: "Claude Opus 5.5 (High)", Family: "anthropic", Tier: "pro", Effort: "high", Status: "active"},
			},
		}
		if err := models.SaveCatalog(home, cat); err != nil {
			t.Fatalf("SaveCatalog: %v", err)
		}
		strictPol := models.DefaultPolicy()
		strictPol.DisabledFamilies = []string{"anthropic"}
		strictPol.DisabledModels = []string{"gemini-3*"}
		strictPol.AllowedModels = []string{"gemini-4-*"}
		if err := models.SavePolicy(home, strictPol); err != nil {
			t.Fatalf("SavePolicy: %v", err)
		}

		polPick := conversations.EffectiveContinuationPolicy{ModelPolicy: "pick", DefaultRole: "planner"}
		// Must-fail: aliases, interactive-only, blocked family/model, invalid format, and bidi runes.
		for _, bad := range []string{
			"pro", "flash", "auto", "inherit",
			"gemini-pro-orchestrator-neon",
			"claude-opus-5-5-high", "Claude Opus 5.5 (High)",
			"gemini-3.8-flash-medium", "Gemini 3.8 Flash (Medium)",
			"other-model-1",
			"--bad", "bad model",
			"gemini-4-neon-high\u202e",
		} {
			m, _, err := spawnResolveModel(ctx, home, repo, "conv-1", polPick, SpawnOptions{
				ModelPicker: func(context.Context, string, string, string) (string, string, error) {
					return bad, "custom:picker", nil
				},
			})
			if !errors.Is(err, ErrSpawnModelMissing) || !errors.Is(err, models.ErrPolicyBlocked) || m != "" {
				t.Errorf("custom ModelPicker(%q) = (%q, %v), want ErrSpawnModelMissing+ErrPolicyBlocked", bad, m, err)
			}
		}

		// Must-pass: DisplayName resolved to concrete allowed ID, preserving custom or default source.
		m, src, err := spawnResolveModel(ctx, home, repo, "conv-1", polPick, SpawnOptions{
			ModelPicker: func(context.Context, string, string, string) (string, string, error) {
				return "Gemini 4 Neon (High)", "custom:picker", nil
			},
		})
		if err != nil || m != "gemini-4-neon-high" || src != "custom:picker" {
			t.Fatalf("custom ModelPicker(DisplayName) = (%q, %q, %v), want (gemini-4-neon-high, custom:picker, nil)", m, src, err)
		}
		m, src, err = spawnResolveModel(ctx, home, repo, "conv-1", polPick, SpawnOptions{
			ModelPicker: func(context.Context, string, string, string) (string, string, error) {
				return "gemini-4-neon-high", "", nil
			},
		})
		if err != nil || m != "gemini-4-neon-high" || src != "pick:planner" {
			t.Fatalf("custom ModelPicker(empty src) = (%q, %q, %v), want (gemini-4-neon-high, pick:planner, nil)", m, src, err)
		}

		// End-to-end Spawn dry-run maps blocked custom ModelPicker output to exit 4 / model_unavailable.
		spawnTestEnableProject(t, home, repo, func(c *conversations.ContinuationConfig) {
			c.ModelPolicy = "pick"
		})
		res, err := Spawn(ctx, SpawnOptions{
			Dir: repo, Home: home, StdinPrompt: "Continue Phase 2", DryRun: true,
			Getenv: spawnTestEnv(nil),
			ModelPicker: func(context.Context, string, string, string) (string, string, error) {
				return "claude-opus-5-5-high", "custom:picker", nil
			},
		})
		if err == nil || res.ExitCode != SpawnExitGuard || res.Code != SpawnCodeModelUnavailable {
			t.Fatalf("Spawn blocked custom picker = (exit=%d, code=%s, err=%v), want 4/model_unavailable", res.ExitCode, res.Code, err)
		}
	})
}

func TestSpawnVerifySubtestsParallelSeam(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("spawnResolveRoots honors opts.Home before os.UserHomeDir", func(t *testing.T) {
		t.Parallel()
		repo := initTestGoRepo(t)
		customHome := t.TempDir()
		home, mainRoot, topRoot, err := spawnResolveRoots(SpawnOptions{
			Dir:  repo,
			Home: "  " + customHome + "  ",
		})
		if err != nil {
			t.Fatalf("spawnResolveRoots failed: %v", err)
		}
		if home != customHome {
			t.Fatalf("spawnResolveRoots home = %q, want %q", home, customHome)
		}
		if userHome, uerr := os.UserHomeDir(); uerr == nil && home == userHome {
			t.Fatalf("spawnResolveRoots fell back to os.UserHomeDir() %q instead of opts.Home %q", userHome, customHome)
		}
		if mainRoot == "" || topRoot == "" {
			t.Fatalf("spawnResolveRoots roots empty: main=%q top=%q", mainRoot, topRoot)
		}
	})

	spawnCases := []struct {
		name     string
		enable   bool
		parentID string
		childID  string
		wantOK   bool
		wantExit int
		wantCode string
	}{
		{
			name:     "must-pass isolated spawn A",
			enable:   true,
			parentID: "conv-seam-parent-a",
			childID:  "conv-seam-child-a",
			wantOK:   true,
			wantExit: SpawnExitOK,
			wantCode: SpawnCodeOK,
		},
		{
			name:     "must-pass isolated spawn B",
			enable:   true,
			parentID: "conv-seam-parent-b",
			childID:  "conv-seam-child-b",
			wantOK:   true,
			wantExit: SpawnExitOK,
			wantCode: SpawnCodeOK,
		},
		{
			name:     "must-fail isolated disabled home",
			enable:   false,
			parentID: "conv-seam-parent-disabled",
			childID:  "conv-seam-child-unused",
			wantOK:   false,
			wantExit: SpawnExitFallback,
			wantCode: SpawnCodeDisabled,
		},
	}
	for _, tc := range spawnCases {
		t.Run("spawn/"+tc.name, func(t *testing.T) {
			t.Parallel()
			repo := initTestGoRepo(t)
			home := t.TempDir()
			spawnTestSeedCatalog(t, home)
			if tc.enable {
				spawnTestEnableProject(t, home, repo, nil)
			}
			ls := newSpawnMockLS(t, tc.childID)

			res, err := Spawn(ctx, SpawnOptions{
				Dir:         repo,
				Home:        home,
				StdinPrompt: "Continue Phase 2",
				Getenv: spawnTestEnv(map[string]string{
					"ANTIGRAVITY_LS_ADDRESS":      ls.addr,
					"ANTIGRAVITY_CONVERSATION_ID": tc.parentID,
				}),
			})
			if tc.wantOK {
				if err != nil || !res.OK || res.ExitCode != tc.wantExit || res.Code != tc.wantCode || res.ConversationID != tc.childID {
					t.Fatalf("Spawn(%s) = (res=%+v, err=%v), want ok child=%q", tc.name, res, err, tc.childID)
				}
				chains, found, cerr := conversations.LoadContinuationChains(home)
				if cerr != nil || !found || len(chains.Nodes) != 1 || chains.Nodes[0].ConversationID != tc.childID {
					t.Fatalf("isolated chains mismatch: found=%t err=%v chains=%+v", found, cerr, chains)
				}
				return
			}
			if err == nil || res.OK || res.ExitCode != tc.wantExit || res.Code != tc.wantCode {
				t.Fatalf("Spawn(%s) = (res=%+v, err=%v), want exit=%d code=%s", tc.name, res, err, tc.wantExit, tc.wantCode)
			}
			if ls.createCalls.Load() != 0 {
				t.Fatalf("disabled Spawn(%s) unexpectedly called CreateConversation", tc.name)
			}
		})
	}

	verifyCases := []struct {
		name      string
		mutateMid bool
		wantErr   error
	}{
		{name: "must-pass isolated verify", mutateMid: false},
		{name: "must-fail isolated mid-verify mutation without Setenv", mutateMid: true, wantErr: ErrRefused},
	}
	for _, tc := range verifyCases {
		t.Run("verify/"+tc.name, func(t *testing.T) {
			t.Parallel()
			repo := initTestGoRepo(t)
			home := t.TempDir()
			stampFile := filepath.Join(repo, filepath.FromSlash(StampRelPath))
			if tc.mutateMid {
				writeFile(t, filepath.Join(repo, "seam_mutate_test.go"), `package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSeamMutate(t *testing.T) {
	if err := os.WriteFile(filepath.Join(".", "seam_touched.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}
`)
			}

			rep, err := Verify(ctx, VerifyOptions{Dir: repo, Home: home, Now: fixedNow})
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("Verify(%s) err = %v, want %v", tc.name, err, tc.wantErr)
				}
				if _, statErr := os.Lstat(stampFile); !errors.Is(statErr, os.ErrNotExist) {
					t.Fatalf("Verify(%s) left stamp behind: %v", tc.name, statErr)
				}
				return
			}
			if err != nil || !rep.OK || rep.StampPath != stampFile {
				t.Fatalf("Verify(%s) = (rep=%+v, err=%v), want OK", tc.name, rep, err)
			}
			lockPath := filepath.Join(repo, filepath.FromSlash(".agents/scratch/verify.lock"))
			if _, statErr := os.Lstat(lockPath); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("Verify(%s) left verify.lock behind: %v", tc.name, statErr)
			}
		})
	}
}
