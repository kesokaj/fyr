package symgraph

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kesokaj/fyr/internal/sqliteutil"
)

func seedImpactGraphDB(t *testing.T, project string, fixtures map[string]string, fileCommits map[string]int, pairs [][3]any) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", sqliteutil.DSN(filepath.Join(t.TempDir(), "search.db")))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	schema := `CREATE TABLE blobs (oid TEXT PRIMARY KEY, line_count INT);
		CREATE TABLE files (project TEXT, path TEXT, oid TEXT);
		CREATE TABLE symbols (oid TEXT, name TEXT, recv TEXT, kind TEXT, pkg TEXT, start_line INT, end_line INT, sig TEXT, exported INT, body_hash TEXT);
		CREATE TABLE sym_refs (oid TEXT, from_sym TEXT, to_pkg TEXT, to_name TEXT, kind TEXT, confidence TEXT, weight REAL, line INT);
		CREATE TABLE git_cochange_files (project TEXT NOT NULL, file TEXT NOT NULL, commits INT NOT NULL, last_commit_ts INT NOT NULL, PRIMARY KEY(project, file));
		CREATE TABLE git_cochange (project TEXT NOT NULL, file_a TEXT NOT NULL, file_b TEXT NOT NULL, co_commits INT NOT NULL, last_commit_ts INT NOT NULL, PRIMARY KEY(project, file_a, file_b));`
	if _, err := db.Exec(schema); err != nil {
		t.Fatal(err)
	}
	for p, content := range fixtures {
		oid := HashString(p)
		_, _ = db.Exec(`INSERT INTO blobs(oid, line_count) VALUES (?, ?)`, oid, len(SplitLines(content)))
		_, _ = db.Exec(`INSERT INTO files(project, path, oid) VALUES (?, ?, ?)`, project, p, oid)
		syms, refs := ExtractSymbolsAndRefsForIndex(p, content)
		for _, sy := range syms {
			_, _ = db.Exec(`INSERT INTO symbols VALUES (?,?,?,?,?,?,?,?,?,?)`, oid, sy.Name, sy.Recv, sy.Kind, sy.Pkg, sy.StartLine, sy.EndLine, sy.Sig, sy.Exported, sy.BodyHash)
		}
		for _, r := range refs {
			_, _ = db.Exec(`INSERT INTO sym_refs VALUES (?,?,?,?,?,?,?,?)`, oid, r.FromSym, r.ToPkg, r.ToName, r.Kind, r.Confidence, r.Weight, r.Line)
		}
	}
	for f, c := range fileCommits {
		_, _ = db.Exec(`INSERT INTO git_cochange_files(project, file, commits, last_commit_ts) VALUES (?, ?, ?, 1700000000)`, project, f, c)
	}
	for _, pr := range pairs {
		_, _ = db.Exec(`INSERT INTO git_cochange(project, file_a, file_b, co_commits, last_commit_ts) VALUES (?, ?, ?, ?, 1700000000)`, project, pr[0], pr[1], pr[2])
	}
	return db
}

func TestASTImpactDecayBoundariesAndFlatGitCoChange(t *testing.T) {
	t.Parallel()
	fixtures := map[string]string{
		"go.mod":                "module example.com/imp\n\ngo 1.24\n",
		"pkg/core/core.go":      "package core\n\nfunc Leaf() int { return 1 }\n",
		"pkg/hop1/hop1.go":      "package hop1\nimport \"example.com/imp/pkg/core\"\nfunc Step1() int { return core.Leaf() }\n",
		"pkg/hop2/hop2.go":      "package hop2\nimport \"example.com/imp/pkg/hop1\"\nfunc Step2() int { return hop1.Step1() }\n",
		"pkg/hop3/hop3.go":      "package hop3\nimport \"example.com/imp/pkg/hop2\"\nfunc Step3() int { return hop2.Step2() }\n",
		"pkg/hop4/hop4.go":      "package hop4\nimport \"example.com/imp/pkg/hop3\"\nfunc Step4() int { return hop3.Step3() }\n",
		"pkg/core/core_test.go": "package core\nimport \"testing\"\nfunc TestLeaf(t *testing.T) { _ = Leaf() }\n",
		"api/users.go": "package api\nimport \"net/http\"\nfunc RegisterUsers(mux *http.ServeMux) {\n" +
			"mux.HandleFunc(\"GET /api/v1/users/{id}\", getUser)\n}\nfunc getUser(w http.ResponseWriter, r *http.Request) {}\n",
		"api/billing.go": "package api\nimport \"net/http\"\nfunc RegisterBilling(mux *http.ServeMux) {\n" +
			"mux.HandleFunc(\"GET /api/v1/billing\", getBill)\n}\nfunc getBill(w http.ResponseWriter, r *http.Request) {}\n",
		"web/client.ts":    "export async function fetchUser(id: string) { return fetch(`/api/v1/users/${id}`); }\n",
		"api/openapi.yaml": "openapi: 3.0.3\npaths:\n  /api/v1/users/{id}:\n    get:\n      summary: Get user\n  /api/v1/billing:\n    get:\n      summary: Get billing\n",
		"docs/api.md":      "# API\nCall `GET /api/v1/users/{id}`.\n",
	}
	fileCommits := map[string]int{
		"api/users.go": 8,
		"docs/auth.md": 8,
		"docs/hop2.md": 5,
		"docs/weak.md": 20,
	}
	pairs := [][3]any{
		{"api/users.go", "docs/auth.md", 7},
		{"docs/auth.md", "docs/hop2.md", 5}, // 2-hop git_cochange MUST NOT chain
		{"api/users.go", "docs/weak.md", 3}, // 3/8 = 0.375 < 0.60 MUST be filtered
	}
	proj := t.TempDir()
	if err := os.WriteFile(filepath.Join(proj, "go.mod"), []byte(fixtures["go.mod"]), 0o600); err != nil {
		t.Fatal(err)
	}
	db := seedImpactGraphDB(t, proj, fixtures, fileCommits, pairs)
	sc := &Scope{DB: db, Projects: []string{proj}}

	t.Run("multi_hop_decay_and_cutoff", func(t *testing.T) {
		var buf bytes.Buffer
		err := sc.FindImpact(ImpactOptions{Target: "pkg/core/core.go", JSON: true}, &buf)
		if err != nil {
			t.Fatalf("FindImpact: %v", err)
		}
		var res ImpactResult
		if err := json.Unmarshal(buf.Bytes(), &res); err != nil {
			t.Fatalf("unmarshal: %v\n%s", err, buf.String())
		}
		byPath := map[string]ImpactItem{}
		for _, it := range res.StaticContract {
			byPath[it.Path] = it
		}
		// Hop 1: 1.0, Hop 2: 0.55, Hop 3: 0.3025, Hop 4: 0.166375 < 0.20 (pruned).
		if it, ok := byPath["pkg/hop1/hop1.go"]; !ok || it.Hops != 1 || math.Abs(it.Confidence-1.0) > 1e-4 {
			t.Errorf("hop1 = %+v (ok=%v), want hops=1 conf=1.0", it, ok)
		}
		if it, ok := byPath["pkg/hop2/hop2.go"]; !ok || it.Hops != 2 || math.Abs(it.Confidence-0.55) > 1e-4 {
			t.Errorf("hop2 = %+v (ok=%v), want hops=2 conf=0.55", it, ok)
		}
		if it, ok := byPath["pkg/hop3/hop3.go"]; !ok || it.Hops != 3 || math.Abs(it.Confidence-0.3025) > 1e-4 {
			t.Errorf("hop3 = %+v (ok=%v), want hops=3 conf=0.3025", it, ok)
		}
		if it, ok := byPath["pkg/hop4/hop4.go"]; ok {
			t.Errorf("hop4 should be pruned below 0.20 cutoff, got %+v", it)
		}
		if len(res.Tests) != 1 || res.Tests[0].Path != "pkg/core/core_test.go" {
			t.Errorf("tests = %+v, want pkg/core/core_test.go", res.Tests)
		}
	})

	t.Run("cross_boundary_docs_no_doc_hub_leak_and_flat_git_cochange", func(t *testing.T) {
		var buf bytes.Buffer
		err := sc.FindImpact(ImpactOptions{Target: "api/users.go", JSON: true}, &buf)
		if err != nil {
			t.Fatalf("FindImpact: %v", err)
		}
		var res ImpactResult
		if err := json.Unmarshal(buf.Bytes(), &res); err != nil {
			t.Fatalf("unmarshal: %v\n%s", err, buf.String())
		}
		if len(res.Targets) != 1 || res.Targets[0] != "api/users.go" {
			t.Fatalf("targets = %v, want [api/users.go]", res.Targets)
		}
		foundClient := false
		for _, it := range res.StaticContract {
			if it.Path == "web/client.ts" && it.Hops == 1 && math.Abs(it.Confidence-0.90) < 1e-4 && strings.Contains(it.Via, "route:GET:/api/v1/users/{param}") {
				foundClient = true
			}
			if it.Path == "api/billing.go" {
				t.Errorf("doc-hub leak: api/billing.go should NOT be impacted through api/openapi.yaml: %+v", it)
			}
		}
		if !foundClient {
			t.Errorf("static_contract missing web/client.ts @ 0.90: %+v", res.StaticContract)
		}
		docPaths := map[string]ImpactItem{}
		for _, d := range res.DocsSpecs {
			docPaths[d.Path] = d
		}
		for _, want := range []string{"api/openapi.yaml", "docs/api.md"} {
			if it, ok := docPaths[want]; !ok || math.Abs(it.Confidence-0.85) > 1e-4 || it.Hops != 1 {
				t.Errorf("docs_specs missing %s @ 0.85/1: got %+v", want, res.DocsSpecs)
			}
		}
		if len(res.GitCoChange) != 1 {
			t.Fatalf("git_cochange = %+v, want exactly 1 flat 1-hop entry", res.GitCoChange)
		}
		gc := res.GitCoChange[0]
		if gc.Path != "docs/auth.md" || gc.CoCommits != 7 || gc.CommitsTarget != 8 || math.Abs(gc.Prob-0.875) > 1e-4 {
			t.Errorf("git_cochange[0] = %+v, want docs/auth.md 7/8 prob=0.875", gc)
		}
	})

	t.Run("truncation_and_text_render_and_unknown_target_error", func(t *testing.T) {
		var txt bytes.Buffer
		err := sc.FindImpact(ImpactOptions{Target: "api/users.go", MaxItems: 1, JSON: false}, &txt)
		if err != nil {
			t.Fatalf("FindImpact text: %v", err)
		}
		for _, want := range []string{"# impact: api/users.go", "static_contract:", "docs_specs:", "git_cochange:", "docs/auth.md", "truncated: true"} {
			if !strings.Contains(txt.String(), want) {
				t.Errorf("text output missing %q:\n%s", want, txt.String())
			}
		}
		if err := sc.FindImpact(ImpactOptions{Target: "nonexistent/missing.go"}, &txt); err == nil {
			t.Fatal("expected error for unknown target, got nil")
		}
	})
}

func TestASTImpactDiffModes(t *testing.T) {
	t.Parallel()
	repo := t.TempDir()
	runGit := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.com",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	runGit("init", "-q")
	files := map[string]string{
		"api/users.go":     "package api\nimport \"net/http\"\nfunc Reg(mux *http.ServeMux) { mux.HandleFunc(\"GET /api/v1/users/{id}\", h) }\nfunc h(w http.ResponseWriter, r *http.Request) {}\n",
		"api/openapi.yaml": "openapi: 3.0.3\npaths:\n  /api/v1/users/{id}:\n    get:\n      summary: Get\n",
	}
	for rel, body := range files {
		full := filepath.Join(repo, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	runGit("add", "-A")
	runGit("commit", "-q", "-m", "initial")
	baseSHA := runGit("rev-parse", "HEAD")

	db := seedImpactGraphDB(t, repo, files, nil, nil)
	sc := &Scope{DB: db, Projects: []string{repo}}

	// Clean working tree -> empty diff result (no error).
	resClean, err := sc.ComputeImpact(ImpactOptions{DiffBase: "HEAD"})
	if err != nil {
		t.Fatalf("clean HEAD diff: %v", err)
	}
	if len(resClean.Targets) != 0 || len(resClean.DocsSpecs) != 0 {
		t.Errorf("clean HEAD diff = %+v, want empty", resClean)
	}

	// Uncommitted modification -> --impact-diff HEAD detects api/users.go -> api/openapi.yaml.
	updated := files["api/users.go"] + "// touched\n"
	if err := os.WriteFile(filepath.Join(repo, "api/users.go"), []byte(updated), 0o600); err != nil {
		t.Fatal(err)
	}
	resDirty, err := sc.ComputeImpact(ImpactOptions{DiffBase: "HEAD"})
	if err != nil {
		t.Fatalf("dirty HEAD diff: %v", err)
	}
	if len(resDirty.Targets) != 1 || resDirty.Targets[0] != "api/users.go" || len(resDirty.DocsSpecs) != 1 || resDirty.DocsSpecs[0].Path != "api/openapi.yaml" {
		t.Errorf("dirty HEAD diff = %+v, want target api/users.go and doc api/openapi.yaml", resDirty)
	}

	// Commit change and verify --impact-diff <baseSHA> detects <baseSHA>..HEAD.
	runGit("add", "api/users.go")
	runGit("commit", "-q", "-m", "touch users")
	resRange, err := sc.ComputeImpact(ImpactOptions{DiffBase: baseSHA})
	if err != nil {
		t.Fatalf("range diff: %v", err)
	}
	if len(resRange.Targets) != 1 || resRange.Targets[0] != "api/users.go" || len(resRange.DocsSpecs) != 1 {
		t.Errorf("range diff = %+v, want target api/users.go and doc api/openapi.yaml", resRange)
	}

	// Must-fail: flag-like ref and unknown ref.
	if _, err := sc.ComputeImpact(ImpactOptions{DiffBase: "--output=/tmp/pwn"}); err == nil {
		t.Error("expected error for flag-like DiffBase")
	}
	if _, err := sc.ComputeImpact(ImpactOptions{DiffBase: "nonexistent-ref-xyz"}); err == nil {
		t.Error("expected error for unknown DiffBase")
	}
}

func TestASTImpactWhitespaceTargetsError(t *testing.T) {
	t.Parallel()
	db := seedImpactGraphDB(t, "/repo", map[string]string{
		"api/users.go":     "package api\nimport \"net/http\"\nfunc Reg(mux *http.ServeMux) { mux.HandleFunc(\"GET /api/v1/users/{id}\", h) }\nfunc h(w http.ResponseWriter, r *http.Request) {}\n",
		"api/openapi.yaml": "openapi: 3.0.3\npaths:\n  /api/v1/users/{id}:\n    get:\n      summary: Get\n",
	}, nil, nil)
	sc := &Scope{DB: db, Projects: []string{"/repo"}}

	for _, ws := range [][]string{{"   "}, {"", " \t ", "\n"}} {
		if _, err := sc.ComputeImpact(ImpactOptions{Targets: ws}); err == nil {
			t.Errorf("ComputeImpact(Targets=%q) = nil error, want usage error", ws)
		}
	}
	res, err := sc.ComputeImpact(ImpactOptions{Targets: []string{"  ", "api/users.go", "\t"}})
	if err != nil {
		t.Fatalf("ComputeImpact trimmed valid target: %v", err)
	}
	if len(res.Targets) != 1 || res.Targets[0] != "api/users.go" || len(res.DocsSpecs) != 1 || res.DocsSpecs[0].Path != "api/openapi.yaml" {
		t.Errorf("ComputeImpact trimmed target = %+v, want api/users.go -> api/openapi.yaml", res)
	}
}

func TestASTImpactExactPathNoSuffixCollisionAndSecretFilter(t *testing.T) {
	t.Parallel()
	repo := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	runGit("init", "-q")
	files := map[string]string{
		"auth.go":     "package root\nfunc RootAuth() {}\n",
		"pkg/auth.go": "package pkg\nfunc PkgAuth() {}\n",
	}
	for rel, body := range files {
		full := filepath.Join(repo, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	runGit("add", "-A")
	runGit("commit", "-q", "-m", "seed")

	db := seedImpactGraphDB(t, repo, files,
		map[string]int{"auth.go": 5, "pkg/auth.go": 5},
		[][3]any{
			{"auth.go", "docs/root-auth.md", 4},
			{"auth.go", ".env", 5},
			{"auth.go", "vendor/dep.go", 5},
			{"pkg/auth.go", "docs/pkg-auth.md", 5},
		},
	)
	sc := &Scope{DB: db, Projects: []string{repo}}

	// Exact target "auth.go" must NOT pull in "pkg/auth.go" or secret/vendor peers.
	resExact, err := sc.ComputeImpact(ImpactOptions{Target: "auth.go"})
	if err != nil {
		t.Fatalf("ComputeImpact exact: %v", err)
	}
	if len(resExact.Targets) != 1 || resExact.Targets[0] != "auth.go" {
		t.Fatalf("exact targets = %v, want [auth.go] only", resExact.Targets)
	}
	if len(resExact.GitCoChange) != 1 || resExact.GitCoChange[0].Path != "docs/root-auth.md" {
		t.Fatalf("exact git_cochange = %+v, want only docs/root-auth.md (no pkg-auth, .env, or vendor)", resExact.GitCoChange)
	}

	// Dirty edit to root auth.go -> --impact-diff HEAD must NOT pull pkg/auth.go.
	if err := os.WriteFile(filepath.Join(repo, "auth.go"), []byte(files["auth.go"]+"// edit\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	resDiff, err := sc.ComputeImpact(ImpactOptions{DiffBase: "HEAD"})
	if err != nil {
		t.Fatalf("ComputeImpact diff: %v", err)
	}
	if len(resDiff.Targets) != 1 || resDiff.Targets[0] != "auth.go" {
		t.Fatalf("diff targets = %v, want [auth.go] only", resDiff.Targets)
	}
	if len(resDiff.GitCoChange) != 1 || resDiff.GitCoChange[0].Path != "docs/root-auth.md" {
		t.Fatalf("diff git_cochange = %+v, want only docs/root-auth.md", resDiff.GitCoChange)
	}

	// Untrusted core.fsmonitor must not execute and ExcludePath must filter --impact-diff targets.
	marker := filepath.Join(t.TempDir(), "fsmonitor-impact")
	runGit("config", "core.fsmonitor", "touch "+marker)
	if err := os.WriteFile(filepath.Join(repo, "credentials.json"), []byte(`{"token":"x"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	resFiltered, err := sc.ComputeImpact(ImpactOptions{
		DiffBase:    "HEAD",
		ExcludePath: func(p string) bool { return strings.Contains(p, "credentials") },
	})
	if err != nil {
		t.Fatalf("ComputeImpact filtered diff: %v", err)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatalf("ComputeImpact --impact-diff executed repo-local core.fsmonitor hook")
	}
	for _, tgt := range resFiltered.Targets {
		if strings.Contains(tgt, "credentials") {
			t.Fatalf("ExcludePath failed to filter diff target %q", tgt)
		}
	}
	// Multi-route file pair: GET and POST from same file keep distinct Via labels by FromLine.
	be := []BoundaryEdge{
		{FromPath: "web/c.ts", ToPath: "api/u.go", EdgeKind: KindBoundaryRef, NodeKind: "route", NodeName: "GET:/v1/u", FromLine: 5},
		{FromPath: "web/c.ts", ToPath: "api/u.go", EdgeKind: KindBoundaryRef, NodeKind: "route", NodeName: "POST:/v1/u", FromLine: 12},
	}
	byPath := indexBoundaryEdgesByPath(be)
	if got := impactViaForEdge(Edge{FromPath: "web/c.ts", Kind: KindBoundaryRef, Line: 12}, "api/u.go", byPath); got != "route:POST:/v1/u" {
		t.Fatalf("impactViaForEdge line 12 = %q, want route:POST:/v1/u", got)
	}
}

func TestImpactColocatedAndCoChangedTests(t *testing.T) {
	t.Parallel()
	db := seedImpactGraphDB(t, "/repo", map[string]string{
		"internal/ledger/http.go":      "package ledger\nfunc Serve() {}\n",
		"internal/ledger/http_test.go": "package ledger\nimport \"testing\"\nfunc TestSmoke(t *testing.T) {}\n",
		"internal/ledger/e2e_test.go":  "package ledger\nimport \"testing\"\nfunc TestE2E(t *testing.T) {}\n",
	}, map[string]int{"internal/ledger/http.go": 3}, [][3]any{
		{"internal/ledger/http.go", "internal/ledger/e2e_test.go", 3},
	})
	sc := &Scope{DB: db, Projects: []string{"/repo"}}
	res, err := sc.ComputeImpact(ImpactOptions{Target: "internal/ledger/http.go"})
	if err != nil {
		t.Fatalf("ComputeImpact: %v", err)
	}
	got := map[string]string{}
	for _, it := range res.Tests {
		got[it.Path] = it.Via
	}
	if got["internal/ledger/http_test.go"] != "colocated_test" {
		t.Fatalf("missing colocated test internal/ledger/http_test.go; got tests=%+v", res.Tests)
	}
	if got["internal/ledger/e2e_test.go"] != "git_cochange" {
		t.Fatalf("missing git_cochange test internal/ledger/e2e_test.go; got tests=%+v", res.Tests)
	}
	// MinConf > 0.65 filters colocated_test out.
	resHigh, err := sc.ComputeImpact(ImpactOptions{Target: "internal/ledger/http.go", MinConf: 0.70})
	if err != nil {
		t.Fatalf("ComputeImpact high MinConf: %v", err)
	}
	for _, it := range resHigh.Tests {
		if it.Path == "internal/ledger/http_test.go" {
			t.Fatalf("colocated_test bypassed MinConf=0.70: %+v", resHigh.Tests)
		}
	}
	// ExcludePath filters sibling test files.
	resExcl, err := sc.ComputeImpact(ImpactOptions{
		Target:      "internal/ledger/http.go",
		ExcludePath: func(p string) bool { return strings.HasSuffix(p, "http_test.go") },
	})
	if err != nil {
		t.Fatalf("ComputeImpact ExcludePath: %v", err)
	}
	for _, it := range resExcl.Tests {
		if it.Path == "internal/ledger/http_test.go" {
			t.Fatalf("colocated_test bypassed ExcludePath: %+v", resExcl.Tests)
		}
	}
}
