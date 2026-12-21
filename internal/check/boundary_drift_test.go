package check

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kesokaj/fyr/internal/redact"
	"github.com/kesokaj/fyr/internal/symgraph"
)

func initRouteDriftRepo(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	runGit("init", "-q")
	for rel, body := range files {
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	runGit("add", "-A")
	runGit("commit", "-q", "-m", "seed")
	return dir
}

func filterRule(fs []Finding, rule string) []Finding {
	var out []Finding
	for _, f := range fs {
		if f.Rule == rule {
			out = append(out, f)
		}
	}
	return out
}

func TestCheckBoundaryRouteDrift(t *testing.T) {
	t.Parallel()

	t.Run("non_http_repo_and_test_only_routes_stay_silent", func(t *testing.T) {
		t.Parallel()
		repo := initRouteDriftRepo(t, map[string]string{
			"cmd/app/main.go":      "package main\nfunc main() {}\n",
			"cmd/app/main_test.go": "package main\nimport \"net/http\"\nfunc TestMock() { http.HandleFunc(\"GET /api/v1/mock\", nil) }\n",
			"docs/api.md":          "# Notes\nExample `GET /api/v1/ghost`.\n",
		})
		rep, err := Run(repo, Vocabulary{}, t.TempDir())
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if got := filterRule(rep.Findings, "route-drift"); len(got) != 0 {
			t.Fatalf("non-HTTP repo emitted route-drift findings: %+v", got)
		}
		if _, err := os.Stat(filepath.Join(repo, ".agents", "scratch", "search.db")); !os.IsNotExist(err) {
			t.Fatalf("check.Run must never create search.db, stat err=%v", err)
		}
	})

	t.Run("http_repo_without_doc_routes_stays_silent", func(t *testing.T) {
		t.Parallel()
		repo := initRouteDriftRepo(t, map[string]string{
			"api/routes.go": "package api\nimport \"net/http\"\nfunc Reg(mux *http.ServeMux) { mux.HandleFunc(\"GET /api/v1/users/{id}\", nil) }\n",
			"README.md":     "# Service\nRuns HTTP server.\n",
		})
		rep, err := Run(repo, Vocabulary{}, t.TempDir())
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if got := filterRule(rep.Findings, "route-drift"); len(got) != 0 {
			t.Fatalf("undocumented HTTP repo emitted route-drift findings: %+v", got)
		}
	})

	t.Run("detects_drifted_route_and_clears_after_sync", func(t *testing.T) {
		t.Parallel()
		repo := initRouteDriftRepo(t, map[string]string{
			"api/routes.go": "package api\nimport \"net/http\"\nfunc Reg(mux *http.ServeMux) {\n" +
				"mux.HandleFunc(\"GET /api/v2/users/{id}\", nil)\n" +
				"http.HandleFunc(\"/health\", nil)\n}\n",
			"openapi.yaml": strings.Join([]string{
				"openapi: 3.0.3",
				"paths:",
				"  /api/v1/users/{id}:",
				"    get:",
				"      summary: Old v1 route",
				"  /health:",
				"    get:",
				"      summary: Health",
			}, "\n") + "\n",
			"docs/api.md": "# API\nCall `GET /api/v2/users/:userId` or `DELETE /api/v1/legacy`.\n",
		})
		rep, err := Run(repo, Vocabulary{}, t.TempDir())
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		drift := filterRule(rep.Findings, "route-drift")
		if len(drift) != 2 {
			t.Fatalf("route-drift findings = %+v, want 2 (openapi.yaml v1 + docs/api.md legacy)", drift)
		}
		joined := drift[0].Where + ":" + drift[0].Text + "\n" + drift[1].Where + ":" + drift[1].Text
		if !strings.Contains(joined, "openapi.yaml") || !strings.Contains(joined, "GET:/api/v1/users/{param}") {
			t.Errorf("missing openapi.yaml v1 drift in:\n%s", joined)
		}
		if !strings.Contains(joined, "docs/api.md") || !strings.Contains(joined, "DELETE:/api/v1/legacy") {
			t.Errorf("missing docs/api.md legacy drift in:\n%s", joined)
		}
		if strings.Contains(joined, "/health") || strings.Contains(joined, "/api/v2/users") {
			t.Errorf("valid routes flagged as drift:\n%s", joined)
		}
		if _, err := os.Stat(filepath.Join(repo, ".agents", "scratch", "search.db")); !os.IsNotExist(err) {
			t.Fatalf("check.Run must never create search.db, stat err=%v", err)
		}

		// Sync OpenAPI and Markdown docs with code -> 0 route-drift findings.
		syncedOpenAPI := "openapi: 3.0.3\npaths:\n  /api/v2/users/{id}:\n    get:\n      summary: v2\n  /health:\n    get:\n      summary: Health\n"
		if err := os.WriteFile(filepath.Join(repo, "openapi.yaml"), []byte(syncedOpenAPI), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(repo, "docs/api.md"), []byte("# API\nCall `GET /api/v2/users/:userId`.\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		rep2, err := Run(repo, Vocabulary{}, t.TempDir())
		if err != nil {
			t.Fatalf("Run after sync: %v", err)
		}
		if got := filterRule(rep2.Findings, "route-drift"); len(got) != 0 {
			t.Fatalf("synced repo still emitted route-drift findings: %+v", got)
		}
	})

	t.Run("method_mismatch_noindex_and_symlink_safety", func(t *testing.T) {
		t.Parallel()
		outside := filepath.Join(t.TempDir(), "outside.yaml")
		if err := os.WriteFile(outside, []byte("openapi: 3.0.3\npaths:\n  /api/v1/outside:\n    get:\n      summary: Out\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		repo := initRouteDriftRepo(t, map[string]string{
			"api/routes.go":        "package api\nimport \"net/http\"\nfunc Reg(mux *http.ServeMux) { mux.HandleFunc(\"GET /api/v2/users/{id}\", nil) }\n",
			"docs/api.md":          "# API\nCall `POST /api/v2/users/{id}`.\n",
			"ignored/.fyr-noindex": "",
			"ignored/openapi.yaml": "openapi: 3.0.3\npaths:\n  /api/v1/ignored:\n    get:\n      summary: Ignored\n",
		})
		if err := os.Symlink(outside, filepath.Join(repo, "linked.yaml")); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("git", "-C", repo, "add", "linked.yaml")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git add symlink: %v\n%s", err, out)
		}
		rep, err := Run(repo, Vocabulary{}, t.TempDir())
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		drift := filterRule(rep.Findings, "route-drift")
		if len(drift) != 1 || drift[0].Where != "docs/api.md" || !strings.Contains(drift[0].Text, "POST:/api/v2/users/{param}") {
			t.Fatalf("drift = %+v, want exactly 1 method-mismatch finding for docs/api.md (no .no-index or symlink)", drift)
		}
	})

	t.Run("client_route_drift_catches_stale_fetch_and_ignores_external_urls", func(t *testing.T) {
		t.Parallel()
		repo := initRouteDriftRepo(t, map[string]string{
			"api/routes.go": "package api\nimport \"net/http\"\nfunc Reg(mux *http.ServeMux) {\n" +
				"mux.HandleFunc(\"GET /v2/accounts\", nil)\n" +
				"mux.HandleFunc(\"GET /v2/accounts/{id}\", nil)\n" +
				"mux.HandleFunc(\"POST /v1/transfers\", nil)\n}\n" +
				"func CallExternal(base string) { _, _ = http.NewRequest(\"GET\", base+\"/v1/external\", nil) }\n",
			"web/app.js": strings.Join([]string{
				"export async function load(apiBase) {",
				"  await fetch('/v1/accounts');",
				"  await fetch('/v2/accounts/42');",
				"  await fetch('/v1/transfers', { method: 'POST' });",
				"  await fetch(`${apiBase}/v1/thirdparty`);",
				"  await fetch('https://api.external.example/v1/rates');",
				"}",
			}, "\n") + "\n",
		})
		rep, err := Run(repo, Vocabulary{}, t.TempDir())
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		cdrift := filterRule(rep.Findings, "client-route-drift")
		if len(cdrift) != 1 || cdrift[0].Where != "web/app.js" || !strings.Contains(cdrift[0].Text, "GET:/v1/accounts") {
			t.Fatalf("client-route-drift = %+v, want exactly 1 finding for web/app.js GET:/v1/accounts", cdrift)
		}

		// Sync client to /v2/accounts -> 0 client-route-drift findings.
		syncedJS := "export async function load(apiBase) {\n  await fetch('/v2/accounts');\n  await fetch('/v2/accounts/42');\n  await fetch('/v1/transfers', { method: 'POST' });\n  await fetch(`${apiBase}/v1/thirdparty`);\n  await fetch('https://api.external.example/v1/rates');\n}\n"
		if err := os.WriteFile(filepath.Join(repo, "web/app.js"), []byte(syncedJS), 0o600); err != nil {
			t.Fatal(err)
		}
		rep2, err := Run(repo, Vocabulary{}, t.TempDir())
		if err != nil {
			t.Fatalf("Run after sync: %v", err)
		}
		if got := filterRule(rep2.Findings, "client-route-drift"); len(got) != 0 {
			t.Fatalf("synced repo still emitted client-route-drift: %+v", got)
		}
	})

	t.Run("client_route_drift_allows_prefix_mounted_subrouters_and_catches_unmounted", func(t *testing.T) {
		t.Parallel()
		repo := initRouteDriftRepo(t, map[string]string{
			"api/routes.go": "package api\nimport \"net/http\"\nfunc Reg(mux *http.ServeMux) {\n" +
				"mux.HandleFunc(\"/healthz\", nil)\n" +
				"// mux.Handle(\"/commented/\", http.NotFoundHandler())\n" +
				"mux.Handle(\"/api/\", http.NotFoundHandler())\n" +
				"mux.HandleFunc(\"GET /readonly/\", nil)\n}\n",
			"server/express.ts": "// app.use('/commented-ts', deadRouter);\napp.use('/v2', v2Router);\n",
			"py/app.py":         "# app.include_router(dead, prefix='/commented-py')\napp.include_router(\n    notes_router,\n    prefix='/v3',\n)\n",
			"docs/api.md":       "# API\n- `GET /api/users`\n- `GET /readonly/items`\n- `POST /readonly/items`\n",
			"web/app.js": strings.Join([]string{
				"export async function load() {",
				"  await fetch('/api/users/42');",
				"  await fetch('/readonly/items');",
				"  await fetch('/readonly/items', { method: 'POST' });",
				"  await fetch('/v2/incidents');",
				"  await fetch('/v3/notes');",
				"  await fetch('/commented/dead');",
				"  await fetch('/unmounted/dead');",
				"}",
			}, "\n") + "\n",
		})
		rep, err := Run(repo, Vocabulary{}, t.TempDir())
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		ddrift := filterRule(rep.Findings, "route-drift")
		if len(ddrift) != 1 || ddrift[0].Where != "docs/api.md" || !strings.Contains(ddrift[0].Text, "POST:/readonly/items") {
			t.Fatalf("route-drift = %+v, want only POST:/readonly/items (GET /api/users and GET /readonly/items allowed)", ddrift)
		}
		cdrift := filterRule(rep.Findings, "client-route-drift")
		var ctexts []string
		for _, f := range cdrift {
			ctexts = append(ctexts, f.Text)
		}
		joined := strings.Join(ctexts, "\n")
		if len(cdrift) != 3 || !strings.Contains(joined, "POST:/readonly/items") || !strings.Contains(joined, "GET:/commented/dead") || !strings.Contains(joined, "GET:/unmounted/dead") {
			t.Fatalf("client-route-drift = %+v, want POST:/readonly/items, GET:/commented/dead, and GET:/unmounted/dead", cdrift)
		}
	})
}

func TestBoundaryDriftSecretShaped(t *testing.T) {
	t.Parallel()
	noMark := func(string) bool { return false }
	for _, secret := range []string{"deploy/sa-key.json", "config/gcp-credentials.json", "secrets/server.pem", ".env", "sub/.env.local", "certs/tls.key"} {
		if !shouldSkipBoundaryCheckPath(secret, nil, noMark) {
			t.Errorf("shouldSkipBoundaryCheckPath(%q) = false, want true", secret)
		}
	}
	for _, normal := range []string{"api/openapi.json", "docs/api.md", "api/routes.go", "web/app.ts"} {
		if shouldSkipBoundaryCheckPath(normal, nil, noMark) {
			t.Errorf("shouldSkipBoundaryCheckPath(%q) = true, want false", normal)
		}
	}

	repo := initRouteDriftRepo(t, map[string]string{
		"api/routes.go":               "package api\nimport \"net/http\"\nfunc Reg(mux *http.ServeMux) { mux.HandleFunc(\"GET /api/v1/health\", nil) }\n",
		"deploy/sa-key.json":          `{"openapi":"3.0.3","paths":{"/api/v1/skipped-key":{"get":{"summary":"S"}}}}`,
		"config/gcp-credentials.json": `{"openapi":"3.0.3","paths":{"/api/v1/skipped-cred":{"get":{"summary":"C"}}}}`,
		"api/openapi.json":            `{"openapi":"3.0.3","paths":{"/api/v1/real-drift":{"get":{"summary":"D"}}}}`,
	})
	rep, err := Run(repo, Vocabulary{}, t.TempDir())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	drift := filterRule(rep.Findings, "route-drift")
	if len(drift) != 1 || drift[0].Where != "api/openapi.json" || !strings.Contains(drift[0].Text, "GET:/api/v1/real-drift") {
		t.Fatalf("route-drift = %+v, want only api/openapi.json GET:/api/v1/real-drift (secret-shaped JSON skipped)", drift)
	}
}

func TestBoundaryDriftTestFileNoSecretPatterns(t *testing.T) {
	t.Parallel()
	data, err := os.ReadFile("boundary_drift_test.go")
	if err != nil {
		t.Fatalf("read boundary_drift_test.go: %v", err)
	}
	for i, line := range strings.Split(string(data), "\n") {
		if cls, ok := redact.FirstNeedle(line); ok {
			t.Errorf("boundary_drift_test.go:%d matched secret needle %q", i+1, cls)
		}
	}
}

func TestRoutePathMatchesPatternRootSlash(t *testing.T) {
	t.Parallel()
	if routePathMatchesPattern("/", "/{param}") {
		t.Error(`routePathMatchesPattern("/", "/{param}") = true, want false`)
	}
	if routePathMatchesPattern("", "/{param}") {
		t.Error(`routePathMatchesPattern("", "/{param}") = true, want false`)
	}
	if !routePathMatchesPattern("/42", "/{param}") {
		t.Error(`routePathMatchesPattern("/42", "/{param}") = false, want true`)
	}
	if !routePathMatchesPattern("/v1/users/42", "/v1/users/{param}") {
		t.Error(`routePathMatchesPattern("/v1/users/42", "/v1/users/{param}") = false, want true`)
	}
	if routeMatchesCodeDef("GET:/", map[string]map[string]bool{"/{param}": {"GET": true}}) {
		t.Error(`routeMatchesCodeDef("GET:/", {"/{param}": GET}) = true, want false`)
	}
	if !routeMatchesCodeDef("GET:/", map[string]map[string]bool{"/": {"GET": true}}) {
		t.Error(`routeMatchesCodeDef("GET:/", {"/": GET}) = false, want true`)
	}

	repo := initRouteDriftRepo(t, map[string]string{
		"api/routes.go": "package api\nimport \"net/http\"\nfunc Reg(mux *http.ServeMux) { mux.HandleFunc(\"GET /{id}\", nil) }\n",
		"openapi.yaml":  "openapi: 3.0.3\npaths:\n  /:\n    get:\n      summary: Root\n",
	})
	rep, err := Run(repo, Vocabulary{}, t.TempDir())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	drift := filterRule(rep.Findings, "route-drift")
	if len(drift) != 1 || !strings.Contains(drift[0].Text, "GET:/ ") {
		t.Fatalf("route-drift = %+v, want 1 finding for root GET:/ against GET /{id}", drift)
	}
}

func TestParameterizedPrefixMount(t *testing.T) {
	t.Parallel()
	goMounts := symgraph.ExtractRoutePrefixMounts("api/routes.go", `package api
func Reg(mux *http.ServeMux) {
	mux.Handle("/orgs/{org}/", h)
	mux.HandleFunc("GET /teams/{team}/", h)
	mux.Handle("/", h)
}`)
	tsMounts := symgraph.ExtractRoutePrefixMounts("server/app.ts", "app.use('/v1/:tenant', r);\napp.use('/', root);\n")
	pyMounts := symgraph.ExtractRoutePrefixMounts("py/app.py", "app.include_router(r, prefix='/v2/{tenant}')\napp.register_blueprint(bp, url_prefix='/v3/<int:org_id>')\n")
	wantMounts := map[string]bool{
		"ANY:/orgs/{param}":  false,
		"GET:/teams/{param}": false,
		"ANY:/v1/{param}":    false,
		"ANY:/v2/{param}":    false,
		"ANY:/v3/{param}":    false,
	}
	for _, m := range append(append(goMounts, tsMounts...), pyMounts...) {
		if _, ok := wantMounts[m]; !ok {
			t.Errorf("unexpected extracted prefix mount %q", m)
		}
		wantMounts[m] = true
	}
	for want, seen := range wantMounts {
		if !seen {
			t.Errorf("missing normalized prefix mount %q", want)
		}
	}

	prefixes := map[string]map[string]bool{
		"/orgs/{param}":  {"ANY": true},
		"/teams/{param}": {"GET": true},
		"/{param}":       {"ANY": true},
	}
	for _, hit := range []string{"GET:/orgs/acme/projects", "GET:/orgs/acme", "GET:/teams/core/members"} {
		if !routeMatchesPrefixMount(hit, prefixes) {
			t.Errorf("routeMatchesPrefixMount(%q) = false, want true", hit)
		}
	}
	if routeMatchesPrefixMount("POST:/teams/core/members", map[string]map[string]bool{"/teams/{param}": {"GET": true}}) {
		t.Error("POST must not match GET-only parameterized prefix mount")
	}
	for _, miss := range []string{"GET:/orgs", "GET:/", "GET:/other/acme/projects"} {
		if routeMatchesPrefixMount(miss, map[string]map[string]bool{"/orgs/{param}": {"ANY": true}}) {
			t.Errorf("routeMatchesPrefixMount(%q, /orgs/{param}) = true, want false", miss)
		}
	}
	if routeMatchesPrefixMount("GET:/", map[string]map[string]bool{"/{param}": {"ANY": true}}) {
		t.Error(`routeMatchesPrefixMount("GET:/", "/{param}") = true, want false`)
	}

	repo := initRouteDriftRepo(t, map[string]string{
		"api/routes.go": "package api\nimport \"net/http\"\nfunc Reg(mux *http.ServeMux) {\n" +
			"mux.HandleFunc(\"/healthz\", nil)\n" +
			"mux.Handle(\"/orgs/{org}/\", http.NotFoundHandler())\n" +
			"mux.HandleFunc(\"GET /teams/{team}/\", nil)\n}\n",
		"server/express.ts": "app.use('/v1/:tenant', tenantRouter);\n",
		"py/app.py":         "app.include_router(notes_router, prefix='/v2/{tenant}')\n",
		"web/app.js": strings.Join([]string{
			"export async function load() {",
			"  await fetch('/orgs/acme/projects');",
			"  await fetch('/teams/core/members');",
			"  await fetch('/v1/acme/invoices');",
			"  await fetch('/v2/acme/notes');",
			"  await fetch('/teams/core/members', { method: 'POST' });",
			"  await fetch('/orgs');",
			"  await fetch('/v1');",
			"  await fetch('/unknown/acme/items');",
			"}",
		}, "\n") + "\n",
	})
	rep, err := Run(repo, Vocabulary{}, t.TempDir())
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	cdrift := filterRule(rep.Findings, "client-route-drift")
	var texts []string
	for _, f := range cdrift {
		texts = append(texts, f.Text)
	}
	joined := strings.Join(texts, "\n")
	if len(cdrift) != 4 ||
		!strings.Contains(joined, "POST:/teams/core/members") ||
		!strings.Contains(joined, "GET:/orgs ") ||
		!strings.Contains(joined, "GET:/v1 ") ||
		!strings.Contains(joined, "GET:/unknown/acme/items") {
		t.Fatalf("client-route-drift = %+v, want 4 findings (POST:/teams/core/members, GET:/orgs, GET:/v1, GET:/unknown/acme/items)", cdrift)
	}
}
