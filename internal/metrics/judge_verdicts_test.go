package metrics

import (
	"path/filepath"
	"testing"
	"time"
	"unicode/utf8"
)

func TestV910InferWorkerAttribution(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	s := openT(t, Path(home))
	now := time.Now().UTC()
	projA := filepath.Join(t.TempDir(), "proj-a")
	projB := filepath.Join(t.TempDir(), "proj-b")
	staleProj := filepath.Join(t.TempDir(), "proj-stale")

	for _, row := range []struct {
		id, root, model, agent string
		ended                  int64
	}{
		{"S-RECENT", projA, "gemini-4-neon-high", "", now.Add(-10 * time.Minute).UnixMilli()},
		{"S-REV", projA, "claude-opus-5-5-high", "reviewer", now.Add(-2 * time.Minute).UnixMilli()},
		{"S-OTHER", projB, "claude-sonnet-5-5", "", now.Add(-5 * time.Minute).UnixMilli()},
		{"S-STALE", staleProj, "old-model", "", now.Add(-72 * time.Hour).UnixMilli()},
	} {
		if _, err := s.db.Exec(
			`INSERT INTO sessions(id, vendor, project_root, model, agent_type, started_at, ended_at) VALUES (?, 'agy', ?, ?, ?, ?, ?)`,
			row.id, row.root, row.model, row.agent, row.ended-60_000, row.ended,
		); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.db.Exec(
		`INSERT INTO work_waves(stamp, worker, project_root, state, model, updated_at) VALUES ('2026-11-23-0500', 'slice-wave', ?, 'PASS', 'gemini-4-carbon-high', ?)`,
		projA, now.Add(-5*time.Minute).Unix(),
	); err != nil {
		t.Fatal(err)
	}
	s.Close()

	// Branch target must resolve via project_root + recent window, ignoring judge subagent.
	mod, sid := InferWorkerAttribution(home, projA, "work/v910-p9-slice")
	if mod != "gemini-4-neon-high" || sid != "S-RECENT" {
		t.Fatalf("InferWorkerAttribution(branch target) = (%q, %q), want (gemini-4-neon-high, S-RECENT)", mod, sid)
	}

	// Empty target still resolves via project_root + recent window.
	mod, sid = InferWorkerAttribution(home, projA, "")
	if mod != "gemini-4-neon-high" || sid != "S-RECENT" {
		t.Fatalf("InferWorkerAttribution(empty target) = (%q, %q), want (gemini-4-neon-high, S-RECENT)", mod, sid)
	}

	// Explicit work_waves worker match takes precedence for model.
	mod, _ = InferWorkerAttribution(home, projA, "work/slice-wave")
	if mod != "gemini-4-carbon-high" {
		t.Fatalf("InferWorkerAttribution(wave worker) = %q, want gemini-4-carbon-high", mod)
	}

	// Must-fail: stale session outside recent window is NOT attributed.
	if mod, sid := InferWorkerAttribution(home, staleProj, "work/old-slice"); mod != "" || sid != "" {
		t.Errorf("stale session was attributed: (%q, %q), want empty", mod, sid)
	}

	// Must-fail: unrelated project with no sessions returns empty.
	if mod, sid := InferWorkerAttribution(home, filepath.Join(t.TempDir(), "unknown"), "work/x"); mod != "" || sid != "" {
		t.Errorf("unrelated project attributed: (%q, %q), want empty", mod, sid)
	}
}

func TestClipPrintableUTF8Bounds(t *testing.T) {
	t.Parallel()
	cases := []struct {
		in     string
		maxLen int
		want   string
	}{
		{"  αβγ  ", 4, "αβ"},
		{"αβγ", 3, "α"},
		{"αβγ", 0, ""},
		{"abc", -1, ""},
		{"ok", 10, "ok"},
	}
	for _, tc := range cases {
		got := clipPrintable(tc.in, tc.maxLen)
		if got != tc.want || !utf8.ValidString(got) {
			t.Errorf("clipPrintable(%q, %d) = %q (valid=%v), want %q", tc.in, tc.maxLen, got, utf8.ValidString(got), tc.want)
		}
	}
}

func TestJudgeVerdictsExcludeSandboxSmoke(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		path string
		want bool
	}{
		// Must-exclude: sandbox/eval/smoke/probe segments and ~/.config/fyr/eval/.
		{"/.agents/scratch/foo", true},
		{".agents/scratch/run-1", true},
		{"/home/u/workspace/fyr/.agents/scratch/smoke-1", true},
		{"/home/u/workspace/fyr/.agents/scratch", true},
		{"/fyr-eval/trial-1", true},
		{"/home/u/.config/fyr/dev/fyr-eval/trial-1", true},
		{"/home/u/.config/fyr/dev/fyr-eval", true},
		{"~/.config/fyr/eval/trial-1", true},
		{"/home/u/.config/fyr/eval/trial-1", true},
		{"/home/u/.config/fyr/eval", true},
		{"~/sandbox/fyr-auto/run-1", true},
		{"/home/u/sandbox/fyr-auto/run-1", true},
		{"/home/u/workspace/smoke-foo", true},
		{"smoke-foo", true},
		{"/home/u/workspace/real-home-smoke-1", true},
		{"real-home-smoke-1", true},
		{"/home/u/workspace/probes/run-1", true},
		{"/home/u/workspace/fyr-agy-probes-1/run", true},
		{`C:\repo\.agents\scratch\run`, true},
		{`C:\dev\fyr-eval\trial`, true},
		// Must-exclude: anchored system-temp prefixes (Linux + macOS parity).
		{"/tmp/foo", true},
		{"/tmp/smoke-repo", true},
		{"/tmp", true},
		{"/private/tmp/foo", true},
		{"/private/tmp", true},
		{"/var/tmp/sub", true},
		{"/var/folders/ab/cd/T/foo", true},
		{"/private/var/folders/ab/cd/T/foo", true},
		// Must-keep: real repos including non-anchored tmp segments and prefix lookalikes.
		{"/home/u/workspace/fyr", false},
		{"/home/u/workspace/tmp/app", false},
		{"/home/u/workspace/tmp-notes", false},
		{"/home/u/workspace/tmp-app", false},
		{"/home/u/workspace/my-tmp/repo", false},
		{"/home/u/workspace/fyr-eval-docs", false},
		{"/home/u/workspace/fyr-eval-notes", false},
		{"/home/u/workspace/.agents/rules", false},
		{"", false},
	} {
		if got := isSandboxJudgeProject(tc.path); got != tc.want {
			t.Errorf("isSandboxJudgeProject(%q) = %v, want %v", tc.path, got, tc.want)
		}
	}

	s := openT(t, Path(t.TempDir()))
	baseTS := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	seed := []struct {
		root    string
		target  string
		verdict string
	}{
		{"/home/u/workspace/fyr", "work/real-1", "PASS"},
		{"/home/u/workspace/tmp/app", "work/real-2", "FAIL"},
		{"/home/u/workspace/fyr-eval-docs", "work/real-3", "PASS"},
		{"/home/u/workspace/fyr/.agents/scratch/smoke-1", "work/smoke-1", "FAIL"},
		{"/home/u/.config/fyr/eval/trial-9", "work/eval-1", "FAIL"},
		{"/home/u/sandbox/fyr-auto/run-1", "work/sandbox-1", "FAIL"},
		{"/tmp/judge-smoke-wt", "work/tmp-1", "FAIL"},
		{"/var/folders/ab/cd/T/judge-smoke", "work/mac-tmp-1", "FAIL"},
	}
	for i, tc := range seed {
		if err := s.RecordJudgeVerdict(JudgeVerdictRow{
			TS:            baseTS.Add(time.Duration(i) * time.Minute).UnixMilli(),
			ProjectRoot:   tc.root,
			Target:        tc.target,
			Model:         "claude-opus-5-5-high",
			CriterionHash: "h1",
			Verdict:       tc.verdict,
		}); err != nil {
			t.Fatalf("seed %s: %v", tc.target, err)
		}
	}

	since := baseTS.Add(-time.Hour)
	now := baseTS.Add(time.Hour)
	globalRows, err := s.JudgeVerdicts("", since, now)
	if err != nil {
		t.Fatalf("JudgeVerdicts global: %v", err)
	}
	if len(globalRows) != 3 {
		t.Fatalf("global JudgeVerdicts len=%d, want 3 (got %+v)", len(globalRows), globalRows)
	}
	wantKeep := map[string]bool{
		"/home/u/workspace/fyr":           true,
		"/home/u/workspace/tmp/app":       true,
		"/home/u/workspace/fyr-eval-docs": true,
	}
	for _, r := range globalRows {
		if !wantKeep[r.ProjectRoot] {
			t.Errorf("global JudgeVerdicts leaked sandbox row: %+v", r)
		}
	}

	// Explicit project != "" query MUST preserve matching sandbox rows unchanged.
	for _, proj := range []string{
		"/home/u/workspace/fyr/.agents/scratch/smoke-1",
		"/home/u/.config/fyr/eval/trial-9",
		"/home/u/sandbox/fyr-auto/run-1",
		"/tmp/judge-smoke-wt",
		"/var/folders/ab/cd/T/judge-smoke",
	} {
		rows, err := s.JudgeVerdicts(proj, since, now)
		if err != nil {
			t.Fatalf("JudgeVerdicts(%q): %v", proj, err)
		}
		if len(rows) != 1 || rows[0].ProjectRoot != proj {
			t.Fatalf("JudgeVerdicts(%q) = %+v, want 1 preserved sandbox row", proj, rows)
		}
	}
}
