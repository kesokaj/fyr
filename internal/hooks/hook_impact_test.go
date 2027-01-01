package hooks

import (
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/kesokaj/fyr/internal/hooks/guard"
	"github.com/kesokaj/fyr/internal/readledger"
	"github.com/kesokaj/fyr/internal/sqliteutil"
	"github.com/kesokaj/fyr/internal/symgraph"
	"github.com/kesokaj/fyr/internal/trail"
)

func openImpactTestStore(t *testing.T, repoDir string) (*Store, string) {
	t.Helper()
	scratchDir := filepath.Join(repoDir, ".agents", "scratch")
	if err := os.MkdirAll(scratchDir, 0o700); err != nil {
		t.Fatalf("mkdir scratch: %v", err)
	}
	dbPath := filepath.Join(scratchDir, "search.db")
	db, err := sql.Open("sqlite", sqliteutil.DSNWithBusyTimeout(dbPath, 5000))
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	schema := `
CREATE TABLE files(project TEXT, path TEXT, oid TEXT, state TEXT, PRIMARY KEY(project, path));
CREATE INDEX files_oid ON files(oid);
CREATE TABLE refs(oid TEXT, line INTEGER, target TEXT);
CREATE INDEX refs_oid ON refs(oid);
CREATE TABLE symbols(oid TEXT, name TEXT, recv TEXT, kind TEXT, pkg TEXT, start_line INT, end_line INT, sig TEXT, exported INT, body_hash TEXT);
CREATE INDEX symbols_oid ON symbols(oid);
CREATE TABLE sym_refs(oid TEXT, from_sym TEXT, to_pkg TEXT, to_name TEXT, kind TEXT, confidence TEXT, weight REAL, line INT);
CREATE INDEX sym_refs_oid ON sym_refs(oid);
CREATE INDEX sym_refs_to_name ON sym_refs(to_name);
CREATE TABLE read_ledger(conversation_id TEXT, generation_id INT, resolved_path TEXT, start_line INT, end_line INT, sha256 TEXT, turn_num INT, hit_count INT, updated_at INT, PRIMARY KEY(conversation_id, generation_id, resolved_path, start_line, end_line));
CREATE TABLE session_meta(conversation_id TEXT PRIMARY KEY, generation_id INT, last_transcript_bytes INT, turn_count INT, est_tokens INT, agent_role TEXT DEFAULT '', agent_name TEXT DEFAULT '', tool_calls INT DEFAULT 0, last_invocation_num INT DEFAULT 0, last_checkpoint_offset INT DEFAULT 0, last_reprimed_generation INT DEFAULT 0, last_actual_tokens INT DEFAULT 0, last_model TEXT DEFAULT '', planned_compact_gen INT DEFAULT -1, planned_compact_at INT DEFAULT 0, planned_compactions INT DEFAULT 0, emergency_compactions INT DEFAULT 0, updated_at INT DEFAULT 0);
CREATE TABLE watchdog_ring(conversation_id TEXT, seq INTEGER PRIMARY KEY AUTOINCREMENT, tool_call_id TEXT DEFAULT '', tool TEXT, arg_hash TEXT, is_error INT DEFAULT 0, ts INT, target_path TEXT DEFAULT '', turn_num INT DEFAULT 0, completed INT DEFAULT 0, ts_ms INT DEFAULT 0);
CREATE TABLE git_cochange_files(project TEXT NOT NULL, file TEXT NOT NULL, commits INT NOT NULL, last_commit_ts INT NOT NULL, PRIMARY KEY(project, file));
CREATE TABLE git_cochange(project TEXT NOT NULL, file_a TEXT NOT NULL, file_b TEXT NOT NULL, co_commits INT NOT NULL, last_commit_ts INT NOT NULL, PRIMARY KEY(project, file_a, file_b));
`
	if _, err := db.Exec(schema); err != nil {
		_ = db.Close()
		t.Fatalf("init impact test schema: %v", err)
	}
	st := &Store{
		SQLDB:   db,
		Path:    dbPath,
		CloseFn: func() error { return nil },
	}
	t.Cleanup(func() { _ = db.Close() })
	return st, dbPath
}

func makeImpactGitRepo(t *testing.T, files map[string]string) string {
	t.Helper()
	repo := t.TempDir()
	runRehydrateTestGit(t, repo, "init", "-q")
	if err := os.WriteFile(filepath.Join(repo, ".gitignore"), []byte(".agents/scratch/\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	args := []string{"add", ".gitignore"}
	for rel, content := range files {
		abs := filepath.Join(repo, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(abs, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		args = append(args, rel)
	}
	runRehydrateTestGit(t, repo, args...)
	runRehydrateTestGit(t, repo, "commit", "-qm", "init")
	return repo
}

func seedImpactGraphRows(t *testing.T, db *sql.DB, root string) {
	t.Helper()
	stmts := []struct {
		q    string
		args []any
	}{
		{`INSERT INTO files(project, path, oid, state) VALUES (?, 'api/handler.go', 'oid-handler', 'tracked')`, []any{root}},
		{`INSERT INTO files(project, path, oid, state) VALUES (?, 'docs/openapi.yaml', 'oid-openapi', 'tracked')`, []any{root}},
		{`INSERT INTO files(project, path, oid, state) VALUES (?, 'web/client.ts', 'oid-client', 'tracked')`, []any{root}},
		{`INSERT INTO files(project, path, oid, state) VALUES (?, 'cmd/server.go', 'oid-server', 'tracked')`, []any{root}},
		{`INSERT INTO files(project, path, oid, state) VALUES (?, 'isolated.go', 'oid-isolated', 'tracked')`, []any{root}},
		{`INSERT INTO refs(oid, line, target) VALUES ('oid-handler', 1, 'SPEC-api-users')`, nil},
		{`INSERT INTO symbols(oid, name, recv, kind, pkg, start_line, end_line, sig, exported, body_hash) VALUES ('oid-handler', 'HandleUsers', '', 'func', 'api', 3, 10, 'func HandleUsers()', 1, 'h1')`, nil},
		{`INSERT INTO sym_refs(oid, from_sym, to_pkg, to_name, kind, confidence, weight, line) VALUES ('oid-handler', 'HandleUsers', 'route', 'GET:/api/users/{param}', 'boundary_def', 'EXTRACTED', 1.0, 4)`, nil},
		{`INSERT INTO sym_refs(oid, from_sym, to_pkg, to_name, kind, confidence, weight, line) VALUES ('oid-openapi', '<openapi>', 'route', 'GET:/api/users/{param}', 'doc_ref', 'EXTRACTED', 0.85, 8)`, nil},
		{`INSERT INTO sym_refs(oid, from_sym, to_pkg, to_name, kind, confidence, weight, line) VALUES ('oid-client', 'fetchUser', 'route', 'ANY:/api/users/{param}', 'boundary_ref', 'EXTRACTED', 0.90, 12)`, nil},
		{`INSERT INTO sym_refs(oid, from_sym, to_pkg, to_name, kind, confidence, weight, line) VALUES ('oid-server', 'main', 'api', 'HandleUsers', 'call', 'EXTRACTED', 1.0, 9)`, nil},
		{`INSERT INTO git_cochange_files(project, file, commits, last_commit_ts) VALUES (?, 'api/handler.go', 5, 1700000000)`, []any{root}},
		{`INSERT INTO git_cochange(project, file_a, file_b, co_commits, last_commit_ts) VALUES (?, 'api/handler.go', 'api/types.go', 4, 1700000000)`, []any{root}},
		{`INSERT INTO git_cochange(project, file_a, file_b, co_commits, last_commit_ts) VALUES (?, 'api/handler.go', '.env.production', 5, 1700000000)`, []any{root}},
		{`INSERT INTO git_cochange(project, file_a, file_b, co_commits, last_commit_ts) VALUES (?, 'api/handler.go', '.agents/scratch/tmp.md', 5, 1700000000)`, []any{root}},
		{`INSERT INTO git_cochange(project, file_a, file_b, co_commits, last_commit_ts) VALUES (?, 'api/handler.go', 'low_prob.go', 2, 1700000000)`, []any{root}},
		{`INSERT INTO session_meta(conversation_id, generation_id, last_transcript_bytes, turn_count, est_tokens, updated_at) VALUES ('conv-imp', 0, 0, 1, 0, 1700000000)`, nil},
	}
	for _, st := range stmts {
		if _, err := db.Exec(st.q, st.args...); err != nil {
			t.Fatalf("seed %q: %v", st.q, err)
		}
	}
}

func testImpactHookDeadline() time.Duration {
	if hookImpactDefaultBudget < 200*time.Millisecond {
		return 2 * time.Second
	}
	return 0 // keep race-scaled hookImpactDefaultBudget (1s)
}

func decodeDecision(t *testing.T, raw []byte) HookDecisionOutput {
	t.Helper()
	var dec HookDecisionOutput
	if err := json.Unmarshal(bytes.TrimSpace(raw), &dec); err != nil {
		t.Fatalf("decode decision %q: %v", string(raw), err)
	}
	return dec
}

func TestPreToolImpactCapsule(t *testing.T) {
	t.Parallel()
	if got := hookImpactBudgetFor(200 * time.Millisecond); got != 20*time.Millisecond {
		t.Fatalf("hookImpactBudgetFor(200ms) = %v, want 20ms", got)
	}

	repo := makeImpactGitRepo(t, map[string]string{
		"api/handler.go":    "package api\nfunc HandleUsers() {}\n",
		"docs/openapi.yaml": "openapi: 3.0.0\n",
		"web/client.ts":     "export function fetchUser() {}\n",
		"cmd/server.go":     "package main\nfunc main() {}\n",
		"isolated.go":       "package main\nfunc lone() {}\n",
	})
	st, dbPath := openImpactTestStore(t, repo)
	seedImpactGraphRows(t, st.SQLDB, repo)

	// Seed PreInvocationSentinel at -3 to verify impact dedup never collides with it.
	if _, err := st.SQLDB.Exec(
		`INSERT INTO read_ledger(conversation_id, generation_id, resolved_path, start_line, end_line, sha256, turn_num, hit_count, updated_at) VALUES ('conv-imp', 0, ?, -3, -3, 'prompt-hash', 1, 1, 1700000000)`,
		PreInvocationSentinel,
	); err != nil {
		t.Fatal(err)
	}

	openCalls := 0
	handlerAbs := filepath.Join(repo, "api", "handler.go")
	baseDeps := func() Deps {
		return Deps{
			Now:       func() time.Time { return time.Unix(1700000100, 0) },
			ProjectDB: func(string) string { return dbPath },
			OpenLedgerStore: func(string) (*Store, string, error) {
				openCalls++
				return st, repo, nil
			},
			CheckPreWriteHashWithEdit: func(_, _, _, _, target string, _ map[string]any) (readledger.ReadDecision, error) {
				return readledger.ReadDecision{Allowed: true, ResolvedPath: readledger.CanonicalizePath(repo, target)}, nil
			},
		}
	}

	inEdit := func(path string) HookInput {
		return HookInput{
			ConversationID: "conv-imp",
			WorkspacePaths: []string{repo},
			ToolCall:       HookToolCall{Name: "edit_file", Args: map[string]any{"Path": path}},
		}
	}

	home := t.TempDir()
	opts := Options{Home: home, Dir: repo, HookDeadline: testImpactHookDeadline()}

	// 1. First edit emits redacted <= 400 B [IMPACT] reusing wdSt (0 extra DB opens).
	var out bytes.Buffer
	if err := handlePreToolWriteCtx(context.Background(), baseDeps(), opts, repo, watchdogPreState{}, st, repo, inEdit(handlerAbs), &out); err != nil {
		t.Fatalf("handlePreToolWriteCtx #1: %v", err)
	}
	dec1 := decodeDecision(t, out.Bytes())
	if dec1.Decision != "allow" || !strings.HasPrefix(dec1.Reason, "[IMPACT] ") {
		t.Fatalf("first edit decision = %+v, want allow with [IMPACT]", dec1)
	}
	if len(dec1.Reason) > hookImpactMaxBytes || !utf8.ValidString(dec1.Reason) || strings.ContainsAny(dec1.Reason, "\r\n") {
		t.Fatalf("invalid [IMPACT] bounds/line: len=%d reason=%q", len(dec1.Reason), dec1.Reason)
	}
	for _, want := range []string{"docs/openapi.yaml", "SPEC-api-users", "web/client.ts", "cmd/server.go", "api/types.go (80%)"} {
		if !strings.Contains(dec1.Reason, want) {
			t.Errorf("[IMPACT] missing %q in %q", want, dec1.Reason)
		}
	}
	for _, forbid := range []string{".env.production", ".agents/scratch", "low_prob.go"} {
		if strings.Contains(dec1.Reason, forbid) {
			t.Errorf("[IMPACT] leaked excluded/low-prob peer %q in %q", forbid, dec1.Reason)
		}
	}
	if openCalls != 0 {
		t.Errorf("PreToolUse opened extra SQLite handle: openCalls=%d, want 0", openCalls)
	}

	// Verify PreInvocationSentinel row remained untouched.
	var preHash string
	if err := st.SQLDB.QueryRow(`SELECT sha256 FROM read_ledger WHERE conversation_id = 'conv-imp' AND resolved_path = ? AND start_line = -3`, PreInvocationSentinel).Scan(&preHash); err != nil || preHash != "prompt-hash" {
		t.Fatalf("PreInvocationSentinel disturbed: sha=%q err=%v", preHash, err)
	}

	// 2. Repeat edit in same generation is silent.
	out.Reset()
	if err := handlePreToolWriteCtx(context.Background(), baseDeps(), opts, repo, watchdogPreState{}, st, repo, inEdit(handlerAbs), &out); err != nil {
		t.Fatalf("handlePreToolWriteCtx #2: %v", err)
	}
	if dec2 := decodeDecision(t, out.Bytes()); dec2.Decision != "allow" || dec2.Reason != "" {
		t.Fatalf("repeat edit = %+v, want silent allow", dec2)
	}

	// 3. After compaction increments generation_id, [IMPACT] fires once again.
	if _, err := st.SQLDB.Exec(`UPDATE session_meta SET generation_id = 1 WHERE conversation_id = 'conv-imp'`); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := handlePreToolWriteCtx(context.Background(), baseDeps(), opts, repo, watchdogPreState{}, st, repo, inEdit(handlerAbs), &out); err != nil {
		t.Fatalf("handlePreToolWriteCtx gen1: %v", err)
	}
	if decGen := decodeDecision(t, out.Bytes()); decGen.Decision != "allow" || !strings.HasPrefix(decGen.Reason, "[IMPACT] ") {
		t.Fatalf("post-compaction edit = %+v, want [IMPACT]", decGen)
	}

	// 4. Nil wdSt -> silent allow, zero opens.
	if _, err := st.SQLDB.Exec(`UPDATE session_meta SET generation_id = 2 WHERE conversation_id = 'conv-imp'`); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := handlePreToolWriteCtx(context.Background(), baseDeps(), opts, repo, watchdogPreState{}, nil, repo, inEdit(handlerAbs), &out); err != nil {
		t.Fatalf("handlePreToolWriteCtx nil wdSt: %v", err)
	}
	if decNil := decodeDecision(t, out.Bytes()); decNil.Decision != "allow" || decNil.Reason != "" {
		t.Fatalf("nil wdSt = %+v, want silent allow", decNil)
	}

	// 5. Cross-repo wdSt -> silent allow.
	otherRepo := makeImpactGitRepo(t, map[string]string{"other.go": "package o\n"})
	out.Reset()
	if err := handlePreToolWriteCtx(context.Background(), baseDeps(), opts, repo, watchdogPreState{}, st, otherRepo, inEdit(handlerAbs), &out); err != nil {
		t.Fatalf("handlePreToolWriteCtx cross-repo: %v", err)
	}
	if decCross := decodeDecision(t, out.Bytes()); decCross.Decision != "allow" || decCross.Reason != "" {
		t.Fatalf("cross-repo wdSt = %+v, want silent allow", decCross)
	}

	// 6. Prior MarkPreWriteInLedger allow reason is preserved without being overwritten.
	dPrior := baseDeps()
	dPrior.MarkPreWriteInLedger = func(string, string, string) error { return errors.New("ledger busy") }
	out.Reset()
	if err := handlePreToolWriteCtx(context.Background(), dPrior, opts, repo, watchdogPreState{}, st, repo, inEdit(handlerAbs), &out); err != nil {
		t.Fatalf("handlePreToolWriteCtx prior allow: %v", err)
	}
	if decPrior := decodeDecision(t, out.Bytes()); decPrior.Decision != "allow" || !strings.Contains(decPrior.Reason, "pre-write ledger unavailable") || strings.Contains(decPrior.Reason, "[IMPACT]") {
		t.Fatalf("prior allow reason = %+v, want preserved ledger warning only", decPrior)
	}

	// 6b. Non-empty dec.Reason from CheckPreWriteHashWithEdit is also preserved untouched.
	dDecReason := baseDeps()
	dDecReason.CheckPreWriteHashWithEdit = func(_, _, _, _, target string, _ map[string]any) (readledger.ReadDecision, error) {
		return readledger.ReadDecision{Allowed: true, Reason: "[PRIOR_ALLOW] keep me", ResolvedPath: readledger.CanonicalizePath(repo, target)}, nil
	}
	out.Reset()
	if err := handlePreToolWriteCtx(context.Background(), dDecReason, opts, repo, watchdogPreState{}, st, repo, inEdit(handlerAbs), &out); err != nil {
		t.Fatalf("handlePreToolWriteCtx prior dec.Reason: %v", err)
	}
	if decKeep := decodeDecision(t, out.Bytes()); decKeep.Decision != "allow" || decKeep.Reason != "[PRIOR_ALLOW] keep me" {
		t.Fatalf("prior dec.Reason = %+v, want preserved [PRIOR_ALLOW]", decKeep)
	}

	// 7. Isolated file with zero non-trivial edges stays silent.
	out.Reset()
	isoAbs := filepath.Join(repo, "isolated.go")
	if err := handlePreToolWriteCtx(context.Background(), baseDeps(), opts, repo, watchdogPreState{}, st, repo, inEdit(isoAbs), &out); err != nil {
		t.Fatalf("handlePreToolWriteCtx isolated: %v", err)
	}
	if decIso := decodeDecision(t, out.Bytes()); decIso.Decision != "allow" || decIso.Reason != "" {
		t.Fatalf("isolated file = %+v, want silent allow", decIso)
	}

	// 8. Secret redaction (including straddling the 400 B truncation boundary), control-char stripping, and <= 400 B clamping.
	fakeTok := strings.Join([]string{"ghp", strings.Repeat("0", 36)}, "_")
	secretRoute := "GET:/api/token/" + strings.Repeat("a", 345) + "/" + fakeTok + "\n\x1b[31m" + strings.Repeat("x", 60)
	for _, stmt := range []struct {
		q    string
		args []any
	}{
		{`INSERT INTO files(project, path, oid, state) VALUES (?, 'api/secret_route.go', 'oid-sec', 'tracked')`, []any{repo}},
		{`INSERT INTO files(project, path, oid, state) VALUES (?, 'docs/secret_api.md', 'oid-sec-doc', 'tracked')`, []any{repo}},
		{`INSERT INTO sym_refs(oid, from_sym, to_pkg, to_name, kind, confidence, weight, line) VALUES ('oid-sec', 'Fn', 'route', ?, 'boundary_def', 'EXTRACTED', 1.0, 1)`, []any{secretRoute}},
		{`INSERT INTO sym_refs(oid, from_sym, to_pkg, to_name, kind, confidence, weight, line) VALUES ('oid-sec-doc', '<md>', 'route', ?, 'doc_ref', 'EXTRACTED', 0.85, 1)`, []any{secretRoute}},
	} {
		if _, err := st.SQLDB.Exec(stmt.q, stmt.args...); err != nil {
			t.Fatal(err)
		}
	}
	out.Reset()
	secAbs := filepath.Join(repo, "api", "secret_route.go")
	if err := handlePreToolWriteCtx(context.Background(), baseDeps(), opts, repo, watchdogPreState{}, st, repo, inEdit(secAbs), &out); err != nil {
		t.Fatalf("handlePreToolWriteCtx secret route: %v", err)
	}
	decSec := decodeDecision(t, out.Bytes())
	if decSec.Decision != "allow" || !strings.HasPrefix(decSec.Reason, "[IMPACT] ") {
		t.Fatalf("secret route decision = %+v, want [IMPACT]", decSec)
	}
	if len(decSec.Reason) > hookImpactMaxBytes || !utf8.ValidString(decSec.Reason) {
		t.Fatalf("secret route exceeded %d bytes or invalid UTF-8: len=%d", hookImpactMaxBytes, len(decSec.Reason))
	}
	if strings.Contains(decSec.Reason, fakeTok[:12]) || strings.ContainsAny(decSec.Reason, "\r\n\x1b") {
		t.Fatalf("secret prefix/control chars leaked across 400 B boundary in [IMPACT]: %q", decSec.Reason)
	}

	// 9. ANY: route wildcard safety (underscore/percent decoys cannot evict real peer before LIMIT 32)
	// and unexported symbol visibility isolation across packages and doc_ref.
	for _, stmt := range []struct {
		q    string
		args []any
	}{
		{`INSERT INTO files(project, path, oid, state) VALUES (?, 'api/wild.go', 'oid-wild', 'tracked')`, []any{repo}},
		{`INSERT INTO files(project, path, oid, state) VALUES (?, 'docs/wild_real.md', 'oid-wild-real', 'tracked')`, []any{repo}},
		{`INSERT INTO files(project, path, oid, state) VALUES (?, 'other/caller.go', 'oid-other-caller', 'tracked')`, []any{repo}},
		{`INSERT INTO sym_refs(oid, from_sym, to_pkg, to_name, kind, confidence, weight, line) VALUES ('oid-wild', 'Wild', 'route', 'ANY:/api/user_profile', 'boundary_def', 'EXTRACTED', 1.0, 1)`, nil},
		{`INSERT INTO sym_refs(oid, from_sym, to_pkg, to_name, kind, confidence, weight, line) VALUES ('oid-wild-real', '<md>', 'route', 'GET:/api/user_profile', 'doc_ref', 'EXTRACTED', 0.85, 1)`, nil},
		{`INSERT INTO symbols(oid, name, recv, kind, pkg, start_line, end_line, sig, exported, body_hash) VALUES ('oid-wild', 'privateHelper', '', 'func', 'api', 1, 5, 'func privateHelper()', 0, 'h2')`, nil},
		{`INSERT INTO sym_refs(oid, from_sym, to_pkg, to_name, kind, confidence, weight, line) VALUES ('oid-other-caller', 'Call', 'api', 'privateHelper', 'call', 'EXTRACTED', 1.0, 2)`, nil},
		{`INSERT INTO sym_refs(oid, from_sym, to_pkg, to_name, kind, confidence, weight, line) VALUES ('oid-other-caller', '<md>', 'symbol', 'privateHelper', 'doc_ref', 'EXTRACTED', 0.85, 3)`, nil},
	} {
		if _, err := st.SQLDB.Exec(stmt.q, stmt.args...); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 35; i++ {
		oid := fmt.Sprintf("oid-decoy-%02d", i)
		p := fmt.Sprintf("docs/a_decoy_%02d.md", i)
		if _, err := st.SQLDB.Exec(`INSERT INTO files(project, path, oid, state) VALUES (?, ?, ?, 'tracked')`, repo, p, oid); err != nil {
			t.Fatal(err)
		}
		if _, err := st.SQLDB.Exec(`INSERT INTO sym_refs(oid, from_sym, to_pkg, to_name, kind, confidence, weight, line) VALUES (?, '<md>', 'route', 'GET:/api/userXprofile', 'doc_ref', 'EXTRACTED', 0.85, 1)`, oid); err != nil {
			t.Fatal(err)
		}
	}
	out.Reset()
	wildAbs := filepath.Join(repo, "api", "wild.go")
	if err := handlePreToolWriteCtx(context.Background(), baseDeps(), opts, repo, watchdogPreState{}, st, repo, inEdit(wildAbs), &out); err != nil {
		t.Fatalf("handlePreToolWriteCtx wild: %v", err)
	}
	decWild := decodeDecision(t, out.Bytes())
	if decWild.Decision != "allow" || !strings.Contains(decWild.Reason, "docs/wild_real.md") {
		t.Fatalf("wild route = %+v, want docs/wild_real.md surviving 35 underscore decoys", decWild)
	}
	if strings.Contains(decWild.Reason, "other/caller.go") {
		t.Fatalf("unexported privateHelper leaked cross-package caller/doc_ref: %q", decWild.Reason)
	}

	// 10. Cancelled context fails open silently.
	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if got := evaluatePreToolImpact(cancelCtx, baseDeps(), 0, st, repo, repo, "conv-imp", handlerAbs); got != "" {
		t.Fatalf("cancelled ctx returned %q, want empty", got)
	}
}

func TestPreToolImpactCrossPackageGoCallers(t *testing.T) {
	t.Parallel()
	files := map[string]string{
		"go.mod":                  "module example.com/app\n\ngo 1.24.4\n",
		"internal/api/handler.go": "package api\n\nfunc HandleUsers() {}\n",
		"root.go":                 "package app\n\nfunc RootHelper() {}\n",
		"cmd/server/main.go":      "package main\n\nimport (\n\t\"example.com/app\"\n\t\"example.com/app/internal/api\"\n)\n\nfunc main() {\n\tapi.HandleUsers()\n\tapp.RootHelper()\n}\n",
		"cmd/other/main.go":       "package main\n\nimport otherapi \"github.com/unrelated/internal/api\"\n\nfunc main() {\n\totherapi.HandleUsers()\n}\n",
	}
	repo := makeImpactGitRepo(t, files)
	st, dbPath := openImpactTestStore(t, repo)
	if _, err := st.SQLDB.Exec(`INSERT INTO session_meta(conversation_id, generation_id, last_transcript_bytes, turn_count, est_tokens, updated_at) VALUES ('conv-go', 0, 0, 1, 0, 1700000000)`); err != nil {
		t.Fatal(err)
	}
	for rel, content := range files {
		if !strings.HasSuffix(rel, ".go") {
			continue
		}
		oid := "oid-" + rel
		if _, err := st.SQLDB.Exec(`INSERT INTO files(project, path, oid, state) VALUES (?, ?, ?, 'tracked')`, repo, rel, oid); err != nil {
			t.Fatal(err)
		}
		syms, refs := symgraph.ExtractSymbolsAndRefsForIndex(rel, content)
		for _, sy := range syms {
			if _, err := st.SQLDB.Exec(`INSERT INTO symbols(oid, name, recv, kind, pkg, start_line, end_line, sig, exported, body_hash) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				oid, sy.Name, sy.Recv, sy.Kind, sy.Pkg, sy.StartLine, sy.EndLine, sy.Sig, sy.Exported, sy.BodyHash); err != nil {
				t.Fatal(err)
			}
		}
		for _, r := range refs {
			if _, err := st.SQLDB.Exec(`INSERT INTO sym_refs(oid, from_sym, to_pkg, to_name, kind, confidence, weight, line) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
				oid, r.FromSym, r.ToPkg, r.ToName, r.Kind, r.Confidence, r.Weight, r.Line); err != nil {
				t.Fatal(err)
			}
		}
	}

	d := Deps{
		Now:       func() time.Time { return time.Unix(1700000100, 0) },
		ProjectDB: func(string) string { return dbPath },
		CheckPreWriteHashWithEdit: func(_, _, _, _, target string, _ map[string]any) (readledger.ReadDecision, error) {
			return readledger.ReadDecision{Allowed: true, ResolvedPath: readledger.CanonicalizePath(repo, target)}, nil
		},
	}
	opts := Options{Home: t.TempDir(), Dir: repo, HookDeadline: testImpactHookDeadline()}
	runEdit := func(rel string) HookDecisionOutput {
		t.Helper()
		var out bytes.Buffer
		in := HookInput{
			ConversationID: "conv-go",
			WorkspacePaths: []string{repo},
			ToolCall:       HookToolCall{Name: "edit_file", Args: map[string]any{"Path": filepath.Join(repo, filepath.FromSlash(rel))}},
		}
		if err := handlePreToolWriteCtx(context.Background(), d, opts, repo, watchdogPreState{}, st, repo, in, &out); err != nil {
			t.Fatalf("handlePreToolWriteCtx(%s): %v", rel, err)
		}
		return decodeDecision(t, out.Bytes())
	}

	// Cross-package Go caller matches internal/api/handler.go, while unrelated third-party import is excluded.
	decSub := runEdit("internal/api/handler.go")
	if decSub.Decision != "allow" || !strings.Contains(decSub.Reason, "callers: cmd/server/main.go") {
		t.Fatalf("subpkg Go edit = %+v, want callers: cmd/server/main.go", decSub)
	}
	if strings.Contains(decSub.Reason, "cmd/other/main.go") {
		t.Fatalf("unrelated 3rd-party Go import matched internal/api/handler.go: %q", decSub.Reason)
	}

	// Root-package "." Go definition matches module-path caller.
	decRoot := runEdit("root.go")
	if decRoot.Decision != "allow" || !strings.Contains(decRoot.Reason, "callers: cmd/server/main.go") {
		t.Fatalf("root-pkg Go edit = %+v, want callers: cmd/server/main.go", decRoot)
	}

	// Repo without go.mod falls back to suffix match on full Go import path.
	noModRepo := makeImpactGitRepo(t, map[string]string{
		"internal/api/handler.go": "package api\n\nfunc HandleUsers() {}\n",
		"cmd/server/main.go":      "package main\n\nimport \"example.com/nomod/internal/api\"\n\nfunc main() { api.HandleUsers() }\n",
	})
	stNoMod, _ := openImpactTestStore(t, noModRepo)
	for rel, content := range map[string]string{
		"internal/api/handler.go": "package api\n\nfunc HandleUsers() {}\n",
		"cmd/server/main.go":      "package main\n\nimport \"example.com/nomod/internal/api\"\n\nfunc main() { api.HandleUsers() }\n",
	} {
		oid := "oid-nomod-" + rel
		if _, err := stNoMod.SQLDB.Exec(`INSERT INTO files(project, path, oid, state) VALUES (?, ?, ?, 'tracked')`, noModRepo, rel, oid); err != nil {
			t.Fatal(err)
		}
		syms, refs := symgraph.ExtractSymbolsAndRefsForIndex(rel, content)
		for _, sy := range syms {
			if _, err := stNoMod.SQLDB.Exec(`INSERT INTO symbols(oid, name, recv, kind, pkg, start_line, end_line, sig, exported, body_hash) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				oid, sy.Name, sy.Recv, sy.Kind, sy.Pkg, sy.StartLine, sy.EndLine, sy.Sig, sy.Exported, sy.BodyHash); err != nil {
				t.Fatal(err)
			}
		}
		for _, r := range refs {
			if _, err := stNoMod.SQLDB.Exec(`INSERT INTO sym_refs(oid, from_sym, to_pkg, to_name, kind, confidence, weight, line) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
				oid, r.FromSym, r.ToPkg, r.ToName, r.Kind, r.Confidence, r.Weight, r.Line); err != nil {
				t.Fatal(err)
			}
		}
	}
	edges, ok := impactQueryFileCtx(context.Background(), stNoMod.SQLDB, noModRepo, "internal/api/handler.go", hookImpactMinGitProb, false)
	if !ok || len(edges.callers) != 1 || edges.callers[0] != "cmd/server/main.go" {
		t.Fatalf("no-go.mod cross-pkg callers = (%+v, ok=%v), want [cmd/server/main.go]", edges.callers, ok)
	}
}

func TestHookImpactBudgetOptionsPropagation(t *testing.T) {
	t.Parallel()
	if got := hookImpactBudgetFor(0); got != hookImpactDefaultBudget {
		t.Fatalf("hookImpactBudgetFor(0) = %v, want %v", got, hookImpactDefaultBudget)
	}
	if got := hookImpactBudgetFor(100 * time.Millisecond); got != 10*time.Millisecond {
		t.Fatalf("hookImpactBudgetFor(100ms) = %v, want 10ms", got)
	}
	if got := hookImpactBudgetFor(200 * time.Millisecond); got != 20*time.Millisecond {
		t.Fatalf("hookImpactBudgetFor(200ms) = %v, want 20ms", got)
	}
	if got := hookImpactBudgetFor(500 * time.Millisecond); got != 50*time.Millisecond {
		t.Fatalf("hookImpactBudgetFor(500ms) = %v, want 50ms", got)
	}
	if got := hookImpactBudgetFor(3 * time.Second); got != 200*time.Millisecond {
		t.Fatalf("hookImpactBudgetFor(3s) = %v, want 200ms", got)
	}

	// Verify Options.HookDeadline actually propagates to query context deadlines
	// in both evaluatePreToolImpact (via handlePreToolWriteCtx) and evaluateStopImpactGap.
	repo := makeImpactGitRepo(t, map[string]string{"api/handler.go": "package api\n"})
	dbFile := filepath.Join(repo, ".agents", "scratch", "search.db")
	if err := os.MkdirAll(filepath.Dir(dbFile), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dbFile, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	var observed []time.Duration
	probeDB := sql.OpenDB(&impactDeadlineProbeConnector{onQuery: func(ctx context.Context) {
		if dl, ok := ctx.Deadline(); ok {
			observed = append(observed, time.Until(dl))
		}
	}})
	t.Cleanup(func() { _ = probeDB.Close() })
	probeSt := &Store{SQLDB: probeDB, CloseFn: func() error { return nil }}
	d := Deps{
		ProjectDB:       func(string) string { return dbFile },
		OpenLedgerStore: func(string) (*Store, string, error) { return probeSt, repo, nil },
		CheckPreWriteHashWithEdit: func(_, _, _, _, target string, _ map[string]any) (readledger.ReadDecision, error) {
			return readledger.ReadDecision{Allowed: true, ResolvedPath: readledger.CanonicalizePath(repo, target)}, nil
		},
	}
	opts := Options{Home: t.TempDir(), Dir: repo, HookDeadline: 1200 * time.Millisecond} // want 120ms budget
	var out bytes.Buffer
	inEdit := HookInput{
		ConversationID: "conv-budget",
		WorkspacePaths: []string{repo},
		ToolCall:       HookToolCall{Name: "edit_file", Args: map[string]any{"Path": filepath.Join(repo, "api", "handler.go")}},
	}
	if err := handlePreToolWriteCtx(context.Background(), d, opts, repo, watchdogPreState{}, probeSt, repo, inEdit, &out); err != nil {
		t.Fatalf("handlePreToolWriteCtx budget probe: %v", err)
	}
	if len(observed) == 0 || observed[0] <= 25*time.Millisecond || observed[0] > 150*time.Millisecond {
		t.Fatalf("PreToolUse observed query budget = %v, want ~120ms from Options.HookDeadline=1200ms", observed)
	}

	observed = nil
	_, _ = evaluateStopImpactGap(context.Background(), d, opts, repo, HookInput{ConversationID: "conv-budget", WorkspacePaths: []string{repo}})
	if len(observed) == 0 || observed[0] <= 25*time.Millisecond || observed[0] > 150*time.Millisecond {
		t.Fatalf("Stop observed query budget = %v, want ~120ms from Options.HookDeadline=1200ms", observed)
	}
}

type impactDeadlineProbeConnector struct{ onQuery func(context.Context) }

func (c *impactDeadlineProbeConnector) Connect(context.Context) (driver.Conn, error) { return c, nil }
func (c *impactDeadlineProbeConnector) Driver() driver.Driver                        { return nil }
func (c *impactDeadlineProbeConnector) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("unused")
}
func (c *impactDeadlineProbeConnector) Close() error              { return nil }
func (c *impactDeadlineProbeConnector) Begin() (driver.Tx, error) { return nil, errors.New("unused") }
func (c *impactDeadlineProbeConnector) QueryContext(ctx context.Context, _ string, _ []driver.NamedValue) (driver.Rows, error) {
	if c.onQuery != nil {
		c.onQuery(ctx)
	}
	return nil, errors.New("probe stop")
}

func TestStopImpactGapAdvisory(t *testing.T) {
	t.Parallel()

	t.Run("non_go_write_emits_continue_and_dedups_via_stamp", func(t *testing.T) {
		t.Parallel()
		repo := makeImpactGitRepo(t, map[string]string{
			"api/routes.ts":     "export const route = '/api/orders'\n",
			"docs/openapi.yaml": "openapi: 3.0.0\n",
			"api/schema.ts":     "export interface Order {}\n",
		})
		st, dbPath := openImpactTestStore(t, repo)
		for _, stmt := range []struct {
			q    string
			args []any
		}{
			{`INSERT INTO files(project, path, oid, state) VALUES (?, 'api/routes.ts', 'oid-ts', 'tracked')`, []any{repo}},
			{`INSERT INTO files(project, path, oid, state) VALUES (?, 'docs/openapi.yaml', 'oid-doc', 'tracked')`, []any{repo}},
			{`INSERT INTO refs(oid, line, target) VALUES ('oid-ts', 1, 'SPEC-orders')`, nil},
			{`INSERT INTO sym_refs(oid, from_sym, to_pkg, to_name, kind, confidence, weight, line) VALUES ('oid-ts', 'getOrders', 'route', 'GET:/api/orders', 'boundary_def', 'EXTRACTED', 1.0, 1)`, nil},
			{`INSERT INTO sym_refs(oid, from_sym, to_pkg, to_name, kind, confidence, weight, line) VALUES ('oid-doc', '<openapi>', 'route', 'GET:/api/orders', 'doc_ref', 'EXTRACTED', 0.85, 2)`, nil},
			{`INSERT INTO git_cochange_files(project, file, commits, last_commit_ts) VALUES (?, 'api/routes.ts', 4, 1700000000)`, []any{repo}},
			{`INSERT INTO git_cochange(project, file_a, file_b, co_commits, last_commit_ts) VALUES (?, 'api/routes.ts', 'api/schema.ts', 3, 1700000000)`, []any{repo}},
			{`INSERT INTO git_cochange(project, file_a, file_b, co_commits, last_commit_ts) VALUES (?, 'api/routes.ts', 'below_thresh.ts', 2, 1700000000)`, []any{repo}},
			{`INSERT INTO read_ledger(conversation_id, generation_id, resolved_path, start_line, end_line, sha256, turn_num, hit_count, updated_at) VALUES ('conv-stop', 0, ?, -1, -1, '', 1, 1, 1700000010)`, []any{filepath.Join(repo, "api", "routes.ts")}},
		} {
			if _, err := st.SQLDB.Exec(stmt.q, stmt.args...); err != nil {
				t.Fatal(err)
			}
		}

		d := Deps{
			Now:             func() time.Time { return time.Unix(1700000100, 0) },
			ProjectDB:       func(string) string { return dbPath },
			OpenLedgerStore: func(string) (*Store, string, error) { return st, repo, nil },
		}
		opts := Options{
			Home:         t.TempDir(),
			Dir:          repo,
			HookDeadline: testImpactHookDeadline(),
			BrainRefsForDir: func(_, target string) []symgraph.LinkedRecord {
				if target == "api/routes.ts" {
					return []symgraph.LinkedRecord{{ID: "SPEC-brain-orders", Title: "Orders"}}
				}
				return nil
			},
		}
		in := HookInput{ConversationID: "conv-stop", WorkspacePaths: []string{repo}}

		// First Stop emits advisory continue [IMPACT_GAP] and writes distinct impact-gap: entry to stop-nudge.stamp.
		var out bytes.Buffer
		if err := handleStopHook(context.Background(), d, opts, repo, in, &out); err != nil {
			t.Fatalf("handleStopHook #1: %v", err)
		}
		dec1 := decodeDecision(t, out.Bytes())
		if dec1.Decision != "continue" || !strings.HasPrefix(dec1.Reason, "[IMPACT_GAP] ") {
			t.Fatalf("Stop #1 = %+v, want continue [IMPACT_GAP]", dec1)
		}
		if len(dec1.Reason) > hookImpactMaxBytes || !utf8.ValidString(dec1.Reason) {
			t.Fatalf("Stop [IMPACT_GAP] invalid bounds: len=%d", len(dec1.Reason))
		}
		for _, want := range []string{"docs/openapi.yaml", "SPEC-orders", "api/schema.ts (75%)"} {
			if !strings.Contains(dec1.Reason, want) {
				t.Errorf("Stop [IMPACT_GAP] missing %q in %q", want, dec1.Reason)
			}
		}
		if strings.Contains(dec1.Reason, "below_thresh.ts") {
			t.Errorf("Stop [IMPACT_GAP] leaked below-threshold peer: %q", dec1.Reason)
		}
		entries := readStopNudgeEntries(filepath.Join(repo, filepath.FromSlash(stopNudgeStampRel)))
		if len(entries) != 1 || entries[0].ConversationID != "conv-stop" || !strings.HasPrefix(entries[0].Key, "impact-gap:") {
			t.Fatalf("stop-nudge.stamp entries = %+v, want single impact-gap:<hash> entry", entries)
		}

		// Repeat Stop on unchanged tree is deduplicated (silent allow).
		out.Reset()
		if err := handleStopHook(context.Background(), d, opts, repo, in, &out); err != nil {
			t.Fatalf("handleStopHook #2: %v", err)
		}
		if dec2 := decodeDecision(t, out.Bytes()); dec2.Decision != "allow" || dec2.Reason != "" {
			t.Fatalf("Stop #2 = %+v, want silent allow", dec2)
		}

		// Modifying the edited file changes treeHash and allows one new advisory.
		if err := os.WriteFile(filepath.Join(repo, "api", "routes.ts"), []byte("export const route = '/api/orders/v2'\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		out.Reset()
		if err := handleStopHook(context.Background(), d, opts, repo, in, &out); err != nil {
			t.Fatalf("handleStopHook #3: %v", err)
		}
		if dec3 := decodeDecision(t, out.Bytes()); dec3.Decision != "continue" || !strings.HasPrefix(dec3.Reason, "[IMPACT_GAP] ") {
			t.Fatalf("Stop #3 after file edit = %+v, want continue [IMPACT_GAP]", dec3)
		}

		// Visiting all linked docs/specs/co-change peers suppresses [IMPACT_GAP].
		if err := os.WriteFile(filepath.Join(repo, "api", "routes.ts"), []byte("export const route = '/api/orders/v3'\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		for _, vis := range []string{
			filepath.Join(repo, "docs", "openapi.yaml"),
			filepath.Join(repo, "api", "schema.ts"),
			filepath.Join(repo, ".agents", "scratch", "agents", "records", "SPEC-orders.md"),
			"SPEC-brain-orders",
		} {
			if _, err := st.SQLDB.Exec(
				`INSERT OR IGNORE INTO read_ledger(conversation_id, generation_id, resolved_path, start_line, end_line, sha256, turn_num, hit_count, updated_at) VALUES ('conv-stop', 0, ?, 1, 20, 'sha', 2, 1, 1700000050)`,
				vis,
			); err != nil {
				t.Fatal(err)
			}
		}
		out.Reset()
		if err := handleStopHook(context.Background(), d, opts, repo, in, &out); err != nil {
			t.Fatalf("handleStopHook visited: %v", err)
		}
		if decVis := decodeDecision(t, out.Bytes()); decVis.Decision != "allow" || decVis.Reason != "" {
			t.Fatalf("Stop after visiting all peers = %+v, want silent allow", decVis)
		}
	})

	t.Run("verify_nudge_takes_precedence_over_impact_gap", func(t *testing.T) {
		t.Parallel()
		repo := makeImpactGitRepo(t, map[string]string{
			"api/handler.go":    "package api\nfunc HandleUsers() {}\n",
			"docs/openapi.yaml": "openapi: 3.0.0\n",
		})
		st, dbPath := openImpactTestStore(t, repo)
		seedImpactGraphRows(t, st.SQLDB, repo)
		// Dirty the Go file without writing verify.stamp.
		if err := os.WriteFile(filepath.Join(repo, "api", "handler.go"), []byte("package api\nfunc HandleUsers() { /* changed */ }\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := st.SQLDB.Exec(
			`INSERT INTO read_ledger(conversation_id, generation_id, resolved_path, start_line, end_line, sha256, turn_num, hit_count, updated_at) VALUES ('conv-imp', 0, ?, -1, -1, '', 1, 1, 1700000010)`,
			filepath.Join(repo, "api", "handler.go"),
		); err != nil {
			t.Fatal(err)
		}
		d := Deps{
			Now:             func() time.Time { return time.Unix(1700000100, 0) },
			ProjectDB:       func(string) string { return dbPath },
			OpenLedgerStore: func(string) (*Store, string, error) { return st, repo, nil },
		}
		opts := Options{Home: t.TempDir(), Dir: repo, HookDeadline: testImpactHookDeadline()}
		in := HookInput{ConversationID: "conv-imp", WorkspacePaths: []string{repo}}

		var out bytes.Buffer
		if err := handleStopHook(context.Background(), d, opts, repo, in, &out); err != nil {
			t.Fatalf("handleStopHook verify precedence: %v", err)
		}
		dec := decodeDecision(t, out.Bytes())
		if dec.Decision != "continue" || !strings.HasPrefix(dec.Reason, "[VERIFY_STAMP]") {
			t.Fatalf("expected [VERIFY_STAMP] precedence, got %+v", dec)
		}
		if entries := readStopNudgeEntries(filepath.Join(repo, filepath.FromSlash(stopNudgeStampRel))); len(entries) != 0 {
			t.Fatalf("impact-gap stamp written when verify-nudge fired: %+v", entries)
		}

		// Once verify.stamp matches the dirty Go tree, [IMPACT_GAP] fires on next Stop.
		treeState, err := guard.ComputeGoTreeState(repo, ReadGitBranchReftable)
		if err != nil {
			t.Fatalf("ComputeGoTreeState: %v", err)
		}
		stampBytes, err := json.Marshal(trail.VerifyStamp{
			TreeSHA256: treeState.TreeSHA256,
			Branch:     treeState.Branch,
			UpdatedAt:  time.Unix(1700000100, 0).UTC().Format(time.RFC3339),
		})
		if err != nil {
			t.Fatalf("marshal verify stamp: %v", err)
		}
		if err := WriteScratchStampAtomic(filepath.Join(repo, filepath.FromSlash(VerifyStampRelPath)), append(stampBytes, '\n')); err != nil {
			t.Fatalf("write verify stamp: %v", err)
		}
		out.Reset()
		if err := handleStopHook(context.Background(), d, opts, repo, in, &out); err != nil {
			t.Fatalf("handleStopHook after verify stamp: %v", err)
		}
		dec2 := decodeDecision(t, out.Bytes())
		if dec2.Decision != "continue" || !strings.HasPrefix(dec2.Reason, "[IMPACT_GAP] ") {
			t.Fatalf("expected [IMPACT_GAP] once verify stamp matches, got %+v", dec2)
		}
	})

	t.Run("skipped_for_read_only_roles", func(t *testing.T) {
		t.Parallel()
		repo := makeImpactGitRepo(t, map[string]string{
			"api/routes.ts":     "export const route = '/api/orders'\n",
			"docs/openapi.yaml": "openapi: 3.0.0\n",
		})
		st, dbPath := openImpactTestStore(t, repo)
		for _, stmt := range []struct {
			q    string
			args []any
		}{
			{`INSERT INTO files(project, path, oid, state) VALUES (?, 'api/routes.ts', 'oid-ts', 'tracked')`, []any{repo}},
			{`INSERT INTO files(project, path, oid, state) VALUES (?, 'docs/openapi.yaml', 'oid-doc', 'tracked')`, []any{repo}},
			{`INSERT INTO sym_refs(oid, from_sym, to_pkg, to_name, kind, confidence, weight, line) VALUES ('oid-ts', 'getOrders', 'route', 'GET:/api/orders', 'boundary_def', 'EXTRACTED', 1.0, 1)`, nil},
			{`INSERT INTO sym_refs(oid, from_sym, to_pkg, to_name, kind, confidence, weight, line) VALUES ('oid-doc', '<openapi>', 'route', 'GET:/api/orders', 'doc_ref', 'EXTRACTED', 0.85, 2)`, nil},
			{`INSERT INTO read_ledger(conversation_id, generation_id, resolved_path, start_line, end_line, sha256, turn_num, hit_count, updated_at) VALUES ('conv-ro', 0, ?, -1, -1, '', 1, 1, 1700000010)`, []any{filepath.Join(repo, "api", "routes.ts")}},
		} {
			if _, err := st.SQLDB.Exec(stmt.q, stmt.args...); err != nil {
				t.Fatal(err)
			}
		}
		d := Deps{
			Now:             func() time.Time { return time.Unix(1700000100, 0) },
			ProjectDB:       func(string) string { return dbPath },
			OpenLedgerStore: func(string) (*Store, string, error) { return st, repo, nil },
		}
		opts := Options{Home: t.TempDir(), Dir: repo, HookDeadline: testImpactHookDeadline()}
		in := HookInput{ConversationID: "conv-ro", WorkspacePaths: []string{repo}}

		for _, role := range []string{"explorer", "reviewer", "security", "verifier", "dreamer", "reviewer-1"} {
			ctx := withHookSubagentMeta(context.Background(), hookSubagentMeta{AgentName: role})
			if ok, reason := evaluateStopImpactGap(ctx, d, opts, repo, in); ok || reason != "" {
				t.Errorf("ctx role %q got (%v, %q), want (false, empty)", role, ok, reason)
			}
		}
		// DB session_meta.agent_role also skips read-only roles when ctx meta is empty.
		if _, err := st.SQLDB.Exec(`INSERT INTO session_meta(conversation_id, generation_id, last_transcript_bytes, turn_count, est_tokens, agent_role, updated_at) VALUES ('conv-ro', 0, 0, 1, 0, 'security', 1700000010)`); err != nil {
			t.Fatal(err)
		}
		if ok, reason := evaluateStopImpactGap(context.Background(), d, opts, repo, in); ok || reason != "" {
			t.Errorf("DB role security got (%v, %q), want (false, empty)", ok, reason)
		}
		if fmt.Sprintf("%d", len(readStopNudgeEntries(filepath.Join(repo, filepath.FromSlash(stopNudgeStampRel))))) != "0" {
			t.Fatalf("read-only role wrote stop-nudge.stamp")
		}
	})

	t.Run("parenthesized_doc_visited_and_packed_refs_tree_hash", func(t *testing.T) {
		t.Parallel()
		visited := map[string]bool{"docs/api (v2).md": true}
		if !stopImpactDocVisited("docs/api (v2).md (route:GET:/x)", visited) {
			t.Fatalf("stopImpactDocVisited failed on parenthesized filename")
		}
		repo := makeImpactGitRepo(t, map[string]string{"api/a.ts": "export const a = 1\n"})
		h1 := stopImpactTreeHash(repo, []string{"api/a.ts"})
		runRehydrateTestGit(t, repo, "pack-refs", "--all")
		hPacked := stopImpactTreeHash(repo, []string{"api/a.ts"})
		if h1 != hPacked {
			t.Fatalf("packed-refs hash mismatch: loose=%s packed=%s", h1, hPacked)
		}
		// Confined HEAD ref: non-refs/ target (e.g. ref: config) is ignored without crashing or reading outside refs/.
		gitDir := guard.ResolveGitWorktreeDir(repo)
		if err := os.WriteFile(filepath.Join(gitDir, "HEAD"), []byte("ref: config\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if hBad := stopImpactTreeHash(repo, []string{"api/a.ts"}); hBad == "" {
			t.Fatalf("stopImpactTreeHash returned empty hash on confined non-refs HEAD")
		}
	})

	t.Run("docs_only_query_not_evicted_by_48_code_callers", func(t *testing.T) {
		t.Parallel()
		repo := makeImpactGitRepo(t, map[string]string{"pkg/core.go": "package pkg\nfunc Core() {}\n"})
		st, _ := openImpactTestStore(t, repo)
		if _, err := st.SQLDB.Exec(`INSERT INTO files(project, path, oid, state) VALUES (?, 'pkg/core.go', 'oid-core', 'tracked')`, repo); err != nil {
			t.Fatal(err)
		}
		if _, err := st.SQLDB.Exec(`INSERT INTO symbols(oid, name, kind, pkg, start_line, end_line, sig, exported) VALUES ('oid-core', 'Core', 'func', 'pkg', 2, 2, 'func Core()', 1)`); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 55; i++ {
			p := fmt.Sprintf("a/caller_%02d.go", i)
			oid := fmt.Sprintf("oid-c-%02d", i)
			if _, err := st.SQLDB.Exec(`INSERT INTO files(project, path, oid, state) VALUES (?, ?, ?, 'tracked')`, repo, p, oid); err != nil {
				t.Fatal(err)
			}
			if _, err := st.SQLDB.Exec(`INSERT INTO sym_refs(oid, from_sym, to_pkg, to_name, kind, confidence, weight, line) VALUES (?, 'Use', 'pkg', 'Core', 'call', 'EXTRACTED', 1.0, 3)`, oid); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := st.SQLDB.Exec(`INSERT INTO files(project, path, oid, state) VALUES (?, 'zzz/api.md', 'oid-doc', 'tracked')`, repo); err != nil {
			t.Fatal(err)
		}
		if _, err := st.SQLDB.Exec(`INSERT INTO sym_refs(oid, from_sym, to_pkg, to_name, kind, confidence, weight, line) VALUES ('oid-doc', '<doc>', '', 'Core', 'doc_ref', 'EXTRACTED', 0.85, 1)`); err != nil {
			t.Fatal(err)
		}
		edges, ok := impactQueryFileCtx(context.Background(), st.SQLDB, repo, "pkg/core.go", hookStopGapMinGitProb, true)
		if !ok || len(edges.docs) == 0 || edges.docs[0] != "zzz/api.md" {
			t.Fatalf("docsOnly query with 55 earlier code callers = (%+v, ok=%v), want zzz/api.md", edges, ok)
		}
	})

	t.Run("docs_only_boundary_query_not_evicted_by_32_code_peers", func(t *testing.T) {
		t.Parallel()
		repo := makeImpactGitRepo(t, map[string]string{"pkg/config.go": "package pkg\n"})
		st, _ := openImpactTestStore(t, repo)
		if _, err := st.SQLDB.Exec(`INSERT INTO files(project, path, oid, state) VALUES (?, 'pkg/config.go', 'oid-cfg', 'tracked')`, repo); err != nil {
			t.Fatal(err)
		}
		if _, err := st.SQLDB.Exec(`INSERT INTO sym_refs(oid, from_sym, to_pkg, to_name, kind, confidence, weight, line) VALUES ('oid-cfg', 'Init', 'env', 'APP_MODE', 'boundary_def', 'EXTRACTED', 1.0, 1)`); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 36; i++ {
			p := fmt.Sprintf("a/use_%02d.go", i)
			oid := fmt.Sprintf("oid-b-%02d", i)
			if _, err := st.SQLDB.Exec(`INSERT INTO files(project, path, oid, state) VALUES (?, ?, ?, 'tracked')`, repo, p, oid); err != nil {
				t.Fatal(err)
			}
			if _, err := st.SQLDB.Exec(`INSERT INTO sym_refs(oid, from_sym, to_pkg, to_name, kind, confidence, weight, line) VALUES (?, 'Use', 'env', 'APP_MODE', 'boundary_ref', 'EXTRACTED', 0.9, 2)`, oid); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := st.SQLDB.Exec(`INSERT INTO files(project, path, oid, state) VALUES (?, 'zzz/docs.md', 'oid-bdoc', 'tracked')`, repo); err != nil {
			t.Fatal(err)
		}
		if _, err := st.SQLDB.Exec(`INSERT INTO sym_refs(oid, from_sym, to_pkg, to_name, kind, confidence, weight, line) VALUES ('oid-bdoc', '<md>', 'env', 'APP_MODE', 'doc_ref', 'EXTRACTED', 0.85, 3)`); err != nil {
			t.Fatal(err)
		}
		if _, err := st.SQLDB.Exec(`INSERT INTO files(project, path, oid, state) VALUES (?, 'zzz/config.yaml', 'oid-byaml', 'tracked')`, repo); err != nil {
			t.Fatal(err)
		}
		if _, err := st.SQLDB.Exec(`INSERT INTO sym_refs(oid, from_sym, to_pkg, to_name, kind, confidence, weight, line) VALUES ('oid-byaml', '<yaml>', 'env', 'APP_MODE', 'boundary_ref', 'EXTRACTED', 0.85, 4)`); err != nil {
			t.Fatal(err)
		}
		// Nested secret-shaped JSON/PEM/tfvars peers must be excluded even under docsOnly JSON filtering.
		for idx, sp := range []string{"deploy/sa-key.json", "config/credentials.json", "certs/server.pem", "infra/prod.tfvars", "sub/.env.production"} {
			oid := fmt.Sprintf("oid-sec-%d", idx)
			if _, err := st.SQLDB.Exec(`INSERT INTO files(project, path, oid, state) VALUES (?, ?, ?, 'tracked')`, repo, sp, oid); err != nil {
				t.Fatal(err)
			}
			if _, err := st.SQLDB.Exec(`INSERT INTO sym_refs(oid, from_sym, to_pkg, to_name, kind, confidence, weight, line) VALUES (?, '<sec>', 'env', 'APP_MODE', 'boundary_ref', 'EXTRACTED', 0.9, 5)`, oid); err != nil {
				t.Fatal(err)
			}
		}
		if impactIsSecretPath("config/.env.example") {
			t.Fatalf("config/.env.example should remain allowed")
		}
		edges, ok := impactQueryFileCtx(context.Background(), st.SQLDB, repo, "pkg/config.go", hookStopGapMinGitProb, true)
		if !ok {
			t.Fatalf("impactQueryFileCtx docsOnly boundary failed")
		}
		joined := strings.Join(edges.docs, " | ")
		if !strings.Contains(joined, "zzz/docs.md") || !strings.Contains(joined, "zzz/config.yaml") {
			t.Fatalf("docsOnly boundary peers with 36 earlier code peers = %v, want zzz/docs.md and zzz/config.yaml", edges.docs)
		}
		for _, forbid := range []string{"sa-key.json", "credentials.json", "server.pem", "prod.tfvars", ".env.production"} {
			if strings.Contains(joined, forbid) {
				t.Fatalf("nested secret path %q leaked into docsOnly boundary peers: %v", forbid, edges.docs)
			}
		}
	})

	t.Run("stop_impact_read_root_file_rejects_symlink_and_fifo", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "real"), []byte("ref: refs/heads/main\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if data, ok := stopImpactReadRootFile(dir, "real", 1024); !ok || string(data) != "ref: refs/heads/main\n" {
			t.Fatalf("regular file = (%q, %v), want ok", data, ok)
		}
		if _, ok := stopImpactReadRootFile(dir, "real", 4); ok {
			t.Fatalf("oversized regular file unexpectedly succeeded")
		}
		if err := os.Symlink(filepath.Join(dir, "real"), filepath.Join(dir, "HEAD-link")); err != nil {
			t.Fatal(err)
		}
		if _, ok := stopImpactReadRootFile(dir, "HEAD-link", 1024); ok {
			t.Fatalf("symlink unexpectedly succeeded")
		}
		fifoPath := filepath.Join(dir, "HEAD-fifo")
		if err := syscall.Mkfifo(fifoPath, 0o600); err != nil {
			t.Fatalf("mkfifo: %v", err)
		}
		// Must reject via Lstat before Open without blocking on FIFO.
		done := make(chan bool, 1)
		go func() {
			_, ok := stopImpactReadRootFile(dir, "HEAD-fifo", 1024)
			done <- ok
		}()
		select {
		case ok := <-done:
			if ok {
				t.Fatalf("FIFO unexpectedly succeeded")
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("stopImpactReadRootFile blocked on FIFO instead of rejecting via Lstat")
		}
	})
}
