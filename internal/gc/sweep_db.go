package gc

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/kesokaj/fyr/internal/harness"
	"github.com/kesokaj/fyr/internal/trail"
)

// DBCompactReport summarizes SQLite compaction or WAL checkpoint work on one DB file.
type DBCompactReport struct {
	Path               string `json:"path"`
	Kind               string `json:"kind,omitempty"`
	Scope              string `json:"scope,omitempty"`
	BeforeBytes        int64  `json:"before_bytes"`
	AfterBytes         int64  `json:"after_bytes"`
	ReclaimedBytes     int64  `json:"reclaimed_bytes"`
	MigratedAutoVacuum bool   `json:"migrated_auto_vacuum,omitempty"`
	FullVacuum         bool   `json:"full_vacuum,omitempty"`
	Skipped            bool   `json:"skipped,omitempty"`
	SkipReason         string `json:"skip_reason,omitempty"`
	Error              string `json:"error,omitempty"`
}

type gcDBTarget struct {
	path   string
	kind   string
	scope  string
	isMain bool
}

func gcRunDBScope(ctx context.Context, s *gcRunState) {
	targets := gcCollectDBTargets(s)
	for _, t := range targets {
		if ctx.Err() != nil {
			s.addError(ctx.Err().Error())
			return
		}
		gcProcessDBTarget(ctx, s, t)
	}
}

func gcCollectDBTargets(s *gcRunState) []gcDBTarget {
	var out []gcDBTarget
	if strings.TrimSpace(s.opts.RepoRoot) != "" {
		if err := trail.CheckScratchNoSymlinks(s.opts.RepoRoot); err != nil {
			s.addError("db project scratch: " + err.Error())
		} else {
			out = append(out, gcDBTarget{
				path: filepath.Join(s.opts.RepoRoot, ".agents", "scratch", "search.db"), kind: "search", scope: ScopeProject, isMain: true,
			})
		}
	}
	if err := gcCheckStateDirsIfExist(s.opts.Home); err != nil {
		s.addError("db global home: " + err.Error())
		return out
	}
	stateRoot := filepath.Join(s.opts.Home, harness.StateDir)
	return append(out,
		gcDBTarget{path: filepath.Join(stateRoot, "search.db"), kind: "search", scope: "global", isMain: true},
		gcDBTarget{path: filepath.Join(stateRoot, "brain.db"), kind: "brain", scope: "global"},
		gcDBTarget{path: filepath.Join(stateRoot, "metrics.db"), kind: "metrics", scope: "global"},
	)
}

func gcProcessDBTarget(ctx context.Context, s *gcRunState, t gcDBTarget) {
	sz, exists, err := gcStatDBBundle(t.path)
	if err != nil {
		s.addError(t.path + ": " + err.Error())
		return
	}
	if !exists {
		return
	}
	if s.opts.DryRun {
		s.rep.DBReports = append(s.rep.DBReports, DBCompactReport{
			Path: t.path, Kind: t.kind, Scope: t.scope, BeforeBytes: sz, AfterBytes: sz,
			FullVacuum: t.isMain && s.opts.Vacuum, Skipped: true, SkipReason: "dry-run",
		})
		return
	}
	rep, err := gcInvokeDBCallback(ctx, s, t, sz)
	rep.Kind, rep.Scope = t.kind, t.scope
	if rep.Path == "" {
		rep.Path = t.path
	}
	if err != nil {
		rep.Error = gcShortLine(err.Error())
		s.addError(t.path + ": " + err.Error())
	} else if rep.ReclaimedBytes > 0 {
		s.rep.ReclaimedBytes += rep.ReclaimedBytes
	}
	s.rep.DBReports = append(s.rep.DBReports, rep)
}

func gcInvokeDBCallback(ctx context.Context, s *gcRunState, t gcDBTarget, sz int64) (DBCompactReport, error) {
	if t.isMain {
		if s.opts.CompactDB == nil {
			return DBCompactReport{Path: t.path, BeforeBytes: sz, AfterBytes: sz, Skipped: true, SkipReason: "no callback"}, nil
		}
		return s.opts.CompactDB(ctx, t.path, s.opts.Vacuum, s.now)
	}
	if s.opts.CheckpointWAL == nil {
		return DBCompactReport{Path: t.path, BeforeBytes: sz, AfterBytes: sz, Skipped: true, SkipReason: "no callback"}, nil
	}
	return s.opts.CheckpointWAL(ctx, t.path)
}

func gcStatDBBundle(path string) (int64, bool, error) {
	var total int64
	mainExists := false
	for i, p := range []string{path, path + "-wal", path + "-shm"} {
		fi, err := os.Lstat(p)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return 0, false, err
		}
		if fi.Mode()&os.ModeSymlink != 0 || !fi.Mode().IsRegular() {
			return 0, false, fmt.Errorf("%s is symlink or non-regular file", filepath.Base(p))
		}
		if i == 0 {
			mainExists = true
		}
		total += fi.Size()
	}
	return total, mainExists, nil
}
