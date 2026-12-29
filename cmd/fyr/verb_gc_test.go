package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/gc"
	"github.com/kesokaj/fyr/internal/harness"
)

func runGCCmd(t *testing.T, args ...string) (string, int) {
	t.Helper()
	var out bytes.Buffer
	err := run(args, &out)
	return out.String(), exitOf(err)
}

func withGCTestOverride(t *testing.T, home string, mutate func(*gcTestOverride)) {
	t.Helper()
	key := cliHomeKey(home)
	if key == "" {
		return
	}
	prev, hadPrev := gcTestHomes.Load(key)
	var ov gcTestOverride
	if hadPrev {
		ov = prev.(gcTestOverride)
	}
	mutate(&ov)
	gcTestHomes.Store(key, ov)
	t.Cleanup(func() {
		if hadPrev {
			gcTestHomes.Store(key, prev)
		} else {
			gcTestHomes.Delete(key)
		}
	})
}

func TestGCHomeOverrideParallelSeam(t *testing.T) {
	t.Parallel()

	t.Run("unset home falls back cleanly", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		if _, ok := gcTestOverrideFor(home); ok {
			t.Fatalf("unexpected override for fresh home %s", home)
		}
		if _, ok := gcTestOverrideFor(""); ok {
			t.Fatal("unexpected override for empty home")
		}
		if got := gcNowFor(home)(); got.IsZero() {
			t.Error("gcNowFor(unset)() returned zero time")
		}
		if got := gcEnvFor(home, "PATH"); got != os.Getenv("PATH") {
			t.Errorf("gcEnvFor(unset, PATH) = %q, want os.Getenv(PATH)", got)
		}
		if got := gcEnvFor("", "PATH"); got != os.Getenv("PATH") {
			t.Errorf("gcEnvFor(empty, PATH) = %q, want os.Getenv(PATH)", got)
		}
		// Unset home falls back to global gcSpawnDetached (no-op in TestMain).
		if err := gcSpawnDetachedFor(home, ""); err != nil {
			t.Errorf("gcSpawnDetachedFor(unset) err = %v", err)
		}
	})

	t.Run("concurrent isolated overrides do not leak across homes", func(t *testing.T) {
		t.Parallel()
		for i := range 8 {
			i := i
			t.Run(strings.Repeat("g", i+1), func(t *testing.T) {
				t.Parallel()
				assertIsolatedGCOverride(t, i)
			})
		}
	})
}

func assertIsolatedGCOverride(t *testing.T, idx int) {
	t.Helper()
	home := t.TempDir()
	sibling := t.TempDir()
	wantNow := time.Date(2026, 12, 1+idx, 10, idx, 0, 0, time.UTC)
	wantConv := "conv-gc-seam-" + filepath.Base(home)
	var gotSpawnHome, gotSpawnRoot string

	withGCTestOverride(t, home, func(ov *gcTestOverride) {
		ov.now = func() time.Time { return wantNow }
		ov.env = func(k string) string {
			switch k {
			case convEnvConvID:
				return wantConv
			case "PATH":
				return ""
			default:
				return ""
			}
		}
		ov.spawnDetached = func(h, r string) error {
			gotSpawnHome, gotSpawnRoot = h, r
			return nil
		}
	})

	alias := filepath.Join(home, ".", filepath.Base(home), "..")
	if got := gcNowFor(alias)(); !got.Equal(wantNow) {
		t.Fatalf("gcNowFor(alias) = %v, want %v", got, wantNow)
	}
	if got := gcEnvFor(alias, convEnvConvID); got != wantConv {
		t.Fatalf("gcEnvFor(alias, convID) = %q, want %q", got, wantConv)
	}
	if got := gcEnvFor(alias, "PATH"); got != "" {
		t.Fatalf("gcEnvFor(alias, PATH) = %q, want empty override", got)
	}
	if err := gcSpawnDetachedFor(alias, "/repo/x"); err != nil {
		t.Fatalf("gcSpawnDetachedFor(alias) err = %v", err)
	}
	if gotSpawnHome != alias || gotSpawnRoot != "/repo/x" {
		t.Fatalf("spawn args = (%q, %q), want (%q, /repo/x)", gotSpawnHome, gotSpawnRoot, alias)
	}
	// Sibling home without override must not observe this home's override.
	if _, ok := gcTestOverrideFor(sibling); ok {
		t.Fatalf("override leaked to sibling home %s", sibling)
	}
	if got := gcEnvFor(sibling, convEnvConvID); got == wantConv {
		t.Fatalf("env override leaked to sibling home: %q", got)
	}
}

func makeGCScratchRepo(t *testing.T) (string, string) {
	t.Helper()
	repo := recordRepoDir(t)
	home := t.TempDir()
	scratch := filepath.Join(repo, ".agents", "scratch")
	if err := os.MkdirAll(scratch, 0o755); err != nil {
		t.Fatal(err)
	}
	return repo, home
}

func backdateTree(t *testing.T, root string, ts time.Time) {
	t.Helper()
	err := filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return nil
		}
		return os.Chtimes(p, ts, ts)
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(root, ts, ts)
}

func TestGCOnOffConfigAndCorruptRecovery(t *testing.T) {
	t.Parallel()
	home := t.TempDir()

	// Dry-run writes nothing.
	out, code := runGCCmd(t, "gc", "on", "--hook-interval", "12h", "--grace", "5m", "--keep-eval-runs", "5", "--dry-run", "--json", "--home", home)
	if code != 0 {
		t.Fatalf("gc on --dry-run exit %d:\n%s", code, out)
	}
	obj := mustJSONObject(t, "gc on --dry-run", out)
	if obj["ok"] != true || obj["dry_run"] != true || obj["subcommand"] != "on" {
		t.Errorf("unexpected dry-run json: %v", obj)
	}
	if _, err := os.Stat(gc.ConfigPath(home)); !os.IsNotExist(err) {
		t.Fatalf("dry-run created gc.json: %v", err)
	}

	// Real on persists custom values.
	out, code = runGCCmd(t, "gc", "on", "--hook-interval", "12h", "--grace", "5m", "--keep-eval-runs", "5", "--home", home)
	if code != 0 || !strings.Contains(out, "gc: on (hook_interval=12h grace_window=5m keep_eval_runs=5)") {
		t.Fatalf("gc on exit %d:\n%s", code, out)
	}
	cfg, found, err := gc.LoadConfig(home)
	if err != nil || !found || !cfg.Enabled || cfg.HookInterval != "12h" || cfg.GraceWindow != "5m" || cfg.KeepEvalRuns != 5 {
		t.Fatalf("loaded cfg=%+v found=%v err=%v", cfg, found, err)
	}

	// Invalid bounds exit 2.
	for _, bad := range [][]string{
		{"gc", "on", "--hook-interval", "5m", "--home", home},
		{"gc", "on", "--grace", "30s", "--home", home},
		{"gc", "on", "--keep-eval-runs", "51", "--home", home},
		{"gc", "on", "--keep-eval-runs", "-1", "--home", home},
	} {
		if _, c := runGCCmd(t, bad...); c != 2 {
			t.Errorf("%v: exit %d, want 2", bad, c)
		}
	}

	// Corrupt gc.json: off recovers cleanly and writes enabled=false.
	if err := os.WriteFile(gc.ConfigPath(home), []byte("{corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, code = runGCCmd(t, "gc", "off", "--json", "--home", home)
	if code != 0 {
		t.Fatalf("gc off recovery exit %d:\n%s", code, out)
	}
	cfg, found, err = gc.LoadConfig(home)
	if err != nil || !found || cfg.Enabled {
		t.Fatalf("after off recovery: cfg=%+v found=%v err=%v", cfg, found, err)
	}
}

func TestGCMarkKeepRunAndJSON(t *testing.T) {
	t.Parallel()
	repo, home := makeGCScratchRepo(t)
	scratch := filepath.Join(repo, ".agents", "scratch")
	oldTS := time.Now().UTC().Add(-48 * time.Hour)

	expDir := filepath.Join(scratch, "old-sandbox")
	keepDir := filepath.Join(scratch, "pinned-sandbox")
	stripDir := filepath.Join(scratch, "strip-me")
	unlabeledDir := filepath.Join(scratch, "user-research")
	for _, d := range []string{expDir, keepDir, filepath.Join(stripDir, "cache"), unlabeledDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	expFile := filepath.Join(scratch, "draft-old.md")
	keepFile := filepath.Join(scratch, "draft-keep.md")
	outsideFile := filepath.Join(repo, "README-note.md")
	for _, f := range []string{
		filepath.Join(expDir, "a.txt"), filepath.Join(keepDir, "b.txt"),
		filepath.Join(stripDir, "cache", "big.bin"), filepath.Join(stripDir, "keep.log"),
		filepath.Join(unlabeledDir, "notes.md"), expFile, keepFile, outsideFile,
	} {
		if err := os.WriteFile(f, []byte("hello world\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// Mark dirs and files.
	out, code := runGCCmd(t, "gc", "mark", expDir, keepDir, "--ttl", "1h", "--producer", "test", "--json", "--home", home, "--dir", repo)
	if code != 0 {
		t.Fatalf("mark dirs exit %d:\n%s", code, out)
	}
	if obj := mustJSONObject(t, "mark dirs", out); obj["ok"] != true {
		t.Errorf("mark dirs json ok != true: %v", obj)
	}
	if out, c := runGCCmd(t, "gc", "mark", stripDir, "--ttl", "1h", "--mode", "strip", "--strip-path", "cache", "--home", home, "--dir", repo); c != 0 {
		t.Fatalf("mark strip exit %d:\n%s", c, out)
	}
	if out, c := runGCCmd(t, "gc", "mark", expFile, keepFile, "--ttl", "1h", "--producer", "draft", "--home", home, "--dir", repo); c != 0 {
		t.Fatalf("mark files exit %d:\n%s", c, out)
	}

	// Keep pins one dir and one file.
	out, code = runGCCmd(t, "gc", "keep", keepDir, keepFile, "--json", "--home", home, "--dir", repo)
	if code != 0 {
		t.Fatalf("keep exit %d:\n%s", code, out)
	}
	if obj := mustJSONObject(t, "keep", out); obj["ok"] != true {
		t.Errorf("keep json ok != true: %v", obj)
	}

	// Must-fail mark & keep cases: symlinks, outside scratch, protected names, bad flags.
	sym := filepath.Join(scratch, "sym-link")
	if err := os.Symlink(expFile, sym); err != nil {
		t.Fatal(err)
	}
	gitkeep := filepath.Join(scratch, ".gitkeep")
	if err := os.WriteFile(gitkeep, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		args []string
		want int
	}{
		{[]string{"gc", "mark", sym, "--home", home, "--dir", repo}, 1},
		{[]string{"gc", "keep", sym, "--home", home, "--dir", repo}, 1},
		{[]string{"gc", "mark", outsideFile, "--home", home, "--dir", repo}, 1},
		{[]string{"gc", "mark", gitkeep, "--home", home, "--dir", repo}, 1},
		{[]string{"gc", "mark", scratch, "--home", home, "--dir", repo}, 1},
		{[]string{"gc", "mark", repo, "--home", home, "--dir", repo}, 1},
		{[]string{"gc", "mark", expDir, "--mode", "strip", "--home", home, "--dir", repo}, 2},
		{[]string{"gc", "mark", expFile, "--mode", "children", "--home", home, "--dir", repo}, 2},
		{[]string{"gc", "mark", expDir, "--ttl", "bad", "--home", home, "--dir", repo}, 2},
	} {
		if o, c := runGCCmd(t, tc.args...); c != tc.want {
			t.Errorf("%v: exit %d, want %d\n%s", tc.args, c, tc.want, o)
		}
	}

	// Backdate markers & targets so TTL + grace elapsed.
	for _, p := range []string{expDir, keepDir, stripDir, expFile, keepFile} {
		backdateTree(t, p, oldTS)
	}
	for _, d := range []string{expDir, keepDir, stripDir} {
		m, err := gc.ReadDirMarker(d)
		if err != nil {
			t.Fatal(err)
		}
		m.CreatedAt = oldTS.Format(time.RFC3339)
		if err := gc.WriteDirMarker(d, m); err != nil {
			t.Fatal(err)
		}
		backdateTree(t, d, oldTS)
	}
	for _, f := range []string{expFile, keepFile} {
		if err := gc.MarkFile(repo, f, gc.ManifestEntry{Producer: "draft", CreatedAt: oldTS.Format(time.RFC3339), TTL: "1h"}); err != nil {
			t.Fatal(err)
		}
		_ = os.Chtimes(f, oldTS, oldTS)
	}

	// Dry-run previews deletions without touching disk.
	out, code = runGCCmd(t, "gc", "--dry-run", "--scope", "project", "--json", "--home", home, "--dir", repo)
	if code != 0 {
		t.Fatalf("gc --dry-run exit %d:\n%s", code, out)
	}
	var dryPayload struct {
		OK     bool      `json:"ok"`
		DryRun bool      `json:"dry_run"`
		Report gc.Report `json:"report"`
	}
	if err := json.Unmarshal([]byte(out), &dryPayload); err != nil {
		t.Fatalf("unmarshal dry-run: %v\n%s", err, out)
	}
	if !dryPayload.OK || !dryPayload.DryRun || dryPayload.Report.DeletedCount() == 0 {
		t.Fatalf("unexpected dry-run report: %+v", dryPayload)
	}
	if _, err := os.Stat(expDir); err != nil {
		t.Fatalf("dry-run deleted expDir: %v", err)
	}

	// Real bare `fyr gc` (default run) deletes expired marked entries and keeps pinned + unlabeled.
	out, code = runGCCmd(t, "gc", "--scope", "project", "--force", "--json", "--home", home, "--dir", repo)
	if code != 0 {
		t.Fatalf("gc run exit %d:\n%s", code, out)
	}
	if _, err := os.Stat(expDir); !os.IsNotExist(err) {
		t.Errorf("expDir still exists after gc: %v", err)
	}
	if _, err := os.Stat(expFile); !os.IsNotExist(err) {
		t.Errorf("expFile still exists after gc: %v", err)
	}
	if _, err := os.Stat(filepath.Join(stripDir, "cache")); !os.IsNotExist(err) {
		t.Errorf("stripDir/cache still exists after gc: %v", err)
	}
	for _, mustStay := range []string{keepDir, keepFile, filepath.Join(stripDir, "keep.log"), filepath.Join(unlabeledDir, "notes.md")} {
		if _, err := os.Stat(mustStay); err != nil {
			t.Errorf("expected %s to stay: %v", mustStay, err)
		}
	}
}

func TestGCFromHookSafetyAndFailOpen(t *testing.T) {
	t.Parallel()
	repo, home := makeGCScratchRepo(t)

	// Unsafe combinations exit 2.
	for _, args := range [][]string{
		{"gc", "run", "--from-hook", "--force", "--home", home, "--dir", repo},
		{"gc", "run", "--from-hook", "--scope", "tmp", "--home", home, "--dir", repo},
		{"gc", "run", "--scope", "project,", "--home", home, "--dir", repo},
		{"gc", "run", "--max-age", "bad", "--home", home, "--dir", repo},
	} {
		if out, c := runGCCmd(t, args...); c != 2 {
			t.Errorf("%v: exit %d, want 2\n%s", args, c, out)
		}
	}

	// Corrupt gc.json: manual exits 1, --from-hook fails open exit 0.
	if err := os.MkdirAll(filepath.Dir(gc.ConfigPath(home)), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(gc.ConfigPath(home), []byte("{bad"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, c := runGCCmd(t, "gc", "run", "--scope", "project", "--home", home, "--dir", repo); c != 1 {
		t.Errorf("manual gc on corrupt config: exit %d, want 1\n%s", c, out)
	}
	if out, c := runGCCmd(t, "gc", "run", "--from-hook", "--scope", "project", "--home", home, "--dir", repo); c != 0 {
		t.Errorf("--from-hook on corrupt config: exit %d, want 0\n%s", c, out)
	}

	// Kill switch FYR_NO_AUTO_GC=1 causes --from-hook to skip cleanly with exit 0.
	if err := gc.SaveConfig(home, gc.DefaultConfig()); err != nil {
		t.Fatal(err)
	}
	withGCTestOverride(t, home, func(ov *gcTestOverride) {
		ov.env = func(k string) string {
			if k == gc.EnvNoAutoGC {
				return "1"
			}
			return os.Getenv(k)
		}
	})
	out, c := runGCCmd(t, "gc", "run", "--from-hook", "--scope", "project", "--home", home, "--dir", repo)
	if c != 0 || !strings.Contains(out, "skipped") {
		t.Errorf("--from-hook with kill switch: exit %d\n%s", c, out)
	}
}

func TestGCAdoptAndLogSubcommands(t *testing.T) {
	t.Parallel()
	repo, home := makeGCScratchRepo(t)
	scratch := filepath.Join(repo, ".agents", "scratch")
	relDir := filepath.Join(scratch, "release-v1.0.0")
	userDir := filepath.Join(scratch, "drawio-research")
	for _, d := range []string{relDir, userDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(relDir, "fyr.zip"), []byte("zip"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(scratch, "plan-old.md"), []byte("plan"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(userDir, "idea.md"), []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Missing log prints placeholder text and found=false in JSON.
	if out, c := runGCCmd(t, "gc", "log", "--home", home); c != 0 || strings.TrimSpace(out) != "no gc log yet" {
		t.Fatalf("empty gc log: exit %d out=%q", c, out)
	}
	if out, c := runGCCmd(t, "gc", "log", "--json", "--home", home); c != 0 {
		t.Fatalf("empty gc log --json: exit %d out=%s", c, out)
	} else if obj := mustJSONObject(t, "empty gc log", out); obj["found"] != false {
		t.Errorf("expected found=false: %v", obj)
	}

	// adopt --scope db exits 2.
	if _, c := runGCCmd(t, "gc", "adopt", "--scope", "db", "--home", home, "--dir", repo); c != 2 {
		t.Errorf("adopt --scope db: exit %d, want 2", c)
	}

	// adopt --dry-run previews without writing markers.
	out, c := runGCCmd(t, "gc", "adopt", "--dry-run", "--scope", "project", "--json", "--home", home, "--dir", repo)
	if c != 0 {
		t.Fatalf("adopt --dry-run exit %d:\n%s", c, out)
	}
	if _, err := os.Stat(gc.DirMarkerPath(relDir)); !os.IsNotExist(err) {
		t.Fatalf("adopt --dry-run wrote marker: %v", err)
	}

	// Real adopt labels legacy shapes and ignores user dir.
	out, c = runGCCmd(t, "gc", "adopt", "--scope", "project", "--home", home, "--dir", repo)
	if c != 0 || !strings.Contains(out, "gc adopt: done") {
		t.Fatalf("adopt exit %d:\n%s", c, out)
	}
	if _, err := gc.ReadDirMarker(relDir); err != nil {
		t.Errorf("relDir marker missing after adopt: %v", err)
	}
	if _, err := os.Stat(gc.DirMarkerPath(userDir)); !os.IsNotExist(err) {
		t.Errorf("adopt must never label arbitrary user dir: %v", err)
	}

	// Run gc twice to populate gc.log, then verify log --lines and --all.
	for range 2 {
		if out, c := runGCCmd(t, "gc", "run", "--scope", "project", "--home", home, "--dir", repo); c != 0 {
			t.Fatalf("gc run exit %d:\n%s", c, out)
		}
	}
	out, c = runGCCmd(t, "gc", "log", "--lines", "1", "--json", "--home", home)
	if c != 0 {
		t.Fatalf("gc log --lines 1 exit %d:\n%s", c, out)
	}
	var logPayload struct {
		OK    bool     `json:"ok"`
		Found bool     `json:"found"`
		Lines []string `json:"lines"`
	}
	if err := json.Unmarshal([]byte(out), &logPayload); err != nil {
		t.Fatalf("unmarshal log: %v\n%s", err, out)
	}
	if !logPayload.OK || !logPayload.Found || len(logPayload.Lines) != 1 {
		t.Errorf("unexpected log payload: %+v", logPayload)
	}
	out, c = runGCCmd(t, "gc", "log", "--all", "--home", home)
	if c != 0 || len(strings.Split(strings.TrimSpace(out), "\n")) < 2 {
		t.Errorf("gc log --all exit %d out=%q", c, out)
	}
}

func TestGCDBScopeCompactAndWAL(t *testing.T) {
	t.Parallel()
	repo, home := makeGCScratchRepo(t)
	if out, c := runGCCmd(t, "index", "--home", home, "--dir", repo); c != 0 {
		t.Fatalf("index exit %d:\n%s", c, out)
	}
	bodyPath := filepath.Join(t.TempDir(), "body.md")
	if err := os.WriteFile(bodyPath, []byte("# Note\n\nDurable record body.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	recOut, c := runGCCmd(t, "record", "add", "change", "--title", "Keep me", "--body-file", bodyPath, "--home", home, "--dir", repo)
	if c != 0 {
		t.Fatalf("record add exit %d:\n%s", c, recOut)
	}
	recID := strings.TrimSpace(recOut)

	out, code := runGCCmd(t, "gc", "run", "--scope", "db", "--vacuum", "--json", "--home", home, "--dir", repo)
	if code != 0 {
		t.Fatalf("gc --scope db exit %d:\n%s", code, out)
	}
	var payload struct {
		OK     bool      `json:"ok"`
		Report gc.Report `json:"report"`
	}
	if err := json.Unmarshal([]byte(out), &payload); err != nil {
		t.Fatalf("unmarshal db gc: %v\n%s", err, out)
	}
	if !payload.OK || len(payload.Report.DBReports) < 2 {
		t.Fatalf("expected search + brain DBReports, got %+v", payload.Report.DBReports)
	}
	seenKind := map[string]bool{}
	for _, db := range payload.Report.DBReports {
		seenKind[db.Kind] = true
		if db.Error != "" {
			t.Errorf("db report error for %s: %s", db.Path, db.Error)
		}
	}
	if !seenKind["search"] || !seenKind["brain"] {
		t.Errorf("expected search and brain kinds in DBReports, got %v", seenKind)
	}
	if getOut, c := runGCCmd(t, "record", "get", recID, "--home", home, "--dir", repo); c != 0 || !strings.Contains(getOut, "Durable record body.") {
		t.Errorf("brain record missing after WAL checkpoint: exit %d\n%s", c, getOut)
	}
}

func TestGCStatusAndUninstallPreservation(t *testing.T) {
	t.Setenv(harness.ChildEnv, "1")
	repo, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	workRepo, home := makeGCScratchRepo(t)

	if out, c := runGCCmd(t, "install", "--repo", repo, "--home", home); c != 0 {
		t.Fatalf("install exit %d:\n%s", c, out)
	}
	if out, c := runGCCmd(t, "gc", "on", "--home", home); c != 0 {
		t.Fatalf("gc on exit %d:\n%s", c, out)
	}
	if out, c := runGCCmd(t, "gc", "run", "--scope", "project", "--home", home, "--dir", workRepo); c != 0 {
		t.Fatalf("gc run exit %d:\n%s", c, out)
	}

	// Status text and JSON report enabled config + last run.
	out, c := runGCCmd(t, "gc", "status", "--home", home, "--dir", workRepo)
	if c != 0 || !strings.Contains(out, "gc: on") || !strings.Contains(out, "last run:") {
		t.Fatalf("gc status text exit %d:\n%s", c, out)
	}
	jOut, c := runGCCmd(t, "gc", "status", "--json", "--home", home, "--dir", workRepo)
	if c != 0 {
		t.Fatalf("gc status --json exit %d:\n%s", c, jOut)
	}
	var st gc.StatusReport
	if err := json.Unmarshal([]byte(jOut), &st); err != nil {
		t.Fatalf("unmarshal status: %v\n%s", err, jOut)
	}
	if !st.Enabled || !st.HasState {
		t.Errorf("expected enabled=true has_state=true, got %+v", st)
	}

	// Uninstall must preserve gc.json, gc/state.json, and gc/gc.log.
	if out, c := runGCCmd(t, "uninstall", "--home", home); c != 0 {
		t.Fatalf("uninstall exit %d:\n%s", c, out)
	}
	for _, p := range []string{gc.ConfigPath(home), gc.StatePath(home), gc.LogPath(home)} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("uninstall removed %s: %v", p, err)
		}
	}
	if hOut, c := runGCCmd(t, "help", "uninstall"); c != 0 || !strings.Contains(hOut, "gc.json") || !strings.Contains(hOut, "gc/") {
		t.Errorf("help uninstall missing gc.json/gc/: exit %d\n%s", c, hOut)
	}
}

func TestSessionStartGCSpawner(t *testing.T) {
	t.Parallel()
	repo, home := makeGCScratchRepo(t)
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)

	var spawns [][2]string
	noAutoGC := ""
	withGCTestOverride(t, home, func(ov *gcTestOverride) {
		ov.spawnDetached = func(h, r string) error {
			spawns = append(spawns, [2]string{h, r})
			return nil
		}
		ov.env = func(k string) string {
			if k == gc.EnvNoAutoGC {
				return noAutoGC
			}
			return os.Getenv(k)
		}
	})

	// First call spawns detached child and stamps LastAttempt.
	if got := sessionStartGC(context.Background(), home, repo, now); got != "" {
		t.Errorf("sessionStartGC = %q, want empty", got)
	}
	if len(spawns) != 1 || spawns[0][0] != home || spawns[0][1] != repo {
		t.Fatalf("spawns = %v, want [[%s %s]]", spawns, home, repo)
	}
	st, found, err := gc.LoadState(home)
	if err != nil || !found || !st.LastAttempt.Equal(now) {
		t.Fatalf("state after spawn: st=%+v found=%v err=%v", st, found, err)
	}

	// Immediate second call is throttled by hook_interval.
	_ = sessionStartGC(context.Background(), home, repo, now.Add(time.Minute))
	if len(spawns) != 1 {
		t.Fatalf("expected throttled second call, spawns=%d", len(spawns))
	}

	// After 24h with cancelled context or kill switch -> no spawn.
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	_ = sessionStartGC(cctx, home, repo, now.Add(25*time.Hour))
	if len(spawns) != 1 {
		t.Fatalf("cancelled ctx spawned: %d", len(spawns))
	}
	noAutoGC = "1"
	_ = sessionStartGC(context.Background(), home, repo, now.Add(25*time.Hour))
	if len(spawns) != 1 {
		t.Fatalf("kill switch spawned: %d", len(spawns))
	}

	// With kill switch cleared but gc.lock held -> no spawn.
	noAutoGC = ""
	unlock, held, err := gc.AcquireLock(home)
	if err != nil || held {
		t.Fatalf("AcquireLock: held=%v err=%v", held, err)
	}
	_ = sessionStartGC(context.Background(), home, repo, now.Add(25*time.Hour))
	unlock()
	if len(spawns) != 1 {
		t.Fatalf("lock held spawned: %d", len(spawns))
	}

	// Once unlocked and past interval -> spawns again.
	_ = sessionStartGC(context.Background(), home, repo, now.Add(25*time.Hour))
	if len(spawns) != 2 {
		t.Fatalf("expected second spawn after interval, spawns=%d", len(spawns))
	}
}

func TestGCMarkProtectionDryRunParityAndJSONContracts(t *testing.T) {
	t.Parallel()
	repo, home := makeGCScratchRepo(t)
	scratch := filepath.Join(repo, ".agents", "scratch")
	autoSub := filepath.Join(home, harness.StateDir, "auto", "sub")
	rulesDir := filepath.Join(repo, ".agents", "rules")
	okDir := filepath.Join(scratch, "ok-dir")
	okFile := filepath.Join(scratch, "ok.md")
	for _, d := range []string{autoSub, rulesDir, okDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(okFile, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Symlink parent pointing into protected config dir.
	linkDir := filepath.Join(t.TempDir(), "link-auto")
	if err := os.Symlink(filepath.Join(home, harness.StateDir, "auto"), linkDir); err != nil {
		t.Fatal(err)
	}

	// Finding 1: protected config subtree, symlink parent, ~/.config, and .agents/rules must all fail.
	for _, target := range []string{autoSub, filepath.Join(linkDir, "sub"), filepath.Dir(filepath.Join(home, harness.StateDir)), rulesDir} {
		if out, c := runGCCmd(t, "gc", "mark", target, "--home", home, "--dir", repo); c != 1 {
			t.Errorf("mark %s: exit %d, want 1\n%s", target, c, out)
		}
		if _, err := os.Stat(gc.DirMarkerPath(target)); !os.IsNotExist(err) {
			t.Errorf("mark wrote marker inside protected target %s", target)
		}
	}
	// Finding 3: multi-target mark preflight rejects dir + file with --mode BEFORE writing okDir marker.
	if out, c := runGCCmd(t, "gc", "mark", okDir, okFile, "--mode", "children", "--home", home, "--dir", repo); c != 2 {
		t.Errorf("mark dir+file with --mode: exit %d, want 2\n%s", c, out)
	}
	if _, err := os.Stat(gc.DirMarkerPath(okDir)); !os.IsNotExist(err) {
		t.Errorf("mark mutated okDir before preflight usage failure")
	}
	if _, c := runGCCmd(t, "gc", "mark", okDir, "--mode", "strip", "--strip-path", "../escape", "--home", home, "--dir", repo); c != 2 {
		t.Errorf("invalid --strip-path: exit %d, want 2", c)
	}
	// Finding 2: gc on --dry-run refuses symlinked ~/.config ancestor and emits JSON error on --json.
	badHome, realCfg := t.TempDir(), t.TempDir()
	if err := os.Symlink(realCfg, filepath.Join(badHome, ".config")); err != nil {
		t.Fatal(err)
	}
	if out, c := runGCCmd(t, "gc", "on", "--dry-run", "--json", "--home", badHome); c != 1 {
		t.Fatalf("gc on --dry-run with symlink .config: exit %d, want 1\n%s", c, out)
	} else if obj := mustJSONObject(t, "gc on dry-run err", out); obj["ok"] != false || obj["error"] == "" {
		t.Errorf("expected ok=false JSON error, got %v", obj)
	}
	// Finding 4: --from-hook --json emits valid JSON on error, and manual error JSON sets output to error line.
	if err := os.WriteFile(gc.ConfigPath(home), []byte("{corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, c := runGCCmd(t, "gc", "run", "--scope", "project", "--json", "--home", home, "--dir", repo); c != 1 {
		t.Fatalf("manual corrupt --json: exit %d, want 1\n%s", c, out)
	} else if obj := mustJSONObject(t, "manual corrupt", out); obj["ok"] != false || strings.Contains(obj["output"].(string), "gc: done") {
		t.Errorf("bad manual error JSON: %v", obj)
	}
	out, c := runGCCmd(t, "gc", "run", "--from-hook", "--scope", "project", "--json", "--home", badHome, "--dir", repo)
	if c != 0 {
		t.Fatalf("--from-hook --json on symlink state: exit %d, want 0\n%s", c, out)
	}
	obj := mustJSONObject(t, "--from-hook --json err", out)
	repObj, _ := obj["report"].(map[string]any)
	if obj["ok"] != true || (obj["skipped"] != true && (repObj == nil || repObj["skipped"] != true)) {
		t.Errorf("expected fail-open valid JSON, got %v", obj)
	}
}

func TestGCMarkRefusesRealHomeProtectedWhenScratchHomePassed(t *testing.T) {
	t.Parallel()
	fakeRealHome := t.TempDir()
	repo, scratchHome := makeGCScratchRepo(t)
	setEvalTestOverride(t, scratchHome, evalTestOverride{
		accountHomeDir: func() (string, error) { return fakeRealHome, nil },
		env:            map[string]string{"HOME": fakeRealHome},
	})
	realAutoSub := filepath.Join(fakeRealHome, harness.StateDir, "auto")
	realCfg := filepath.Dir(filepath.Join(fakeRealHome, harness.StateDir))
	if err := os.MkdirAll(realAutoSub, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{fakeRealHome, realCfg, filepath.Join(fakeRealHome, harness.StateDir), realAutoSub} {
		if out, c := runGCCmd(t, "gc", "mark", target, "--home", scratchHome, "--dir", repo); c != 1 {
			t.Errorf("mark real-home target %s with scratch --home: exit %d, want 1\n%s", target, c, out)
		}
		if _, err := os.Stat(gc.DirMarkerPath(target)); !os.IsNotExist(err) {
			t.Errorf("mark wrote marker inside real-home protected target %s", target)
		}
	}
}
