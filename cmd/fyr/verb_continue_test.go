package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/brain"
	"github.com/kesokaj/fyr/internal/conversations"
	"github.com/kesokaj/fyr/internal/gate"
	"github.com/kesokaj/fyr/internal/harness"
	"github.com/kesokaj/fyr/internal/models"
)

const (
	contTestEnvLSAddr    = "ANTIGRAVITY_LS_ADDRESS"
	contTestEnvCSRFName  = "ANTIGRAVITY_CSRF_" + "TOKEN"
	contTestEnvProjectID = "ANTIGRAVITY_PROJECT_ID"
	contTestEnvConvID    = "ANTIGRAVITY_CONVERSATION_ID"
	contTestEnvEnvID     = "ANTIGRAVITY_ENVIRONMENT_ID"
	contTestCSRFHeader   = "x-antigravity-csrf-" + "token"
)

type mockContinueLS struct {
	mu           sync.Mutex
	expectedCSRF string
	createStatus int
	createBody   string
	archiveErr   bool
	createdID    string
	createReqs   []map[string]any
	archivedIDs  []string
}

func newMockContinueLS(t *testing.T, csrfMarker string) (*mockContinueLS, *httptest.Server) {
	t.Helper()
	m := &mockContinueLS{
		expectedCSRF: csrfMarker,
		createStatus: http.StatusOK,
		createdID:    "conv-child-99887766",
	}
	srv := httptest.NewServer(http.HandlerFunc(m.handle))
	t.Cleanup(srv.Close)
	return m, srv
}

func (m *mockContinueLS) handle(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get(contTestCSRFHeader) != m.expectedCSRF {
		http.Error(w, `{"code":"unauthenticated","message":"bad header"}`, http.StatusUnauthorized)
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	method := strings.TrimPrefix(r.URL.Path, "/product.v1.ConversationService/")
	switch method {
	case "CreateConversation":
		var wire map[string]any
		if err := json.NewDecoder(r.Body).Decode(&wire); err != nil {
			http.Error(w, `{"code":"invalid_argument","message":"bad json"}`, http.StatusBadRequest)
			return
		}
		m.createReqs = append(m.createReqs, wire)
		if m.createStatus != http.StatusOK {
			w.WriteHeader(m.createStatus)
			_, _ = w.Write([]byte(m.createBody))
			return
		}
		_ = json.NewEncoder(w).Encode(conversations.CreateResponse{
			Conversation: conversations.Conversation{ID: m.createdID},
		})
	case "UpdateConversation":
		if m.archiveErr {
			http.Error(w, `{"code":"internal","message":"archive failed"}`, http.StatusInternalServerError)
			return
		}
		var raw map[string]any
		_ = json.NewDecoder(r.Body).Decode(&raw)
		if id, ok := raw["conversationId"].(string); ok {
			m.archivedIDs = append(m.archivedIDs, id)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"id": raw["conversationId"]})
	default:
		http.Error(w, `{"code":"unimplemented","message":"unknown"}`, http.StatusNotFound)
	}
}

func seedContinueCatalog(t *testing.T, home string) {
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
		},
		Pools: []models.Pool{
			{Name: "Gemini Models", Five: 90, Week: 80},
		},
	}
	if err := models.SaveCatalog(home, cat); err != nil {
		t.Fatalf("SaveCatalog: %v", err)
	}
}

func seedContinueHandoff(t *testing.T, home, repo, title, kickoff string) string {
	t.Helper()
	body := "## Summary\nPhase 1 done.\n\n## Kickoff\n\n```text\n" + kickoff + "\n```\n"
	id, err := brain.Add(
		brain.Options{Home: home, Dir: repo},
		brain.AddInput{Kind: "handoff", Title: title, Body: strings.NewReader(body)},
	)
	if err != nil {
		t.Fatalf("brain.Add handoff: %v", err)
	}
	return id
}

func runContinueCmd(t *testing.T, args ...string) (string, string, int) {
	t.Helper()
	return runCLIWithErr(args...)
}

func withContinueEnv(t *testing.T, home string, kv map[string]string) {
	t.Helper()
	restore := withCLITestOverride(home, func(ov *cliTestOverride) {
		env := make(map[string]string, len(ov.env)+len(kv))
		for k, v := range ov.env {
			env[k] = v
		}
		for k, v := range kv {
			env[k] = v
		}
		ov.env = env
	})
	t.Cleanup(restore)
}

func setContinueStdin(t *testing.T, home string, r io.Reader) {
	t.Helper()
	restore := withCLITestOverride(home, func(ov *cliTestOverride) {
		ov.stdin = r
	})
	t.Cleanup(restore)
}

func clearContinueWorkerEnvForHome(t *testing.T, home string) {
	t.Helper()
	withContinueEnv(t, home, map[string]string{
		harness.ChildEnv: "",
		"FYR_EVAL_MODEL": "",
	})
}

func setContinueLSEnvForHome(t *testing.T, home, addr, csrfMarker, projectID, convID string) {
	t.Helper()
	withContinueEnv(t, home, map[string]string{
		contTestEnvLSAddr:    addr,
		contTestEnvCSRFName:  csrfMarker,
		contTestEnvProjectID: projectID,
		contTestEnvConvID:    convID,
		contTestEnvEnvID:     "",
	})
}

func TestContinueOnOffStatusLifecycleAndFlags(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	repo := checkRepoDir(t, map[string]string{"README.md": "# demo\n"})

	// Initial status is off (default).
	out, _, code := runContinueCmd(t, "continue", "status", "--dir", repo, "--home", home)
	if code != 0 || !strings.Contains(out, "continue: off (source=default)") {
		t.Fatalf("initial status: exit=%d out=%s", code, out)
	}

	// Global-only model flags must fail on project-scoped `on` with exit 2 (D8).
	for _, flagArgs := range [][]string{
		{"continue", "on", "--model-policy", "pick", "--dir", repo, "--home", home},
		{"continue", "on", "--model", "gemini-4-neon-high", "--dir", repo, "--home", home},
		{"continue", "on", "--role", "builder", "--dir", repo, "--home", home},
		{"continue", "on", "--global", "--project", "--dir", repo, "--home", home},
		{"continue", "on", "--pre-compact", "--no-pre-compact", "--dir", repo, "--home", home},
		{"continue", "on", "--phase-boundary", "--no-phase-boundary", "--dir", repo, "--home", home},
		{"continue", "on", "--archive-parent", "--no-archive-parent", "--dir", repo, "--home", home},
		{"continue", "on", "--max-hops", "0", "--dir", repo, "--home", home},
		{"continue", "on", "--max-hops", "21", "--dir", repo, "--home", home},
		{"continue", "off", "--global", "--project", "--dir", repo, "--home", home},
		{"continue", "status", "--global", "--dir", repo, "--home", home},
		{"continue", "bogus", "--dir", repo, "--home", home},
		{"continue", "--dir", repo, "--home", home},
	} {
		out, _, code = runContinueCmd(t, flagArgs...)
		if code != 2 {
			t.Errorf("%v: exit=%d, want 2\nout=%s", flagArgs, code, out)
		}
	}

	// Global-only model flag error with --json must emit valid JSON with exit 2.
	out, _, code = runContinueCmd(t, "continue", "on", "--model", "gemini-4-neon-high", "--json", "--dir", repo, "--home", home)
	if code != 2 {
		t.Fatalf("on --model --json: exit=%d want 2\nout=%s", code, out)
	}
	var errEnv map[string]any
	if err := json.Unmarshal([]byte(out), &errEnv); err != nil || errEnv["ok"] != false || errEnv["code"] != gate.SpawnCodeUsage {
		t.Fatalf("on --model --json payload=%s err=%v", out, err)
	}

	// Project-scoped `on --dry-run` writes nothing.
	out, _, code = runContinueCmd(t, "continue", "on", "--max-hops", "4", "--no-pre-compact", "--dry-run", "--dir", repo, "--home", home)
	if code != 0 || !strings.Contains(out, "[dry-run]") {
		t.Fatalf("on --dry-run: exit=%d out=%s", code, out)
	}
	if _, err := os.Stat(conversations.ContinuationConfigPath(home)); !os.IsNotExist(err) {
		t.Fatalf("dry-run created continuation.json: err=%v", err)
	}

	// Project-scoped `on` (default scope) writes continuation.json.
	out, _, code = runContinueCmd(t, "continue", "on", "--max-hops", "4", "--no-pre-compact", "--archive-parent", "--json", "--dir", repo, "--home", home)
	if code != 0 {
		t.Fatalf("on project --json: exit=%d out=%s", code, out)
	}
	var onEnv map[string]any
	if err := json.Unmarshal([]byte(out), &onEnv); err != nil || onEnv["ok"] != true {
		t.Fatalf("on project --json decode: err=%v out=%s", err, out)
	}

	// Status reflects project override.
	out, _, code = runContinueCmd(t, "continue", "status", "--json", "--dir", repo, "--home", home)
	if code != 0 {
		t.Fatalf("status --json: exit=%d out=%s", code, out)
	}
	var rep conversations.ContinuationStatusReport
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatalf("decode status json: %v\n%s", err, out)
	}
	if !rep.Effective.Enabled || rep.Effective.Source != "project" || rep.Effective.MaxHops != 4 || rep.Effective.OnPreCompact || !rep.Effective.ArchiveParent {
		t.Fatalf("unexpected effective policy: %+v", rep.Effective)
	}

	// Default `off` activates global kill switch.
	out, _, code = runContinueCmd(t, "continue", "off", "--dir", repo, "--home", home)
	if code != 0 || !strings.Contains(out, "global kill switch") {
		t.Fatalf("off default: exit=%d out=%s", code, out)
	}
	out, _, code = runContinueCmd(t, "continue", "status", "--dir", repo, "--home", home)
	if code != 0 || !strings.Contains(out, "source=kill_switch") {
		t.Fatalf("status after kill switch: exit=%d out=%s", code, out)
	}

	// `on --global` accepts model flags and clears kill switch.
	out, _, code = runContinueCmd(t, "continue", "on", "--global", "--model-policy", "explicit", "--model", "gemini-4-neon-high", "--role", "planner", "--dir", repo, "--home", home)
	if code != 0 || !strings.Contains(out, "continuation on (global)") {
		t.Fatalf("on --global: exit=%d out=%s", code, out)
	}
	out, _, code = runContinueCmd(t, "continue", "status", "--json", "--dir", repo, "--home", home)
	if code != 0 || json.Unmarshal([]byte(out), &rep) != nil {
		t.Fatalf("status after global on: exit=%d out=%s", code, out)
	}
	if !rep.Effective.Enabled || rep.Config.KillSwitch || rep.Effective.ModelPolicy != "explicit" || rep.Effective.DefaultModel != "gemini-4-neon-high" {
		t.Fatalf("unexpected global config: cfg=%+v eff=%+v", rep.Config, rep.Effective)
	}

	// `off --project` disables only this repo without setting global kill switch.
	out, _, code = runContinueCmd(t, "continue", "off", "--project", "--dir", repo, "--home", home)
	if code != 0 || !strings.Contains(out, "project ") {
		t.Fatalf("off --project: exit=%d out=%s", code, out)
	}
	out, _, code = runContinueCmd(t, "continue", "status", "--json", "--dir", repo, "--home", home)
	if code != 0 || json.Unmarshal([]byte(out), &rep) != nil {
		t.Fatalf("status after off --project: exit=%d out=%s", code, out)
	}
	if rep.Effective.Enabled || rep.Effective.Source != "project" || rep.Config.KillSwitch {
		t.Fatalf("expected project off without kill switch: cfg=%+v eff=%+v", rep.Config, rep.Effective)
	}
}

func TestContinueSpawnExitCodesAndMockLS(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	clearContinueWorkerEnvForHome(t, home)
	repo := checkRepoDir(t, map[string]string{"README.md": "# demo\n"})
	seedContinueCatalog(t, home)

	csrfMarker := "csrf-cli-val-123"
	mock, srv := newMockContinueLS(t, csrfMarker)
	lsAddr := strings.TrimPrefix(srv.URL, "http://")

	// Empty stdin helper so bare spawn doesn't read test runner stdin.
	setContinueStdin(t, home, strings.NewReader(""))

	// Exit 2: bare spawn with no input (text & JSON).
	out, _, code := runContinueCmd(t, "continue", "spawn", "--dir", repo, "--home", home)
	if code != 2 || !strings.Contains(out, "spawn requires one input") {
		t.Fatalf("bare spawn text: exit=%d want 2\nout=%s", code, out)
	}
	setContinueStdin(t, home, strings.NewReader(""))
	out, _, code = runContinueCmd(t, "continue", "spawn", "--json", "--dir", repo, "--home", home)
	var res gate.SpawnResult
	if code != 2 || json.Unmarshal([]byte(out), &res) != nil || res.Code != gate.SpawnCodeUsage || res.ExitCode != 2 {
		t.Fatalf("bare spawn json: exit=%d res=%+v\nout=%s", code, res, out)
	}

	handoffID := seedContinueHandoff(t, home, repo, "Phase 2 Kickoff", "Continue Phase 2 of PLAN-2026-12-14-1525-demo.")

	// Exit 3 (disabled): toggle is off.
	setContinueLSEnvForHome(t, home, lsAddr, csrfMarker, "proj-cli-1", "conv-parent-0001")
	out, _, code = runContinueCmd(t, "continue", "spawn", "--handoff", handoffID, "--json", "--dir", repo, "--home", home)
	if code != 3 || json.Unmarshal([]byte(out), &res) != nil || res.Code != gate.SpawnCodeDisabled || !res.FallbackManual {
		t.Fatalf("disabled spawn: exit=%d res=%+v\nout=%s", code, res, out)
	}

	// Enable continuation for this repo.
	if out, _, c := runContinueCmd(t, "continue", "on", "--dir", repo, "--home", home); c != 0 {
		t.Fatalf("enable continue: exit=%d out=%s", c, out)
	}

	// Exit 3 (missing_env): unset LS address.
	withContinueEnv(t, home, map[string]string{contTestEnvLSAddr: ""})
	out, _, code = runContinueCmd(t, "continue", "spawn", "--handoff", handoffID, "--json", "--dir", repo, "--home", home)
	if code != 3 || json.Unmarshal([]byte(out), &res) != nil || res.Code != gate.SpawnCodeMissingEnv || !res.FallbackManual {
		t.Fatalf("missing_env spawn: exit=%d res=%+v\nout=%s", code, res, out)
	}

	// Exit 2 (usage): non-loopback LS address.
	setContinueLSEnvForHome(t, home, "192.0.2.10:8080", csrfMarker, "proj-cli-1", "conv-parent-0001")
	out, _, code = runContinueCmd(t, "continue", "spawn", "--handoff", handoffID, "--json", "--dir", repo, "--home", home)
	if code != 2 || json.Unmarshal([]byte(out), &res) != nil || res.Code != gate.SpawnCodeUsage {
		t.Fatalf("non-loopback spawn: exit=%d res=%+v\nout=%s", code, res, out)
	}

	// Exit 4 (missing_handoff): unknown record ID.
	setContinueLSEnvForHome(t, home, lsAddr, csrfMarker, "proj-cli-1", "conv-parent-0001")
	out, _, code = runContinueCmd(t, "continue", "spawn", "--handoff", "HANDOFF-does-not-exist", "--json", "--dir", repo, "--home", home)
	if code != 4 || json.Unmarshal([]byte(out), &res) != nil || res.Code != gate.SpawnCodeMissingHandoff {
		t.Fatalf("missing_handoff spawn: exit=%d res=%+v\nout=%s", code, res, out)
	}

	// Exit 4 (dirty_tree): uncommitted file without --allow-dirty.
	dirtyFile := filepath.Join(repo, "untracked.txt")
	if err := os.WriteFile(dirtyFile, []byte("dirty\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, _, code = runContinueCmd(t, "continue", "spawn", "--handoff", handoffID, "--json", "--dir", repo, "--home", home)
	if code != 4 || json.Unmarshal([]byte(out), &res) != nil || res.Code != gate.SpawnCodeDirtyTree {
		t.Fatalf("dirty_tree spawn: exit=%d res=%+v\nout=%s", code, res, out)
	}
	_ = os.Remove(dirtyFile)

	// Exit 0 (--dry-run): zero HTTP calls, prints preview, creates ZERO continuation dir/lock on disk.
	setContinueLSEnvForHome(t, home, lsAddr, csrfMarker, "proj-cli-1", "conv-parent-0001")
	out, _, code = runContinueCmd(t, "continue", "spawn", "--handoff", handoffID, "--dry-run", "--json", "--dir", repo, "--home", home)
	if code != 0 || json.Unmarshal([]byte(out), &res) != nil || !res.OK || !res.DryRun || res.Hop != 1 {
		t.Fatalf("dry-run spawn: exit=%d res=%+v\nout=%s", code, res, out)
	}
	if len(mock.createReqs) != 0 {
		t.Fatalf("dry-run made %d HTTP calls, want 0", len(mock.createReqs))
	}
	if _, err := os.Lstat(conversations.ContinuationDir(home)); !os.IsNotExist(err) {
		t.Fatalf("dry-run created continuation dir %s: err=%v", conversations.ContinuationDir(home), err)
	}

	// Exit 3 (sandbox_blocked): mock returns HTTP 403.
	mock.mu.Lock()
	mock.createStatus = http.StatusForbidden
	mock.createBody = `{"code":"permission_denied","message":"not allowed for HTTP"}`
	mock.mu.Unlock()
	out, _, code = runContinueCmd(t, "continue", "spawn", "--handoff", handoffID, "--json", "--dir", repo, "--home", home)
	if code != 3 || json.Unmarshal([]byte(out), &res) != nil || res.Code != gate.SpawnCodeSandboxBlocked || !res.FallbackManual {
		t.Fatalf("sandbox_blocked spawn: exit=%d res=%+v\nout=%s", code, res, out)
	}

	// Exit 1 (api_error): mock returns HTTP 500.
	mock.mu.Lock()
	mock.createStatus = http.StatusInternalServerError
	mock.createBody = `{"code":"internal","message":"boom"}`
	mock.mu.Unlock()
	out, _, code = runContinueCmd(t, "continue", "spawn", "--handoff", handoffID, "--json", "--dir", repo, "--home", home)
	if code != 1 || json.Unmarshal([]byte(out), &res) != nil || res.Code != gate.SpawnCodeAPIError {
		t.Fatalf("api_error spawn: exit=%d res=%+v\nout=%s", code, res, out)
	}

	// Restore HTTP 200.
	mock.mu.Lock()
	mock.createStatus = http.StatusOK
	mock.createReqs = nil
	mock.mu.Unlock()

	// Exit 0 (live human output): clickable link, hop 1/6, model, repeatable --tag, --environment-id, --archive-parent.
	out, errOut, code := runContinueCmd(t, "continue", "spawn",
		"--handoff", handoffID,
		"--title", "Phase 2 Run",
		"--environment-id", "env-cli-1",
		"--tag", "auto", "--tag", "phase2",
		"--archive-parent",
		"--dir", repo, "--home", home,
	)
	if code != 0 || errOut != "" {
		t.Fatalf("live spawn human: exit=%d stderr=%q\nout=%s", code, errOut, out)
	}
	wantLink := "[Next conversation](conversation://conv-child-99887766)"
	for _, want := range []string{wantLink, "hop 1/6", "gemini-4-neon-high", "parent_archived=true"} {
		if !strings.Contains(out, want) {
			t.Errorf("live spawn human output missing %q:\n%s", want, out)
		}
	}
	mock.mu.Lock()
	gotReqs := append([]map[string]any(nil), mock.createReqs...)
	gotArch := append([]string(nil), mock.archivedIDs...)
	mock.mu.Unlock()
	if len(gotReqs) != 1 || gotReqs[0]["projectId"] != "proj-cli-1" || gotReqs[0]["environmentId"] != "env-cli-1" ||
		gotReqs[0]["title"] != "Phase 2 Run" || gotReqs[0]["model"] != "gemini-4-neon-high" {
		t.Fatalf("unexpected CreateConversation wire keys: %+v", gotReqs)
	}
	wireTags, ok := gotReqs[0]["tags"].([]any)
	if !ok || len(wireTags) != 2 || wireTags[0] != "auto" || wireTags[1] != "phase2" {
		t.Fatalf("unexpected CreateConversation wire tags: %#v", gotReqs[0]["tags"])
	}
	wirePrompt, ok := gotReqs[0]["prompt"].([]any)
	if !ok || len(wirePrompt) != 1 {
		t.Fatalf("unexpected CreateConversation wire prompt: %#v", gotReqs[0]["prompt"])
	}
	if p0, ok := wirePrompt[0].(map[string]any); !ok || !strings.Contains(p0["text"].(string), "Continue Phase 2") {
		t.Fatalf("unexpected CreateConversation wire prompt[0]: %#v", wirePrompt[0])
	}
	if len(gotArch) != 1 || gotArch[0] != "conv-parent-0001" {
		t.Fatalf("unexpected archived IDs: %v", gotArch)
	}

	// Exit 4 (already_spawned): same parent conversation cannot spawn a second child.
	out, _, code = runContinueCmd(t, "continue", "spawn", "--handoff", handoffID, "--json", "--dir", repo, "--home", home)
	if code != 4 || json.Unmarshal([]byte(out), &res) != nil || res.Code != gate.SpawnCodeAlreadySpawned {
		t.Fatalf("already_spawned: exit=%d res=%+v\nout=%s", code, res, out)
	}
}

func TestContinueSpawnPromptFileStdinRedactionAndGuards(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	clearContinueWorkerEnvForHome(t, home)
	repo := checkRepoDir(t, map[string]string{"README.md": "# demo\n"})
	seedContinueCatalog(t, home)
	if out, _, c := runContinueCmd(t, "continue", "on", "--dir", repo, "--home", home); c != 0 {
		t.Fatalf("enable continue: exit=%d out=%s", c, out)
	}

	csrfMarker := "csrf-cli-val-456"
	mock, srv := newMockContinueLS(t, csrfMarker)
	lsAddr := strings.TrimPrefix(srv.URL, "http://")

	// Piped stdin with redactable credential triggers redaction + stderr notice.
	probe := strings.Join([]string{"gh", "p_"}, "") + strings.Repeat("A", 36)
	setContinueStdin(t, home, strings.NewReader("Continue Phase 3 using "+probe+"\n"))

	setContinueLSEnvForHome(t, home, lsAddr, csrfMarker, "proj-cli-2", "conv-parent-stdin-1")
	out, errOut, code := runContinueCmd(t, "continue", "spawn", "--dir", repo, "--home", home)
	if code != 0 {
		t.Fatalf("stdin spawn: exit=%d stderr=%q\nout=%s", code, errOut, out)
	}
	if !strings.Contains(out, "[Next conversation](conversation://conv-child-99887766)") || !strings.Contains(out, "redacted=true") {
		t.Fatalf("stdin spawn output missing link or redacted note:\n%s", out)
	}
	if !strings.Contains(errOut, "redacted") {
		t.Errorf("expected redaction notice on stderr, got %q", errOut)
	}
	mock.mu.Lock()
	sentPrompt := ""
	if len(mock.createReqs) == 1 {
		if arr, ok := mock.createReqs[0]["prompt"].([]any); ok && len(arr) == 1 {
			if p0, ok := arr[0].(map[string]any); ok {
				sentPrompt, _ = p0["text"].(string)
			}
		}
	}
	mock.mu.Unlock()
	if strings.Contains(sentPrompt, probe) || !strings.Contains(sentPrompt, "handoff=none") {
		t.Fatalf("sent prompt leaked secret or missed handoff=none: %q", sentPrompt)
	}

	// Secret prompt-file path refused with exit 4 (secret_path).
	envFile := filepath.Join(t.TempDir(), ".env.local")
	if err := os.WriteFile(envFile, []byte("hello\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	setContinueLSEnvForHome(t, home, lsAddr, csrfMarker, "proj-cli-2", "conv-parent-pf-2")
	out, _, code = runContinueCmd(t, "continue", "spawn", "--prompt-file", envFile, "--json", "--dir", repo, "--home", home)
	var res gate.SpawnResult
	if code != 4 || json.Unmarshal([]byte(out), &res) != nil || res.Code != gate.SpawnCodeSecretPath {
		t.Fatalf("secret prompt-file: exit=%d res=%+v\nout=%s", code, res, out)
	}

	// Valid prompt-file succeeds.
	promptPath := filepath.Join(t.TempDir(), "prompt.txt")
	if err := os.WriteFile(promptPath, []byte("Continue Phase 4 of PLAN-2026-12-14-1525-demo.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	mock.mu.Lock()
	mock.createdID = "conv-child-pf-777"
	mock.mu.Unlock()
	out, _, code = runContinueCmd(t, "continue", "spawn", "--prompt-file", promptPath, "--json", "--dir", repo, "--home", home)
	if code != 0 || json.Unmarshal([]byte(out), &res) != nil || !res.OK || res.ConversationID != "conv-child-pf-777" {
		t.Fatalf("valid prompt-file: exit=%d res=%+v\nout=%s", code, res, out)
	}

	// Stdout-printed res.Message and res.Warning sanitize ANSI/control chars via search.Printable.
	var outBuf bytes.Buffer
	ctxPrint := &runtimeCtx{out: &outBuf, home: home}
	_ = cliContFinishSpawn(ctxPrint, &continueOpts{}, gate.SpawnResult{
		OK: false, ExitCode: gate.SpawnExitError, Code: gate.SpawnCodeAPIError, Message: "err \x1b[31mred\x1b[0m\x07",
	}, gate.ErrRefused)
	if strings.Contains(outBuf.String(), "\x1b") || strings.Contains(outBuf.String(), "\x07") {
		t.Fatalf("cliContFinishSpawn leaked control chars in Message: %q", outBuf.String())
	}
	outBuf.Reset()
	cliContPrintSpawnHuman(ctxPrint, gate.SpawnResult{
		OK: true, ConversationLink: "conversation://conv-1", Hop: 1, MaxHops: 6,
		Model: "gemini-4-neon-high", ModelSource: "flag", Warning: "warn \x1b[31mred\x1b[0m\x07",
	})
	if strings.Contains(outBuf.String(), "\x1b") || strings.Contains(outBuf.String(), "\x07") {
		t.Fatalf("cliContPrintSpawnHuman leaked control chars in Warning: %q", outBuf.String())
	}
}

func TestContinueRealHomeGuardStatusAndUninstallPreservation(t *testing.T) {
	// 1. realhome_guard refuses dev build without --home on all continue subcommands.
	guardHome(t, "")
	for _, args := range [][]string{
		{"continue", "on"},
		{"continue", "off"},
		{"continue", "status"},
		{"continue", "spawn", "--dry-run"},
	} {
		if out, err := guardFor(t, args...); !isGuardRefusal(err, out) {
			t.Errorf("%v without --home: err=%v out=%q; want BUG-507 refusal", args, err, out)
		}
	}

	// 2. fyr status (text & JSON) includes the continue line reflecting repo policy.
	harnessRepo, home := statusHome(t)
	clearContinueWorkerEnvForHome(t, home)
	proj := checkRepoDir(t, map[string]string{"README.md": "# demo\n"})

	out, _, code := runContinueCmd(t, "status", "--repo", harnessRepo, "--dir", proj, "--home", home)
	if code != 0 || !strings.Contains(out, "continue   off") {
		t.Fatalf("status before continue on: exit=%d\n%s", code, out)
	}
	if out, _, c := runContinueCmd(t, "continue", "on", "--dir", proj, "--home", home); c != 0 {
		t.Fatalf("continue on: exit=%d out=%s", c, out)
	}
	out, _, code = runContinueCmd(t, "status", "--repo", harnessRepo, "--dir", proj, "--home", home)
	if code != 0 || !strings.Contains(out, "continue   on (project, max_hops=6, model=inherit)") {
		t.Fatalf("status after continue on: exit=%d\n%s", code, out)
	}
	out, _, code = runContinueCmd(t, "status", "--json", "--repo", harnessRepo, "--dir", proj, "--home", home)
	var sum statusSummary
	if code != 0 || json.Unmarshal([]byte(out), &sum) != nil || !strings.Contains(sum.Continue, "on (project") {
		t.Fatalf("status --json after continue on: exit=%d sum=%+v\n%s", code, sum, out)
	}

	// 3. Seed chains + log via live spawn, then verify `fyr uninstall` preserves continuation.json & continuation/.
	seedContinueCatalog(t, home)
	csrfMarker := "csrf-cli-val-789"
	_, srv := newMockContinueLS(t, csrfMarker)
	setContinueLSEnvForHome(t, home, strings.TrimPrefix(srv.URL, "http://"), csrfMarker, "proj-uninst", "conv-parent-uninst")
	promptPath := filepath.Join(t.TempDir(), "next.txt")
	if err := os.WriteFile(promptPath, []byte("Continue Phase 2.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, _, c := runContinueCmd(t, "continue", "spawn", "--prompt-file", promptPath, "--dir", proj, "--home", home); c != 0 {
		t.Fatalf("spawn before uninstall: exit=%d out=%s", c, out)
	}
	if out, _, c := runContinueCmd(t, "uninstall", "--home", home); c != 0 {
		t.Fatalf("uninstall: exit=%d out=%s", c, out)
	}
	for _, keep := range []string{
		conversations.ContinuationConfigPath(home),
		conversations.ContinuationChainsPath(home),
		conversations.ContinuationLogPath(home),
	} {
		if _, err := os.Stat(keep); err != nil {
			t.Errorf("uninstall removed %s: %v", keep, err)
		}
	}
}

func assertContinueAPIErrorEnvelope(t *testing.T, label, out, errOut string, code int) {
	t.Helper()
	if code != gate.SpawnExitError {
		t.Fatalf("%s: exit=%d stderr=%q want %d\nout=%s", label, code, errOut, gate.SpawnExitError, out)
	}
	if errOut != "" {
		t.Errorf("%s: unexpected stderr %q", label, errOut)
	}
	var env map[string]any
	if err := json.Unmarshal([]byte(out), &env); err != nil {
		t.Fatalf("%s: invalid JSON (%v): %q", label, err, out)
	}
	if env["ok"] != false || env["exit_code"] != float64(gate.SpawnExitError) || env["code"] != gate.SpawnCodeAPIError {
		t.Fatalf("%s: unexpected envelope %v", label, env)
	}
	if msg, _ := env["message"].(string); strings.TrimSpace(msg) == "" {
		t.Fatalf("%s: empty message in envelope %v", label, env)
	}
}

func TestVerbContinueProjectDirJSONErrors(t *testing.T) {
	home := t.TempDir()
	clearContinueWorkerEnvForHome(t, home)
	missing := filepath.Join(t.TempDir(), "missing-dir")

	setContinueStdin(t, home, strings.NewReader(""))

	cases := []struct {
		name string
		args []string
	}{
		{"on", []string{"continue", "on", "--json", "-C", missing, "--home", home}},
		{"off_project", []string{"continue", "off", "--project", "--json", "-C", missing, "--home", home}},
		{"status", []string{"continue", "status", "--json", "-C", missing, "--home", home}},
		{"spawn", []string{"continue", "spawn", "--json", "-C", missing, "--home", home}},
	}
	for _, tc := range cases {
		t.Run("missing_"+tc.name, func(t *testing.T) {
			out, errOut, code := runContinueCmd(t, tc.args...)
			assertContinueAPIErrorEnvelope(t, tc.name, out, errOut, code)
		})
	}

	// Non-directory path (-C <file>) also fails with api_error JSON envelope.
	notDir := filepath.Join(t.TempDir(), "file.txt")
	if err := os.WriteFile(notDir, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, errOut, code := runContinueCmd(t, "continue", "status", "--json", "-C", notDir, "--home", home)
	assertContinueAPIErrorEnvelope(t, "file_status", out, errOut, code)

	// Non-JSON -C <missing> returns non-zero without printing a default status report.
	out, _, code = runContinueCmd(t, "continue", "status", "-C", missing, "--home", home)
	if code != gate.SpawnExitError || out != "" {
		t.Fatalf("status human -C missing: exit=%d out=%q, want exit 1 and empty stdout", code, out)
	}

	// Removed working directory with relative -C exercises c.projectDir() error directly.
	gone := t.TempDir()
	origWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(gone); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWD) })
	if err := os.Remove(gone); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"on", []string{"continue", "on", "--json", "-C", "sub", "--home", home}},
		{"off_project", []string{"continue", "off", "--project", "--json", "-C", "sub", "--home", home}},
		{"status", []string{"continue", "status", "--json", "-C", "sub", "--home", home}},
		{"spawn", []string{"continue", "spawn", "--json", "-C", "sub", "--home", home}},
	} {
		t.Run("removed_cwd_"+tc.name, func(t *testing.T) {
			out, errOut, code := runContinueCmd(t, tc.args...)
			assertContinueAPIErrorEnvelope(t, "removed_cwd_"+tc.name, out, errOut, code)
		})
	}
	_ = os.Chdir(origWD)

	// Must-pass: existing non-git directory remains valid for on, off --project, status; spawn still reports usage (not api_error).
	nonGit := t.TempDir()
	for _, args := range [][]string{
		{"continue", "on", "--json", "-C", nonGit, "--home", home},
		{"continue", "status", "--json", "-C", nonGit, "--home", home},
		{"continue", "off", "--project", "--json", "-C", nonGit, "--home", home},
	} {
		out, errOut, code := runContinueCmd(t, args...)
		if code != 0 || errOut != "" {
			t.Fatalf("%v failed: exit=%d stderr=%q\nout=%s", args, code, errOut, out)
		}
	}
	promptPath := filepath.Join(t.TempDir(), "prompt.txt")
	if err := os.WriteFile(promptPath, []byte("Continue phase.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, _, code = runContinueCmd(t, "continue", "spawn", "--prompt-file", promptPath, "--json", "-C", nonGit, "--home", home)
	var res gate.SpawnResult
	if code != gate.SpawnExitUsage || json.Unmarshal([]byte(out), &res) != nil || res.Code != gate.SpawnCodeUsage {
		t.Fatalf("spawn non-git dir: exit=%d res=%+v\nout=%s", code, res, out)
	}
}

func TestVerbContinueStatusMultilineAndSanitization(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	repo := checkRepoDir(t, map[string]string{"README.md": "# demo\n"})
	if out, _, code := runContinueCmd(t, "continue", "on", "--max-hops", "4", "--dir", repo, "--home", home); code != 0 {
		t.Fatalf("continue on: exit=%d out=%s", code, out)
	}

	// Human status output preserves line breaks across sections.
	out, errOut, code := runContinueCmd(t, "continue", "status", "--dir", repo, "--home", home)
	if code != 0 || errOut != "" {
		t.Fatalf("continue status: exit=%d stderr=%q\nout=%s", code, errOut, out)
	}
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if len(lines) < 4 {
		t.Fatalf("status human output collapsed lines (%d lines):\n%q", len(lines), out)
	}
	for i, prefix := range []string{"continue: on (source=project)", "  config:", "  policy:", "  model:"} {
		if !strings.HasPrefix(lines[i], prefix) {
			t.Errorf("status line %d = %q, want prefix %q\nfull:\n%s", i, lines[i], prefix, out)
		}
	}

	// cliContWriteAction preserves \n, strips \r, and replaces control/Zl chars via cliContPrintableLines.
	var buf bytes.Buffer
	ctxPrint := &runtimeCtx{out: &buf}
	dirtyMsg := "line1\r\nline2 \x1b[31mred\x1b[0m\x07\u2028end"
	if err := cliContWriteAction(ctxPrint, "on", &continueOpts{}, conversations.ContinuationConfig{}, dirtyMsg, nil); err != nil {
		t.Fatalf("cliContWriteAction: %v", err)
	}
	gotAction := buf.String()
	for _, bad := range []string{"\x1b", "\x07", "\r", "\u2028"} {
		if strings.Contains(gotAction, bad) {
			t.Fatalf("cliContWriteAction leaked %q in %q", bad, gotAction)
		}
	}
	wantAction := "line1\nline2 ?[31mred?[0m??end\n"
	if gotAction != wantAction {
		t.Fatalf("cliContWriteAction = %q, want %q", gotAction, wantAction)
	}

	// cliContPrintSpawnHuman strips control chars in ConversationLink, Model, ModelSource (live and dry-run), leaving Title %q-quoted.
	buf.Reset()
	cliContPrintSpawnHuman(ctxPrint, gate.SpawnResult{
		OK:               true,
		ConversationLink: "conversation://conv-\x1b[31m1\x1b[0m\x07",
		Hop:              1,
		MaxHops:          6,
		Model:            "mod\x1b[32mel\x07",
		ModelSource:      "src\x1b[33m\r\n",
		Warning:          "warn \x1b[31mred\x1b[0m\x07",
	})
	liveOut := buf.String()
	for _, bad := range []string{"\x1b", "\x07", "\r"} {
		if strings.Contains(liveOut, bad) {
			t.Fatalf("cliContPrintSpawnHuman(live) leaked %q in %q", bad, liveOut)
		}
	}
	for _, want := range []string{"conversation://conv-?[31m1?[0m?", "model=mod?[32mel? (src?[33m??)"} {
		if !strings.Contains(liveOut, want) {
			t.Errorf("cliContPrintSpawnHuman(live) missing %q in %q", want, liveOut)
		}
	}

	buf.Reset()
	cliContPrintSpawnHuman(ctxPrint, gate.SpawnResult{
		OK:          true,
		DryRun:      true,
		Hop:         2,
		MaxHops:     6,
		Model:       "dry\x1b[31mmodel\x07",
		ModelSource: "dry\x07src",
		Title:       "phase\n\x1b[31m2",
	})
	dryOut := buf.String()
	for _, bad := range []string{"\x1b", "\x07"} {
		if strings.Contains(dryOut, bad) {
			t.Fatalf("cliContPrintSpawnHuman(dry) leaked %q in %q", bad, dryOut)
		}
	}
	for _, want := range []string{"model=dry?[31mmodel? (dry?src)", `title="phase\n\x1b[31m2"`} {
		if !strings.Contains(dryOut, want) {
			t.Errorf("cliContPrintSpawnHuman(dry) missing %q in %q", want, dryOut)
		}
	}

	// Direct checks on cliContPrintableLines for empty input, CRLF, stray CR, and control runes.
	for _, tc := range []struct {
		in, want string
	}{
		{"", ""},
		{"a\r\nb\rc", "a\nbc"},
		{"ok\n  sub \x1b[1mbold\x07\nend", "ok\n  sub ?[1mbold?\nend"},
	} {
		if got := cliContPrintableLines(tc.in); got != tc.want {
			t.Errorf("cliContPrintableLines(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
