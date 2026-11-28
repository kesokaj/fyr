package conversations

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
	"syscall"
	"time"
	"unicode"
)

const (
	retStateLimit = 1 << 20
	retLogLimit   = 16 << 20
	retLogKeep    = 30 * 24 * time.Hour
	retLineLimit  = 500
)

// State is retention/state.json.
type State struct {
	LastAttempt time.Time    `json:"last_attempt,omitempty"`
	LastPrune   time.Time    `json:"last_prune,omitempty"`
	LastSummary PruneSummary `json:"last_summary,omitempty"`
	LastError   string       `json:"last_error,omitempty"`
}

// StatePath returns <home>/.config/fyr/retention/state.json.
func StatePath(home string) string { return filepath.Join(Dir(home), "state.json") }

// LockPath returns <home>/.config/fyr/retention/retention.lock.
func LockPath(home string) string { return filepath.Join(Dir(home), "retention.lock") }

// LogPath returns <home>/.config/fyr/retention/retention.log.
func LogPath(home string) string { return filepath.Join(Dir(home), "retention.log") }

func retCheckDir(d string) error {
	info, err := os.Lstat(d)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("%s is not a directory", d)
	}
	return nil
}

func retEnsureDir(home string) error {
	parent := filepath.Dir(Dir(home))
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return err
	}
	if err := retCheckDir(parent); err != nil {
		return err
	}
	d := Dir(home)
	if err := os.Mkdir(d, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	return retCheckDir(d)
}

// LoadState reads retention/state.json through O_NOFOLLOW|O_NONBLOCK (<= 1 MiB),
// refusing a symlinked retention directory or file. Missing returns found=false.
func LoadState(home string) (State, bool, error) {
	d := Dir(home)
	if _, err := os.Lstat(d); errors.Is(err, fs.ErrNotExist) {
		return State{}, false, nil
	}
	if err := retCheckDir(d); err != nil {
		return State{}, false, err
	}
	data, err := retReadBounded(StatePath(home), retStateLimit)
	if errors.Is(err, fs.ErrNotExist) {
		return State{}, false, nil
	}
	if err != nil {
		return State{}, false, err
	}
	return retParseState(data)
}

func retParseState(data []byte) (State, bool, error) {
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
	return *st, true, nil
}

// SaveState writes retention/state.json atomically at 0600, refusing a
// symlinked retention directory.
func SaveState(home string, st State) error {
	if err := retEnsureDir(home); err != nil {
		return err
	}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	return retWriteAtomic(StatePath(home), append(data, '\n'))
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

// AcquireLock takes a non-blocking exclusive flock on retention.lock.
// If another process holds the lock, it returns (nil, true, nil).
func AcquireLock(home string) (unlock func(), held bool, err error) {
	if err := retEnsureDir(home); err != nil {
		return nil, false, err
	}
	f, err := retOpenOrCreateRegular(LockPath(home), os.O_RDWR)
	if err != nil {
		return nil, false, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, true, nil
		}
		return nil, false, err
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
	}, false, nil
}

func retOpenOrCreateRegular(path string, flags int) (*os.File, error) {
	f, err := os.OpenFile(path, flags|os.O_CREATE|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0o600)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		_ = f.Close()
		return nil, fmt.Errorf("%s is not a regular file", path)
	}
	return f, nil
}

func retOneLine(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
}

func retShort(s string) string {
	s = retOneLine(s)
	if r := []rune(s); len(r) > retLineLimit {
		return string(r[:retLineLimit]) + "..."
	}
	return s
}

// AppendLog sanitizes line to a single printable line and appends a UTC
// RFC3339 entry to retention.log through O_NOFOLLOW|O_NONBLOCK.
func AppendLog(home string, now time.Time, line string) error {
	if err := retEnsureDir(home); err != nil {
		return err
	}
	f, err := retOpenOrCreateRegular(LogPath(home), os.O_WRONLY|os.O_APPEND)
	if err != nil {
		return err
	}
	_, werr := fmt.Fprintf(f, "%s %s\n", now.UTC().Format(time.RFC3339), retShort(line))
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	return werr
}

// PruneLog drops lines older than 30 days from retention.log (bounded 16 MiB).
func PruneLog(home string, now time.Time) error {
	d := Dir(home)
	if _, err := os.Lstat(d); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err := retCheckDir(d); err != nil {
		return err
	}
	path := LogPath(home)
	data, err := retReadBounded(path, retLogLimit)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	kept := retFilterRecentLines(string(data), now)
	if len(kept) == len(data) {
		return nil
	}
	return retWriteAtomic(path, []byte(kept))
}

func retFilterRecentLines(text string, now time.Time) string {
	lines := strings.SplitAfter(text, "\n")
	kept := lines[:0]
	for _, l := range lines {
		stamp, _, _ := strings.Cut(l, " ")
		if t, err := time.Parse(time.RFC3339, stamp); err == nil && now.Sub(t) > retLogKeep {
			continue
		}
		kept = append(kept, l)
	}
	return strings.Join(kept, "")
}

// ReadLogLines reads retention.log through O_NOFOLLOW (<= 16 MiB).
// Missing log returns (nil, false, nil).
func ReadLogLines(home string, maxLines int, all bool) ([]string, bool, error) {
	d := Dir(home)
	if _, err := os.Lstat(d); errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err := retCheckDir(d); err != nil {
		return nil, false, err
	}
	data, err := retReadBounded(LogPath(home), retLogLimit)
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
	lines := strings.Split(trimmed, "\n")
	if !all && maxLines > 0 && len(lines) > maxLines {
		lines = lines[len(lines)-maxLines:]
	}
	return lines, true, nil
}

func retWriteAtomic(dest string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(dest), ".fyr-*")
	if err != nil {
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		return retAbandonTemp(tmp, err)
	}
	if err := tmp.Chmod(0o600); err != nil {
		return retAbandonTemp(tmp, err)
	}
	if err := tmp.Sync(); err != nil {
		return retAbandonTemp(tmp, err)
	}
	if err := tmp.Close(); err != nil {
		return retAbandonTemp(tmp, err)
	}
	if err := os.Rename(tmp.Name(), dest); err != nil {
		return retAbandonTemp(tmp, err)
	}
	return nil
}

func retAbandonTemp(tmp *os.File, err error) error {
	_ = tmp.Close()
	if rm := os.Remove(tmp.Name()); rm != nil {
		return fmt.Errorf("%w; temp file %s left behind: %v", err, tmp.Name(), rm)
	}
	return err
}
