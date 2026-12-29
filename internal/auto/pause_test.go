package auto

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/isolate"
	"github.com/kesokaj/fyr/internal/metrics"
)

func TestAutoPauseAndResume(t *testing.T) {
	t.Run("lockless-pause-default-custom-and-resume", func(t *testing.T) {
		home := homeWithBinary(t)
		fakeManagers(t, "0")
		var out bytes.Buffer
		o := opts(home, &out)
		if err := On(o, Request{}); err != nil {
			t.Fatal(err)
		}
		if err := ensureDir(home); err != nil {
			t.Fatal(err)
		}
		unlock, held, err := lock(home)
		if err != nil || held {
			t.Fatalf("lock: held=%v err=%v", held, err)
		}
		defer unlock()

		// Default pause duration is 24h and succeeds while auto.lock is held.
		until, err := Pause(home, runAt, 0)
		if err != nil {
			t.Fatalf("Pause(default): %v", err)
		}
		wantDefault := runAt.UTC().Add(24 * time.Hour)
		if !until.Equal(wantDefault) {
			t.Fatalf("Pause default until = %v, want %v", until, wantDefault)
		}
		c, found, err := Load(home)
		if err != nil || !found || !c.Enabled || c.PausedUntil != wantDefault.Format(time.RFC3339) {
			t.Fatalf("config after default pause: %+v found=%v err=%v", c, found, err)
		}
		if !unit.InstalledHere(home, "linux") {
			t.Error("pause removed the OS timer")
		}

		// Custom duration updates paused_until.
		until2, err := Pause(home, runAt, 2*time.Hour)
		if err != nil {
			t.Fatalf("Pause(2h): %v", err)
		}
		want2 := runAt.UTC().Add(2 * time.Hour)
		if !until2.Equal(want2) {
			t.Fatalf("Pause(2h) until = %v, want %v", until2, want2)
		}
		if c, _, err := Load(home); err != nil || c.PausedUntil != want2.Format(time.RFC3339) {
			t.Fatalf("config after 2h pause: %+v err=%v", c, err)
		}

		// Lockless Resume clears paused_until while keeping auto on and timer installed.
		if err := Resume(home); err != nil {
			t.Fatalf("Resume: %v", err)
		}
		if c, found, err := Load(home); err != nil || !found || !c.Enabled || c.PausedUntil != "" {
			t.Fatalf("config after resume: %+v found=%v err=%v", c, found, err)
		}
		if !unit.InstalledHere(home, "linux") {
			t.Error("resume removed the OS timer")
		}
	})

	t.Run("g1-paused-halts-early-skips-dream-and-workers", func(t *testing.T) {
		home := homeWithBinary(t)
		fakeManagers(t, "0")
		var out bytes.Buffer
		if err := On(opts(home, &out), Request{}); err != nil {
			t.Fatal(err)
		}
		if _, err := Pause(home, runAt, 4*time.Hour); err != nil {
			t.Fatal(err)
		}

		var ingestCalls, dreamCalls, workCalls int
		var bgRows []metrics.BackgroundRunRow
		out.Reset()
		o := runOpts(home, &out)
		o.Now = func() time.Time { return runAt.Add(time.Hour) }
		o.Ingest = func() (string, error) { ingestCalls++; return "metrics: 1", nil }
		o.Dream = func() error { dreamCalls++; return nil }
		o.Work = func(context.Context, isolate.WorkerOptions, ...string) ([]isolate.WorkerResult, error) {
			workCalls++
			return nil, nil
		}
		o.RecordBackgroundRun = func(row metrics.BackgroundRunRow) error {
			bgRows = append(bgRows, row)
			return nil
		}

		// Dry-run reports G1 paused and writes nothing.
		if err := Run(o, true); err != nil {
			t.Fatalf("dry-run while paused: %v", err)
		}
		if !strings.Contains(out.String(), "G1 paused: until 2026-11-01T16:00:00Z") {
			t.Errorf("dry-run output = %q", out.String())
		}
		if len(bgRows) != 0 || ingestCalls != 0 || dreamCalls != 0 || workCalls != 0 {
			t.Errorf("dry-run side effects: bg=%d ingest=%d dream=%d work=%d", len(bgRows), ingestCalls, dreamCalls, workCalls)
		}

		// Real run halts early with exit 0, outcome=skipped, halt_reason=G1_PAUSED.
		out.Reset()
		if err := Run(o, false); err != nil {
			t.Fatalf("real run while paused: %v", err)
		}
		if ingestCalls != 0 || dreamCalls != 0 || workCalls != 0 {
			t.Errorf("paused run executed work: ingest=%d dream=%d work=%d", ingestCalls, dreamCalls, workCalls)
		}
		if !strings.Contains(out.String(), "G1 paused: until 2026-11-01T16:00:00Z") {
			t.Errorf("real run output = %q", out.String())
		}
		if !strings.Contains(logOf(t, home), "G1 paused: until 2026-11-01T16:00:00Z") {
			t.Errorf("auto.log missing G1 paused line: %q", logOf(t, home))
		}
		if len(bgRows) != 1 || bgRows[0].Outcome != "skipped" || bgRows[0].HaltReason != "G1_PAUSED" {
			t.Fatalf("background_runs = %+v, want 1 row with skipped/G1_PAUSED", bgRows)
		}
		if !unit.InstalledHere(home, "linux") {
			t.Error("paused run removed OS timer")
		}

		// Once now == pausedUntil (expiry), auto resumes normally.
		o.Now = func() time.Time { return runAt.Add(4 * time.Hour) }
		out.Reset()
		if err := Run(o, false); err != nil {
			t.Fatalf("run at pause expiry: %v", err)
		}
		if ingestCalls != 1 || dreamCalls != 1 {
			t.Errorf("post-expiry run did not execute pre-sweep: ingest=%d dream=%d", ingestCalls, dreamCalls)
		}

		// Pause issued mid-run during Ingest halts before sweep with G1_PAUSED.
		bgRows = nil
		o.Ingest = func() (string, error) {
			if _, err := Pause(home, runAt.Add(4*time.Hour), 2*time.Hour); err != nil {
				return "", err
			}
			return "metrics: 1", nil
		}
		o.Dream = nil
		out.Reset()
		if err := Run(o, false); err != nil {
			t.Fatalf("mid-run pause: %v\n%s", err, out.String())
		}
		if !strings.Contains(out.String(), "G1 paused: until ") || !strings.Contains(out.String(), "stopped before the sweep") {
			t.Errorf("mid-run pause output = %q", out.String())
		}
		if len(bgRows) != 1 || bgRows[0].Outcome != "skipped" || bgRows[0].HaltReason != "G1_PAUSED" {
			t.Errorf("mid-run pause background_runs = %+v, want skipped/G1_PAUSED", bgRows)
		}
	})

	t.Run("corrupt-paused-until-fails-closed", func(t *testing.T) {
		t.Parallel()
		badCases := map[string]string{
			"garbage":      `{"enabled": true, "conversation_idle": "1h", "paused_until": "not-a-time"}`,
			"offset":       `{"enabled": true, "conversation_idle": "1h", "paused_until": "2026-11-02T12:00:00+02:00"}`,
			"lowercase z":  `{"enabled": true, "conversation_idle": "1h", "paused_until": "2026-11-02T12:00:00z"}`,
			"empty string": `{"enabled": true, "conversation_idle": "1h", "paused_until": ""}`,
			"null":         `{"enabled": true, "conversation_idle": "1h", "paused_until": null}`,
			"number":       `{"enabled": true, "conversation_idle": "1h", "paused_until": 12345}`,
			"fractional":   `{"enabled": true, "conversation_idle": "1h", "paused_until": "2026-11-02T12:00:00.123Z"}`,
		}
		for name, raw := range badCases {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				home := t.TempDir()
				writeConfig(t, home, raw)
				if c, found, err := Load(home); err == nil || found || c.Enabled {
					t.Errorf("Load(%s) = %+v found=%v err=%v, want fail-closed error", name, c, found, err)
				}
				var out bytes.Buffer
				dreamCalls := 0
				o := runOpts(home, &out)
				o.Dream = func() error { dreamCalls++; return nil }
				if err := Run(o, false); exit(err) != 1 || dreamCalls != 0 {
					t.Errorf("Run(%s): err=%v dreamCalls=%d, want exit 1 and 0 dream calls", name, err, dreamCalls)
				}
				if _, err := Pause(home, runAt, time.Hour); exit(err) != 1 {
					t.Errorf("Pause(%s): err=%v, want exit 1", name, err)
				}
				if err := Resume(home); exit(err) != 1 {
					t.Errorf("Resume(%s): err=%v, want exit 1", name, err)
				}
			})
		}

		// Symlink auto.json fails closed for Pause and Resume too.
		home := t.TempDir()
		target := filepath.Join(t.TempDir(), "t.json")
		if err := os.WriteFile(target, []byte(validConfig), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Dir(ConfigPath(home)), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, ConfigPath(home)); err != nil {
			t.Fatal(err)
		}
		if _, err := Pause(home, runAt, time.Hour); exit(err) != 1 {
			t.Errorf("Pause(symlink): err=%v, want exit 1", err)
		}
		if err := Resume(home); exit(err) != 1 {
			t.Errorf("Resume(symlink): err=%v, want exit 1", err)
		}
		if readFile(t, target) != validConfig {
			t.Error("Pause/Resume mutated symlink target")
		}
	})

	t.Run("pause-refused-when-off", func(t *testing.T) {
		t.Parallel()
		if _, err := Pause(t.TempDir(), runAt, time.Hour); exit(err) == 0 {
			t.Errorf("Pause(missing config) succeeded, want non-zero error")
		}
		home := t.TempDir()
		writeConfig(t, home, `{"enabled": false, "conversation_idle": "1h"}`)
		if _, err := Pause(home, runAt, time.Hour); exit(err) == 0 {
			t.Errorf("Pause(disabled config) succeeded, want non-zero error")
		}
		if c, _, _ := Load(home); c.PausedUntil != "" {
			t.Errorf("refused Pause wrote paused_until: %+v", c)
		}
	})

	t.Run("invalid-duration-refused", func(t *testing.T) {
		t.Parallel()
		for _, good := range []string{"", "15m", "2h", "24h", "1d", "30d"} {
			if _, err := ParsePauseDuration(good); err != nil {
				t.Errorf("ParsePauseDuration(%q) failed: %v", good, err)
			}
		}
		for _, bad := range []string{"14m", "59s", "31d", "0s", "-1h", "soon", "1.5d", " 2h"} {
			if _, err := ParsePauseDuration(bad); err == nil {
				t.Errorf("ParsePauseDuration(%q) passed, want error", bad)
			}
		}
		home := t.TempDir()
		writeConfig(t, home, validConfig)
		for _, dur := range []time.Duration{-time.Hour, 14 * time.Minute, 30*24*time.Hour + time.Second} {
			if _, err := Pause(home, runAt, dur); exit(err) != 2 {
				t.Errorf("Pause(%v) exit=%d (%v), want 2", dur, exit(err), err)
			}
		}
		if c, _, _ := Load(home); c.PausedUntil != "" {
			t.Errorf("invalid Pause mutated config: %+v", c)
		}
	})

	t.Run("resume-on-off-clear-pause", func(t *testing.T) {
		home := homeWithBinary(t)
		fakeManagers(t, "0")
		var out bytes.Buffer
		o := opts(home, &out)
		if err := On(o, Request{ConversationIdle: "2h"}); err != nil {
			t.Fatal(err)
		}

		// 1. Resume clears pause and keeps conversation_idle.
		if _, err := Pause(home, runAt, 6*time.Hour); err != nil {
			t.Fatal(err)
		}
		if err := Resume(home); err != nil {
			t.Fatal(err)
		}
		if c, _, err := Load(home); err != nil || !c.Enabled || c.ConversationIdle != "2h" || c.PausedUntil != "" {
			t.Fatalf("after Resume: %+v err=%v", c, err)
		}

		// 2. On clears pause.
		if _, err := Pause(home, runAt, 6*time.Hour); err != nil {
			t.Fatal(err)
		}
		if err := On(o, Request{}); err != nil {
			t.Fatal(err)
		}
		if c, _, err := Load(home); err != nil || !c.Enabled || c.PausedUntil != "" {
			t.Fatalf("after On: %+v err=%v", c, err)
		}

		// 3. Off clears pause.
		if _, err := Pause(home, runAt, 6*time.Hour); err != nil {
			t.Fatal(err)
		}
		if err := Off(o); err != nil {
			t.Fatal(err)
		}
		if c, _, err := Load(home); err != nil || c.Enabled || c.PausedUntil != "" {
			t.Fatalf("after Off: %+v err=%v", c, err)
		}
	})

	t.Run("g9-daily-cap-skips-dream-in-pre-sweep", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		writeConfig(t, home, validConfig)
		if err := ensureDir(home); err != nil {
			t.Fatal(err)
		}
		if err := saveState(home, State{Date: "2026-11-01", ModelRuns: modelRunsPerDay}); err != nil {
			t.Fatal(err)
		}

		var out bytes.Buffer
		var ingestCalls, dreamCalls int
		o := runOpts(home, &out)
		o.Ingest = func() (string, error) { ingestCalls++; return "metrics: 0", nil }
		o.Dream = func() error { dreamCalls++; return nil }

		if err := Run(o, false); err != nil {
			t.Fatalf("Run at daily cap: %v\n%s", err, out.String())
		}
		if ingestCalls != 1 {
			t.Errorf("ingestCalls = %d, want 1", ingestCalls)
		}
		if dreamCalls != 0 {
			t.Errorf("dreamCalls = %d at daily cap, want 0", dreamCalls)
		}
		if !strings.Contains(out.String(), "G9_DAILY_CAP") {
			t.Errorf("output missing G9_DAILY_CAP skip line:\n%s", out.String())
		}

		// Control: under cap (modelRunsPerDay-1) runs dream.
		if err := saveState(home, State{Date: "2026-11-01", ModelRuns: modelRunsPerDay - 1}); err != nil {
			t.Fatal(err)
		}
		out.Reset()
		if err := Run(o, false); err != nil {
			t.Fatalf("Run under cap: %v", err)
		}
		if dreamCalls != 1 {
			t.Errorf("dreamCalls under cap = %d, want 1", dreamCalls)
		}

		// Control: next calendar day resets daily count so dream runs again.
		if err := saveState(home, State{Date: "2026-11-01", ModelRuns: modelRunsPerDay}); err != nil {
			t.Fatal(err)
		}
		o.Now = func() time.Time { return runAt.Add(24 * time.Hour) }
		out.Reset()
		if err := Run(o, false); err != nil {
			t.Fatalf("Run next day: %v", err)
		}
		if dreamCalls != 2 {
			t.Errorf("dreamCalls next day = %d, want 2", dreamCalls)
		}
	})

	t.Run("status-prints-active-pause", func(t *testing.T) {
		home := homeWithBinary(t)
		fakeManagers(t, "0")
		var out bytes.Buffer
		o := opts(home, &out)
		o.Now = func() time.Time { return runAt }
		if err := On(o, Request{}); err != nil {
			t.Fatal(err)
		}
		if _, err := Pause(home, runAt, 24*time.Hour); err != nil {
			t.Fatal(err)
		}
		out.Reset()
		if err := Status(o); err != nil {
			t.Fatalf("Status(paused): %v", err)
		}
		if !strings.Contains(out.String(), "paused until 2026-11-02T12:00:00Z") {
			t.Errorf("Status(paused) missing paused until:\n%s", out.String())
		}
		if line := StatusLine(o); !strings.Contains(line, "paused until 2026-11-02T12:00:00Z") {
			t.Errorf("StatusLine(paused) = %q, want paused until", line)
		}

		// Expired pause no longer renders as paused.
		o.Now = func() time.Time { return runAt.Add(24 * time.Hour) }
		out.Reset()
		if err := Status(o); err != nil {
			t.Fatalf("Status(expired): %v", err)
		}
		if strings.Contains(out.String(), "paused until") {
			t.Errorf("Status(expired) still shows paused:\n%s", out.String())
		}
		if line := StatusLine(o); strings.Contains(line, "paused until") {
			t.Errorf("StatusLine(expired) still shows paused: %q", line)
		}
	})
}

func TestAutoPauseAndResumeDuringWorker(t *testing.T) {
	t.Run("pause-during-worker-keeps-pass-and-halts-next-project", func(t *testing.T) {
		home := homeWithBinary(t)
		fakeManagers(t, "0")
		var out bytes.Buffer
		if err := On(opts(home, &out), Request{}); err != nil {
			t.Fatal(err)
		}
		root1 := idleDreamProject(t, home)
		root2 := idleDreamProject(t, home)
		out.Reset()

		var bgRows []metrics.BackgroundRunRow
		var branch string
		var workerCalls int
		o := driftOpts(home, root1, &out)
		o.Env = &fakeEnv{targets: targetsOf(root1, root2), usage: usageText("90%", "90%")}
		o.RecordBackgroundRun = func(row metrics.BackgroundRunRow) error {
			bgRows = append(bgRows, row)
			return nil
		}
		o.Work = func(_ context.Context, wo isolate.WorkerOptions, paths ...string) ([]isolate.WorkerResult, error) {
			workerCalls++
			if _, err := Pause(home, runAt, 4*time.Hour); err != nil {
				return nil, err
			}
			name := strings.TrimSuffix(filepath.Base(paths[0]), ".md")
			branch = "work/" + name
			git(t, wo.Root, "branch", branch)
			return []isolate.WorkerResult{{Name: name, Verdict: "PASS"}}, nil
		}

		if err := Run(o, false); err != nil {
			t.Fatalf("Run with Pause during worker failed: %v\n%s", err, out.String())
		}
		if workerCalls != 1 {
			t.Fatalf("workerCalls = %d, want 1", workerCalls)
		}
		gotOut := out.String()
		if strings.Contains(gotOut, "auto disabled: its config changed") {
			t.Errorf("Pause during worker falsely triggered config tamper:\n%s", gotOut)
		}
		if !strings.Contains(gotOut, "PASS; branch "+branch+" kept") {
			t.Errorf("worker PASS branch not kept:\n%s", gotOut)
		}
		if !strings.Contains(gotOut, "G1 paused: until 2026-11-01T16:00:00Z, stopped before ") {
			t.Errorf("subsequent project did not halt with G1_PAUSED:\n%s", gotOut)
		}
		if got := git(t, root1, "branch", "--list", branch); !strings.Contains(got, branch) {
			t.Errorf("worker branch %q missing after pause: %q", branch, got)
		}
		cfg, found, err := Load(home)
		if err != nil || !found || !cfg.Enabled || cfg.PausedUntil != "2026-11-01T16:00:00Z" {
			t.Fatalf("config after pause during worker = %+v found=%v err=%v", cfg, found, err)
		}
		if !unit.InstalledHere(home, "linux") {
			t.Error("OS timer removed after pause during worker")
		}
		if len(bgRows) != 1 || bgRows[0].Outcome != "pass" || bgRows[0].HaltReason != "G1_PAUSED" || bgRows[0].WorkerRan != 1 {
			t.Errorf("background_runs = %+v, want pass/G1_PAUSED with WorkerRan=1", bgRows)
		}
	})

	t.Run("pause-during-worker-eval-gate-halts-before-apply", func(t *testing.T) {
		home := homeWithBinary(t)
		realHome := t.TempDir()
		fakeManagers(t, "0")
		var out bytes.Buffer
		if err := On(opts(home, &out), Request{}); err != nil {
			t.Fatal(err)
		}
		root, _, _ := initHarnessEvalGateFixture(t, home, realHome, "")
		out.Reset()

		var bgRows []metrics.BackgroundRunRow
		var branch string
		var evalCalls int
		candWork := makeCandidateBranchWork(t, root, "---\nname: alpha\ndescription: alpha\n---\n# alpha v2\n")
		o := gateOpts(home, realHome, root, &out)
		o.RecordBackgroundRun = func(row metrics.BackgroundRunRow) error {
			bgRows = append(bgRows, row)
			return nil
		}
		o.Work = func(ctx context.Context, wo isolate.WorkerOptions, paths ...string) ([]isolate.WorkerResult, error) {
			branch = "work/" + strings.TrimSuffix(filepath.Base(paths[0]), ".md")
			res, err := candWork(ctx, wo, paths...)
			if err != nil {
				return nil, err
			}
			if _, err := Pause(home, runAt, 4*time.Hour); err != nil {
				return nil, err
			}
			return res, nil
		}
		o.Eval = func(_ context.Context, req EvalRequest) (EvalOutcome, error) {
			evalCalls++
			return gateEvalOutcome(req.Row, req.Runs, 0), nil
		}

		if err := Run(o, false); err != nil {
			t.Fatalf("Run eval-gate with Pause during worker failed: %v\n%s", err, out.String())
		}
		if evalCalls != 0 {
			t.Errorf("evalCalls = %d after mid-worker Pause, want 0 (row 0 eval skipped)", evalCalls)
		}
		gotOut := out.String()
		if strings.Contains(gotOut, "auto disabled: its config changed") {
			t.Errorf("Pause during eval-gate worker falsely triggered config tamper:\n%s", gotOut)
		}
		if !strings.Contains(gotOut, "G1 paused: until 2026-11-01T16:00:00Z") || !strings.Contains(gotOut, "stopped before eval gate (G1 paused:") || !strings.Contains(gotOut, "branch "+branch+" kept") {
			t.Errorf("eval-gate did not halt cleanly before eval gate with G1_PAUSED and keep branch:\n%s", gotOut)
		}
		if got := git(t, root, "branch", "--list", branch); !strings.Contains(got, branch) {
			t.Errorf("eval-gate candidate branch %q missing after pause: %q", branch, got)
		}
		cfg, found, err := Load(home)
		if err != nil || !found || !cfg.Enabled || cfg.PausedUntil != "2026-11-01T16:00:00Z" {
			t.Fatalf("config after eval-gate pause = %+v found=%v err=%v", cfg, found, err)
		}
		if !unit.InstalledHere(home, "linux") {
			t.Error("OS timer removed after eval-gate pause")
		}
		if len(bgRows) != 1 || bgRows[0].Outcome != "pass" || bgRows[0].HaltReason != "G1_PAUSED" || bgRows[0].Applied != 0 {
			t.Errorf("background_runs = %+v, want pass/G1_PAUSED/Applied=0", bgRows)
		}
	})

	t.Run("finish-worker-refreshes-cfg-and-apply-branch-halts-paused", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		root := idleProject(t)
		writeConfig(t, home, validConfig)
		if err := ensureDir(home); err != nil {
			t.Fatal(err)
		}
		st := State{Date: runAt.Format("2006-01-02"), ModelRuns: 1}
		if err := saveState(home, st); err != nil {
			t.Fatal(err)
		}
		cfgBefore, cfgErr := readBounded(ConfigPath(home), configLimit)
		stateHash, err := fileSHA256(filepath.Join(dir(home), "runs.json"))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := Pause(home, runAt, 4*time.Hour); err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		r := &run{
			ctx: context.Background(),
			o:   runOpts(home, &out),
			cfg: Config{Enabled: true, ConversationIdle: "1h"},
			say: func(string) {},
			st:  st,
		}
		var p Project
		k := Kickoff{Name: "k", Branch: "work/k"}
		v, _ := r.finishWorker(context.Background(), root, &p, Task{Class: ClassDistill}, k,
			isolate.RunnerIsolate, isolate.RunnerIsolate, "", cfgBefore, cfgErr, stateHash,
			checkoutSnapshot{}, nil, isolate.WorkerResult{Name: "k", Verdict: "PASS"}, nil, time.Time{})
		if r.failed || r.halted || !strings.HasPrefix(v, "PASS; branch work/k kept") {
			t.Fatalf("finishWorker after Pause: v=%q failed=%v halted=%v", v, r.failed, r.halted)
		}
		if r.cfg.PausedUntil != "2026-11-01T16:00:00Z" {
			t.Fatalf("r.cfg.PausedUntil = %q, want 2026-11-01T16:00:00Z", r.cfg.PausedUntil)
		}
		applyV, _ := r.applyBranch(root, Task{Class: ClassDistill}, k, isolate.RunnerIsolate, isolate.RunnerIsolate, checkoutSnapshot{}, nil, isolate.WorkerResult{Name: "k", Verdict: "PASS"})
		if !r.halted || r.failed || r.haltReason != "G1_PAUSED" || !strings.Contains(applyV, "stopped before apply (G1 paused: until 2026-11-01T16:00:00Z") {
			t.Fatalf("applyBranch after Pause: v=%q halted=%v failed=%v reason=%q", applyV, r.halted, r.failed, r.haltReason)
		}
	})

	t.Run("pause-then-resume-during-worker-and-both-missing-fails-closed", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		writeConfig(t, home, validConfig) // non-canonical spacing
		before, beforeErr := readBounded(ConfigPath(home), configLimit)
		if _, err := Pause(home, runAt, 2*time.Hour); err != nil {
			t.Fatal(err)
		}
		if err := Resume(home); err != nil {
			t.Fatal(err)
		}
		tampered, updated := configTampered(home, before, beforeErr)
		if tampered || updated == nil || !updated.Enabled || updated.ConversationIdle != "1h" || updated.PausedUntil != "" {
			t.Fatalf("Pause+Resume configTampered = (%v, %+v), want (false, enabled/1h/empty)", tampered, updated)
		}

		// Missing config both before and after fails closed as tampered.
		emptyHome := t.TempDir()
		missingBefore, missingErr := readBounded(ConfigPath(emptyHome), configLimit)
		if tampered, updated := configTampered(emptyHome, missingBefore, missingErr); !tampered || updated != nil {
			t.Errorf("both-missing configTampered = (%v, %+v), want (true, nil)", tampered, updated)
		}
	})

	t.Run("resume-during-worker-clears-expired-pause-and-continues", func(t *testing.T) {
		home := homeWithBinary(t)
		fakeManagers(t, "0")
		var out bytes.Buffer
		if err := On(opts(home, &out), Request{}); err != nil {
			t.Fatal(err)
		}
		// Expired pause (ended 1h before runAt) lets Run start; Resume clears it mid-worker.
		if _, err := Pause(home, runAt.Add(-5*time.Hour), 4*time.Hour); err != nil {
			t.Fatal(err)
		}
		root1 := idleDreamProject(t, home)
		root2 := idleDreamProject(t, home)
		out.Reset()

		var branch string
		o := driftOpts(home, root1, &out)
		o.Env = &fakeEnv{targets: targetsOf(root1, root2), usage: usageText("90%", "90%")}
		o.Work = func(_ context.Context, wo isolate.WorkerOptions, paths ...string) ([]isolate.WorkerResult, error) {
			if err := Resume(home); err != nil {
				return nil, err
			}
			name := strings.TrimSuffix(filepath.Base(paths[0]), ".md")
			branch = "work/" + name
			git(t, wo.Root, "branch", branch)
			return []isolate.WorkerResult{{Name: name, Verdict: "PASS"}}, nil
		}

		if err := Run(o, false); err != nil {
			t.Fatalf("Run with Resume during worker failed: %v\n%s", err, out.String())
		}
		gotOut := out.String()
		if strings.Contains(gotOut, "auto disabled: its config changed") {
			t.Errorf("Resume during worker falsely triggered config tamper:\n%s", gotOut)
		}
		if !strings.Contains(gotOut, "PASS; branch "+branch+" kept") {
			t.Errorf("worker PASS branch not kept:\n%s", gotOut)
		}
		if !strings.Contains(gotOut, "2 of 2 projects checked") {
			t.Errorf("sweep did not continue to second project after Resume:\n%s", gotOut)
		}
		cfg, found, err := Load(home)
		if err != nil || !found || !cfg.Enabled || cfg.PausedUntil != "" {
			t.Fatalf("config after resume during worker = %+v found=%v err=%v", cfg, found, err)
		}
		if !unit.InstalledHere(home, "linux") {
			t.Error("OS timer removed after resume during worker")
		}
	})
}

func TestAutoWorkerConfigTamperStillFailsClosed(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name   string
		mutate func(t *testing.T, home string)
	}{
		{
			name: "enabled-flipped-false",
			mutate: func(t *testing.T, home string) {
				writeConfig(t, home, `{"enabled": false, "conversation_idle": "1h"}`)
			},
		},
		{
			name: "conversation-idle-changed",
			mutate: func(t *testing.T, home string) {
				writeConfig(t, home, `{"enabled": true, "conversation_idle": "2h"}`)
			},
		},
		{
			name: "corrupt-json",
			mutate: func(t *testing.T, home string) {
				writeConfig(t, home, `{not-json`)
			},
		},
		{
			name: "unknown-key",
			mutate: func(t *testing.T, home string) {
				writeConfig(t, home, `{"enabled": true, "conversation_idle": "1h", "rogue": true}`)
			},
		},
		{
			name: "invalid-paused-until",
			mutate: func(t *testing.T, home string) {
				writeConfig(t, home, `{"enabled": true, "conversation_idle": "1h", "paused_until": "2026-11-02T12:00:00+02:00"}`)
			},
		},
		{
			name: "empty-paused-until",
			mutate: func(t *testing.T, home string) {
				writeConfig(t, home, `{"enabled": true, "conversation_idle": "1h", "paused_until": ""}`)
			},
		},
		{
			name: "missing-config",
			mutate: func(t *testing.T, home string) {
				if err := os.Remove(ConfigPath(home)); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name: "symlink-config",
			mutate: func(t *testing.T, home string) {
				target := filepath.Join(t.TempDir(), "real.json")
				if err := os.WriteFile(target, []byte(`{"enabled":true,"conversation_idle":"1h","paused_until":"2026-11-01T16:00:00Z"}`), 0o600); err != nil {
					t.Fatal(err)
				}
				if err := os.Remove(ConfigPath(home)); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(target, ConfigPath(home)); err != nil {
					t.Fatal(err)
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			home := t.TempDir()
			root := idleDreamProject(t, home)
			writeConfig(t, home, validConfig)
			var out bytes.Buffer
			o := driftOpts(home, root, &out)
			o.Work = func(_ context.Context, _ isolate.WorkerOptions, paths ...string) ([]isolate.WorkerResult, error) {
				tc.mutate(t, home)
				name := strings.TrimSuffix(filepath.Base(paths[0]), ".md")
				return []isolate.WorkerResult{{Name: name, Verdict: "PASS"}}, nil
			}
			err := Run(o, false)
			if exit(err) != 1 || !strings.Contains(out.String(), "auto disabled: its config changed during a run") {
				t.Fatalf("tamper %s: err=%v out=%q", tc.name, err, out.String())
			}
			cfg, found, loadErr := Load(home)
			if loadErr != nil || !found || cfg.Enabled {
				t.Errorf("tamper %s left auto enabled: cfg=%+v found=%v err=%v", tc.name, cfg, found, loadErr)
			}
		})
	}

	t.Run("reason-real-config-stays-fail-closed", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		root := idleDreamProject(t, home)
		writeConfig(t, home, validConfig)
		var out bytes.Buffer
		o := driftOpts(home, root, &out)
		o.Work = func(_ context.Context, _ isolate.WorkerOptions, paths ...string) ([]isolate.WorkerResult, error) {
			if _, err := Pause(home, runAt, 4*time.Hour); err != nil {
				return nil, err
			}
			name := strings.TrimSuffix(filepath.Base(paths[0]), ".md")
			return []isolate.WorkerResult{{
				Name:    name,
				Verdict: "FAIL",
				Reasons: []string{isolate.ReasonRealConfig},
			}}, nil
		}
		err := Run(o, false)
		if exit(err) != 1 || !strings.Contains(out.String(), "auto disabled: its config changed during a run") {
			t.Fatalf("ReasonRealConfig: err=%v out=%q", err, out.String())
		}
		cfg, found, loadErr := Load(home)
		if loadErr != nil || !found || cfg.Enabled {
			t.Errorf("ReasonRealConfig left auto enabled: cfg=%+v found=%v err=%v", cfg, found, loadErr)
		}
	})
}

func TestAutoPreSweepPauseOrOffDuringIngestSkipsDream(t *testing.T) {
	t.Parallel()

	t.Run("pause-during-ingest-skips-dream", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		writeConfig(t, home, validConfig)
		var out bytes.Buffer
		var dreamCalls int
		var swept bool
		var bgRows []metrics.BackgroundRunRow
		o := runOpts(home, &out)
		o.Env = &fakeEnv{onTargets: func() { swept = true }}
		o.Ingest = func() (string, error) {
			if _, err := Pause(home, runAt, 2*time.Hour); err != nil {
				return "", err
			}
			return "metrics: 1", nil
		}
		o.Dream = func() error {
			dreamCalls++
			return nil
		}
		o.RecordBackgroundRun = func(row metrics.BackgroundRunRow) error {
			bgRows = append(bgRows, row)
			return nil
		}
		if err := Run(o, false); err != nil {
			t.Fatalf("Run: %v\n%s", err, out.String())
		}
		if dreamCalls != 0 || swept {
			t.Errorf("Pause during Ingest ran dream=%d or sweep=%v, want 0/false", dreamCalls, swept)
		}
		if !strings.Contains(out.String(), "G1 paused: until 2026-11-01T14:00:00Z, stopped before the sweep") {
			t.Errorf("output = %q", out.String())
		}
		if len(bgRows) != 1 || bgRows[0].Outcome != "skipped" || bgRows[0].HaltReason != "G1_PAUSED" {
			t.Errorf("background_runs = %+v, want skipped/G1_PAUSED", bgRows)
		}
	})

	t.Run("off-during-ingest-skips-dream", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		writeConfig(t, home, validConfig)
		var out bytes.Buffer
		var dreamCalls int
		var swept bool
		var bgRows []metrics.BackgroundRunRow
		o := runOpts(home, &out)
		o.Env = &fakeEnv{onTargets: func() { swept = true }}
		o.Ingest = func() (string, error) {
			writeConfig(t, home, `{"enabled": false, "conversation_idle": "1h"}`)
			return "metrics: 1", nil
		}
		o.Dream = func() error {
			dreamCalls++
			return nil
		}
		o.RecordBackgroundRun = func(row metrics.BackgroundRunRow) error {
			bgRows = append(bgRows, row)
			return nil
		}
		if err := Run(o, false); err != nil {
			t.Fatalf("Run: %v\n%s", err, out.String())
		}
		if dreamCalls != 0 || swept {
			t.Errorf("Off during Ingest ran dream=%d or sweep=%v, want 0/false", dreamCalls, swept)
		}
		if len(bgRows) != 1 || bgRows[0].Outcome != "skipped" || bgRows[0].HaltReason != "G1_SWITCH_OFF" {
			t.Errorf("background_runs = %+v, want skipped/G1_SWITCH_OFF", bgRows)
		}
	})
}

func TestAutoPreSweepDreamFailureWithSwitchOffRecordsG1SwitchOff(t *testing.T) {
	t.Parallel()

	t.Run("dream-failure-and-switch-off", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		writeConfig(t, home, validConfig)
		var out bytes.Buffer
		var swept bool
		var bgRows []metrics.BackgroundRunRow
		o := runOpts(home, &out)
		o.Env = &fakeEnv{onTargets: func() { swept = true }}
		o.Dream = func() error {
			writeConfig(t, home, `{"enabled": false, "conversation_idle": "1h"}`)
			return errors.New("dream exploded")
		}
		o.RecordBackgroundRun = func(row metrics.BackgroundRunRow) error {
			bgRows = append(bgRows, row)
			return nil
		}
		if err := Run(o, false); exit(err) != 1 {
			t.Fatalf("Run exit = %d (%v), want 1", exit(err), err)
		}
		if swept {
			t.Error("sweep ran after switch-off during dream")
		}
		if len(bgRows) != 1 || bgRows[0].Outcome != "fail" || bgRows[0].HaltReason != "G1_SWITCH_OFF" {
			t.Errorf("background_runs = %+v, want fail/G1_SWITCH_OFF", bgRows)
		}
	})

	t.Run("corrupt-config-during-dream-records-config-error", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		writeConfig(t, home, validConfig)
		var out bytes.Buffer
		var bgRows []metrics.BackgroundRunRow
		o := runOpts(home, &out)
		o.Dream = func() error {
			writeConfig(t, home, `{bad`)
			return nil
		}
		o.RecordBackgroundRun = func(row metrics.BackgroundRunRow) error {
			bgRows = append(bgRows, row)
			return nil
		}
		if err := Run(o, false); exit(err) != 1 {
			t.Fatalf("Run exit = %d (%v), want 1", exit(err), err)
		}
		if len(bgRows) != 1 || bgRows[0].Outcome != "fail" || bgRows[0].HaltReason != "CONFIG_ERROR" {
			t.Errorf("background_runs = %+v, want fail/CONFIG_ERROR", bgRows)
		}
	})
}
