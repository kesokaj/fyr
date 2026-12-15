package gc

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/kesokaj/fyr/internal/harness"
	"github.com/kesokaj/fyr/internal/trail"
)

// AdoptOptions configures legacy artifact adoption onto the explicit GC labeling scheme.
type AdoptOptions struct {
	Home         string
	RepoRoot     string
	Scopes       []string
	EvalHomes    []string
	DryRun       bool
	TmpDir       string
	ActiveConvID string
	Now          func() time.Time
}

// AdoptItem records one legacy directory or file labeled (or previewed) by Adopt.
type AdoptItem struct {
	Scope    string `json:"scope"`
	Path     string `json:"path"`
	Kind     string `json:"kind"`
	Mode     string `json:"mode,omitempty"`
	Producer string `json:"producer"`
	TTL      string `json:"ttl"`
	Bytes    int64  `json:"bytes"`
}

// AdoptReport summarizes legacy artifacts labeled (or previewed in DryRun) by Adopt.
type AdoptReport struct {
	DryRun            bool        `json:"dry_run"`
	ProjectSkipped    bool        `json:"project_skipped,omitempty"`
	ProjectSkipReason string      `json:"project_skip_reason,omitempty"`
	AdoptedDirs       int         `json:"adopted_dirs"`
	AdoptedFiles      int         `json:"adopted_files"`
	AdoptedBytes      int64       `json:"adopted_bytes"`
	Skipped           int         `json:"skipped"`
	Items             []AdoptItem `json:"items,omitempty"`
	Errors            []string    `json:"errors,omitempty"`
}

type gcAdoptState struct {
	opts         AdoptOptions
	cfg          Config
	now          time.Time
	activeConvID string
	rep          AdoptReport
}

type gcPendingAdoptedFile struct {
	entry ManifestEntry
	item  AdoptItem
}

// Adopt scans project, eval, and tmp scopes for verified legacy fyr shapes in the
// closed allowlist and writes .fyr-gc.json / .gc-manifest.json labels (or previews in DryRun).
func Adopt(ctx context.Context, opts AdoptOptions) (AdoptReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return AdoptReport{}, err
	}
	scopes, err := gcParseScopes(opts.Scopes, false, true)
	if err != nil {
		return AdoptReport{}, err
	}
	cfg, unlock, err := gcPrepareAdopt(opts, scopes)
	if err != nil {
		return AdoptReport{}, err
	}
	if unlock != nil {
		defer unlock()
	}
	s := &gcAdoptState{
		opts:         opts,
		cfg:          cfg,
		now:          gcResolveNow(opts.Now),
		activeConvID: gcActiveConvID(opts.ActiveConvID),
		rep:          AdoptReport{DryRun: opts.DryRun},
	}
	gcRunAdoptScopes(ctx, s, scopes)
	return s.rep, nil
}

func gcPrepareAdopt(opts AdoptOptions, scopes []string) (Config, func(), error) {
	cfg := DefaultConfig()
	hasHome := strings.TrimSpace(opts.Home) != ""
	for _, sc := range scopes {
		if sc == ScopeEval && !hasHome {
			return Config{}, nil, fmt.Errorf("%w: gc home required for eval adopt", ErrUsage)
		}
	}
	if hasHome {
		loaded, found, err := LoadConfig(opts.Home)
		if err != nil {
			return Config{}, nil, err
		}
		if found {
			cfg = loaded
		}
	}
	if opts.DryRun || !hasHome {
		return cfg, nil, nil
	}
	if AutoLockHeld(opts.Home) {
		return Config{}, nil, fmt.Errorf("%w: auto.lock held", ErrLockHeld)
	}
	unlock, held, err := AcquireLock(opts.Home)
	if err != nil {
		return Config{}, nil, err
	}
	if held {
		return Config{}, nil, ErrLockHeld
	}
	return cfg, unlock, nil
}

func gcRunAdoptScopes(ctx context.Context, s *gcAdoptState, scopes []string) {
	for _, sc := range scopes {
		if ctx.Err() != nil {
			s.addErr(ctx.Err().Error())
			return
		}
		switch sc {
		case ScopeProject:
			gcAdoptProject(ctx, s)
		case ScopeEval:
			gcAdoptEval(ctx, s)
		case ScopeTmp:
			gcAdoptTmp(ctx, s)
		}
	}
}

func (s *gcAdoptState) addErr(msg string) {
	s.rep.Errors = append(s.rep.Errors, gcShortLine(msg))
}

func gcAdoptProject(ctx context.Context, s *gcAdoptState) {
	if strings.TrimSpace(s.opts.RepoRoot) == "" {
		return
	}
	if err := trail.CheckScratchNoSymlinks(s.opts.RepoRoot); err != nil {
		s.addErr("project scratch: " + err.Error())
		return
	}
	if active, reason := ReleaseLockActive(s.opts.RepoRoot, s.now); active {
		s.rep.ProjectSkipped = true
		s.rep.ProjectSkipReason = reason
		return
	}
	scratch := filepath.Join(s.opts.RepoRoot, ".agents", "scratch")
	fi, err := os.Lstat(scratch)
	if errors.Is(err, fs.ErrNotExist) {
		return
	}
	if err != nil || fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
		s.addErr("project scratch: invalid directory or symlink")
		return
	}
	manifest, _, err := ReadManifest(s.opts.RepoRoot)
	if err != nil {
		s.addErr("manifest: " + err.Error())
		return
	}
	entries, err := os.ReadDir(scratch)
	if err != nil {
		s.addErr(scratch + ": " + err.Error())
		return
	}
	pendingFiles := map[string]gcPendingAdoptedFile{}
	for _, entry := range entries {
		if ctx.Err() != nil {
			s.addErr(ctx.Err().Error())
			break
		}
		gcAdoptProjectEntry(s, scratch, entry.Name(), manifest, pendingFiles)
	}
	gcFlushAdoptedManifest(s, pendingFiles)
}

func gcAdoptProjectEntry(s *gcAdoptState, scratch, name string, m Manifest, pending map[string]gcPendingAdoptedFile) {
	if IsProtectedScratchBase(name) {
		return
	}
	full := filepath.Join(scratch, name)
	fi := s.gcLstatNonSymlinkEntry(full)
	if fi == nil {
		if _, err := os.Lstat(full); err == nil {
			s.rep.Skipped++
		}
		return
	}
	if IsPinned(full) {
		s.rep.Skipped++
		return
	}
	if fi.IsDir() {
		gcAdoptProjectDir(s, full, name)
		return
	}
	if fi.Mode().IsRegular() {
		gcAdoptProjectFile(s, name, fi, m, pending)
	}
}

func gcAdoptProjectDir(s *gcAdoptState, fullDir, name string) {
	mode, producer, ttl, useNow, ok := gcClassifyLegacyScratchDir(fullDir, name)
	if !ok {
		return
	}
	if s.gcAdoptDirBlocked(fullDir, mode != ModeChildren) {
		return
	}
	gcAdoptDirWithMarker(s, ScopeProject, fullDir, mode, producer, ttl, useNow)
}

func gcAdoptProjectFile(s *gcAdoptState, name string, fi os.FileInfo, m Manifest, pending map[string]gcPendingAdoptedFile) {
	if _, exists := m.Entries[name]; exists {
		return
	}
	producer, ttl, ok := gcClassifyLegacyScratchFile(name, s.activeConvID)
	if !ok {
		return
	}
	createdAt := fi.ModTime().UTC()
	if createdAt.IsZero() {
		createdAt = s.now
	}
	pending[name] = gcPendingAdoptedFile{
		entry: ManifestEntry{Producer: producer, CreatedAt: createdAt.Format(time.RFC3339), TTL: ttl},
		item: AdoptItem{
			Scope: ScopeProject, Path: filepath.Join(s.opts.RepoRoot, ".agents", "scratch", name),
			Kind: "manifest", Producer: producer, TTL: ttl, Bytes: fi.Size(),
		},
	}
}

func gcFlushAdoptedManifest(s *gcAdoptState, pending map[string]gcPendingAdoptedFile) {
	if len(pending) == 0 {
		return
	}
	keys := make([]string, 0, len(pending))
	for k := range pending {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	if !s.opts.DryRun {
		var err error
		if keys, err = gcWriteAdoptedManifestKeys(s.opts.RepoRoot, keys, pending); err != nil {
			s.addErr("write manifest: " + err.Error())
			return
		}
	}
	for _, k := range keys {
		it := pending[k].item
		s.rep.AdoptedFiles++
		s.rep.AdoptedBytes += it.Bytes
		s.rep.Items = append(s.rep.Items, it)
	}
}

func gcWriteAdoptedManifestKeys(repoRoot string, keys []string, pending map[string]gcPendingAdoptedFile) ([]string, error) {
	var applied []string
	err := gcWithManifestLock(repoRoot, func() error {
		m, found, rerr := ReadManifest(repoRoot)
		if rerr != nil {
			return rerr
		}
		if !found {
			m = Manifest{Version: ManifestVersion, Entries: map[string]ManifestEntry{}}
		}
		applied = applied[:0]
		for _, k := range keys {
			if _, exists := m.Entries[k]; !exists {
				m.Entries[k] = pending[k].entry
				applied = append(applied, k)
			}
		}
		if len(applied) == 0 {
			return nil
		}
		return gcWriteJSONAtomic(ManifestPath(repoRoot), m, gcManifestLimit)
	})
	return applied, err
}

func gcAdoptDirWithMarker(s *gcAdoptState, scope, dir, mode, producer, ttl string, useNow bool) {
	_, merr := os.Lstat(DirMarkerPath(dir))
	if merr == nil {
		return
	}
	if !errors.Is(merr, fs.ErrNotExist) {
		s.addErr(dir + ": " + merr.Error())
		return
	}
	bytes, _, berr := gcDirTreeStats(dir)
	if berr != nil {
		s.addErr(dir + ": " + berr.Error())
		return
	}
	ts := s.now
	if !useNow {
		maxM, err := MaxMtimeRecursive(dir)
		if err != nil {
			s.addErr(dir + ": " + err.Error())
			return
		}
		if !maxM.IsZero() {
			ts = maxM.UTC()
		}
	}
	if !s.opts.DryRun && !gcPersistAdoptDirMarker(s, dir, mode, producer, ts, ttl, useNow) {
		return
	}
	s.rep.AdoptedDirs++
	s.rep.AdoptedBytes += bytes
	s.rep.Items = append(s.rep.Items, AdoptItem{
		Scope: scope, Path: dir, Kind: "dir_marker", Mode: mode, Producer: producer, TTL: ttl, Bytes: bytes,
	})
}

func gcPersistAdoptDirMarker(s *gcAdoptState, dir, mode, producer string, ts time.Time, ttl string, useNow bool) bool {
	err := WriteDirMarker(dir, DirMarker{
		Version: MarkerVersion, Mode: mode, Producer: producer, CreatedAt: ts.Format(time.RFC3339), TTL: ttl,
	})
	if err != nil {
		s.addErr(dir + ": " + err.Error())
		return false
	}
	if !useNow {
		if cerr := gcSetAdoptedMtime(dir, ts); cerr != nil {
			s.addErr(dir + ": " + cerr.Error())
			return false
		}
	}
	return true
}

func gcSetAdoptedMtime(dir string, ts time.Time) error {
	r, err := gcOpenRootNoSymlink(dir)
	if err != nil {
		return err
	}
	defer r.Close()
	fi, err := r.Lstat(DirMarkerFile)
	if err != nil {
		return err
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.Mode().IsRegular() {
		return fmt.Errorf("%s is symlink or non-regular file", DirMarkerFile)
	}
	if err := os.Chtimes(DirMarkerPath(dir), ts, ts); err != nil {
		return err
	}
	dInfo, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	rootInfo, err := r.Stat(".")
	if err != nil || dInfo.Mode()&os.ModeSymlink != 0 || !dInfo.IsDir() || !os.SameFile(dInfo, rootInfo) {
		return fmt.Errorf("%s changed or became symlink", dir)
	}
	return os.Chtimes(dir, ts, ts)
}

func gcAdoptEval(ctx context.Context, s *gcAdoptState) {
	roots, errs := gcDiscoverEvalRoots(s.opts.Home, s.cfg.EvalHomes, s.opts.EvalHomes)
	for _, e := range errs {
		s.addErr(e)
	}
	for _, evalRoot := range roots {
		entries, err := os.ReadDir(evalRoot)
		if err != nil {
			s.addErr(evalRoot + ": " + err.Error())
			continue
		}
		for _, e := range entries {
			if ctx.Err() != nil {
				return
			}
			projDir := filepath.Join(evalRoot, e.Name())
			if fi := s.gcLstatNonSymlinkEntry(projDir); fi != nil && fi.IsDir() {
				gcAdoptEvalProject(s, projDir)
			}
		}
	}
}

func (s *gcAdoptState) gcLstatNonSymlinkEntry(p string) os.FileInfo {
	fi, err := os.Lstat(p)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			s.addErr(p + ": " + err.Error())
		}
		return nil
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return nil
	}
	return fi
}

func gcAdoptEvalProject(s *gcAdoptState, projDir string) {
	entries, err := os.ReadDir(projDir)
	if err != nil {
		s.addErr(projDir + ": " + err.Error())
		return
	}
	for _, e := range entries {
		name := e.Name()
		if !gcIsEvalStampDirName(name) {
			continue
		}
		runDir := filepath.Join(projDir, name)
		if fi := s.gcLstatNonSymlinkEntry(runDir); fi == nil || !fi.IsDir() {
			continue
		}
		if s.gcAdoptDirBlocked(runDir, true) {
			continue
		}
		gcAdoptDirWithMarker(s, ScopeEval, runDir, ModeDir, "adopt-eval", "0", false)
	}
}

func (s *gcAdoptState) gcAdoptDirBlocked(dir string, checkPins bool) bool {
	if checkPins {
		if IsPinned(dir) {
			s.rep.Skipped++
			return true
		}
		if descPin, perr := gcHasDescendantKeepPin(dir); perr != nil || descPin {
			if perr != nil {
				s.addErr(dir + ": " + perr.Error())
			} else {
				s.rep.Skipped++
			}
			return true
		}
	}
	liveDesc, lerr := gcHasLiveDescendantPID(dir, gcMaxRemoveDepth)
	if lerr != nil {
		s.addErr(dir + ": " + lerr.Error())
		return true
	}
	if liveDesc {
		s.rep.Skipped++
		return true
	}
	return false
}

func gcAdoptTmp(ctx context.Context, s *gcAdoptState) {
	tmpDir, err := gcResolveTmpDir(s.opts.TmpDir)
	if err != nil {
		s.addErr("tmp dir: " + err.Error())
		return
	}
	if err := gcCheckDir(tmpDir); err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			s.addErr("tmp dir: " + err.Error())
		}
		return
	}
	entries, err := os.ReadDir(tmpDir)
	if err != nil {
		s.addErr(tmpDir + ": " + err.Error())
		return
	}
	for _, e := range entries {
		if ctx.Err() != nil {
			return
		}
		gcAdoptTmpEntry(s, tmpDir, e.Name())
	}
}

func gcAdoptTmpEntry(s *gcAdoptState, tmpDir, name string) {
	if !strings.HasPrefix(name, gcTmpBinPrefix) {
		return
	}
	p := filepath.Join(tmpDir, name)
	fi := s.gcLstatNonSymlinkEntry(p)
	if fi == nil || !fi.IsDir() || !IsOwnedByCurrentUID(fi) {
		return
	}
	if s.gcAdoptDirBlocked(p, true) {
		return
	}
	gcAdoptDirWithMarker(s, ScopeTmp, p, ModeDir, "adopt-tmp", "0", false)
}

func gcClassifyLegacyScratchDir(fullDir, name string) (mode, producer, ttl string, useNow, ok bool) {
	if name == "agents" {
		return ModeChildren, "adopt-agents", TTLDraft, true, true
	}
	if gcIsLegacyScratchInstall(fullDir) {
		return ModeDir, "adopt-sandbox", TTLSandbox, false, true
	}
	if strings.HasPrefix(name, "fyr-build-") {
		return ModeDir, "adopt-build", TTLPrepareSelf, false, true
	}
	if gcIsLegacyReleasePrefixDir(name) {
		return ModeDir, "adopt-release", TTLRelease, false, true
	}
	return "", "", "", false, false
}

func gcIsLegacyScratchInstall(dir string) bool {
	gem, ok := gcLstatUnderRoot(dir, ".gemini")
	if !ok || !gem.IsDir() {
		return false
	}
	if bin, ok := gcLstatUnderRoot(dir, harness.BinPath); ok && bin.Mode().IsRegular() {
		return true
	}
	st, ok := gcLstatUnderRoot(dir, filepath.ToSlash(harness.StateDir)+"/state.json")
	return ok && st.Mode().IsRegular()
}

func gcLstatUnderRoot(root, rel string) (os.FileInfo, bool) {
	segs, err := gcSplitLocalRel(rel)
	if err != nil {
		return nil, false
	}
	parent, err := gcOpenAncestorRoot(root, segs[:len(segs)-1])
	if err != nil {
		return nil, false
	}
	defer parent.Close()
	fi, err := parent.Lstat(segs[len(segs)-1])
	if err != nil || fi.Mode()&os.ModeSymlink != 0 {
		return nil, false
	}
	return fi, true
}

func gcIsLegacyReleasePrefixDir(name string) bool {
	for _, p := range []string{"release-v", "rel-v", "verify-v"} {
		if rest, ok := strings.CutPrefix(name, p); ok && len(rest) > 0 && rest[0] >= '0' && rest[0] <= '9' {
			return true
		}
	}
	return strings.HasPrefix(name, "zipcheck") || strings.HasPrefix(name, "verify-release-") || strings.HasPrefix(name, "relcheck")
}

func gcClassifyLegacyScratchFile(name, activeConvID string) (producer, ttl string, ok bool) {
	if strings.HasPrefix(name, "compact-ledger-") && strings.HasSuffix(name, ".md") && len(name) > len("compact-ledger-.md") {
		if gcIsActiveLedgerName(name, activeConvID) {
			return "", "", false
		}
		return "adopt-ledger", TTLDraft, true
	}
	if (strings.HasPrefix(name, "zipcheck") && strings.HasSuffix(name, ".out")) ||
		name == "verify-darwin-arm64" || name == "verify-linux-arm64" || name == "relcheck-darwin" {
		return "adopt-release", TTLRelease, true
	}
	if gcIsLegacyDraftFile(name) {
		return "adopt-draft", TTLDraft, true
	}
	return "", "", false
}

func gcIsLegacyDraftFile(name string) bool {
	for _, p := range []string{
		"plan-", "handoff-", "adr-", "SPEC-", "spec-",
		"release-", "change-release-", "verify-", "review-", "triage-todo-",
	} {
		if strings.HasPrefix(name, p) && strings.HasSuffix(name, ".md") && len(name) > len(p)+len(".md") {
			return true
		}
	}
	return (strings.HasSuffix(name, ".diff") && len(name) > len(".diff")) ||
		(strings.HasSuffix(name, ".patch") && len(name) > len(".patch"))
}

func gcIsEvalStampDirName(name string) bool {
	if len(name) != 17 || name[4] != '-' || name[7] != '-' || name[10] != '-' {
		return false
	}
	_, err := time.Parse("2006-01-02-150405", name)
	return err == nil
}
