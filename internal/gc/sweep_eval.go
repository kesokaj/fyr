package gc

import (
	"cmp"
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
)

func gcDiscoverEvalRoots(home string, cfgHomes, optHomes []string) ([]string, []string) {
	var roots, errs []string
	seen := map[string]bool{}
	var seenInfo []os.FileInfo

	add := func(cand string) {
		gcTryAddEvalRoot(cand, seen, &seenInfo, &roots, &errs)
	}
	if strings.TrimSpace(home) != "" {
		if err := gcCheckStateDirsIfExist(home); err != nil {
			errs = append(errs, err.Error())
		} else {
			add(filepath.Join(home, harness.StateDir, "eval"))
			gcDiscoverDevEvalHomes(home, add, &errs)
		}
	}
	for _, h := range append(slices.Clone(cfgHomes), optHomes...) {
		gcDiscoverExtraEvalHome(h, add, &errs)
	}
	return roots, errs
}

func gcTryAddEvalRoot(cand string, seen map[string]bool, seenInfo *[]os.FileInfo, roots, errs *[]string) {
	clean := filepath.Clean(cand)
	if seen[clean] {
		return
	}
	fi, err := os.Lstat(clean)
	if errors.Is(err, fs.ErrNotExist) {
		return
	}
	if err != nil {
		*errs = append(*errs, clean+": "+err.Error())
		return
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
		*errs = append(*errs, clean+": symlink or non-directory eval root")
		return
	}
	for _, prev := range *seenInfo {
		if os.SameFile(prev, fi) {
			return
		}
	}
	seen[clean] = true
	*seenInfo = append(*seenInfo, fi)
	*roots = append(*roots, clean)
}

func gcDiscoverDevEvalHomes(home string, add func(string), errs *[]string) {
	devDir := filepath.Join(home, harness.StateDir, "dev")
	fi, err := os.Lstat(devDir)
	if errors.Is(err, fs.ErrNotExist) {
		return
	}
	if err != nil || fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
		*errs = append(*errs, devDir+": invalid or symlinked dev dir")
		return
	}
	entries, err := os.ReadDir(devDir)
	if err != nil {
		*errs = append(*errs, devDir+": "+err.Error())
		return
	}
	for _, e := range entries {
		child := filepath.Join(devDir, e.Name())
		cfi, cerr := os.Lstat(child)
		if cerr != nil || cfi.Mode()&os.ModeSymlink != 0 || !cfi.IsDir() {
			continue
		}
		if err := gcCheckStateDirsIfExist(child); err != nil {
			*errs = append(*errs, err.Error())
			continue
		}
		add(filepath.Join(child, harness.StateDir, "eval"))
	}
}

func gcDiscoverExtraEvalHome(raw string, add func(string), errs *[]string) {
	h := strings.TrimSpace(raw)
	if h == "" || gcHasControlChar(h) {
		*errs = append(*errs, "invalid eval_home entry")
		return
	}
	clean := filepath.Clean(h)
	fi, err := os.Lstat(clean)
	if errors.Is(err, fs.ErrNotExist) {
		return
	}
	if err != nil || fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
		*errs = append(*errs, clean+": invalid or symlinked eval_home")
		return
	}
	evalSuffix := "/" + filepath.ToSlash(harness.StateDir) + "/eval"
	if strings.HasSuffix(filepath.ToSlash(clean), evalSuffix) {
		add(clean)
		return
	}
	if err := gcCheckStateDirsIfExist(clean); err != nil {
		*errs = append(*errs, err.Error())
		return
	}
	add(filepath.Join(clean, harness.StateDir, "eval"))
}

func gcSweepEval(ctx context.Context, s *gcRunState) {
	roots, errs := gcDiscoverEvalRoots(s.opts.Home, s.cfg.EvalHomes, s.opts.EvalHomes)
	for _, e := range errs {
		s.addError(e)
	}
	if s.footprint != nil {
		s.footprint.evalRoots = roots
	}
	for _, evalRoot := range roots {
		if ctx.Err() != nil {
			s.addError(ctx.Err().Error())
			return
		}
		gcSweepEvalRoot(ctx, s, evalRoot)
	}
	if ctx.Err() != nil {
		s.addError(ctx.Err().Error())
		return
	}
	gcSweepSandbox(ctx, s)
	gcRecordUnlabeledDevEvalHomes(ctx, s)
}

func gcSweepEvalRoot(ctx context.Context, s *gcRunState, evalRoot string) {
	entries, err := os.ReadDir(evalRoot)
	if err != nil {
		s.addError(evalRoot + ": " + err.Error())
		return
	}
	for _, e := range entries {
		if ctx.Err() != nil {
			s.addError(ctx.Err().Error())
			return
		}
		projDir := filepath.Join(evalRoot, e.Name())
		fi, lerr := os.Lstat(projDir)
		if errors.Is(lerr, fs.ErrNotExist) {
			continue
		}
		if lerr != nil {
			s.addError(projDir + ": " + lerr.Error())
			continue
		}
		if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
			continue
		}
		gcSweepEvalProject(ctx, s, evalRoot, e.Name())
	}
}

type gcEvalRunCandidate struct {
	name        string
	path        string
	marker      DirMarker
	createdAt   time.Time
	effectiveTS time.Time
	ttl         time.Duration
	bytes       int64
	pinned      bool
	livePID     bool
}

func gcSweepEvalProject(ctx context.Context, s *gcRunState, evalRoot, projName string) {
	projDir := filepath.Join(evalRoot, projName)
	entries, err := os.ReadDir(projDir)
	if err != nil {
		s.addError(projDir + ": " + err.Error())
		return
	}
	var emptyRuns, activeRuns []gcEvalRunCandidate
	for _, e := range entries {
		if ctx.Err() != nil {
			s.addError(ctx.Err().Error())
			return
		}
		cand, kind := gcInspectEvalRun(s, projDir, e.Name())
		switch kind {
		case "empty":
			emptyRuns = append(emptyRuns, cand)
		case "run":
			activeRuns = append(activeRuns, cand)
		}
	}
	gcPruneEmptyEvalRuns(ctx, s, evalRoot, projName, emptyRuns)
	gcSweepRankedEvalRuns(ctx, s, evalRoot, projName, activeRuns)
}

func gcInspectEvalRun(s *gcRunState, projDir, name string) (gcEvalRunCandidate, string) {
	runDir := filepath.Join(projDir, name)
	fi, err := os.Lstat(runDir)
	if errors.Is(err, fs.ErrNotExist) {
		return gcEvalRunCandidate{}, "skip"
	}
	if err != nil {
		s.addError(runDir + ": " + err.Error())
		return gcEvalRunCandidate{}, "err"
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
		return gcEvalRunCandidate{}, "skip"
	}
	_, merr := os.Lstat(DirMarkerPath(runDir))
	if errors.Is(merr, fs.ErrNotExist) {
		if b, files, serr := gcDirTreeStats(runDir); serr == nil {
			s.addUnlabeled(ScopeEval, runDir, true, b, files)
		} else {
			s.addError(runDir + ": " + serr.Error())
		}
		return gcEvalRunCandidate{}, "unlabeled"
	}
	if merr != nil {
		s.addError(runDir + ": " + merr.Error())
		return gcEvalRunCandidate{}, "err"
	}
	return gcBuildEvalCandidate(s, name, runDir)
}

func gcBuildEvalCandidate(s *gcRunState, name, runDir string) (gcEvalRunCandidate, string) {
	m, err := ReadDirMarker(runDir)
	if err != nil {
		s.addError(runDir + ": " + err.Error())
		return gcEvalRunCandidate{}, "err"
	}
	effTS, effTTL, ok := gcMarkerTimes(s, runDir, m, true)
	if !ok {
		return gcEvalRunCandidate{}, "err"
	}
	bytes, _, berr := gcDirTreeStats(runDir)
	if berr != nil {
		s.addError(runDir + ": " + berr.Error())
		return gcEvalRunCandidate{}, "err"
	}
	createdAt, _ := time.Parse(time.RFC3339, m.CreatedAt)
	empty, eerr := gcIsEmptyLabeledDir(runDir)
	if eerr != nil {
		s.addError(runDir + ": " + eerr.Error())
		return gcEvalRunCandidate{}, "err"
	}
	descPin, pinErr := gcHasDescendantKeepPin(runDir)
	liveDesc, liveErr := gcHasLiveDescendantPID(runDir, gcMaxRemoveDepth)
	cand := gcEvalRunCandidate{
		name: name, path: runDir, marker: m, createdAt: createdAt, effectiveTS: effTS, ttl: effTTL, bytes: bytes,
		pinned:  IsPinned(runDir) || descPin || pinErr != nil,
		livePID: (m.OwnerPID > 0 && OwnerPIDAlive(m.OwnerPID)) || liveDesc || liveErr != nil,
	}
	if empty {
		return cand, "empty"
	}
	return cand, "run"
}

func gcPruneEmptyEvalRuns(ctx context.Context, s *gcRunState, evalRoot, projName string, runs []gcEvalRunCandidate) {
	for _, r := range runs {
		runRel := gcJoinRel(projName, r.name)
		if r.marker.Mode == ModeChildren {
			gcSweepMarkedChildren(ctx, s, ScopeEval, evalRoot, r.path, runRel, Manifest{}, nil, r.marker)
			continue
		}
		if r.marker.Mode == ModeStrip {
			gcSweepMarkedStrip(s, ScopeEval, evalRoot, r.path, runRel, nil, r.marker)
			continue
		}
		s.addLabeled(ScopeEval, r.bytes)
		if r.pinned {
			s.addPinned(ScopeEval, r.bytes)
			continue
		}
		if r.livePID || (!s.opts.Force && s.now.Before(r.effectiveTS.Add(s.grace))) {
			s.rep.KeptEntries++
			continue
		}
		s.addReclaimable(ScopeEval, r.bytes)
		gcRemoveMarkedTree(s, ScopeEval, evalRoot, runRel, r.path, r.marker.Producer, r.bytes)
	}
}

func gcSweepRankedEvalRuns(ctx context.Context, s *gcRunState, evalRoot, projName string, runs []gcEvalRunCandidate) {
	gcSortEvalRuns(runs)
	for i, r := range runs {
		gcSweepOneEvalRun(ctx, s, evalRoot, projName, i, r)
	}
}

func gcSortEvalRuns(runs []gcEvalRunCandidate) {
	slices.SortFunc(runs, func(a, b gcEvalRunCandidate) int {
		if c := b.effectiveTS.Compare(a.effectiveTS); c != 0 {
			return c
		}
		if c := b.createdAt.Compare(a.createdAt); c != 0 {
			return c
		}
		return cmp.Compare(b.name, a.name)
	})
}

func gcSweepOneEvalRun(ctx context.Context, s *gcRunState, evalRoot, projName string, rank int, r gcEvalRunCandidate) {
	runRel := gcJoinRel(projName, r.name)
	if rank < s.keepEvalRuns {
		if r.marker.Mode == ModeStrip {
			gcSweepMarkedStrip(s, ScopeEval, evalRoot, r.path, runRel, nil, r.marker)
			return
		}
		s.addLabeled(ScopeEval, r.bytes)
		if r.pinned {
			s.addPinned(ScopeEval, r.bytes)
			return
		}
		s.rep.KeptEntries++
		return
	}
	switch r.marker.Mode {
	case ModeChildren:
		gcSweepMarkedChildren(ctx, s, ScopeEval, evalRoot, r.path, runRel, Manifest{}, nil, r.marker)
		return
	case ModeStrip:
		gcSweepMarkedStrip(s, ScopeEval, evalRoot, r.path, runRel, nil, r.marker)
		return
	}
	s.addLabeled(ScopeEval, r.bytes)
	if r.pinned {
		s.addPinned(ScopeEval, r.bytes)
		return
	}
	if r.livePID || !gcEligible(r.effectiveTS, r.ttl, s.grace, s.now, s.opts.Force) {
		s.rep.KeptEntries++
		return
	}
	s.addReclaimable(ScopeEval, r.bytes)
	gcRemoveMarkedTree(s, ScopeEval, evalRoot, runRel, r.path, r.marker.Producer, r.bytes)
}

func gcIsEmptyLabeledDir(dir string) (bool, error) {
	nonEmpty := false
	err := gcWalkRoot(dir, gcMaxRemoveDepth, true, func(_ *os.Root, _ string, depth int, name string, fi os.FileInfo) (bool, bool, error) {
		if depth == 0 && name == DirMarkerFile {
			return false, false, nil
		}
		if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
			nonEmpty = true
			return false, true, nil
		}
		return true, false, nil
	})
	if err != nil {
		return false, err
	}
	return !nonEmpty, nil
}

func gcRootHasKeepSidecar(parent *os.Root, name string) bool {
	_, err := parent.Lstat(name)
	return err == nil || !errors.Is(err, fs.ErrNotExist)
}

func gcOpenScratchEntryParent(root string, ancestors []string) (*os.Root, bool, error) {
	cur, err := gcOpenRootNoSymlink(root)
	if err != nil {
		return nil, false, err
	}
	pinned := gcRootHasKeepSidecar(cur, KeepFile)
	for _, seg := range ancestors {
		fi, lerr := cur.Lstat(seg)
		if lerr != nil {
			_ = cur.Close()
			return nil, false, lerr
		}
		if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
			_ = cur.Close()
			return nil, false, fmt.Errorf("refusing symlink or non-directory ancestor %q", seg)
		}
		next, serr := gcStepRootVerified(cur, seg, fi)
		_ = cur.Close()
		if serr != nil {
			return nil, false, serr
		}
		cur = next
		if gcRootHasKeepSidecar(cur, KeepFile) {
			pinned = true
		}
	}
	return cur, pinned, nil
}

func gcSweepMarkedStrip(s *gcRunState, scope, scopeRoot, dir, relDir string, handled map[string]gcHandledEntry, marker DirMarker) {
	totalBytes, _, err := gcDirTreeStatsFiltered(dir, relDir, handled)
	if err != nil {
		s.addError(dir + ": " + err.Error())
		return
	}
	s.addLabeled(scope, totalBytes)
	if IsPinned(dir) {
		s.addPinned(scope, totalBytes)
		return
	}
	liveDesc, lerr := gcHasLiveDescendantPID(dir, gcMaxRemoveDepth)
	if lerr != nil || liveDesc || (marker.OwnerPID > 0 && OwnerPIDAlive(marker.OwnerPID)) {
		s.rep.KeptEntries++
		return
	}
	effTS, effTTL, ok := gcMarkerTimes(s, dir, marker, true)
	if !ok || !gcEligible(effTS, effTTL, s.grace, s.now, s.opts.Force) {
		s.rep.KeptEntries++
		return
	}
	stripped := map[string]bool{}
	for _, sp := range gcDedupStripPaths(s, dir, marker.StripPaths) {
		if !gcHasStrippedPrefix(sp, stripped) && gcStripOneSubpath(s, scope, scopeRoot, dir, relDir, handled, marker.Producer, sp) {
			stripped[sp] = true
		}
	}
}

func gcDedupStripPaths(s *gcRunState, dir string, rawPaths []string) []string {
	seen := make(map[string]bool, len(rawPaths))
	out := make([]string, 0, len(rawPaths))
	for _, raw := range rawPaths {
		clean, err := gcCleanRelSubpath(raw)
		if err != nil {
			s.addError(dir + ": invalid strip_path: " + err.Error())
			continue
		}
		if !seen[clean] {
			seen[clean] = true
			out = append(out, clean)
		}
	}
	slices.Sort(out)
	return out
}

func gcHasStrippedPrefix(rel string, stripped map[string]bool) bool {
	for prefix := range stripped {
		if rel == prefix || strings.HasPrefix(rel, prefix+"/") {
			return true
		}
	}
	return false
}

func gcStripOneSubpath(s *gcRunState, scope, scopeRoot, dir, relDir string, handled map[string]gcHandledEntry, producer, rel string) bool {
	segs, err := gcSplitLocalRel(rel)
	if err != nil {
		s.addError(dir + ": " + err.Error())
		return false
	}
	if gcManifestSegmentsProtected(segs) || IsProtectedConfigEntry(segs[len(segs)-1]) {
		return false
	}
	subRel := gcJoinRel(relDir, rel)
	fullSegs, err := gcSplitLocalRel(subRel)
	if err != nil {
		s.addError(dir + ": " + err.Error())
		return false
	}
	full := filepath.Join(dir, filepath.FromSlash(rel))
	parent, ancestorPinned, err := gcOpenScratchEntryParent(scopeRoot, fullSegs[:len(fullSegs)-1])
	if errors.Is(err, fs.ErrNotExist) {
		return false
	}
	if err != nil {
		s.addError(full + ": " + err.Error())
		return false
	}
	defer parent.Close()

	leaf := fullSegs[len(fullSegs)-1]
	fi, err := parent.Lstat(leaf)
	if errors.Is(err, fs.ErrNotExist) {
		return false
	}
	if err != nil || fi.Mode()&os.ModeSymlink != 0 {
		if err == nil {
			err = fmt.Errorf("refusing symlink %s", rel)
		}
		s.addError(full + ": " + err.Error())
		return false
	}
	return gcExecuteStripTarget(s, scope, scopeRoot, parent, leaf, fi, subRel, full, handled, ancestorPinned, producer)
}

func gcExecuteStripTarget(s *gcRunState, scope, scopeRoot string, parent *os.Root, leaf string, fi os.FileInfo, subRel, full string, handled map[string]gcHandledEntry, ancestorPinned bool, producer string) bool {
	if !fi.IsDir() && fi.Mode().IsRegular() && handled != nil && handled[subRel].kind != gcHandledNone {
		return false
	}
	bytes, pinBlocked, keptBlocked, err := gcInspectStripTarget(parent, leaf, fi, subRel, handled, ancestorPinned)
	if err != nil {
		s.addError(full + ": " + err.Error())
		return false
	}
	if pinBlocked {
		s.addPinned(scope, bytes)
		return false
	}
	if keptBlocked {
		s.rep.KeptEntries++
		return false
	}
	s.addReclaimable(scope, bytes)
	if s.opts.DryRun {
		s.rep.StrippedEntries++
		s.rep.ReclaimedBytes += bytes
		s.rep.Items = append(s.rep.Items, SweepItem{
			Scope: scope, Path: full, Action: "would_strip", Producer: producer, Bytes: bytes,
		})
		return true
	}
	b, _, err := RemoveTreeSafe(scopeRoot, subRel)
	if err != nil {
		s.addError(full + ": " + err.Error())
		return false
	}
	s.rep.StrippedEntries++
	s.rep.ReclaimedBytes += b
	s.rep.Items = append(s.rep.Items, SweepItem{
		Scope: scope, Path: full, Action: "stripped", Producer: producer, Bytes: b,
	})
	return true
}

func gcInspectStripTarget(parent *os.Root, leaf string, fi os.FileInfo, subRel string, handled map[string]gcHandledEntry, ancestorPinned bool) (int64, bool, bool, error) {
	sidecarPinned := ancestorPinned || gcRootHasKeepSidecar(parent, leaf+KeepFile)
	if fi.Mode().IsRegular() {
		return fi.Size(), sidecarPinned, false, nil
	}
	if !fi.IsDir() {
		return 0, false, false, fmt.Errorf("refusing non-regular %s", leaf)
	}
	subRoot, err := gcStepRootVerified(parent, leaf, fi)
	if err != nil {
		return 0, false, false, err
	}
	defer subRoot.Close()
	bytes, _, err := gcDirTreeStatsInRoot(subRoot, subRel, handled)
	if err != nil {
		return 0, false, false, err
	}
	descPin, perr := gcHasDescendantKeepPinInRoot(subRoot)
	subKind := gcManifestSubtreeState(subRel, handled)
	if sidecarPinned || perr != nil || descPin || gcRootHasKeepSidecar(subRoot, KeepFile) || subKind == gcHandledPinned {
		return bytes, true, false, nil
	}
	liveDesc, lerr := gcHasLiveDescendantPIDInRoot(subRoot, gcMaxRemoveDepth)
	if lerr != nil || liveDesc || subKind == gcHandledKept {
		return bytes, false, true, nil
	}
	return bytes, false, false, nil
}
