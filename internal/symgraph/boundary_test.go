package symgraph

import (
	"database/sql"
	"math"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kesokaj/fyr/internal/sqliteutil"
)

func hasSymRef(refs []SymRefRow, kind, pkg, name string) bool {
	for _, r := range refs {
		if r.Kind == kind && r.ToPkg == pkg && r.ToName == name {
			return true
		}
	}
	return false
}

func hasSymRefAtLine(refs []SymRefRow, kind, pkg, name string, line int) bool {
	for _, r := range refs {
		if r.Kind == kind && r.ToPkg == pkg && r.ToName == name && r.Line == line {
			return true
		}
	}
	return false
}

func assertHasBoundaryRefs(t *testing.T, label string, refs []SymRefRow, pkg string, wants [][2]string) {
	t.Helper()
	for _, w := range wants {
		if !hasSymRef(refs, w[0], pkg, w[1]) {
			t.Errorf("%s: missing (%s,%s,%s); got %+v", label, w[0], pkg, w[1], refs)
		}
	}
}

func assertNoRefSub(t *testing.T, label string, refs []SymRefRow, bads ...string) {
	t.Helper()
	for _, r := range refs {
		for _, b := range bads {
			if strings.Contains(r.ToName, b) {
				t.Errorf("%s: unexpected %q in %+v", label, b, r)
			}
		}
	}
}

func assertNoExactRefs(t *testing.T, label string, refs []SymRefRow, bads ...string) {
	t.Helper()
	for _, r := range refs {
		for _, b := range bads {
			if r.ToName == b {
				t.Errorf("%s: unexpected %q in %+v", label, b, r)
			}
		}
	}
}

func TestBoundaryRoutes(t *testing.T) {
	t.Parallel()

	t.Run("normalize_route_spec", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			m, raw, want string
			ok           bool
		}{
			{"", "GET /api/v1/users/{id}", "GET:/api/v1/users/{param}", true},
			{"", "/health/", "ANY:/health", true},
			{"", "/", "ANY:/", true},
			{"post", "/orders/:orderId?dry=1#top", "POST:/orders/{param}", true},
			{"DELETE", "/items/<int:item_id>/tags/<tag>", "DELETE:/items/{param}/tags/{param}", true},
			{"get", "/users/${user.id}/profile/", "GET:/users/{param}/profile", true},
			{"put", "https://api.example.com/v1/items/%s?x=1", "PUT:/v1/items/{param}", true},
			{"GET", "not-a-path", "", false},
			{"GET", "", "", false},
			{"GET", "/has spaces/bad", "", false},
		} {
			if got, ok := NormalizeRouteSpec(tc.m, tc.raw); ok != tc.ok || got != tc.want {
				t.Errorf("NormalizeRouteSpec(%q,%q)=(%q,%v), want (%q,%v)", tc.m, tc.raw, got, ok, tc.want, tc.ok)
			}
		}
	})

	t.Run("go_ts_py_routes_and_negative_corpus", func(t *testing.T) {
		t.Parallel()
		const def, ref = KindBoundaryDef, KindBoundaryRef
		goSrc := "package api\nimport (\"context\";\"fmt\";\"log/slog\";\"net/http\")\n" +
			"// http.HandleFunc(\"/fake/c\", nil)\n/* r.Get(\"/fake/b\", nil) */\n" +
			"func Reg(mux *http.ServeMux, r Router) {\n" +
			"http.HandleFunc(\"/health/\", h); mux.HandleFunc(\"GET /api/v1/users/{id}\", h)\n" +
			"mux.Handle(\"POST /api/v1/orders\", h); r.Get(\"/api/v1/items/{id}\", h)\n" +
			"r.POST(\"/api/v1/items\", h); r.PUT(\"/api/v1/items/:id\", h)\n" +
			"r.HandleFunc(\"/api/v1/tasks/{id}\", h).Methods(\"PATCH\")\n" +
			"slog.Info(\"GET /fake/slog\"); _ = fmt.Errorf(\"POST /fake/err\")\n" +
			"const p = \"/etc/hosts\"; _ = p; cache.Get(\"user-key\"); headers.Get(\"X-Tok\")\n}\n" +
			"func Call(ctx context.Context, base, id string, apiClient Client) {\n" +
			"_, _ = http.Get(\"https://svc.internal/api/v1/users?active=true\")\n" +
			"_, _ = http.Post(\"https://svc.internal/api/v1/orders/\", \"application/json\", nil)\n" +
			"_, _ = http.NewRequest(http.MethodDelete, base+\"/api/v1/users/\"+id, nil)\n" +
			"_, _ = http.NewRequestWithContext(ctx, \"PATCH\", fmt.Sprintf(\"/api/v1/items/%s\", id), nil)\n" +
			"_, _ = apiClient.Put(\"/api/v1/orders/\"+id, nil)\n" +
			"_, _ = apiClient.Patch(\"/api/v1/orders/\"+id, nil)\n" +
			"_, _ = apiClient.Delete(\"/api/v1/orders/\"+id, nil)\n" +
			"_, _ = apiClient.Options(\"/api/v1/orders\", nil)\n" +
			"_, _ = apiClient.Head(\"/api/v1/orders\", nil)\n}\n"
		gRefs := ExtractRouteRefs("api/routes.go", goSrc)
		assertHasBoundaryRefs(t, "go", gRefs, "route", [][2]string{
			{def, "ANY:/health"}, {def, "GET:/api/v1/users/{param}"}, {def, "POST:/api/v1/orders"},
			{def, "GET:/api/v1/items/{param}"}, {def, "POST:/api/v1/items"}, {def, "PUT:/api/v1/items/{param}"},
			{def, "PATCH:/api/v1/tasks/{param}"}, {ref, "GET:/api/v1/users"}, {ref, "POST:/api/v1/orders"},
			{ref, "DELETE:/api/v1/users/{param}"}, {ref, "PATCH:/api/v1/items/{param}"},
			{ref, "PUT:/api/v1/orders/{param}"}, {ref, "PATCH:/api/v1/orders/{param}"},
			{ref, "DELETE:/api/v1/orders/{param}"}, {ref, "OPTIONS:/api/v1/orders"}, {ref, "HEAD:/api/v1/orders"},
		})
		for _, r := range gRefs {
			if r.Kind == def && strings.HasPrefix(r.ToName, "PUT:/api/v1/orders") ||
				r.Kind == def && strings.HasPrefix(r.ToName, "PATCH:/api/v1/orders") ||
				r.Kind == def && strings.HasPrefix(r.ToName, "DELETE:/api/v1/orders") ||
				r.Kind == def && strings.HasPrefix(r.ToName, "OPTIONS:/api/v1/orders") ||
				r.Kind == def && strings.HasPrefix(r.ToName, "HEAD:/api/v1/orders") {
				t.Errorf("go apiClient emitted boundary_def instead of boundary_ref: %+v", r)
			}
		}
		assertNoRefSub(t, "go", gRefs, "fake", "hosts", "user-key")

		tsSrc := "// fetch('/fake/c')\n/* app.get('/fake/b', h); */\n" +
			"export async function load(id: string) {\nconsole.log(\"GET /fake/log\"); const s = \"/foo/bar\";\n" +
			"await fetch('/api/v1/users');\nawait fetch(`/api/v1/users/${id}?full=1`, { method: 'POST' });\n" +
			"await fetch('/api/v1/reports', {\n  headers: { Accept: 'application/json' },\n  method: 'POST',\n});\n" +
			"await axios.delete('/api/v1/users/' + id);\nreturn this.http.put<User>('/api/v1/items/' + id, {});\n}\n" +
			"export function mount(app: any, router: any) {\napp.get('/api/v1/users/:id', g);\nrouter.post('/api/v1/orders', c);\n}\n"
		tRefs := ExtractRouteRefs("web/src/client.ts", tsSrc)
		assertHasBoundaryRefs(t, "ts", tRefs, "route", [][2]string{
			{ref, "GET:/api/v1/users"}, {ref, "POST:/api/v1/users/{param}"}, {ref, "POST:/api/v1/reports"},
			{ref, "DELETE:/api/v1/users/{param}"}, {ref, "PUT:/api/v1/items/{param}"},
			{def, "GET:/api/v1/users/{param}"}, {def, "POST:/api/v1/orders"},
		})
		assertNoExactRefs(t, "ts", tRefs, "GET:/api/v1/reports")
		assertNoRefSub(t, "ts", tRefs, "fake", "foo/bar")

		pySrc := "r\"\"\"\n@app.get(\"/fake/rawdoc\")\nrequests.get(\"/fake/rawdoc2\")\n\"\"\"\n" +
			"rf\"\"\"\n@app.post(\"/fake/rfdoc\")\n\"\"\"\n" +
			"b'''\n@app.delete(\"/fake/bdoc\")\n'''\n" +
			"\"\"\"\n@app.get(\"/fake/doc\")\nrequests.get(\"/fake/doc2\")\n\"\"\"\n# @router.post(\"/fake/c\")\n" +
			"@app.get(\"/api/v1/users/{user_id}\")\ndef get_u(user_id): return \"/foo/bar\"\n" +
			"@router.post(\"/api/v1/orders\")\ndef mk(): return requests.get(f\"{base}/api/v1/users/{uid}\")\n" +
			"@bp.route(\"/api/v1/items/<int:item_id>\", methods=[\"PUT\", \"DELETE\"])\ndef mut(item_id): return httpx.post(\"https://api.svc/api/v1/orders\")\n" +
			"@bp.route(\"/health\")\ndef ok(): return \"ok\"\n"
		pRefs := ExtractRouteRefs("svc/routes.py", pySrc)
		assertHasBoundaryRefs(t, "py", pRefs, "route", [][2]string{
			{def, "GET:/api/v1/users/{param}"}, {def, "POST:/api/v1/orders"}, {def, "PUT:/api/v1/items/{param}"},
			{def, "DELETE:/api/v1/items/{param}"}, {def, "ANY:/health"}, {ref, "GET:/api/v1/users/{param}"},
			{ref, "POST:/api/v1/orders"},
		})
		assertNoRefSub(t, "py", pRefs, "fake", "foo/bar")
	})

	t.Run("openapi_and_non_openapi_negative", func(t *testing.T) {
		t.Parallel()
		yamlSpec := strings.Join([]string{
			"openapi: 3.0.3",
			"paths:",
			"  /api/v1/users/{id}:",
			"    get:",
			"      summary: G",
			"      description: |",
			"        post:",
			"          summary: not a real route",
			"        /fake/block:",
			"          put:",
			"            summary: still description",
			"      responses:",
			"        '200':",
			"          content:",
			"            application/json:",
			"              schema:",
			"                properties:",
			"                  options:",
			"                    type: string",
			"                  head:",
			"                    type: string",
			"    delete:",
			"      summary: D",
			"  /api/v1/orders:",
			"    post:",
			"      summary: P",
			"  /v1/orders/{id}:cancel:",
			"    post:",
			"      summary: Cancel",
		}, "\n") + "\n"
		yRefs := ExtractRouteRefs("api/openapi.yaml", yamlSpec)
		assertHasBoundaryRefs(t, "yaml", yRefs, "route", [][2]string{
			{"doc_ref", "GET:/api/v1/users/{param}"},
			{"doc_ref", "DELETE:/api/v1/users/{param}"},
			{"doc_ref", "POST:/api/v1/orders"},
			{"doc_ref", "POST:/v1/orders/{param}:cancel"},
		})
		assertNoExactRefs(t, "yaml", yRefs,
			"OPTIONS:/api/v1/users/{param}",
			"HEAD:/api/v1/users/{param}",
			"POST:/api/v1/users/{param}",
		)
		assertNoRefSub(t, "yaml", yRefs, "fake")
		jRefs := ExtractRouteRefs("api/openapi.json", `{"openapi":"3.1.0","paths":{"/api/v1/items/{id}":{"patch":{"summary":"P"}}}}`)
		assertHasBoundaryRefs(t, "json", jRefs, "route", [][2]string{{"doc_ref", "PATCH:/api/v1/items/{param}"}})
		if got := ExtractRouteRefs(".github/workflows/ci.yml", "name: ci\non:\n  push:\n    paths:\n      - 'cmd/**'\n"); len(got) != 0 {
			t.Errorf("non-OpenAPI YAML emitted refs: %+v", got)
		}
		if got := ExtractRouteRefs("package.json", `{"name":"web","paths":{"/foo":{"get":true}}}`); len(got) != 0 {
			t.Errorf("non-OpenAPI JSON emitted refs: %+v", got)
		}
	})
}

func TestBoundaryEnvAndSQL(t *testing.T) {
	t.Parallel()

	t.Run("env_keys_and_secret_file_refusal", func(t *testing.T) {
		t.Parallel()
		const def, ref = KindBoundaryDef, KindBoundaryRef
		gRefs := ExtractBoundaryRefs("internal/cfg/cfg.go", "package cfg\nimport (\"os\";\"syscall\")\n// os.Getenv(\"FAKE_C\")\nfunc Load() {\n"+
			"_ = os.Getenv(\"DATABASE_URL\"); _, _ = os.LookupEnv(\"API_TOKEN\"); _, _ = syscall.Getenv(\"SERVICE_PORT\")\n"+
			"_ = os.Getenv(\"PATH\"); _ = os.Getenv(\"HOME\"); _ = os.Getenv(\"GOPATH\"); _ = os.Getenv(\"TZ\"); _ = os.Getenv(\"AB\")\n}\n")
		assertHasBoundaryRefs(t, "go-env", gRefs, "env", [][2]string{{ref, "DATABASE_URL"}, {ref, "API_TOKEN"}, {ref, "SERVICE_PORT"}})
		assertNoRefSub(t, "go-env", gRefs, "PATH", "HOME", "GOPATH", "TZ", "FAKE")

		tRefs := ExtractBoundaryRefs("web/cfg.ts", "// process.env.FAKE_TS\nconst a=process.env.DATABASE_URL,b=process.env[\"STRIPE_KEY\"],c=import.meta.env.VITE_API_URL,p=process.env.PATH;\n")
		assertHasBoundaryRefs(t, "ts-env", tRefs, "env", [][2]string{{ref, "DATABASE_URL"}, {ref, "STRIPE_KEY"}, {ref, "VITE_API_URL"}})
		assertNoRefSub(t, "ts-env", tRefs, "PATH", "FAKE")

		pRefs := ExtractBoundaryRefs("svc/cfg.py", "# os.getenv(\"FAKE_PY\")\nimport os\na=os.getenv(\"DATABASE_URL\")\nb=os.environ[\"REDIS_URL\"]\nc=os.environ.get(\"JWT_SECRET\")\nu=os.getenv(\"USER\")\n")
		assertHasBoundaryRefs(t, "py-env", pRefs, "env", [][2]string{{ref, "DATABASE_URL"}, {ref, "REDIS_URL"}, {ref, "JWT_SECRET"}})
		assertNoRefSub(t, "py-env", pRefs, "USER", "FAKE")

		eRefs := ExtractBoundaryRefs(".env.example", "# COMMENTED_OUT=1\nDATABASE_URL=postgres://localhost/app\nexport API_HOST=example.internal\nPATH=/usr/bin\n")
		assertHasBoundaryRefs(t, "env-tpl", eRefs, "env", [][2]string{{def, "DATABASE_URL"}, {def, "API_HOST"}})
		assertNoRefSub(t, "env-tpl", eRefs, "localhost", "example.internal", "PATH", "COMMENTED")

		// SECURITY INVARIANT: .env and .env.* (except templates) MUST emit ZERO refs.
		envFixture := "DATABASE_URL=postgres://db.internal/app\nCUSTOM_CONFIG_FLAG=enabled\n"
		for _, p := range []string{".env", ".env.local", ".env.production", "svc/.env", "svc/.env.development"} {
			if got := ExtractBoundaryRefs(p, envFixture); len(got) != 0 {
				t.Errorf("SECURITY: %s emitted boundary refs: %+v", p, got)
			}
			if _, refs := ExtractSymbolsAndRefs(p, envFixture); len(refs) != 0 {
				t.Errorf("SECURITY: ExtractSymbolsAndRefs(%s) emitted refs: %+v", p, refs)
			}
		}
	})

	t.Run("sql_tables_and_negative_prose", func(t *testing.T) {
		t.Parallel()
		const def, ref = KindBoundaryDef, KindBoundaryRef
		sqlText := "-- CREATE TABLE fake_c (id INT);\n/* SELECT * FROM fake_b */\n" +
			"CREATE TABLE IF NOT EXISTS public.user_accounts (id BIGSERIAL PRIMARY KEY);\n" +
			"WITH active_users AS (SELECT id FROM user_accounts)\n" +
			"SELECT a.id FROM active_users a JOIN order_items oi ON oi.user_id = a.id;\n" +
			"INSERT INTO audit_logs (msg) VALUES ('ok');\nUPDATE user_accounts SET active=true;\nDELETE FROM expired_tokens WHERE id=2;\n"
		sRefs := ExtractBoundaryRefs("migrations/001.sql", sqlText)
		assertHasBoundaryRefs(t, "sql", sRefs, "table", [][2]string{
			{def, "user_accounts"}, {ref, "user_accounts"}, {ref, "order_items"}, {ref, "audit_logs"}, {ref, "expired_tokens"},
		})
		assertNoRefSub(t, "sql", sRefs, "fake", "active_users", "select", "dual")

		gRefs := ExtractBoundaryRefs("internal/repo/repo.go", "package repo\nfunc Q() {\n"+
			"_ = \"CREATE TABLE IF NOT EXISTS invoices (id INT)\"\n"+
			"_ = \"SELECT i.id FROM invoices i JOIN customers c ON c.id = i.cid WHERE i.open = 1\"\n"+
			"_ = \"Would you like to select an item from the menu?\"\n"+
			"_ = \"Failed to create table layout\"\n"+
			"_ = \"Failed to insert into queue (full)\"\n"+
			"_ = \"Cannot delete from cache; retry later\"\n"+
			"_ = \"select an item from the menu\"\n_ = \"update user settings from config\"\n"+
			"_ = \"cannot delete from cache\"\n_ = \"join us on Friday\"\n}\n")
		assertHasBoundaryRefs(t, "go-sql", gRefs, "table", [][2]string{{def, "invoices"}, {ref, "invoices"}, {ref, "customers"}})
		for _, r := range gRefs {
			if r.ToPkg == "table" && r.ToName != "invoices" && r.ToName != "customers" {
				t.Errorf("unexpected prose SQL table ref: %+v", r)
			}
		}

		pySQL := "r\"\"\"\nSELECT * FROM fake_rawdoc WHERE id = 1\n\"\"\"\n" +
			"x = \"SELECT id FROM py_orders WHERE id = 1\"\n" +
			"y = `SELECT * FROM fake_bt WHERE id = 1`\n" +
			"SCHEMA_SQL = (\n" +
			"    \"\"\"\n" +
			"    -- step 1) create notes table # keep hash\n" +
			"    CREATE TABLE IF NOT EXISTS notes (id INTEGER PRIMARY KEY)\n" +
			"    \"\"\",\n" +
			"    \"\"\"\n" +
			"    -- unbalanced ( paren inside retained multiline SQL\n" +
			"    CREATE TABLE IF NOT EXISTS note_tags (note_id INT, tag_id INT)\n" +
			"    \"\"\",\n" +
			")\n" +
			"def helper():\n" +
			"    \"\"\"Docstring example: CREATE TABLE fake_docstring_tbl (id INT)\"\"\"\n" +
			"    return 1\n"
		pySQLRefs := ExtractBoundaryRefs("svc/repo.py", pySQL)
		assertHasBoundaryRefs(t, "py-sql", pySQLRefs, "table", [][2]string{
			{ref, "py_orders"}, {def, "notes"}, {def, "note_tags"},
		})
		assertNoRefSub(t, "py-sql", pySQLRefs, "fake_rawdoc", "fake_bt", "fake_docstring_tbl")

		pyStdlibRoutes := strings.Join([]string{
			`"""Module docstring: if method == "GET" and path == "/v1/ignored": pass"""`,
			`ROUTES = {("DELETE", "/v1/items"): handle_del}`,
			`def dispatch(method, path):`,
			`    """Docstring: if path == "/v1/doc_ignored" and method == "GET": pass"""`,
			`    if method == "GET" and path == "/v1/notes":`,
			`        return 200`,
			`    elif path == "/v1/notes" and method == "POST":`,
			`        return 201`,
			`    elif method == "GET" and path.startswith("/v1/items/"):`,
			`        return 200`,
			`    elif path.startswith("/v1/notes/") and method == "DELETE":`,
			`        return 204`,
			`class Handler:`,
			"\tdef do_PATCH(self):",
			"\t\tif self.path.startswith(\"/v1/notes/\"):",
			"\t\t\treturn 200",
			"\tdef other(self):",
			"\t\tif self.path == \"/v1/not_a_route\":",
			"\t\t\treturn 0",
		}, "\n")
		pyRouteRefs := ExtractRouteRefs("app/routes.py", pyStdlibRoutes)
		assertHasBoundaryRefs(t, "py-stdlib", pyRouteRefs, "route", [][2]string{
			{def, "DELETE:/v1/items"},
			{def, "GET:/v1/notes"},
			{def, "POST:/v1/notes"},
			{def, "GET:/v1/items/{param}"},
			{def, "DELETE:/v1/notes/{param}"},
			{def, "PATCH:/v1/notes/{param}"},
		})
		assertNoRefSub(t, "py-stdlib", pyRouteRefs, "ignored", "not_a_route")
	})

	t.Run("multiline_sql_and_quote_line_numbers", func(t *testing.T) {
		t.Parallel()
		const def, ref = KindBoundaryDef, KindBoundaryRef
		multiSQL := strings.Join([]string{
			"CREATE TABLE",
			"  users (",
			"    id INT,",
			"    note TEXT DEFAULT 'line1",
			"line2",
			"line3'",
			"  );",
			"UPDATE users",
			"SET active = 1;",
			"SELECT id",
			"FROM",
			"  orders;",
		}, "\n")
		refs := ExtractBoundaryRefs("migrations/002.sql", multiSQL)
		for _, want := range []struct {
			kind, name string
			line       int
		}{
			{def, "users", 1},
			{ref, "users", 8},
			{ref, "orders", 11},
		} {
			if !hasSymRefAtLine(refs, want.kind, "table", want.name, want.line) {
				t.Errorf("multiline sql missing (%s,table,%s)@line %d; got %+v", want.kind, want.name, want.line, refs)
			}
		}
	})
}

func seedBoundaryGraphDB(t *testing.T, project string, fixtures map[string]string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", sqliteutil.DSN(filepath.Join(t.TempDir(), "search.db")))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	schema := `CREATE TABLE blobs (oid TEXT PRIMARY KEY, line_count INT);
		CREATE TABLE files (project TEXT, path TEXT, oid TEXT);
		CREATE TABLE symbols (oid TEXT, name TEXT, recv TEXT, kind TEXT, pkg TEXT, start_line INT, end_line INT, sig TEXT, exported INT, body_hash TEXT);
		CREATE TABLE sym_refs (oid TEXT, from_sym TEXT, to_pkg TEXT, to_name TEXT, kind TEXT, confidence TEXT, weight REAL, line INT);`
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatalf("seedBoundaryGraphDB %q: %v", q, err)
		}
	}
	exec(schema)
	for p, content := range fixtures {
		oid := HashString(p)
		exec(`INSERT INTO blobs(oid, line_count) VALUES (?, ?)`, oid, len(SplitLines(content)))
		exec(`INSERT INTO files(project, path, oid) VALUES (?, ?, ?)`, project, p, oid)
		syms, refs := ExtractSymbolsAndRefsForIndex(p, content)
		for _, sy := range syms {
			exec(`INSERT INTO symbols VALUES (?,?,?,?,?,?,?,?,?,?)`, oid, sy.Name, sy.Recv, sy.Kind, sy.Pkg, sy.StartLine, sy.EndLine, sy.Sig, sy.Exported, sy.BodyHash)
		}
		for _, r := range refs {
			exec(`INSERT INTO sym_refs VALUES (?,?,?,?,?,?,?,?)`, oid, r.FromSym, r.ToPkg, r.ToName, r.Kind, r.Confidence, r.Weight, r.Line)
		}
	}
	return db
}

func TestBoundaryDocs(t *testing.T) {
	t.Parallel()

	t.Run("markdown_doc_refs_and_negative_corpus", func(t *testing.T) {
		t.Parallel()
		md := strings.Join([]string{
			"# API Guide",
			"Call `GET /api/v1/users/{id}` or `POST /api/v1/orders/:orderId`.",
			"Call POST /api/v1/users. Also see GET /api/v1/items: and `HEAD /api/v1/health`.",
			"Run git diff HEAD /etc/hosts to inspect changes.",
			"| Method | Path |", "| --- | --- |", "| DELETE | /api/v1/users/{id} |",
			"Configure `DATABASE_URL` and `APP_ENV` before running `--impact-diff`.",
			"See https://example.com/api/v1/ignored and `PATH`, `HOME`, `JSON`, `HTTP`, `API`.",
			"```sh", "# GET /api/v1/fenced_ignored", "export FENCED_ENV_VAR=1", "```",
		}, "\n")
		refs := ExtractBoundaryRefs("docs/api.md", md)
		assertHasBoundaryRefs(t, "md-r", refs, "route", [][2]string{
			{"doc_ref", "GET:/api/v1/users/{param}"},
			{"doc_ref", "POST:/api/v1/orders/{param}"},
			{"doc_ref", "POST:/api/v1/users"},
			{"doc_ref", "GET:/api/v1/items"},
			{"doc_ref", "HEAD:/api/v1/health"},
			{"doc_ref", "DELETE:/api/v1/users/{param}"},
		})
		assertHasBoundaryRefs(t, "md-e", refs, "env", [][2]string{{"doc_ref", "DATABASE_URL"}, {"doc_ref", "APP_ENV"}})
		for _, r := range refs {
			if r.ToPkg == "flag" || r.ToName == "--impact-diff" {
				t.Errorf("md: unlinked flag doc_ref should not be emitted: %+v", r)
			}
		}
		assertNoExactRefs(t, "md", refs, "POST:/api/v1/users.", "GET:/api/v1/items:", "PATH", "HOME", "JSON", "HTTP", "API")
		assertNoRefSub(t, "md", refs, "ignored", "FENCED", "/etc/hosts")
	})

	t.Run("symless_same_line_no_collision", func(t *testing.T) {
		t.Parallel()
		db := seedBoundaryGraphDB(t, "/repo", map[string]string{
			"api/users.go": "package api\nimport \"net/http\"\nfunc RegisterUsers(mux *http.ServeMux) {\n" +
				"mux.HandleFunc(\"GET /api/v1/users/{id}\", getUser)\n}\nfunc getUser(w http.ResponseWriter, r *http.Request) {}\n",
			"api/openapi-a.yaml": "openapi: 3.0.3\npaths:\n  /api/v1/users/{id}:\n    get:\n      summary: A\n",
			"api/openapi-b.yaml": "openapi: 3.0.3\npaths:\n  /api/v1/users/{id}:\n    get:\n      summary: B\n",
			"docs/a.md":          "Use `GET /api/v1/users/{id}`.\n",
			"docs/b.md":          "Call `GET /api/v1/users/{id}`.\n",
		})
		g, err := BuildSymGraphFromDB(db, []string{"/repo"}, nil, true)
		if err != nil {
			t.Fatal(err)
		}
		idxs := g.ByName["RegisterUsers"]
		if len(idxs) != 1 {
			t.Fatalf("expected 1 RegisterUsers symbol, got %d", len(idxs))
		}
		regIdx := idxs[0]
		gotPaths := map[string]bool{}
		for _, e := range g.In[regIdx] {
			gotPaths[e.FromPath] = true
		}
		direct, _, _ := g.collectReverseBlast(idxs, map[string]bool{})
		joined := strings.Join(direct, "\n")
		for _, want := range []string{"api/openapi-a.yaml", "api/openapi-b.yaml", "docs/a.md", "docs/b.md"} {
			if !gotPaths[want] {
				t.Errorf("g.In[RegisterUsers] missing symbol-less caller %q; got %+v", want, g.In[regIdx])
			}
			if !strings.Contains(joined, want) {
				t.Errorf("reverse blast missing symbol-less caller %q; direct=%v", want, direct)
			}
		}
		if g.Syms[regIdx].InRefs < 4 {
			t.Errorf("RegisterUsers InRefs=%d, want >= 4", g.Syms[regIdx].InRefs)
		}
	})

	t.Run("sym_graph_contract_neighbor_linking", func(t *testing.T) {
		t.Parallel()
		db := seedBoundaryGraphDB(t, "/repo", map[string]string{
			"api/users.go": "package api\nimport (\"net/http\";\"os\")\nfunc RegisterUsers(mux *http.ServeMux) {\n" +
				"_ = os.Getenv(\"DATABASE_URL\"); _ = \"SELECT id FROM users WHERE id = ?\"\n" +
				"mux.HandleFunc(\"GET /api/v1/users/{id}\", getUser)\n}\nfunc getUser(w http.ResponseWriter, r *http.Request) {}\n",
			"web/client.ts":    "export async function fetchUser(id: string) { return fetch(`/api/v1/users/${id}`); }\n",
			"api/openapi.yaml": "openapi: 3.0.3\npaths:\n  /api/v1/users/{id}:\n    get:\n      summary: Get\n",
			"docs/api.md":      "# Users API\nUse `GET /api/v1/users/{id}` with `DATABASE_URL`.\n",
			".env.example":     "DATABASE_URL=postgres://localhost/app\n",
			"migrations/1.sql": "CREATE TABLE IF NOT EXISTS users (id INT PRIMARY KEY);\n",
		})
		g, err := BuildSymGraphFromDB(db, []string{"/repo"}, nil, true)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range []struct {
			file, peer, kind, name string
			w                      float64
		}{
			{"api/users.go", "web/client.ts", "route", "GET:/api/v1/users/{param}", 0.90},
			{"api/users.go", "api/openapi.yaml", "route", "GET:/api/v1/users/{param}", 0.85},
			{"api/users.go", "docs/api.md", "route", "GET:/api/v1/users/{param}", 0.85},
			{".env.example", "api/users.go", "env", "DATABASE_URL", 0.90},
			{".env.example", "docs/api.md", "env", "DATABASE_URL", 0.85},
			{"migrations/1.sql", "api/users.go", "table", "users", 0.90},
		} {
			found := false
			for _, e := range g.BoundaryEdges {
				if e.FromPath != c.file && e.ToPath != c.file {
					continue
				}
				if boundaryPeerPath(e, c.file) == c.peer && e.NodeKind == c.kind && e.NodeName == c.name && math.Abs(e.Weight-c.w) < 1e-9 {
					found = true
				}
			}
			if !found {
				t.Errorf("missing neighbor %s <-> %s (%s:%s %.2f); got %+v", c.file, c.peer, c.kind, c.name, c.w, g.BoundaryEdges)
			}
		}

		direct, _, _ := g.collectReverseBlast(g.ByName["RegisterUsers"], map[string]bool{})
		joined := strings.Join(direct, "\n")
		for _, wantPath := range []string{"web/client.ts", "api/openapi.yaml", "docs/api.md"} {
			if !strings.Contains(joined, wantPath) {
				t.Errorf("reverse blast on RegisterUsers missing %q; direct=%v", wantPath, direct)
			}
		}

		gNoDocs, err := BuildSymGraphFromDB(db, []string{"/repo"}, nil, false)
		if err != nil {
			t.Fatal(err)
		}
		foundClient, foundOpenAPI := false, false
		for _, e := range gNoDocs.BoundaryEdges {
			if e.FromPath != "api/users.go" && e.ToPath != "api/users.go" {
				continue
			}
			peer := boundaryPeerPath(e, "api/users.go")
			foundClient = foundClient || peer == "web/client.ts"
			foundOpenAPI = foundOpenAPI || peer == "api/openapi.yaml"
		}
		if !foundClient || foundOpenAPI {
			t.Errorf("includeDocs=false expected client=true openapi=false, got client=%v openapi=%v", foundClient, foundOpenAPI)
		}
	})
}

func TestStripPyCommentsClosingLine(t *testing.T) {
	t.Parallel()
	src := strings.Join([]string{
		`SCHEMA = (`,
		`    """`,
		`    -- # kept hash inside string`,
		`    CREATE TABLE IF NOT EXISTS notes (id INT)`,
		`    """ + os.getenv("LIVE_CLOSING_ENV")  # os.getenv("FAKE_CLOSING_ENV") requests.get("/v1/fake-closing")`,
		`)`,
	}, "\n")
	cleaned := stripPyCommentsAndDocstrings(src)
	if !strings.Contains(cleaned, "# kept hash inside string") {
		t.Errorf("stripPyCommentsAndDocstrings dropped in-string hash: %q", cleaned)
	}
	if strings.Contains(cleaned, "FAKE_CLOSING_ENV") || strings.Contains(cleaned, "/v1/fake-closing") {
		t.Errorf("stripPyCommentsAndDocstrings retained trailing comment on closing line: %q", cleaned)
	}
	refs := ExtractBoundaryRefs("svc/repo.py", src)
	assertHasBoundaryRefs(t, "py-closing-tbl", refs, "table", [][2]string{{KindBoundaryDef, "notes"}})
	assertHasBoundaryRefs(t, "py-closing-env", refs, "env", [][2]string{{KindBoundaryRef, "LIVE_CLOSING_ENV"}})
	assertNoRefSub(t, "py-closing", refs, "FAKE_CLOSING_ENV", "fake-closing")
}

func TestOpenAPILeadingExtensionKey(t *testing.T) {
	t.Parallel()
	spec := strings.Join([]string{
		"openapi: 3.0.3",
		"paths:",
		"  x-internal:",
		"    enabled: true",
		"    /fake/nested:",
		"      get:",
		"        summary: Nested inside extension must not parse",
		"  x-version: 1",
		"  /api/v1/users/{id}:",
		"    get:",
		"      summary: Get user",
		"  /api/v1/orders:",
		"    post:",
		"      summary: Create order",
	}, "\n") + "\n"
	refs := ExtractRouteRefs("api/openapi.yaml", spec)
	assertHasBoundaryRefs(t, "openapi-ext", refs, "route", [][2]string{
		{KindDocRef, "GET:/api/v1/users/{param}"},
		{KindDocRef, "POST:/api/v1/orders"},
	})
	assertNoRefSub(t, "openapi-ext", refs, "fake")
}
