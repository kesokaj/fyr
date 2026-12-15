package gc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/kesokaj/fyr/internal/trail"
)

// GC sweep scopes.
const (
	ScopeProject = "project"
	ScopeEval    = "eval"
	ScopeDB      = "db"
	ScopeTmp     = "tmp"
)

// Sentinel errors returned by Run and Adopt.
var (
	ErrUsage    = errors.New("invalid gc usage")
	ErrLockHeld = errors.New("gc lock held")
)

// SweepItem records one deleted, stripped, or dry-run-eligible target.
type SweepItem struct {
	Scope    string `json:"scope"`
	Path     string `json:"path"`
	Action   string `json:"action"`
	Producer string `json:"producer,omitempty"`
	Bytes    int64  `json:"bytes"`
}

// UnlabeledEntry records an unlabeled file or directory never deleted by auto-GC.
type UnlabeledEntry struct {
	Scope string `json:"scope"`
	Path  string `json:"path"`
	IsDir bool   `json:"is_dir"`
	Bytes int64  `json:"bytes"`
	Files int    `json:"files,omitempty"`
}

// Options configures a single gc.Run sweep pass.
type Options struct {
	Home               string
	RepoRoot           string
	Scopes             []string
	EvalHomes          []string
	DryRun             bool
	Force              bool
	FromHook           bool
	Vacuum             bool
	KeepEvalRuns       *int
	MaxAge             *time.Duration
	CallerOwnsAutoLock bool
	TmpDir             string
	ActiveConvID       string
	Now                func() time.Time
	CompactDB          func(ctx context.Context, path string, fullVacuum bool, now time.Time) (DBCompactReport, error)
	CheckpointWAL      func(ctx context.Context, path string) (DBCompactReport, error)
}

// Report summarizes deletions, skips, unlabeled bloat, and DB compaction from Run.
type Report struct {
	DryRun            bool              `json:"dry_run"`
	Skipped           bool              `json:"skipped,omitempty"`
	SkipReason        string            `json:"skip_reason,omitempty"`
	ProjectSkipped    bool              `json:"project_skipped,omitempty"`
	ProjectSkipReason string            `json:"project_skip_reason,omitempty"`
	DeletedFiles      int               `json:"deleted_files"`
	DeletedDirs       int               `json:"deleted_dirs"`
	StrippedEntries   int               `json:"stripped_entries"`
	KeptEntries       int               `json:"kept_entries"`
	PrunedManifest    int               `json:"pruned_manifest"`
	ReclaimedBytes    int64             `json:"reclaimed_bytes"`
	UnlabeledBytes    int64             `json:"unlabeled_bytes"`
	Items             []SweepItem       `json:"items,omitempty"`
	Unlabeled         []UnlabeledEntry  `json:"unlabeled,omitempty"`
	DBReports         []DBCompactReport `json:"db_reports,omitempty"`
	Errors            []string          `json:"errors,omitempty"`
}

// DeletedCount returns the total number of deleted files, directories, and strip entries.
func (r Report) DeletedCount() int {
	return r.DeletedFiles + r.DeletedDirs + r.StrippedEntries
}

type gcRunState struct {
	opts         Options
	cfg          Config
	grace        time.Duration
	keepEvalRuns int
	now          time.Time
	activeConvID string
	rep          Report
	footprint    *gcFootprintAcc
}

// Run executes one fail-closed GC sweep across the requested scopes.
func Run(ctx context.Context, opts Options) (Report, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return Report{}, err
	}
	scopes, err := gcValidateRunOptions(opts)
	if err != nil {
		return Report{}, err
	}
	now := gcResolveNow(opts.Now)
	cfg, grace, keepEval, skipReason, err := gcPrepareRun(opts)
	if err != nil {
		return Report{}, err
	}
	if skipReason != "" {
		return Report{DryRun: opts.DryRun, Skipped: true, SkipReason: skipReason}, nil
	}
	unlock, st, skipLock, err := gcAcquireRunLock(opts, cfg, now)
	if err != nil || skipLock != "" {
		return Report{DryRun: opts.DryRun, Skipped: skipLock != "", SkipReason: skipLock}, err
	}
	if unlock != nil {
		defer unlock()
	}
	s := &gcRunState{
		opts:         opts,
		cfg:          cfg,
		grace:        grace,
		keepEvalRuns: keepEval,
		now:          now,
		activeConvID: gcActiveConvID(opts.ActiveConvID),
		rep:          Report{DryRun: opts.DryRun},
	}
	gcExecuteScopes(ctx, s, scopes)
	if err := gcFinishRun(s, st); err != nil {
		return s.rep, err
	}
	return s.rep, nil
}

func gcResolveNow(fn func() time.Time) time.Time {
	if fn != nil {
		return fn().UTC()
	}
	return time.Now().UTC()
}

func gcValidateRunOptions(opts Options) ([]string, error) {
	if strings.TrimSpace(opts.Home) == "" {
		return nil, fmt.Errorf("%w: gc home required", ErrUsage)
	}
	if opts.FromHook && opts.Force {
		return nil, fmt.Errorf("%w: --force cannot be combined with --from-hook", ErrUsage)
	}
	if opts.MaxAge != nil && *opts.MaxAge < 0 {
		return nil, fmt.Errorf("%w: --max-age must be >= 0", ErrUsage)
	}
	if opts.KeepEvalRuns != nil {
		if err := ValidKeepEvalRuns(*opts.KeepEvalRuns); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrUsage, err)
		}
	}
	scopes, err := gcParseScopes(opts.Scopes, true, !opts.FromHook)
	if err != nil {
		return nil, err
	}
	if opts.FromHook && slices.Contains(scopes, ScopeTmp) {
		return nil, fmt.Errorf("%w: --scope tmp cannot be combined with --from-hook", ErrUsage)
	}
	return scopes, nil
}

func gcParseScopes(raw []string, allowDB, defaultTmp bool) ([]string, error) {
	if len(raw) == 0 {
		out := []string{ScopeProject, ScopeEval}
		if allowDB {
			out = append(out, ScopeDB)
		}
		if defaultTmp {
			out = append(out, ScopeTmp)
		}
		return out, nil
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(raw))
	for _, s := range raw {
		s = strings.TrimSpace(s)
		if !gcValidScope(s, allowDB) {
			return nil, fmt.Errorf("%w: unknown or unsupported scope %q", ErrUsage, s)
		}
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out, nil
}

func gcValidScope(s string, allowDB bool) bool {
	switch s {
	case ScopeProject, ScopeEval, ScopeTmp:
		return true
	case ScopeDB:
		return allowDB
	default:
		return false
	}
}

func gcPrepareRun(opts Options) (Config, time.Duration, int, string, error) {
	if opts.FromHook {
		if reason := KillSwitchReason(opts.Home, opts.RepoRoot); reason != "" {
			return Config{}, 0, 0, reason, nil
		}
	}
	cfg, found, err := LoadConfig(opts.Home)
	if err != nil {
		if opts.FromHook {
			return Config{}, 0, 0, "corrupt config", nil
		}
		return Config{}, 0, 0, "", err
	}
	if !found {
		cfg = DefaultConfig()
	}
	if opts.FromHook && !cfg.Enabled {
		return Config{}, 0, 0, "disabled", nil
	}
	grace, err := gcParseSpan(cfg.GraceWindow)
	if err != nil {
		if opts.FromHook {
			return Config{}, 0, 0, "invalid grace_window", nil
		}
		return Config{}, 0, 0, "", err
	}
	keepEval := cfg.KeepEvalRuns
	if opts.KeepEvalRuns != nil {
		keepEval = *opts.KeepEvalRuns
	}
	return cfg, grace, keepEval, "", nil
}

func gcAcquireRunLock(opts Options, cfg Config, now time.Time) (func(), State, string, error) {
	if opts.DryRun {
		return nil, State{}, "", nil
	}
	if !opts.CallerOwnsAutoLock && AutoLockHeld(opts.Home) {
		_ = AppendLogAt(opts.Home, now, "gc: skipped (auto.lock held)")
		return nil, State{}, "auto.lock held", nil
	}
	unlock, held, err := AcquireLock(opts.Home)
	if err != nil {
		return nil, State{}, "", err
	}
	if held {
		_ = AppendLogAt(opts.Home, now, "gc: skipped (gc.lock held)")
		return nil, State{}, "gc.lock held", nil
	}
	st, hasState, err := LoadState(opts.Home)
	if err != nil {
		unlock()
		if opts.FromHook {
			return nil, State{}, "corrupt state", nil
		}
		return nil, State{}, "", err
	}
	if opts.FromHook && gcHookThrottled(cfg, st, hasState, now) {
		unlock()
		return nil, State{}, "throttled", nil
	}
	return unlock, st, "", nil
}

func gcHookThrottled(cfg Config, st State, hasState bool, now time.Time) bool {
	if !hasState || st.LastRun.IsZero() {
		return false
	}
	interval, err := gcParseSpan(cfg.HookInterval)
	return err != nil || now.Sub(st.LastRun) < interval
}

func gcExecuteScopes(ctx context.Context, s *gcRunState, scopes []string) {
	for _, sc := range scopes {
		if ctx.Err() != nil {
			s.addError(ctx.Err().Error())
			return
		}
		switch sc {
		case ScopeProject:
			gcSweepProject(ctx, s)
		case ScopeEval:
			gcSweepEval(ctx, s)
		case ScopeDB:
			gcRunDBScope(ctx, s)
		case ScopeTmp:
			gcSweepTmp(ctx, s)
		}
	}
}

func gcFinishRun(s *gcRunState, st State) error {
	if s.opts.DryRun || s.rep.Skipped {
		return nil
	}
	st.LastAttempt = s.now
	st.LastReclaimedBytes = s.rep.ReclaimedBytes
	st.LastDeletedCount = s.rep.DeletedCount()
	if len(s.rep.Errors) == 0 {
		st.LastRun = s.now
		st.LastError = ""
	} else {
		st.LastError = gcShortLine(s.rep.Errors[0])
	}
	if err := SaveState(s.opts.Home, st); err != nil {
		return err
	}
	_ = PruneLog(s.opts.Home, s.now)
	_ = AppendLogAt(s.opts.Home, s.now, gcFormatLogSummary(s.rep))
	return nil
}

func gcFormatLogSummary(rep Report) string {
	return fmt.Sprintf("gc: deleted=%d reclaimed=%dB unlabeled=%dB errors=%d",
		rep.DeletedCount(), rep.ReclaimedBytes, rep.UnlabeledBytes, len(rep.Errors))
}

func (s *gcRunState) addError(msg string) {
	s.rep.Errors = append(s.rep.Errors, gcShortLine(msg))
}

func gcEffectiveTTL(entryTTL time.Duration, maxAge *time.Duration) time.Duration {
	if maxAge != nil && *maxAge < entryTTL {
		return *maxAge
	}
	return entryTTL
}

func gcEligible(effectiveTS time.Time, effectiveTTL, grace time.Duration, now time.Time, force bool) bool {
	if now.Before(effectiveTS.Add(effectiveTTL)) {
		return false
	}
	return force || !now.Before(effectiveTS.Add(grace))
}

func gcMaxTime(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

func gcActiveConvID(explicit string) string {
	if s := strings.TrimSpace(explicit); s != "" {
		return s
	}
	return strings.TrimSpace(os.Getenv("ANTIGRAVITY_CONVERSATION_ID"))
}

func gcIsActiveLedgerName(name, activeConvID string) bool {
	if activeConvID == "" {
		return false
	}
	return name == "compact-ledger-"+trail.SanitizeConvIDForFile(activeConvID)+".md"
}

type gcHandledKind uint8

const (
	gcHandledNone gcHandledKind = iota
	gcHandledDeleted
	gcHandledKept
	gcHandledPinned
)

type gcHandledEntry struct {
	kind    gcHandledKind
	counted bool
}

func gcJoinRel(prefix, name string) string {
	if prefix == "" {
		return name
	}
	return prefix + "/" + name
}

type gcRootVisitor func(r *os.Root, relPath string, depth int, name string, fi os.FileInfo) (recurse, stop bool, err error)

func gcWalkRoot(dir string, maxDepth int, depthErr bool, visit gcRootVisitor) error {
	root, err := gcOpenRootNoSymlink(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	_, err = gcWalkRootAt(root, "", 0, maxDepth, depthErr, visit)
	return err
}

func gcWalkRootAt(r *os.Root, relBase string, depth, maxDepth int, depthErr bool, visit gcRootVisitor) (bool, error) {
	if depth >= maxDepth {
		if depthErr {
			return true, fmt.Errorf("directory depth exceeded %d", maxDepth)
		}
		return false, nil
	}
	entries, err := fs.ReadDir(r.FS(), ".")
	if err != nil {
		return true, err
	}
	for _, e := range entries {
		stop, cerr := gcWalkRootEntry(r, relBase, depth, maxDepth, depthErr, e.Name(), visit)
		if stop || cerr != nil {
			return stop, cerr
		}
	}
	return false, nil
}

func gcWalkRootEntry(r *os.Root, relBase string, depth, maxDepth int, depthErr bool, name string, visit gcRootVisitor) (bool, error) {
	fi, err := r.Lstat(name)
	if err != nil {
		return true, err
	}
	rel := gcJoinRel(relBase, name)
	recurse, stop, verr := visit(r, rel, depth, name, fi)
	if stop || verr != nil || !recurse || !fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 {
		return stop, verr
	}
	sub, err := gcStepRootVerified(r, name, fi)
	if err != nil {
		return true, err
	}
	defer sub.Close()
	return gcWalkRootAt(sub, rel, depth+1, maxDepth, depthErr, visit)
}

func gcDirTreeStats(dir string) (int64, int, error) {
	return gcDirTreeStatsFiltered(dir, "", nil)
}

func gcDirTreeStatsFiltered(dir, relPrefix string, handled map[string]gcHandledEntry) (int64, int, error) {
	root, err := gcOpenRootNoSymlink(dir)
	if err != nil {
		return 0, 0, err
	}
	defer root.Close()
	return gcDirTreeStatsInRoot(root, relPrefix, handled)
}

func gcDirTreeStatsInRoot(root *os.Root, relPrefix string, handled map[string]gcHandledEntry) (int64, int, error) {
	var bytes int64
	var files int
	_, err := gcWalkRootAt(root, relPrefix, 0, gcMaxRemoveDepth, true, func(_ *os.Root, rel string, _ int, _ string, fi os.FileInfo) (bool, bool, error) {
		if fi.Mode()&os.ModeSymlink != 0 {
			return false, false, nil
		}
		if fi.IsDir() {
			return true, false, nil
		}
		if fi.Mode().IsRegular() && (handled == nil || !handled[rel].counted) {
			bytes += fi.Size()
			files++
		}
		return false, false, nil
	})
	return bytes, files, err
}

func gcPathBytes(path string) (int64, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		return 0, err
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return 0, fmt.Errorf("refusing symlink %s", path)
	}
	if fi.IsDir() {
		b, _, err := gcDirTreeStats(path)
		return b, err
	}
	if fi.Mode().IsRegular() {
		return fi.Size(), nil
	}
	return 0, fmt.Errorf("refusing non-regular %s", path)
}

// HasDescendantKeepPin reports whether dir contains any .fyr-keep pin file
// within a symlink-safe os.Root walk (fail-closed on walk/symlink errors).
func HasDescendantKeepPin(dir string) (bool, error) {
	return gcHasDescendantKeepPin(dir)
}

func gcHasDescendantKeepPin(dir string) (bool, error) {
	root, err := gcOpenRootNoSymlink(dir)
	if err != nil {
		return true, err
	}
	defer root.Close()
	return gcHasDescendantKeepPinInRoot(root)
}

func gcHasDescendantKeepPinInRoot(root *os.Root) (bool, error) {
	pinned := false
	_, err := gcWalkRootAt(root, "", 0, gcMaxRemoveDepth, true, func(_ *os.Root, _ string, _ int, name string, fi os.FileInfo) (bool, bool, error) {
		if name == KeepFile || strings.HasSuffix(name, KeepFile) {
			pinned = true
			return false, true, nil
		}
		return fi.IsDir() && fi.Mode()&os.ModeSymlink == 0, false, nil
	})
	if err != nil {
		return true, err
	}
	return pinned, nil
}

func gcHasLiveDescendantPID(dir string, maxDepth int) (bool, error) {
	root, err := gcOpenRootNoSymlink(dir)
	if err != nil {
		return true, err
	}
	defer root.Close()
	return gcHasLiveDescendantPIDInRoot(root, maxDepth)
}

func gcHasLiveDescendantPIDInRoot(root *os.Root, maxDepth int) (bool, error) {
	live := false
	_, err := gcWalkRootAt(root, "", 0, maxDepth, true, func(cur *os.Root, _ string, depth int, name string, fi os.FileInfo) (bool, bool, error) {
		if depth > 0 && name == DirMarkerFile {
			m, merr := gcReadDirMarkerFromRoot(cur)
			if merr != nil {
				return false, true, merr
			}
			if m.OwnerPID > 0 && OwnerPIDAlive(m.OwnerPID) {
				live = true
				return false, true, nil
			}
			return false, false, nil
		}
		return fi.IsDir() && fi.Mode()&os.ModeSymlink == 0, false, nil
	})
	if err != nil {
		return true, err
	}
	return live, nil
}

func gcReadDirMarkerFromRoot(r *os.Root) (DirMarker, error) {
	fi, err := r.Lstat(DirMarkerFile)
	if err != nil {
		return DirMarker{}, err
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.Mode().IsRegular() {
		return DirMarker{}, fmt.Errorf("%s is symlink or non-regular file", DirMarkerFile)
	}
	f, err := r.Open(DirMarkerFile)
	if err != nil {
		return DirMarker{}, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, gcDirMarkerLimit+1))
	if err != nil {
		return DirMarker{}, err
	}
	if int64(len(data)) > gcDirMarkerLimit {
		return DirMarker{}, fmt.Errorf("%s is over %d bytes", DirMarkerFile, gcDirMarkerLimit)
	}
	return gcDecodeDirMarker(data)
}
