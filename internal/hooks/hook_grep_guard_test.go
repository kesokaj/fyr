package hooks

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/readledger"
	"github.com/kesokaj/fyr/internal/sqliteutil"
)

func openGrepGuardTestStore(t *testing.T, repoDir string) (*Store, string) {
	t.Helper()
	scratchDir := filepath.Join(repoDir, ".agents", "scratch")
	if err := os.MkdirAll(scratchDir, 0o700); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(scratchDir, "search.db")
	db, err := sql.Open("sqlite", sqliteutil.DSNWithBusyTimeout(dbPath, 5000))
	if err != nil {
		t.Fatal(err)
	}
	schema := `
CREATE TABLE files(project TEXT, path TEXT, oid TEXT, state TEXT, PRIMARY KEY(project, path));
CREATE TABLE chunks(id INTEGER PRIMARY KEY, oid TEXT, line INTEGER, heading TEXT, body TEXT, tokens TEXT);
CREATE VIRTUAL TABLE chunks_fts USING fts5(heading, body, tokens, content='chunks', content_rowid='id', ` + "token" + `ize='porter unicode61');
CREATE TRIGGER chunks_ai AFTER INSERT ON chunks BEGIN INSERT INTO chunks_fts(rowid, heading, body, tokens) VALUES (new.id, new.heading, new.body, new.tokens); END;
CREATE TABLE symbols(oid TEXT, name TEXT, recv TEXT, kind TEXT, pkg TEXT, start_line INT, end_line INT, sig TEXT, exported INT, body_hash TEXT);
CREATE TABLE sym_refs(oid TEXT, from_sym TEXT, to_pkg TEXT, to_name TEXT, kind TEXT, confidence TEXT, weight REAL, line INT);
CREATE TABLE read_ledger(conversation_id TEXT, generation_id INT, resolved_path TEXT, start_line INT, end_line INT, sha256 TEXT, turn_num INT, hit_count INT, updated_at INT, PRIMARY KEY(conversation_id, generation_id, resolved_path, start_line, end_line));
CREATE TABLE read_ledger_stats(conversation_id TEXT, turn_num INT, saved_count INT, updated_at INT, PRIMARY KEY(conversation_id, turn_num));
CREATE TABLE session_meta(conversation_id TEXT PRIMARY KEY, generation_id INT, last_transcript_bytes INT, turn_count INT, est_tokens INT, agent_role TEXT DEFAULT '', agent_name TEXT DEFAULT '', tool_calls INT DEFAULT 0, last_invocation_num INT DEFAULT 0, last_checkpoint_offset INT DEFAULT 0, last_reprimed_generation INT DEFAULT 0, last_actual_tokens INT DEFAULT 0, last_model TEXT DEFAULT '', planned_compact_gen INT DEFAULT -1, planned_compact_at INT DEFAULT 0, planned_compactions INT DEFAULT 0, emergency_compactions INT DEFAULT 0, updated_at INT DEFAULT 0);
`
	if _, err := db.Exec(schema); err != nil {
		_ = db.Close()
		t.Fatalf("init grep guard schema: %v", err)
	}
	st := &Store{
		SQLDB:   db,
		Path:    dbPath,
		CloseFn: func() error { return db.Close() },
		WithImmediateTxFn: func(fn func() error) error {
			tx, err := db.Begin()
			if err != nil {
				return err
			}
			if err := fn(); err != nil {
				_ = tx.Rollback()
				return err
			}
			return tx.Commit()
		},
	}
	t.Cleanup(func() { _ = db.Close() })
	return st, dbPath
}

func seedGrepGuardIndex(t *testing.T, db *sql.DB, repo string) string {
	t.Helper()
	synthVal := strings.Join([]string{"gh", "p_"}, "") + strings.Repeat("Z9aB", 9)
	synthEnvKey := strings.Join([]string{"GITHUB", "TOKEN"}, "_")

	svcSrc := "package sample\n\nfunc ReconcileProjectIndex(root string) error {\n\t// retry backoff jitter loop\n\treturn AlphaHelper(root)\n}\n\nfunc AlphaHelper(root string) error {\n\treturn nil\n}\n\ntype Store struct{}\n\nfunc (s *Store) FlushIndex() error {\n\treturn ReconcileProjectIndex(\".\")\n}\n"
	callerSrc := "package pkg\n\nfunc RunSync() error {\n\t// retry backoff jitter policy\n\treturn ReconcileProjectIndex(\".\")\n}\n"
	var big, largeBody strings.Builder
	big.WriteString("package sample\n\nfunc BigTargetSymbol(x int) int {\n\treturn x + 1\n}\n")
	for i := 6; i <= 450; i++ {
		fmt.Fprintf(&big, "// bigfile padding line %04d %s\n", i, strings.Repeat("p", 44))
	}
	largeBody.WriteString("func HugeHandler() {\n")
	for i := 2; i <= 54; i++ {
		fmt.Fprintf(&largeBody, "\t_ = %d\n", i)
	}
	largeBody.WriteString("}\n")

	if err := os.MkdirAll(filepath.Join(repo, "pkg"), 0o755); err != nil {
		t.Fatal(err)
	}
	for rel, body := range map[string]string{
		"service.go": svcSrc, "pkg/caller.go": callerSrc,
		"bigfile.go": big.String(), "README.md": "# ReconcileProjectIndex docs\n",
	} {
		if err := os.WriteFile(filepath.Join(repo, rel), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	mustExec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatalf("exec %q: %v", q, err)
		}
	}
	// secret.go is deliberately NOT on disk to also prove zero-FS snippet reading from chunks.
	secretBody := "package sample\n\nfunc SecretLoader() string {\n\t" + synthEnvKey + ` := "` + synthVal + "\"\n\t// \x1b[31msecret\x00\u202ereturn\n\treturn \"retry backoff jitter secret\"\n}\n"
	for _, f := range []struct{ path, oid, body, tok string }{
		{"service.go", "oid-svc", svcSrc, svcSrc},
		{"pkg/caller.go", "oid-caller", callerSrc, callerSrc},
		{"bigfile.go", "oid-big", "package sample\n\nfunc BigTargetSymbol(x int) int {\n\treturn x + 1\n}\n", "BigTargetSymbol"},
		{"secret.go", "oid-sec", secretBody, secretBody},
		{"large.go", "oid-large", largeBody.String(), "HugeHandler"},
	} {
		mustExec(`INSERT INTO files(project, path, oid, state) VALUES (?, ?, ?, 'tracked')`, repo, f.path, f.oid)
		mustExec(`INSERT INTO chunks(oid, line, heading, body, tokens) VALUES (?, 1, ?, ?, ?)`, f.oid, f.path, f.body, f.tok)
	}
	secretSig := "func SecretLoader() string // \x1b[31m" + synthEnvKey + "=" + synthVal + "\x00\u202e"
	for _, sy := range []struct {
		oid, name, recv, kind, sig string
		s, e                       int
	}{
		{"oid-svc", "ReconcileProjectIndex", "", "func", "func ReconcileProjectIndex(root string) error", 3, 6},
		{"oid-svc", "AlphaHelper", "", "func", "func AlphaHelper(root string) error", 8, 10},
		{"oid-svc", "FlushIndex", "Store", "method", "func (s *Store) FlushIndex() error", 14, 16},
		{"oid-big", "BigTargetSymbol", "", "func", "func BigTargetSymbol(x int) int", 3, 5},
		{"oid-sec", "SecretLoader", "", "func", secretSig, 3, 7},
		{"oid-large", "HugeHandler", "", "func", "func HugeHandler()", 1, 55},
	} {
		mustExec(`INSERT INTO symbols(oid, name, recv, kind, pkg, start_line, end_line, sig, exported, body_hash) VALUES (?, ?, ?, ?, 'sample', ?, ?, ?, 1, 'h')`, sy.oid, sy.name, sy.recv, sy.kind, sy.s, sy.e, sy.sig)
	}
	for i := 1; i <= 7; i++ {
		oid := fmt.Sprintf("oid-multi-%d", i)
		mustExec(`INSERT INTO files(project, path, oid, state) VALUES (?, ?, ?, 'tracked')`, repo, fmt.Sprintf("pkg/m%d.go", i), oid)
		mustExec(`INSERT INTO symbols(oid, name, recv, kind, pkg, start_line, end_line, sig, exported, body_hash) VALUES (?, 'MultiDefSym', '', 'func', 'pkg', 1, 3, 'func MultiDefSym()', 1, 'hm')`, oid)
		if i <= 5 {
			mustExec(`INSERT INTO sym_refs(oid, from_sym, to_pkg, to_name, kind, confidence, weight, line) VALUES (?, ?, 'pkg', 'ReconcileProjectIndex', 'call', 'EXTRACTED', 0.8, ?)`, oid, fmt.Sprintf("Caller%d", i), 10+i)
		}
	}
	mustExec(`INSERT INTO sym_refs(oid, from_sym, to_pkg, to_name, kind, confidence, weight, line) VALUES ('oid-svc', 'Store.FlushIndex', 'sample', 'ReconcileProjectIndex', 'call', 'EXTRACTED', 1.0, 15)`)
	mustExec(`INSERT INTO sym_refs(oid, from_sym, to_pkg, to_name, kind, confidence, weight, line) VALUES ('oid-caller', 'RunSync', 'sample', 'ReconcileProjectIndex', 'call', 'EXTRACTED', 1.0, 5)`)
	return synthVal
}

func TestPreToolUseGrepGuard(t *testing.T) {
	t.Parallel()
	repo := makePhase1GitRepo(t)
	st, dbPath := openGrepGuardTestStore(t, repo)
	synthVal := seedGrepGuardIndex(t, st.SQLDB, repo)
	home := t.TempDir()

	makeDeps := func(s *Store, p, r string) Deps {
		return Deps{
			Now:                     func() time.Time { return time.Unix(1700000300, 0) },
			ProjectDB:               func(rt string) string { return filepath.Join(rt, ".agents", "scratch", "search.db") },
			ResolveSessionLedgerDir: func(sessionDir, _ string) string { return sessionDir },
			OpenLedgerStore: func(_ string) (*Store, string, error) {
				return &Store{SQLDB: s.SQLDB, Path: p, CloseFn: func() error { return nil }}, r, nil
			},
			OpenSessionLedgerStore: func(_, _ string) (*Store, string, error) {
				return &Store{SQLDB: s.SQLDB, Path: p, CloseFn: func() error { return nil }}, r, nil
			},
			CheckAndRecordResolvedRead: func(ls *Store, root, convID, resolved string, start, end, turn int) (readledger.ReadDecision, error) {
				return readledger.CheckAndRecordResolvedRead(ls, readledger.Hooks{Now: func() time.Time { return time.Unix(1700000300, 0) }}, root, convID, resolved, start, end, turn)
			},
		}
	}
	d := makeDeps(st, dbPath, repo)

	callPre := func(ctx context.Context, deps Deps, curSt *Store, curRepo, convID, tool string, args map[string]any) HookDecisionOutput {
		t.Helper()
		var buf bytes.Buffer
		in := HookInput{ConversationID: convID, WorkspacePaths: []string{curRepo}, ToolCall: HookToolCall{Name: tool, Args: args}}
		if err := dispatchPreToolUseCtx(ctx, deps, Options{Home: home, Dir: curRepo}, curRepo, watchdogPreState{}, curSt, curRepo, in, &buf); err != nil {
			if ctx.Err() != nil {
				return HookDecisionOutput{Decision: "allow"}
			}
			t.Fatalf("dispatchPreToolUseCtx(%s): %v", tool, err)
		}
		var dec HookDecisionOutput
		if err := json.Unmarshal(buf.Bytes(), &dec); err != nil {
			t.Fatalf("unmarshal %q: %v", buf.String(), err)
		}
		return dec
	}
	callTool := func(ctx context.Context, convID, tool string, args map[string]any) HookDecisionOutput {
		t.Helper()
		return callPre(ctx, d, st, repo, convID, tool, args)
	}

	t.Run("rule1_indexed_symbol_self_answering_and_caps", func(t *testing.T) {
		dec := callTool(context.Background(), "conv-r1-gs", "grep_search", map[string]any{"Query": "ReconcileProjectIndex", "SearchPath": repo})
		wantHdr := "[GREP_GUARD] ReconcileProjectIndex is indexed in AST; use `fyr ast --slice ReconcileProjectIndex` or `fyr ast --affected ReconcileProjectIndex` instead of grep_search."
		if dec.Decision != "deny" || !strings.HasPrefix(dec.Reason, wantHdr) || len(dec.Reason) > 1500 {
			t.Fatalf("Rule 1 grep_search = %+v (len=%d)", dec, len(dec.Reason))
		}
		for _, bad := range []string{"fyr search --refs", "fyr search --slice"} {
			if strings.Contains(dec.Reason, bad) {
				t.Errorf("forbidden cmd %q in:\n%s", bad, dec.Reason)
			}
		}
		for _, want := range []string{
			"Locations:\n  service.go:3-6  func ReconcileProjectIndex(root string) error",
			"Callers:\n", "pkg/caller.go:5 (RunSync)", "service.go:15 (Store.FlushIndex)",
			"Snippet:\n", "3: func ReconcileProjectIndex(root string) error {", "5:   return AlphaHelper(root)",
		} {
			if !strings.Contains(dec.Reason, want) {
				t.Errorf("missing %q in:\n%s", want, dec.Reason)
			}
		}
		_, afterCallers, _ := strings.Cut(dec.Reason, "Callers:\n")
		callersBlock, _, _ := strings.Cut(afterCallers, "\nSnippet:")
		if n := len(strings.Split(strings.TrimSpace(callersBlock), "\n")); n > 5 {
			t.Errorf("Callers lines = %d, want <= 5", n)
		}

		// recv.name match
		if dr := callTool(context.Background(), "conv-r1-recv", "grep_search", map[string]any{"Query": "Store.FlushIndex", "SearchPath": repo}); dr.Decision != "deny" || !strings.Contains(dr.Reason, "service.go:14-16") || !strings.Contains(dr.Reason, "Snippet:") {
			t.Fatalf("recv.name = %+v, want deny + service.go:14-16 + Snippet", dr)
		}
		// 7 defs -> capped at 5 Locations, Snippet omitted; 55-line def -> Snippet omitted.
		dm := callTool(context.Background(), "conv-r1-many", "grep_search", map[string]any{"Query": "MultiDefSym", "SearchPath": repo})
		_, afterLoc, _ := strings.Cut(dm.Reason, "Locations:\n")
		if dm.Decision != "deny" || strings.Contains(dm.Reason, "Snippet:") || len(strings.Split(strings.TrimSpace(afterLoc), "\n")) != 5 {
			t.Fatalf("MultiDefSym = %+v, want deny with 5 locations and no Snippet", dm)
		}
		if dl := callTool(context.Background(), "conv-r1-large", "grep_search", map[string]any{"Query": "HugeHandler", "SearchPath": repo}); dl.Decision != "deny" || strings.Contains(dl.Reason, "Snippet:") {
			t.Fatalf("HugeHandler = %+v, want deny without Snippet", dl)
		}
	})

	t.Run("rule1_bash_tools_git_grep_and_ordering", func(t *testing.T) {
		for _, tc := range []struct{ name, cmd, wantTool string }{
			{"rg", "rg ReconcileProjectIndex", "rg"},
			{"grep", "grep -rn ReconcileProjectIndex .", "grep"},
			{"egrep", "egrep ReconcileProjectIndex service.go", "egrep"},
			{"fgrep", "fgrep ReconcileProjectIndex service.go", "fgrep"},
			{"git_grep", "git grep ReconcileProjectIndex", "git grep"},
			{"git_nopager", "git --no-pager grep -n ReconcileProjectIndex", "git grep"},
			{"git_C", "git -C " + repo + " grep ReconcileProjectIndex", "git grep"},
			{"git_dir", "git grep ReconcileProjectIndex -- pkg/", "git grep"},
		} {
			dec := callTool(context.Background(), "conv-r1-"+tc.name, "run_command", map[string]any{"CommandLine": tc.cmd})
			if dec.Decision != "deny" || !strings.Contains(dec.Reason, "[GREP_GUARD]") || !strings.Contains(dec.Reason, "instead of "+tc.wantTool+".") {
				t.Errorf("%s (%q) = %+v, want deny [GREP_GUARD] naming %q", tc.name, tc.cmd, dec, tc.wantTool)
			}
		}
		// Single-file rg on bigfile.go MUST fire [GREP_GUARD] ahead of [CLAMPED].
		for _, cmd := range []string{"rg BigTargetSymbol bigfile.go", "cat bigfile.go && rg BigTargetSymbol bigfile.go"} {
			if db := callTool(context.Background(), "conv-r1-big", "run_command", map[string]any{"CommandLine": cmd}); db.Decision != "deny" || !strings.HasPrefix(db.Reason, "[GREP_GUARD]") || strings.Contains(db.Reason, "[CLAMPED]") {
				t.Fatalf("%q = %+v, want [GREP_GUARD] ahead of [CLAMPED]", cmd, db)
			}
		}
		// Match-all rg '^' bigfile.go still falls through to [CLAMPED]; interactive vim still runs first.
		if dc := callTool(context.Background(), "conv-r1-clamp", "run_command", map[string]any{"CommandLine": "rg '^' bigfile.go"}); dc.Decision != "deny" || !strings.HasPrefix(dc.Reason, "[CLAMPED]") {
			t.Fatalf("match-all rg = %+v, want [CLAMPED]", dc)
		}
		if dv := callTool(context.Background(), "conv-r1-vim", "run_command", map[string]any{"CommandLine": "vim service.go && rg ReconcileProjectIndex"}); dv.Decision != "deny" || !strings.Contains(dv.Reason, "[INTERACTIVE_STDIN]") {
			t.Fatalf("interactive vim + rg = %+v, want [INTERACTIVE_STDIN] first", dv)
		}
	})

	t.Run("must_fail_redaction_and_control_byte_scrubbing", func(t *testing.T) {
		for _, tc := range []struct {
			name, q  string
			wantMark bool
		}{
			{"rule1_sig_and_chunk", "SecretLoader", true},
			{"rule2_fts_chunk", "retry backoff jitter secret", false},
		} {
			dec := callTool(context.Background(), "conv-redact-"+tc.name, "grep_search", map[string]any{"Query": tc.q, "SearchPath": repo})
			if dec.Decision != "deny" || !strings.HasPrefix(dec.Reason, "[GREP_GUARD]") {
				t.Fatalf("%s = %+v, want deny [GREP_GUARD]", tc.name, dec)
			}
			if strings.Contains(dec.Reason, synthVal) {
				t.Fatalf("%s leaked synthetic fixture:\n%s", tc.name, dec.Reason)
			}
			if tc.wantMark && (!strings.Contains(dec.Reason, "[redacted by fyr]") || !strings.Contains(dec.Reason, "Snippet:")) {
				t.Fatalf("%s missing [redacted by fyr] or Snippet:\n%s", tc.name, dec.Reason)
			}
			if strings.ContainsAny(dec.Reason, "\x1b\x00\x7f\u202e") {
				t.Fatalf("%s left control bytes: %q", tc.name, dec.Reason)
			}
		}
	})

	t.Run("rule2_broad_non_symbol_one_shot_deny_and_retry_allow", func(t *testing.T) {
		convID, args := "conv-r2-gs", map[string]any{"Query": "retry backoff jitter", "SearchPath": repo}
		d1 := callTool(context.Background(), convID, "grep_search", args)
		wantPfx := "[GREP_GUARD] broad code grep_search blocked (one-shot); top search.db hits below — use `fyr search <words>` or `fyr ast --slice <query>`, or retry for exact literal/regex scan:"
		if d1.Decision != "deny" || !strings.HasPrefix(d1.Reason, wantPfx) || len(d1.Reason) > 1200 {
			t.Fatalf("Rule 2 1st = %+v (len=%d)", d1, len(d1.Reason))
		}
		if !strings.Contains(d1.Reason, "service.go:") && !strings.Contains(d1.Reason, "pkg/caller.go:") {
			t.Errorf("Rule 2 missing FTS hits:\n%s", d1.Reason)
		}
		var sentPath string
		var sl, el, neg6 int
		if err := st.SQLDB.QueryRow(`SELECT resolved_path, start_line, end_line FROM read_ledger WHERE conversation_id = ? AND resolved_path LIKE '__grep_guard__:%'`, convID).Scan(&sentPath, &sl, &el); err != nil {
			t.Fatalf("missing __grep_guard__ sentinel: %v", err)
		}
		if sl != -4 || el != -4 || len(strings.TrimPrefix(sentPath, "__grep_guard__:")) != 12 {
			t.Errorf("sentinel = (%q, %d, %d), want __grep_guard__:<12hex> at (-4,-4)", sentPath, sl, el)
		}
		if err := st.SQLDB.QueryRow(`SELECT COUNT(*) FROM read_ledger WHERE conversation_id = ? AND start_line = -6`, convID).Scan(&neg6); err != nil || neg6 != 0 {
			t.Errorf("rows at start_line=-6 = %d, want 0", neg6)
		}
		if d2 := callTool(context.Background(), convID, "grep_search", args); d2.Decision != "allow" || d2.Reason != "" {
			t.Fatalf("Rule 2 2nd retry = %+v, want allow empty", d2)
		}
		for _, tc := range []struct{ name, cmd string }{
			{"rg_repo", `rg "retry backoff jitter"`},
			{"grep_r", `grep -r "retry backoff jitter"`},
			{"grep_dot", `grep -rn "retry backoff jitter" .`},
			{"rg_dir", `rg "retry backoff jitter" pkg/`},
			{"grep_glob", `grep "retry backoff jitter" *.go`},
		} {
			cid := "conv-r2-" + tc.name
			if b1 := callTool(context.Background(), cid, "run_command", map[string]any{"CommandLine": tc.cmd}); b1.Decision != "deny" || !strings.Contains(b1.Reason, "[GREP_GUARD] broad code ") {
				t.Errorf("%s 1st = %+v, want deny [GREP_GUARD] broad code", tc.name, b1)
			}
			if b2 := callTool(context.Background(), cid, "run_command", map[string]any{"CommandLine": tc.cmd}); b2.Decision != "allow" || b2.Reason != "" {
				t.Errorf("%s 2nd = %+v, want allow empty", tc.name, b2)
			}
		}
	})

	t.Run("allowed_exemptions_and_env_guards", func(t *testing.T) {
		unindexedOther := makePhase1GitRepo(t)
		nonGitDir := t.TempDir()
		for _, tc := range []struct {
			name, tool string
			args       map[string]any
		}{
			{"piped_grep", "run_command", map[string]any{"CommandLine": "go test ./... | grep ReconcileProjectIndex"}},
			{"piped_stderr", "run_command", map[string]any{"CommandLine": "go test ./... |& rg ReconcileProjectIndex"}},
			{"non_code_md", "run_command", map[string]any{"CommandLine": "rg ReconcileProjectIndex README.md"}},
			{"non_code_json", "grep_search", map[string]any{"Query": "ReconcileProjectIndex", "SearchPath": "config.json"}},
			{"non_code_yaml", "grep_search", map[string]any{"Query": "ReconcileProjectIndex", "SearchPath": "deploy.yaml"}},
			{"non_code_toml", "grep_search", map[string]any{"Query": "ReconcileProjectIndex", "SearchPath": "Cargo.toml"}},
			{"non_code_log", "grep_search", map[string]any{"Query": "ReconcileProjectIndex", "SearchPath": "server.log"}},
			{"non_code_txt", "grep_search", map[string]any{"Query": "ReconcileProjectIndex", "SearchPath": "notes.txt"}},
			{"non_code_scratch", "grep_search", map[string]any{"Query": "ReconcileProjectIndex", "SearchPath": ".agents/scratch/out.go"}},
			{"non_code_inc", "grep_search", map[string]any{"Query": "ReconcileProjectIndex", "SearchPath": repo, "Includes": []any{"*.md"}}},
			{"non_code_rg_glob", "run_command", map[string]any{"CommandLine": `rg -g "*.md" ReconcileProjectIndex`}},
			{"single_file_grep", "run_command", map[string]any{"CommandLine": `grep "error text" service.go`}},
			{"single_file_rg", "run_command", map[string]any{"CommandLine": `rg "retry backoff" service.go`}},
			{"single_file_tool", "grep_search", map[string]any{"Query": "error text", "SearchPath": filepath.Join(repo, "service.go")}},
			{"git_grep_dd", "run_command", map[string]any{"CommandLine": "git grep ReconcileProjectIndex -- service.go"}},
			{"git_grep_head_dd", "run_command", map[string]any{"CommandLine": "git grep ReconcileProjectIndex HEAD -- service.go"}},
			{"git_grep_file", "run_command", map[string]any{"CommandLine": "git grep ReconcileProjectIndex service.go"}},
			{"git_C_unindexed", "run_command", map[string]any{"CommandLine": "git -C " + unindexedOther + " grep ReconcileProjectIndex"}},
			{"cwd_unindexed_repo_rg", "run_command", map[string]any{"CommandLine": "rg ReconcileProjectIndex", "Cwd": unindexedOther}},
			{"cwd_unindexed_repo_grep", "run_command", map[string]any{"CommandLine": "grep -rn ReconcileProjectIndex .", "Cwd": unindexedOther}},
			{"cwd_nongit_dir_rg", "run_command", map[string]any{"CommandLine": "rg ReconcileProjectIndex", "Cwd": nonGitDir}},
			{"cwd_nongit_dir_broad", "run_command", map[string]any{"CommandLine": `rg "retry backoff jitter"`, "Cwd": nonGitDir}},
			{"short_tok_tool", "grep_search", map[string]any{"Query": "if", "SearchPath": repo}},
			{"short_tok_rg", "run_command", map[string]any{"CommandLine": "rg ok"}},
			{"stdin_grep", "run_command", map[string]any{"CommandLine": `grep "retry backoff"`}},
		} {
			if dec := callTool(context.Background(), "conv-ex-"+tc.name, tc.tool, tc.args); dec.Decision != "allow" || dec.Reason != "" {
				t.Errorf("exemption %s = %+v, want allow empty", tc.name, dec)
			}
		}
		// Control: Cwd inside indexed wdRoot subdir MUST still deny with [GREP_GUARD].
		if dec := callTool(context.Background(), "conv-cwd-in-root", "run_command", map[string]any{
			"CommandLine": "rg ReconcileProjectIndex",
			"Cwd":         filepath.Join(repo, "pkg"),
		}); dec.Decision != "deny" || !strings.HasPrefix(dec.Reason, "[GREP_GUARD]") {
			t.Errorf("in-repo subdir Cwd = %+v, want deny [GREP_GUARD]", dec)
		}

		// Canceled ctx fails open (< 250ms).
		cctx, cancel := context.WithCancel(context.Background())
		cancel()
		start := time.Now()
		if dec := callTool(cctx, "conv-canceled", "grep_search", map[string]any{"Query": "ReconcileProjectIndex", "SearchPath": repo}); dec.Decision != "allow" || dec.Reason != "" || time.Since(start) > 250*time.Millisecond {
			t.Errorf("canceled ctx = %+v (%v), want fast allow", dec, time.Since(start))
		}

		// 0-symbol repo & no-hooks repo both allow.
		emptyRepo := makePhase1GitRepo(t)
		emptySt, emptyP := openGrepGuardTestStore(t, emptyRepo)
		if dec := callPre(context.Background(), makeDeps(emptySt, emptyP, emptyRepo), emptySt, emptyRepo, "conv-empty", "grep_search", map[string]any{"Query": "ReconcileProjectIndex", "SearchPath": emptyRepo}); dec.Decision != "allow" || dec.Reason != "" {
			t.Fatalf("0-symbol repo = %+v, want allow", dec)
		}
		nhRepo := makePhase1GitRepo(t)
		nhSt, nhP := openGrepGuardTestStore(t, nhRepo)
		seedGrepGuardIndex(t, nhSt.SQLDB, nhRepo)
		if err := os.WriteFile(filepath.Join(nhRepo, ".agents", "scratch", "no-hooks"), []byte("1"), 0o600); err != nil {
			t.Fatal(err)
		}
		if dec := callPre(context.Background(), makeDeps(nhSt, nhP, nhRepo), nhSt, nhRepo, "conv-nh", "grep_search", map[string]any{"Query": "ReconcileProjectIndex", "SearchPath": nhRepo}); dec.Decision != "allow" || dec.Reason != "" {
			t.Fatalf("no-hooks repo = %+v, want allow", dec)
		}
	})
}

func newGrepGuardTestCaller(t *testing.T) (string, *Store, func(convID, tool string, args map[string]any) HookDecisionOutput) {
	t.Helper()
	repo := makePhase1GitRepo(t)
	st, dbPath := openGrepGuardTestStore(t, repo)
	seedGrepGuardIndex(t, st.SQLDB, repo)
	home := t.TempDir()
	d := Deps{
		Now:                     func() time.Time { return time.Unix(1700000300, 0) },
		ProjectDB:               func(rt string) string { return filepath.Join(rt, ".agents", "scratch", "search.db") },
		ResolveSessionLedgerDir: func(sessionDir, _ string) string { return sessionDir },
		OpenLedgerStore: func(_ string) (*Store, string, error) {
			return &Store{SQLDB: st.SQLDB, Path: dbPath, CloseFn: func() error { return nil }}, repo, nil
		},
		OpenSessionLedgerStore: func(_, _ string) (*Store, string, error) {
			return &Store{SQLDB: st.SQLDB, Path: dbPath, CloseFn: func() error { return nil }}, repo, nil
		},
		CheckAndRecordResolvedRead: func(ls *Store, root, convID, resolved string, start, end, turn int) (readledger.ReadDecision, error) {
			return readledger.CheckAndRecordResolvedRead(ls, readledger.Hooks{Now: func() time.Time { return time.Unix(1700000300, 0) }}, root, convID, resolved, start, end, turn)
		},
	}
	call := func(convID, tool string, args map[string]any) HookDecisionOutput {
		t.Helper()
		var buf bytes.Buffer
		in := HookInput{ConversationID: convID, WorkspacePaths: []string{repo}, ToolCall: HookToolCall{Name: tool, Args: args}}
		if err := dispatchPreToolUseCtx(context.Background(), d, Options{Home: home, Dir: repo}, repo, watchdogPreState{}, st, repo, in, &buf); err != nil {
			t.Fatalf("dispatchPreToolUseCtx(%s): %v", tool, err)
		}
		var dec HookDecisionOutput
		if err := json.Unmarshal(buf.Bytes(), &dec); err != nil {
			t.Fatalf("unmarshal %q: %v", buf.String(), err)
		}
		return dec
	}
	return repo, st, call
}

func TestGrepGuardChainedIdenticalRetryAllows(t *testing.T) {
	t.Parallel()
	_, st, call := newGrepGuardTestCaller(t)

	// Two git grep segments: denied once (marking both sentinels), allowed on identical 2nd call.
	convID := "conv-chain-two"
	cmd := `git grep "retry backoff jitter" && git grep "another broad pattern"`
	d1 := call(convID, "run_command", map[string]any{"CommandLine": cmd})
	wantPfx := "[GREP_GUARD] broad code git grep blocked (one-shot); top search.db hits below — use `fyr search <words>` or `fyr ast --slice <query>`, or retry for exact literal/regex scan:"
	if d1.Decision != "deny" || !strings.HasPrefix(d1.Reason, wantPfx) {
		t.Fatalf("1st chained call = %+v, want deny with prefix %q", d1, wantPfx)
	}
	var sentinelCount int
	if err := st.SQLDB.QueryRow(`SELECT COUNT(*) FROM read_ledger WHERE conversation_id = ? AND resolved_path LIKE '__grep_guard__:%'`, convID).Scan(&sentinelCount); err != nil {
		t.Fatalf("count sentinels: %v", err)
	}
	if sentinelCount != 2 {
		t.Fatalf("sentinel count after 1st deny = %d, want 2", sentinelCount)
	}
	d2 := call(convID, "run_command", map[string]any{"CommandLine": cmd})
	if d2.Decision != "allow" || d2.Reason != "" {
		t.Fatalf("2nd identical chained call = %+v, want allow empty", d2)
	}

	// Three chained segments across git grep and grep -r: allowed on identical 2nd call.
	convThree := "conv-chain-three"
	cmdThree := `git grep "retry backoff jitter" ; git grep "second broad query" && grep -r "third broad query" .`
	if r1 := call(convThree, "run_command", map[string]any{"CommandLine": cmdThree}); r1.Decision != "deny" || !strings.Contains(r1.Reason, "[GREP_GUARD] broad code ") {
		t.Fatalf("1st 3-segment call = %+v, want Rule 2 deny", r1)
	}
	if r2 := call(convThree, "run_command", map[string]any{"CommandLine": cmdThree}); r2.Decision != "allow" || r2.Reason != "" {
		t.Fatalf("2nd 3-segment call = %+v, want allow empty", r2)
	}

	// Generation/turn scoping is preserved across chained retries.
	convGen := "conv-chain-gen"
	cmdGen := `git grep "retry backoff jitter" && git grep "gen scoped query"`
	if _, err := st.SQLDB.Exec(`INSERT INTO session_meta(conversation_id, generation_id, last_transcript_bytes, turn_count, est_tokens) VALUES (?, 1, 0, 1, 0)`, convGen); err != nil {
		t.Fatalf("insert session_meta: %v", err)
	}
	if g1 := call(convGen, "run_command", map[string]any{"CommandLine": cmdGen}); g1.Decision != "deny" {
		t.Fatalf("gen 1 1st call = %+v, want deny", g1)
	}
	if g2 := call(convGen, "run_command", map[string]any{"CommandLine": cmdGen}); g2.Decision != "allow" {
		t.Fatalf("gen 1 2nd call = %+v, want allow", g2)
	}
	if _, err := st.SQLDB.Exec(`UPDATE session_meta SET generation_id = 2, turn_count = 2 WHERE conversation_id = ?`, convGen); err != nil {
		t.Fatalf("bump generation_id: %v", err)
	}
	if g3 := call(convGen, "run_command", map[string]any{"CommandLine": cmdGen}); g3.Decision != "deny" {
		t.Fatalf("gen 2 1st call = %+v, want deny in new generation", g3)
	}
	if g4 := call(convGen, "run_command", map[string]any{"CommandLine": cmdGen}); g4.Decision != "allow" {
		t.Fatalf("gen 2 2nd call = %+v, want allow in new generation", g4)
	}

	// Rule 2 followed by Rule 1: 2nd call must still hit Rule 1 for the indexed symbol.
	convA := "conv-chain-r2-r1"
	cmdA := `git grep "retry backoff jitter" && git grep ReconcileProjectIndex`
	if a1 := call(convA, "run_command", map[string]any{"CommandLine": cmdA}); a1.Decision != "deny" || !strings.Contains(a1.Reason, "[GREP_GUARD] broad code ") {
		t.Fatalf("r2+r1 1st = %+v, want Rule 2 deny", a1)
	}
	if a2 := call(convA, "run_command", map[string]any{"CommandLine": cmdA}); a2.Decision != "deny" || !strings.Contains(a2.Reason, "ReconcileProjectIndex is indexed in AST") {
		t.Fatalf("r2+r1 2nd = %+v, want Rule 1 deny for indexed symbol", a2)
	}

	// Rule 1 followed by Rule 2: Rule 1 deny must NOT pre-mark Rule 2 sentinels.
	convB := "conv-chain-r1-r2"
	cmdB := `git grep ReconcileProjectIndex && git grep "unmarked broad query"`
	if b1 := call(convB, "run_command", map[string]any{"CommandLine": cmdB}); b1.Decision != "deny" || !strings.Contains(b1.Reason, "ReconcileProjectIndex is indexed in AST") {
		t.Fatalf("r1+r2 1st = %+v, want Rule 1 deny", b1)
	}
	if b2 := call(convB, "run_command", map[string]any{"CommandLine": `git grep "unmarked broad query"`}); b2.Decision != "deny" || !strings.Contains(b2.Reason, "[GREP_GUARD] broad code ") {
		t.Fatalf("standalone Rule 2 after Rule 1 deny = %+v, want Rule 2 deny", b2)
	}
}

func TestGrepGuardFixedStringAllows(t *testing.T) {
	t.Parallel()
	_, _, call := newGrepGuardTestCaller(t)

	for _, tc := range []struct{ name, cmd string }{
		{"grep_F_dir", `grep -F "retry backoff jitter" pkg/`},
		{"grep_rF", `grep -rF "retry backoff jitter" .`},
		{"grep_rnF", `grep -rnF "retry backoff jitter" .`},
		{"grep_Fn_r", `grep -Fn -r "retry backoff jitter" .`},
		{"grep_long_before_r", `grep --fixed-strings -r "retry backoff jitter" .`},
		{"grep_long_after_r", `grep -r --fixed-strings "retry backoff jitter" .`},
		{"git_grep_F", `git grep -F "retry backoff jitter"`},
		{"git_grep_nF", `git grep -nF "retry backoff jitter"`},
		{"git_grep_long", `git grep --fixed-strings "retry backoff jitter"`},
		{"git_nopager_grep_F", `git --no-pager grep -F "retry backoff jitter"`},
	} {
		dec := call("conv-fixed-allow-"+tc.name, "run_command", map[string]any{"CommandLine": tc.cmd})
		if dec.Decision != "allow" || dec.Reason != "" {
			t.Errorf("%s (%q) = %+v, want allow empty on 1st call", tc.name, tc.cmd, dec)
		}
	}

	for _, tc := range []struct{ name, cmd string }{
		{"grep_regex", `grep -rn "retry backoff jitter" .`},
		{"git_grep_broad", `git grep "retry backoff jitter"`},
		{"git_grep_E", `git grep -E "retry backoff jitter"`},
		{"rg_F_not_exempt", `rg -F "retry backoff jitter"`},
		{"rg_fixed_strings_not_exempt", `rg --fixed-strings "retry backoff jitter"`},
		{"grep_after_dashdash_pattern", `grep -r -- "--fixed-strings" .`},
		{"grep_after_dashdash_target_F", `grep -r "retry backoff jitter" -- . -F`},
		{"git_grep_after_dashdash_pattern", `git grep -- "--fixed-strings"`},
		{"git_grep_after_dashdash_target_F", `git grep "retry backoff jitter" -- pkg/ -F`},
		{"grep_F_overridden_by_E", `grep -rF -E "retry backoff jitter" .`},
		{"git_grep_F_overridden_by_no_fixed", `git grep -F --no-fixed-strings "retry backoff jitter"`},
	} {
		dec := call("conv-fixed-deny-"+tc.name, "run_command", map[string]any{"CommandLine": tc.cmd})
		if dec.Decision != "deny" || !strings.Contains(dec.Reason, "[GREP_GUARD] broad code ") {
			t.Errorf("%s (%q) = %+v, want Rule 2 deny on 1st call", tc.name, tc.cmd, dec)
		}
	}

	for _, tc := range []struct{ name, cmd string }{
		{"grep_rnF_sym", `grep -rnF ReconcileProjectIndex .`},
		{"grep_long_sym", `grep -r --fixed-strings ReconcileProjectIndex .`},
		{"git_grep_F_sym", `git grep -F ReconcileProjectIndex`},
		{"git_grep_long_sym", `git grep --fixed-strings ReconcileProjectIndex`},
	} {
		dec := call("conv-fixed-r1-"+tc.name, "run_command", map[string]any{"CommandLine": tc.cmd})
		if dec.Decision != "deny" || !strings.Contains(dec.Reason, "ReconcileProjectIndex is indexed in AST") {
			t.Errorf("%s (%q) = %+v, want Rule 1 AST deny", tc.name, tc.cmd, dec)
		}
	}
}
