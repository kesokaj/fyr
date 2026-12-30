package symgraph

import (
	"slices"
	"strings"
	"testing"
)

func pyBoundaryFuzzSeeds() []string {
	return []string{
		// Empty, whitespace, comments, and control characters.
		"",
		"   \n\t\n",
		"# @app.get('/fake/comment')\n# app.include_router(r, prefix='/fake')\n",
		"x = 1\r\n# trailing crlf comment\r\n",
		"x = 'a'\rx = 'b' # bare CR\r",
		"x = \"nul\x00byte\" # comment\n",
		// Triple-quoted docstrings (''' and """) with prefixes and edge cases.
		"\"\"\"\n@app.get(\"/fake/doc\")\nrequests.get(\"/fake/doc2\")\n\"\"\"\n@app.get(\"/v1/users/{id}\")\ndef get_user(): pass\n",
		"'''\n@app.post('/fake/single-doc')\n'''\n@app.post('/v1/orders')\ndef create_order(): pass\n",
		"r\"\"\"\n@app.delete(\"/fake/raw\")\n\"\"\"\nrf\"\"\"\n@app.put(\"/fake/rf\")\n\"\"\"\nb'''\n@app.patch('/fake/bytes')\n'''\n",
		`"""single line docstring with @app.get("/fake/one-liner")"""` + "\n@app.get(\"/v1/live\")\ndef live(): pass\n",
		"\"\"\"\nunclosed triple double docstring\n@app.get(\"/fake/unclosed\")\n",
		"'''\nunclosed triple single docstring\n@app.get('/fake/unclosed2')\n",
		"\"\"\"doc with ''' inside\"\"\"\n@app.get(\"/v1/after-nested\")\ndef after(): pass\n",
		// Closing line with retained multiline triple-quoted SQL + trailing '#' comment.
		strings.Join([]string{
			`SCHEMA = (`,
			`    """`,
			`    -- # kept hash inside string`,
			`    CREATE TABLE IF NOT EXISTS notes (id INT)`,
			`    """ + os.getenv("LIVE_CLOSING_ENV")  # os.getenv("FAKE_CLOSING_ENV") requests.get("/v1/fake-closing")`,
			`)`,
		}, "\n"),
		// Trailing '#' comments vs '#' inside single/double/triple-quoted strings.
		`x = "keep # hash" + 'also # hash'  # @app.get("/fake/after-hash")`,
		`x = "escaped \" # still string"  # os.getenv("FAKE_ENV")`,
		`x = 'escaped \' # still string'  # requests.get("/fake/escaped")`,
		`msg = """triple # hash"""  # @app.post("/fake/after-inline-triple")`,
		// FastAPI and Flask route decorators and prefix mounts.
		strings.Join([]string{
			`# app.include_router(dead, prefix='/commented-py')`,
			`app.include_router(users_router, prefix="/v1/{tenant}")`,
			`app.include_router(`,
			`    notes_router,`,
			`    prefix='/v2/notes',`,
			`)`,
			`app.register_blueprint(bp, url_prefix="/v3/<int:org_id>")`,
			`app.include_router(root_router, prefix="/")`,
			`@app.get("/v1/users/{user_id}")`,
			`def get_u(user_id): return requests.get(f"{base}/v1/orders/{user_id}")`,
			`@bp.route("/v1/items/<int:item_id>", methods=["PUT", "DELETE"])`,
			`def mut(item_id): return httpx.request("PATCH", "/v1/items/" + str(item_id))`,
			`@bp.route("/health")`,
			`def ok(): return "ok"`,
		}, "\n"),
		// Python stdlib HTTP dispatch patterns.
		strings.Join([]string{
			`class Handler(BaseHTTPRequestHandler):`,
			`    def do_GET(self):`,
			`        if self.path == "/healthz":`,
			`            return`,
			`        if self.path.startswith("/v1/items/"):`,
			`            return`,
			`    def do_POST(self):`,
			`        if self.path == "/v1/events":`,
			`            return`,
			`ROUTES = {("DELETE", "/v1/sessions/{id}"): drop_session}`,
			`if method == "PUT" and path == "/v1/profile": pass`,
			`if self.path.startswith("/v1/files/") and method == "GET": pass`,
		}, "\n"),
		// SQL strings in Python (triple-quoted, single/double-quoted, CTEs, SQL comments).
		strings.Join([]string{
			`SQL_CREATE = """`,
			`-- CREATE TABLE fake_comment_tbl (id INT);`,
			`/* SELECT * FROM fake_block_tbl; */`,
			`CREATE TABLE IF NOT EXISTS audit_events (id INT PRIMARY KEY);`,
			`"""`,
			`SQL_QUERY = '''`,
			`WITH recent_orders AS (SELECT id, user_id FROM raw_orders)`,
			`SELECT r.id FROM recent_orders r JOIN users u ON r.user_id = u.id;`,
			`'''`,
			`db.execute("INSERT INTO ledger_entries (id) VALUES (?);")`,
			`db.execute('UPDATE accounts SET active = 1 WHERE id = ?')`,
			`db.execute("DELETE FROM sessions WHERE expired = 1;")`,
			`dsn = os.getenv("DATABASE_URL")`,
			`env = os.environ["APP_ENV"]`,
		}, "\n"),
		// Bracket depth edge cases with triple quotes and comments.
		"call(\n    \"\"\"\n    SELECT id FROM inside_paren_tbl WHERE id = 1\n    \"\"\",\n)\n",
		"x = [\"\"\"unclosed in list\nCREATE TABLE list_tbl (id INT)\n",
		"x = (\n    '''\n    SELECT id FROM single_paren_tbl WHERE id = 1\n    ''' # trailing comment\n)\n",
	}
}

func assertPyStripInvariants(t *testing.T, text, clean string) {
	t.Helper()
	if clean2 := stripPyCommentsAndDocstrings(text); clean2 != clean {
		t.Fatalf("non-deterministic stripPyCommentsAndDocstrings on %q: %q != %q", text, clean, clean2)
	}
	lines := SplitLines(text)
	if len(lines) == 0 {
		if clean != "" {
			t.Fatalf("empty SplitLines produced non-empty cleaned output %q for %q", clean, text)
		}
		return
	}
	if gotLines := strings.Count(clean, "\n") + 1; gotLines != len(lines) {
		t.Fatalf("line count changed: got %d, want %d for %q", gotLines, len(lines), text)
	}
	if len(clean) > len(text) {
		t.Fatalf("cleaned output grew (%d > %d) for %q", len(clean), len(text), text)
	}
}

func assertCanonicalRouteSpec(t *testing.T, label, spec string) {
	t.Helper()
	method, routePath, ok := strings.Cut(spec, ":")
	if !ok {
		t.Fatalf("%s: route spec missing method delimiter: %q", label, spec)
	}
	if !validHTTPMethods[method] {
		t.Fatalf("%s: invalid HTTP method %q in %q", label, method, spec)
	}
	if !strings.HasPrefix(routePath, "/") {
		t.Fatalf("%s: route path must start with '/': %q", label, spec)
	}
	if renorm, ok := NormalizeRouteSpec(method, routePath); !ok || renorm != spec {
		t.Fatalf("%s: non-canonical route spec %q (re-normalized: %q, %v)", label, spec, renorm, ok)
	}
}

func assertPyTableNameValid(t *testing.T, name string) {
	t.Helper()
	if len(name) < 2 || name[0] < 'a' || name[0] > 'z' {
		t.Fatalf("invalid SQL table boundary name %q", name)
	}
	for i := 1; i < len(name); i++ {
		c := name[i]
		if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_') {
			t.Fatalf("invalid byte %q in SQL table boundary name %q", c, name)
		}
	}
}

func assertPyBoundaryRefsValid(t *testing.T, text string, refs []SymRefRow) {
	t.Helper()
	maxLine := len(SplitLines(text))
	if maxLine == 0 && len(refs) != 0 {
		t.Fatalf("empty input emitted %d refs: %+v", len(refs), refs)
	}
	type refKey struct {
		from, pkg, name, kind string
		line                  int
	}
	seen := make(map[refKey]bool, len(refs))
	for _, r := range refs {
		if r.FromSym == "" || r.ToName == "" {
			t.Fatalf("empty FromSym or ToName in %+v", r)
		}
		if r.Line < 1 || r.Line > maxLine {
			t.Fatalf("line %d out of range [1..%d] in %+v", r.Line, maxLine, r)
		}
		if r.Weight <= 0 {
			t.Fatalf("non-positive weight %v in %+v", r.Weight, r)
		}
		if r.Kind != KindBoundaryDef && r.Kind != KindBoundaryRef {
			t.Fatalf("unexpected Kind %q in %+v", r.Kind, r)
		}
		k := refKey{r.FromSym, r.ToPkg, r.ToName, r.Kind, r.Line}
		if seen[k] {
			t.Fatalf("duplicate SymRefRow %+v", r)
		}
		seen[k] = true
		switch r.ToPkg {
		case "route":
			assertCanonicalRouteSpec(t, "ExtractBoundaryRefs", r.ToName)
		case "env":
			if !isValidBoundaryEnvKey(r.ToName) {
				t.Fatalf("invalid env key %q in %+v", r.ToName, r)
			}
		case "table":
			assertPyTableNameValid(t, r.ToName)
		default:
			t.Fatalf("unexpected ToPkg %q in %+v", r.ToPkg, r)
		}
	}
}

func assertPyRouteRefsMatchBoundary(t *testing.T, allRefs, routeRefs []SymRefRow) {
	t.Helper()
	var want []SymRefRow
	for _, r := range allRefs {
		if r.ToPkg == "route" {
			want = append(want, r)
		}
	}
	if !slices.Equal(want, routeRefs) {
		t.Fatalf("ExtractRouteRefs mismatch vs route subset of ExtractBoundaryRefs:\ngot:  %+v\nwant: %+v", routeRefs, want)
	}
}

func assertPyPrefixMountsValid(t *testing.T, text string, mounts []string) {
	t.Helper()
	if mounts2 := ExtractRoutePrefixMounts("svc/app.py", text); !slices.Equal(mounts, mounts2) {
		t.Fatalf("non-deterministic ExtractRoutePrefixMounts: %v != %v", mounts, mounts2)
	}
	seen := make(map[string]bool, len(mounts))
	for _, m := range mounts {
		if seen[m] {
			t.Fatalf("duplicate prefix mount %q in %v", m, mounts)
		}
		seen[m] = true
		assertCanonicalRouteSpec(t, "ExtractRoutePrefixMounts", m)
		if _, p, _ := strings.Cut(m, ":"); p == "/" {
			t.Fatalf("root '/' prefix mount must not be emitted: %q", m)
		}
	}
}

func FuzzExtractPyBoundaryAndComments(f *testing.F) {
	for _, seed := range pyBoundaryFuzzSeeds() {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, text string) {
		clean := stripPyCommentsAndDocstrings(text)
		assertPyStripInvariants(t, text, clean)

		all1 := ExtractBoundaryRefs("svc/app.py", text)
		all2 := ExtractBoundaryRefs("svc/app.py", text)
		if !slices.Equal(all1, all2) {
			t.Fatalf("non-deterministic ExtractBoundaryRefs: %+v != %+v", all1, all2)
		}
		assertPyBoundaryRefsValid(t, text, all1)

		routes1 := ExtractRouteRefs("svc/app.py", text)
		routes2 := ExtractRouteRefs("svc/app.py", text)
		if !slices.Equal(routes1, routes2) {
			t.Fatalf("non-deterministic ExtractRouteRefs: %+v != %+v", routes1, routes2)
		}
		assertPyRouteRefsMatchBoundary(t, all1, routes1)

		mounts := ExtractRoutePrefixMounts("svc/app.py", text)
		assertPyPrefixMountsValid(t, text, mounts)
	})
}
