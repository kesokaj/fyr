package brain

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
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
	if err := os.WriteFile(filepath.Join(dir, "docs", "handoffs", "HANDOFF-2026-10-01-init.md"), []byte("# Handoff\n"), 0o600); err != nil {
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

func TestResumeSanitizesAgentsAndTodoNow(t *testing.T) {
	t.Parallel()
	dir := repo(t)
	home := t.TempDir()
	agentsBody := "# AGENTS.md — demo\n\tKeep tabs.\nEvil \x1b[31mRED\x1b[0m \u009b2J \u202eSPOOF\u202c\n"
	todoBody := "# TODO.md\n\n## Now\n\n- [ ] Clean — item\tkept\n- [ ] Bad \x1b[32mTASK\x1b[0m \u009b31m \u202eEVIL\u202c\n\n## Next\n\n- Later\n"
	if err := os.WriteFile(filepath.Join(dir, "AGENTS.md"), []byte(agentsBody), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "PRD.md"), []byte("# PRD.md\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "TODO.md"), []byte(todoBody), 0o600); err != nil {
		t.Fatal(err)
	}

	unsafe := "\x1b\u009b\u202e\u202c"

	compact, err := Resume(opts(dir, home))
	if err != nil {
		t.Fatalf("Resume compact: %v", err)
	}
	wantCompactAgents := fmt.Sprintf("## AGENTS.md\npresent (%d B; loaded in system rules)\n", len(agentsBody))
	if !strings.Contains(compact, wantCompactAgents) {
		t.Errorf("compact AGENTS.md summary changed:\n%s", compact)
	}
	if strings.Contains(compact, "SPOOF") {
		t.Errorf("compact mode leaked AGENTS.md body:\n%s", compact)
	}
	compactTodo := extractResumeSection(t, compact, "## TODO.md Now", "\n## Open plans")
	if strings.ContainsAny(compactTodo, unsafe) {
		t.Errorf("compact TODO.md Now emitted unsanitized control/bidi runes:\n%q", compactTodo)
	}
	for _, want := range []string{"- [ ] Clean — item\tkept", "- [ ] Bad ?[32mTASK?[0m ?31m ?EVIL?"} {
		if !strings.Contains(compactTodo, want) {
			t.Errorf("compact TODO.md Now missing %q:\n%q", want, compactTodo)
		}
	}

	full, err := ResumeWithOptions(opts(dir, home), ResumeOptions{Full: true})
	if err != nil {
		t.Fatalf("Resume full: %v", err)
	}
	fullAgents := extractResumeSection(t, full, "## AGENTS.md", "\n## Open records")
	if strings.ContainsAny(fullAgents, unsafe) {
		t.Errorf("full AGENTS.md emitted unsanitized control/bidi runes:\n%q", fullAgents)
	}
	wantFullAgents := "# AGENTS.md — demo\n\tKeep tabs.\nEvil ?[31mRED?[0m ?2J ?SPOOF?\n"
	if fullAgents != wantFullAgents {
		t.Errorf("full AGENTS.md = %q, want %q", fullAgents, wantFullAgents)
	}
	fullTodo := extractResumeSection(t, full, "## TODO.md Now", "\n## Open plans")
	if strings.ContainsAny(fullTodo, unsafe) {
		t.Errorf("full TODO.md Now emitted unsanitized control/bidi runes:\n%q", fullTodo)
	}

	// Edge cases: empty AGENTS.md and AGENTS.md without trailing newline.
	for _, tc := range []struct {
		name string
		raw  string
		want string
	}{
		{"empty", "", "\n"},
		{"no_trailing_nl", "No newline \x1b[1mbold", "No newline ?[1mbold\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(filepath.Join(dir, "AGENTS.md"), []byte(tc.raw), 0o600); err != nil {
				t.Fatal(err)
			}
			out, err := ResumeWithOptions(opts(dir, home), ResumeOptions{Full: true})
			if err != nil {
				t.Fatalf("Resume full (%s): %v", tc.name, err)
			}
			sec := extractResumeSection(t, out, "## AGENTS.md", "\n## Open records")
			if sec != tc.want {
				t.Errorf("full AGENTS.md (%s) = %q, want %q", tc.name, sec, tc.want)
			}
		})
	}
}

func TestResumeSanitizesPlanReadyPhasesAndFullBody(t *testing.T) {
	t.Parallel()
	unsafe := "\x1b\u009b\u202e\u202c"

	// 1. Direct ReadyPhasesLine and writePlanRecordFull with C0, C1, and bidi escapes.
	rawPlanBody := "### Phase 1 — \x1b[31mRed\x1b[0m \u009b2J \u202eSpoof\u202c (after: none)\n" +
		"- [ ] Task \x1b[33mwarn\x1b[0m\tkeep-tab \u202ebidi\u202c\n\n" +
		"### Phase 2 — Clean — UTF8 (after: none)\n" +
		"- [ ] Safe task\n"
	ready := ReadyPhasesLine(rawPlanBody)
	if strings.ContainsAny(ready, unsafe) {
		t.Errorf("ReadyPhasesLine leaked unsafe runes: %q", ready)
	}
	wantReady := "Ready phases: Phase 1 — ?[31mRed?[0m ?2J ?Spoof?, Phase 2 — Clean — UTF8"
	if ready != wantReady {
		t.Errorf("ReadyPhasesLine = %q, want %q", ready, wantReady)
	}

	var pb strings.Builder
	writePlanRecordFull(&pb, Record{
		ID:     "PLAN-2026-12-04-sec",
		Kind:   "plan",
		Status: "open",
		Date:   "2026-12-04",
		Title:  "Plan title",
		Body:   rawPlanBody,
	})
	planOut := pb.String()
	if strings.ContainsAny(planOut, unsafe) {
		t.Errorf("writePlanRecordFull leaked unsafe runes:\n%q", planOut)
	}
	for _, want := range []string{
		wantReady,
		"- [ ] Task ?[33mwarn?[0m\tkeep-tab ?bidi?",
		"### Phase 2 — Clean — UTF8 (after: none)",
	} {
		if !strings.Contains(planOut, want) {
			t.Errorf("writePlanRecordFull missing %q:\n%q", want, planOut)
		}
	}

	// 2. End-to-end Resume (compact and --full) for a stored open plan containing C1 & bidi runes.
	dir := repo(t)
	home := t.TempDir()
	storedBody := "### Phase 1 — \u009b31mC1\u009b0m \u202eBidi\u202c (after: none)\n- [ ] Step \u009b2J \u202eFlip\u202c\n"
	add(t, opts(dir, home), "plan", "Stored plan", storedBody, "id", "PLAN-2026-12-04-stored")

	for _, fullMode := range []bool{false, true} {
		out, err := ResumeWithOptions(opts(dir, home), ResumeOptions{Full: fullMode})
		if err != nil {
			t.Fatalf("Resume(full=%v): %v", fullMode, err)
		}
		sec := extractResumeSection(t, out, "## Open plans", "\n## Recent changes")
		if strings.ContainsAny(sec, unsafe) {
			t.Errorf("Resume(full=%v) Open plans leaked C1/bidi runes:\n%q", fullMode, sec)
		}
		if !strings.Contains(sec, "Ready phases: Phase 1 — ?31mC1?0m ?Bidi?") {
			t.Errorf("Resume(full=%v) missing sanitized Ready phases:\n%q", fullMode, sec)
		}
		if !strings.Contains(sec, "- [ ] Step ?2J ?Flip?") {
			t.Errorf("Resume(full=%v) missing sanitized plan body:\n%q", fullMode, sec)
		}
	}
}

func TestResumeMemoryRejectsIntermediateSymlinkDirsAndPreservesParentSymlink(t *testing.T) {
	t.Parallel()
	outside := t.TempDir()
	secretPath := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(secretPath, []byte("external secret payload\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	realParent := t.TempDir()
	realRepo := filepath.Join(realParent, "repo")
	if err := os.MkdirAll(filepath.Join(realRepo, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(realRepo, "nested"), 0o755); err != nil {
		t.Fatal(err)
	}
	legitBytes := []byte("package sub\n// legitimate file\n")
	if err := os.WriteFile(filepath.Join(realRepo, "sub", "legit.go"), legitBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	// External intermediate symlinked directories (direct and nested).
	if err := os.Symlink(outside, filepath.Join(realRepo, "extlink")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(realRepo, "nested", "extlink")); err != nil {
		t.Fatal(err)
	}
	// In-repo intermediate symlinked directory and direct leaf symlink.
	if err := os.Symlink("sub", filepath.Join(realRepo, "inlink")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secretPath, filepath.Join(realRepo, "leaf.txt")); err != nil {
		t.Fatal(err)
	}
	// Legitimate parent symlink above top (simulating /var -> /private/var).
	parentLink := filepath.Join(t.TempDir(), "parent-link")
	if err := os.Symlink(realParent, parentLink); err != nil {
		t.Fatal(err)
	}
	viaParentTop := filepath.Join(parentLink, "repo")

	// 1. appendRepoFilePinsBounded must NOT hash/pin through any symlinked dir or leaf.
	for _, badRef := range []string{
		"extlink/secret.txt",
		"nested/extlink/secret.txt",
		"inlink/legit.go",
		"leaf.txt",
	} {
		body := "Check " + badRef + " carefully."
		if got := appendRepoFilePinsBounded(realRepo, "title", body, maxBody); got != body {
			t.Errorf("appendRepoFilePinsBounded pinned symlinked path %q: got %q", badRef, got)
		}
		if got := appendRepoFilePinsBounded(viaParentTop, "title", body, maxBody); got != body {
			t.Errorf("appendRepoFilePinsBounded(viaParentTop) pinned symlinked path %q: got %q", badRef, got)
		}
	}

	// 2. MemoryStalenessTag must NOT emit STALE or hash through any symlinked dir or leaf.
	for _, badRef := range []string{
		"extlink/secret.txt",
		"nested/extlink/secret.txt",
		"inlink/legit.go",
		"leaf.txt",
	} {
		rec := Record{
			ID:    "MEMORY-sym-escape",
			Kind:  "memory",
			Title: "Symlink test",
			Body:  "See " + badRef + " sha256:0000000",
		}
		if tag := MemoryStalenessTag(realRepo, rec); tag != "" {
			t.Errorf("MemoryStalenessTag(%q) = %q, want empty", badRef, tag)
		}
		if tag := MemoryStalenessTag(viaParentTop, rec); tag != "" {
			t.Errorf("MemoryStalenessTag(viaParentTop, %q) = %q, want empty", badRef, tag)
		}
	}

	// 3. Legitimate nested regular file MUST still be pinned and checked, including through parent symlink above top.
	sum := sha256.Sum256(legitBytes)
	wantPinHex := hex.EncodeToString(sum[:6])
	wantPinLine := "<!-- pin: sub/legit.go sha256:" + wantPinHex + " -->"
	for _, top := range []string{realRepo, viaParentTop} {
		pinned := appendRepoFilePinsBounded(top, "Legit", "Inspect sub/legit.go first.", maxBody)
		if !strings.Contains(pinned, wantPinLine) {
			t.Errorf("appendRepoFilePinsBounded(%s) missing %q:\n%s", top, wantPinLine, pinned)
		}
		matchRec := Record{
			ID:    "MEMORY-legit-match",
			Kind:  "memory",
			Title: "Legit match",
			Body:  "sub/legit.go sha256:" + wantPinHex,
		}
		if tag := MemoryStalenessTag(top, matchRec); tag != "" {
			t.Errorf("MemoryStalenessTag(%s, matching) = %q, want empty", top, tag)
		}
		staleRec := Record{
			ID:    "MEMORY-legit-stale",
			Kind:  "memory",
			Title: "Legit stale",
			Body:  "sub/legit.go sha256:0000000",
		}
		wantTag := "[STALE: sub/legit.go modified since MEMORY-legit-stale]"
		if tag := MemoryStalenessTag(top, staleRec); tag != wantTag {
			t.Errorf("MemoryStalenessTag(%s, stale) = %q, want %q", top, tag, wantTag)
		}
	}
}

func TestResumePartialScaffoldAdvisory(t *testing.T) {
	t.Parallel()
	home := t.TempDir()

	// 1. Missing AGENTS.md (.agents/ exists without mandatory root docs): emits 1-line advisory naming missing mandatory docs (never LOG.md).
	partial := repo(t)
	if err := os.MkdirAll(filepath.Join(partial, ".agents", "scratch"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(partial, "TODO.md"), []byte("# TODO\n\n## Now\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	outPartial, err := Resume(opts(partial, home))
	if err != nil {
		t.Fatalf("Resume partial scaffold: %v", err)
	}
	wantPartial := "partial-scaffold: missing mandatory docs (README.md, AGENTS.md, PRD.md, SDD.md, TDD.md, ROADMAP.md, DREAM.md, docs/) — run /fyr-init-project"
	if !strings.Contains(outPartial, wantPartial) {
		t.Errorf("partial-scaffold Resume missing %q:\n%s", wantPartial, outPartial)
	}
	for _, line := range strings.Split(outPartial, "\n") {
		if strings.Contains(line, "partial-scaffold:") {
			if strings.Contains(line, "TODO.md") {
				t.Errorf("partial-scaffold line falsely listed existing TODO.md: %q", line)
			}
			if strings.Contains(line, "LOG.md") {
				t.Errorf("partial-scaffold line falsely listed retired LOG.md: %q", line)
			}
		}
	}

	// 2. Present AGENTS.md (and core docs) but missing ROADMAP.md, DREAM.md, docs/: still emits advisory.
	missingNew := repo(t)
	if err := os.MkdirAll(filepath.Join(missingNew, ".agents"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, doc := range []string{"README.md", "AGENTS.md", "PRD.md", "SDD.md", "TDD.md", "TODO.md"} {
		if err := os.WriteFile(filepath.Join(missingNew, doc), []byte("# "+doc+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	outMissingNew, err := Resume(opts(missingNew, home))
	if err != nil {
		t.Fatalf("Resume missing ROADMAP/DREAM/docs: %v", err)
	}
	wantMissingNew := "partial-scaffold: missing mandatory docs (ROADMAP.md, DREAM.md, docs/) — run /fyr-init-project"
	if !strings.Contains(outMissingNew, wantMissingNew) {
		t.Errorf("Resume missing ROADMAP/DREAM/docs advisory %q:\n%s", wantMissingNew, outMissingNew)
	}

	// 3. Full 9-item scaffold (.agents/ + 8 mandatory root files + docs/): silent.
	full := repo(t)
	if err := os.MkdirAll(filepath.Join(full, ".agents"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, doc := range []string{"README.md", "AGENTS.md", "PRD.md", "SDD.md", "TDD.md", "TODO.md", "ROADMAP.md", "DREAM.md"} {
		if err := os.WriteFile(filepath.Join(full, doc), []byte("# "+doc+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(full, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	outFull, err := Resume(opts(full, home))
	if err != nil {
		t.Fatalf("Resume full scaffold: %v", err)
	}
	if strings.Contains(outFull, "partial-scaffold:") {
		t.Errorf("fully scaffolded repo unexpectedly emitted partial-scaffold advisory:\n%s", outFull)
	}

	// 4. Unscaffolded repo (no .agents/): silent.
	unscaf := repo(t)
	outUnscaf, err := Resume(opts(unscaf, home))
	if err != nil {
		t.Fatalf("Resume unscaffolded: %v", err)
	}
	if strings.Contains(outUnscaf, "partial-scaffold:") {
		t.Errorf("unscaffolded repo unexpectedly emitted partial-scaffold advisory:\n%s", outUnscaf)
	}
}

func TestResumeFileEraNoticePrefixFiltering(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	notice := "(trail is still files; run 'fyr record import')"

	nonTrailCases := []string{
		"docs/deploy.md",
		"docs/ARCHITECTURE.md",
		".agents/docs/README.md",
		"docs/handoffs/2026-10-01-init.md",
	}
	for _, rel := range nonTrailCases {
		t.Run("non_trail_"+rel, func(t *testing.T) {
			t.Parallel()
			dir := repo(t)
			p := filepath.Join(dir, filepath.FromSlash(rel))
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte("# Docs\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if hasFileEraTrail(dir) {
				t.Fatalf("hasFileEraTrail(%q) = true for non-trail %s, want false", dir, rel)
			}
			out, err := Resume(opts(dir, home))
			if err != nil {
				t.Fatalf("Resume(%s): %v", rel, err)
			}
			if strings.Contains(out, notice) {
				t.Errorf("Resume(%s) emitted false file-era notice:\n%s", rel, out)
			}
		})
	}

	legacyCases := []string{
		"docs/plans/PLAN-2026-01-01-x.md",
		"docs/ADR-001.md",
		".agents/docs/bugs/BUG-001.md",
		".agents/docs/changes/CHANGE-2026-01-01.md",
		"docs/handoffs/HANDOFF-2026-01-01.md",
	}
	for _, rel := range legacyCases {
		t.Run("legacy_"+rel, func(t *testing.T) {
			t.Parallel()
			dir := repo(t)
			p := filepath.Join(dir, filepath.FromSlash(rel))
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte("# Legacy\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if !hasFileEraTrail(dir) {
				t.Fatalf("hasFileEraTrail(%q) = false for %s, want true", dir, rel)
			}
			out, err := Resume(opts(dir, home))
			if err != nil {
				t.Fatalf("Resume(%s): %v", rel, err)
			}
			if !strings.Contains(out, notice) {
				t.Errorf("Resume(%s) missing file-era notice:\n%s", rel, out)
			}

			// Creating .agents/trail.jsonl suppresses the file-era notice.
			trailFile := filepath.Join(dir, ".agents", "trail.jsonl")
			if err := os.MkdirAll(filepath.Dir(trailFile), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(trailFile, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			if hasFileEraTrail(dir) {
				t.Fatalf("hasFileEraTrail(%q) = true after trail.jsonl created, want false", dir)
			}
			outSuppressed, err := Resume(opts(dir, home))
			if err != nil {
				t.Fatalf("Resume(%s) with trail.jsonl: %v", rel, err)
			}
			if strings.Contains(outSuppressed, notice) {
				t.Errorf("Resume(%s) with trail.jsonl still emitted file-era notice:\n%s", rel, outSuppressed)
			}
		})
	}
}

func TestResumeDesignSummary(t *testing.T) {
	t.Parallel()
	write := func(t *testing.T, dir, rel, content string) {
		t.Helper()
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("absent", func(t *testing.T) {
		t.Parallel()
		dir, home := repo(t), t.TempDir()
		out, err := Resume(opts(dir, home))
		if err != nil {
			t.Fatalf("Resume: %v", err)
		}
		if strings.Contains(out, "DESIGN.md:") {
			t.Errorf("unexpected DESIGN.md line when absent:\n%s", out)
		}
	})

	t.Run("present_zero_refs", func(t *testing.T) {
		t.Parallel()
		dir, home := repo(t), t.TempDir()
		write(t, dir, "DESIGN.md", "# Design\n\nStatus: draft · Last updated: 2026-12-19\n")
		out, err := Resume(opts(dir, home))
		if err != nil {
			t.Fatalf("Resume: %v", err)
		}
		if !strings.Contains(out, "DESIGN.md: present (draft; 0 ref image(s))\n") {
			t.Errorf("missing draft/0 summary:\n%s", out)
		}
	})

	t.Run("present_two_refs_and_skips_non_images", func(t *testing.T) {
		t.Parallel()
		dir, home := repo(t), t.TempDir()
		write(t, dir, "DESIGN.md", "# Design\n\nStatus: current · Last updated: 2026-12-19\n")
		write(t, dir, "docs/design/references/home.png", "png")
		write(t, dir, "docs/design/references/card.WEBP", "webp")
		write(t, dir, "docs/design/references/.gitkeep", "")
		write(t, dir, "docs/design/references/notes.md", "# note\n")
		out, err := Resume(opts(dir, home))
		if err != nil {
			t.Fatalf("Resume: %v", err)
		}
		if !strings.Contains(out, "DESIGN.md: present (current; 2 ref image(s))\n") {
			t.Errorf("missing current/2 summary:\n%s", out)
		}
	})

	t.Run("unknown_and_past_4kib_cap", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct{ name, body string }{
			{"no_status", "# Design\n\nNo status line here.\n"},
			{"past_cap", "# Design\n\n" + strings.Repeat("x", designStatusReadCap) + "\nStatus: current\n"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				dir, home := repo(t), t.TempDir()
				write(t, dir, "DESIGN.md", tc.body)
				out, err := Resume(opts(dir, home))
				if err != nil {
					t.Fatalf("Resume: %v", err)
				}
				if !strings.Contains(out, "DESIGN.md: present (unknown; 0 ref image(s))\n") {
					t.Errorf("%s: missing unknown summary:\n%s", tc.name, out)
				}
			})
		}
	})

	t.Run("symlink_guards", func(t *testing.T) {
		t.Parallel()
		// Symlinked DESIGN.md emits nothing.
		dir1, home := repo(t), t.TempDir()
		ext := filepath.Join(t.TempDir(), "DESIGN.md")
		if err := os.WriteFile(ext, []byte("Status: current\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(ext, filepath.Join(dir1, "DESIGN.md")); err != nil {
			t.Fatal(err)
		}
		out1, err := Resume(opts(dir1, home))
		if err != nil {
			t.Fatalf("Resume symlink DESIGN.md: %v", err)
		}
		if strings.Contains(out1, "DESIGN.md:") {
			t.Errorf("symlinked DESIGN.md must emit nothing:\n%s", out1)
		}

		// Symlinked references/ dir counts 0.
		dir2 := repo(t)
		write(t, dir2, "DESIGN.md", "Status: current\n")
		extDir := t.TempDir()
		if err := os.WriteFile(filepath.Join(extDir, "a.png"), []byte("png"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(dir2, "docs", "design"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(extDir, filepath.Join(dir2, "docs", "design", "references")); err != nil {
			t.Fatal(err)
		}
		out2, err := Resume(opts(dir2, home))
		if err != nil {
			t.Fatalf("Resume symlink refs dir: %v", err)
		}
		if !strings.Contains(out2, "DESIGN.md: present (current; 0 ref image(s))\n") {
			t.Errorf("symlinked references/ dir must count 0:\n%s", out2)
		}

		// Symlinked image inside real references/ dir is skipped.
		dir3 := repo(t)
		write(t, dir3, "DESIGN.md", "Status: current\n")
		write(t, dir3, "docs/design/references/real.png", "png")
		extImg := filepath.Join(t.TempDir(), "ext.png")
		if err := os.WriteFile(extImg, []byte("png"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(extImg, filepath.Join(dir3, "docs", "design", "references", "sym.png")); err != nil {
			t.Fatal(err)
		}
		out3, err := Resume(opts(dir3, home))
		if err != nil {
			t.Fatalf("Resume symlink img: %v", err)
		}
		if !strings.Contains(out3, "DESIGN.md: present (current; 1 ref image(s))\n") {
			t.Errorf("symlinked image must be skipped:\n%s", out3)
		}
		// Newline after Status: must not match next line.
		dir4 := repo(t)
		write(t, dir4, "DESIGN.md", "Status:\ncurrent\n")
		out4, err := Resume(opts(dir4, home))
		if err != nil {
			t.Fatalf("Resume newline Status: %v", err)
		}
		if !strings.Contains(out4, "DESIGN.md: present (unknown; 0 ref image(s))\n") {
			t.Errorf("newline after Status: must parse unknown:\n%s", out4)
		}

		// Intra-repo symlinked references/ dir and intermediate docs/design symlink must count 0.
		dir5 := repo(t)
		write(t, dir5, "DESIGN.md", "Status: current\n")
		write(t, dir5, "real_refs/a.png", "png")
		if err := os.MkdirAll(filepath.Join(dir5, "docs", "design"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("../../real_refs", filepath.Join(dir5, "docs", "design", "references")); err != nil {
			t.Fatal(err)
		}
		out5, err := Resume(opts(dir5, home))
		if err != nil {
			t.Fatalf("Resume intra-repo symlink refs dir: %v", err)
		}
		if !strings.Contains(out5, "DESIGN.md: present (current; 0 ref image(s))\n") {
			t.Errorf("intra-repo symlinked references/ dir must count 0:\n%s", out5)
		}

		// Intra-repo symlinked image inside real references/ dir is skipped.
		dir6 := repo(t)
		write(t, dir6, "DESIGN.md", "Status: current\n")
		write(t, dir6, "real.png", "png")
		write(t, dir6, "docs/design/references/ok.png", "png")
		if err := os.Symlink("../../../real.png", filepath.Join(dir6, "docs", "design", "references", "inlink.png")); err != nil {
			t.Fatal(err)
		}
		out6, err := Resume(opts(dir6, home))
		if err != nil {
			t.Fatalf("Resume intra-repo symlink img: %v", err)
		}
		if !strings.Contains(out6, "DESIGN.md: present (current; 1 ref image(s))\n") {
			t.Errorf("intra-repo symlinked image must be skipped:\n%s", out6)
		}
	})

	t.Run("skips_fenced_code_blocks", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name string
			body string
			want string
		}{
			{
				name: "backtick_fence_then_real_status",
				body: "# Design\n\n```md\nStatus: draft\n```\n\nStatus: current · Last updated: 2026-12-19\n",
				want: "DESIGN.md: present (current; 0 ref image(s))\n",
			},
			{
				name: "tilde_fence_then_real_status",
				body: "# Design\n\n~~~\nStatus: draft\n~~~\n\nStatus: approved\n",
				want: "DESIGN.md: present (approved; 0 ref image(s))\n",
			},
			{
				name: "only_fenced_backtick_status",
				body: "# Design\n\n```md\nStatus: current\n```\n",
				want: "DESIGN.md: present (unknown; 0 ref image(s))\n",
			},
			{
				name: "only_fenced_tilde_status",
				body: "# Design\n\n~~~markdown\nStatus: current\n~~~\n",
				want: "DESIGN.md: present (unknown; 0 ref image(s))\n",
			},
			{
				name: "unclosed_fence_hides_status",
				body: "# Design\n\n```md\nStatus: current\n",
				want: "DESIGN.md: present (unknown; 0 ref image(s))\n",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				dir, home := repo(t), t.TempDir()
				write(t, dir, "DESIGN.md", tc.body)
				out, err := Resume(opts(dir, home))
				if err != nil {
					t.Fatalf("Resume(%s): %v", tc.name, err)
				}
				if !strings.Contains(out, tc.want) {
					t.Errorf("%s: want %q in:\n%s", tc.name, tc.want, out)
				}
			})
		}
	})

	t.Run("entry_cap_bounds_ref_image_scan", func(t *testing.T) {
		t.Parallel()
		dir, home := repo(t), t.TempDir()
		write(t, dir, "DESIGN.md", "Status: current\n")
		const total = 300
		for i := range total {
			write(t, dir, fmt.Sprintf("docs/design/references/img-%03d.png", i), "png")
		}
		got := countDesignRefImages(dir)
		if got <= 0 || got >= total {
			t.Errorf("countDesignRefImages(%d files) = %d, want bounded 0 < count < %d", total, got, total)
		}
		out, err := Resume(opts(dir, home))
		if err != nil {
			t.Fatalf("Resume capped refs: %v", err)
		}
		want := fmt.Sprintf("DESIGN.md: present (current; %d ref image(s))\n", got)
		if !strings.Contains(out, want) {
			t.Errorf("missing capped summary %q in:\n%s", want, out)
		}
	})
}
