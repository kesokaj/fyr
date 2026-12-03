package brain

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/kesokaj/fyr/internal/harness"
)

func TestResumeGolden(t *testing.T) {
	t.Parallel()
	dir := repo(t)
	home := t.TempDir()
	writeFile := func(name, content string) {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeFile("AGENTS.md", "# AGENTS.md — demo\n\nFollow the trail.\n")
	writeFile("PRD.md", "# PRD.md\n\n## Must\n- R1: Demo.\n")
	writeFile("TODO.md", "# TODO.md\n\n## Now\n\n- [ ] Step 1\n- [x] Step 0\n\n## Next\n\n- Later\n")

	day := func(d int) Options {
		return Options{
			Home: home,
			Dir:  dir,
			Now:  func() time.Time { return time.Date(2026, 11, d, 10, 0, 0, 0, time.UTC) },
		}
	}

	add(t, day(1), "plan", "Closed plan", "- [x] Done", "id", "PLAN-2026-11-01-closed")
	add(t, day(2), "plan", "Open plan", "- [ ] Task A\n- [x] Task B", "id", "PLAN-2026-11-02-open")
	add(t, day(2), "bug", "Open bug", "Fix it", "id", "BUG-001", "status", "open")
	add(t, day(2), "spec", "Current spec", "Spec body", "id", "SPEC-demo-api", "status", "current")
	add(t, day(1), "handoff", "Older handoff", "Old summary", "id", "HANDOFF-2026-11-01-old")
	add(t, day(3), "handoff", "Newest handoff", "## Summary\nReady for Step 1.", "id", "HANDOFF-2026-11-03-new")
	add(t, day(1), "change", "Change one", "Body 1", "id", "CHANGE-2026-11-01-one")
	add(t, day(2), "change", "Change two", "Body 2", "id", "CHANGE-2026-11-02-two")
	add(t, day(3), "change", "Change three", "Body 3", "id", "CHANGE-2026-11-03-three")
	add(t, day(4), "change", "Change four", "Body 4", "id", "CHANGE-2026-11-04-four")
	if _, err := MemoryAdd(day(3), MemoryEntry{
		Type:        "project",
		Name:        "table-tests",
		Description: "Prefer table-driven tests",
	}, strings.NewReader("Use subtests for edge cases.")); err != nil {
		t.Fatal(err)
	}
	add(t, day(2), "memory", "Retired note", "type: user\n\nOld detail", "id", "MEMORY-retired", "status", "retired")

	got, err := ResumeWithOptions(day(4), ResumeOptions{Full: true})
	if err != nil {
		t.Fatalf("Resume: %v", err)
	}
	want := strings.Join([]string{
		"## AGENTS.md",
		"# AGENTS.md — demo",
		"",
		"Follow the trail.",
		"",
		"## Open records",
		"SPEC-demo-api  spec  current  2026-11-02  Current spec",
		"PLAN-2026-11-02-open  plan  open  2026-11-02  Open plan",
		"BUG-001  bug  open  2026-11-02  Open bug",
		"",
		"## Newest handoff",
		"HANDOFF-2026-11-03-new  handoff  -  2026-11-03  Newest handoff",
		"## Summary",
		"Ready for Step 1.",
		"",
		"## TODO.md Now",
		"## Now",
		"",
		"- [ ] Step 1",
		"- [x] Step 0",
		"",
		"## Open plans",
		"PLAN-2026-11-02-open  plan  open  2026-11-02  Open plan",
		"- [ ] Task A",
		"- [x] Task B",
		"",
		"## Recent changes",
		"CHANGE-2026-11-04-four  change  closed  2026-11-04  Change four",
		"Body 4",
		"",
		"CHANGE-2026-11-03-three  change  closed  2026-11-03  Change three",
		"Body 3",
		"",
		"CHANGE-2026-11-02-two  change  closed  2026-11-02  Change two",
		"Body 2",
		"",
		"## Memory",
		"- table-tests (semantic, 1.00) — Prefer table-driven tests",
		"",
	}, "\n")
	if got != want {
		t.Fatalf("Resume golden mismatch:\ngot:\n%s\nwant:\n%s", got, want)
	}
}

func TestResumeReadOnlyDoesNotCreateDB(t *testing.T) {
	t.Parallel()
	dir := repo(t)
	home := t.TempDir()
	out, err := Resume(opts(dir, home))
	if err != nil {
		t.Fatalf("Resume: %v", err)
	}
	if _, err := os.Stat(Path(home)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("brain.db created by read-only Resume: err=%v", err)
	}
	for _, want := range []string{
		"(missing: AGENTS.md)",
		"(missing: PRD.md)",
		"## Open records\n(none)",
		"## Newest handoff\n(none)",
		"## TODO.md Now\n(missing: TODO.md)",
		"## Open plans\n(none)",
		"## Recent changes\n(none)",
		"## Memory\n(none)",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
}

func TestResumeFileEraNoticeAndTrailFallback(t *testing.T) {
	t.Parallel()
	dir := repo(t)
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "docs", "handoffs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "docs", "handoffs", "2026-10-01-init.md"), []byte("# Handoff\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := Resume(opts(dir, home))
	if err != nil {
		t.Fatalf("Resume file-era: %v", err)
	}
	if !strings.Contains(out, "(trail is still files; run 'fyr record import')") {
		t.Errorf("expected file-era notice in:\n%s", out)
	}

	// Write a trail.jsonl in a clean checkout and verify Resume reads it without creating brain.db.
	dir2 := repo(t)
	exportHome := t.TempDir()
	add(t, opts(dir2, exportHome), "handoff", "Exported handoff", "Trail body", "id", "HANDOFF-2026-10-25-exp")
	if _, err := Export(opts(dir2, exportHome)); err != nil {
		t.Fatal(err)
	}
	out2, err := Resume(opts(dir2, home))
	if err != nil {
		t.Fatalf("Resume trail fallback: %v", err)
	}
	if _, err := os.Stat(Path(home)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("brain.db created during trail fallback: err=%v", err)
	}
	if !strings.Contains(out2, "HANDOFF-2026-10-25-exp  handoff  -  2026-10-25  Exported handoff\nTrail body") {
		t.Errorf("trail fallback missing exported handoff:\n%s", out2)
	}
}

func TestResumeRefusesNonCheckout(t *testing.T) {
	t.Parallel()
	_, err := Resume(opts(t.TempDir(), t.TempDir()))
	if !IsRefusal(err) {
		t.Fatalf("err = %v, want IsRefusal", err)
	}
	dir := repo(t)
	home := t.TempDir()
	target := filepath.Join(t.TempDir(), "secret.md")
	if err := os.WriteFile(target, []byte("secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"AGENTS.md", "TODO.md"} {
		link := filepath.Join(dir, name)
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
		_, err := Resume(opts(dir, home))
		_ = os.Remove(link)
		if err == nil {
			t.Fatalf("Resume followed symlinked %s, want error", name)
		}
	}
}

func TestResumeDailyHealthDigestAndFailOpen(t *testing.T) {
	t.Parallel()
	dir := repo(t)
	home := t.TempDir()
	digestPath := filepath.Join(home, harness.StateDir, "reports", "latest-daily-digest.json")
	if err := os.MkdirAll(filepath.Dir(digestPath), 0o700); err != nil {
		t.Fatal(err)
	}

	payload := `{"day":"2026-11-21","verdict":"regressing","actions":[{"signal_id":"sig:global:search_grep_low","action_scope":"auto_skill","status":"still_regressing","install_pending":true,"revert_cmd":"git revert abc1234"}],"signals":[{"signal_id":"sig:global:pre_invocation_timeouts","severity":"high","rule":"pre_invocation_timeouts","action_scope":"propose_only","recommended_action":"Propose fast-path fix"}]}`
	if err := os.WriteFile(digestPath, []byte(payload), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := Resume(opts(dir, home))
	if err != nil {
		t.Fatalf("Resume with digest: %v", err)
	}
	for _, want := range []string{
		"## Daily Health & Auto Actions",
		"Direction: regressing (2026-11-21)",
		"I did: sig:global:search_grep_low [auto_skill/still_regressing] [install_pending] (git revert abc1234)",
		"We need to do: [high/propose_only] pre_invocation_timeouts (sig:global:pre_invocation_timeouts) — Propose fast-path fix",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("Resume missing %q:\n%s", want, out)
		}
	}

	// Cap at 1500 bytes and keep valid UTF-8.
	longAct := strings.Repeat("日本語─fix ", 250)
	bloated := `{"day":"2026-11-21","verdict":"regressing","signals":[{"signal_id":"sig:global:r1","severity":"high","rule":"r1","action_scope":"propose_only","recommended_action":"` + longAct + `"}]}`
	if err := os.WriteFile(digestPath, []byte(bloated), 0o600); err != nil {
		t.Fatal(err)
	}
	outCap, err := Resume(opts(dir, home))
	if err != nil {
		t.Fatalf("Resume bloated digest: %v", err)
	}
	idx := strings.Index(outCap, "\n## Daily Health & Auto Actions")
	if idx < 0 {
		t.Fatalf("missing daily section in:\n%s", outCap)
	}
	sec := outCap[idx:]
	if len(sec) > 1500 || !utf8.ValidString(sec) {
		t.Fatalf("daily section invalid: len=%d validUTF8=%v", len(sec), utf8.ValidString(sec))
	}

	// Fail-open on corrupt, oversized, and symlinked latest-daily-digest.json.
	for _, setup := range []func(){
		func() { _ = os.WriteFile(digestPath, []byte("{bad json"), 0o600) },
		func() { _ = os.WriteFile(digestPath, bytes.Repeat([]byte("x"), (64<<10)+10), 0o600) },
		func() {
			_ = os.Remove(digestPath)
			tgt := filepath.Join(t.TempDir(), "secret.json")
			_ = os.WriteFile(tgt, []byte(payload), 0o600)
			_ = os.Symlink(tgt, digestPath)
		},
	} {
		setup()
		res, rerr := Resume(opts(dir, home))
		if rerr != nil {
			t.Fatalf("Resume fail-open errored: %v", rerr)
		}
		if strings.Contains(res, "## Daily Health & Auto Actions") {
			t.Errorf("Resume fail-open leaked section:\n%s", res)
		}
	}
}

func TestResumeCompactAndFull(t *testing.T) {
	t.Parallel()
	dir := repo(t)
	home := t.TempDir()
	writeFile := func(name, content string) {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	agentsBody := "# AGENTS.md — demo\n\nSecret sentinel AGENTS_BODY_SENTINEL.\n"
	writeFile("AGENTS.md", agentsBody)
	writeFile("PRD.md", "# PRD.md\n\n## Must\n- R1: Demo.\n")
	writeFile("TODO.md", "# TODO.md\n\n## Now\n\n- [ ] Phase 2 task\n")
	writeFile("tracked.go", "package tracked\n// v1\n")

	day := func(d int) Options {
		return Options{
			Home: home,
			Dir:  dir,
			Now:  func() time.Time { return time.Date(2026, 11, d, 10, 0, 0, 0, time.UTC) },
		}
	}

	handoffBody := "# Handoff — Release Prep\n\nStatus: ready for phase 2.\n\n## Completed\n" +
		strings.Repeat("- Completed item 日本語─entry with filler text.\n", 140) +
		"\n## Next Steps\n- Run Phase 2 immediately.\n\n## Kickoff\nProceed with Phase 2 without asking.\n"
	add(t, day(3), "handoff", "Large handoff", handoffBody, "id", "HANDOFF-2026-11-03-big")

	planBody := "# Big Plan\n\nOverview text.\n\n" +
		"### Phase 1 — Done (after: none)\n- [x] Task 1\n\n" +
		"### Phase 2 — Active (after: Phase 1)\n- [ ] Task 2\n\n" +
		"## Details\n" + strings.Repeat("Plan detail line 日本語─filler for size cap testing.\n", 120) +
		"PLAN_TAIL_SENTINEL\n"
	add(t, day(3), "plan", "Big open plan", planBody, "id", "PLAN-2026-11-03-big")

	for i, name := range []string{"one", "two", "three", "four"} {
		add(t, day(i+1), "change", "Change "+name, "CHANGE_BODY_"+name, "id", "CHANGE-2026-11-0"+string(rune('1'+i))+"-"+name)
	}

	// Add 12 non-stale semantic memories plus 1 stale semantic memory pinned to tracked.go.
	if _, err := MemoryAdd(day(2), MemoryEntry{
		Type: "project", Name: "stale-pin", Description: "Pinned to tracked.go before edit",
	}, strings.NewReader("See tracked.go for details.")); err != nil {
		t.Fatal(err)
	}
	writeFile("tracked.go", "package tracked\n// v2 modified so stale-pin is stale\n")
	for i := 1; i <= 12; i++ {
		slug := "mem-" + string(rune('a'+i-1))
		if _, err := MemoryAdd(day(3), MemoryEntry{
			Type:        "project",
			Name:        slug,
			Description: "Active memory rule " + slug + " " + strings.Repeat("detail ", 10),
		}, strings.NewReader("Body for "+slug)); err != nil {
			t.Fatal(err)
		}
	}

	compact, err := Resume(day(5))
	if err != nil {
		t.Fatalf("Resume compact: %v", err)
	}
	if !utf8.ValidString(compact) {
		t.Fatal("compact resume is not valid UTF-8")
	}

	// 1. AGENTS.md is 1-line status with byte size, omitting file body.
	wantAgents := fmt.Sprintf("## AGENTS.md\npresent (%d B; loaded in system rules)\n", len(agentsBody))
	if !strings.Contains(compact, wantAgents) {
		t.Errorf("compact missing 1-line AGENTS.md status %q:\n%s", wantAgents, compact)
	}
	if strings.Contains(compact, "AGENTS_BODY_SENTINEL") {
		t.Errorf("compact leaked full AGENTS.md body:\n%s", compact)
	}

	// 2. Recent changes are 1-line summaries (3 newest), omitting bodies.
	for _, want := range []string{"CHANGE-2026-11-04-four", "CHANGE-2026-11-03-three", "CHANGE-2026-11-02-two"} {
		if !strings.Contains(compact, want) {
			t.Errorf("compact missing recent change %q", want)
		}
	}
	for _, forbid := range []string{"CHANGE_BODY_four", "CHANGE_BODY_three", "CHANGE_BODY_two", "CHANGE-2026-11-01-one"} {
		if strings.Contains(compact, forbid) {
			t.Errorf("compact leaked change body/4th change %q", forbid)
		}
	}

	// 3. Newest handoff capped at <= 4096 B, preserving header and Next Steps / Kickoff.
	handoffSec := extractResumeSection(t, compact, "## Newest handoff", "\n## TODO.md Now")
	if len(handoffSec) > 4096 {
		t.Errorf("compact handoff section = %d B, want <= 4096 B", len(handoffSec))
	}
	for _, want := range []string{"HANDOFF-2026-11-03-big", "# Handoff — Release Prep", "## Next Steps", "Run Phase 2 immediately.", "## Kickoff"} {
		if !strings.Contains(handoffSec, want) {
			t.Errorf("compact handoff missing %q:\n%s", want, handoffSec)
		}
	}

	// 4. Open plans capped at <= 3072 B, preserving ReadyPhasesLine.
	planSec := extractResumeSection(t, compact, "## Open plans", "\n## Recent changes")
	if len(planSec) > 3072 {
		t.Errorf("compact open plans section = %d B, want <= 3072 B", len(planSec))
	}
	for _, want := range []string{"PLAN-2026-11-03-big", "Ready phases: Phase 2 — Active"} {
		if !strings.Contains(planSec, want) {
			t.Errorf("compact open plans missing %q:\n%s", want, planSec)
		}
	}
	if strings.Contains(planSec, "PLAN_TAIL_SENTINEL") {
		t.Errorf("compact open plans did not truncate oversized tail")
	}

	// 5. Memory capped at top-10 non-stale and <= 2560 B.
	memSec := extractResumeSection(t, compact, "## Memory", "")
	if len(memSec) > 2560 {
		t.Errorf("compact memory section = %d B, want <= 2560 B", len(memSec))
	}
	if strings.Contains(memSec, "stale-pin") || strings.Contains(memSec, "[STALE:") {
		t.Errorf("compact memory included stale memory:\n%s", memSec)
	}
	memBullets := 0
	for _, line := range strings.Split(memSec, "\n") {
		if strings.HasPrefix(line, "- ") {
			memBullets++
		}
	}
	if memBullets > 10 || memBullets == 0 {
		t.Errorf("compact memory bullets = %d, want 1..10:\n%s", memBullets, memSec)
	}
	if !strings.Contains(memSec, "(… ") {
		t.Errorf("compact memory missing overflow notice:\n%s", memSec)
	}

	// 6. Full mode preserves verbatim legacy output.
	full, err := ResumeWithOptions(day(5), ResumeOptions{Full: true})
	if err != nil {
		t.Fatalf("Resume full: %v", err)
	}
	for _, want := range []string{
		"AGENTS_BODY_SENTINEL",
		"CHANGE_BODY_four",
		"CHANGE_BODY_three",
		"CHANGE_BODY_two",
		"PLAN_TAIL_SENTINEL",
		"stale-pin",
		"[STALE: tracked.go",
		"Completed item 日本語─entry",
	} {
		if !strings.Contains(full, want) {
			t.Errorf("full resume missing legacy content %q", want)
		}
	}

	// 7. Oversized handoff without Next Steps headings still respects 4096 B cap and UTF-8.
	plainBody := "# Plain Handoff\n" + strings.Repeat("Line with UTF-8 — bullet.\n", 260)
	add(t, day(4), "handoff", "Plain huge handoff", plainBody, "id", "HANDOFF-2026-11-04-plain")
	compactPlain, err := Resume(day(5))
	if err != nil {
		t.Fatalf("Resume plain huge handoff: %v", err)
	}
	plainSec := extractResumeSection(t, compactPlain, "## Newest handoff", "\n## TODO.md Now")
	if len(plainSec) > 4096 || !utf8.ValidString(plainSec) {
		t.Errorf("plain huge handoff invalid: len=%d validUTF8=%v", len(plainSec), utf8.ValidString(plainSec))
	}
	if !strings.Contains(plainSec, "HANDOFF-2026-11-04-plain") {
		t.Errorf("plain huge handoff lost record header:\n%s", plainSec)
	}
}

func extractResumeSection(t *testing.T, text, header, nextHeader string) string {
	t.Helper()
	_, after, ok := strings.Cut(text, header+"\n")
	if !ok {
		t.Fatalf("missing section %q in:\n%s", header, text)
	}
	if nextHeader == "" {
		return after
	}
	sec, _, ok := strings.Cut(after, nextHeader)
	if !ok {
		t.Fatalf("missing next section %q after %q", nextHeader, header)
	}
	return sec
}
