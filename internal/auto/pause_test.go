package auto

import (
	"bytes"
	"context"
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
