package gc

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/kesokaj/fyr/internal/trail"
)

func gcSweepProject(ctx context.Context, s *gcRunState) {
	if strings.TrimSpace(s.opts.RepoRoot) == "" {
		return
	}
	if err := trail.CheckScratchNoSymlinks(s.opts.RepoRoot); err != nil {
		s.addError("project scratch: " + err.Error())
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
		s.addError("project scratch: invalid directory or symlink")
		return
	}
	manifest, hasManifest, mErr := ReadManifest(s.opts.RepoRoot)
	if mErr != nil {
		s.addError("manifest: " + mErr.Error())
		return
	}
	handled := map[string]gcHandledEntry{}
	if hasManifest {
		toPrune := gcSweepManifestEntries(ctx, s, scratch, manifest, handled)
		if !s.opts.DryRun && len(toPrune) > 0 {
			if err := gcPruneManifestEntries(s.opts.RepoRoot, toPrune); err != nil {
				s.addError("prune manifest: " + err.Error())
			} else {
				s.rep.PrunedManifest += len(toPrune)
			}
		}
	}
	gcSweepScratchDir(ctx, s, scratch, "", manifest, handled, 0)
}

func gcSweepManifestEntries(ctx context.Context, s *gcRunState, scratch string, m Manifest, handled map[string]gcHandledEntry) []string {
	keys := make([]string, 0, len(m.Entries))
	for k := range m.Entries {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	var toPrune []string
	for _, rel := range keys {
		if ctx.Err() != nil {
			s.addError(ctx.Err().Error())
			break
		}
		prune, cleanRel, ent := gcSweepOneManifestEntry(s, scratch, rel, m.Entries[rel])
		if cleanRel != "" && ent.kind != gcHandledNone {
			handled[cleanRel] = ent
		}
		if prune {
			toPrune = append(toPrune, rel)
		}
	}
	return toPrune
}

func gcSweepOneManifestEntry(s *gcRunState, scratch, rel string, e ManifestEntry) (bool, string, gcHandledEntry) {
	segs, err := gcSplitLocalRel(rel)
	if err != nil {
		s.addError("manifest entry " + rel + ": " + err.Error())
		return false, "", gcHandledEntry{}
	}
	cleanRel := strings.Join(segs, "/")
	if gcManifestSegmentsProtected(segs) {
		s.rep.KeptEntries++
		return false, cleanRel, gcHandledEntry{kind: gcHandledKept}
	}
	parent, ancestorPinned, err := gcOpenScratchEntryParent(scratch, segs[:len(segs)-1])
	if errors.Is(err, fs.ErrNotExist) {
		return true, "", gcHandledEntry{}
	}
	if err != nil {
		s.addError("manifest entry " + rel + ": " + err.Error())
		return false, cleanRel, gcHandledEntry{kind: gcHandledKept}
	}
	defer parent.Close()

	leaf := segs[len(segs)-1]
	fi, err := parent.Lstat(leaf)
	if errors.Is(err, fs.ErrNotExist) {
		return true, "", gcHandledEntry{}
	}
	if err != nil || fi.Mode()&os.ModeSymlink != 0 || !fi.Mode().IsRegular() {
		s.addError("manifest entry " + rel + ": invalid target")
		return false, cleanRel, gcHandledEntry{kind: gcHandledKept}
	}
	return gcEvaluateManifestFile(s, scratch, cleanRel, parent, leaf, fi, ancestorPinned, e)
}

func gcEvaluateManifestFile(s *gcRunState, scratch, cleanRel string, parent *os.Root, leaf string, fi os.FileInfo, ancestorPinned bool, e ManifestEntry) (bool, string, gcHandledEntry) {
	s.addLabeled(ScopeProject, fi.Size())
	if e.Keep || ancestorPinned || gcRootHasKeepSidecar(parent, leaf+KeepFile) {
		s.addPinned(ScopeProject, fi.Size())
		return false, cleanRel, gcHandledEntry{kind: gcHandledPinned, counted: true}
	}
	if gcManifestEntryActive(s, leaf, e) || !gcManifestEntryEligible(s, fi, e) {
		s.rep.KeptEntries++
		return false, cleanRel, gcHandledEntry{kind: gcHandledKept, counted: true}
	}
	s.addReclaimable(ScopeProject, fi.Size())
	deleted := gcDeleteManifestTarget(s, scratch, cleanRel, e.Producer, fi.Size())
	return deleted, cleanRel, gcHandledEntry{kind: gcHandledDeleted, counted: true}
}

func gcManifestSegmentsProtected(segs []string) bool {
	for _, seg := range segs {
		if IsProtectedScratchBase(seg) {
			return true
		}
	}
	return false
}

func gcManifestEntryActive(s *gcRunState, base string, e ManifestEntry) bool {
	if e.OwnerPID > 0 && OwnerPIDAlive(e.OwnerPID) {
		return true
	}
	return s.activeConvID != "" && (e.ConvID == s.activeConvID || gcIsActiveLedgerName(base, s.activeConvID))
}

func gcManifestEntryEligible(s *gcRunState, fi os.FileInfo, e ManifestEntry) bool {
	createdAt, err := time.Parse(time.RFC3339, e.CreatedAt)
	if err != nil {
		return false
	}
	ttl, err := gcParseSpan(e.TTL)
	if err != nil {
		return false
	}
	effTS := gcMaxTime(createdAt, fi.ModTime())
	effTTL := gcEffectiveTTL(ttl, s.opts.MaxAge)
	return gcEligible(effTS, effTTL, s.grace, s.now, s.opts.Force)
}

func gcDeleteManifestTarget(s *gcRunState, scratch, rel, producer string, sz int64) bool {
	if s.opts.DryRun {
		s.rep.DeletedFiles++
		s.rep.ReclaimedBytes += sz
		s.rep.Items = append(s.rep.Items, SweepItem{
			Scope: ScopeProject, Path: filepath.Join(scratch, filepath.FromSlash(rel)), Action: "would_delete", Producer: producer, Bytes: sz,
		})
		return false
	}
	n, err := RemoveFileSafe(scratch, rel)
	if err != nil {
		s.addError("remove " + rel + ": " + err.Error())
		return false
	}
	s.rep.DeletedFiles++
	s.rep.ReclaimedBytes += n
	s.rep.Items = append(s.rep.Items, SweepItem{
		Scope: ScopeProject, Path: filepath.Join(scratch, filepath.FromSlash(rel)), Action: "deleted", Producer: producer, Bytes: n,
	})
	return true
}

func gcPruneManifestEntries(repoRoot string, keys []string) error {
	return gcWithManifestLock(repoRoot, func() error {
		m, found, err := ReadManifest(repoRoot)
		if err != nil || !found {
			return err
		}
		changed := false
		for _, k := range keys {
			if _, ok := m.Entries[k]; ok {
				delete(m.Entries, k)
				changed = true
			}
		}
		if !changed {
			return nil
		}
		return gcWriteJSONAtomic(ManifestPath(repoRoot), m, gcManifestLimit)
	})
}

func gcSweepScratchDir(ctx context.Context, s *gcRunState, scratch, relDir string, m Manifest, handled map[string]gcHandledEntry, depth int) {
	if depth > gcMaxRemoveDepth {
		s.addError(gcJoinRel(scratch, relDir) + ": directory depth exceeded")
		return
	}
	curDir := scratch
	if relDir != "" {
		curDir = filepath.Join(scratch, filepath.FromSlash(relDir))
	}
	entries, err := os.ReadDir(curDir)
	if err != nil {
		s.addError(curDir + ": " + err.Error())
		return
	}
	for _, entry := range entries {
		if ctx.Err() != nil {
			s.addError(ctx.Err().Error())
			return
		}
		gcSweepScratchEntry(ctx, s, scratch, curDir, entry.Name(), gcJoinRel(relDir, entry.Name()), m, handled, depth)
	}
}

func gcSweepScratchEntry(ctx context.Context, s *gcRunState, scratch, parentDir, name, rel string, m Manifest, handled map[string]gcHandledEntry, depth int) {
	if IsProtectedScratchBase(name) {
		return
	}
	full := filepath.Join(parentDir, name)
	fi, err := os.Lstat(full)
	if errors.Is(err, fs.ErrNotExist) {
		return
	}
	if err != nil {
		s.addError(full + ": " + err.Error())
		return
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		s.addUnlabeled(ScopeProject, full, false, 0, 0)
		return
	}
	if !fi.IsDir() {
		if handled[rel].kind == gcHandledNone && fi.Mode().IsRegular() {
			s.addUnlabeled(ScopeProject, full, false, fi.Size(), 1)
		}
		return
	}
	gcSweepScratchSubdir(ctx, s, scratch, parentDir, name, rel, m, handled, depth)
}

func gcSweepScratchSubdir(ctx context.Context, s *gcRunState, scratch, parentDir, name, rel string, m Manifest, handled map[string]gcHandledEntry, depth int) {
	full := filepath.Join(parentDir, name)
	_, merr := os.Lstat(DirMarkerPath(full))
	if merr == nil || !errors.Is(merr, fs.ErrNotExist) {
		gcHandleDirMarker(ctx, s, ScopeProject, scratch, full, rel, m, handled)
		return
	}
	if gcDirHasManifestChildren(rel, m) || gcHasNestedDirMarker(full, 0) {
		gcSweepScratchDir(ctx, s, scratch, rel, m, handled, depth+1)
		return
	}
	bytes, files, err := gcDirTreeStats(full)
	if err != nil {
		s.addError(full + ": " + err.Error())
		return
	}
	s.addUnlabeled(ScopeProject, full, true, bytes, files)
}

func gcDirHasManifestChildren(relDir string, m Manifest) bool {
	prefix := relDir + "/"
	for k := range m.Entries {
		if strings.HasPrefix(k, prefix) {
			return true
		}
	}
	return false
}

func gcHasNestedDirMarker(dir string, depth int) bool {
	if depth >= gcMaxRemoveDepth {
		return true
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		full := filepath.Join(dir, e.Name())
		fi, err := os.Lstat(full)
		if err != nil || fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
			continue
		}
		if _, merr := os.Lstat(DirMarkerPath(full)); merr == nil || !errors.Is(merr, fs.ErrNotExist) {
			return true
		}
		if gcHasNestedDirMarker(full, depth+1) {
			return true
		}
	}
	return false
}

func gcHandleDirMarker(ctx context.Context, s *gcRunState, scope, scopeRoot, fullDir, relDir string, m Manifest, handled map[string]gcHandledEntry) {
	marker, err := ReadDirMarker(fullDir)
	if err != nil {
		s.addError(fullDir + ": " + err.Error())
		return
	}
	switch marker.Mode {
	case ModeDir:
		gcSweepMarkedDir(s, scope, scopeRoot, fullDir, relDir, handled, marker)
	case ModeChildren:
		gcSweepMarkedChildren(ctx, s, scope, scopeRoot, fullDir, relDir, m, handled, marker)
	case ModeStrip:
		gcSweepMarkedStrip(s, scope, scopeRoot, fullDir, relDir, handled, marker)
	}
}

func gcSweepMarkedDir(s *gcRunState, scope, scopeRoot, fullDir, relDir string, handled map[string]gcHandledEntry, marker DirMarker) {
	bytes, _, err := gcDirTreeStatsFiltered(fullDir, relDir, handled)
	if err != nil {
		s.addError(fullDir + ": " + err.Error())
		return
	}
	s.addLabeled(scope, bytes)
	if gcMarkedDirBlocked(s, scope, fullDir, relDir, handled, marker, bytes) {
		return
	}
	effTS, effTTL, ok := gcMarkerTimes(s, fullDir, marker, true)
	if !ok || !gcEligible(effTS, effTTL, s.grace, s.now, s.opts.Force) {
		s.rep.KeptEntries++
		return
	}
	s.addReclaimable(scope, bytes)
	gcRemoveMarkedTree(s, scope, scopeRoot, relDir, fullDir, marker.Producer, bytes)
}

func gcMarkedDirBlocked(s *gcRunState, scope, fullDir, relDir string, handled map[string]gcHandledEntry, marker DirMarker, bytes int64) bool {
	descPin, pinErr := gcHasDescendantKeepPin(fullDir)
	subKind := gcManifestSubtreeState(relDir, handled)
	if pinErr != nil || descPin || IsPinned(fullDir) || subKind == gcHandledPinned {
		s.addPinned(scope, bytes)
		return true
	}
	if marker.OwnerPID > 0 && OwnerPIDAlive(marker.OwnerPID) {
		s.rep.KeptEntries++
		return true
	}
	liveDesc, lerr := gcHasLiveDescendantPID(fullDir, gcMaxRemoveDepth)
	if lerr != nil || liveDesc || subKind == gcHandledKept {
		s.rep.KeptEntries++
		return true
	}
	return false
}

func gcManifestSubtreeState(relDir string, handled map[string]gcHandledEntry) gcHandledKind {
	if relDir == "" || len(handled) == 0 {
		return gcHandledNone
	}
	if ent, ok := handled[relDir]; ok && (ent.kind == gcHandledPinned || ent.kind == gcHandledKept) {
		return ent.kind
	}
	prefix := relDir + "/"
	best := gcHandledNone
	for k, ent := range handled {
		if !strings.HasPrefix(k, prefix) {
			continue
		}
		if ent.kind == gcHandledPinned {
			return gcHandledPinned
		}
		if ent.kind == gcHandledKept {
			best = gcHandledKept
		}
	}
	return best
}

func gcMarkerTimes(s *gcRunState, p string, marker DirMarker, useCreated bool) (time.Time, time.Duration, bool) {
	ttl, err := gcParseSpan(marker.TTL)
	if err != nil {
		s.addError(p + ": " + err.Error())
		return time.Time{}, 0, false
	}
	maxMtime, err := MaxMtimeRecursive(p)
	if err != nil {
		s.addError(p + ": " + err.Error())
		return time.Time{}, 0, false
	}
	effTS := maxMtime
	if useCreated {
		createdAt, cerr := time.Parse(time.RFC3339, marker.CreatedAt)
		if cerr != nil {
			s.addError(p + ": " + cerr.Error())
			return time.Time{}, 0, false
		}
		effTS = gcMaxTime(createdAt, maxMtime)
	}
	return effTS, gcEffectiveTTL(ttl, s.opts.MaxAge), true
}

func gcRemoveMarkedTree(s *gcRunState, scope, scopeRoot, relPath, fullDir, producer string, bytes int64) {
	if s.opts.DryRun {
		s.rep.DeletedDirs++
		s.rep.ReclaimedBytes += bytes
		s.rep.Items = append(s.rep.Items, SweepItem{
			Scope: scope, Path: fullDir, Action: "would_delete", Producer: producer, Bytes: bytes,
		})
		return
	}
	b, _, err := RemoveTreeSafe(scopeRoot, relPath)
	if err != nil {
		s.addError(fullDir + ": " + err.Error())
		return
	}
	s.rep.DeletedDirs++
	s.rep.ReclaimedBytes += b
	s.rep.Items = append(s.rep.Items, SweepItem{
		Scope: scope, Path: fullDir, Action: "deleted", Producer: producer, Bytes: b,
	})
}

func gcSweepMarkedChildren(ctx context.Context, s *gcRunState, scope, scopeRoot, dir, relDir string, m Manifest, handled map[string]gcHandledEntry, marker DirMarker) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		s.addError(dir + ": " + err.Error())
		return
	}
	for _, entry := range entries {
		if ctx.Err() != nil {
			s.addError(ctx.Err().Error())
			return
		}
		gcSweepOneMarkedChild(ctx, s, scope, scopeRoot, dir, relDir, entry.Name(), m, handled, marker)
	}
}

func gcSweepOneMarkedChild(ctx context.Context, s *gcRunState, scope, scopeRoot, dir, relDir, name string, m Manifest, handled map[string]gcHandledEntry, parentMarker DirMarker) {
	if name == DirMarkerFile || IsProtectedScratchBase(name) || strings.HasSuffix(name, KeepFile) {
		return
	}
	childRel := gcJoinRel(relDir, name)
	child := filepath.Join(dir, name)
	fi, err := os.Lstat(child)
	if errors.Is(err, fs.ErrNotExist) {
		return
	}
	if err != nil {
		s.addError(child + ": " + err.Error())
		return
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return
	}
	if !fi.IsDir() && handled != nil && handled[childRel].kind != gcHandledNone {
		return
	}
	if fi.IsDir() {
		if _, merr := os.Lstat(DirMarkerPath(child)); merr == nil || !errors.Is(merr, fs.ErrNotExist) {
			gcHandleDirMarker(ctx, s, scope, scopeRoot, child, childRel, m, handled)
			return
		}
	}
	gcEvalMarkedChild(s, scope, scopeRoot, childRel, child, fi, handled, parentMarker)
}

func gcEvalMarkedChild(s *gcRunState, scope, scopeRoot, childRel, child string, fi os.FileInfo, handled map[string]gcHandledEntry, parentMarker DirMarker) {
	var bytes int64
	var err error
	if fi.IsDir() && handled != nil {
		bytes, _, err = gcDirTreeStatsFiltered(child, childRel, handled)
	} else {
		bytes, err = gcPathBytes(child)
	}
	if err != nil {
		s.addError(child + ": " + err.Error())
		return
	}
	s.addLabeled(scope, bytes)
	if gcChildBlocked(s, scope, child, childRel, handled, fi.IsDir(), parentMarker, bytes) {
		return
	}
	effTS, effTTL, ok := gcMarkerTimes(s, child, parentMarker, false)
	if !ok || !gcEligible(effTS, effTTL, s.grace, s.now, s.opts.Force) {
		s.rep.KeptEntries++
		return
	}
	s.addReclaimable(scope, bytes)
	gcRemoveMarkedChild(s, scope, scopeRoot, childRel, child, parentMarker.Producer, fi.IsDir(), bytes)
}

func gcChildBlocked(s *gcRunState, scope, child, childRel string, handled map[string]gcHandledEntry, isDir bool, marker DirMarker, bytes int64) bool {
	subKind := gcManifestSubtreeState(childRel, handled)
	if IsPinned(child) || subKind == gcHandledPinned {
		s.addPinned(scope, bytes)
		return true
	}
	if isDir {
		if descPin, err := gcHasDescendantKeepPin(child); err != nil || descPin {
			s.addPinned(scope, bytes)
			return true
		}
		if liveDesc, lerr := gcHasLiveDescendantPID(child, gcMaxRemoveDepth); lerr != nil || liveDesc {
			s.rep.KeptEntries++
			return true
		}
	}
	if subKind == gcHandledKept || (marker.OwnerPID > 0 && OwnerPIDAlive(marker.OwnerPID)) {
		s.rep.KeptEntries++
		return true
	}
	return false
}

func gcRemoveMarkedChild(s *gcRunState, scope, scopeRoot, childRel, child, producer string, isDir bool, bytes int64) {
	if s.opts.DryRun {
		s.gcCountChildDelete(isDir)
		s.rep.ReclaimedBytes += bytes
		s.rep.Items = append(s.rep.Items, SweepItem{
			Scope: scope, Path: child, Action: "would_delete", Producer: producer, Bytes: bytes,
		})
		return
	}
	b, _, err := RemoveTreeSafe(scopeRoot, childRel)
	if err != nil {
		s.addError(child + ": " + err.Error())
		return
	}
	s.gcCountChildDelete(isDir)
	s.rep.ReclaimedBytes += b
	s.rep.Items = append(s.rep.Items, SweepItem{
		Scope: scope, Path: child, Action: "deleted", Producer: producer, Bytes: b,
	})
}

func (s *gcRunState) gcCountChildDelete(isDir bool) {
	if isDir {
		s.rep.DeletedDirs++
		return
	}
	s.rep.DeletedFiles++
}
