package conversations

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestValidateLoopbackAddress(t *testing.T) {
	t.Parallel()

	good := map[string]string{
		"127.0.0.1:41234": "127.0.0.1:41234",
		"localhost:8080":  "localhost:8080",
		"LOCALHOST:8080":  "localhost:8080",
		"[::1]:9000":      "[::1]:9000",
	}
	for in, want := range good {
		got, err := ValidateLoopbackAddress(in)
		if err != nil || got != want {
			t.Errorf("ValidateLoopbackAddress(%q) = (%q, %v), want (%q, nil)", in, got, err, want)
		}
	}

	bad := []string{
		"",
		"http://127.0.0.1:8080",
		"example.com:8080",
		"192.168.1.10:8080",
		"127.0.0.2:8080",
		"0.0.0.0:8080",
		"localhost",
		"localhost:abc",
		"localhost:0",
		"localhost:70000",
		"127.0.0.1:8080/path",
	}
	for _, in := range bad {
		if _, err := ValidateLoopbackAddress(in); !errors.Is(err, ErrNonLoopback) {
			t.Errorf("ValidateLoopbackAddress(%q) err = %v, want ErrNonLoopback", in, err)
		}
	}
}

func TestValidateConvID(t *testing.T) {
	t.Parallel()

	for _, ok := range []string{"abc-123", "d4f86e9d-5fd4-4d66-ac7b-385d4057d9e1", "conv_1.2"} {
		if err := ValidateConvID(ok); err != nil {
			t.Errorf("ValidateConvID(%q) = %v", ok, err)
		}
	}
	for _, bad := range []string{"", ".", "..", "a/b", `a\b`, "a b", "a\nb", "a\x00b"} {
		if err := ValidateConvID(bad); !errors.Is(err, ErrInvalidID) {
			t.Errorf("ValidateConvID(%q) = %v, want ErrInvalidID", bad, err)
		}
	}
}

func decodeStrictConvID(w http.ResponseWriter, r *http.Request) (string, map[string]json.RawMessage, bool) {
	var raw map[string]json.RawMessage
	if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"code":"invalid_argument","message":"invalid json"}`))
		return "", nil, false
	}
	if _, hasID := raw["id"]; hasID {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"code":"invalid_argument","message":"unexpected id key; conversationId is required"}`))
		return "", nil, false
	}
	val, ok := raw["conversationId"]
	var id string
	if !ok || json.Unmarshal(val, &id) != nil || strings.TrimSpace(id) == "" {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"code":"invalid_argument","message":"conversation_id is required"}`))
		return "", nil, false
	}
	return id, raw, true
}

func TestHTTPClientContractAndErrors(t *testing.T) {
	t.Parallel()

	const wantCSRF = "csrf-val-999"
	var sawArchiveID string
	var deletedIDs []string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Connect-Protocol-Version") != "1" {
			http.Error(w, "missing connect header", http.StatusBadRequest)
			return
		}
		if r.Header.Get(retCSRFHeader) != wantCSRF {
			http.Error(w, "bad csrf", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/product.v1.ConversationService/ListConversations":
			var req ListRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			resp := ListResponse{
				Conversations: []Conversation{{ID: "c1", Annotations: Annotations{Title: "first"}}},
			}
			if req.Cursor == "" {
				resp.NextCursor = "p2"
			} else {
				resp.Conversations = []Conversation{{ID: "c2"}}
			}
			_ = json.NewEncoder(w).Encode(resp)
		case "/product.v1.ConversationService/GetConversation":
			id, _, ok := decodeStrictConvID(w, r)
			if !ok {
				return
			}
			if id == "missing" {
				w.WriteHeader(http.StatusNotFound)
				_ = json.NewEncoder(w).Encode(retConnectErr{Code: "not_found", Message: "gone"})
				return
			}
			_ = json.NewEncoder(w).Encode(Conversation{
				ID:       id,
				Metadata: Metadata{RootConversationID: "root-1"},
			})
		case "/product.v1.ConversationService/UpdateConversation":
			id, raw, ok := decodeStrictConvID(w, r)
			if !ok {
				return
			}
			var ann struct {
				Archived bool `json:"archived"`
			}
			if err := json.Unmarshal(raw["annotations"], &ann); err != nil || !ann.Archived {
				http.Error(w, "expected archived true", http.StatusBadRequest)
				return
			}
			sawArchiveID = id
			_, _ = w.Write([]byte(`{}`))
		case "/product.v1.ConversationService/DeleteConversation":
			id, _, ok := decodeStrictConvID(w, r)
			if !ok {
				return
			}
			deletedIDs = append(deletedIDs, id)
			if id == "already-gone-404" {
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"code":"not_found"}`))
				return
			}
			if id == "already-gone-connect" {
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(retConnectErr{Code: "not_found", Message: "absent"})
				return
			}
			if id == "echo-csrf-err" {
				w.WriteHeader(http.StatusInternalServerError)
				_ = json.NewEncoder(w).Encode(retConnectErr{Code: "err_" + wantCSRF, Message: "boom " + wantCSRF})
				return
			}
			_, _ = w.Write([]byte(`{}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	addr := strings.TrimPrefix(srv.URL, "http://")
	cli, err := NewHTTPClient(addr, wantCSRF, srv.Client())
	if err != nil {
		t.Fatalf("NewHTTPClient: %v", err)
	}

	all, err := ListAllPages(context.Background(), cli, ListRequest{PageSize: 100, IncludeArchived: true})
	if err != nil || len(all) != 2 {
		t.Fatalf("ListAllPages = (%d, %v), want 2", len(all), err)
	}

	got, err := cli.Get(context.Background(), "c1")
	if err != nil || got.Metadata.RootConversationID != "root-1" {
		t.Fatalf("Get(c1) = (%+v, %v)", got, err)
	}
	if _, err := cli.Get(context.Background(), "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get(missing) err = %v, want ErrNotFound", err)
	}

	if err := cli.Archive(context.Background(), "c1"); err != nil || sawArchiveID != "c1" {
		t.Fatalf("Archive = %v, saw %q", err, sawArchiveID)
	}
	for _, id := range []string{"c1", "already-gone-404", "already-gone-connect"} {
		if err := cli.Delete(context.Background(), id); err != nil {
			t.Errorf("Delete(%q) = %v, want nil", id, err)
		}
	}
	err = cli.Delete(context.Background(), "echo-csrf-err")
	if err == nil {
		t.Fatal("Delete(echo-csrf-err) succeeded, want error")
	}
	if strings.Contains(err.Error(), wantCSRF) {
		t.Errorf("error leaked csrf value: %v", err)
	}
	if len(deletedIDs) != 4 {
		t.Errorf("deletedIDs = %v", deletedIDs)
	}
}

func TestNewHTTPClientRefusalsAndPaginationCap(t *testing.T) {
	t.Parallel()

	if _, err := NewHTTPClient("10.0.0.1:8080", "val", nil); !errors.Is(err, ErrNonLoopback) {
		t.Errorf("non-loopback err = %v, want ErrNonLoopback", err)
	}
	for _, bad := range []string{"", "   ", "a\nb", "a\rb"} {
		if _, err := NewHTTPClient("127.0.0.1:8080", bad, nil); err == nil {
			t.Errorf("csrf %q succeeded, want error", bad)
		}
	}

	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Content-Type", "application/json")
		resp := ListResponse{
			Conversations: []Conversation{{ID: "c"}},
			NextCursor:    "next-" + string(rune('a'+(calls%26))) + "-" + strings.Repeat("x", calls%5),
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	cli, err := NewHTTPClient(strings.TrimPrefix(srv.URL, "http://"), "val", srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ListAllPages(context.Background(), cli, ListRequest{PageSize: 100}); err == nil {
		t.Fatal("ListAllPages cap exhaustion succeeded, want error")
	}
	if calls != retMaxListPages {
		t.Fatalf("calls=%d, want %d", calls, retMaxListPages)
	}

	cycleSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(ListResponse{
			Conversations: []Conversation{{ID: "c"}},
			NextCursor:    "same-cursor",
		})
	}))
	defer cycleSrv.Close()
	cycleCli, err := NewHTTPClient(strings.TrimPrefix(cycleSrv.URL, "http://"), "val", cycleSrv.Client())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ListAllPages(context.Background(), cycleCli, ListRequest{PageSize: 100}); err == nil || !strings.Contains(err.Error(), "cycle") {
		t.Fatalf("ListAllPages cycle err = %v, want cycle error", err)
	}
}

func TestHTTPClientRefusesRedirects(t *testing.T) {
	t.Parallel()
	const csrfVal = "csrf-redir-xyz"
	var targetHit bool
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetHit = true
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()

	redir := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/steal", http.StatusFound)
	}))
	defer redir.Close()

	cli, err := NewHTTPClient(strings.TrimPrefix(redir.URL, "http://"), csrfVal, redir.Client())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cli.List(context.Background(), ListRequest{PageSize: 10}); err == nil {
		t.Fatal("redirected request succeeded, want refusal error")
	}
	if targetHit {
		t.Fatal("redirect target was contacted; HTTPClient followed 302 redirect")
	}
}

func TestDecodeStrictConvIDRejectsLegacyAndMissing(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		body string
		want bool
	}{
		{"valid conversationId", `{"conversationId":"c1"}`, true},
		{"legacy id key rejected", `{"id":"c1"}`, false},
		{"both id and conversationId rejected", `{"id":"c1","conversationId":"c1"}`, false},
		{"missing conversationId rejected", `{}`, false},
		{"empty conversationId rejected", `{"conversationId":"   "}`, false},
	} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(tc.body))
		_, _, ok := decodeStrictConvID(rec, req)
		if ok != tc.want {
			t.Errorf("%s: ok=%v want %v (status=%d body=%s)", tc.name, ok, tc.want, rec.Code, rec.Body.String())
		}
		if !tc.want && (rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "invalid_argument")) {
			t.Errorf("%s: got status=%d body=%s, want 400 invalid_argument", tc.name, rec.Code, rec.Body.String())
		}
	}
}

func TestCreateConversationContractAndValidation(t *testing.T) {
	t.Parallel()

	const wantCSRF = "csrf-create-val-42"
	var gotReq CreateRequest
	var gotEnvPresent bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/product.v1.ConversationService/CreateConversation" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Connect-Protocol-Version") != "1" || r.Header.Get(retCSRFHeader) != wantCSRF {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		var raw map[string]json.RawMessage
		if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		_, gotEnvPresent = raw["environmentId"]
		b, _ := json.Marshal(raw)
		_ = json.Unmarshal(b, &gotReq)

		w.Header().Set("Content-Type", "application/json")
		if gotReq.Title == "bad-id" {
			_ = json.NewEncoder(w).Encode(CreateResponse{Conversation: Conversation{ID: "../escape"}})
			return
		}
		_ = json.NewEncoder(w).Encode(CreateResponse{
			Conversation: Conversation{
				ID:          "conv-new-123",
				Metadata:    Metadata{ProjectID: gotReq.ProjectID, EnvironmentID: gotReq.EnvironmentID},
				Annotations: Annotations{Title: gotReq.Title, Tags: gotReq.Tags},
			},
		})
	}))
	defer srv.Close()

	cli, err := NewHTTPClient(strings.TrimPrefix(srv.URL, "http://"), wantCSRF, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	var _ Creator = cli

	// Happy path without optional EnvironmentID.
	conv, err := cli.Create(context.Background(), CreateRequest{
		ProjectID: "proj-1",
		Title:     "Phase 2",
		Tags:      []string{"fyr", "auto-handoff"},
		Model:     "gemini-4-neon-high",
		Prompt:    []CreatePromptItem{{Text: "Continue phase 2"}},
	})
	if err != nil {
		t.Fatalf("Create(happy): %v", err)
	}
	if conv.ID != "conv-new-123" || gotReq.Model != "gemini-4-neon-high" || gotEnvPresent {
		t.Fatalf("Create(happy) = (%+v, gotReq=%+v, envPresent=%v)", conv, gotReq, gotEnvPresent)
	}

	// Optional EnvironmentID sent when populated.
	conv2, err := cli.Create(context.Background(), CreateRequest{
		ProjectID:     "proj-1",
		EnvironmentID: "env-7",
		Model:         "gemini-4-neon-high",
	})
	if err != nil || !gotEnvPresent || conv2.Metadata.EnvironmentID != "env-7" {
		t.Fatalf("Create(with env) = (%+v, envPresent=%v, err=%v)", conv2, gotEnvPresent, err)
	}

	// Must-fail: missing projectId, missing model, control chars, invalid returned ID.
	badReqs := []CreateRequest{
		{Model: "gemini-4-neon-high"},
		{ProjectID: "   ", Model: "gemini-4-neon-high"},
		{ProjectID: "proj-1"},
		{ProjectID: "proj-1", Model: "  "},
		{ProjectID: "proj\n1", Model: "gemini-4-neon-high"},
		{ProjectID: "proj-1", EnvironmentID: "env\x001", Model: "gemini-4-neon-high"},
		{ProjectID: "proj-1", Model: "gemini\r4"},
		{ProjectID: "proj-1", Model: "gemini-4-neon-high", Title: "bad-id"},
	}
	for i, req := range badReqs {
		if _, err := cli.Create(context.Background(), req); err == nil {
			t.Errorf("badReqs[%d] (%+v) succeeded, want error", i, req)
		}
	}
}

func TestCreateConversationSandboxErrorsAndNoCSRFLeak(t *testing.T) {
	t.Parallel()

	const csrfFixture = "fixture-csrf-val-999"

	// 1. HTTP 403 -> ErrSandboxBlocked with CSRF scrubbed.
	srv403 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"code":"permission_denied","message":"blocked hdr=` + csrfFixture + `"}`))
	}))
	defer srv403.Close()
	cli403, err := NewHTTPClient(strings.TrimPrefix(srv403.URL, "http://"), csrfFixture, srv403.Client())
	if err != nil {
		t.Fatal(err)
	}
	_, err = cli403.Create(context.Background(), CreateRequest{ProjectID: "p", Model: "m"})
	if !errors.Is(err, ErrSandboxBlocked) {
		t.Fatalf("HTTP 403 err = %v, want ErrSandboxBlocked", err)
	}
	if strings.Contains(err.Error(), csrfFixture) {
		t.Errorf("HTTP 403 error leaked CSRF: %v", err)
	}

	// 2. Detail containing "not allowed for HTTP" (even on 502/400) -> ErrSandboxBlocked with CSRF scrubbed.
	srvProxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte("host 127.0.0.1 is not allowed for HTTP proxy " + csrfFixture))
	}))
	defer srvProxy.Close()
	cliProxy, err := NewHTTPClient(strings.TrimPrefix(srvProxy.URL, "http://"), csrfFixture, srvProxy.Client())
	if err != nil {
		t.Fatal(err)
	}
	_, err = cliProxy.Create(context.Background(), CreateRequest{ProjectID: "p", Model: "m"})
	if !errors.Is(err, ErrSandboxBlocked) {
		t.Fatalf("not-allowed-for-HTTP err = %v, want ErrSandboxBlocked", err)
	}
	if strings.Contains(err.Error(), csrfFixture) {
		t.Errorf("not-allowed-for-HTTP error leaked CSRF: %v", err)
	}

	// 3. ECONNREFUSED on closed loopback port -> ErrSandboxBlocked with CSRF scrubbed.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closedAddr := ln.Addr().String()
	_ = ln.Close()

	cliClosed, err := NewHTTPClient(closedAddr, csrfFixture, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = cliClosed.Create(context.Background(), CreateRequest{ProjectID: "p", Model: "m"})
	if !errors.Is(err, ErrSandboxBlocked) {
		t.Fatalf("ECONNREFUSED err = %v, want ErrSandboxBlocked", err)
	}
	if strings.Contains(err.Error(), csrfFixture) {
		t.Errorf("ECONNREFUSED error leaked CSRF: %v", err)
	}
}
