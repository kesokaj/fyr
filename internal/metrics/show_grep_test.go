package metrics

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestShowGrepAttributionSkipsLeadingCDExcludesPipe(t *testing.T) {
	t.Parallel()
	s := openT(t, filepath.Join(t.TempDir(), "metrics.db"))
	now := time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC)
	ts := now.Add(-2 * time.Hour).UnixMilli()
	root := "/proj/grep-cd"

	insertVerbs := func(sid, ext, cmd string) {
		t.Helper()
		for n, v := range Verb(cmd) {
			if _, err := s.db.Exec(`INSERT INTO step_verbs(session_id, ext_id, n, verb) VALUES (?, ?, ?, ?)`, sid, ext, n, v); err != nil {
				t.Fatalf("insert step_verbs %q: %v", cmd, err)
			}
		}
	}

	if _, err := s.db.Exec(`INSERT INTO sessions(id, vendor, project_root, started_at, ended_at) VALUES
		('M1', 'agy', ?, ?, ?),
		('S1', 'agy', ?, ?, ?)`,
		root, ts, ts+5000, root, ts+100, ts+4000); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE sessions SET parent_id = 'M1', agent_type = 'reviewer' WHERE id = 'S1'`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`INSERT INTO steps(session_id, ext_id, ts, kind, tool) VALUES
		('M1', 'm1', ?, 'tool', 'Bash'),
		('M1', 'm2', ?, 'tool', 'Bash'),
		('M1', 'm3', ?, 'tool', 'Bash'),
		('M1', 'm4', ?, 'tool', 'Bash'),
		('M1', 'm5', ?, 'tool', 'Bash'),
		('S1', 's1', ?, 'tool', 'Bash'),
		('S1', 's2', ?, 'tool', 'Bash')`,
		ts+10, ts+20, ts+30, ts+40, ts+50, ts+110, ts+120); err != nil {
		t.Fatal(err)
	}

	// Main session:
	// - m1: fyr search --slice (1 search)
	// - m2: cd dir && rg foo (1 grep: first non-cd verb is rg)
	// - m3: go test ./... | grep FAIL (0 grep: piped filter after go test)
	// - m4: cd dir && go test ./... | grep FAIL (0 grep: piped filter after cd + go test)
	// - m5: synthetic n=1 grep without n=0 (0 grep: non-zero verb index without leading cd)
	insertVerbs("M1", "m1", "fyr search --slice foo")
	insertVerbs("M1", "m2", "cd dir && rg foo")
	insertVerbs("M1", "m3", "go test ./... | grep FAIL")
	insertVerbs("M1", "m4", "cd dir && go test ./... | grep FAIL")
	if _, err := s.db.Exec(`INSERT INTO step_verbs(session_id, ext_id, n, verb) VALUES ('M1', 'm5', 1, 'grep')`); err != nil {
		t.Fatal(err)
	}

	// Reviewer subagent:
	// - s1: cd sub && grep -rn pat (1 grep)
	// - s2: cd sub && rg foo | grep bar (1 grep, never double-counted)
	insertVerbs("S1", "s1", "cd sub && grep -rn pat")
	insertVerbs("S1", "s2", "cd sub && rg foo | grep bar")

	cutoff := now.Add(-3 * time.Hour)
	sum, err := s.Show(ShowOptions{
		Since:    cutoff,
		Now:      now,
		SinceTag: "v9.11.0",
	})
	if err != nil {
		t.Fatalf("Show: %v", err)
	}

	// Total across M1 (1 grep) + S1 (2 grep) = 3 greps, 1 search.
	if sum.C.SQLiteVerbs["agy"] != 1 || sum.C.GrepCalls["agy"] != 3 {
		t.Fatalf("Summary overall sqlite=%d grep=%d, want 1, 3", sum.C.SQLiteVerbs["agy"], sum.C.GrepCalls["agy"])
	}
	if len(sum.Daily) != 1 || sum.Daily[0].GrepCalls["agy"] != 3 {
		t.Fatalf("Daily GrepCalls = %+v, want 3", sum.Daily)
	}
	if len(sum.Projects) != 1 || sum.Projects[0].SearchGrepRatio == nil || *sum.Projects[0].SearchGrepRatio != round4(1.0/3.0) {
		t.Fatalf("Projects SearchGrepRatio = %+v, want %.4f (1/3)", sum.Projects, round4(1.0/3.0))
	}

	roleGreps := map[string]int{}
	for _, r := range sum.AgentRoles {
		roleGreps[r.Role] = r.GrepCalls
	}
	if roleGreps["main"] != 1 || roleGreps["reviewer"] != 2 {
		t.Fatalf("AgentRoles GrepCalls = %v, want main=1 reviewer=2", roleGreps)
	}
	if sum.TagCohort == nil || sum.TagCohort.Post.GrepCalls != 3 || sum.TagCohort.Post.SQLiteVerbs != 1 {
		t.Fatalf("TagCohort.Post = %+v, want GrepCalls=3 SQLiteVerbs=1", sum.TagCohort)
	}
}

func TestShowSQLiteVerbCountsFyrAst(t *testing.T) {
	t.Parallel()
	// Direct validator checks (must-pass + must-fail, preserving historical sh-agent entries per PRD R4).
	for _, okVerb := range []string{"fyr ast --slice", "fyr ast --affected", "fyr ast", "fyr search --refs", "fyr index", "sh-agent search", "sh-agent index"} {
		if !isSQLiteVerb(okVerb) {
			t.Errorf("isSQLiteVerb(%q) = false, want true", okVerb)
		}
	}
	for _, badVerb := range []string{"fyr vet", "fyr status", "fyr astral", "grep -rn", ""} {
		if isSQLiteVerb(badVerb) {
			t.Errorf("isSQLiteVerb(%q) = true, want false", badVerb)
		}
	}

	s := openT(t, filepath.Join(t.TempDir(), "metrics.db"))
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	ts := now.Add(-2 * time.Hour).UnixMilli()
	root := "/proj/ast-ratio"
	if _, err := s.db.Exec(`INSERT INTO sessions(id, vendor, project_root, started_at, ended_at) VALUES ('A1', 'agy', ?, ?, ?)`, root, ts, ts+5000); err != nil {
		t.Fatal(err)
	}
	cmds := []string{"fyr ast --slice RenderGreeting", "fyr ast --affected Store", "fyr search --refs BUG-1", "fyr vet check", "rg RenderGreeting"}
	for i, cmd := range cmds {
		ext := "a" + string(rune('1'+i))
		if _, err := s.db.Exec(`INSERT INTO steps(session_id, ext_id, ts, kind, tool) VALUES ('A1', ?, ?, 'tool', 'Bash')`, ext, ts+int64(i+1)*10); err != nil {
			t.Fatal(err)
		}
		for n, v := range Verb(cmd) {
			if _, err := s.db.Exec(`INSERT INTO step_verbs(session_id, ext_id, n, verb) VALUES ('A1', ?, ?, ?)`, ext, n, v); err != nil {
				t.Fatalf("insert step_verbs %q: %v", cmd, err)
			}
		}
	}
	sum, err := s.Show(ShowOptions{Since: now.Add(-3 * time.Hour), Now: now})
	if err != nil {
		t.Fatalf("Show: %v", err)
	}
	if sum.C.SQLiteVerbs["agy"] != 3 || sum.C.GrepCalls["agy"] != 1 {
		t.Fatalf("SQLiteVerbs=%d GrepCalls=%d, want 3, 1", sum.C.SQLiteVerbs["agy"], sum.C.GrepCalls["agy"])
	}
	if sum.C.SearchGrepRatio["agy"] == nil || *sum.C.SearchGrepRatio["agy"] != 3.0 {
		t.Fatalf("SearchGrepRatio = %v, want 3.0", sum.C.SearchGrepRatio["agy"])
	}
	if len(sum.Projects) != 1 || sum.Projects[0].SearchGrepRatio == nil || *sum.Projects[0].SearchGrepRatio != 3.0 {
		t.Fatalf("Projects SearchGrepRatio = %+v, want 3.0", sum.Projects)
	}
}

func TestMetricsASTSearchAndBlockedGrepSplit(t *testing.T) {
	t.Parallel()
	s := openT(t, filepath.Join(t.TempDir(), "metrics.db"))
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	ts := now.Add(-2 * time.Hour).UnixMilli()
	root := "/proj/ast-grep-split"

	if _, err := s.db.Exec(`INSERT INTO sessions(id, vendor, project_root, started_at, ended_at) VALUES ('S1', 'agy', ?, ?, ?)`,
		root, ts, ts+60000); err != nil {
		t.Fatal(err)
	}

	type stepCase struct {
		ext    string
		tool   string
		cmd    string
		denied int
	}
	cases := []stepCase{
		{"e01", "Bash", "fyr ast --slice Foo", 0},
		{"e02", "Bash", "fyr ast --affected Bar", 1},
		{"e03", "Bash", "fyr search --refs BUG-1", 0},
		{"e04", "Bash", "fyr search --open", 1},
		{"e05", "Bash", "sh-agent search foo", 0},
		{"e06", "Bash", "fyr index --rebuild", 0},
		{"e07", "Bash", "git grep -n needle", 0},
		{"e08", "Bash", "git status", 0},
		{"e09", "Bash", "git diff", 1},
		{"e10", "Bash", "rg needle", 1},
		{"e11", "Bash", "cd sub && git grep needle", 1},
		{"e12", "Bash", "go test ./... | grep FAIL", 1},
		{"e13", "Grep", "", 0},
		{"e14", "Grep", "", 1},
	}
	for i, c := range cases {
		if _, err := s.db.Exec(`INSERT INTO steps(session_id, ext_id, ts, kind, tool, denied) VALUES ('S1', ?, ?, 'tool', ?, ?)`,
			c.ext, ts+int64(i+1)*100, c.tool, c.denied); err != nil {
			t.Fatalf("insert step %s: %v", c.ext, err)
		}
		for n, v := range Verb(c.cmd) {
			if _, err := s.db.Exec(`INSERT INTO step_verbs(session_id, ext_id, n, verb) VALUES ('S1', ?, ?, ?)`,
				c.ext, n, v); err != nil {
				t.Fatalf("insert step_verbs %s (%q): %v", c.ext, c.cmd, err)
			}
		}
	}

	sum, err := s.Show(ShowOptions{Since: now.Add(-3 * time.Hour), Now: now})
	if err != nil {
		t.Fatalf("Show: %v", err)
	}
	if sum.C.SQLiteVerbs["agy"] != 6 || sum.C.ASTVerbs["agy"] != 2 || sum.C.SearchVerbs["agy"] != 3 {
		t.Fatalf("verbs sqlite=%d ast=%d search=%d, want 6, 2, 3",
			sum.C.SQLiteVerbs["agy"], sum.C.ASTVerbs["agy"], sum.C.SearchVerbs["agy"])
	}
	if sum.C.GrepCalls["agy"] != 5 || sum.C.GrepBlocked["agy"] != 3 {
		t.Fatalf("grep total=%d blocked=%d, want 5, 3", sum.C.GrepCalls["agy"], sum.C.GrepBlocked["agy"])
	}
	if sum.C.SearchGrepRatio["agy"] == nil || *sum.C.SearchGrepRatio["agy"] != 1.2 {
		t.Fatalf("SearchGrepRatio = %v, want 1.2", sum.C.SearchGrepRatio["agy"])
	}
	if len(sum.Daily) != 1 || sum.Daily[0].SQLiteVerbs["agy"] != 6 || sum.Daily[0].GrepCalls["agy"] != 5 {
		t.Fatalf("Daily = %+v, want SQLiteVerbs=6 GrepCalls=5", sum.Daily)
	}
	if len(sum.Projects) != 1 || sum.Projects[0].SearchGrepRatio == nil || *sum.Projects[0].SearchGrepRatio != 1.2 {
		t.Fatalf("Projects SearchGrepRatio = %+v, want 1.2", sum.Projects)
	}
	if len(sum.AgentRoles) != 1 || sum.AgentRoles[0].SQLiteVerbs != 6 || sum.AgentRoles[0].GrepCalls != 5 {
		t.Fatalf("AgentRoles = %+v, want SQLiteVerbs=6 GrepCalls=5", sum.AgentRoles)
	}

	var mdBuf, htmlBuf, jsonBuf bytes.Buffer
	if err := RenderMarkdownReport(&mdBuf, sum, nil, now); err != nil {
		t.Fatalf("RenderMarkdownReport: %v", err)
	}
	if err := RenderReport(&htmlBuf, sum, nil, now); err != nil {
		t.Fatalf("RenderReport: %v", err)
	}
	if err := RenderJSONReport(&jsonBuf, sum, nil, now); err != nil {
		t.Fatalf("RenderJSONReport: %v", err)
	}

	md := mdBuf.String()
	ratioRow := "| Search : grep ratio (SQLite / grep) | 1.200 (6 / 5) |"
	astRow := "| AST vs Search verbs (ast / search) | 2 / 3 |"
	grepRow := "| Grep calls (allowed / blocked) | 2 / 3 |"
	iRatio := strings.Index(md, ratioRow)
	iAST := strings.Index(md, astRow)
	iGrep := strings.Index(md, grepRow)
	if iRatio < 0 || iAST < 0 || iGrep < 0 || !(iRatio < iAST && iAST < iGrep) {
		t.Fatalf("markdown rows missing or out of order (ratio=%d ast=%d grep=%d):\n%s", iRatio, iAST, iGrep, md)
	}

	html := htmlBuf.String()
	for _, want := range []string{
		"<td>AST vs Search verbs (ast / search)</td><td>2 / 3</td>",
		"<td>Grep calls (allowed / blocked)</td><td>2 / 3</td>",
	} {
		if !strings.Contains(html, want) {
			t.Errorf("HTML report missing %q", want)
		}
	}

	var parsed JSONReport
	if err := json.Unmarshal(jsonBuf.Bytes(), &parsed); err != nil {
		t.Fatalf("unmarshal JSON report: %v\n%s", err, jsonBuf.String())
	}
	if parsed.C.ASTVerbs["agy"] != 2 || parsed.C.SearchVerbs["agy"] != 3 || parsed.C.GrepBlocked["agy"] != 3 {
		t.Fatalf("JSON C = %+v, want ast=2 search=3 blocked=3", parsed.C)
	}
	for _, key := range []string{`"ast_verbs"`, `"search_verbs"`, `"grep_blocked"`} {
		if !strings.Contains(jsonBuf.String(), key) {
			t.Errorf("JSON report missing key %s", key)
		}
	}
}

func TestMetricsProofDeltasRolesSubverbsAndTagCohort(t *testing.T) {
	t.Parallel()
	s := openT(t, filepath.Join(t.TempDir(), "metrics.db"))
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	since := now.Add(-24 * time.Hour)
	tsPre := since.Add(-6 * time.Hour).UnixMilli()
	tsPost := now.Add(-2 * time.Hour).UnixMilli()
	root := "/proj/proof-layer"

	if _, err := s.db.Exec(`INSERT INTO sessions(id, vendor, project_root, parent_id, agent_type, started_at, ended_at) VALUES
		('PRE_M', 'agy', ?, '', '', ?, ?),
		('POST_M', 'agy', ?, '', '', ?, ?),
		('POST_B', 'agy', ?, 'POST_M', 'builder', ?, ?)`,
		root, tsPre, tsPre+10000,
		root, tsPost, tsPost+20000,
		root, tsPost+1000, tsPost+15000); err != nil {
		t.Fatal(err)
	}

	seedStep := func(sid, ext string, ts int64, tool, cmd string, denied int) {
		t.Helper()
		if _, err := s.db.Exec(`INSERT INTO steps(session_id, ext_id, ts, kind, tool, denied) VALUES (?, ?, ?, 'tool', ?, ?)`,
			sid, ext, ts, tool, denied); err != nil {
			t.Fatalf("insert step %s/%s: %v", sid, ext, err)
		}
		for n, v := range Verb(cmd) {
			if _, err := s.db.Exec(`INSERT INTO step_verbs(session_id, ext_id, n, verb) VALUES (?, ?, ?, ?)`, sid, ext, n, v); err != nil {
				t.Fatalf("insert step_verbs %s/%s (%q): %v", sid, ext, cmd, err)
			}
		}
	}

	// Pre-tag / prior 24h window: ast=1 (slice=1, contracts=0), search=1, grep=2 (blocked=1).
	seedStep("PRE_M", "p1", tsPre+10, "Bash", "fyr ast --slice Foo", 0)
	seedStep("PRE_M", "p2", tsPre+20, "Bash", "fyr search --refs BUG-1", 0)
	seedStep("PRE_M", "p3", tsPre+30, "Bash", "rg needle", 0)
	seedStep("PRE_M", "p4", tsPre+40, "Grep", "", 1)

	// Post-tag main session: ast=3 (contracts=2 incl. denied+deduped D9, symbol=1, skeleton=1), search=1, grep=3 (blocked=2).
	seedStep("POST_M", "m1", tsPost+10, "Bash", "fyr ast --contracts internal/x.go", 0)
	seedStep("POST_M", "m2", tsPost+20, "Bash", "fyr ast --contracts --symbol=Bar --contracts", 1)
	seedStep("POST_M", "m3", tsPost+30, "Bash", "fyr ast --skeleton internal/y.go", 0)
	seedStep("POST_M", "m4", tsPost+40, "Bash", "fyr search --refs Foo", 0)
	seedStep("POST_M", "m5", tsPost+50, "Bash", "rg secret", 1)
	seedStep("POST_M", "m6", tsPost+60, "Grep", "", 1)
	seedStep("POST_M", "m7", tsPost+70, "Grep", "", 0)

	// Post-tag builder subagent: ast=3 (slice=1, contracts=1, --help ignored), search=1, grep=1 (blocked=1).
	seedStep("POST_B", "b1", tsPost+1010, "Bash", "fyr ast --slice Baz", 0)
	seedStep("POST_B", "b2", tsPost+1020, "Bash", "fyr ast --contracts internal/z.go", 0)
	seedStep("POST_B", "b3", tsPost+1030, "Bash", "fyr ast --help", 0)
	seedStep("POST_B", "b4", tsPost+1040, "Bash", "fyr search --open", 0)
	seedStep("POST_B", "b5", tsPost+1050, "Bash", "cd sub && git grep needle", 1)

	sum, err := s.Show(ShowOptions{Since: since, Now: now, SinceTag: "v11.7.6"})
	if err != nil {
		t.Fatalf("Show: %v", err)
	}

	// Adherence totals + canonical ASTSubverbs.
	if sum.C.ASTVerbs["agy"] != 6 || sum.C.SearchVerbs["agy"] != 2 || sum.C.GrepCalls["agy"] != 4 || sum.C.GrepBlocked["agy"] != 3 {
		t.Fatalf("Adherence = ast:%d search:%d grep:%d blocked:%d, want 6/2/4/3",
			sum.C.ASTVerbs["agy"], sum.C.SearchVerbs["agy"], sum.C.GrepCalls["agy"], sum.C.GrepBlocked["agy"])
	}
	wantSubverbs := map[string]int{"--contracts": 3, "--skeleton": 1, "--slice": 1, "--symbol": 1}
	if !reflect.DeepEqual(sum.C.ASTSubverbs["agy"], wantSubverbs) {
		t.Fatalf("ASTSubverbs[agy] = %v, want %v", sum.C.ASTSubverbs["agy"], wantSubverbs)
	}

	// Daily breakdown (including denied Grep tool + denied Bash grep in Day.GrepBlocked).
	if len(sum.Daily) != 1 {
		t.Fatalf("Daily len = %d, want 1", len(sum.Daily))
	}
	day := sum.Daily[0]
	if day.ASTVerbs["agy"] != 6 || day.SearchVerbs["agy"] != 2 || day.GrepBlocked["agy"] != 3 {
		t.Fatalf("Daily[0] = ast:%v search:%v blocked:%v, want 6/2/3", day.ASTVerbs, day.SearchVerbs, day.GrepBlocked)
	}

	// AgentRoles breakdown.
	roles := map[string]AgentRoleMetrics{}
	for _, r := range sum.AgentRoles {
		roles[r.Role] = r
	}
	if r := roles["main"]; r.ASTVerbs != 3 || r.SearchVerbs != 1 || r.GrepCalls != 3 || r.GrepBlocked != 2 || r.ASTContracts != 2 {
		t.Fatalf("AgentRoles[main] = %+v, want ast=3 search=1 grep=3 blocked=2 contracts=2", r)
	}
	if r := roles["builder"]; r.ASTVerbs != 3 || r.SearchVerbs != 1 || r.GrepCalls != 1 || r.GrepBlocked != 1 || r.ASTContracts != 1 {
		t.Fatalf("AgentRoles[builder] = %+v, want ast=3 search=1 grep=1 blocked=1 contracts=1", r)
	}

	// TagCohort Pre vs Post.
	if sum.TagCohort == nil {
		t.Fatal("TagCohort is nil")
	}
	pre, post := sum.TagCohort.Pre, sum.TagCohort.Post
	if pre.ASTVerbs != 1 || pre.SearchVerbs != 1 || pre.GrepCalls != 2 || pre.GrepBlocked != 1 || pre.ASTContracts != 0 {
		t.Fatalf("TagCohort.Pre = %+v, want ast=1 search=1 grep=2 blocked=1 contracts=0", pre)
	}
	if post.ASTVerbs != 6 || post.SearchVerbs != 2 || post.GrepCalls != 4 || post.GrepBlocked != 3 || post.ASTContracts != 3 {
		t.Fatalf("TagCohort.Post = %+v, want ast=6 search=2 grep=4 blocked=3 contracts=3", post)
	}

	// Summary.Numbers() keys and WindowDeltas.Metrics propagation.
	nums := sum.Numbers()
	for k, want := range map[string]float64{
		"C.ast_verbs.agy":     6,
		"C.search_verbs.agy":  2,
		"C.grep_blocked.agy":  3,
		"C.ast_contracts.agy": 3,
	} {
		if nums[k] != want {
			t.Errorf("Numbers()[%q] = %v, want %v", k, nums[k], want)
		}
	}
	if sum.Deltas == nil {
		t.Fatal("Deltas is nil")
	}
	for k, want := range map[string]MetricDelta{
		"C.ast_verbs.agy":     {Current: 6, Previous: 1, Delta: 5},
		"C.search_verbs.agy":  {Current: 2, Previous: 1, Delta: 1},
		"C.grep_blocked.agy":  {Current: 3, Previous: 1, Delta: 2},
		"C.ast_contracts.agy": {Current: 3, Previous: 0, Delta: 3},
	} {
		got, ok := sum.Deltas.Metrics[k]
		if !ok || got != want {
			t.Errorf("Deltas.Metrics[%q] = (%+v, ok=%v), want %+v", k, got, ok, want)
		}
	}

	// Markdown, HTML, JSON, and WriteText rendering parity.
	var mdBuf, htmlBuf, jsonBuf, txtBuf bytes.Buffer
	if err := RenderMarkdownReport(&mdBuf, sum, nil, now); err != nil {
		t.Fatalf("RenderMarkdownReport: %v", err)
	}
	if err := RenderReport(&htmlBuf, sum, nil, now); err != nil {
		t.Fatalf("RenderReport: %v", err)
	}
	if err := RenderJSONReport(&jsonBuf, sum, nil, now); err != nil {
		t.Fatalf("RenderJSONReport: %v", err)
	}
	sum.WriteText(&txtBuf)

	md := mdBuf.String()
	iAST := strings.Index(md, "| AST vs Search verbs (ast / search) | 6 / 2 |")
	iSub := strings.Index(md, "| AST sub-verbs | --contracts:3, --skeleton:1, --slice:1, --symbol:1 |")
	iGrep := strings.Index(md, "| Grep calls (allowed / blocked) | 1 / 3 |")
	if iAST < 0 || iSub < 0 || iGrep < 0 || !(iAST < iSub && iSub < iGrep) {
		t.Fatalf("markdown Second-Brain rows missing or misordered (ast=%d sub=%d grep=%d):\n%s", iAST, iSub, iGrep, md)
	}
	for _, want := range []string{
		"| Role | Sessions | Tool calls | Tool error % | Hook denials | Search : grep | AST / Search (contracts) | PreInvocation timeouts |",
		"| 3 / 1 (2) |",
		"| 3 / 1 (1) |",
		"| AST vs Search verbs (ast / search) | 1 / 1 | 6 / 2 |",
		"| AST --contracts calls | 0 | 3 |",
		"| Grep calls (allowed / blocked) | 1 / 1 | 1 / 3 |",
	} {
		if !strings.Contains(md, want) {
			t.Errorf("Markdown missing %q:\n%s", want, md)
		}
	}

	html := htmlBuf.String()
	for _, want := range []string{
		"<td>AST sub-verbs</td><td>--contracts:3, --skeleton:1, --slice:1, --symbol:1</td>",
		"<th>AST / Search (contracts)</th>",
		"<td>3 / 1 (2)</td>",
		"<td>3 / 1 (1)</td>",
		"<td>AST vs Search verbs (ast / search)</td><td>1 / 1</td><td>6 / 2</td>",
		"<td>AST --contracts calls</td><td>0</td><td>3</td>",
		"<td>Grep calls (allowed / blocked)</td><td>1 / 1</td><td>1 / 3</td>",
	} {
		if !strings.Contains(html, want) {
			t.Errorf("HTML missing %q", want)
		}
	}

	txt := txtBuf.String()
	for _, want := range []string{
		"AST / search verbs",
		"6 / 2",
		"grep allowed / blocked",
		"1 / 3",
		"AST sub-verbs (agy) --contracts:3, --skeleton:1, --slice:1, --symbol:1",
	} {
		if !strings.Contains(txt, want) {
			t.Errorf("WriteText missing %q:\n%s", want, txt)
		}
	}

	// Empty ASTSubverbs omits cleanly from JSON, prints "none" in Markdown, and omits line in WriteText.
	sEmpty := openT(t, filepath.Join(t.TempDir(), "empty.db"))
	if _, err := sEmpty.db.Exec(`INSERT INTO sessions(id, vendor, project_root, started_at, ended_at) VALUES ('E1', 'agy', ?, ?, ?)`,
		root, tsPost, tsPost+5000); err != nil {
		t.Fatal(err)
	}
	if _, err := sEmpty.db.Exec(`INSERT INTO steps(session_id, ext_id, ts, kind, tool) VALUES ('E1', 'e1', ?, 'tool', 'Bash')`, tsPost+10); err != nil {
		t.Fatal(err)
	}
	if _, err := sEmpty.db.Exec(`INSERT INTO step_verbs(session_id, ext_id, n, verb) VALUES ('E1', 'e1', 0, 'fyr search --refs')`); err != nil {
		t.Fatal(err)
	}
	sumEmpty, err := sEmpty.Show(ShowOptions{Since: since, Now: now})
	if err != nil {
		t.Fatalf("Show(empty): %v", err)
	}
	if sumEmpty.C.ASTSubverbs != nil {
		t.Fatalf("empty ASTSubverbs = %v, want nil", sumEmpty.C.ASTSubverbs)
	}
	if len(sumEmpty.Daily) != 1 || sumEmpty.Daily[0].ASTVerbs != nil || sumEmpty.Daily[0].GrepBlocked != nil || sumEmpty.Daily[0].SearchVerbs["agy"] != 1 {
		t.Fatalf("empty Daily[0] = %+v, want nil ASTVerbs/GrepBlocked and SearchVerbs[agy]=1", sumEmpty.Daily)
	}
	var eJSON, eMD, eTxt bytes.Buffer
	if err := RenderJSONReport(&eJSON, sumEmpty, nil, now); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(eJSON.String(), `"ast_subverbs"`) {
		t.Errorf("empty JSON unexpectedly contains ast_subverbs:\n%s", eJSON.String())
	}
	if err := RenderMarkdownReport(&eMD, sumEmpty, nil, now); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(eMD.String(), "| AST sub-verbs | none |") {
		t.Errorf("empty Markdown missing AST sub-verbs none row:\n%s", eMD.String())
	}
	sumEmpty.WriteText(&eTxt)
	if strings.Contains(eTxt.String(), "AST sub-verbs (") {
		t.Errorf("empty WriteText unexpectedly printed AST sub-verbs line:\n%s", eTxt.String())
	}

	assertProofReportJSON(t, jsonBuf.Bytes(), eJSON.Bytes())
}

func assertProofReportJSON(t *testing.T, populated, empty []byte) {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal(populated, &doc); err != nil {
		t.Fatalf("unmarshal populated JSON: %v", err)
	}
	cMap, _ := doc["C"].(map[string]any)
	subMap, _ := cMap["ast_subverbs"].(map[string]any)
	agySub, _ := subMap["agy"].(map[string]any)
	for flag, want := range map[string]float64{"--contracts": 3, "--skeleton": 1, "--slice": 1, "--symbol": 1} {
		if got, _ := agySub[flag].(float64); got != want {
			t.Errorf("JSON C.ast_subverbs.agy[%q] = %v, want %v", flag, agySub[flag], want)
		}
	}

	daily, _ := doc["daily"].([]any)
	if len(daily) != 1 {
		t.Fatalf("JSON daily len = %d, want 1", len(daily))
	}
	day0, _ := daily[0].(map[string]any)
	for field, want := range map[string]float64{"ast_verbs": 6, "search_verbs": 2, "grep_blocked": 3} {
		m, _ := day0[field].(map[string]any)
		if got, _ := m["agy"].(float64); got != want {
			t.Errorf("JSON daily[0].%s.agy = %v, want %v", field, m["agy"], want)
		}
	}

	roles, _ := doc["agent_roles"].([]any)
	roleByName := map[string]map[string]any{}
	for _, raw := range roles {
		if m, ok := raw.(map[string]any); ok {
			if name, ok := m["role"].(string); ok {
				roleByName[name] = m
			}
		}
	}
	for name, want := range map[string]map[string]float64{
		"main":    {"ast_verbs": 3, "search_verbs": 1, "grep_blocked": 2, "ast_contracts": 2},
		"builder": {"ast_verbs": 3, "search_verbs": 1, "grep_blocked": 1, "ast_contracts": 1},
	} {
		got := roleByName[name]
		for k, w := range want {
			if v, _ := got[k].(float64); v != w {
				t.Errorf("JSON agent_roles[%q].%s = %v, want %v", name, k, got[k], w)
			}
		}
	}

	tc, _ := doc["tag_cohort"].(map[string]any)
	for side, want := range map[string]map[string]float64{
		"pre":  {"ast_verbs": 1, "search_verbs": 1, "grep_blocked": 1},
		"post": {"ast_verbs": 6, "search_verbs": 2, "grep_blocked": 3, "ast_contracts": 3},
	} {
		cm, _ := tc[side].(map[string]any)
		for k, w := range want {
			if v, _ := cm[k].(float64); v != w {
				t.Errorf("JSON tag_cohort.%s.%s = %v, want %v", side, k, cm[k], w)
			}
		}
	}
	preMap, _ := tc["pre"].(map[string]any)
	if _, exists := preMap["ast_contracts"]; exists {
		t.Errorf("JSON tag_cohort.pre.ast_contracts unexpectedly present for zero count: %v", preMap["ast_contracts"])
	}

	deltas, _ := doc["deltas"].(map[string]any)
	metricsMap, _ := deltas["metrics"].(map[string]any)
	for _, k := range []string{"C.ast_verbs.agy", "C.search_verbs.agy", "C.grep_blocked.agy", "C.ast_contracts.agy"} {
		if _, ok := metricsMap[k]; !ok {
			t.Errorf("JSON deltas.metrics missing %q", k)
		}
	}

	var emptyDoc map[string]any
	if err := json.Unmarshal(empty, &emptyDoc); err != nil {
		t.Fatalf("unmarshal empty JSON: %v", err)
	}
	eDaily, _ := emptyDoc["daily"].([]any)
	if len(eDaily) != 1 {
		t.Fatalf("empty JSON daily len = %d, want 1", len(eDaily))
	}
	eDay0, _ := eDaily[0].(map[string]any)
	for _, omitted := range []string{"ast_verbs", "grep_blocked"} {
		if _, exists := eDay0[omitted]; exists {
			t.Errorf("empty JSON daily[0].%s unexpectedly present: %v", omitted, eDay0[omitted])
		}
	}
	eSearch, _ := eDay0["search_verbs"].(map[string]any)
	if got, _ := eSearch["agy"].(float64); got != 1 {
		t.Errorf("empty JSON daily[0].search_verbs.agy = %v, want 1", eSearch["agy"])
	}
}

func TestCompoundBashAndDeniedVerbAttribution(t *testing.T) {
	t.Parallel()
	s := openT(t, filepath.Join(t.TempDir(), "metrics.db"))
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	ts := now.Add(-2 * time.Hour).UnixMilli()
	root := "/proj/compound-denied"

	if _, err := s.db.Exec(`INSERT INTO sessions(id, vendor, project_root, started_at, ended_at) VALUES ('C1', 'agy', ?, ?, ?)`,
		root, ts, ts+60000); err != nil {
		t.Fatal(err)
	}

	type stepSpec struct {
		ext    string
		cmd    string
		denied int
	}
	// Exercises &&, ||, ; chains under allowed & denied states while pinning D9:
	// denied fyr ast / fyr search still increment SQLiteVerbs/ASTVerbs/SearchVerbs unconditionally,
	// fyr index counts in SQLiteVerbs only, and non-leading rg/grep is not counted as grep.
	steps := []stepSpec{
		// Allowed: cd + ast(--slice) + search -> sqlite=2, ast=1 (--slice=1), search=1, grep=0.
		{"c1", "cd sub && fyr ast --slice Foo && fyr search --refs Bar", 0},
		// Denied: cd + rg (first non-cd -> grep=1, blocked=1) || fyr search (D9 -> sqlite=1, search=1).
		{"c2", "cd sub && rg needle || fyr search --refs Fallback", 1},
		// Allowed: ast(--contracts) ; index ; trailing rg -> sqlite=2, ast=1 (--contracts=1), search=0, grep=0.
		{"c3", "fyr ast --contracts internal/a.go; fyr index --rebuild; rg trailing", 0},
		// Denied: cd && cd && git -C /repo grep -n needle || echo miss -> grep=1, blocked=1.
		{"c4", "cd a && cd b && git -C /repo grep -n needle || echo miss", 1},
		// Denied: ast(--symbol) && ast(--contracts) || search -> sqlite=3, ast=2 (--symbol=1,--contracts=1), search=1, grep=0.
		{"c5", "fyr ast --symbol Foo && fyr ast --contracts internal/b.go || fyr search --open", 1},
		// Denied: go test && grep -q || true -> non-leading grep ignored (grep=0, blocked=0).
		{"c6", "go test ./... && grep -q FAIL out.log || true", 1},
		// Allowed: leading grep || echo miss -> grep=1, blocked=0.
		{"c7", "grep -rn needle . || echo miss", 0},
	}
	for i, st := range steps {
		if _, err := s.db.Exec(`INSERT INTO steps(session_id, ext_id, ts, kind, tool, denied) VALUES ('C1', ?, ?, 'tool', 'Bash', ?)`,
			st.ext, ts+int64(i+1)*100, st.denied); err != nil {
			t.Fatalf("insert step %s: %v", st.ext, err)
		}
		for n, v := range Verb(st.cmd) {
			if _, err := s.db.Exec(`INSERT INTO step_verbs(session_id, ext_id, n, verb) VALUES ('C1', ?, ?, ?)`,
				st.ext, n, v); err != nil {
				t.Fatalf("insert step_verbs %s (%q): %v", st.ext, st.cmd, err)
			}
		}
	}

	sum, err := s.Show(ShowOptions{Since: now.Add(-3 * time.Hour), Now: now, SinceTag: "v11.8.0"})
	if err != nil {
		t.Fatalf("Show: %v", err)
	}
	// Totals: sqlite=8 (2+1+2+3), ast=4 (1+1+2), search=3 (1+1+1), grep=3 (1+1+1), blocked=2 (c2, c4).
	if sum.C.SQLiteVerbs["agy"] != 8 || sum.C.ASTVerbs["agy"] != 4 || sum.C.SearchVerbs["agy"] != 3 {
		t.Fatalf("Summary sqlite=%d ast=%d search=%d, want 8, 4, 3",
			sum.C.SQLiteVerbs["agy"], sum.C.ASTVerbs["agy"], sum.C.SearchVerbs["agy"])
	}
	if sum.C.GrepCalls["agy"] != 3 || sum.C.GrepBlocked["agy"] != 2 {
		t.Fatalf("Summary grep=%d blocked=%d, want 3, 2", sum.C.GrepCalls["agy"], sum.C.GrepBlocked["agy"])
	}
	wantSub := map[string]int{"--contracts": 2, "--slice": 1, "--symbol": 1}
	if !reflect.DeepEqual(sum.C.ASTSubverbs["agy"], wantSub) {
		t.Fatalf("ASTSubverbs = %v, want %v", sum.C.ASTSubverbs["agy"], wantSub)
	}
	// Daily, AgentRoles, TagCohort, and Projects parity.
	if len(sum.Daily) != 1 || sum.Daily[0].SQLiteVerbs["agy"] != 8 || sum.Daily[0].ASTVerbs["agy"] != 4 ||
		sum.Daily[0].SearchVerbs["agy"] != 3 || sum.Daily[0].GrepCalls["agy"] != 3 || sum.Daily[0].GrepBlocked["agy"] != 2 {
		t.Fatalf("Daily[0] mismatch: %+v", sum.Daily)
	}
	if len(sum.AgentRoles) != 1 || sum.AgentRoles[0].SQLiteVerbs != 8 || sum.AgentRoles[0].ASTVerbs != 4 ||
		sum.AgentRoles[0].SearchVerbs != 3 || sum.AgentRoles[0].GrepCalls != 3 || sum.AgentRoles[0].GrepBlocked != 2 || sum.AgentRoles[0].ASTContracts != 2 {
		t.Fatalf("AgentRoles[0] mismatch: %+v", sum.AgentRoles)
	}
	if sum.TagCohort == nil || sum.TagCohort.Post.SQLiteVerbs != 8 || sum.TagCohort.Post.ASTVerbs != 4 ||
		sum.TagCohort.Post.SearchVerbs != 3 || sum.TagCohort.Post.GrepCalls != 3 || sum.TagCohort.Post.GrepBlocked != 2 || sum.TagCohort.Post.ASTContracts != 2 {
		t.Fatalf("TagCohort.Post mismatch: %+v", sum.TagCohort)
	}
	if len(sum.Projects) != 1 || sum.Projects[0].SearchGrepRatio == nil || *sum.Projects[0].SearchGrepRatio != round4(8.0/3.0) {
		t.Fatalf("Projects SearchGrepRatio = %+v, want %.4f", sum.Projects, round4(8.0/3.0))
	}
	// WriteText parity.
	var txtBuf bytes.Buffer
	sum.WriteText(&txtBuf)
	txt := txtBuf.String()
	for _, want := range []string{
		"AST / search verbs",
		"4 / 3",
		"grep allowed / blocked",
		"1 / 2",
		"AST sub-verbs (agy) --contracts:2, --slice:1, --symbol:1",
	} {
		if !strings.Contains(txt, want) {
			t.Errorf("WriteText missing %q:\n%s", want, txt)
		}
	}
}
