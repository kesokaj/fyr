package gc

import (
	"context"
	"fmt"
	"strings"
	"time"
)

type gcFootprintAcc struct {
	project   ScopeFootprint
	eval      ScopeFootprint
	tmp       ScopeFootprint
	evalRoots []string
}

func (a *gcFootprintAcc) scopePtr(scope string) *ScopeFootprint {
	switch scope {
	case ScopeProject:
		return &a.project
	case ScopeEval:
		return &a.eval
	case ScopeTmp:
		return &a.tmp
	default:
		return nil
	}
}

func (s *gcRunState) addUnlabeled(scope, p string, isDir bool, bytes int64, files int) {
	s.rep.UnlabeledBytes += bytes
	s.rep.Unlabeled = append(s.rep.Unlabeled, UnlabeledEntry{
		Scope: scope, Path: p, IsDir: isDir, Bytes: bytes, Files: files,
	})
	if s.footprint != nil {
		if fp := s.footprint.scopePtr(scope); fp != nil {
			fp.UnlabeledCount++
			fp.UnlabeledBytes += bytes
		}
	}
}

func (s *gcRunState) addLabeled(scope string, bytes int64) {
	if s.footprint != nil {
		if fp := s.footprint.scopePtr(scope); fp != nil {
			fp.LabeledCount++
			fp.LabeledBytes += bytes
		}
	}
}

func (s *gcRunState) addPinned(scope string, bytes int64) {
	s.rep.KeptEntries++
	if s.footprint != nil {
		if fp := s.footprint.scopePtr(scope); fp != nil {
			fp.PinnedCount++
			fp.PinnedBytes += bytes
		}
	}
}

func (s *gcRunState) addReclaimable(scope string, bytes int64) {
	if s.footprint != nil {
		if fp := s.footprint.scopePtr(scope); fp != nil {
			fp.ReclaimableCount++
			fp.ReclaimableBytes += bytes
		}
	}
}

// ScopeFootprint summarizes disk usage across labeled, reclaimable, pinned, and unlabeled items.
type ScopeFootprint struct {
	LabeledCount     int   `json:"labeled_count"`
	LabeledBytes     int64 `json:"labeled_bytes"`
	ReclaimableCount int   `json:"reclaimable_count"`
	ReclaimableBytes int64 `json:"reclaimable_bytes"`
	PinnedCount      int   `json:"pinned_count"`
	PinnedBytes      int64 `json:"pinned_bytes"`
	UnlabeledCount   int   `json:"unlabeled_count"`
	UnlabeledBytes   int64 `json:"unlabeled_bytes"`
}

// StatusReport is the read-only configuration, state, and disk-footprint report.
type StatusReport struct {
	Enabled           bool             `json:"enabled"`
	KillSwitch        string           `json:"kill_switch,omitempty"`
	ConfigPath        string           `json:"config_path"`
	Config            Config           `json:"config"`
	ConfigErr         string           `json:"config_err,omitempty"`
	HasState          bool             `json:"has_state"`
	State             State            `json:"state,omitempty"`
	StateErr          string           `json:"state_err,omitempty"`
	RepoRoot          string           `json:"repo_root,omitempty"`
	EvalRoots         []string         `json:"eval_roots,omitempty"`
	ProjectSkipped    bool             `json:"project_skipped,omitempty"`
	ProjectSkipReason string           `json:"project_skip_reason,omitempty"`
	Project           ScopeFootprint   `json:"project"`
	Eval              ScopeFootprint   `json:"eval"`
	Tmp               ScopeFootprint   `json:"tmp"`
	DBBytes           int64            `json:"db_bytes"`
	TotalLabeled      int64            `json:"total_labeled_bytes"`
	TotalReclaim      int64            `json:"total_reclaimable_bytes"`
	TotalUnlabeled    int64            `json:"total_unlabeled_bytes"`
	UnlabeledItems    []UnlabeledEntry `json:"unlabeled_items,omitempty"`
	Errors            []string         `json:"errors,omitempty"`
}

// Status inspects GC config, state, kill switches, and disk footprint strictly read-only.
func Status(home, repoRoot string, evalHomes []string, now time.Time) StatusReport {
	return gcStatus(home, repoRoot, evalHomes, "", now)
}

func gcStatus(home, repoRoot string, evalHomes []string, tmpDir string, now time.Time) StatusReport {
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}
	rep := StatusReport{
		ConfigPath: ConfigPath(home),
		Config:     DefaultConfig(),
		RepoRoot:   repoRoot,
	}
	gcPopulateStatusConfig(home, repoRoot, &rep)
	gcPopulateStatusFootprint(home, repoRoot, evalHomes, tmpDir, now, &rep)
	return rep
}

func gcPopulateStatusConfig(home, repoRoot string, rep *StatusReport) {
	if strings.TrimSpace(home) == "" {
		rep.ConfigErr = "gc home required"
		rep.Errors = append(rep.Errors, rep.ConfigErr)
		return
	}
	cfg, found, err := LoadConfig(home)
	if err != nil {
		rep.ConfigErr = gcShortLine(err.Error())
		rep.Errors = append(rep.Errors, rep.ConfigErr)
	} else if found {
		rep.Config = cfg
	}
	rep.KillSwitch = KillSwitchReason(home, repoRoot)
	rep.Enabled = rep.Config.Enabled && rep.KillSwitch == "" && rep.ConfigErr == ""
	st, hasState, serr := LoadState(home)
	if serr != nil {
		rep.StateErr = gcShortLine(serr.Error())
		rep.Errors = append(rep.Errors, rep.StateErr)
	} else if hasState {
		rep.HasState = true
		rep.State = st
	}
}

func gcPopulateStatusFootprint(home, repoRoot string, evalHomes []string, tmpDir string, now time.Time, rep *StatusReport) {
	if strings.TrimSpace(home) == "" {
		return
	}
	grace, err := gcParseSpan(rep.Config.GraceWindow)
	if err != nil {
		grace, _ = gcParseSpan(DefaultGraceWindow)
	}
	acc := &gcFootprintAcc{}
	s := &gcRunState{
		opts: Options{
			Home:      home,
			RepoRoot:  repoRoot,
			EvalHomes: evalHomes,
			DryRun:    true,
			TmpDir:    tmpDir,
		},
		cfg:          rep.Config,
		grace:        grace,
		keepEvalRuns: rep.Config.KeepEvalRuns,
		now:          now,
		activeConvID: gcActiveConvID(""),
		rep:          Report{DryRun: true},
		footprint:    acc,
	}
	gcExecuteScopes(context.Background(), s, []string{ScopeProject, ScopeEval, ScopeDB, ScopeTmp})
	rep.Project = acc.project
	rep.Eval = acc.eval
	rep.Tmp = acc.tmp
	rep.EvalRoots = acc.evalRoots
	rep.ProjectSkipped = s.rep.ProjectSkipped
	rep.ProjectSkipReason = s.rep.ProjectSkipReason
	for _, db := range s.rep.DBReports {
		rep.DBBytes += db.BeforeBytes
	}
	rep.TotalLabeled = rep.Project.LabeledBytes + rep.Eval.LabeledBytes + rep.Tmp.LabeledBytes
	rep.TotalReclaim = rep.Project.ReclaimableBytes + rep.Eval.ReclaimableBytes + rep.Tmp.ReclaimableBytes
	rep.TotalUnlabeled = rep.Project.UnlabeledBytes + rep.Eval.UnlabeledBytes + rep.Tmp.UnlabeledBytes
	rep.UnlabeledItems = s.rep.Unlabeled
	rep.Errors = append(rep.Errors, s.rep.Errors...)
}

// StatusLine returns a compact one-line summary for `fyr status`.
func StatusLine(home, repoRoot string, now time.Time) string {
	rep := Status(home, repoRoot, nil, now)
	if rep.ConfigErr != "" {
		return fmt.Sprintf("config error (%s; run fyr gc off or on)", gcSanitizeASCII(rep.ConfigErr))
	}
	fp := gcStatusFootprintSummary(rep)
	if rep.KillSwitch != "" {
		return fmt.Sprintf("off (kill switch: %s; %s)", gcSanitizeASCII(rep.KillSwitch), fp)
	}
	last := gcStatusLastRunSummary(rep)
	if !rep.Config.Enabled {
		return fmt.Sprintf("off (%s; %s)", last, fp)
	}
	return fmt.Sprintf("on (grace %s, keep %d eval; %s; %s)",
		rep.Config.GraceWindow, rep.Config.KeepEvalRuns, last, fp)
}

func gcStatusFootprintSummary(rep StatusReport) string {
	base := fmt.Sprintf("%s labeled (%s reclaimable), %s unlabeled",
		gcHumanBytes(rep.TotalLabeled), gcHumanBytes(rep.TotalReclaim), gcHumanBytes(rep.TotalUnlabeled))
	if rep.TotalUnlabeled > 0 {
		return base + " (run fyr gc adopt)"
	}
	return base
}

func gcStatusLastRunSummary(rep StatusReport) string {
	if !rep.HasState || rep.State.LastRun.IsZero() {
		return "last run never"
	}
	base := "last run " + rep.State.LastRun.UTC().Format("2006-01-02")
	if rep.State.LastError != "" {
		return base + ", error"
	}
	return base
}
