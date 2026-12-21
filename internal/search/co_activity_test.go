package search

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type coActivityRow struct {
	FileA     string
	FileB     string
	Kind      string
	Count     int
	UpdatedAt int64
}

func queryTestCoActivityDB(st *store, rel, kind string, minCount int) ([]coActivityRow, error) {
	q := `SELECT file_a, file_b, kind, count, updated_at FROM co_activity WHERE count >= ?`
	args := []any{minCount}
	if rel != "" {
		q += ` AND (file_a = ? OR file_b = ?)`
		args = append(args, rel, rel)
	}
	if kind != "" {
		q += ` AND kind = ?`
		args = append(args, kind)
	}
	q += ` ORDER BY count DESC, file_a, file_b`
	rows, err := st.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []coActivityRow
	for rows.Next() {
		var r coActivityRow
		if err := rows.Scan(&r.FileA, &r.FileB, &r.Kind, &r.Count, &r.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func queryTestCoActivity(t *testing.T, dir, rel, kind string, minCount int) []coActivityRow {
	t.Helper()
	st, err := openStore(projectDB(dir), io.Discard)
	if err != nil {
		t.Fatalf("openStore: %v", err)
	}
	defer st.close()
	rows, err := queryTestCoActivityDB(st, rel, kind, minCount)
	if err != nil {
		t.Fatalf("queryTestCoActivityDB: %v", err)
	}
	return rows
}

func initCoActivityRepo(t *testing.T) string {
	t.Helper()
	dir := newRepo(t)
	writeFile(t, dir, "pkg/alpha/alpha.go", `package alpha

// TargetAlpha handles alpha requests; see BUG-042.
func TargetAlpha() string {
	return helperAlpha()
}

func helperAlpha() string {
	return "alpha"
}
`)
	writeFile(t, dir, "pkg/beta/beta.go", `package beta

import "example/pkg/alpha"

func CallerBeta() string {
	return alpha.TargetAlpha()
}
`)
	writeFile(t, dir, "pkg/gamma/gamma.go", `package gamma

func GammaHelper() string {
	return "gamma"
}
`)
	commitAll(t, dir, "seed co-activity repo")
	return dir
}

func TestStopHookRecordsCoActivityAndSurfacesHints(t *testing.T) {
	t.Parallel()
	dir := initCoActivityRepo(t)
	home := t.TempDir()
	var idxOut bytes.Buffer
	if err := Index(Options{Dir: dir, Home: home}, &idxOut); err != nil {
		t.Fatalf("Index: %v", err)
	}

	alphaPath := filepath.Join(dir, "pkg", "alpha", "alpha.go")
	betaPath := filepath.Join(dir, "pkg", "beta", "beta.go")
	gammaPath := filepath.Join(dir, "pkg", "gamma", "gamma.go")

	// Simulate 2 sessions co-modifying alpha.go and beta.go (below count >= 3 threshold).
	// Also fire Stop twice within each session to verify multi-turn Stop deduplication (Finding 2).
	for i := 1; i <= 2; i++ {
		sess := "sess-co-" + string(rune('0'+i))
		if _, err := CheckAndRecordRead(dir, sess, alphaPath, 1, 10, 1); err != nil {
			t.Fatalf("CheckAndRecordRead alpha: %v", err)
		}
		if _, err := CheckAndRecordRead(dir, sess, betaPath, 1, 10, 1); err != nil {
			t.Fatalf("CheckAndRecordRead beta: %v", err)
		}
		if _, err := CheckAndRecordRead(dir, sess, gammaPath, 1, 10, 1); err != nil {
			t.Fatalf("CheckAndRecordRead gamma: %v", err)
		}
		if _, err := CheckPreWriteHashWithEdit(dir, "", dir, sess, alphaPath, nil); err != nil {
			t.Fatalf("CheckPreWriteHashWithEdit alpha: %v", err)
		}
		if _, err := CheckPreWriteHashWithEdit(dir, "", dir, sess, betaPath, nil); err != nil {
			t.Fatalf("CheckPreWriteHashWithEdit beta: %v", err)
		}
		payload := `{"conversationId":"` + sess + `","workspacePaths":["` + filepath.ToSlash(dir) + `"]}`
		for turn := 1; turn <= 2; turn++ {
			var stopOut bytes.Buffer
			if err := RunHook(Options{Dir: dir, Home: home, Hook: "stop"}, strings.NewReader(payload), &stopOut); err != nil {
				t.Fatalf("RunHook stop %d turn %d: %v", i, turn, err)
			}
		}
	}

	// At count == 2 (even though Stop ran twice per session), minCount 3 should return empty.
	if rows := queryTestCoActivity(t, dir, "pkg/alpha/alpha.go", "co_modified", 3); len(rows) != 0 {
		t.Fatalf("expected 0 rows at count=2 (minCount=3), got %+v", rows)
	}

	// Session 3 modifies alpha.go (read -> CheckPreWriteHashWithEdit -> disk edit -> post-edit re-read, Finding 1)
	// and beta.go (via on-disk edit after read).
	sess3 := "sess-co-3"
	if _, err := CheckAndRecordRead(dir, sess3, alphaPath, 1, 10, 1); err != nil {
		t.Fatalf("CheckAndRecordRead alpha s3: %v", err)
	}
	if _, err := CheckAndRecordRead(dir, sess3, betaPath, 1, 10, 1); err != nil {
		t.Fatalf("CheckAndRecordRead beta s3: %v", err)
	}
	if _, err := CheckPreWriteHashWithEdit(dir, "", dir, sess3, alphaPath, nil); err != nil {
		t.Fatalf("CheckPreWriteHashWithEdit alpha s3: %v", err)
	}
	origAlpha, err := os.ReadFile(alphaPath)
	if err != nil {
		t.Fatalf("ReadFile alpha: %v", err)
	}
	if err := os.WriteFile(alphaPath, append(origAlpha, []byte("\n// alpha edited in s3\n")...), 0o644); err != nil {
		t.Fatalf("WriteFile alpha: %v", err)
	}
	// Post-edit re-read in the same session before Stop (Finding 1 regression check):
	if _, err := CheckAndRecordRead(dir, sess3, alphaPath, 1, 12, 2); err != nil {
		t.Fatalf("post-edit CheckAndRecordRead alpha s3: %v", err)
	}
	origBeta, err := os.ReadFile(betaPath)
	if err != nil {
		t.Fatalf("ReadFile beta: %v", err)
	}
	if err := os.WriteFile(betaPath, append(origBeta, []byte("\n// touched in s3\n")...), 0o644); err != nil {
		t.Fatalf("WriteFile beta: %v", err)
	}
	var stopOut3 bytes.Buffer
	payload3 := `{"conversationId":"` + sess3 + `","workspacePaths":["` + filepath.ToSlash(dir) + `"]}`
	if err := RunHook(Options{Dir: dir, Home: home, Hook: "stop"}, strings.NewReader(payload3), &stopOut3); err != nil {
		t.Fatalf("RunHook stop 3: %v", err)
	}
	if err := os.WriteFile(alphaPath, origAlpha, 0o644); err != nil {
		t.Fatalf("restore alpha: %v", err)
	}
	if err := os.WriteFile(betaPath, origBeta, 0o644); err != nil {
		t.Fatalf("restore beta: %v", err)
	}

	rows := queryTestCoActivity(t, dir, "pkg/alpha/alpha.go", "co_modified", 3)
	if len(rows) != 1 || rows[0].FileA != "pkg/alpha/alpha.go" || rows[0].FileB != "pkg/beta/beta.go" || rows[0].Count != 3 {
		t.Fatalf("expected 1 co_modified row with count 3, got %+v", rows)
	}

	readRows := queryTestCoActivity(t, dir, "pkg/gamma/gamma.go", "co_read", 2)
	if len(readRows) == 0 {
		t.Fatalf("expected co_read rows for pkg/gamma/gamma.go, got none")
	}

	brainRefs := func(target string) []LinkedRecord {
		if strings.Contains(target, "alpha.go") {
			return []LinkedRecord{
				{ID: "BUG-101", Status: "open", Title: "Alpha nil pointer on retry"},
				{ID: "BUG-102", Status: "fixed", Title: "Old fixed bug should be hidden"},
				{ID: "ADR-050", Status: "accepted", Title: "Alpha uses extracted call edges"},
				{ID: "ADR-049", Status: "superseded", Title: "Superseded ADR should be hidden"},
			}
		}
		if target == "BUG-042" {
			return []LinkedRecord{
				{ID: "BUG-042", Status: "open", Title: "CallerOne retry loop"},
			}
		}
		return nil
	}

	var sliceOut bytes.Buffer
	if err := Search(Options{
		Dir:       dir,
		Home:      home,
		Slice:     "TargetAlpha",
		Hops:      2,
		Budget:    150,
		BrainRefs: brainRefs,
	}, &sliceOut); err != nil {
		t.Fatalf("Search --slice: %v", err)
	}
	gotSlice := sliceOut.String()
	for _, want := range []string{
		"co_change_hint:",
		"pkg/alpha/alpha.go <-> pkg/beta/beta.go (co_modified: 3)",
		"linked_records:",
		"BUG-042 [open] CallerOne retry loop",
		"BUG-101 [open] Alpha nil pointer on retry",
		"ADR-050 [accepted] Alpha uses extracted call edges",
	} {
		if !strings.Contains(gotSlice, want) {
			t.Errorf("--slice output missing %q in:\n%s", want, gotSlice)
		}
	}
	for _, forbid := range []string{"BUG-102", "ADR-049"} {
		if strings.Contains(gotSlice, forbid) {
			t.Errorf("--slice output should filter out inactive record %q in:\n%s", forbid, gotSlice)
		}
	}

	var affOut bytes.Buffer
	if err := Search(Options{
		Dir:       dir,
		Home:      home,
		Affected:  "TargetAlpha",
		BrainRefs: brainRefs,
	}, &affOut); err != nil {
		t.Fatalf("Search --affected: %v", err)
	}
	gotAff := affOut.String()
	for _, want := range []string{
		"co_change_hint:",
		"pkg/alpha/alpha.go <-> pkg/beta/beta.go (co_modified: 3)",
		"linked_records:",
		"BUG-042 [open] CallerOne retry loop",
		"BUG-101 [open] Alpha nil pointer on retry",
		"ADR-050 [accepted] Alpha uses extracted call edges",
	} {
		if !strings.Contains(gotAff, want) {
			t.Errorf("--affected output missing %q in:\n%s", want, gotAff)
		}
	}
	for _, forbid := range []string{"BUG-102", "ADR-049"} {
		if strings.Contains(gotAff, forbid) {
			t.Errorf("--affected output should filter out inactive record %q in:\n%s", forbid, gotAff)
		}
	}
}

func TestCoActivityIgnoresPreExistingDirtyReadOnlyAndCapsBulk(t *testing.T) {
	t.Parallel()
	dir := initCoActivityRepo(t)
	home := t.TempDir()
	if err := Index(Options{Dir: dir, Home: home}, &bytes.Buffer{}); err != nil {
		t.Fatalf("Index: %v", err)
	}
	alphaPath := filepath.Join(dir, "pkg", "alpha", "alpha.go")
	betaPath := filepath.Join(dir, "pkg", "beta", "beta.go")
	if err := os.WriteFile(alphaPath, []byte("package alpha\nfunc TargetAlpha() int { return 99 }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(betaPath, []byte("package beta\nfunc TargetBeta() int { return 99 }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{alphaPath, betaPath} {
		if _, err := CheckAndRecordRead(dir, "sess-dirty-ro", p, 1, 10, 1); err != nil {
			t.Fatalf("read dirty file %s: %v", p, err)
		}
	}
	if err := RecordStopCoActivity(dir, "sess-dirty-ro"); err != nil {
		t.Fatalf("RecordStopCoActivity: %v", err)
	}
	if rows := queryTestCoActivity(t, dir, "", "co_modified", 1); len(rows) != 0 {
		t.Fatalf("read-only session on pre-dirty files falsely recorded co_modified: %+v", rows)
	}

	st, err := openStore(projectDB(dir), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	defer st.close()
	bulk := make([]string, maxCoActivityFiles+1)
	for i := range bulk {
		bulk[i] = filepath.ToSlash(filepath.Join("pkg", "f"+string(rune('a'+i/26))+string(rune('a'+i%26))+".go"))
	}
	if err := upsertCoActivityPairs(st, "sess-bulk", "co_read", bulk); err != nil {
		t.Fatalf("upsertCoActivityPairs bulk: %v", err)
	}
	if rows, err := queryTestCoActivityDB(st, "", "co_read", 1); err != nil || len(rows) != 1 || rows[0].FileA != "pkg/alpha/alpha.go" || rows[0].FileB != "pkg/beta/beta.go" {
		t.Fatalf("bulk session >%d files should be skipped, got rows=%+v err=%v", maxCoActivityFiles, rows, err)
	}
	recent := time.Now().Unix() - 60
	if _, err := st.db.Exec(`INSERT INTO co_activity(file_a, file_b, kind, count, updated_at) VALUES ('pkg/alpha/alpha.go', 'pkg/beta/beta.go', 'co_modified', 4, ?), ('pkg/other1.go', 'pkg/other2.go', 'co_modified', 10, ?)`, recent, recent); err != nil {
		t.Fatalf("seed co_activity: %v", err)
	}
	hints := (&scope{st: st}).activeCoChangeHints(map[string]bool{"pkg/alpha/alpha.go": true})
	if len(hints) != 1 || !strings.Contains(hints[0], "pkg/alpha/alpha.go <-> pkg/beta/beta.go") {
		t.Fatalf("activeCoChangeHints SQL filter = %+v, want only alpha <-> beta", hints)
	}
}

func TestWorkflowPySpecFromFileLocationClearsHiddenCoupling(t *testing.T) {
	t.Parallel()
	dir := newRepo(t)
	home := t.TempDir()
	writeFile(t, dir, "workflows/fyr_workflow_lib.py", "def run_cli(cmd):\n    return cmd\n")
	writeFile(t, dir, "workflows/phase_loop.py", `import importlib.util, os

def _load_workflow_lib():
    lib_path = os.path.join(os.path.dirname(__file__), "fyr_workflow_lib.py")
    spec = importlib.util.spec_from_file_location("fyr_workflow_lib", lib_path)
    return spec
`)
	writeFile(t, dir, "workflows/unlinked.py", "import os\n\ndef standalone():\n    return os.getcwd()\n")
	commitAll(t, dir, "seed python workflow repo")
	if err := Index(Options{Dir: dir, Home: home}, io.Discard); err != nil {
		t.Fatalf("Index: %v", err)
	}

	db := openDB(t, dir)
	recent := time.Now().Unix() - 60
	if _, err := db.Exec(`INSERT INTO co_activity(file_a, file_b, kind, count, updated_at) VALUES
		('workflows/fyr_workflow_lib.py', 'workflows/phase_loop.py', 'co_modified', 6, ?),
		('workflows/fyr_workflow_lib.py', 'workflows/unlinked.py', 'co_modified', 4, ?)`, recent, recent); err != nil {
		db.Close()
		t.Fatal(err)
	}
	db.Close()

	hints, err := ReadHiddenCouplingHints(projectDB(dir), dir, 3, 10)
	if err != nil {
		t.Fatalf("ReadHiddenCouplingHints: %v", err)
	}
	if len(hints) != 1 || hints[0].FileA != "workflows/fyr_workflow_lib.py" || hints[0].FileB != "workflows/unlinked.py" {
		t.Fatalf("hints = %+v, want only fyr_workflow_lib.py <-> unlinked.py", hints)
	}
	sig, err := ReadStructuralSignals(projectDB(dir), dir)
	if err != nil {
		t.Fatalf("ReadStructuralSignals: %v", err)
	}
	if sig.HiddenCouplingPairs != 1 || sig.HiddenCouplingEditPairs != 1 {
		t.Fatalf("signals = %+v, want 1 hidden edit pair", sig)
	}
}

func TestCrossLanguageTestAndWorkflowScriptHiddenCouplingFiltered(t *testing.T) {
	t.Parallel()
	dir := newRepo(t)
	home := t.TempDir()
	writeFile(t, dir, "go.mod", "module example.com/crosslang\n\ngo 1.24\n")
	writeFile(t, dir, "embed.go", "package crosslang\n\nvar Embedded = true\n")
	writeFile(t, dir, "workflows_test.go", "package crosslang\n\nimport \"testing\"\n\nfunc TestWorkflows(t *testing.T) {}\n")
	writeFile(t, dir, "workflows_edges_test.go", "package crosslang\n\nimport \"testing\"\n\nfunc TestWorkflowEdges(t *testing.T) {}\n")
	writeFile(t, dir, "internal/eval/run.go", "package eval\n\nfunc Run() {}\n")
	writeFile(t, dir, "cmd/tool/main.go", "package main\n\nfunc main() {}\n")
	writeFile(t, dir, "api/users.go", "package api\n\nfunc Users() {}\n")
	writeFile(t, dir, "api/users_test.go", "package api\n\nimport \"testing\"\n\nfunc TestUsers(t *testing.T) {}\n")
	writeFile(t, dir, "web/users.ts", "export function loadUsers() { return []; }\n")
	writeFile(t, dir, "workflows/fyr_workflow_lib.py", "def run_cli(cmd):\n    return cmd\n")
	writeFile(t, dir, "workflows/release_gate.py", "def gate():\n    return True\n")
	writeFile(t, dir, "workflows/unlinked.py", "def solo():\n    return 1\n")
	writeFile(t, dir, "skills/handoff/scripts/check.sh", "#!/bin/sh\necho ok\n")
	commitAll(t, dir, "seed cross-language coupling repo")
	if err := Index(Options{Dir: dir, Home: home}, io.Discard); err != nil {
		t.Fatalf("Index: %v", err)
	}

	db := openDB(t, dir)
	recent := time.Now().Unix() - 60
	if _, err := db.Exec(`INSERT INTO co_activity(file_a, file_b, kind, count, updated_at) VALUES
		('workflows/fyr_workflow_lib.py', 'workflows_test.go', 'co_modified', 9, ?),
		('workflows/release_gate.py', 'workflows_edges_test.go', 'co_read', 8, ?),
		('embed.go', 'workflows/release_gate.py', 'co_modified', 7, ?),
		('internal/eval/run.go', 'workflows/fyr_workflow_lib.py', 'co_read', 6, ?),
		('skills/handoff/scripts/check.sh', 'workflows/release_gate.py', 'co_read', 5, ?),
		('api/users_test.go', 'web/users.ts', 'co_modified', 6, ?),
		('cmd/tool/main.go', 'skills/handoff/scripts/check.sh', 'co_read', 5, ?),
		('api/users_test.go', 'internal/eval/run.go', 'co_read', 4, ?),
		('workflows/fyr_workflow_lib.py', 'workflows/unlinked.py', 'co_modified', 4, ?),
		('api/users.go', 'web/users.ts', 'co_modified', 4, ?)`,
		recent, recent, recent, recent, recent, recent, recent, recent, recent, recent); err != nil {
		db.Close()
		t.Fatal(err)
	}
	db.Close()

	hints, err := ReadHiddenCouplingHints(projectDB(dir), dir, 3, 20)
	if err != nil {
		t.Fatalf("ReadHiddenCouplingHints: %v", err)
	}
	want := map[[2]string]bool{
		{"api/users_test.go", "internal/eval/run.go"}:              true,
		{"workflows/fyr_workflow_lib.py", "workflows/unlinked.py"}: true,
		{"api/users.go", "web/users.ts"}:                           true,
	}
	if len(hints) != len(want) {
		t.Fatalf("hints = %+v, want exactly %d non-filtered pairs", hints, len(want))
	}
	for _, h := range hints {
		if !want[[2]string{h.FileA, h.FileB}] {
			t.Errorf("unexpected hidden coupling hint: %+v", h)
		}
	}
	sig, err := ReadStructuralSignals(projectDB(dir), dir)
	if err != nil {
		t.Fatalf("ReadStructuralSignals: %v", err)
	}
	if sig.HiddenCouplingPairs != 3 || sig.HiddenCouplingEditPairs != 2 || sig.HiddenCouplingReadPairs != 1 {
		t.Fatalf("signals = %+v, want total=3 edit=2 read=1", sig)
	}
}

func TestCoActivityExcludesScratchAndGCPrunesSentinels(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		rel  string
		want bool
	}{
		{".agents/scratch", true},
		{".agents/scratch/note.md", true},
		{"./.agents/scratch/foo", true},
		{".git", true},
		{".git/HEAD", true},
		{"./.git/config", true},
		{"node_modules", true},
		{"node_modules/pkg/index.js", true},
		{"./node_modules/pkg/index.js", true},
		{"web/node_modules/pkg/index.js", true},
		{".agents/scratchpad.md", false},
		{".agents/rules/delivery-map.md", false},
		{".gitignore", false},
		{".github/workflows/ci.yml", false},
		{"node_modules_custom/a.js", false},
		{"web/node_modules_custom/a.js", false},
		{"pkg/alpha/alpha.go", false},
	} {
		if got := isIgnoredCoActivityPath(tc.rel); got != tc.want {
			t.Errorf("isIgnoredCoActivityPath(%q) = %v, want %v", tc.rel, got, tc.want)
		}
	}

	dir := initCoActivityRepo(t)
	home := t.TempDir()
	if err := Index(Options{Dir: dir, Home: home}, io.Discard); err != nil {
		t.Fatalf("Index: %v", err)
	}

	alphaPath := filepath.Join(dir, "pkg", "alpha", "alpha.go")
	betaPath := filepath.Join(dir, "pkg", "beta", "beta.go")
	scratchPath := filepath.Join(dir, ".agents", "scratch", "note.md")
	gitHeadPath := filepath.Join(dir, ".git", "HEAD")
	nodeModPath := filepath.Join(dir, "node_modules", "pkg", "index.js")
	writeFile(t, dir, ".agents/scratch/note.md", "scratch note\n")
	writeFile(t, dir, "node_modules/pkg/index.js", "module.exports = 1;\n")

	sess := "sess-gc-sentinel"
	now := time.Now().Unix()
	const day = int64(24 * 60 * 60)

	// Record tracked reads & edits plus ignored scratch, .git, and node_modules paths.
	for _, p := range []string{alphaPath, betaPath, scratchPath, gitHeadPath, nodeModPath} {
		if _, err := CheckAndRecordRead(dir, sess, p, 1, 10, 1); err != nil {
			t.Fatalf("CheckAndRecordRead %s: %v", p, err)
		}
	}
	for _, p := range []string{alphaPath, betaPath, scratchPath, nodeModPath} {
		if _, err := CheckPreWriteHashWithEdit(dir, "", dir, sess, p, nil); err != nil {
			t.Fatalf("CheckPreWriteHashWithEdit %s: %v", p, err)
		}
	}
	// Also seed a relative path needing Clean+ToSlash normalization (./.agents/scratch/foo).
	st, err := openStore(projectDB(dir), io.Discard)
	if err != nil {
		t.Fatalf("openStore: %v", err)
	}
	defer st.close()
	if _, err := st.db.Exec(`INSERT INTO read_ledger(conversation_id, generation_id, resolved_path, start_line, end_line, sha256, turn_num, hit_count, updated_at)
		VALUES (?, 0, './.agents/scratch/foo', 1, 5, 'sfoo', 1, 1, ?),
		       (?, 0, './.agents/scratch/foo', -1, -1, '', 1, 1, ?)`, sess, now, sess, now); err != nil {
		t.Fatalf("seed relative scratch path: %v", err)
	}

	if err := RecordStopCoActivity(dir, sess); err != nil {
		t.Fatalf("RecordStopCoActivity #1: %v", err)
	}

	// Verify tracked-file pair recorded and ignored paths excluded.
	allRows := queryTestCoActivity(t, dir, "", "", 1)
	if len(allRows) != 2 {
		t.Fatalf("co_activity rows = %+v, want exactly 2 (co_read + co_modified for alpha<->beta)", allRows)
	}
	for _, r := range allRows {
		if r.FileA != "pkg/alpha/alpha.go" || r.FileB != "pkg/beta/beta.go" || r.Count != 1 {
			t.Errorf("unexpected co_activity row: %+v", r)
		}
	}
	if n := count(t, st.db, `SELECT count(*) FROM read_ledger WHERE conversation_id = ? AND start_line = -2 AND end_line = -2`, sess); n != 2 {
		t.Fatalf("expected 2 pair-dedup sentinels after Stop #1, got %d", n)
	}

	// Simulate 25h elapsed: backdate this session's ledger rows and sentinels by 25h,
	// and seed fresh/boundary sentinels plus an active <14d normal read_ledger row.
	oldTS := now - 25*60*60
	if _, err := st.db.Exec(`UPDATE read_ledger SET updated_at = ? WHERE conversation_id = ?`, oldTS, sess); err != nil {
		t.Fatalf("backdate read_ledger: %v", err)
	}
	if _, err := st.db.Exec(`INSERT INTO read_ledger(conversation_id, generation_id, resolved_path, start_line, end_line, sha256, turn_num, hit_count, updated_at) VALUES
		('sess-fresh-sentinel', -1, 'co_read:a.go'||char(0)||'b.go', -2, -2, '', 0, 1, ?),
		('sess-boundary-sentinel', -1, 'co_read:a.go'||char(0)||'b.go', -2, -2, '', 0, 1, ?),
		('sess-active-5d', 0, ?, 1, 10, 's5d', 1, 1, ?)`,
		now-60, now-day, alphaPath, now-5*day); err != nil {
		t.Fatalf("seed sentinel/active rows: %v", err)
	}

	if err := st.gc(now); err != nil {
		t.Fatalf("st.gc(now): %v", err)
	}
	if n := count(t, st.db, `SELECT count(*) FROM read_ledger WHERE conversation_id = ? AND start_line = -2 AND end_line = -2`, sess); n != 0 {
		t.Errorf("stale 25h -2 sentinels survived GC: count=%d, want 0", n)
	}
	if n := count(t, st.db, `SELECT count(*) FROM read_ledger WHERE conversation_id = 'sess-fresh-sentinel' AND start_line = -2 AND end_line = -2`); n != 1 {
		t.Errorf("fresh -2 sentinel pruned: count=%d, want 1", n)
	}
	if n := count(t, st.db, `SELECT count(*) FROM read_ledger WHERE conversation_id = 'sess-boundary-sentinel' AND start_line = -2 AND end_line = -2`); n != 1 {
		t.Errorf("exact 24h boundary -2 sentinel pruned: count=%d, want 1", n)
	}
	if n := count(t, st.db, `SELECT count(*) FROM read_ledger WHERE conversation_id = ? AND start_line >= 0`, sess); n == 0 {
		t.Errorf("25h normal read_ledger rows (<14d) should survive GC, got 0")
	}
	if n := count(t, st.db, `SELECT count(*) FROM read_ledger WHERE conversation_id = 'sess-active-5d' AND start_line >= 0`); n != 1 {
		t.Errorf("5d active normal read_ledger row (<14d) pruned: count=%d, want 1", n)
	}

	// Stop fires again at now (25h after the session's reads/edits): must NOT double-count.
	if err := RecordStopCoActivity(dir, sess); err != nil {
		t.Fatalf("RecordStopCoActivity #2 at +25h: %v", err)
	}
	for _, r := range queryTestCoActivity(t, dir, "pkg/alpha/alpha.go", "", 1) {
		if r.Count != 1 {
			t.Errorf("double-counted %s at +25h: count=%d, want 1", r.Kind, r.Count)
		}
	}

	// Fail-open nil on empty DB / zero stale sentinels.
	emptyStore, err := openStore(filepath.Join(t.TempDir(), "empty.db"), io.Discard)
	if err != nil {
		t.Fatalf("openStore empty: %v", err)
	}
	defer emptyStore.close()
	if err := emptyStore.gc(now); err != nil {
		t.Errorf("emptyStore.gc(now) = %v, want nil", err)
	}
	emptyDir := newRepo(t)
	if err := RecordStopCoActivity(emptyDir, "empty-sess"); err != nil {
		t.Errorf("RecordStopCoActivity on empty repo = %v, want nil", err)
	}
}

func TestCoActivityGCDeletesLegacyIgnoredPaths(t *testing.T) {
	t.Parallel()
	st, err := openStore(filepath.Join(t.TempDir(), "search.db"), io.Discard)
	if err != nil {
		t.Fatalf("openStore: %v", err)
	}
	defer st.close()

	const now = int64(1_760_000_000)
	recent := now - 60

	type seedCase struct {
		fileA, fileB, kind string
		wantSurvive        bool
	}
	cases := []seedCase{
		// Ignored paths in file_a position (must be deleted despite fresh timestamp & high count).
		{".agents/scratch", "tracked.go", "co_modified", false},
		{".agents/scratch/foo.txt", "tracked.go", "co_modified", false},
		{".git", "tracked.go", "co_read", false},
		{".git/HEAD", "tracked.go", "co_read", false},
		{"node_modules", "tracked.go", "co_modified", false},
		{"node_modules/pkg/index.js", "tracked.go", "co_modified", false},
		{"web/node_modules/pkg/index.js", "tracked.go", "co_read", false},
		// Ignored paths in file_b position (must also be deleted).
		{"tracked.go", ".agents/scratch", "co_modified", false},
		{"tracked.go", ".agents/scratch/foo.txt", "co_read", false},
		{"tracked.go", ".git", "co_modified", false},
		{"tracked.go", ".git/HEAD", "co_read", false},
		{"tracked.go", "node_modules", "co_read", false},
		{"tracked.go", "node_modules/pkg/index.js", "co_modified", false},
		{"tracked.go", "web/node_modules/pkg/index.js", "co_modified", false},
		// Lookalike and valid tracked rows (must NOT be deleted).
		{".agents/scratchpad.md", "pkg/a.go", "co_modified", true},
		{"pkg/a.go", ".agents/scratchpad.md", "co_read", true},
		{".gitignore", "pkg/b.go", "co_modified", true},
		{"pkg/b.go", ".gitignore", "co_read", true},
		{"nodeXmodules/x.js", "pkg/c.go", "co_modified", true},
		{"pkg/c.go", "nodeXmodules/x.js", "co_read", true},
		{"node-modules/x.js", "pkg/d.go", "co_modified", true},
		{"pkg/d.go", "node-modules/x.js", "co_read", true},
		{"NODE_MODULES/x.js", "pkg/e.go", "co_modified", true},
		{"pkg/e.go", "NODE_MODULES/x.js", "co_read", true},
		{"internal/my_node_modules_helper.go", "pkg/f.go", "co_modified", true},
		{"pkg/f.go", "internal/my_node_modules_helper.go", "co_read", true},
		{"a.go", "b.go", "co_modified", true},
	}

	for _, tc := range cases {
		if _, err := st.db.Exec(
			`INSERT INTO co_activity(file_a, file_b, kind, count, updated_at) VALUES (?, ?, ?, 10, ?)`,
			tc.fileA, tc.fileB, tc.kind, recent,
		); err != nil {
			t.Fatalf("seed (%s, %s, %s): %v", tc.fileA, tc.fileB, tc.kind, err)
		}
	}

	if err := st.gc(now); err != nil {
		t.Fatalf("st.gc(now): %v", err)
	}
	// Verify second GC pass is idempotent.
	if err := st.gc(now); err != nil {
		t.Fatalf("second st.gc(now): %v", err)
	}

	for _, tc := range cases {
		want := 0
		if tc.wantSurvive {
			want = 1
		}
		got := count(t, st.db,
			`SELECT count(*) FROM co_activity WHERE file_a = ? AND file_b = ? AND kind = ?`,
			tc.fileA, tc.fileB, tc.kind,
		)
		if got != want {
			t.Errorf("co_activity(%q, %q, %q) count = %d, want %d", tc.fileA, tc.fileB, tc.kind, got, want)
		}
	}
}

func TestGitCoChangeHints(t *testing.T) {
	t.Parallel()
	dir, home := newRepo(t), t.TempDir()
	// 6 commits on handler.go: 4 with repo.go (0.67 >= 0.60), 3 with mid.go (0.50 < 0.60), 1 with noise.go (< 3).
	batches := [][]string{
		{"pkg/api/handler.go", "pkg/store/repo.go", "pkg/mid/mid.go"},
		{"pkg/api/handler.go", "pkg/store/repo.go", "pkg/mid/mid.go"},
		{"pkg/api/handler.go", "pkg/store/repo.go", "pkg/mid/mid.go"},
		{"pkg/api/handler.go", "pkg/store/repo.go"},
		{"pkg/api/handler.go", "pkg/weak/noise.go"},
		{"pkg/api/handler.go"},
	}
	for i, files := range batches {
		for _, rel := range files {
			writeFile(t, dir, rel, "package p\n// c"+string(rune('1'+i))+"\n")
		}
		commitAll(t, dir, "c"+string(rune('1'+i)))
	}
	head1 := strings.TrimSpace(gitT(t, dir, "rev-parse", "HEAD"))
	if err := Index(Options{Dir: dir, Home: home}, &bytes.Buffer{}); err != nil {
		t.Fatalf("initial Index: %v", err)
	}
	st, err := openStore(projectDB(dir), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	var lastSHA string
	if err := st.db.QueryRow(`SELECT last_sha FROM git_cochange_state WHERE project = ?`, dir).Scan(&lastSHA); err != nil || lastSHA != head1 {
		t.Fatalf("last_sha = (%q, %v), want %q", lastSHA, err, head1)
	}
	if n := count(t, st.db, `SELECT commits FROM git_cochange_files WHERE project = ? AND file = 'pkg/api/handler.go'`, dir); n != 6 {
		t.Fatalf("handler.go commits = %d, want 6", n)
	}
	if n := count(t, st.db, `SELECT co_commits FROM git_cochange WHERE project = ? AND file_a = 'pkg/api/handler.go' AND file_b = 'pkg/store/repo.go'`, dir); n != 4 {
		t.Fatalf("handler <-> repo co_commits = %d, want 4", n)
	}
	hints := (&scope{st: st, projects: []string{dir}}).activeCoChangeHints(map[string]bool{"pkg/api/handler.go": true})
	if len(hints) != 1 || !strings.Contains(hints[0], "pkg/store/repo.go") || !strings.Contains(hints[0], "git_cochange") {
		t.Fatalf("activeCoChangeHints = %+v, want only git_cochange for pkg/store/repo.go", hints)
	}

	// Incremental commit updates counts.
	_ = st.close()
	writeFile(t, dir, "pkg/api/handler.go", "package p\n// c7\n")
	writeFile(t, dir, "pkg/store/repo.go", "package p\n// c7\n")
	commitAll(t, dir, "c7")
	head2 := strings.TrimSpace(gitT(t, dir, "rev-parse", "HEAD"))
	if err := Index(Options{Dir: dir, Home: home}, &bytes.Buffer{}); err != nil {
		t.Fatalf("incremental Index: %v", err)
	}
	st, err = openStore(projectDB(dir), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if n := count(t, st.db, `SELECT co_commits FROM git_cochange WHERE project = ? AND file_a = 'pkg/api/handler.go' AND file_b = 'pkg/store/repo.go'`, dir); n != 5 {
		t.Fatalf("post-incremental co_commits = %d, want 5", n)
	}

	// Rebase/amend triggers Delta.Reset and truncates stale phantom row.
	if _, err := st.db.Exec(`INSERT INTO git_cochange(project, file_a, file_b, co_commits, last_commit_ts) VALUES (?, 'pkg/api/handler.go', 'pkg/phantom/stale.go', 99, 1700000000)`, dir); err != nil {
		t.Fatal(err)
	}
	_ = st.close()
	gitT(t, dir, "commit", "--amend", "-q", "-m", "c7 amended")
	head3 := strings.TrimSpace(gitT(t, dir, "rev-parse", "HEAD"))
	if head3 == head2 {
		t.Fatalf("amend did not change HEAD")
	}
	if err := Index(Options{Dir: dir, Home: home}, &bytes.Buffer{}); err != nil {
		t.Fatalf("post-amend Index: %v", err)
	}
	st, err = openStore(projectDB(dir), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	defer st.close()
	if err := st.db.QueryRow(`SELECT last_sha FROM git_cochange_state WHERE project = ?`, dir).Scan(&lastSHA); err != nil || lastSHA != head3 {
		t.Fatalf("post-reset last_sha = (%q, %v), want %q", lastSHA, err, head3)
	}
	if count(t, st.db, `SELECT count(*) FROM git_cochange WHERE project = ? AND file_b = 'pkg/phantom/stale.go'`, dir) != 0 {
		t.Fatalf("Delta.Reset did not truncate phantom row")
	}
	if n := count(t, st.db, `SELECT co_commits FROM git_cochange WHERE project = ? AND file_a = 'pkg/api/handler.go' AND file_b = 'pkg/store/repo.go'`, dir); n != 5 {
		t.Fatalf("post-reset co_commits = %d, want 5", n)
	}

	// Union & dedup: git_cochange (5/7=0.71) beats co_modified:3 (0.60); co_modified:20 (0.91) beats git_cochange.
	recent := time.Now().Unix() - 60
	if _, err := st.db.Exec(`INSERT INTO co_activity(file_a, file_b, kind, count, updated_at) VALUES
		('pkg/api/handler.go', 'pkg/store/repo.go', 'co_modified', 3, ?),
		('pkg/api/handler.go', 'pkg/session/only.go', 'co_modified', 4, ?)`, recent, recent); err != nil {
		t.Fatal(err)
	}
	sc := &scope{st: st, projects: []string{dir}}
	u1 := sc.activeCoChangeHints(map[string]bool{"pkg/api/handler.go": true})
	if len(u1) != 2 || !strings.Contains(u1[0], "pkg/store/repo.go") || !strings.Contains(u1[0], "git_cochange") || !strings.Contains(u1[1], "pkg/session/only.go") {
		t.Fatalf("unionHints (git wins) = %+v", u1)
	}
	if _, err := st.db.Exec(`UPDATE co_activity SET count = 20 WHERE file_a = 'pkg/api/handler.go' AND file_b = 'pkg/store/repo.go'`); err != nil {
		t.Fatal(err)
	}
	u2 := sc.activeCoChangeHints(map[string]bool{"pkg/api/handler.go": true})
	if len(u2) != 2 || !strings.Contains(u2[0], "pkg/store/repo.go") || !strings.Contains(u2[0], "co_modified: 20") {
		t.Fatalf("unionHints (session wins) = %+v", u2)
	}
}

func TestRefreshGitCoChangeStopsOnNonNoRowsStateError(t *testing.T) {
	t.Parallel()
	dir, home := newRepo(t), t.TempDir()
	writeFile(t, dir, "a.go", "package p\n// 1\n")
	writeFile(t, dir, "b.go", "package p\n// 1\n")
	commitAll(t, dir, "c1")
	if err := Index(Options{Dir: dir, Home: home}, &bytes.Buffer{}); err != nil {
		t.Fatalf("Index: %v", err)
	}
	st, err := openStore(projectDB(dir), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	defer st.close()

	// Seed a sentinel row in git_cochange_files and make SELECT last_sha return a non-sql.ErrNoRows scan error (NULL into string).
	for _, stmt := range []string{
		`INSERT OR REPLACE INTO git_cochange_files(project, file, commits, last_commit_ts) VALUES (?, 'sentinel/keep.go', 77, 1700000000)`,
		`DROP TABLE git_cochange_state`,
		`CREATE TABLE git_cochange_state(project TEXT PRIMARY KEY, last_sha TEXT, updated_at INT NOT NULL)`,
		`INSERT INTO git_cochange_state(project, last_sha, updated_at) VALUES (?, NULL, 1)`,
	} {
		var execErr error
		if strings.Contains(stmt, "?") {
			_, execErr = st.db.Exec(stmt, dir)
		} else {
			_, execErr = st.db.Exec(stmt)
		}
		if execErr != nil {
			t.Fatalf("setup (%s): %v", stmt, execErr)
		}
	}

	st.refreshGitCoChange(context.Background(), dir, dir, time.Now().Unix())
	if n := count(t, st.db, `SELECT count(*) FROM git_cochange_files WHERE project = ? AND file = 'sentinel/keep.go'`, dir); n != 1 {
		t.Fatalf("refreshGitCoChange ignored non-ErrNoRows Scan error and reset git_cochange_files (sentinel count=%d, want 1)", n)
	}
}

func TestImpactSentinelGC(t *testing.T) {
	t.Parallel()
	st, err := openStore(filepath.Join(t.TempDir(), "search.db"), io.Discard)
	if err != nil {
		t.Fatalf("openStore: %v", err)
	}
	defer st.close()

	const now = int64(1_760_000_000)
	const day = int64(24 * 60 * 60)

	for _, stmt := range []struct {
		conv, path, sha string
		start, end      int
		updatedAt       int64
	}{
		{"c-stale", "/repo/api/handler.go", "", -3, -3, now - day - 1},
		{"c-boundary", "/repo/api/handler.go", "", -3, -3, now - day},
		{"c-fresh", "/repo/api/handler.go", "", -3, -3, now - 60},
		{"c-preinv-2d", preInvocationSentinel, "prompt-sha", -3, -3, now - 2*day},
		{"c-preinv-15d", preInvocationSentinel, "old-sha", -3, -3, now - 15*day},
		{"c-write-2d", "/repo/api/handler.go", "", -1, -1, now - 2*day},
	} {
		if _, err := st.db.Exec(
			`INSERT INTO read_ledger(conversation_id, generation_id, resolved_path, start_line, end_line, sha256, turn_num, hit_count, updated_at) VALUES (?, 0, ?, ?, ?, ?, 1, 1, ?)`,
			stmt.conv, stmt.path, stmt.start, stmt.end, stmt.sha, stmt.updatedAt,
		); err != nil {
			t.Fatalf("seed %s: %v", stmt.conv, err)
		}
	}

	if err := st.gc(now); err != nil {
		t.Fatalf("st.gc(now): %v", err)
	}

	for _, tc := range []struct {
		conv string
		want int
	}{
		{"c-stale", 0},
		{"c-boundary", 1},
		{"c-fresh", 1},
		{"c-preinv-2d", 1},
		{"c-preinv-15d", 0},
		{"c-write-2d", 1},
	} {
		if got := count(t, st.db, `SELECT count(*) FROM read_ledger WHERE conversation_id = ?`, tc.conv); got != tc.want {
			t.Errorf("read_ledger(%s) count = %d, want %d", tc.conv, got, tc.want)
		}
	}
}

func TestCoChangeHintsFilterSanitizeAndPreV17Fallback(t *testing.T) {
	t.Parallel()
	st, err := openStore(filepath.Join(t.TempDir(), "search.db"), io.Discard)
	if err != nil {
		t.Fatalf("openStore: %v", err)
	}
	defer st.close()
	sc := &scope{st: st, projects: []string{"/repo"}}

	// Excluded/secret pairs must not evict valid hints ranked behind them, and control chars are sanitized.
	sessRows := []sessionCoChangeRow{
		{fileA: "api/a.go", fileB: ".env", kind: "co_modified", count: 99},
		{fileA: "api/a.go", fileB: "credentials.json", kind: "co_modified", count: 88},
		{fileA: "api/a.go", fileB: "docs/api\x1b[31m.md", kind: "co_modified", count: 5},
	}
	gotSess := buildSessionCoChangeHints(map[string]bool{"api/a.go": true}, sessRows, 1)
	if len(gotSess) != 1 || strings.Contains(gotSess[0].text, ".env") || strings.Contains(gotSess[0].text, "credentials.json") || strings.Contains(gotSess[0].text, "\x1b") {
		t.Fatalf("buildSessionCoChangeHints = %+v, want 1 sanitized non-excluded hint", gotSess)
	}

	// Pre-v17 read-only DB lacking git_cochange table still returns session co_activity hints.
	if _, err := st.db.Exec(`INSERT INTO co_activity(file_a, file_b, kind, count, updated_at) VALUES ('api/a.go', 'docs/a.md', 'co_modified', 4, 1700000000)`); err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.Exec(`DROP TABLE git_cochange`); err != nil {
		t.Fatal(err)
	}
	sRows, gRows := sc.queryCombinedCoChangeRows([]string{"api/a.go"}, 3, 3)
	if len(sRows) != 1 || sRows[0].fileB != "docs/a.md" || len(gRows) != 0 {
		t.Fatalf("pre-v17 fallback = (session=%+v, git=%+v), want 1 session hint and 0 git rows", sRows, gRows)
	}
}

func TestCoActivityHintsEmptyGuard(t *testing.T) {
	t.Parallel()
	st, err := openStore(filepath.Join(t.TempDir(), "search.db"), io.Discard)
	if err != nil {
		t.Fatalf("openStore: %v", err)
	}
	defer st.close()
	sc := &scope{st: st, projects: []string{"/repo"}}

	// Empty pairs slice must return nil cleanly without issuing broken SQL.
	if got := sc.fetchGitCoChangeFileCommits(nil); got != nil {
		t.Fatalf("fetchGitCoChangeFileCommits(nil) = %v, want nil", got)
	}
	if got := sc.fetchGitCoChangeFileCommits([]gitCoChangePairRow{}); got != nil {
		t.Fatalf("fetchGitCoChangeFileCommits(empty) = %v, want nil", got)
	}

	// Pre-filter LIMIT 50 in buildGitCoChangeHints must not drop a high-prob pair
	// ranked behind >50 low-probability high-co_commits pairs.
	const proj = "/repo"
	if _, err := st.db.Exec(`INSERT INTO git_cochange_files(project, file, commits, last_commit_ts) VALUES (?, 'api/target.go', 100, 1700000000)`, proj); err != nil {
		t.Fatal(err)
	}
	var pairs []gitCoChangePairRow
	for i := 0; i < 60; i++ {
		noisy := filepath.ToSlash(filepath.Join("pkg", "noisy_"+string(rune('a'+(i/26)))+string(rune('a'+(i%26)))+".go"))
		if _, err := st.db.Exec(`INSERT INTO git_cochange_files(project, file, commits, last_commit_ts) VALUES (?, ?, 100, 1700000000)`, proj, noisy); err != nil {
			t.Fatal(err)
		}
		pairs = append(pairs, gitCoChangePairRow{project: proj, fileA: "api/target.go", fileB: noisy, coCommits: 10})
	}
	if _, err := st.db.Exec(`INSERT INTO git_cochange_files(project, file, commits, last_commit_ts) VALUES (?, 'api/strong_pair.go', 4, 1700000000), (?, 'api/strong_target.go', 4, 1700000000)`, proj, proj); err != nil {
		t.Fatal(err)
	}
	pairs = append(pairs, gitCoChangePairRow{project: proj, fileA: "api/strong_pair.go", fileB: "api/strong_target.go", coCommits: 3})

	hints := sc.buildGitCoChangeHints(map[string]bool{"api/target.go": true, "api/strong_target.go": true}, pairs, gitCoChangePairLimit, gitCoChangeMinProb)
	if len(hints) != 1 || !strings.Contains(hints[0].text, "api/strong_pair.go") {
		t.Fatalf("buildGitCoChangeHints dropped high-prob pair behind low-prob pairs: got %+v", hints)
	}

	// Pre-filter LIMIT 200 in queryGraphGitCoChange must not drop a high-prob pair
	// ranked behind >200 low-probability high-co_commits pairs.
	for i := 0; i < 210; i++ {
		fa := fmt.Sprintf("noisy/f%03d_a.go", i)
		fb := fmt.Sprintf("noisy/f%03d_b.go", i)
		if _, err := st.db.Exec(`INSERT INTO git_cochange_files(project, file, commits, last_commit_ts) VALUES (?, ?, 100, 1700000000), (?, ?, 100, 1700000000)`, proj, fa, proj, fb); err != nil {
			t.Fatal(err)
		}
		if _, err := st.db.Exec(`INSERT INTO git_cochange(project, file_a, file_b, co_commits, last_commit_ts) VALUES (?, ?, ?, 10, 1700000000)`, proj, fa, fb); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.db.Exec(`INSERT INTO git_cochange(project, file_a, file_b, co_commits, last_commit_ts) VALUES (?, 'api/strong_pair.go', 'api/strong_target.go', 3, 1700000000)`, proj); err != nil {
		t.Fatal(err)
	}
	exported, err := sc.queryGraphGitCoChange(3, gitCoChangeMinProb)
	if err != nil {
		t.Fatalf("queryGraphGitCoChange: %v", err)
	}
	if len(exported) != 1 || exported[0].FileA != "api/strong_pair.go" || exported[0].FileB != "api/strong_target.go" {
		t.Fatalf("queryGraphGitCoChange dropped high-prob pair behind >200 low-prob pairs: got %+v", exported)
	}
}
