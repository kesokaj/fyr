package metrics

import (
	"bytes"
	"encoding/json"
	"path/filepath"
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
