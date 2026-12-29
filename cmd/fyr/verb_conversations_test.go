package main

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/auto"
	"github.com/kesokaj/fyr/internal/conversations"
	"github.com/kesokaj/fyr/internal/harness"
	"github.com/kesokaj/fyr/internal/metrics"
	"github.com/kesokaj/fyr/internal/sqliteutil"
)

const convTestCSRFHeader = "x-antigravity-csrf-token"

type mockConvService struct {
	mu       sync.Mutex
	csrf     string
	convs    map[string]conversations.Conversation
	got      []string
	archived []string
	deleted  []string
}

func decodeMockConvID(w http.ResponseWriter, r *http.Request) (string, map[string]json.RawMessage, bool) {
	var raw map[string]json.RawMessage
	if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
		http.Error(w, `{"code":"invalid_argument","message":"invalid json"}`, http.StatusBadRequest)
		return "", nil, false
	}
	if _, hasID := raw["id"]; hasID {
		http.Error(w, `{"code":"invalid_argument","message":"unexpected id key; conversationId is required"}`, http.StatusBadRequest)
		return "", nil, false
	}
	var id string
	if val, ok := raw["conversationId"]; !ok || json.Unmarshal(val, &id) != nil || strings.TrimSpace(id) == "" {
		http.Error(w, `{"code":"invalid_argument","message":"conversation_id is required"}`, http.StatusBadRequest)
		return "", nil, false
	}
	return id, raw, true
}

func newMockConvService(t *testing.T, csrf string, list []conversations.Conversation) (*mockConvService, *httptest.Server) {
	t.Helper()
	m := &mockConvService{csrf: csrf, convs: map[string]conversations.Conversation{}}
	for _, c := range list {
		m.convs[c.ID] = c
	}
	srv := httptest.NewServer(http.HandlerFunc(m.handle))
	t.Cleanup(srv.Close)
	return m, srv
}

func (m *mockConvService) handle(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get(convTestCSRFHeader) != m.csrf {
		http.Error(w, `{"code":"unauthenticated","message":"bad csrf"}`, http.StatusUnauthorized)
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	method := strings.TrimPrefix(r.URL.Path, "/product.v1.ConversationService/")
	switch method {
	case "ListConversations":
		var req conversations.ListRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		var out []conversations.Conversation
		for _, c := range m.convs {
			if req.ParentConversationID != nil && c.Metadata.ParentConversationID != *req.ParentConversationID {
				continue
			}
			if !req.IncludeArchived && c.Annotations.Archived {
				continue
			}
			out = append(out, c)
		}
		_ = json.NewEncoder(w).Encode(conversations.ListResponse{Conversations: out})
	case "GetConversation":
		if id, _, ok := decodeMockConvID(w, r); ok {
			m.got = append(m.got, id)
			if c, exists := m.convs[id]; !exists {
				http.Error(w, `{"code":"not_found","message":"missing"}`, http.StatusNotFound)
			} else {
				_ = json.NewEncoder(w).Encode(c)
			}
		}
	case "UpdateConversation":
		id, raw, ok := decodeMockConvID(w, r)
		if !ok {
			return
		}
		var ann struct {
			Archived bool `json:"archived"`
		}
		if err := json.Unmarshal(raw["annotations"], &ann); err != nil {
			http.Error(w, `{"code":"invalid_argument","message":"invalid annotations"}`, http.StatusBadRequest)
			return
		}
		c, exists := m.convs[id]
		if !exists {
			http.Error(w, `{"code":"not_found","message":"missing"}`, http.StatusNotFound)
			return
		}
		c.Annotations.Archived = ann.Archived
		m.convs[id] = c
		m.archived = append(m.archived, id)
		_ = json.NewEncoder(w).Encode(c)
	case "DeleteConversation":
		if id, _, ok := decodeMockConvID(w, r); ok {
			delete(m.convs, id)
			m.deleted = append(m.deleted, id)
			_, _ = w.Write([]byte(`{}`))
		}
	default:
		http.Error(w, `{"code":"unimplemented","message":"unknown"}`, http.StatusNotFound)
	}
}

func convFixture(id, proj, parent string, updated time.Time, archived bool) conversations.Conversation {
	return conversations.Conversation{
		ID: id,
		Metadata: conversations.Metadata{
			ProjectID:            proj,
			ParentConversationID: parent,
			CreateTime:           updated.Add(-time.Hour).UTC().Format(time.RFC3339),
		},
		Annotations: conversations.Annotations{Archived: archived},
		State: conversations.ConvState{
			RunState:   "RUN_STATE_IDLE",
			UpdateTime: updated.UTC().Format(time.RFC3339),
		},
	}
}

func seedMetricsIngest(t *testing.T, home string, entries map[string]time.Time) {
	t.Helper()
	dbPath := metrics.Path(home)
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", sqliteutil.DSN(dbPath))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS ingest_state (source TEXT PRIMARY KEY, mtime INTEGER)`); err != nil {
		t.Fatal(err)
	}
	for id, ts := range entries {
		src := filepath.Join(home, ".gemini", "antigravity-cli", "conversations", id+".db")
		if _, err := db.Exec(`INSERT OR REPLACE INTO ingest_state(source, mtime) VALUES (?, ?)`, src, ts.UnixMilli()); err != nil {
			t.Fatal(err)
		}
	}
}

func seedLocalSummaryDB(t *testing.T, home string, rows []struct {
	id, proj, ws string
	ts           time.Time
	archived     int
}) {
	t.Helper()
	dir := filepath.Join(home, ".gemini", "antigravity-cli")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", sqliteutil.DSN(filepath.Join(dir, "conversation_summaries.db")))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.Exec(`CREATE TABLE conversation_summaries (
		conversation_id TEXT PRIMARY KEY,
		project_id TEXT,
		parent_conversation_id TEXT,
		workspace_uris TEXT,
		last_modified_time TEXT,
		archived INTEGER
	)`)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		uris := ""
		if r.ws != "" {
			uris = `["file://` + r.ws + `"]`
		}
		if _, err := db.Exec(
			`INSERT INTO conversation_summaries(conversation_id, project_id, parent_conversation_id, workspace_uris, last_modified_time, archived) VALUES (?, ?, '', ?, ?, ?)`,
			r.id, r.proj, uris, r.ts.UTC().Format("2006-01-02 15:04:05+00:00"), r.archived,
		); err != nil {
			t.Fatal(err)
		}
	}
}

func runConvCmd(t *testing.T, args ...string) (string, int) {
	t.Helper()
	var out bytes.Buffer
	err := run(args, &out)
	return out.String(), exitOf(err)
}

func setConvTestOverride(home string, ov convTestOverride) func() {
	key := convHomeKey(home)
	if ov.env != nil {
		ov.env = maps.Clone(ov.env)
	}
	convTestHomes.Store(key, ov)
	return func() { convTestHomes.Delete(key) }
}

func setConvHomeEnv(t *testing.T, home string, env map[string]string) {
	t.Helper()
	t.Cleanup(setConvTestOverride(home, convTestOverride{env: env}))
}

func TestConversationsFullLifecycle(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	now := time.Now().UTC()
	mock, srv := newMockConvService(t, "test-csrf-val", []conversations.Conversation{
		convFixture("keep-latest", "proj-a", "", now.Add(-1*time.Hour), false),
		convFixture("stale-arch", "proj-a", "", now.Add(-72*time.Hour), false),
		convFixture("stale-del", "proj-a", "", now.Add(-20*24*time.Hour), true),
		convFixture("stale-del-child", "proj-a", "stale-del", now.Add(-20*24*time.Hour), false),
	})
	seedMetricsIngest(t, home, map[string]time.Time{
		"stale-del": now.Add(-19 * 24 * time.Hour),
	})
	setConvHomeEnv(t, home, map[string]string{
		convEnvLSAddr: strings.TrimPrefix(srv.URL, "http://"),
		convEnvLSCSRF: "test-csrf-val",
		convEnvConvID: "keep-latest",
	})

	// 1. empty log wording before any prune
	out, code := runConvCmd(t, "conversations", "log", "--home", home)
	if code != 0 || strings.TrimSpace(out) != "no retention log yet" {
		t.Fatalf("empty log: exit=%d out=%q, want 'no retention log yet'", code, out)
	}

	// 1b. on
	out, code = runConvCmd(t, "conversations", "on", "--archive-after", "2d", "--delete-after", "14d", "--home", home)
	if code != 0 || !strings.Contains(out, "conversations retention on") {
		t.Fatalf("on: exit=%d out=%s", code, out)
	}

	// 2. status (text + JSON)
	out, code = runConvCmd(t, "conversations", "status", "--home", home)
	if code != 0 || !strings.Contains(out, "conversations: on") {
		t.Fatalf("status: exit=%d out=%s", code, out)
	}
	out, code = runConvCmd(t, "conversations", "status", "--json", "--home", home)
	if code != 0 {
		t.Fatalf("status --json: exit=%d out=%s", code, out)
	}
	var stRep conversations.StatusReport
	if err := json.Unmarshal([]byte(out), &stRep); err != nil || !stRep.Enabled {
		t.Fatalf("status --json decode: err=%v rep=%+v", err, stRep)
	}

	// 3. prune --dry-run: zero HTTP mutations and zero state.json writes.
	out, code = runConvCmd(t, "conversations", "prune", "--dry-run", "--home", home)
	if code != 0 || !strings.Contains(out, "[dry-run]") || !strings.Contains(out, "archived=1 deleted=1 children=1") {
		t.Fatalf("prune --dry-run: exit=%d out=%s", code, out)
	}
	if len(mock.archived) != 0 || len(mock.deleted) != 0 {
		t.Fatalf("dry-run mutated HTTP: archived=%v deleted=%v", mock.archived, mock.deleted)
	}
	if _, err := os.Stat(conversations.StatePath(home)); !os.IsNotExist(err) {
		t.Fatalf("dry-run created state.json: err=%v", err)
	}

	// 4. real prune (--json)
	out, code = runConvCmd(t, "conversations", "prune", "--json", "--home", home)
	if code != 0 {
		t.Fatalf("prune --json: exit=%d out=%s", code, out)
	}
	var pRes struct {
		OK      bool                       `json:"ok"`
		Summary conversations.PruneSummary `json:"summary"`
	}
	if err := json.Unmarshal([]byte(out), &pRes); err != nil || !pRes.OK || pRes.Summary.Archived != 1 || pRes.Summary.Deleted != 1 || pRes.Summary.ChildrenDeleted != 1 {
		t.Fatalf("prune --json payload: err=%v res=%+v", err, pRes)
	}
	if len(mock.got) == 0 || mock.got[0] != "keep-latest" || len(mock.archived) != 1 || mock.archived[0] != "stale-arch" || len(mock.deleted) != 2 {
		t.Fatalf("HTTP mutations mismatch: got=%v archived=%v deleted=%v", mock.got, mock.archived, mock.deleted)
	}

	// 5. log (text + json)
	out, code = runConvCmd(t, "conversations", "log", "--lines", "10", "--home", home)
	if code != 0 || !strings.Contains(out, "archived=1 deleted=1 children=1") {
		t.Fatalf("log: exit=%d out=%s", code, out)
	}
	out, code = runConvCmd(t, "conversations", "log", "--all", "--json", "--home", home)
	if code != 0 || !strings.Contains(out, `"found": true`) {
		t.Fatalf("log --json: exit=%d out=%s", code, out)
	}

	// 6. lock held exits 0
	unlock, held, err := conversations.AcquireLock(home)
	if err != nil || held {
		t.Fatalf("AcquireLock: held=%v err=%v", held, err)
	}
	out, code = runConvCmd(t, "conversations", "prune", "--home", home)
	unlock()
	if code != 0 || !strings.Contains(out, "lock held by another run") {
		t.Fatalf("lock held prune: exit=%d out=%s", code, out)
	}

	// 7. off
	out, code = runConvCmd(t, "conversations", "off", "--home", home)
	if code != 0 || !strings.Contains(out, "conversations retention off") {
		t.Fatalf("off: exit=%d out=%s", code, out)
	}
}

func TestConversationsGuardsAndRefusals(t *testing.T) {
	home := t.TempDir()

	// Real-home guard refuses dev build without --home (exit 2).
	t.Run("real_home_guard", func(t *testing.T) {
		origSelf := guardSelf
		guardSelf = func() (string, error) { return "/tmp/dev-fyr-test", nil }
		t.Cleanup(func() { guardSelf = origSelf })
		t.Setenv("HOME", home)
		out, code := runConvCmd(t, "conversations", "status")
		if code != 2 || !strings.Contains(out, "is not this home's installed fyr") {
			t.Fatalf("real-home guard: exit=%d out=%s", code, out)
		}
	})

	// --from-hook --force refused (exit 2).
	if out, code := runConvCmd(t, "conversations", "prune", "--from-hook", "--force", "--home", home); code != 2 {
		t.Fatalf("--from-hook --force: exit=%d want 2, out=%s", code, out)
	}

	// Unknown subverb, disallowed flag, negative limit/lines (exit 2).
	for _, args := range [][]string{
		{"conversations", "frob", "--home", home},
		{"conversations", "status", "--force", "--home", home},
		{"conversations", "off", "--limit", "5", "--home", home},
		{"conversations", "prune", "--limit", "-1", "--home", home},
		{"conversations", "prune", "--limit", "0", "--home", home},
		{"conversations", "prune", "--from-hook", "--limit", "5", "--home", home},
		{"conversations", "log", "--lines", "-1", "--home", home},
		{"conversations", "log", "--lines", "0", "--home", home},
		{"conversations", "log", "--limit", "0", "--home", home},
		{"conversations", "log", "--lines", "5", "--limit", "5", "--home", home},
		{"conversations", "log", "--lines", "5", "--all", "--home", home},
		{"conversations", "on", "--archive-after", "5m", "--home", home},
		{"conversations", "on", "--max-archive", "0", "--home", home},
	} {
		if out, code := runConvCmd(t, args...); code != 2 {
			t.Errorf("%v: exit=%d want 2, out=%s", args, code, out)
		}
	}

	// Missing LS env exits 1.
	setConvHomeEnv(t, home, map[string]string{})
	if out, code := runConvCmd(t, "conversations", "prune", "--home", home); code != 1 || !strings.Contains(out, "are required") {
		t.Fatalf("missing env: exit=%d want 1, out=%s", code, out)
	}

	// Non-loopback LS address exits 2.
	setConvHomeEnv(t, home, map[string]string{
		convEnvLSAddr: "192.0.2.1:443",
		convEnvLSCSRF: "test-csrf-val",
	})
	if out, code := runConvCmd(t, "conversations", "prune", "--home", home); code != 2 || !strings.Contains(out, "non-loopback") {
		t.Fatalf("non-loopback: exit=%d want 2, out=%s", code, out)
	}

	// Invalid CSRF with valid loopback address exits 2 in both text and --json modes.
	setConvHomeEnv(t, home, map[string]string{
		convEnvLSAddr: "127.0.0.1:43210",
		convEnvLSCSRF: "bad\r\ncsrf",
	})
	if out, code := runConvCmd(t, "conversations", "prune", "--home", home); code != 2 || !strings.Contains(out, "conversations prune:") || !strings.Contains(out, "CSRF") {
		t.Fatalf("invalid csrf text: exit=%d want 2, out=%s", code, out)
	}
	out, code := runConvCmd(t, "conversations", "prune", "--json", "--home", home)
	var errJSON struct {
		OK    bool   `json:"ok"`
		Verb  string `json:"verb"`
		Error string `json:"error"`
	}
	if code != 2 || json.Unmarshal([]byte(out), &errJSON) != nil || errJSON.OK || errJSON.Verb != "conversations" || !strings.Contains(errJSON.Error, "conversations prune:") || !strings.Contains(errJSON.Error, "CSRF") {
		t.Fatalf("invalid csrf json: exit=%d out=%s parsed=%+v", code, out, errJSON)
	}
}

func TestConversationsAutoOnVsOffReadiness(t *testing.T) {
	t.Parallel()
	now := time.Now().UTC()
	staleArchived := convFixture("stale-del", "proj-a", "", now.Add(-20*24*time.Hour), true)
	keepLatest := convFixture("keep-latest", "proj-a", "", now.Add(-1*time.Hour), false)

	// Case 1: auto ON, conversation uningested -> deferred awaiting-ingest, zero deletes.
	homeOn := t.TempDir()
	mockOn, srvOn := newMockConvService(t, "csrf-1", []conversations.Conversation{keepLatest, staleArchived})
	autoCfgBytes, _ := json.Marshal(auto.Config{Enabled: true, ConversationIdle: "1h"})
	writeTestFile(t, auto.ConfigPath(homeOn), string(autoCfgBytes)+"\n")
	setConvHomeEnv(t, homeOn, map[string]string{
		convEnvLSAddr: strings.TrimPrefix(srvOn.URL, "http://"),
		convEnvLSCSRF: "csrf-1",
	})
	out, code := runConvCmd(t, "conversations", "prune", "--json", "--home", homeOn)
	if code != 0 {
		t.Fatalf("auto on prune: exit=%d out=%s", code, out)
	}
	if len(mockOn.deleted) != 0 || !strings.Contains(out, `"awaiting-ingest": 1`) {
		t.Fatalf("auto on expected defer: deleted=%v out=%s", mockOn.deleted, out)
	}

	// Case 2: auto OFF, conversation uningested (no local DB to ingest) -> triggers ingest, still deferred.
	homeOff := t.TempDir()
	mockOff, srvOff := newMockConvService(t, "csrf-2", []conversations.Conversation{keepLatest, staleArchived})
	setConvHomeEnv(t, homeOff, map[string]string{
		convEnvLSAddr: strings.TrimPrefix(srvOff.URL, "http://"),
		convEnvLSCSRF: "csrf-2",
	})
	out, code = runConvCmd(t, "conversations", "prune", "--json", "--home", homeOff)
	if code != 0 || len(mockOff.deleted) != 0 || !strings.Contains(out, `"awaiting-ingest": 1`) {
		t.Fatalf("auto off uningested: exit=%d deleted=%v out=%s", code, mockOff.deleted, out)
	}

	// Once ingested in metrics.db, auto OFF deletes without needing dream/retro watermarks.
	seedMetricsIngest(t, homeOff, map[string]time.Time{"stale-del": now.Add(-19 * 24 * time.Hour)})
	out, code = runConvCmd(t, "conversations", "prune", "--json", "--home", homeOff)
	if code != 0 || len(mockOff.deleted) != 1 || mockOff.deleted[0] != "stale-del" {
		t.Fatalf("auto off ingested: exit=%d deleted=%v out=%s", code, mockOff.deleted, out)
	}
}

func TestConversationsStatusAndUninstallPreservation(t *testing.T) {
	t.Parallel()
	repo, home := statusHome(t)

	// status text + --json includes convs line when off.
	out, code := statusOut(t, repo, home)
	if code != 0 || !strings.Contains(out, "convs      off\n") {
		t.Fatalf("status off: exit=%d out=%s", code, out)
	}

	// Enable retention, then check status text + JSON.
	if out, c := runConvCmd(t, "conversations", "on", "--home", home); c != 0 {
		t.Fatalf("on: exit=%d out=%s", c, out)
	}
	if err := conversations.AppendLog(home, time.Now().UTC(), "retention: test entry"); err != nil {
		t.Fatal(err)
	}
	out, code = statusOut(t, repo, home)
	if code != 0 || !strings.Contains(out, "convs      on (archive 2d, delete 14d; last prune never)") {
		t.Fatalf("status on: exit=%d out=%s", code, out)
	}
	var jBuf bytes.Buffer
	if err := run([]string{"status", "--json", "--repo", repo, "--home", home}, &jBuf); err != nil {
		t.Fatalf("status --json: %v\n%s", err, jBuf.String())
	}
	var sum statusSummary
	if err := json.Unmarshal(jBuf.Bytes(), &sum); err != nil || !strings.HasPrefix(sum.Convs, "on (archive 2d") {
		t.Fatalf("status --json convs=%q err=%v", sum.Convs, err)
	}

	// uninstall must preserve retention.json and retention/retention.log.
	if out, c := runConvCmd(t, "uninstall", "--home", home); c != 0 {
		t.Fatalf("uninstall: exit=%d out=%s", c, out)
	}
	for _, p := range []string{conversations.ConfigPath(home), conversations.LogPath(home)} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("uninstall removed %s: %v", p, err)
		}
	}
}

func TestSessionStartRetentionPathAAndPathB(t *testing.T) {
	repo := recordRepo(t)
	now := time.Now().UTC()

	// Path A: LS env present & loopback-valid -> spawns detached prune, stamps LastAttempt, < 50ms, no notice.
	t.Run("path_a_spawns_detached", func(t *testing.T) {
		home := t.TempDir()
		if _, _, err := conversations.On(home, conversations.OnOptions{}); err != nil {
			t.Fatal(err)
		}
		var spawned []string
		t.Cleanup(setConvTestOverride(home, convTestOverride{
			env: map[string]string{
				convEnvLSAddr: "127.0.0.1:43210",
				convEnvLSCSRF: "hook-csrf-val",
			},
			spawn: func(h string) error {
				spawned = append(spawned, h)
				return nil
			},
		}))

		start := time.Now()
		notice := sessionStartRetention(t.Context(), home, now)
		elapsed := time.Since(start)
		if notice != "" {
			t.Fatalf("Path A expected empty notice, got %q", notice)
		}
		if len(spawned) != 1 || spawned[0] != home {
			t.Fatalf("Path A spawn calls = %v, want [%s]", spawned, home)
		}
		if elapsed > 50*time.Millisecond {
			t.Errorf("Path A took %v, want < 50ms", elapsed)
		}
		st, found, err := conversations.LoadState(home)
		if err != nil || !found || st.LastAttempt.IsZero() {
			t.Fatalf("Path A did not stamp LastAttempt: found=%v st=%+v err=%v", found, st, err)
		}
		// Second invocation within hook_interval must be throttled.
		_ = sessionStartRetention(t.Context(), home, now.Add(5*time.Minute))
		if len(spawned) != 1 {
			t.Fatalf("Path A re-spawned within hook_interval: %v", spawned)
		}
	})

	// Path A lock held: skips both StampAttempt and detached spawn.
	t.Run("path_a_lock_held_skips_stamp_and_spawn", func(t *testing.T) {
		home := t.TempDir()
		if _, _, err := conversations.On(home, conversations.OnOptions{}); err != nil {
			t.Fatal(err)
		}
		unlock, held, err := conversations.AcquireLock(home)
		if err != nil || held {
			t.Fatalf("AcquireLock: held=%v err=%v", held, err)
		}
		defer unlock()
		var spawned int
		t.Cleanup(setConvTestOverride(home, convTestOverride{
			env: map[string]string{
				convEnvLSAddr: "127.0.0.1:43210",
				convEnvLSCSRF: "hook-csrf-val",
			},
			spawn: func(string) error { spawned++; return nil },
		}))

		if notice := sessionStartRetention(t.Context(), home, now); notice != "" {
			t.Fatalf("lock held expected empty notice, got %q", notice)
		}
		if spawned != 0 {
			t.Fatalf("lock held spawned %d times, want 0", spawned)
		}
		if _, found, err := conversations.LoadState(home); err != nil || found {
			t.Fatalf("lock held stamped state: found=%v err=%v", found, err)
		}
	})

	// Path B: LS env absent -> emits Retention: line in SESSION_START capsule via CLI hook.
	t.Run("path_b_capsule_notice", func(t *testing.T) {
		home := t.TempDir()
		if _, _, err := conversations.On(home, conversations.OnOptions{}); err != nil {
			t.Fatal(err)
		}
		seedLocalSummaryDB(t, home, []struct {
			id, proj, ws string
			ts           time.Time
			archived     int
		}{
			{"latest-1", "proj-x", repo, now.Add(-1 * time.Hour), 0},
			{"old-arch-1", "proj-x", repo, now.Add(-72 * time.Hour), 0},
			{"old-del-1", "proj-x", repo, now.Add(-20 * 24 * time.Hour), 1},
			{"old-pinned-1", "proj-x", repo, now.Add(-20 * 24 * time.Hour), 1},
			{"old-keep-1", "proj-x", repo, now.Add(-72 * time.Hour), 0},
		})
		annDir := filepath.Join(home, ".gemini", "antigravity-cli", "annotations")
		if err := os.MkdirAll(annDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(annDir, "old-pinned-1.pbtxt"), []byte("pinned: true\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(annDir, "old-keep-1.pbtxt"), []byte("tags: \"keep\"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		setConvHomeEnv(t, home, map[string]string{})

		origIn := stdin
		stdin = strings.NewReader(`{"workspacePaths":[` + jsonString(t, repo) + `]}`)
		t.Cleanup(func() { stdin = origIn })

		out, code := runConvCmd(t, "hook", "session-start", "--home", home, "--dir", repo)
		if code != 0 {
			t.Fatalf("hook session-start: exit=%d out=%s", code, out)
		}
		var hookResp struct {
			InjectSteps []struct {
				SystemMessage struct {
					SystemMessage string `json:"systemMessage"`
				} `json:"systemMessage"`
			} `json:"injectSteps"`
		}
		if err := json.Unmarshal([]byte(out), &hookResp); err != nil || len(hookResp.InjectSteps) == 0 {
			t.Fatalf("decode hook response: err=%v out=%s", err, out)
		}
		msg := hookResp.InjectSteps[0].SystemMessage.SystemMessage
		want := "Retention: 1 to archive, 1 to delete -> run fyr conversations prune"
		if !strings.Contains(msg, want) {
			t.Fatalf("SESSION_START capsule missing %q:\n%s", want, msg)
		}
	})
}

func jsonString(t *testing.T, s string) string {
	t.Helper()
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func seedPaddedLocalSummaryDB(t *testing.T, home, repo string, now time.Time, padBytes int) {
	t.Helper()
	dir := filepath.Join(home, ".gemini", "antigravity-cli")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(dir, "conversation_summaries.db")
	db, err := sql.Open("sqlite", sqliteutil.DSN(dbPath))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE conversation_summaries (
		conversation_id TEXT PRIMARY KEY,
		project_id TEXT,
		parent_conversation_id TEXT,
		workspace_uris TEXT,
		last_modified_time TEXT,
		archived INTEGER
	)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE padding (blob_data BLOB)`); err != nil {
		t.Fatal(err)
	}
	uris := `["file://` + repo + `"]`
	for _, row := range []struct {
		id string
		ts time.Time
	}{
		{"latest-1", now.Add(-1 * time.Hour)},
		{"old-arch-1", now.Add(-72 * time.Hour)},
	} {
		if _, err := db.Exec(
			`INSERT INTO conversation_summaries(conversation_id, project_id, parent_conversation_id, workspace_uris, last_modified_time, archived) VALUES (?, 'proj-x', '', ?, ?, 0)`,
			row.id, uris, row.ts.UTC().Format("2006-01-02 15:04:05+00:00"),
		); err != nil {
			t.Fatal(err)
		}
	}
	if padBytes > 0 {
		chunk := bytes.Repeat([]byte("a"), 256<<10)
		for rem := padBytes; rem > 0; rem -= len(chunk) {
			n := min(rem, len(chunk))
			if _, err := db.Exec(`INSERT INTO padding(blob_data) VALUES (?)`, chunk[:n]); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func assertNoRetRowsDirs(t *testing.T, home string) {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(home, harness.StateDir))
	if os.IsNotExist(err) {
		return
	}
	if err != nil {
		t.Fatalf("ReadDir state dir: %v", err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "ret-rows-") {
			t.Fatalf("unexpected ret-rows-* directory left behind: %s", e.Name())
		}
	}
}

func TestSessionStartRetentionSizeGuard(t *testing.T) {
	t.Parallel()
	repo := t.TempDir()
	now := time.Now().UTC()

	t.Run("large_db_over_2mib_skips_copy", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		setConvHomeEnv(t, home, map[string]string{})
		if _, _, err := conversations.On(home, conversations.OnOptions{}); err != nil {
			t.Fatal(err)
		}
		seedPaddedLocalSummaryDB(t, home, repo, now, (2<<20)+(128<<10))
		dbPath := filepath.Join(home, ".gemini", "antigravity-cli", "conversation_summaries.db")
		fi, err := os.Stat(dbPath)
		if err != nil {
			t.Fatalf("stat fixture db: %v", err)
		}
		if fi.Size() <= 2<<20 {
			t.Fatalf("fixture db size = %d, want > 2 MiB", fi.Size())
		}

		notice := sessionStartRetention(t.Context(), home, now)
		if notice != "" {
			t.Fatalf("large DB notice = %q, want empty (fail-open skip)", notice)
		}
		assertNoRetRowsDirs(t, home)
	})

	t.Run("combined_db_plus_wal_over_2mib_skips_copy", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		setConvHomeEnv(t, home, map[string]string{})
		if _, _, err := conversations.On(home, conversations.OnOptions{}); err != nil {
			t.Fatal(err)
		}
		seedPaddedLocalSummaryDB(t, home, repo, now, 0)
		// Add a >2 MiB -wal file alongside the small main DB.
		walPath := filepath.Join(home, ".gemini", "antigravity-cli", "conversation_summaries.db-wal")
		if err := os.WriteFile(walPath, bytes.Repeat([]byte{0}, (2<<20)+1), 0o600); err != nil {
			t.Fatal(err)
		}

		notice := sessionStartRetention(t.Context(), home, now)
		if notice != "" {
			t.Fatalf("large combined DB+WAL notice = %q, want empty (fail-open skip)", notice)
		}
		assertNoRetRowsDirs(t, home)
	})

	t.Run("small_db_returns_notice", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		setConvHomeEnv(t, home, map[string]string{})
		if _, _, err := conversations.On(home, conversations.OnOptions{}); err != nil {
			t.Fatal(err)
		}
		seedPaddedLocalSummaryDB(t, home, repo, now, 0)

		notice := sessionStartRetention(t.Context(), home, now)
		want := "1 to archive, 0 to delete -> run fyr conversations prune"
		if notice != want {
			t.Fatalf("small DB notice = %q, want %q", notice, want)
		}
		assertNoRetRowsDirs(t, home)
	})
}

func TestConversationsHomeTestOverrideIsolation(t *testing.T) {
	t.Parallel()
	homeA, homeB, homeUnset := t.TempDir(), t.TempDir(), t.TempDir()
	var spawnedA []string
	cleanupA := setConvTestOverride(homeA, convTestOverride{
		env: map[string]string{
			convEnvLSAddr: "127.0.0.1:41111",
			convEnvLSCSRF: "csrf-a",
			convEnvConvID: "conv-a",
		},
		spawn: func(h string) error {
			spawnedA = append(spawnedA, h)
			return nil
		},
	})
	cleanupB := setConvTestOverride(homeB, convTestOverride{
		env: map[string]string{},
	})
	defer cleanupB()

	// Must-pass: homeA sees its own env and spawn override.
	if got := convEnvForHome(homeA, convEnvLSAddr); got != "127.0.0.1:41111" {
		t.Fatalf("homeA LS addr = %q, want 127.0.0.1:41111", got)
	}
	if got := convEnvForHome(homeA, convEnvConvID); got != "conv-a" {
		t.Fatalf("homeA conv ID = %q, want conv-a", got)
	}
	if err := convSpawnForHome(homeA); err != nil || len(spawnedA) != 1 || spawnedA[0] != homeA {
		t.Fatalf("homeA spawn = (%v, %v), want [%s]", spawnedA, err, homeA)
	}

	// Must-fail / isolation: homeB with empty override map does not inherit homeA or ambient LS env.
	if got := convEnvForHome(homeB, convEnvLSAddr); got != "" {
		t.Fatalf("homeB LS addr = %q, want empty", got)
	}
	if got := convEnvForHome(homeB, convEnvLSCSRF); got != "" {
		t.Fatalf("homeB LS csrf = %q, want empty", got)
	}
	// Unregistered home does not see homeA override.
	if got := convEnvForHome(homeUnset, convEnvLSAddr); got == "127.0.0.1:41111" {
		t.Fatalf("unregistered home leaked homeA override: %q", got)
	}

	// Cleanup removes override cleanly.
	cleanupA()
	if got := convEnvForHome(homeA, convEnvLSAddr); got == "127.0.0.1:41111" {
		t.Fatalf("homeA override survived cleanup: %q", got)
	}
}
