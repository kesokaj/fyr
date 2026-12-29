package dream

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/brain"
	"github.com/kesokaj/fyr/internal/harness"
	"github.com/kesokaj/fyr/internal/metrics"
	"github.com/kesokaj/fyr/internal/search"
)

func collect(home string, p search.Project, since, now time.Time, limit int) (Collected, error) {
	return collectIn(home, home, p, since, now, limit)
}

func collectIn(home, brainHome string, p search.Project, since, now time.Time, limit int) (Collected, error) {
	return collectWindow(home, brainHome, p, since, time.Time{}, now, limit)
}

func TestCollectInputs(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	c, err := collect(f.home, project(f), since, time.Now(), maxPrompt)
	if err != nil {
		t.Fatal(err)
	}
	if !c.Changed {
		t.Fatal("changed = false with a fresh bug row, feedback and transcript")
	}
	text := c.Prompt
	for _, want := range []string{
		"We deploy on Fridays.",           // memory, sent whole
		"fresh bug row",                   // trail after the watermark
		"fresh feedback for this project", // feedback for this root
		"Go expert",                       // installed skill
		"please remember the deploy day",  // transcript, at the root
		"noted from a subdirectory",       // transcript, under the root
	} {
		if !strings.Contains(text, want) {
			t.Errorf("prompt lacks %q\ninputs:\n%s", want, labels(c))
		}
	}
	for _, not := range []string{"an old change entry", "old feedback", "another project", "an old line before", "TOOL OUTPUT"} {
		if strings.Contains(text, not) {
			t.Errorf("prompt carries %q", not)
		}
	}
}

func TestCollectUnchanged(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	later := now.Add(time.Hour)
	c, err := collect(f.home, project(f), later, time.Now(), maxPrompt)
	if err != nil {
		t.Fatal(err)
	}
	if c.Changed {
		t.Errorf("changed = true with nothing after the watermark:\n%s", labels(c))
	}
}

// Input 4 is global: a skill updated after the watermark never makes a
// project changed on its own (D-row in the plan's Interfaces).
func TestCollectSkillAloneIsNoChange(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	later := now.Add(time.Hour)
	write(t, filepath.Join(f.home, harness.AgyRoot, "skills", "golang", "SKILL.md"), "---\nname: golang\ndescription: \"Go expert, updated\"\n---\n", now.Add(2*time.Hour))
	c, err := collect(f.home, project(f), later, time.Now(), maxPrompt)
	if err != nil {
		t.Fatal(err)
	}
	if c.Changed {
		t.Error("a skill update alone made the project changed")
	}
}

func TestCollectRedactsAndHidesHome(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	f.addTrail(t, brain.Options{Home: f.home, Dir: f.root, Now: func() time.Time { return fresh }}, "review", "a leak", "token = FAKEVALUE\nstored under "+f.home+"/x\n")
	c, err := collect(f.home, project(f), since, time.Now(), maxPrompt)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(c.Prompt, "FAKEVALUE") {
		t.Error("a secret reached the prompt")
	}
	if strings.Contains(c.Prompt, f.home) || !strings.Contains(c.Prompt, "~/x") {
		t.Error("the home path was not rewritten to ~")
	}
}

// Over the cap the newest news goes first, whatever its kind: the oldest
// conversation stays, the newer one and the trail row of the same time are
// dropped and named, and Through stops just before them (ADR-069).
func TestCollectCapDropsNewestNewsFirst(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	full, err := collect(f.home, project(f), since, time.Now(), maxPrompt)
	if err != nil {
		t.Fatal(err)
	}
	small := len(full.Prompt) - 40
	c, err := collect(f.home, project(f), since, time.Now(), small)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(c.Prompt, "please remember the deploy day") || strings.Contains(c.Prompt, "noted from a subdirectory") {
		t.Errorf("the newer conversation should go first and the older stay:\n%s", labels(c))
	}
	if !strings.Contains(strings.Join(c.Dropped, " "), "transcript antigravity under (dropped to fit") {
		t.Errorf("dropped = %v, want the newer conversation named", c.Dropped)
	}
	if !c.Through.Equal(fresh.Add(-time.Nanosecond)) {
		t.Errorf("Through = %v, want just before %v", c.Through, fresh)
	}
	// Room for less than memory alone: the project fails.
	if _, err := collect(f.home, project(f), since, time.Now(), 10); err == nil || !strings.Contains(err.Error(), "memory over cap") {
		t.Errorf("err = %v, want memory over cap", err)
	}
}

func TestCommand(t *testing.T) {
	t.Parallel()

	agy := strings.Join(command(), " ")
	if !strings.HasPrefix(agy, "agy --input-format stream-json --output-format stream-json --mode plan -p") {
		t.Errorf("command: %s", agy)
	}
}

// TestCollectDoesNotFollowALinkedAgentsDir: .agents itself as a symlink.
func TestCollectDoesNotFollowALinkedAgentsDir(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	elsewhere := t.TempDir()
	write(t, filepath.Join(elsewhere, "trail.jsonl"), "outside the repository\n", fresh)
	os.RemoveAll(filepath.Join(f.root, ".agents"))
	if err := os.Symlink(elsewhere, filepath.Join(f.root, ".agents")); err != nil {
		t.Fatal(err)
	}
	c, err := collect(f.home, project(f), since, time.Now(), maxPrompt)
	if err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Errorf("err = %v, want the brain store's refusal", err)
	}
	if strings.Contains(c.Prompt, "outside the repository") {
		t.Error("a linked .agents was followed")
	}
}

// A secret hidden behind a JSON escape in a feedback record is redacted on
// the decoded line (v2.0.0 gate, security code slice).
func TestFeedbackRedactsEscapedSecret(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	// json.Marshal writes & as \u0026, so the raw line reads "\u0026sig=…" and the
	// query-string needle matches only the decoded line (the gate's measurement).
	f.addFeedbackBody(t, fresh, f.root, fmt.Sprintf(`{"ts":%q,"project":%q,"original":"see https://h.example/p?x=1\u0026sig=0123456789abcdef0123456789abcdef"}`, fresh.Format(time.RFC3339), f.root))
	c, err := collect(f.home, project(f), since, time.Now(), maxPrompt)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(c.Prompt, "0123456789abcdef0123456789abcdef") {
		t.Fatalf("the escaped key reached the prompt:\n%s", labels(c))
	}
	if !strings.Contains(c.Prompt, "fresh feedback for this project") {
		t.Error("the clean feedback line was lost")
	}
}

// A skill whose description is a block scalar (`description: >`) reached the
// dreamer as the literal `>` while dream read the key line itself; it reads
// through the installer's frontmatter parser now (project review 2026-10-09,
// row 16).
func TestSkillsReadsBlockScalarDescription(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	dir := filepath.Join(home, harness.AgyRoot, "skills", "folded")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("---\nname: folded\ndescription: >\n  one line\n  and two\n---\nbody\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got := skills(home)
	if len(got) != 1 || got[0].name != "folded" {
		t.Fatalf("skills = %+v, want the one folded skill", got)
	}
	if d := got[0].description; strings.Contains(d, ">") || !strings.Contains(d, "one line") || !strings.Contains(d, "and two") {
		t.Errorf("description = %q, want the folded text", d)
	}
}

// A secret-shaped label (here a record's ID) is redacted with the
// texts before the prompt leaves fyr (SD31 of the 2026-10-27 audit).
func TestCollectRedactsLabels(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	token := "ghp_" + strings.Repeat("A1b2C3d4E5", 4)[:36]
	t.Cleanup(registerHomeHooks(f.home, &dreamHooks{
		ForDream: func(string, string, time.Time, time.Time) (brain.DreamInput, error) {
			return brain.DreamInput{Trail: []brain.Record{{ID: "CHANGE-" + token, Title: "a change", Body: "entry", Updated: fresh.Format(time.RFC3339)}}}, nil
		},
	}))
	c, err := collect(f.home, project(f), since, time.Now(), maxPrompt)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(c.Prompt, token) {
		t.Error("the prompt carries a secret-shaped label")
	}
	for _, in := range c.Inputs {
		if strings.Contains(in.Label, token) {
			t.Errorf("label %q is not redacted", in.Label)
		}
	}
}

// The brain read takes the run's clock, not the wall's (SD32 of the
// 2026-10-27 audit).
func TestCollectUsesTheRunsClock(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	root := t.TempDir()
	write(t, filepath.Join(root, ".agents", "trail.jsonl"), "", old)
	var got time.Time
	// The metrics summary takes the same clock (the 2026-10-27 re-audit,
	// SD59a: it still read the wall's).
	var gotMetrics time.Time
	t.Cleanup(registerHomeHooks(home, &dreamHooks{
		ForDream: func(home, root string, since, now time.Time) (brain.DreamInput, error) {
			got = now
			return brain.DreamInput{}, nil
		},
		MetricsSummary: func(home, root string, since, now time.Time) (string, error) {
			gotMetrics = now
			return "", nil
		},
	}))
	clock := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	if _, err := collect(home, search.Project{Root: root, Name: "p"}, since, clock, maxPrompt); err != nil {
		t.Fatal(err)
	}
	if !got.Equal(clock) {
		t.Errorf("forDream got now %v, want the run's %v", got, clock)
	}
	if !gotMetrics.Equal(clock) {
		t.Errorf("metricsSummary got now %v, want the run's %v", gotMetrics, clock)
	}
}

func TestCollectDailyDigestUnderKindMetricsDoesNotFlipChanged(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	if err := metrics.WriteLatestDailyDigest(f.home, metrics.DailyDigest{
		Day:     "2026-11-21",
		Verdict: metrics.VerdictRegress,
		Signals: []metrics.DigestAction{{SignalID: "sig:global:bash_read_bypass", Severity: "high", Rule: "bash_read_bypass", Summary: "bypass seen"}},
	}); err != nil {
		t.Fatal(err)
	}
	later := now.Add(time.Hour)
	c, err := collect(f.home, project(f), later, now.Add(2*time.Hour), maxPrompt)
	if err != nil {
		t.Fatal(err)
	}
	if c.Changed {
		t.Fatalf("daily_digest alone flipped Changed=true:\n%s", labels(c))
	}
	foundMetrics := false
	for _, in := range c.Inputs {
		if in.Kind == kindMetrics && strings.Contains(in.Text, `"daily_digest"`) && strings.Contains(in.Text, "sig:global:bash_read_bypass") {
			foundMetrics = true
		}
	}
	if !foundMetrics {
		t.Errorf("collectWindow did not attach daily_digest under kindMetrics: %+v", c.Inputs)
	}
}

func TestDreamCollectProposalsParallelSeam(t *testing.T) {
	t.Parallel()

	// Clean fallback when hooks are unset (zero Options and empty &dreamHooks{}).
	fallbackHome := t.TempDir()
	fallbackRoot := t.TempDir()
	if got, err := collect(fallbackHome, search.Project{Root: fallbackRoot, Name: "fb"}, since, now, maxPrompt); err != nil {
		t.Fatalf("unset collect fallback: %v", err)
	} else if !strings.HasPrefix(got.Prompt, "dreaming: fb\n") {
		t.Fatalf("unset render fallback prompt = %q", got.Prompt)
	}
	var fallbackLogs []string
	(Options{Home: fallbackHome, hooks: &dreamHooks{}}).ingestFirst(func(s string) { fallbackLogs = append(fallbackLogs, s) })
	if len(fallbackLogs) != 1 || !strings.Contains(fallbackLogs[0], "metrics:") {
		t.Fatalf("empty dreamHooks ingestFirst fallback logs = %v", fallbackLogs)
	}

	const workers = 8
	baseTime := time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC)
	type seamCase struct {
		idx        int
		home       string
		root       string
		appliedID  string
		appliedRec brain.Record
	}
	cases := make([]seamCase, workers)
	for i := 0; i < workers; i++ {
		home := t.TempDir()
		root := t.TempDir()
		id := seedHarnessProposal(t, home, root, "Dream, harness — Cooldown probe", "skills/probe/SKILL.md", "", "sess-seed", "applied:deadbeef", baseTime)
		recs, err := brain.List(brain.Options{Home: home, Global: true}, brain.ListFilter{Kind: "proposal"})
		if err != nil || len(recs) != 1 {
			t.Fatalf("worker %d list seeded proposal: recs=%d err=%v", i, len(recs), err)
		}
		cases[i] = seamCase{idx: i, home: home, root: root, appliedID: id, appliedRec: recs[0]}
	}

	start := make(chan struct{})
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for _, tc := range cases {
		wg.Add(1)
		go func(tc seamCase) {
			defer wg.Done()
			<-start
			errs <- verifyDreamCollectProposalsWorker(tc.idx, tc.home, tc.root, baseTime, tc.appliedRec)
		}(tc)
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Error(err)
		}
	}

	// After unregistration, hooksForHome returns nil and production defaults resume.
	for _, tc := range cases {
		if hooksForHome(tc.home) != nil {
			t.Errorf("worker %d left home hooks registered", tc.idx)
		}
	}
}

func verifyDreamCollectProposalsWorker(idx int, home, root string, baseTime time.Time, appliedRec brain.Record) error {
	wantTrail := fmt.Sprintf("CHANGE-worker-%d", idx)
	wantMetric := fmt.Sprintf(`{"worker":%d}`, idx)
	wantPrefix := fmt.Sprintf("rendered-worker-%d:", idx)
	wantIngest := fmt.Sprintf("ingest-worker-%d", idx)
	wantPropErr := fmt.Sprintf("propose-fail-%d", idx)
	wantPropID := fmt.Sprintf("PROPOSAL-worker-%d", idx)

	dedupeAt := baseTime.Add(2 * 24 * time.Hour)
	wantDedupeKept := 0
	if idx%2 == 1 {
		dedupeAt = baseTime.Add(8 * 24 * time.Hour)
		wantDedupeKept = 1
	}

	var proposeCalledWith string
	h := &dreamHooks{
		ForDream: func(bHome, r string, s, n time.Time) (brain.DreamInput, error) {
			return brain.DreamInput{
				Trail: []brain.Record{{ID: wantTrail, Title: "t", Body: "body", Updated: fresh.Format(time.RFC3339)}},
			}, nil
		},
		MetricsSummary: func(hHome, r string, s, n time.Time) (string, error) {
			return wantMetric, nil
		},
		Render: func(c Collected) string {
			return wantPrefix + prompt(c)
		},
		IngestMetrics: func(hHome string) (string, error) {
			if idx%2 == 1 {
				return "", errors.New(wantIngest)
			}
			return wantIngest, nil
		},
		Propose: func(hHome, proj string, ps []brain.Proposal, t0 time.Time) ([]string, error) {
			proposeCalledWith = hHome
			if idx%2 == 1 {
				return nil, errors.New(wantPropErr)
			}
			return []string{wantPropID}, nil
		},
		DedupeNow: func() time.Time { return dedupeAt },
	}
	unregister := registerHomeHooks(home, h)
	defer unregister()

	// 1. collectWindow exercises ForDream, MetricsSummary, and Render.
	c, err := collectWindow(home, home, search.Project{Root: root, Name: fmt.Sprintf("p%d", idx)}, since, time.Time{}, now, maxPrompt)
	if err != nil {
		return fmt.Errorf("worker %d collectWindow: %w", idx, err)
	}
	if !strings.Contains(labels(c), "trail:"+wantTrail) {
		return fmt.Errorf("worker %d ForDream hook ignored; labels=%s", idx, labels(c))
	}
	if !strings.Contains(c.Prompt, wantMetric) {
		return fmt.Errorf("worker %d MetricsSummary hook ignored", idx)
	}
	if !strings.HasPrefix(c.Prompt, wantPrefix) {
		return fmt.Errorf("worker %d Render hook ignored; prefix=%q", idx, c.Prompt[:min(40, len(c.Prompt))])
	}

	// 2. ingestFirst exercises IngestMetrics.
	o := Options{Home: home, DryRun: true, Now: func() time.Time { return now }, hooks: h}
	var gotLog string
	o.ingestFirst(func(line string) { gotLog = line })
	if idx%2 == 1 && !strings.Contains(gotLog, "metrics ingest failed: "+wantIngest) {
		return fmt.Errorf("worker %d IngestMetrics error hook ignored; log=%q", idx, gotLog)
	}
	if idx%2 == 0 && gotLog != wantIngest {
		return fmt.Errorf("worker %d IngestMetrics success hook ignored; log=%q", idx, gotLog)
	}

	// 3. writeCounts exercises Propose.
	col := Collected{Root: root, Name: fmt.Sprintf("p%d", idx)}
	resp := response{Proposals: []proposal{{Title: "Unique rule", Kind: "rule", Target: "project", File: "AGENTS.md", Text: "Run vet", Evidence: "ev"}}}
	_, _, werr := o.writeCounts(filepath.Join(home, harness.StateDir), col, resp, "agy", now)
	if proposeCalledWith != home {
		return fmt.Errorf("worker %d Propose hook not called with worker home: got %q", idx, proposeCalledWith)
	}
	if idx%2 == 1 && (werr == nil || !strings.Contains(werr.Error(), wantPropErr)) {
		return fmt.Errorf("worker %d Propose error hook ignored; err=%v", idx, werr)
	}
	if idx%2 == 0 && werr != nil {
		return fmt.Errorf("worker %d Propose success hook failed: %v", idx, werr)
	}

	// 4. dedupeProposals exercises DedupeNow without hijacking explicit ShouldSuppressClosedProposal(now).
	cand := makeCandidateProposal("Dream, harness — Cooldown probe", "skills/probe/SKILL.md", "", "sess-new")
	kept, err := dedupeProposals(home, root, []brain.Proposal{cand})
	if err != nil {
		return fmt.Errorf("worker %d dedupeProposals: %w", idx, err)
	}
	if len(kept) != wantDedupeKept {
		return fmt.Errorf("worker %d DedupeNow hook ignored: kept=%d want=%d", idx, len(kept), wantDedupeKept)
	}
	// Explicit now parameter on ShouldSuppressClosedProposal must NOT be overridden by DedupeNow hook.
	if !ShouldSuppressClosedProposal(home, baseTime.Add(24*time.Hour), appliedRec, "harness") {
		return fmt.Errorf("worker %d ShouldSuppressClosedProposal explicit inside-cooldown now overridden", idx)
	}
	if ShouldSuppressClosedProposal(home, baseTime.Add(10*24*time.Hour), appliedRec, "harness") {
		return fmt.Errorf("worker %d ShouldSuppressClosedProposal explicit past-cooldown now overridden", idx)
	}
	return nil
}
