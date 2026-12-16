package gc

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"github.com/kesokaj/fyr/internal/harness"
	"github.com/kesokaj/fyr/internal/trail"
)

const (
	gcStateLimit = 1 << 20
	gcLogLimit   = 16 << 20
	gcLogKeep    = 30 * 24 * time.Hour
	gcLineLimit  = 500
	gcDailySpan  = 24 * time.Hour
)

// State is <StateDir>/gc/state.json.
type State struct {
	LastAttempt        time.Time `json:"last_attempt,omitzero"`
	LastRun            time.Time `json:"last_run,omitzero"`
	LastReclaimedBytes int64     `json:"last_reclaimed_bytes,omitempty"`
	LastDeletedCount   int       `json:"last_deleted_count,omitempty"`
	LastError          string    `json:"last_error,omitempty"`
}

// StatePath returns <home>/<StateDir>/gc/state.json.
func StatePath(home string) string { return filepath.Join(Dir(home), "state.json") }

// LockPath returns <home>/<StateDir>/gc/gc.lock.
func LockPath(home string) string { return filepath.Join(Dir(home), "gc.lock") }

// LogPath returns <home>/<StateDir>/gc/gc.log.
func LogPath(home string) string { return filepath.Join(Dir(home), "gc.log") }

func gcCheckDir(d string) error {
	info, err := os.Lstat(d)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return fmt.Errorf("%s is not a real directory", d)
	}
	return nil
}

func gcCheckDirIfExists(d string) error {
	info, err := os.Lstat(d)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return fmt.Errorf("%s is not a real directory", d)
	}
	return nil
}

func gcCheckStateDirsIfExist(home string) error {
	if err := gcCheckDirIfExists(home); err != nil {
		return err
	}
	cur := home
	for _, seg := range strings.Split(filepath.ToSlash(harness.StateDir), "/") {
		cur = filepath.Join(cur, seg)
		if err := gcCheckDirIfExists(cur); err != nil {
			return err
		}
	}
	return nil
}

func gcEnsureStateDir(home string) error {
	return gcEnsureSubdirsRoot(home, strings.Split(filepath.ToSlash(harness.StateDir), "/"))
}

func gcEnsureDir(home string) error {
	if strings.TrimSpace(home) == "" {
		return errors.New("gc home required")
	}
	segs := append(strings.Split(filepath.ToSlash(harness.StateDir), "/"), "gc")
	return gcEnsureSubdirsRoot(home, segs)
}

func gcRefuseSymlinkOrNonRegular(path string) error {
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%s is a symlink", path)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file", path)
	}
	return nil
}

func gcReadBounded(path string, limit int64) ([]byte, error) {
	f, err := trail.OpenRegular(path)
	if errors.Is(err, trail.ErrStampSymlink) {
		return nil, fmt.Errorf("%s is a link", path)
	}
	if errors.Is(err, trail.ErrStampNotRegular) {
		return nil, fmt.Errorf("%s is not a regular file", path)
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%s is over %d bytes", path, limit)
	}
	return data, nil
}

// LoadState reads gc/state.json through O_NOFOLLOW|O_NONBLOCK (<= 1 MiB),
// refusing a symlinked state dir or file. Missing returns found=false.
func LoadState(home string) (State, bool, error) {
	if strings.TrimSpace(home) == "" {
		return State{}, false, errors.New("gc home required")
	}
	if err := gcCheckStateDirsIfExist(home); err != nil {
		return State{}, false, err
	}
	if err := gcCheckDirIfExists(Dir(home)); err != nil {
		return State{}, false, err
	}
	data, err := gcReadBounded(StatePath(home), gcStateLimit)
	if errors.Is(err, fs.ErrNotExist) {
		return State{}, false, nil
	}
	if err != nil {
		return State{}, false, err
	}
	return gcParseState(data)
}

func gcParseState(data []byte) (State, bool, error) {
	var st *State
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&st); err != nil {
		return State{}, false, err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return State{}, false, errors.New("more after the JSON value")
	}
	if st == nil {
		return State{}, false, errors.New("null")
	}
	if st.LastReclaimedBytes < 0 || st.LastDeletedCount < 0 {
		return State{}, false, errors.New("negative state count")
	}
	return *st, true, nil
}

// SaveState writes gc/state.json atomically at 0600, refusing symlinks.
func SaveState(home string, st State) error {
	if err := gcEnsureDir(home); err != nil {
		return err
	}
	return gcWriteJSONAtomic(StatePath(home), st, gcStateLimit)
}

// StampAttempt loads state if present, sets LastAttempt to now.UTC(), and saves atomically.
func StampAttempt(home string, now time.Time) error {
	st, _, err := LoadState(home)
	if err != nil {
		return err
	}
	st.LastAttempt = now.UTC()
	return SaveState(home, st)
}

// AcquireLock takes a non-blocking exclusive flock on gc/gc.lock.
// If another process holds the lock, it returns (nil, true, nil).
func AcquireLock(home string) (unlock func(), held bool, err error) {
	if err := gcEnsureDir(home); err != nil {
		return nil, false, err
	}
	f, err := gcOpenOrCreateRegular(LockPath(home), os.O_RDWR)
	if err != nil {
		return nil, false, err
	}
	held, err = gcFlockNonBlock(f)
	if err != nil || held {
		_ = f.Close() // fail-open: lock not acquired; primary held/err result already returned
		return nil, held, err
	}
	return func() {
		_ = gcFlockUnlock(f) // fail-open: best-effort unlock; closing fd releases flock
		_ = f.Close()        // fail-open: best-effort close on lock release
	}, false, nil
}

// AppendLog sanitizes entry to printable ASCII and appends a UTC timestamped line to gc.log.
func AppendLog(home, entry string) error {
	return AppendLogAt(home, time.Now().UTC(), entry)
}

// AppendLogAt sanitizes entry to printable ASCII and appends a timestamped line at now.UTC(),
// enforcing the 0600 mode, O_NOFOLLOW, and 16 MiB cap.
func AppendLogAt(home string, now time.Time, entry string) error {
	if err := gcEnsureDir(home); err != nil {
		return err
	}
	path := LogPath(home)
	f, err := gcOpenOrCreateRegular(path, os.O_RDWR|os.O_APPEND)
	if err != nil {
		return err
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close() // fail-open: best-effort close before returning stat error
		return err
	}
	line := fmt.Sprintf("%s %s\n", now.UTC().Format(time.RFC3339), gcShortLine(entry))
	if info.Size() > gcLogLimit {
		_ = f.Close() // fail-open: best-effort close before returning size-cap error
		return fmt.Errorf("%s exceeds %d bytes", path, gcLogLimit)
	}
	if info.Size()+int64(len(line)) > gcLogLimit {
		_ = f.Close() // fail-open: best-effort close before atomic cap rewrite
		return gcRewriteCappedLog(path, line)
	}
	_, werr := io.WriteString(f, line)
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	return werr
}

func gcRewriteCappedLog(path, newLine string) error {
	data, err := gcReadBounded(path, gcLogLimit)
	if err != nil {
		return err
	}
	lines := strings.SplitAfter(string(data), "\n")
	keepFrom := 0
	needNL := 0
	if len(data) > 0 && data[len(data)-1] != '\n' {
		needNL = 1
	}
	curSize := len(data) + needNL + len(newLine)
	for keepFrom < len(lines) && curSize > gcLogLimit {
		curSize -= len(lines[keepFrom])
		keepFrom++
	}
	prefix := strings.Join(lines[keepFrom:], "")
	if prefix != "" && !strings.HasSuffix(prefix, "\n") {
		prefix += "\n"
	}
	return gcWriteAtomic(path, []byte(prefix+newLine))
}

// PruneLog drops lines older than 30 days from gc.log (bounded to 16 MiB).
func PruneLog(home string, now time.Time) error {
	if strings.TrimSpace(home) == "" {
		return errors.New("gc home required")
	}
	if err := gcCheckStateDirsIfExist(home); err != nil {
		return err
	}
	if err := gcCheckDirIfExists(Dir(home)); err != nil {
		return err
	}
	path := LogPath(home)
	data, err := gcReadBounded(path, gcLogLimit)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	kept := gcFilterRecentLines(string(data), now)
	if len(kept) == len(data) {
		return nil
	}
	return gcWriteAtomic(path, []byte(kept))
}

func gcFilterRecentLines(text string, now time.Time) string {
	lines := strings.SplitAfter(text, "\n")
	kept := lines[:0]
	for _, l := range lines {
		stamp, _, _ := strings.Cut(l, " ")
		if t, err := time.Parse(time.RFC3339, stamp); err == nil && now.Sub(t) > gcLogKeep {
			continue
		}
		kept = append(kept, l)
	}
	return strings.Join(kept, "")
}

// ReadLog reads gc.log through O_NOFOLLOW (<= 16 MiB). Missing log returns (nil, false, nil).
func ReadLog(home string, lines int, all bool) ([]string, bool, error) {
	if strings.TrimSpace(home) == "" {
		return nil, false, errors.New("gc home required")
	}
	if err := gcCheckStateDirsIfExist(home); err != nil {
		return nil, false, err
	}
	if err := gcCheckDirIfExists(Dir(home)); err != nil {
		return nil, false, err
	}
	data, err := gcReadBounded(LogPath(home), gcLogLimit)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	trimmed := strings.TrimRight(string(data), "\n")
	if trimmed == "" {
		return nil, true, nil
	}
	out := strings.Split(trimmed, "\n")
	if !all && lines > 0 && len(out) > lines {
		out = out[len(out)-lines:]
	}
	return out, true, nil
}

// ShouldRunFromHook is the fail-closed < 5 ms fast-path check for SessionStart.
// Missing gc.json defaults to enabled; corrupt config/state or active kill switch returns false.
func ShouldRunFromHook(home, repoRoot string, now time.Time) (Config, bool) {
	cfg, st, hasState, ok := gcResolveEnabledState(home, repoRoot)
	if !ok {
		return Config{}, false
	}
	interval, err := gcParseSpan(cfg.HookInterval)
	if err != nil {
		return Config{}, false
	}
	if hasState && !st.LastAttempt.IsZero() && now.Sub(st.LastAttempt) < interval {
		return cfg, false
	}
	return cfg, true
}

// ShouldRunDaily reports whether daily GC should run (enabled, no kill switch, and
// state.json last_run is zero or >= 24h old). Fails closed on corrupt config/state.
func ShouldRunDaily(home, repoRoot string, now time.Time) bool {
	_, st, hasState, ok := gcResolveEnabledState(home, repoRoot)
	if !ok {
		return false
	}
	if hasState && !st.LastRun.IsZero() && now.Sub(st.LastRun) < gcDailySpan {
		return false
	}
	return true
}

func gcResolveEnabledState(home, repoRoot string) (Config, State, bool, bool) {
	if strings.TrimSpace(home) == "" || KillSwitchActive(home, repoRoot) {
		return Config{}, State{}, false, false
	}
	cfg, found, err := LoadConfig(home)
	if err != nil {
		return Config{}, State{}, false, false
	}
	if !found {
		cfg = DefaultConfig()
	}
	if !cfg.Enabled {
		return Config{}, State{}, false, false
	}
	st, hasState, err := LoadState(home)
	if err != nil {
		return Config{}, State{}, false, false
	}
	return cfg, st, hasState, true
}

func gcSanitizeASCII(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch {
		case r >= 0x20 && r <= 0x7e:
			b.WriteRune(r)
		case r == '\n' || r == '\r' || r == '\t':
			b.WriteByte(' ')
		default:
			b.WriteByte('?')
		}
	}
	return b.String()
}

func gcShortLine(s string) string {
	clean := gcSanitizeASCII(s)
	if len(clean) > gcLineLimit {
		return clean[:gcLineLimit] + "..."
	}
	return clean
}

func gcHasControlChar(s string) bool {
	for _, r := range s {
		if unicode.IsControl(r) {
			return true
		}
	}
	return false
}

func gcWriteJSONAtomic(dest string, v any, limit int64) error {
	if err := gcRefuseSymlinkOrNonRegular(dest); err != nil {
		return err
	}
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	payload := append(data, '\n')
	if limit > 0 && int64(len(payload)) > limit {
		return fmt.Errorf("%s exceeds %d bytes", dest, limit)
	}
	return gcWriteAtomic(dest, payload)
}

func gcWriteAtomic(dest string, data []byte) error {
	dir := filepath.Dir(dest)
	if err := gcCheckDir(dir); err != nil {
		return err
	}
	if err := gcRefuseSymlinkOrNonRegular(dest); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".fyr-gc-*")
	if err != nil {
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		return gcAbandonTemp(tmp, err)
	}
	if err := tmp.Chmod(0o600); err != nil {
		return gcAbandonTemp(tmp, err)
	}
	if err := tmp.Sync(); err != nil {
		return gcAbandonTemp(tmp, err)
	}
	if err := tmp.Close(); err != nil {
		return gcAbandonTemp(tmp, err)
	}
	if err := os.Rename(tmp.Name(), dest); err != nil {
		return gcAbandonTemp(tmp, err)
	}
	return nil
}

func gcAbandonTemp(tmp *os.File, err error) error {
	_ = tmp.Close() // fail-open: best-effort close before unlinking abandoned temp file
	if rm := os.Remove(tmp.Name()); rm != nil {
		return fmt.Errorf("%w; temp file %s left behind: %v", err, tmp.Name(), rm)
	}
	return err
}

func gcWalkJSONObject(dec *json.Decoder, handle func(key string) error) (map[string]bool, error) {
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return nil, errors.New("not a JSON object")
	}
	seen := map[string]bool{}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		key, _ := tok.(string)
		if seen[key] {
			return nil, fmt.Errorf("key %q twice", key)
		}
		seen[key] = true
		if err := handle(key); err != nil {
			return nil, err
		}
	}
	if _, err := dec.Token(); err != nil {
		return nil, err
	}
	return seen, nil
}

func gcDecodeVal[T any](dec *json.Decoder, dst *T, key, kind string) error {
	var v *T
	if err := dec.Decode(&v); err != nil || v == nil {
		return fmt.Errorf("key %q must be a %s", key, kind)
	}
	*dst = *v
	return nil
}

func gcDecodeStringSlice(dec *json.Decoder, key string) ([]string, error) {
	var raw []*string
	if err := dec.Decode(&raw); err != nil || raw == nil {
		return nil, fmt.Errorf("key %q must be a string array", key)
	}
	out := make([]string, 0, len(raw))
	for _, elem := range raw {
		if elem == nil {
			return nil, fmt.Errorf("key %q must not contain null", key)
		}
		out = append(out, *elem)
	}
	return out, nil
}
