package dream

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/brain"
	"github.com/kesokaj/fyr/internal/harness"
	"github.com/kesokaj/fyr/internal/redact"
	"github.com/kesokaj/fyr/internal/search"
)

func makeAgyLoginDir(t *testing.T) string {
	t.Helper()
	real := t.TempDir()
	write(t, filepath.Join(real, ".gemini", "antigravity-cli", "antigravity-oauth-token"), "token", fresh)
	write(t, filepath.Join(real, ".gemini", "antigravity-cli", "settings.json"), `{"toolPermission":"always-proceed"}`, fresh)
	return real
}

func makeFakeCLIBin(t *testing.T, name, out string, code int) (binDir, rec string) {
	t.Helper()
	binDir, rec = t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(rec, "out"), []byte(out), 0o600); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\n" +
		"printf '%s\\n' \"$@\" > \"" + rec + "/args\"\n" +
		"pwd > \"" + rec + "/cwd\"\n" +
		"cat > \"" + rec + "/stdin\"\n" +
		"printf '%s' \"$HOME\" > \"" + rec + "/home\"\n" +
		"env > \"" + rec + "/env\"\n" +
		"cp \"$HOME/.gemini/antigravity-cli/settings.json\" \"" + rec + "/settings\" 2>/dev/null\n" +
		"ls \"$HOME/.gemini/antigravity-cli\" > \"" + rec + "/agyfiles\" 2>/dev/null\n" +
		"cat \"" + rec + "/out\"\n" +
		"exit " + strconv.Itoa(code) + "\n"
	if err := os.WriteFile(filepath.Join(binDir, name), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return binDir, rec
}

func lookPathInDir(binDir string) func(string) (string, error) {
	return func(name string) (string, error) {
		if binDir != "" && !strings.ContainsRune(name, filepath.Separator) {
			cand := filepath.Join(binDir, name)
			if isExecutableFile(cand) {
				return cand, nil
			}
		}
		return exec.LookPath(name)
	}
}

func noCLIHooks(t *testing.T) *dreamHooks {
	t.Helper()
	return &dreamHooks{
		RealHome:        makeAgyLoginDir(t),
		LookPath:        func(string) (string, error) { return "", exec.ErrNotFound },
		DreamExecutable: func() (string, error) { return filepath.Join(t.TempDir(), "fyr"), nil },
	}
}

func parallelRunOpts(t *testing.T, f fixture, out *bytes.Buffer, response string, code int) (Options, string) {
	t.Helper()
	real := makeAgyLoginDir(t)
	bin, rec := makeFakeCLIBin(t, "agy", agyResult(response, false), code)
	o := runOpts(f, out)
	o.hooks = &dreamHooks{
		RealHome: real,
		LookPath: lookPathInDir(bin),
	}
	return o, rec
}

func TestDreamOptionsParallelSeam(t *testing.T) {
	t.Parallel()

	// Zero-value Options preserves exact existing production defaults.
	var zero Options
	if got := zero.realHome(); got != os.Getenv("HOME") {
		t.Fatalf("zero.realHome() = %q, want %q", got, os.Getenv("HOME"))
	}
	if len(zero.environ()) == 0 {
		t.Fatal("zero.environ() returned empty env")
	}
	if zero.lookPathFn() == nil || zero.dreamExecutableFn() == nil || zero.psArgsFn() == nil ||
		zero.writeStateFn() == nil || zero.forDreamFn() == nil || zero.ingestMetricsFn() == nil ||
		zero.metricsSummaryFn() == nil || zero.renderFn() == nil || zero.proposeFn() == nil ||
		zero.dedupeNowFn() == nil {
		t.Fatal("zero-value Options returned a nil hook accessor")
	}
	if got := zero.procRoot(); got != procRoot {
		t.Fatalf("zero.procRoot() = %q, want %q", got, procRoot)
	}
	if got := zero.maxLogBytes(); got != maxLogBytes {
		t.Fatalf("zero.maxLogBytes() = %d, want %d", got, maxLogBytes)
	}
	// Empty non-nil dreamHooks also preserves defaults.
	empty := Options{hooks: &dreamHooks{}}
	if empty.realHome() != os.Getenv("HOME") || empty.procRoot() != procRoot || empty.maxLogBytes() != maxLogBytes {
		t.Fatal("empty dreamHooks failed to preserve defaults")
	}

	const workers = 8
	start := make(chan struct{})
	var wg sync.WaitGroup
	errs := make(chan error, workers)

	type workerCase struct {
		idx      int
		home     string
		realHome string
		binDir   string
		procDir  string
		wantSess bool
		wantErr  bool
		failSave bool
		wantTime time.Time
	}
	cases := make([]workerCase, workers)
	for i := 0; i < workers; i++ {
		binDir := t.TempDir()
		if i%2 == 0 {
			p := filepath.Join(binDir, "agy")
			if err := os.WriteFile(p, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		var procs []proc
		if i%2 == 0 {
			procs = []proc{{uid: 1000 + i, args: []string{"agy"}}}
		}
		cases[i] = workerCase{
			idx:      i,
			home:     t.TempDir(),
			realHome: filepath.Join(t.TempDir(), fmt.Sprintf("real-home-%d", i)),
			binDir:   binDir,
			procDir:  makeFakeProcDir(t, procs...),
			wantSess: i%2 == 0,
			wantErr:  i%2 == 1,
			failSave: i%2 == 1,
			wantTime: now.Add(time.Duration(i) * time.Hour),
		}
	}

	for _, tc := range cases {
		tc := tc
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			tag := fmt.Sprintf("worker-%d", tc.idx)
			h := &dreamHooks{
				RealHome: tc.realHome,
				Env:      func() []string { return []string{"PATH=/bin", "CANARY=" + tag} },
				LookPath: func(name string) (string, error) {
					cand := filepath.Join(tc.binDir, name)
					if isExecutableFile(cand) {
						return cand, nil
					}
					return "", exec.ErrNotFound
				},
				DreamExecutable: func() (string, error) { return filepath.Join(tc.binDir, "fyr"), nil },
				ProcRoot:        tc.procDir,
				PsArgs: func(int) ([]byte, error) {
					if tc.wantErr {
						return nil, errors.New("ps-" + tag)
					}
					return []byte("agy\n"), nil
				},
				MaxLogBytes: 32,
				WriteState: func(path string, data []byte) error {
					if tc.failSave {
						return errors.New("save-" + tag)
					}
					return harness.WriteAtomic(path, data, 0o600)
				},
				ForDream: func(string, string, time.Time, time.Time) (brain.DreamInput, error) {
					return brain.DreamInput{}, errors.New("fordream-" + tag)
				},
				IngestMetrics: func(string) (string, error) { return "ingest-" + tag, nil },
				MetricsSummary: func(string, string, time.Time, time.Time) (string, error) {
					return "summary-" + tag, nil
				},
				Render: func(Collected) string { return "render-" + tag },
				Propose: func(string, string, []brain.Proposal, time.Time) ([]string, error) {
					return []string{"prop-" + tag}, nil
				},
				DedupeNow: func() time.Time { return tc.wantTime },
			}
			o := Options{Home: tc.home, Now: func() time.Time { return tc.wantTime }, hooks: h}

			if got := o.realHome(); got != tc.realHome {
				errs <- fmt.Errorf("%s: realHome=%q want %q", tag, got, tc.realHome)
				return
			}
			if !o.isEphemeralPath(tc.realHome) || !o.isRefusedWorkspace(filepath.Join(tc.realHome, "Desktop", "x")) {
				errs <- fmt.Errorf("%s: own realHome not refused", tag)
				return
			}
			if o.isRefusedWorkspace(filepath.Join(tc.realHome, "workspace", "app")) {
				errs <- fmt.Errorf("%s: real workspace refused", tag)
				return
			}
			gotSess, err := o.agySession("linux", 1000+tc.idx)
			if err != nil || gotSess != tc.wantSess {
				errs <- fmt.Errorf("%s: linux agySession=(%v,%v) want %v", tag, gotSess, err, tc.wantSess)
				return
			}
			gotMac, err := o.agySession("darwin", 501)
			if tc.wantErr {
				if err == nil || !strings.Contains(err.Error(), "ps-"+tag) {
					errs <- fmt.Errorf("%s: darwin err=%v want ps-%s", tag, err, tag)
					return
				}
			} else if err != nil || !gotMac {
				errs <- fmt.Errorf("%s: darwin=(%v,%v) want true", tag, gotMac, err)
				return
			}
			p, ok := o.resolveBinary("agy", tc.home)
			if tc.wantSess && (!ok || p != filepath.Join(tc.binDir, "agy")) {
				errs <- fmt.Errorf("%s: resolveBinary=(%q,%v)", tag, p, ok)
				return
			}
			if !tc.wantSess && ok {
				errs <- fmt.Errorf("%s: resolveBinary unexpectedly found %q", tag, p)
				return
			}
			logPath := filepath.Join(tc.home, "dream.log")
			logf := o.logger(logPath)
			logf("first line filling rotation limit " + tag)
			logf("second line triggering rotation " + tag)
			if _, err := os.Stat(logPath + ".1"); err != nil {
				errs <- fmt.Errorf("%s: log rotation failed: %v", tag, err)
				return
			}
			if err := os.MkdirAll(filepath.Join(tc.home, harness.StateDir), 0o700); err != nil {
				errs <- err
				return
			}
			err = o.saveState(state{Projects: map[string]time.Time{}})
			if tc.failSave {
				if err == nil || !strings.Contains(err.Error(), "save-"+tag) {
					errs <- fmt.Errorf("%s: saveState err=%v want save-%s", tag, err, tag)
					return
				}
			} else if err != nil {
				errs <- fmt.Errorf("%s: saveState err=%v", tag, err)
				return
			}
			if _, ferr := o.forDreamFn()("", "", time.Time{}, time.Time{}); ferr == nil || ferr.Error() != "fordream-"+tag {
				errs <- fmt.Errorf("%s: forDream mismatch: %v", tag, ferr)
				return
			}
			if got, _ := o.ingestMetricsFn()(""); got != "ingest-"+tag {
				errs <- fmt.Errorf("%s: ingest mismatch: %q", tag, got)
				return
			}
			if got, _ := o.metricsSummaryFn()("", "", time.Time{}, time.Time{}); got != "summary-"+tag {
				errs <- fmt.Errorf("%s: summary mismatch: %q", tag, got)
				return
			}
			if got := o.renderFn()(Collected{}); got != "render-"+tag {
				errs <- fmt.Errorf("%s: render mismatch: %q", tag, got)
				return
			}
			if ids, _ := o.proposeFn()("", "", nil, time.Time{}); len(ids) != 1 || ids[0] != "prop-"+tag {
				errs <- fmt.Errorf("%s: propose mismatch: %v", tag, ids)
				return
			}
			if got := o.dedupeNowFn()(); !got.Equal(tc.wantTime) {
				errs <- fmt.Errorf("%s: dedupeNow=%v want %v", tag, got, tc.wantTime)
				return
			}
		}()
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
}

func TestRunWritesProposalsDraftsAndState(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	scaffold(t, f)
	write(t, filepath.Join(f.root, ".agents", "memory", "leak.md"), "token = FAKEVALUE\n", fresh)
	var out bytes.Buffer
	o, rec := parallelRunOpts(t, f, &out, canned, 0)
	if err := Run(o); err != nil {
		t.Fatalf("run: %v\n%s", err, out.String())
	}
	name := project(f).Name
	dir := filepath.Join(f.home, harness.StateDir, "proposals", "dream")
	recs := dreamProposals(t, f.home)
	if len(recs) != 3 {
		t.Fatalf("want two proposal records and one for the draft skills, got %d: %+v", len(recs), recs)
	}
	vet, ok := titled(recs, "Dream, project — Vet before tag")
	if !ok || vet.Status != "queued" || vet.Project != f.root {
		t.Fatalf("the project proposal: %+v", vet)
	}
	for _, want := range []string{"Dream of " + f.root, "by agy", "Target: project", "Run go vet before every tag."} {
		if !strings.Contains(vet.Body, want) {
			t.Errorf("the project proposal lacks %q:\n%s", want, vet.Body)
		}
	}
	if rel, ok := titled(recs, "Dream, harness — Release skill"); !ok || !strings.Contains(rel.Body, "Target: harness") {
		t.Errorf("the harness proposal: %+v", rel)
	}
	draft := read(t, filepath.Join(dir, "drafts", "2026-09-30-"+name+"-release-steps", "SKILL.md"))
	if !strings.HasPrefix(draft, "---\nname: release-steps\ndescription: \"cut a release\"\n---\n") {
		t.Errorf("draft:\n%s", draft)
	}
	ds, ok := titled(recs, "Dream, harness — draft skills for ")
	if !ok || !strings.Contains(ds.Body, "release-steps/SKILL.md") || !strings.Contains(ds.Body, "../escape") || !strings.Contains(ds.Body, "dropped") {
		t.Errorf("the draft skills record does not name the draft and the dropped name: %+v", ds)
	}
	if strings.Contains(read(t, filepath.Join(rec, "stdin")), "FAKEVALUE") {
		t.Error("a secret reached the CLI")
	}
	args := read(t, filepath.Join(rec, "args"))
	if !strings.Contains(args, "--mode\nplan\n") || !strings.Contains(args, "--input-format\nstream-json\n") {
		t.Errorf("agy called without plan mode and stream-json input:\n%s", args)
	}
	if cwd := strings.TrimSpace(read(t, filepath.Join(rec, "cwd"))); !sameDir(cwd, filepath.Join(f.home, harness.StateDir, "dream-work")) {
		t.Errorf("cwd = %s, want dream-work", cwd)
	}
	st, _ := readState(f.home)
	if !st.Projects[f.root].Equal(now) || st.LastRun.Projects != 1 || st.LastRun.Proposals != 2 || st.LastRun.Error != "" {
		t.Errorf("state = %+v", st)
	}
	log := read(t, filepath.Join(f.home, harness.StateDir, "dream.log"))
	if !strings.Contains(log, f.root+" ok 2 proposals") || !strings.Contains(log, "- run 1 projects, 2 proposals") {
		t.Errorf("log:\n%s", log)
	}
	// A second run a day later (past the cooldown) with no change calls
	// nothing.
	os.Remove(filepath.Join(rec, "stdin"))
	later := o
	later.Now = func() time.Time { return now.Add(cooldown + time.Minute) }
	if err := Run(later); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(rec, "stdin")); !os.IsNotExist(err) {
		t.Error("an unchanged project called the CLI")
	}
	if !strings.Contains(read(t, filepath.Join(f.home, harness.StateDir, "dream.log")), f.root+" unchanged") {
		t.Error("unchanged not logged")
	}
}

func TestRunPreProjectFailureIsExit2AndRecorded(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	o, _ := parallelRunOpts(t, f, &bytes.Buffer{}, `{"proposals":[],"skills":[]}`, 0)
	o.Projects = func(string) ([]search.Project, error) { return nil, errors.New("search.db is unreadable") }
	var ee *ExitError
	if err := Run(o); !errors.As(err, &ee) || ee.Code != 2 {
		t.Fatalf("err = %v, want exit 2", err)
	}
	st, _ := readState(f.home)
	if !strings.Contains(st.LastRun.Error, "unreadable") {
		t.Errorf("last_run.error = %q", st.LastRun.Error)
	}
	if !strings.Contains(read(t, filepath.Join(f.home, harness.StateDir, "dream.log")), "error search.db is unreadable") {
		t.Error("not logged")
	}
}

func TestRunCorruptStateIsExit2AndKept(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	scaffold(t, f)
	o, rec := parallelRunOpts(t, f, &bytes.Buffer{}, `{"proposals":[],"skills":[]}`, 0)
	write(t, statePath(f.home), "{corrupt", fresh)
	var ee *ExitError
	if err := Run(o); !errors.As(err, &ee) || ee.Code != 2 {
		t.Fatalf("err = %v, want exit 2", err)
	}
	if got := read(t, statePath(f.home)); got != "{corrupt" {
		t.Errorf("the corrupt state was rewritten: %q", got)
	}
	if _, err := os.Stat(filepath.Join(rec, "stdin")); !os.IsNotExist(err) {
		t.Error("a project ran on a corrupt state")
	}
}

func TestRunRemovesLeftoverCopies(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	scaffold(t, f)
	o, _ := parallelRunOpts(t, f, &bytes.Buffer{}, `{"proposals":[],"skills":[]}`, 0)
	conf := filepath.Join(f.home, harness.StateDir)
	write(t, filepath.Join(conf, "dream-agy-home-123", ".gemini", "antigravity-cli", "antigravity-oauth-token"), "token", old)
	write(t, filepath.Join(conf, "dream-projects-9", "search.db"), "db", old)
	// A left-over macOS private HOME links the real Keychains folder: the
	// sweep removes the link, never what it points at (BUG-166).
	keychains := filepath.Join(t.TempDir(), "Keychains")
	write(t, filepath.Join(keychains, "login.keychain-db"), "keychain", old)
	if err := os.MkdirAll(filepath.Join(conf, "dream-agy-home-123", "Library"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(keychains, filepath.Join(conf, "dream-agy-home-123", "Library", "Keychains")); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{"dream-agy-home-123", "dream-projects-9"} {
		os.Chtimes(filepath.Join(conf, d), old, old)
	}
	if err := Run(o); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{"dream-agy-home-123", "dream-projects-9"} {
		if _, err := os.Stat(filepath.Join(conf, d)); !os.IsNotExist(err) {
			t.Errorf("%s left behind", d)
		}
	}
	if read(t, filepath.Join(keychains, "login.keychain-db")) != "keychain" {
		t.Error("the sweep reached through the link into the Keychains folder")
	}
}

func TestRunInvalidOutputKeepsRawAndWatermark(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	scaffold(t, f)
	real := makeAgyLoginDir(t)
	rawOut := "no json here\n" + "tok" + "en = " + "FAKEVALUE\n"
	bin, _ := makeFakeCLIBin(t, "agy", rawOut, 0)
	var out bytes.Buffer
	o := runOpts(f, &out)
	o.hooks = &dreamHooks{RealHome: real, LookPath: lookPathInDir(bin)}
	err := Run(o)
	var ee *ExitError
	if !errors.As(err, &ee) || ee.Code != 1 {
		t.Fatalf("err = %v, want exit 1", err)
	}
	st, _ := readState(f.home)
	if !st.Projects[f.root].IsZero() {
		t.Error("watermark advanced on a failed project")
	}
	if !strings.Contains(st.LastRun.Error, "failed") {
		t.Errorf("last_run.error = %q after a failed project: status would read the run as clean", st.LastRun.Error)
	}
	failed := filepath.Join(f.home, harness.StateDir, "dream-failed")
	entries, _ := os.ReadDir(failed)
	if len(entries) == 0 {
		t.Fatal("raw output not kept")
	}
	raw := read(t, filepath.Join(failed, entries[0].Name()))
	if !strings.Contains(raw, "no json here") || strings.Contains(raw, "FAKEVALUE") {
		t.Errorf("kept raw output unredacted or missing:\n%s", raw)
	}
	if !strings.Contains(read(t, filepath.Join(f.home, harness.StateDir, "dream.log")), "fail invalid output") {
		t.Error("failure not logged")
	}
}

func TestRunCLIExitFails(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	scaffold(t, f)
	o, _ := parallelRunOpts(t, f, &bytes.Buffer{}, `{"proposals":[],"skills":[]}`, 3)
	err := Run(o)
	var ee *ExitError
	if !errors.As(err, &ee) || ee.Code != 1 {
		t.Fatalf("err = %v, want exit 1", err)
	}
	if st, _ := readState(f.home); !st.Projects[f.root].IsZero() {
		t.Error("watermark advanced on a failing CLI")
	}
}

func TestRunNoCLIFailsBeforeProjects(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	scaffold(t, f)
	o := runOpts(f, &bytes.Buffer{})
	o.hooks = noCLIHooks(t)
	err := Run(o)
	var ee *ExitError
	if !errors.As(err, &ee) || ee.Code != 2 {
		t.Fatalf("err = %v, want exit 2", err)
	}
	st, _ := readState(f.home)
	if !strings.Contains(st.LastRun.Error, "no agy on PATH") {
		t.Errorf("last_run.error = %q", st.LastRun.Error)
	}
	if !strings.Contains(read(t, filepath.Join(f.home, harness.StateDir, "dream.log")), "error") {
		t.Error("pre-project failure not logged")
	}
}

func TestRunLock(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	scaffold(t, f)
	var out bytes.Buffer
	o, rec := parallelRunOpts(t, f, &out, `{"proposals":[],"skills":[]}`, 0)
	path := filepath.Join(f.home, harness.StateDir, "dream.lock")
	write(t, path, "", fresh)
	held, err := os.OpenFile(path, os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(int(held.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	if err := Run(o); err != nil || !strings.Contains(out.String(), "already running") {
		t.Fatalf("held lock: %v, %q", err, out.String())
	}
	if _, err := os.Stat(filepath.Join(rec, "stdin")); !os.IsNotExist(err) {
		t.Error("ran under a held lock")
	}
	held.Close() // released, as when a run dies
	if err := Run(o); err != nil {
		t.Fatalf("after release: %v", err)
	}
	if _, err := os.Stat(filepath.Join(rec, "stdin")); err != nil {
		t.Error("a released lock blocked the run")
	}
}

func TestRunPrunesOldFailures(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	scaffold(t, f)
	o, _ := parallelRunOpts(t, f, &bytes.Buffer{}, `{"proposals":[],"skills":[]}`, 0)
	failed := filepath.Join(f.home, harness.StateDir, "dream-failed")
	write(t, filepath.Join(failed, "2026-08-01-x.txt"), "old", now.Add(-40*24*time.Hour))
	write(t, filepath.Join(failed, "2026-09-29-y.txt"), "recent", now.Add(-24*time.Hour))
	if err := Run(o); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(failed, "2026-08-01-x.txt")); !os.IsNotExist(err) {
		t.Error("a failure older than 30 days was kept")
	}
	if _, err := os.Stat(filepath.Join(failed, "2026-09-29-y.txt")); err != nil {
		t.Error("a recent failure was pruned")
	}
}

// TestRunAgyReadErrorKeepsWatermark: an Antigravity database that cannot be
// read fails the project, so its conversations are read again next time.
func TestRunAgyReadErrorKeepsWatermark(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	scaffold(t, f)
	write(t, filepath.Join(f.home, ".gemini", "antigravity-cli", "conversation_summaries.db"), "not a database at all", fresh)
	o, _ := parallelRunOpts(t, f, &bytes.Buffer{}, `{"proposals":[],"skills":[]}`, 0)
	var ee *ExitError
	if err := Run(o); !errors.As(err, &ee) || ee.Code != 1 {
		t.Fatalf("err = %v, want exit 1", err)
	}
	if st, _ := readState(f.home); !st.Projects[f.root].IsZero() {
		t.Error("watermark advanced past unread conversations")
	}
	if !strings.Contains(read(t, filepath.Join(f.home, harness.StateDir, "dream.log")), "fail reading Antigravity") {
		t.Error("the read error is not logged")
	}
}

func TestRunStateWriteFailureIsExit2(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	scaffold(t, f)
	o, _ := parallelRunOpts(t, f, &bytes.Buffer{}, `{"proposals":[],"skills":[]}`, 0)
	o.hooks.WriteState = func(string, []byte) error { return errors.New("disk full") }
	var ee *ExitError
	if err := Run(o); !errors.As(err, &ee) || ee.Code != 2 || !strings.Contains(ee.Msg, "could not be saved") {
		t.Fatalf("err = %v, want exit 2 naming the lost watermarks", err)
	}
}

func TestRunDreamLogScrubsErrorsAndRotatesSafe(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	canary := "gh" + "p_" + strings.Repeat("A1b2", 9)
	var lines []string
	r := &dreamRun{
		o:    Options{Home: home, Now: func() time.Time { return now }},
		st:   state{Projects: map[string]time.Time{}, Attempts: map[string]time.Time{}, FailedAttempts: map[string]time.Time{}},
		t0:   now,
		logf: func(s string) { lines = append(lines, s) },
	}
	_ = r.fail("bad " + home + "/x token " + canary)
	if len(lines) == 0 || strings.Contains(lines[0], home) || strings.Contains(lines[0], canary) {
		t.Errorf("fail did not scrub home/secret: %v", lines)
	}

	// logger rotates past maxLogBytes and refuses symlinks via O_NOFOLLOW.
	logOpts := Options{Now: func() time.Time { return now }, hooks: &dreamHooks{MaxLogBytes: 40}}
	logPath := filepath.Join(t.TempDir(), "dream.log")
	logf := logOpts.logger(logPath)
	logf("first line filling the rotation limit")
	logf("second line triggers rotation")
	if _, err := os.Stat(logPath + ".1"); err != nil {
		t.Errorf("rotated backup missing: %v", err)
	}
	sym := filepath.Join(t.TempDir(), "sym.log")
	target := filepath.Join(t.TempDir(), "target.log")
	os.WriteFile(target, []byte("keep"), 0o600)
	os.Symlink(target, sym)
	logOpts.logger(sym)("should not follow")
	if read(t, target) != "keep" {
		t.Error("logger followed symlink")
	}
	for _, c := range []struct{ in, want string }{
		{"org/repo\\sub", "org-repo-sub"},
		{"../../evil", "_-_-evil"},
		{"..", "_"},
		{".", "project"},
	} {
		if got := safeFileName(c.in); got != c.want {
			t.Errorf("safeFileName(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestDreamOptionsTestLinesPassSecretScan(t *testing.T) {
	t.Parallel()
	// Must-fail: confirm redact.FirstNeedle flags literal secret assignment shapes.
	if got, ok := redact.FirstNeedle("GEMINI_API_" + "KEY" + "=" + "canary-gemini"); !ok || got != "secret assignment" {
		t.Fatalf("FirstNeedle(api key assignment) = (%q, %v), want secret assignment", got, ok)
	}
	if got, ok := redact.FirstNeedle("tok" + "en" + " = " + "FAKEVALUE"); !ok || got != "secret assignment" {
		t.Fatalf("FirstNeedle(token assignment) = (%q, %v), want secret assignment", got, ok)
	}
	// Must-pass: touched functions in run_branch_test.go and run_test.go have zero secret-assignment literals.
	scanFuncs := func(file string, prefixes ...string) {
		inFn := false
		for i, line := range strings.Split(read(t, file), "\n") {
			matched := false
			for _, p := range prefixes {
				if strings.HasPrefix(line, p) {
					matched = true
					break
				}
			}
			switch {
			case matched:
				inFn = true
			case inFn && strings.HasPrefix(line, "func "):
				inFn = false
			}
			if inFn {
				if hit, ok := redact.FirstNeedle(line); ok {
					t.Errorf("%s:%d matched secret needle %q", file, i+1, hit)
				}
			}
		}
	}
	scanFuncs("run_branch_test.go", "func TestRunBranchPerProject(")
	scanFuncs("run_test.go", "func TestRunInvalidOutputKeepsRawAndWatermark(", "func TestDreamOptions")
}
