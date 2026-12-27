package state

import (
	"archive/zip"
	"database/sql"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/brain"
	"github.com/kesokaj/fyr/internal/metrics"
	"github.com/kesokaj/fyr/internal/sqliteutil"
)

func initGitRepo(t *testing.T, remoteURL string) string {
	t.Helper()
	dir := t.TempDir()
	for _, args := range [][]string{{"init", "-q"}, {"remote", "add", "origin", remoteURL}} {
		if remoteURL == "" && args[0] == "remote" {
			continue
		}
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	return dir
}

func seedSourceState(t *testing.T) (home, dirAlpha, dirBeta string, tOld, tNew time.Time) {
	t.Helper()
	home = t.TempDir()
	dirAlpha, dirBeta = initGitRepo(t, "git@github.com:org/alpha.git"), initGitRepo(t, "https://github.com/org/beta.git")
	tOld = time.Date(2026, 11, 10, 10, 0, 0, 0, time.UTC)
	tNew = time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	oAOld := brain.Options{Home: home, Dir: dirAlpha, Now: func() time.Time { return tOld }}
	oANew := brain.Options{Home: home, Dir: dirAlpha, Now: func() time.Time { return tNew }}
	oBNew := brain.Options{Home: home, Dir: dirBeta, Now: func() time.Time { return tNew }}
	oGlob := brain.Options{Home: home, Global: true, Now: func() time.Time { return tNew }}
	for _, c := range []struct {
		o  brain.Options
		in brain.AddInput
	}{
		{oAOld, brain.AddInput{Kind: "adr", ID: "ADR-001", Title: "Alpha old ADR", Body: strings.NewReader("Immutable log")}},
		{oANew, brain.AddInput{Kind: "change", Title: "Alpha recent change", Body: strings.NewReader("Implemented Nebula sync")}},
		{oBNew, brain.AddInput{Kind: "bug", ID: "BUG-001", Title: "Beta bug", Body: strings.NewReader("Beta symptom")}},
		{oGlob, brain.AddInput{Kind: "feedback", Title: "Alpha feedback", Project: dirAlpha, Body: strings.NewReader("never skip tests")}},
	} {
		if _, err := brain.Add(c.o, c.in); err != nil {
			t.Fatal(err)
		}
	}
	_, _ = brain.MemoryAdd(oANew, brain.MemoryEntry{Type: "procedural", Name: "alpha-op", Description: "op", Provenance: "operator"}, strings.NewReader("alpha sacred operator rule"))
	_, _ = brain.MemoryAdd(oANew, brain.MemoryEntry{Type: "semantic", Name: "alpha-der", Description: "der", Provenance: "derived"}, strings.NewReader("alpha derived rule"))
	_, _ = brain.ProposeAll(home, dirAlpha, []brain.Proposal{{Title: "Alpha proposal", Body: "tighten lint"}}, tNew)
	for _, tr := range []metrics.TrialInput{
		{Run: "bench/alpha-old/1", Label: "eval=alpha", Status: "pass", StartedAt: tOld, Seconds: 4, Model: "gemini-4-neon-medium", ProjectRoot: dirAlpha, RepoID: "git:github.com/org/alpha"},
		{Run: "bench/alpha-new/1", Label: "eval=alpha", Status: "pass", StartedAt: tNew, Seconds: 5, Model: "gemini-4-neon-high", ProjectRoot: dirAlpha, RepoID: "git:github.com/org/alpha"},
		{Run: "bench/beta-new/1", Label: "eval=beta", Status: "fail", Cause: "check", StartedAt: tNew, Seconds: 6, Model: "gemini-4-neon-low", ProjectRoot: dirBeta, RepoID: "git:github.com/org/beta"},
	} {
		if err := metrics.RecordTrial(home, tr); err != nil {
			t.Fatal(err)
		}
	}
	_ = metrics.RecordJudgeVerdict(home, metrics.JudgeVerdictRow{
		TS: tNew.UnixMilli(), ProjectRoot: dirAlpha, RepoID: "git:github.com/org/alpha", Target: "work/p5",
		Model: "claude-opus-5-5-high", WorkerModel: "gemini-4-neon-high", WorkerSessionID: "trial:bench/alpha-new/1", CriterionHash: "crit1", Verdict: "PASS",
	})
	return home, dirAlpha, dirBeta, tOld, tNew
}

func TestExportDefaultExcludesMemoryAndWritesAtomic0600Manifest(t *testing.T) {
	t.Parallel()
	srcHome, dirAlpha, _, _, tNew := seedSourceState(t)
	outZip := filepath.Join(t.TempDir(), "default.zip")
	res, err := Export(ExportOptions{Home: srcHome, Dir: dirAlpha, OutPath: outZip, FyrVersion: "v9.6.0-test", Now: func() time.Time { return tNew }})
	if err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Lstat(outZip); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("stat %s: fi=%v err=%v", outZip, fi, err)
	}
	if res.Manifest.FyrVersion != "v9.6.0-test" || res.Manifest.BrainSchema != MaxBrainSchema || res.Manifest.MetricsSchema != MaxMetricsSchema || res.Manifest.IncludeMemory {
		t.Errorf("unexpected manifest: %+v", res.Manifest)
	}
	for _, forbidden := range []string{"memory", "feedback", "proposal"} {
		if slices.Contains(res.Manifest.RecordClasses, forbidden) {
			t.Errorf("leaked class %q in %v", forbidden, res.Manifest.RecordClasses)
		}
	}
	if res.Manifest.Counts.BrainRecords != 3 || len(res.Manifest.SHA256[BrainRecordsEntry]) != 64 || len(res.Manifest.SHA256[MetricsSanitizedEntry]) != 64 {
		t.Errorf("unexpected counts/sha256: %+v", res.Manifest)
	}
	zr, err := zip.OpenReader(outZip)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	if len(zr.File) != 3 {
		t.Fatalf("zip entries = %d, want 3", len(zr.File))
	}
}

func TestRoundTripIncludeMemoryDryRunIdempotencyAndOperatorGuard(t *testing.T) {
	t.Parallel()
	srcHome, dirAlpha, _, _, tNew := seedSourceState(t)
	bundle := filepath.Join(t.TempDir(), "with-mem.zip")
	if expRes, err := Export(ExportOptions{Home: srcHome, Dir: dirAlpha, IncludeMemory: true, OutPath: bundle, FyrVersion: "v9.6.0", Now: func() time.Time { return tNew }}); err != nil || !expRes.Manifest.IncludeMemory || expRes.Manifest.Counts.BrainRecords != 7 {
		t.Fatalf("Export --include-memory = %+v, %v", expRes, err)
	}
	dstHome, dstAlpha := t.TempDir(), initGitRepo(t, "https://github.com/org/alpha.git")
	if dryRes, err := Import(ImportOptions{Home: dstHome, Dir: dstAlpha, BundlePath: bundle, IncludeMemory: true, DryRun: true}); err != nil || !dryRes.DryRun || dryRes.Insert == 0 || dryRes.Brain.Inserted != 7 {
		t.Fatalf("Import --dry-run = %+v, %v", dryRes, err)
	}
	if entries, err := os.ReadDir(dstHome); err != nil || len(entries) != 0 {
		t.Fatalf("dry-run wrote into dstHome: %v (%v)", entries, err)
	}
	if noMemRes, err := Import(ImportOptions{Home: dstHome, Dir: dstAlpha, BundlePath: bundle}); err != nil || noMemRes.Brain.Inserted != 3 {
		t.Fatalf("Import default = %+v, %v", noMemRes, err)
	}
	if memCards, err := brain.MemoryShow(brain.Options{Home: dstHome, Dir: dstAlpha}); err != nil || memCards != "" {
		t.Fatalf("memory leaked without --include-memory: %q (%v)", memCards, err)
	}
	oDst := brain.Options{Home: dstHome, Dir: dstAlpha, Now: func() time.Time { return tNew.Add(-24 * time.Hour) }}
	_, _ = brain.MemoryAdd(oDst, brain.MemoryEntry{Type: "semantic", Name: "alpha-der", Description: "pinned", Provenance: "operator"}, strings.NewReader("sacred dst operator body"))
	if withMemRes, err := Import(ImportOptions{Home: dstHome, Dir: dstAlpha, BundlePath: bundle, IncludeMemory: true}); err != nil || withMemRes.OperatorPreserved != 1 || withMemRes.Conflict != 1 || withMemRes.Brain.Inserted != 3 {
		t.Fatalf("Import --include-memory = %+v, %v", withMemRes, err)
	}
	if gotPinned, _, err := brain.Get(oDst, []string{"MEMORY-alpha-der"}); err != nil || gotPinned[0].Provenance != "operator" || !strings.Contains(gotPinned[0].Body, "sacred dst operator body") {
		t.Fatalf("operator provenance overwritten: %+v (%v)", gotPinned, err)
	}
	if hits, err := brain.Search(oDst, []string{"nebula"}, "", 10); err != nil || len(hits) != 1 {
		t.Fatalf("records_fts search = %+v (%v)", hits, err)
	}
	if idemRes, err := Import(ImportOptions{Home: dstHome, Dir: dstAlpha, BundlePath: bundle, IncludeMemory: true}); err != nil || idemRes.Insert != 0 || idemRes.Updated != 0 {
		t.Fatalf("re-import not idempotent: %+v (%v)", idemRes, err)
	}
}

func TestRepoCurrentSinceSymlinkAndEmptyManifest(t *testing.T) {
	t.Parallel()
	srcHome, dirAlpha, _, _, tNew := seedSourceState(t)
	expFiltered, err := Export(ExportOptions{
		Home: srcHome, Dir: dirAlpha, Repo: "current",
		Since: time.Date(2026, 11, 15, 0, 0, 0, 0, time.UTC), OutPath: filepath.Join(t.TempDir(), "alpha-since.zip"), Now: func() time.Time { return tNew },
	})
	if err != nil || expFiltered.Manifest.Counts.BrainRecords != 1 || expFiltered.Manifest.Counts.Trials != 1 || !slices.Equal(expFiltered.Manifest.RepoIDs, []string{"git:github.com/org/alpha"}) {
		t.Fatalf("filtered export = %+v (%v)", expFiltered.Manifest, err)
	}
	allZip := filepath.Join(t.TempDir(), "all.zip")
	if _, err := Export(ExportOptions{Home: srcHome, Dir: dirAlpha, OutPath: allZip}); err != nil {
		t.Fatal(err)
	}
	dstBeta := initGitRepo(t, "git@github.com:org/beta.git")
	if impBeta, err := Import(ImportOptions{Home: t.TempDir(), Dir: dstBeta, BundlePath: allZip, Repo: "current"}); err != nil || impBeta.Brain.Inserted != 1 || impBeta.Metrics.Sessions != 1 || impBeta.Metrics.Trials != 1 || impBeta.Metrics.JudgeVerdicts != 0 {
		t.Fatalf("Import --repo current (beta) = %+v, %v", impBeta, err)
	}
	victim, linkOut := filepath.Join(t.TempDir(), "victim.txt"), filepath.Join(t.TempDir(), "link.zip")
	if err := os.WriteFile(victim, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(victim, linkOut); err != nil {
		t.Fatal(err)
	}
	if _, err := Export(ExportOptions{Home: srcHome, OutPath: linkOut}); err == nil {
		t.Fatal("Export followed symlink OutPath")
	}
	emptyRes, err := Export(ExportOptions{Home: t.TempDir(), OutPath: filepath.Join(t.TempDir(), "empty.zip")})
	if err != nil {
		t.Fatal(err)
	}
	rawM, err := json.Marshal(emptyRes.Manifest)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawM), ":null") {
		t.Errorf("null slices in manifest: %s", string(rawM))
	}
}

func TestV910MetricsV14AndStateRoundTrip(t *testing.T) {
	t.Parallel()
	srcHome, dirAlpha, _, tNow := seedV14MetricsSource(t)
	bundle := filepath.Join(t.TempDir(), "v14-state.zip")
	expRes, err := Export(ExportOptions{
		Home: srcHome, Dir: dirAlpha, OutPath: bundle,
		FyrVersion: "v9.10.0-test", Now: func() time.Time { return tNow },
	})
	if err != nil {
		t.Fatalf("Export v14: %v", err)
	}
	m := expRes.Manifest
	if m.MetricsSchema != 17 || m.Counts.OrchestrationRuns != 2 || m.Counts.BackgroundRuns != 1 || m.Counts.TurnVets != 1 || m.Counts.Trials != 1 || m.Counts.JudgeVerdicts != 2 {
		t.Fatalf("unexpected v17 manifest: %+v", m)
	}
	if !slices.Contains(m.RepoIDs, "git:github.com/org/alpha") || !slices.Contains(m.RepoIDs, "git:github.com/org/beta") {
		t.Fatalf("manifest RepoIDs missing orchestration repos: %v", m.RepoIDs)
	}
	rawMetrics, _, _ := readZipEntry(t, bundle, MetricsSanitizedEntry)
	if strings.Contains(string(rawMetrics), dirAlpha) || strings.Contains(strings.ReplaceAll(string(rawMetrics), `"project_root":""`, ""), "project_root") {
		t.Fatalf("metrics_sanitized.ndjson leaked host project_root:\n%s", string(rawMetrics))
	}

	assertV14ImportAndIdempotency(t, bundle, tNow)
	assertLegacyCompatAndV18Refusal(t)
}

func seedV14MetricsSource(t *testing.T) (home, dirAlpha, dirBeta string, tNow time.Time) {
	t.Helper()
	home = t.TempDir()
	dirAlpha = initGitRepo(t, "git@github.com:org/alpha.git")
	dirBeta = initGitRepo(t, "https://github.com/org/beta.git")
	tNow = time.Date(2026, 11, 22, 18, 0, 0, 0, time.UTC)

	if err := metrics.RecordBackgroundRun(home, metrics.BackgroundRunRow{
		TS: tNow.Add(-time.Hour).UnixMilli(), Kind: "auto", Outcome: "halted",
		HaltReason: "BUDGET_FLOOR", DurationMS: 800, ProjectsChecked: 2,
		KickoffBytes: 3200, EvidenceDropped: 1, DraftsInvalid: 1, EvalSessionsSaved: 4, DupShortCircuits: 2,
	}); err != nil {
		t.Fatal(err)
	}
	skillLoaded := 1
	if err := metrics.RecordTrial(home, metrics.TrialInput{
		Run: "ab/golang/1", Label: "eval=ab", Status: "pass", StartedAt: tNow.Add(-30 * time.Minute),
		Seconds: 9, Model: "gemini-4-neon-high", PolicyModel: "gemini-4-neon-xhigh",
		ProjectRoot: dirAlpha, RepoID: "git:github.com/org/alpha",
		Skill: "golang", Arm: "treatment", Tokens: 12450, Defects: 1, SkillLoaded: &skillLoaded,
	}); err != nil {
		t.Fatal(err)
	}
	if err := metrics.RecordOrchestrationRun(home, metrics.OrchestrationRunRow{
		ID: "orch-alpha-1", TS: tNow.Add(-20 * time.Minute).Format(time.RFC3339),
		Kind: "relay", ProjectRoot: dirAlpha, RepoID: "git:github.com/org/alpha",
		Status: "HALTED", HaltCode: "ZERO_PROGRESS", Units: 3, DefectRounds: 2,
		Passed: 2, Failed: 1, DurationMS: 31000,
		WorkerModel: "gemini-4-neon-high", JudgeModel: "claude-opus-5-5-high", Verdict: "FAIL",
	}); err != nil {
		t.Fatal(err)
	}
	if err := metrics.RecordOrchestrationRun(home, metrics.OrchestrationRunRow{
		ID: "orch-beta-1", TS: tNow.Add(-10 * time.Minute).Format(time.RFC3339),
		Kind: "swarm", ProjectRoot: dirBeta, RepoID: "git:github.com/org/beta",
		Status: "COMPLETE", Units: 2, Passed: 2, DurationMS: 19000,
		WorkerModel: "gemini-4-neon-medium", JudgeModel: "claude-sonnet-4-6", Verdict: "PASS",
	}); err != nil {
		t.Fatal(err)
	}
	ms, err := metrics.Open(metrics.Path(home))
	if err != nil {
		t.Fatal(err)
	}
	defer ms.Close()
	if _, err := metrics.ImportSanitizedState(ms, metrics.SanitizedMetricsExport{
		Schema: 17,
		TurnVets: []metrics.SanitizedTurnVet{{
			RepoID: "git:github.com/org/alpha", ConversationID: "conv-v14", TurnNum: 1,
			Intent: "FEATURE", Gate: "PROCEED", Score: 92, SuggestedSkills: "fyr-feature,golang",
			CreatedAt: tNow.Add(-15 * time.Minute).UnixMilli(),
		}},
		JudgeVerdicts: []metrics.JudgeVerdictRow{
			{
				TS: tNow.Add(-12 * time.Minute).UnixMilli(), RepoID: "git:github.com/org/alpha",
				Target: "work/v17-sem", Model: "claude-opus-5-5-high", WorkerModel: "gemini-4-neon-high",
				CriterionHash: "h-v17-sem", Verdict: "FAIL", FailureCause: metrics.FailureCauseSemantic, RowKind: "single",
			},
			{
				TS: tNow.Add(-11 * time.Minute).UnixMilli(), RepoID: "git:github.com/org/alpha",
				Target: "work/v17-err", Model: "claude-opus-5-5-high", WorkerModel: "gemini-4-neon-high",
				CriterionHash: "h-v17-err", Verdict: "ERROR", RowKind: "single",
			},
		},
	}, false); err != nil {
		t.Fatal(err)
	}
	return home, dirAlpha, dirBeta, tNow
}

func assertV14ImportAndIdempotency(t *testing.T, bundle string, tNow time.Time) {
	t.Helper()
	dstHome := t.TempDir()
	dryRes, err := Import(ImportOptions{Home: dstHome, BundlePath: bundle, DryRun: true})
	if err != nil || !dryRes.DryRun || dryRes.Metrics.OrchestrationRuns != 2 || dryRes.Metrics.BackgroundRuns != 1 || dryRes.Metrics.TurnVets != 1 || dryRes.Metrics.Trials != 1 || dryRes.Metrics.JudgeVerdicts != 2 {
		t.Fatalf("dry-run v14 import = %+v, err=%v", dryRes, err)
	}
	if entries, rerr := os.ReadDir(dstHome); rerr != nil || len(entries) != 0 {
		t.Fatalf("dry-run wrote to dstHome: %v (%v)", entries, rerr)
	}
	liveRes, err := Import(ImportOptions{Home: dstHome, BundlePath: bundle})
	if err != nil || liveRes.Metrics != dryRes.Metrics {
		t.Fatalf("live v14 import = %+v, err=%v; want metrics %+v", liveRes, err, dryRes.Metrics)
	}
	idemRes, err := Import(ImportOptions{Home: dstHome, BundlePath: bundle})
	if err != nil || idemRes.Insert != 0 || idemRes.Updated != 0 {
		t.Fatalf("v14 re-import not idempotent: %+v, err=%v", idemRes, err)
	}
	ms, err := metrics.Open(metrics.Path(dstHome))
	if err != nil {
		t.Fatal(err)
	}
	defer ms.Close()
	exp, err := metrics.ExportSanitizedState(ms, "", time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if len(exp.BackgroundRuns) != 1 || exp.BackgroundRuns[0].HaltReason != "BUDGET_FLOOR" ||
		exp.BackgroundRuns[0].KickoffBytes != 3200 || exp.BackgroundRuns[0].EvidenceDropped != 1 ||
		exp.BackgroundRuns[0].DraftsInvalid != 1 || exp.BackgroundRuns[0].EvalSessionsSaved != 4 ||
		exp.BackgroundRuns[0].DupShortCircuits != 2 {
		t.Fatalf("round-trip BackgroundRuns = %+v", exp.BackgroundRuns)
	}
	if len(exp.TurnVets) != 1 || exp.TurnVets[0].SuggestedSkills != "fyr-feature,golang" {
		t.Fatalf("round-trip TurnVets = %+v", exp.TurnVets)
	}
	if len(exp.Trials) != 1 || exp.Trials[0].Skill != "golang" || exp.Trials[0].Arm != "treatment" ||
		exp.Trials[0].Tokens != 12450 || exp.Trials[0].Defects != 1 ||
		exp.Trials[0].SkillLoaded == nil || *exp.Trials[0].SkillLoaded != 1 {
		t.Fatalf("round-trip Trials = %+v", exp.Trials)
	}
	if len(exp.OrchestrationRuns) != 2 || exp.OrchestrationRuns[0].ID != "orch-alpha-1" || exp.OrchestrationRuns[0].HaltCode != "ZERO_PROGRESS" || exp.OrchestrationRuns[0].DefectRounds != 2 || exp.OrchestrationRuns[0].ProjectRoot != "" {
		t.Fatalf("round-trip OrchestrationRuns = %+v", exp.OrchestrationRuns)
	}
	if len(exp.JudgeVerdicts) != 2 {
		t.Fatalf("round-trip JudgeVerdicts = %+v, want 2", exp.JudgeVerdicts)
	}
	verdictCauses := map[string]string{}
	for _, jv := range exp.JudgeVerdicts {
		verdictCauses[jv.Target] = jv.FailureCause
	}
	if verdictCauses["work/v17-sem"] != metrics.FailureCauseSemantic || verdictCauses["work/v17-err"] != metrics.FailureCauseSchemaTransport {
		t.Fatalf("round-trip JudgeVerdicts failure_cause = %+v", verdictCauses)
	}
	// Repo-filtered import keeps only beta's orchestration run.
	betaHome := t.TempDir()
	betaRes, err := Import(ImportOptions{Home: betaHome, BundlePath: bundle, Repo: "git:github.com/org/beta"})
	if err != nil || betaRes.Metrics.OrchestrationRuns != 1 || betaRes.Metrics.Trials != 0 || betaRes.Metrics.TurnVets != 0 {
		t.Fatalf("repo-filtered v14 import = %+v, err=%v", betaRes, err)
	}
	_ = tNow
}

func assertLegacyCompatAndV18Refusal(t *testing.T) {
	t.Helper()
	// Legacy v13 bundle omitting halt_reason, suggested_skills, trials A/B cols, and orchestration_runs.
	v13Metrics := []byte(strings.Join([]string{
		`{"table":"background_runs","row":{"ts":1763553600000,"kind":"auto","outcome":"pass","duration_ms":300,"projects_checked":1,"proposals_written":0,"ratings_written":0,"worker_ran":0,"applied":0}}`,
		`{"table":"turn_vets","row":{"repo_id":"git:github.com/org/legacy","conversation_id":"conv-v13","turn_num":1,"intent":"TASK","gate":"PROCEED","score":85,"created_at":1763553600000}}`,
		`{"table":"trials","row":{"run":"legacy-v13/1","label":"eval=row1","harness":"v9.9.0","status":"pass","cause":"","started_at":1763553600000,"seconds":4,"policy_model":"gemini-4-neon-high"}}`,
	}, "\n") + "\n")
	v13Zip := writeCustomZip(t, []rawZipSpec{
		{name: ManifestEntry, body: validManifestBytes(t, 5, 13, nil, v13Metrics)},
		{name: BrainRecordsEntry},
		{name: MetricsSanitizedEntry, body: v13Metrics},
	})
	v13Home := t.TempDir()
	res, err := Import(ImportOptions{Home: v13Home, BundlePath: v13Zip})
	if err != nil || res.Metrics.BackgroundRuns != 1 || res.Metrics.TurnVets != 1 || res.Metrics.Trials != 1 || res.Metrics.OrchestrationRuns != 0 {
		t.Fatalf("legacy v13 import = %+v, err=%v", res, err)
	}

	// Legacy v14 bundle omitting v15 judge_verdicts panel columns imports cleanly with row_kind='single'.
	v14Metrics := []byte(`{"table":"judge_verdicts","row":{"ts":1763553600000,"repo_id":"git:github.com/org/legacy","target":"work/s1","model":"claude-opus-5-5-high","worker_model":"gemini-4-neon-high","criterion_hash":"h-v14","verdict":"PASS"}}` + "\n")
	v14Zip := writeCustomZip(t, []rawZipSpec{
		{name: ManifestEntry, body: validManifestBytes(t, 5, 14, nil, v14Metrics)},
		{name: BrainRecordsEntry},
		{name: MetricsSanitizedEntry, body: v14Metrics},
	})
	v14Home := t.TempDir()
	res14, err := Import(ImportOptions{Home: v14Home, BundlePath: v14Zip})
	if err != nil || res14.Metrics.JudgeVerdicts != 1 {
		t.Fatalf("legacy v14 import = %+v, err=%v", res14, err)
	}

	// Legacy v15 bundle omitting v16 trials.skill_loaded and background_runs efficiency columns imports cleanly.
	v15Metrics := []byte(strings.Join([]string{
		`{"table":"trials","row":{"run":"legacy-v15/1","label":"eval=row1","harness":"v9.10.0","status":"pass","cause":"","started_at":1763553600000,"seconds":4,"policy_model":"gemini-4-neon-high"}}`,
		`{"table":"background_runs","row":{"ts":1763553601000,"kind":"auto","outcome":"pass","duration_ms":250,"projects_checked":1,"proposals_written":0,"ratings_written":0,"worker_ran":1,"applied":1}}`,
	}, "\n") + "\n")
	v15Zip := writeCustomZip(t, []rawZipSpec{
		{name: ManifestEntry, body: validManifestBytes(t, 6, 15, nil, v15Metrics)},
		{name: BrainRecordsEntry},
		{name: MetricsSanitizedEntry, body: v15Metrics},
	})
	v15Home := t.TempDir()
	res15, err := Import(ImportOptions{Home: v15Home, BundlePath: v15Zip})
	if err != nil || res15.Metrics.Trials != 1 || res15.Metrics.BackgroundRuns != 1 {
		t.Fatalf("legacy v15 import = %+v, err=%v", res15, err)
	}
	if trials := readImportedTrials(t, v15Home); len(trials) != 1 || trials[0].SkillLoaded == nil || *trials[0].SkillLoaded != -1 {
		t.Fatalf("v15 imported trial skill_loaded = %+v, want -1", trials)
	}

	// Legacy v16 bundle omitting v17 judge_verdicts.failure_cause imports cleanly and normalizes ERROR -> schema_transport.
	v16Metrics := []byte(strings.Join([]string{
		`{"table":"judge_verdicts","row":{"ts":1763553602000,"repo_id":"git:github.com/org/legacy","target":"work/v16-fail","model":"claude-opus-5-5-high","worker_model":"gemini-4-neon-high","criterion_hash":"h-v16-f","verdict":"FAIL","row_kind":"single"}}`,
		`{"table":"judge_verdicts","row":{"ts":1763553603000,"repo_id":"git:github.com/org/legacy","target":"work/v16-err","model":"claude-opus-5-5-high","worker_model":"gemini-4-neon-high","criterion_hash":"h-v16-e","verdict":"ERROR","row_kind":"single"}}`,
	}, "\n") + "\n")
	v16Zip := writeCustomZip(t, []rawZipSpec{
		{name: ManifestEntry, body: validManifestBytes(t, 7, 16, nil, v16Metrics)},
		{name: BrainRecordsEntry},
		{name: MetricsSanitizedEntry, body: v16Metrics},
	})
	v16Home := t.TempDir()
	res16, err := Import(ImportOptions{Home: v16Home, BundlePath: v16Zip})
	if err != nil || res16.Metrics.JudgeVerdicts != 2 || res16.Metrics.Inserted != 2 {
		t.Fatalf("legacy v16 import = %+v, err=%v", res16, err)
	}
	res16Again, err := Import(ImportOptions{Home: v16Home, BundlePath: v16Zip})
	if err != nil || res16Again.Metrics.Inserted != 0 || res16Again.Metrics.Skipped != 2 {
		t.Fatalf("legacy v16 re-import = %+v, err=%v", res16Again, err)
	}
	v16MS, err := metrics.Open(metrics.Path(v16Home))
	if err != nil {
		t.Fatal(err)
	}
	defer v16MS.Close()
	v16Rows, err := v16MS.JudgeVerdicts("", time.Time{}, time.Time{})
	if err != nil || len(v16Rows) != 2 {
		t.Fatalf("v16 imported JudgeVerdicts = (%+v, %v)", v16Rows, err)
	}
	v16Causes := map[string]string{}
	for _, r := range v16Rows {
		v16Causes[r.Target] = r.FailureCause
	}
	if v16Causes["work/v16-fail"] != "" || v16Causes["work/v16-err"] != metrics.FailureCauseSchemaTransport {
		t.Fatalf("v16 imported failure_cause = %+v", v16Causes)
	}

	// Future v18 bundle must be refused BEFORE touching target home or opening SQLite.
	v18Zip := writeCustomZip(t, []rawZipSpec{
		{name: ManifestEntry, body: validManifestBytes(t, 6, 18, nil, nil)},
		{name: BrainRecordsEntry},
		{name: MetricsSanitizedEntry},
	})
	assertRejectedNoDBTouch(t, v18Zip, "unsupported metrics_schema 18")
}

func TestMaxMetricsSchemaMatchesMetrics(t *testing.T) {
	t.Parallel()
	if got, want := MaxMetricsSchema, metrics.SchemaVersion(); got != want {
		t.Fatalf("MaxMetricsSchema = %d, want metrics.SchemaVersion() = %d (bump internal/state/manifest.go)", got, want)
	}
}

func execSQLiteTrigger(t *testing.T, dbPath, ddl string) {
	t.Helper()
	db, err := sql.Open("sqlite", sqliteutil.DSN(dbPath))
	if err != nil {
		t.Fatalf("sql.Open(%s): %v", dbPath, err)
	}
	defer db.Close()
	if _, err := db.Exec(ddl); err != nil {
		t.Fatalf("exec %q on %s: %v", ddl, dbPath, err)
	}
}

func TestImportMetricsPrevalidationLeavesBrainUntouched(t *testing.T) {
	t.Parallel()
	srcHome, dirAlpha, _, _, tNew := seedSourceState(t)
	bundle := filepath.Join(t.TempDir(), "valid.zip")
	if _, err := Export(ExportOptions{
		Home: srcHome, Dir: dirAlpha, IncludeMemory: true, OutPath: bundle, Now: func() time.Time { return tNew },
	}); err != nil {
		t.Fatal(err)
	}

	// 1. Incompatible metrics payload schema in applyStateStores must fail BEFORE opening brain.db.
	dstIncompat := t.TempDir()
	dstAlpha := initGitRepo(t, "https://github.com/org/alpha.git")
	recs := []brain.Record{{
		Scope: dirAlpha, RepoID: "git:github.com/org/alpha", ID: "ADR-001", Kind: "adr",
		Status: "accepted", Date: "2026-11-20", Title: "Should not be written", Body: "body",
		Updated: tNew.Format(time.RFC3339),
	}}
	badMexp := metrics.SanitizedMetricsExport{
		Schema: metrics.SchemaVersion() + 1,
		Sessions: []metrics.SanitizedSession{{
			ID: "sess-future", RepoID: "git:github.com/org/alpha", Vendor: "agy",
		}},
	}
	if _, err := applyStateStores(
		ImportOptions{Home: dstIncompat, Dir: dstAlpha, IncludeMemory: true},
		"", dstAlpha, "git:github.com/org/alpha", recs, brain.SIMStateExport{}, badMexp,
	); err == nil {
		t.Fatal("expected error for incompatible metrics schema in applyStateStores")
	}
	if _, err := os.Lstat(brain.Path(dstIncompat)); !os.IsNotExist(err) {
		t.Fatalf("brain.db was created/touched on incompatible metrics payload: %v", err)
	}

	// 2. Failing metrics write (e.g. corrupt/failing trigger in metrics.db) must fail BEFORE opening brain.db.
	dstCorrupt := t.TempDir()
	ms, err := metrics.Open(metrics.Path(dstCorrupt))
	if err != nil {
		t.Fatal(err)
	}
	if err := ms.Close(); err != nil {
		t.Fatal(err)
	}
	execSQLiteTrigger(t, metrics.Path(dstCorrupt), `CREATE TRIGGER abort_trial_insert BEFORE INSERT ON trials BEGIN SELECT RAISE(ABORT, 'injected metrics failure'); END`)
	if _, err := Import(ImportOptions{Home: dstCorrupt, Dir: dstAlpha, BundlePath: bundle, IncludeMemory: true}); err == nil {
		t.Fatal("expected Import to fail on injected metrics failure")
	}
	if _, err := os.Lstat(brain.Path(dstCorrupt)); !os.IsNotExist(err) {
		t.Fatalf("brain.db was created/touched despite metrics failure: %v", err)
	}
}

func TestImportSIMFailureRollsBackBrainAtomically(t *testing.T) {
	t.Parallel()
	srcHome, dirAlpha, _, _, tNew := seedSourceState(t)
	mustRecordSIM(t, srcHome, brain.SIMRecordInput{
		RootCause: "Atomic rollback test problem", SourceKind: "auto_harness_edit",
		What: "Attempt bundled with brain records", EvalVerdict: "not_kept",
		Provenance: "derived", Now: tNew,
	})
	bundle := filepath.Join(t.TempDir(), "brain-and-sim.zip")
	if _, err := Export(ExportOptions{
		Home: srcHome, Dir: dirAlpha, IncludeMemory: true, OutPath: bundle, Now: func() time.Time { return tNew },
	}); err != nil {
		t.Fatal(err)
	}

	dstHome := t.TempDir()
	dstAlpha := initGitRepo(t, "https://github.com/org/alpha.git")
	oDst := brain.Options{Home: dstHome, Dir: dstAlpha, Now: func() time.Time { return tNew }}
	if _, err := brain.Add(oDst, brain.AddInput{
		Kind: "adr", ID: "ADR-099", Title: "Existing pre-import ADR", Body: strings.NewReader("keep only this"),
	}); err != nil {
		t.Fatal(err)
	}
	execSQLiteTrigger(t, brain.Path(dstHome), `CREATE TRIGGER abort_sim_insert BEFORE INSERT ON sim_problems BEGIN SELECT RAISE(ABORT, 'injected sim failure'); END`)

	_, err := Import(ImportOptions{Home: dstHome, Dir: dstAlpha, BundlePath: bundle, IncludeMemory: true})
	if err == nil || !strings.Contains(err.Error(), "injected sim failure") {
		t.Fatalf("Import error = %v, want injected sim failure", err)
	}
	recs, err := brain.ExportStateRecords(dstHome, brain.StateExportOpts{IncludeMemory: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != 1 || recs[0].ID != "ADR-099" {
		t.Fatalf("brain records were NOT rolled back on SIM failure: got %+v, want only [ADR-099]", recs)
	}
}
