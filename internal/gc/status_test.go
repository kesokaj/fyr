package gc

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/harness"
	"github.com/kesokaj/fyr/internal/trail"
)

func TestGCStatusAndFormatting(t *testing.T) {
	t.Setenv(EnvNoAutoGC, "")
	t.Setenv("TMPDIR", t.TempDir())
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)

	t.Run("accurate labeled, reclaimable, pinned, unlabeled, and DB bytes across scopes", func(t *testing.T) {
		home := t.TempDir()
		repo := t.TempDir()
		tmpDir := t.TempDir()
		oldTS := now.Add(-10 * 24 * time.Hour)
		freshTS := now.Add(-time.Hour)

		// Project: 100 B reclaimable (expired), 40 B labeled not expired, 25 B pinned, 70 B unlabeled.
		gcTestWriteFile(t, filepath.Join(repo, ".agents", "scratch", "plan-exp.md"), strings.Repeat("a", 100), oldTS)
		gcMust(t, MarkFile(repo, "plan-exp.md", ManifestEntry{Producer: "test", CreatedAt: oldTS.Format(time.RFC3339), TTL: TTLDraft}))

		gcTestWriteFile(t, filepath.Join(repo, ".agents", "scratch", "plan-fresh.md"), strings.Repeat("b", 40), freshTS)
		gcMust(t, MarkFile(repo, "plan-fresh.md", ManifestEntry{Producer: "test", CreatedAt: freshTS.Format(time.RFC3339), TTL: TTLDraft}))

		gcTestWriteFile(t, filepath.Join(repo, ".agents", "scratch", "plan-pin.md"), strings.Repeat("c", 25), oldTS)
		gcMust(t, MarkFile(repo, "plan-pin.md", ManifestEntry{Producer: "test", CreatedAt: oldTS.Format(time.RFC3339), TTL: TTLDraft, Keep: true}))

		gcTestWriteFile(t, filepath.Join(repo, ".agents", "scratch", "drawio-research", "sketch.svg"), strings.Repeat("d", 70), oldTS)

		// Eval: 4 runs (each 50 B data + marker), keep 3 => 1 reclaimable!
		evalBase := filepath.Join(home, harness.StateDir, "dev", "fyr-eval", harness.StateDir, "eval", "fyr")
		var evalTotal int64
		var oldestRunBytes int64
		for i, stamp := range []string{"2026-12-01-100000", "2026-12-02-100000", "2026-12-03-100000", "2026-12-04-100000"} {
			ts := now.Add(-time.Duration(14-i) * 24 * time.Hour)
			rDir := filepath.Join(evalBase, stamp)
			gcTestWriteFile(t, filepath.Join(rDir, "r1", "1", "log.txt"), strings.Repeat("e", 50), ts)
			gcMust(t, os.Chtimes(filepath.Join(rDir, "r1", "1"), ts, ts))
			gcMust(t, os.Chtimes(filepath.Join(rDir, "r1"), ts, ts))
			gcTestWriteDirMarker(t, rDir, DirMarker{Version: 1, Mode: ModeDir, Producer: "eval", CreatedAt: ts.Format(time.RFC3339), TTL: TTLEval}, ts)
			fi, err := os.Lstat(DirMarkerPath(rDir))
			gcMust(t, err)
			sz := 50 + fi.Size()
			evalTotal += sz
			if i == 0 {
				oldestRunBytes = sz
			}
		}

		// DB bytes: 30 B brain.db + 20 B search.db.
		gcTestWriteFile(t, filepath.Join(home, harness.StateDir, "brain.db"), strings.Repeat("x", 30), now)
		gcTestWriteFile(t, filepath.Join(repo, ".agents", "scratch", "search.db"), strings.Repeat("y", 20), now)

		// Tmp: 15 B labeled expired (plus marker).
		tmpEntry := filepath.Join(tmpDir, "fyr-isolate-bin-status")
		gcTestWriteFile(t, filepath.Join(tmpEntry, "fyr"), strings.Repeat("t", 15), oldTS)
		gcTestWriteDirMarker(t, tmpEntry, DirMarker{Version: 1, Mode: ModeDir, Producer: "tmp", CreatedAt: oldTS.Format(time.RFC3339), TTL: TTLTmp}, oldTS)
		tmpMarkerInfo, err := os.Lstat(DirMarkerPath(tmpEntry))
		gcMust(t, err)
		tmpBytes := 15 + tmpMarkerInfo.Size()

		rep := gcStatus(home, repo, nil, tmpDir, now)
		if !rep.Enabled {
			t.Fatalf("Status Enabled=false, want true (ConfigErr=%q Kill=%q)", rep.ConfigErr, rep.KillSwitch)
		}
		if rep.Project.LabeledBytes != 165 || rep.Project.ReclaimableBytes != 100 || rep.Project.PinnedBytes != 25 || rep.Project.UnlabeledBytes != 70 {
			t.Fatalf("Project footprint = %+v", rep.Project)
		}
		if rep.Eval.LabeledBytes != evalTotal || rep.Eval.ReclaimableBytes != oldestRunBytes {
			t.Fatalf("Eval footprint = %+v, want labeled=%d reclaim=%d", rep.Eval, evalTotal, oldestRunBytes)
		}
		if rep.Tmp.LabeledBytes != tmpBytes || rep.Tmp.ReclaimableBytes != tmpBytes {
			t.Fatalf("Tmp footprint = %+v, want %d", rep.Tmp, tmpBytes)
		}
		if rep.DBBytes != 50 {
			t.Fatalf("DBBytes = %d, want 50", rep.DBBytes)
		}
		if rep.TotalLabeled != 165+evalTotal+tmpBytes || rep.TotalReclaim != 100+oldestRunBytes+tmpBytes || rep.TotalUnlabeled != 70 {
			t.Fatalf("Totals = (%d, %d, %d)", rep.TotalLabeled, rep.TotalReclaim, rep.TotalUnlabeled)
		}

		// Status must NOT create gc/.
		if _, err := os.Lstat(Dir(home)); !os.IsNotExist(err) {
			t.Fatalf("Status created %s", Dir(home))
		}

		formatted := FormatStatus(rep)
		for _, want := range []string{"gc: on", "project:", "eval:", "tmp:", "unlabeled", "drawio-research"} {
			if !strings.Contains(formatted, want) {
				t.Errorf("FormatStatus missing %q:\n%s", want, formatted)
			}
		}

		// Public Status and StatusLine.
		pubRep := Status(home, repo, nil, now)
		if pubRep.Project.LabeledBytes != 165 || pubRep.Project.UnlabeledBytes != 70 {
			t.Fatalf("public Status Project = %+v", pubRep.Project)
		}
		line := StatusLine(home, repo, now)
		if !strings.HasPrefix(line, "on ") || !strings.Contains(line, "unlabeled") || !strings.Contains(line, "reclaimable") {
			t.Fatalf("StatusLine = %q", line)
		}
	})

	t.Run("corrupt config and kill switch status reporting and FormatReport", func(t *testing.T) {
		home := t.TempDir()
		repo := t.TempDir()
		gcTestWriteFile(t, ConfigPath(home), "{bad", now)

		rep := Status(home, repo, nil, now)
		if rep.Enabled || rep.ConfigErr == "" {
			t.Fatalf("Status with corrupt gc.json = %+v", rep)
		}
		if line := StatusLine(home, repo, now); !strings.HasPrefix(line, "config error") {
			t.Fatalf("StatusLine(corrupt) = %q", line)
		}

		// Kill switch disables auto-GC in Status / StatusLine.
		gcMust(t, SaveConfig(home, DefaultConfig()))
		gcTestWriteFile(t, ProjectKillSwitchPath(repo), "1", now)
		rep2 := Status(home, repo, nil, now)
		if rep2.Enabled || rep2.KillSwitch == "" {
			t.Fatalf("Status with kill switch = %+v", rep2)
		}
		if line := StatusLine(home, repo, now); !strings.HasPrefix(line, "off (kill switch") {
			t.Fatalf("StatusLine(kill switch) = %q", line)
		}

		// FormatReport on dry-run with unlabeled notice.
		dryRep, err := Run(context.Background(), Options{
			Home: home, RepoRoot: repo, Scopes: []string{ScopeProject}, DryRun: true, Now: func() time.Time { return now },
		})
		gcMust(t, err)
		_ = FormatReport(dryRep)
		txt := FormatReport(Report{
			DryRun:         true,
			DeletedFiles:   2,
			ReclaimedBytes: 2048,
			UnlabeledBytes: 4096,
			Unlabeled:      []UnlabeledEntry{{Scope: ScopeProject, Path: "drawio-research", IsDir: true, Bytes: 4096, Files: 3}},
			DBReports:      []DBCompactReport{{Path: "search.db", BeforeBytes: 200, AfterBytes: 100, ReclaimedBytes: 100}},
		})
		if !strings.Contains(txt, "dry-run") || !strings.Contains(txt, "drawio-research") || !strings.Contains(txt, "unlabeled") || !strings.Contains(txt, "search.db") {
			t.Fatalf("FormatReport unexpected:\n%s", txt)
		}
		if skipTxt := FormatReport(Report{Skipped: true, SkipReason: "gc.lock held"}); !strings.Contains(skipTxt, "skipped (gc.lock held)") {
			t.Fatalf("FormatReport(skipped) = %q", skipTxt)
		}
	})

	t.Run("M1 and M4: sanitizes untrusted paths/reasons and separates active files from pinned", func(t *testing.T) {
		home := t.TempDir()
		repo := t.TempDir()
		oldTS := now.Add(-10 * 24 * time.Hour)

		// Live PID & active compact-ledger manifest entries must NOT count in Project.PinnedCount/Bytes!
		gcTestWriteFile(t, filepath.Join(repo, ".agents", "scratch", "plan-live.md"), strings.Repeat("p", 50), oldTS)
		gcMust(t, MarkFile(repo, "plan-live.md", ManifestEntry{
			Producer: "agent", CreatedAt: oldTS.Format(time.RFC3339), TTL: "0", OwnerPID: os.Getpid(),
		}))
		ledger := trail.CompactLedgerPath(repo, "conv-status-1")
		gcTestWriteFile(t, ledger, strings.Repeat("c", 40), oldTS)
		gcMust(t, MarkFile(repo, ledger, ManifestEntry{
			Producer: "ckpt", CreatedAt: oldTS.Format(time.RFC3339), TTL: "0", ConvID: "conv-status-1",
		}))
		gcTestWriteFile(t, filepath.Join(repo, ".agents", "scratch", "plan-pin.md"), strings.Repeat("k", 25), oldTS)
		gcMust(t, MarkFile(repo, "plan-pin.md", ManifestEntry{
			Producer: "test", CreatedAt: oldTS.Format(time.RFC3339), TTL: "0", Keep: true,
		}))

		t.Setenv("ANTIGRAVITY_CONVERSATION_ID", "conv-status-1")
		rep := gcStatus(home, repo, nil, t.TempDir(), now)
		if rep.Project.PinnedCount != 1 || rep.Project.PinnedBytes != 25 || rep.Project.LabeledBytes != 115 {
			t.Fatalf("Project footprint misclassified active/live as pinned: %+v", rep.Project)
		}
		if rep.ProjectSkipped {
			t.Fatalf("unexpected ProjectSkipped=true without release.lock")
		}

		// Active release.lock exposes ProjectSkipped/ProjectSkipReason on StatusReport and renders in FormatStatus.
		gcTestWriteFile(t, filepath.Join(repo, ".agents", "scratch", "release.lock"), "busy", now.Add(-5*time.Minute))
		repSkip := gcStatus(home, repo, nil, t.TempDir(), now)
		if !repSkip.ProjectSkipped || repSkip.ProjectSkipReason == "" {
			t.Fatalf("StatusReport with active release.lock = %+v, want ProjectSkipped=true", repSkip)
		}
		if skipOut := FormatStatus(repSkip); !strings.Contains(skipOut, "project:     skipped (") {
			t.Fatalf("FormatStatus missing project skip line:\n%s", skipOut)
		}

		// ANSI / C0 / C1 / bidi control sequences must be stripped by FormatReport/FormatStatus/FormatAdopt.
		evil := "bad\x1b[31m\x07\x9b\u202e\npath"
		for _, out := range []string{
			FormatReport(Report{
				SkipReason:        evil,
				ProjectSkipped:    true,
				ProjectSkipReason: evil,
				Items:             []SweepItem{{Scope: ScopeProject, Path: evil, Action: "deleted", Producer: evil, Bytes: 1}},
				Unlabeled:         []UnlabeledEntry{{Scope: ScopeProject, Path: evil, Bytes: 1}},
				DBReports:         []DBCompactReport{{Path: evil, Skipped: true, SkipReason: evil}},
			}),
			FormatStatus(StatusReport{
				ConfigPath: evil,
				KillSwitch: evil,
				EvalRoots:  []string{evil},
				UnlabeledItems: []UnlabeledEntry{
					{Scope: ScopeProject, Path: evil, Bytes: 1},
				},
			}),
			FormatAdopt(AdoptReport{
				ProjectSkipped:    true,
				ProjectSkipReason: evil,
				Items:             []AdoptItem{{Scope: ScopeProject, Path: evil, Kind: "manifest", Producer: evil, TTL: "7d", Bytes: 1}},
			}),
		} {
			for _, badSeq := range []string{"\x1b", "\x07", "\x9b", "\u202e"} {
				if strings.Contains(out, badSeq) {
					t.Fatalf("unsanitized control/bidi sequence %q in:\n%s", badSeq, out)
				}
			}
		}
	})
}

func TestGCStatusUnknownScopeFootprintNoPanic(t *testing.T) {
	t.Parallel()
	acc := &gcFootprintAcc{}
	s := &gcRunState{footprint: acc}

	for _, scope := range []string{ScopeDB, "unknown", ""} {
		s.addUnlabeled(scope, "item", false, 10, 1)
		s.addLabeled(scope, 20)
		s.addPinned(scope, 30)
		s.addReclaimable(scope, 40)
	}
	if s.rep.UnlabeledBytes != 30 || len(s.rep.Unlabeled) != 3 || s.rep.KeptEntries != 3 {
		t.Fatalf("unexpected rep totals after unknown scopes: %+v", s.rep)
	}
	if acc.project != (ScopeFootprint{}) || acc.eval != (ScopeFootprint{}) || acc.tmp != (ScopeFootprint{}) {
		t.Fatalf("unknown scope mutated known footprints: %+v", acc)
	}

	s.addUnlabeled(ScopeProject, "p", false, 5, 1)
	s.addLabeled(ScopeProject, 15)
	s.addPinned(ScopeProject, 25)
	s.addReclaimable(ScopeProject, 35)
	if acc.project.UnlabeledBytes != 5 || acc.project.LabeledBytes != 15 || acc.project.PinnedBytes != 25 || acc.project.ReclaimableBytes != 35 {
		t.Fatalf("known scope accumulation failed: %+v", acc.project)
	}
}

func TestGCStateOmitZeroJSON(t *testing.T) {
	t.Parallel()
	raw, err := json.Marshal(State{})
	gcMust(t, err)
	if string(raw) != "{}" {
		t.Fatalf("json.Marshal(State{}) = %s, want {}", raw)
	}

	home := t.TempDir()
	t1 := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 12, 16, 11, 0, 0, 0, time.UTC)
	gcMust(t, SaveState(home, State{LastAttempt: t1}))
	data, err := os.ReadFile(StatePath(home))
	gcMust(t, err)
	if !strings.Contains(string(data), `"last_attempt"`) || strings.Contains(string(data), `"last_run"`) {
		t.Fatalf("state.json with zero LastRun = %s, want last_attempt only", data)
	}
	gcMust(t, SaveState(home, State{LastAttempt: t1, LastRun: t2}))
	got, found, err := LoadState(home)
	gcMust(t, err)
	if !found || !got.LastAttempt.Equal(t1) || !got.LastRun.Equal(t2) {
		t.Fatalf("LoadState round-trip = (%+v, %v)", got, found)
	}
}

func TestGCStatusSandboxAndLegacyDevEvalAdoptHint(t *testing.T) {
	t.Setenv(EnvNoAutoGC, "")
	t.Setenv("TMPDIR", t.TempDir())
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	oldTS := now.Add(-10 * 24 * time.Hour)

	t.Run("omits adopt hint when TotalUnlabeled is zero", func(t *testing.T) {
		home := t.TempDir()
		repo := t.TempDir()
		line := StatusLine(home, repo, now)
		if strings.Contains(line, "run fyr gc adopt") {
			t.Fatalf("StatusLine with zero unlabeled should not suggest adopt: %q", line)
		}
	})

	t.Run("surfaces unlabeled sandbox and dev/fyr-eval* totals with adopt hint", func(t *testing.T) {
		home := t.TempDir()
		repo := t.TempDir()

		sbLegacy := filepath.Join(home, harness.StateDir, "sandbox", "old-proj")
		gcTestWriteFile(t, filepath.Join(sbLegacy, "2026-11-01-000000", "w1", "out.log"), strings.Repeat("s", 120), oldTS)

		devLegacy := filepath.Join(home, harness.StateDir, "dev", "fyr-eval-legacy")
		gcTestWriteFile(t, filepath.Join(devLegacy, "trial.log"), strings.Repeat("e", 80), oldTS)

		rep := gcStatus(home, repo, nil, t.TempDir(), now)
		if rep.Eval.UnlabeledBytes != 200 || rep.TotalUnlabeled != 200 || len(rep.UnlabeledItems) != 2 {
			t.Fatalf("StatusReport unlabeled = (eval=%d total=%d items=%+v), want 200 across 2 items",
				rep.Eval.UnlabeledBytes, rep.TotalUnlabeled, rep.UnlabeledItems)
		}

		line := StatusLine(home, repo, now)
		if !strings.Contains(line, "200 B unlabeled") || !strings.Contains(line, "run fyr gc adopt") {
			t.Fatalf("StatusLine = %q, want unlabeled bytes and run fyr gc adopt hint", line)
		}
		formatted := FormatStatus(rep)
		for _, want := range []string{"run fyr gc adopt", sbLegacy, devLegacy} {
			if !strings.Contains(formatted, want) {
				t.Errorf("FormatStatus missing %q:\n%s", want, formatted)
			}
		}
		// Must never delete unlabeled dirs.
		if _, err := os.Lstat(sbLegacy); err != nil {
			t.Fatalf("Status removed unlabeled sandbox dir: %v", err)
		}
		if _, err := os.Lstat(devLegacy); err != nil {
			t.Fatalf("Status removed unlabeled dev/fyr-eval dir: %v", err)
		}
	})
}
