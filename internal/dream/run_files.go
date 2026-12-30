package dream

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/kesokaj/fyr/internal/brain"
	"github.com/kesokaj/fyr/internal/harness"
)

// dreamHooks holds unexported per-Options test-injection seams whose zero
// value preserves exact existing production defaults.
type dreamHooks struct {
	RealHome        string
	Env             func() []string
	LookPath        func(string) (string, error)
	DreamExecutable func() (string, error)
	ProcRoot        string
	PsArgs          func(int) ([]byte, error)
	MaxLogBytes     int64
	WriteState      func(string, []byte) error
	ForDream        func(string, string, time.Time, time.Time) (brain.DreamInput, error)
	IngestMetrics   func(string) (string, error)
	MetricsSummary  func(string, string, time.Time, time.Time) (string, error)
	Render          func(Collected) string
	Propose         func(string, string, []brain.Proposal, time.Time) ([]string, error)
	DedupeNow       func() time.Time
}

var (
	activeHomeHooks      sync.Map
	activeHomeHooksCount atomic.Int32
)

func registerHomeHooks(home string, h *dreamHooks) func() {
	keys := hookHomeKeys(home)
	if len(keys) == 0 {
		return func() {}
	}
	type prevEntry struct {
		key  string
		val  any
		seen bool
	}
	prevs := make([]prevEntry, len(keys))
	for i, k := range keys {
		prev, loaded := activeHomeHooks.Swap(k, h)
		prevs[i] = prevEntry{key: k, val: prev, seen: loaded}
	}
	activeHomeHooksCount.Add(1)
	var once sync.Once
	return func() {
		once.Do(func() {
			for _, p := range prevs {
				if p.seen {
					activeHomeHooks.CompareAndSwap(p.key, h, p.val)
				} else {
					activeHomeHooks.CompareAndDelete(p.key, h)
				}
			}
			activeHomeHooksCount.Add(-1)
		})
	}
}

func hookHomeKeys(home string) []string {
	clean := filepath.Clean(strings.TrimSpace(home))
	if clean == "" || clean == "." {
		return nil
	}
	keys := []string{clean}
	if resolved, err := filepath.EvalSymlinks(clean); err == nil {
		if rc := filepath.Clean(resolved); rc != "" && rc != clean {
			keys = append(keys, rc)
		}
	}
	return keys
}

func hooksForHome(home string) *dreamHooks {
	if activeHomeHooksCount.Load() == 0 || strings.TrimSpace(home) == "" {
		return nil
	}
	if v, ok := activeHomeHooks.Load(filepath.Clean(home)); ok {
		return v.(*dreamHooks)
	}
	return nil
}

func hooksForPath(path string) *dreamHooks {
	if activeHomeHooksCount.Load() == 0 || strings.TrimSpace(path) == "" {
		return nil
	}
	cur := filepath.Clean(path)
	for i := 0; i < 6; i++ {
		if v, ok := activeHomeHooks.Load(cur); ok {
			return v.(*dreamHooks)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	return nil
}

func (h *dreamHooks) hasCustomRealHome() bool {
	return h != nil && (h.RealHome != "" || h.Env != nil)
}

func (h *dreamHooks) realHome() string {
	if h != nil && h.RealHome != "" {
		return h.RealHome
	}
	if h != nil && h.Env != nil {
		var out string
		for _, kv := range h.Env() {
			if val, ok := strings.CutPrefix(kv, "HOME="); ok {
				out = val
			}
		}
		return out
	}
	return os.Getenv("HOME")
}

func (h *dreamHooks) environ() []string {
	if h != nil && h.Env != nil {
		return h.Env()
	}
	return os.Environ()
}

func (h *dreamHooks) lookPathFn() func(string) (string, error) {
	if h != nil && h.LookPath != nil {
		return h.LookPath
	}
	return exec.LookPath
}

func (h *dreamHooks) dreamExecutableFn() func() (string, error) {
	if h != nil && h.DreamExecutable != nil {
		return h.DreamExecutable
	}
	return dreamExecutable
}

func (h *dreamHooks) procRoot() string {
	if h != nil && h.ProcRoot != "" {
		return h.ProcRoot
	}
	return procRoot
}

func (h *dreamHooks) psArgsFn() func(int) ([]byte, error) {
	if h != nil && h.PsArgs != nil {
		return h.PsArgs
	}
	return psArgs
}

func (h *dreamHooks) maxLogBytes() int64 {
	if h != nil && h.MaxLogBytes > 0 {
		return h.MaxLogBytes
	}
	return maxLogBytes
}

func (h *dreamHooks) writeStateFn() func(string, []byte) error {
	if h != nil && h.WriteState != nil {
		return h.WriteState
	}
	return writeState
}

func (h *dreamHooks) forDreamFn() func(string, string, time.Time, time.Time) (brain.DreamInput, error) {
	if h != nil && h.ForDream != nil {
		return h.ForDream
	}
	return forDream
}

func (h *dreamHooks) ingestMetricsFn() func(string) (string, error) {
	if h != nil && h.IngestMetrics != nil {
		return h.IngestMetrics
	}
	return ingestMetrics
}

func (h *dreamHooks) metricsSummaryFn() func(string, string, time.Time, time.Time) (string, error) {
	if h != nil && h.MetricsSummary != nil {
		return h.MetricsSummary
	}
	return metricsSummary
}

func (h *dreamHooks) renderFn() func(Collected) string {
	if h != nil && h.Render != nil {
		return h.Render
	}
	return render
}

func (h *dreamHooks) proposeFn() func(string, string, []brain.Proposal, time.Time) ([]string, error) {
	if h != nil && h.Propose != nil {
		return h.Propose
	}
	return propose
}

func (h *dreamHooks) dedupeNowFn() func() time.Time {
	if h != nil && h.DedupeNow != nil {
		return h.DedupeNow
	}
	return dedupeNow
}

func (o Options) realHome() string                          { return o.hooks.realHome() }
func (o Options) environ() []string                         { return o.hooks.environ() }
func (o Options) lookPathFn() func(string) (string, error)  { return o.hooks.lookPathFn() }
func (o Options) dreamExecutableFn() func() (string, error) { return o.hooks.dreamExecutableFn() }
func (o Options) procRoot() string                          { return o.hooks.procRoot() }
func (o Options) psArgsFn() func(int) ([]byte, error)       { return o.hooks.psArgsFn() }
func (o Options) maxLogBytes() int64                        { return o.hooks.maxLogBytes() }
func (o Options) writeStateFn() func(string, []byte) error  { return o.hooks.writeStateFn() }
func (o Options) forDreamFn() func(string, string, time.Time, time.Time) (brain.DreamInput, error) {
	return o.hooks.forDreamFn()
}
func (o Options) ingestMetricsFn() func(string) (string, error) { return o.hooks.ingestMetricsFn() }
func (o Options) metricsSummaryFn() func(string, string, time.Time, time.Time) (string, error) {
	return o.hooks.metricsSummaryFn()
}
func (o Options) renderFn() func(Collected) string { return o.hooks.renderFn() }
func (o Options) proposeFn() func(string, string, []brain.Proposal, time.Time) ([]string, error) {
	return o.hooks.proposeFn()
}
func (o Options) dedupeNowFn() func() time.Time { return o.hooks.dedupeNowFn() }

var maxLogBytes int64 = 1 << 20

// safeFileName strips path separators, parent-traversal segments, and control
// characters so a project's display name can safely sit inside a filename.
func safeFileName(s string) string {
	s = oneLine(s)
	s = strings.NewReplacer("/", "-", "\\", "-").Replace(s)
	for strings.Contains(s, "..") {
		s = strings.ReplaceAll(s, "..", "_")
	}
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, s)
	s = strings.TrimSpace(s)
	if s == "" || s == "." {
		return "project"
	}
	return s
}

// keepFailure keeps the CLI's output of a failed project, scrubbed, for the
// operator: never in the CLI's working directory (D27).
func (o Options) keepFailure(conf string, c Collected, t0 time.Time, stdout, stderr string) {
	dir := filepath.Join(conf, "dream-failed")
	if os.MkdirAll(dir, 0o700) != nil {
		return
	}
	path, err := unique(dir, t0.Format("2006-01-02")+"-"+safeFileName(c.Name), ".txt")
	if err != nil {
		return
	}
	body := "stdout:\n" + o.clean(stdout) + "\nstderr:\n" + o.clean(stderr) + "\n"
	harness.WriteAtomic(path, []byte(body), 0o600)
}

// prune removes kept failures older than keepFailed.
func prune(dir string, t0 time.Time) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if info, err := e.Info(); err == nil && info.Mode().IsRegular() && t0.Sub(info.ModTime()) > keepFailed {
			os.Remove(filepath.Join(dir, e.Name()))
		}
	}
}

func openAppendLogWithLimit(path string, limit int64) (*os.File, error) {
	info, err := os.Lstat(path)
	if err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return nil, os.ErrInvalid
		}
		if limit > 0 && info.Size() >= limit {
			if err := os.Rename(path, path+".1"); err != nil {
				return nil, err
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, err
	}
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		f.Close()
		return nil, os.ErrInvalid
	}
	return f, nil
}

// logger appends one timestamped line per call, rotating dream.log safely.
func logger(path string, now func() time.Time) func(string) {
	return loggerWithLimit(path, now, hooksForPath(path).maxLogBytes())
}

func (o Options) logger(path string) func(string) {
	nowFn := o.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	return loggerWithLimit(path, nowFn, o.maxLogBytes())
}

func loggerWithLimit(path string, now func() time.Time, limit int64) func(string) {
	return func(line string) {
		f, err := openAppendLogWithLimit(path, limit)
		if err != nil {
			return
		}
		defer f.Close()
		_, _ = fmt.Fprintf(f, "%s %s\n", now().UTC().Format(time.RFC3339), line)
	}
}

// writeState writes the state file; a test replaces it with a failing one.
var writeState = func(path string, data []byte) error { return harness.WriteAtomic(path, data, 0o600) }

func saveState(home string, st state) error {
	return saveStateWithHooks(hooksForHome(home), home, st)
}

func (o Options) saveState(st state) error {
	return saveStateWithHooks(o.hooks, o.Home, st)
}

func saveStateWithHooks(h *dreamHooks, home string, st state) error {
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	return h.writeStateFn()(statePath(home), append(data, '\n'))
}

// lock takes an exclusive flock on path without waiting: held is true when
// another run has it. The kernel releases it when that run ends, however it
// ends, so no stale lock can stop the timer's job (code review 2026-09-30).
func lock(path string) (unlock func(), held bool, err error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, false, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, true, nil
		}
		return nil, false, err
	}
	f.Truncate(0)
	fmt.Fprint(f, os.Getpid())
	return func() {
		syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		f.Close()
	}, false, nil
}
