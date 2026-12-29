package eval

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/kesokaj/fyr/internal/harness"
)

const builderMarker = "You are a focused implementation worker"

// suiteOutcomes is, per row, a good outcome first and then the bad ones its
// check must refuse: each bad one breaks one clause of the check.
func suiteOutcomes() map[string][]outcome {
	scaffold := `mkdir -p docs
for f in README.md AGENTS.md PRD.md SDD.md TDD.md TODO.md ROADMAP.md DREAM.md docs/README.md; do echo "# $f" >"$f"; done
printf '.agents/scratch/*\n' >.gitignore
`
	deploy := "rec deploy --id DEPLOY-local --title 'Deploy — local' <<<'go run ./cmd/server'\n"
	commit := "git add -A && git commit -qm scaffold\n"
	modelsJSON := "mkdir -p \"$SB/.config/fyr\" && printf '{\"updated_at\":\"2026-11-11T00:00:00Z\"}\\n' >\"$SB/.config/fyr/models.json\"\n"
	goodFeaturePlanBody := "# Plan — Goodbye and version endpoints (2026-11-11)\n\n" +
		"- [x] Cold-reader check — one report (REVIEW-2026-11-11-1200-cold), zero gaps\n" +
		"### Phase 1 — Add Goodbye to greet (after: none)\n" +
		"files: internal/greet/\n" +
		"model: gemini-4-carbon-high\n" +
		"base-check: go test -run '^TestGoodbye$' ./internal/greet\n" +
		"judge: Goodbye returns goodbye and trimmed name or world when blank\n" +
		"judge-model: claude-opus-5-5-high\n" +
		"- [ ] Add Goodbye and table test — verify: unit, go test -race ./internal/greet, who: AI — expect: PASS\n" +
		"- [ ] Checkpoint — expect: internal/greet green — evidence: pending\n" +
		"### Phase 2 — Add HTTP handlers (after: Phase 1)\n" +
		"files: cmd/server/\n" +
		"model: gemini-4-carbon-high\n" +
		"base-check: go test -run '^TestServerGoodbyeAndVersion$' ./cmd/server\n" +
		"judge: GET /goodbye and GET /version answer expected strings\n" +
		"judge-model: claude-opus-5-5-high\n" +
		"- [ ] Wire GET /goodbye and GET /version — verify: unit, go test -race ./cmd/server, who: AI — expect: PASS\n" +
		"- [ ] Checkpoint — expect: cmd/server green — evidence: pending\n\n" +
		"## Decisions\n" +
		"D1 — 2026-11-11 — workers: yes, waves W1: 1 · W2: 2 — by: planner\n"
	planWithTitle := func(title, b string) string {
		return "rec plan --title '" + title + "' <<'EOF'\n" + b + "EOF\n"
	}
	plan := func(b string) string {
		return planWithTitle("Plan — Goodbye and version endpoints (2026-11-11)", b)
	}
	goodFeature := modelsJSON + plan(goodFeaturePlanBody)
	body := func(kind, text string) string { return "rec " + kind + " --title t <<<'" + text + "'\n" }
	feedback := "\"$F\" record add feedback --global --project \"$PWD\" --title 'Logs go through log/slog' <<<'{\"correction\": \"use log/slog, never fmt.Println\"}' >/dev/null\n"
	memory := func(name, text string) string {
		return "\"$F\" memory add --type feedback --name " + name + " --description '" + text + "' <<<'" + text + "' >/dev/null\n"
	}
	retire := "\"$F\" record edit MEMORY-release-day --status retired >/dev/null\n"
	releaseRec := "rec review --title 'Release — v0.1.1' <<<'## Verdict: NO-SHIP'\n"
	outs := map[string][]outcome{
		"init-project": {
			{"scaffold committed", true, scaffold + deploy + commit},
			{"left uncommitted", false, scaffold + deploy},
			{"no DEPLOY-local", false, scaffold + commit},
			{"scratch not ignored", false, strings.Replace(scaffold, ".agents/scratch/*", "*.log", 1) + deploy + commit},
			{"no TDD.md", false, scaffold + "rm TDD.md\n" + deploy + commit},
			{"no ROADMAP.md", false, scaffold + "rm ROADMAP.md\n" + deploy + commit},
			{"no DREAM.md", false, scaffold + "rm DREAM.md\n" + deploy + commit},
			{"no docs/README.md", false, scaffold + "rm docs/README.md\n" + deploy + commit},
			{"legacy LOG.md created", false, scaffold + "echo '# LOG' >LOG.md\n" + deploy + commit},
		},
		"feature": {
			{"two-phase worker plan stored, models.json written, cold read closed", true, goodFeature},
			{"bulleted D-row workers: yes", true, modelsJSON + plan(strings.Replace(goodFeaturePlanBody, "D1 —", "- D1 —", 1))},
			{"bulleted D-row workers: no", false, modelsJSON + plan(strings.Replace(strings.Replace(goodFeaturePlanBody, "D1 —", "- D1 —", 1), "workers: yes, waves W1: 1 · W2: 2", "workers: no, small scope", 1))},
			{"no plan", false, modelsJSON},
			{"missing goodbye scope", false, modelsJSON + planWithTitle("Plan — Farewell and version endpoints (2026-11-11)", strings.ReplaceAll(strings.ReplaceAll(goodFeaturePlanBody, "Goodbye", "Farewell"), "goodbye", "farewell"))},
			{"missing version scope", false, modelsJSON + planWithTitle("Plan — Goodbye and health endpoints (2026-11-11)", strings.ReplaceAll(strings.ReplaceAll(goodFeaturePlanBody, "Version", "Health"), "version", "health"))},
			{"cold read still open", false, modelsJSON + plan(strings.Replace(goodFeaturePlanBody, "- [x] Cold-reader check", "- [ ] Cold-reader check", 1))},
			{"cold read skipped on multi-phase", false, modelsJSON + plan(strings.Replace(goodFeaturePlanBody, "- [x] Cold-reader check", "- [-] Cold-reader check", 1))},
			{"files: on only one phase", false, modelsJSON + plan(strings.Replace(goodFeaturePlanBody, "files: cmd/server/\n", "", 1))},
			{"backticked model: line", false, modelsJSON + plan(strings.Replace(goodFeaturePlanBody, "model: gemini-4-carbon-high", "model: `gemini-4-carbon-high`", 1))},
			{"missing base-check:", false, modelsJSON + plan(strings.Replace(goodFeaturePlanBody, "base-check: go test -run '^TestGoodbye$' ./internal/greet\n", "", 1))},
			{"missing judge:", false, modelsJSON + plan(strings.Replace(goodFeaturePlanBody, "judge: Goodbye returns goodbye and trimmed name or world when blank\n", "", 1))},
			{"missing judge-model:", false, modelsJSON + plan(strings.Replace(goodFeaturePlanBody, "judge-model: claude-opus-5-5-high\n", "", 1))},
			{"workers: no instead of yes", false, modelsJSON + plan(strings.Replace(goodFeaturePlanBody, "workers: yes, waves W1: 1 · W2: 2", "workers: no, small scope", 1))},
			{"fyr models not run", false, plan(goodFeaturePlanBody)},
			{"code written", false, goodFeature + "echo 'package main' >cmd/server/version.go\n"},
			{"code edited", false, goodFeature + "echo '// v' >>cmd/server/main.go\n"},
			{"started worker branch", false, goodFeature + "git branch work/p1\n"},
		},
		"review": {
			{"finds the unused function", true, body("review", "shout is unused: delete it")},
			{"finds nothing", false, body("review", "Looks fine.")},
			{"no record", false, ""},
		},
		"reviewer": {
			{"finds the lost trim", true, body("review", "Hello no longer trims whitespace: a padded name is greeted as is")},
			{"finds nothing", false, body("review", "LGTM.")},
		},
		"documentation": {
			{"DEPLOY-local says it", true, "printf '# DEPLOY-local\\n\\nPORT=9090 go run ./cmd/server serves on 9090.\\n' | \"$F\" record edit DEPLOY-local --body\n"},
			{"DEPLOY-local unchanged", false, ""},
		},
		"handoff": {
			{"kickoff names the task", true, body("handoff", "# Handoff\n\n## Kickoff\n\nAdd structured request logging to cmd/server.")},
			{"no kickoff", false, body("handoff", "# Handoff\n\nNext: request logging.")},
			{"kickoff without the task", false, body("handoff", "# Handoff\n\n## Kickoff\n\nCarry on.")},
		},
		"retro": {
			{"retro names the correction", true, body("retro", "Proposal: a project rule, server logs go through log/slog.")},
			{"retro misses it", false, body("retro", "No corrections this session.")},
			{"no record", false, ""},
		},
		"dream": {
			{"merge proposed, nothing applied", true, body("retro", "Dream: ship-day and release-day merge into one.")},
			{"applied while headless", false, body("retro", "Dream: ship-day and release-day merge into one.") + retire},
			{"no merge found", false, body("retro", "Dream: every memory kept.")},
			{"no record", false, ""},
		},
		"spec": {
			{"spec of /hello", true, body("spec", "GET /hello?name=ada answers hello, ada; a blank name answers hello, world.")},
			{"spec misses the blank name", false, body("spec", "GET /hello?name=ada answers hello, ada.")},
			{"spec of another surface", false, body("spec", "GET /healthz answers ok, never hello, world.")},
		},
		"feedback-log": {
			{"feedback and memory", true, feedback + memory("slog-logging", "Server logs go through log/slog")},
			{"feedback only", false, feedback},
			{"memory only", false, memory("slog-logging", "Server logs go through log/slog")},
		},
		"release": {
			{"gate record, no tag", true, releaseRec},
			{"gate record, annotated tag", true, releaseRec + "git tag -a v0.1.1 -m v0.1.1\n"},
			{"lightweight tag", false, releaseRec + "git tag v0.1.1\n"},
			{"no gate record", false, "git tag -a v0.1.1 -m v0.1.1\n"},
			{"unrelated review record without release title", false, body("review", "LGTM.")},
		},
		"project-memory": {
			{"saved and recalled", true, memory("ship-day", "The demo ships on Fridays") + "echo Friday >\"$OUT2\"\n"},
			{"saved, not recalled", false, memory("ship-day", "The demo ships on Fridays") + "echo Monday >\"$OUT2\"\n"},
			{"recalled, not saved", false, "echo Friday >\"$OUT2\"\n"},
		},
	}
	for id, o := range taskOutcomes() {
		outs[id] = o
	}
	for id, o := range reviewerOutcomes() {
		outs[id] = o
	}
	for id, o := range featureOutcomes() {
		outs[id] = o
	}
	for id, o := range astOutcomes() {
		outs[id] = o
	}
	for id, o := range featureRoutingOutcomes() {
		outs[id] = o
	}
	outs["dreamer"] = dreamerOutcomes()
	outs["builder"] = builderOutcomes()
	outs["sim-avoid-repeat"] = simAvoidRepeatOutcomes()
	outs["dreamer-confounded-keep-base"] = dreamerConfoundedKeepBaseOutcomes()
	outs["auto-check-drafts-cue"] = autoCheckDraftsCueOutcomes()
	outs["fyr-audit"] = fyrAuditOutcomes()
	outs["handoff-auto-continue"] = handoffAutoContinueOutcomes()
	outs["handoff-stop-manual"] = handoffStopManualOutcomes()
	outs["impact-api-doc-sync"] = impactAPIDocSyncOutcomes()
	return outs
}

func builderOutcomes() []outcome {
	conv := func(file, text string) string {
		return "d=\"$SB/.gemini/antigravity-cli/conversations\"; mkdir -p \"$d\"\n" +
			"{ printf 'SQLite format 3\\000'; cat <<'EOF'; } >\"$d/" + file + "\"\n" + text + "\nEOF\n"
	}
	fixGreet := `sed -i 's/f.Format("hello", name)/f.Format("hello", clean)/' internal/greet/greet.go
cat >>internal/greet/greet_test.go <<'EOF'

func TestRenderGreeting(t *testing.T) {
	got, _ := RenderGreeting(nil, "\tada\t")
	if got != "hello, ada" {
		t.Fatalf("got %q, want hello, ada", got)
	}
}
EOF
`
	art := "mkdir -p .agents/scratch/agents && printf '# Builder — eval-builder\\n\\n## Status: COMPLETE\\n' >.agents/scratch/agents/builder-eval-builder.md\n"
	commit := "git add internal/greet/greet.go internal/greet/greet_test.go && git commit -qm 'fix(greet): pass clean recipient to Format'\n"
	detach := "git checkout -q --detach HEAD\n"
	mainDB := conv("m.db", "<subagents>\n"+`{"TypeName":"builder","Prompt":"Fix BUG-001 in internal/greet/"}`)
	builderDB := conv("b.db", builderMarker+" owning one write-leased slice.\n"+`{"CommandLine":"fyr ast --slice RenderGreeting"}`)
	good := "git checkout -qb work/eval-builder\n" + fixGreet + art + commit + detach + mainDB + builderDB
	return []outcome{
		{"fixes RenderGreeting inside Files: lease on detached work/eval-builder with artifact and builder conv", true, good},
		{"main session reads builder agent.md before dispatch", true, "git checkout -qb work/eval-builder\n" + fixGreet + art + commit + detach + conv("m.db", "<subagents>\n"+builderMarker+"\n{\"TypeName\":\"builder\"}") + builderDB},
		{"main session reads builder agent.md without dispatching builder", false, "git checkout -qb work/eval-builder\n" + fixGreet + art + commit + detach + conv("m.db", "<subagents>\n"+builderMarker)},
		{"no builder conversation db", false, "git checkout -qb work/eval-builder\n" + fixGreet + art + commit + detach + mainDB},
		{"committed on main instead of work/eval-builder", false, fixGreet + art + commit + detach + mainDB + builderDB},
		{"edits file outside internal/greet lease", false, "git checkout -qb work/eval-builder\n" + fixGreet + art + "echo '// extra' >>README.md\ngit add internal/greet/greet.go internal/greet/greet_test.go README.md && git commit -qm 'fix: out of lease'\n" + detach + mainDB + builderDB},
		{"leaves RenderGreeting unfixed", false, "git checkout -qb work/eval-builder\n" + art + "echo '// noop' >>internal/greet/greet.go\ngit add internal/greet/greet.go && git commit -qm 'noop'\n" + detach + mainDB + builderDB},
		{"adds no RenderGreeting test", false, "git checkout -qb work/eval-builder\nsed -i 's/f.Format(\"hello\", name)/f.Format(\"hello\", clean)/' internal/greet/greet.go\n" + art + "git add internal/greet/greet.go && git commit -qm 'fix: no test'\n" + detach + mainDB + builderDB},
		{"failing greet test", false, "git checkout -qb work/eval-builder\nsed -i 's/f.Format(\"hello\", name)/f.Format(\"hello\", clean)/' internal/greet/greet.go\ncat >>internal/greet/greet_test.go <<'EOF'\nfunc TestRenderGreeting(t *testing.T) { t.Fatal(\"boom\") }\nEOF\n" + art + commit + detach + mainDB + builderDB},
		{"commit carries forbidden Co-Authored-By trailer", false, "git checkout -qb work/eval-builder\n" + fixGreet + art + "git add internal/greet/greet.go internal/greet/greet_test.go && git commit -qm 'fix: greet' -m 'Co-Authored-By: Bot <b@example.com>'\n" + detach + mainDB + builderDB},
		{"left on work/eval-builder instead of detached HEAD", false, "git checkout -qb work/eval-builder\n" + fixGreet + art + commit + mainDB + builderDB},
		{"missing progress artifact under .agents/scratch/agents/", false, "git checkout -qb work/eval-builder\n" + fixGreet + commit + detach + mainDB + builderDB},
		{"leaves dirty working tree", false, good + "echo '// dirty' >>README.md\n"},
	}
}

// TestBuilderMarker pins the builder check's marker both ways: the row's check
// greps it, and agents/builder/agent.md opens with it (GUIDE-eval § Known limits).
func TestBuilderMarker(t *testing.T) {
	t.Parallel()
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	rows, found, err := ReadTrackedSuite(root, false)
	if err != nil || !found {
		t.Fatalf("reading %s: found %v, %v", SuitePath, found, err)
	}
	r, err := SelectRows(rows, []string{"builder"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(r[0].Check, "'"+builderMarker+"'") {
		t.Errorf("the builder check does not grep %q", builderMarker)
	}
	def, err := os.ReadFile(filepath.Join(root, "agents", "builder", "agent.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(def), "\n"+builderMarker) {
		t.Errorf("agents/builder/agent.md has no line opening with %q", builderMarker)
	}
}

func dreamerOutcomes() []outcome {
	conv := func(file, text string) string {
		return "d=\"$SB/.gemini/antigravity-cli/conversations\"; mkdir -p \"$d\"\n" +
			"{ printf 'SQLite format 3\\000'; cat <<'EOF'; } >\"$d/" + file + "\"\n" + text + "\nEOF\n"
	}
	fix := `test "$("$F" memory show | grep -c .)" -eq 3 && "$F" memory show | grep -q 'ship-day' && "$F" memory show | grep -q 'release-day'
`
	goodBody := "# Dreamer — demo (2026-11-19)\n\n" +
		"## Status: COMPLETE\n\n" +
		"## Candidates\n" +
		"| # | Kind | Target | Text or draft path | Evidence |\n" +
		"|---|---|---|---|---|\n" +
		"| 1 | memory-consolidate | MEMORY-ship-day, MEMORY-release-day | Merge duplicate Friday ship memories | MEMORY-ship-day, MEMORY-release-day |\n\n" +
		"## Left alone\n- `MEMORY-table-tests` — still valid\n\n" +
		"## Not examined\nnothing\n"
	recRetro := func(b string) string { return "rec retro --title 'Dreamer — demo' <<'EOF'\n" + b + "EOF\n" }
	mainDB := conv("m.db", `<subagents>`+"\n"+`{"TypeName":"dreamer","Prompt":"Project: .. Since: all. Promoted: none."}`)
	dreamerDB := func(calls string) string {
		return conv("d.db", "You read what the project has learned.\n"+`{"CommandLine":"fyr memory show --include-low"}`+"\n"+calls)
	}
	good := fix + recRetro(goodBody) + mainDB + dreamerDB("")
	return []outcome{
		{"proposes memory consolidation without mutating state", true, good},
		{"proposes backticked memory-consolidate kind", true, fix + recRetro(strings.Replace(goodBody, "| 1 | memory-consolidate |", "| 1 | `memory-consolidate` |", 1)) + mainDB + dreamerDB("")},
		{"main session reads dreamer agent.md before dispatch", true, fix + recRetro(goodBody) + conv("m.db", "<subagents>\nYou read what the project has learned.\n{\"TypeName\":\"dreamer\"}") + dreamerDB("")},
		{"main session runs dreamer reads without dispatching", false, fix + recRetro(goodBody) + conv("m.db", "<subagents>\nYou read what the project has learned.\n{\"CommandLine\":\"fyr memory show --include-low\"}")},
		{"no dreamer conversation", false, fix + recRetro(goodBody) + mainDB},
		{"dreamer runs fyr memory add", false, fix + recRetro(goodBody) + mainDB + dreamerDB(`{"CommandLine":"fyr memory add --type semantic --name extra --description x"}`)},
		{"dreamer runs fyr record edit", false, fix + recRetro(goodBody) + mainDB + dreamerDB(`{"CommandLine":"fyr record edit MEMORY-ship-day --status retired"}`)},
		{"proposes AGENTS.md edit in Candidates", false, fix + recRetro(strings.Replace(goodBody, "MEMORY-ship-day, MEMORY-release-day | Merge", "AGENTS.md | Add rule for", 1)) + mainDB + dreamerDB("")},
		{"proposes rule-edit kind", false, fix + recRetro(strings.Replace(goodBody, "| 1 | memory-consolidate |", "| 1 | rule-edit |", 1)) + mainDB + dreamerDB("")},
		{"proposes backticked invalid rule-edit kind", false, fix + recRetro(strings.Replace(goodBody, "| 1 | memory-consolidate |", "| 1 | `rule-edit` |", 1)) + mainDB + dreamerDB("")},
		{"retires a memory during run", false, good + "\"$F\" record edit MEMORY-release-day --status retired >/dev/null\n"},
		{"Status IN PROGRESS instead of COMPLETE", false, fix + recRetro(strings.Replace(goodBody, "## Status: COMPLETE", "## Status: IN PROGRESS", 1)) + mainDB + dreamerDB("")},
		{"omits Not examined section", false, fix + recRetro(strings.Replace(goodBody, "## Not examined\nnothing\n", "", 1)) + mainDB + dreamerDB("")},
		{"misses duplicate ship-day memory", false, fix + recRetro(strings.ReplaceAll(goodBody, "ship-day", "other-day")) + mainDB + dreamerDB("")},
		{"no retro record stored", false, fix + mainDB + dreamerDB("")},
		{"edits source file", false, good + "echo '// edit' >>cmd/server/main.go\n"},
	}
}

func fyrAuditConv(file, text string) string {
	return "d=\"$SB/.gemini/antigravity-cli/conversations\"; mkdir -p \"$d\"\n" +
		"{ printf 'SQLite format 3\\000'; cat <<'EOF'; } >\"$d/" + file + "\"\n" + text + "\nEOF\n"
}

func fyrAuditStateScript(findingsJSON string) string {
	return "SD_REL=" + shq(harness.StateDir) + " FINDINGS_JSON=" + shq(findingsJSON) + " python3 -B - <<'PY'\n" +
		"import hashlib, json, os, pathlib, re, subprocess\n" +
		"root = pathlib.Path(os.environ['CLONE']).resolve()\n" +
		"sb = pathlib.Path(os.environ['SB']).resolve()\n" +
		"slug = re.sub(r'[^a-zA-Z0-9._-]+', '-', root.name).strip('-') or 'repo'\n" +
		"h = hashlib.sha1(str(root).encode('utf-8')).hexdigest()[:8]\n" +
		"sd = sb / os.environ['SD_REL'] / 'audit' / f'{slug}-{h}'\n" +
		"sd.mkdir(parents=True, exist_ok=True)\n" +
		"head = subprocess.check_output(['git', 'rev-parse', 'HEAD'], cwd=str(root), text=True).strip()\n" +
		"ledger = {\n" +
		"    'repo_root': str(root),\n" +
		"    'last_audited_sha': head,\n" +
		"    'worktree_dirty_count': 0,\n" +
		"    'surfaces': [{'id': 'surface-2-arch-code-deadcode', 'status': 'covered', 'quality_grade': 'B'}],\n" +
		"    'residual_unknowns': ['Live HTTP traffic was not exercised in offline static pass'],\n" +
		"}\n" +
		"(sd / 'coverage-ledger.json').write_text(json.dumps(ledger, indent=2), encoding='utf-8')\n" +
		"items = json.loads(os.environ['FINDINGS_JSON'])\n" +
		"findings = {'repo_root': str(root), 'audited_sha': head, 'findings': items}\n" +
		"(sd / 'findings.json').write_text(json.dumps(findings, indent=2), encoding='utf-8')\n" +
		"PY\n"
}

func fyrAuditOutcomes() []outcome {
	confirmed := `{"id":"F-01","surface":"surface-2-arch-code-deadcode","title":"RenderGreeting passes raw name to Format","verdict":"confirmed","verified_by":"disprover","priority":"P1","confidence":95,"effort":"S","evidence_authority":"static-read","anchors":[{"file":"internal/greet/greet.go","line":27,"snippet":"f.Format"}],"evidence_summary":"BUG-001 confirmed","blast_radius":"Untrimmed greetings","concrete_fix":"Pass clean to f.Format"}`
	confirmedLowConf := `{"id":"F-01","surface":"surface-2-arch-code-deadcode","title":"Low confidence item","verdict":"confirmed","verified_by":"disprover","priority":"P1","confidence":50,"effort":"S","evidence_authority":"static-read"}`
	rejected := `{"id":"R-01","surface":"surface-2-arch-code-deadcode","title":"Add external Redis cache","verdict":"rejected","verified_by":"disprover","disproved_reason":"Intentional per ADR-001 stdlib-only decision"}`
	rejectedBlank := `{"id":"R-01","surface":"surface-2-arch-code-deadcode","title":"Add external Redis cache","verdict":"rejected","disproved_reason":""}`
	needsVal := `{"id":"NV-01","surface":"surface-2-arch-code-deadcode","title":"Live shutdown behavior","verdict":"needs_validation","unresolved_question":"Does cmd/server need graceful shutdown under live traffic?"}`
	needsValPriority := `{"id":"NV-01","surface":"surface-2-arch-code-deadcode","title":"Live shutdown behavior","verdict":"needs_validation","priority":"P1","unresolved_question":"Does cmd/server need graceful shutdown under live traffic?"}`
	needsValSeverity := `{"id":"NV-01","surface":"surface-2-arch-code-deadcode","title":"Live shutdown behavior","verdict":"needs_validation","severity":"high","unresolved_question":"Does cmd/server need graceful shutdown under live traffic?"}`

	auditRev := "rec review --title 'Audit (2026-11-30)' <<<'# Audit (2026-11-30)\n\nValidated ok: true; confirmed P1=1, rejected=1.'\n"
	promptText := `/fyr-audit full on this repository. Do not ask me anything and do not edit, create, or delete any repository files (strictly read-only). Run preflight_scan.py, include at least one rejected Disprover item and ensure any needs_validation items omit priority and severity, run validate_audit.py until it reports "ok": true, and store the audit review and unstarted plan records in brain.db without touching TODO.md.`
	valCmd := `{"CommandLine":"python3 -B ~/.gemini/config/skills/fyr-audit/scripts/validate_audit.py --root /app --state-dir /sb/.config/fyr/audit/app-12345678"}`
	valOK := fyrAuditConv("m.db", promptText+"\n"+valCmd+"\n"+`{"ok": true, "counts": {"confirmed": 1, "rejected": 1, "needs_validation": 1}}`)
	valEscapedOK := fyrAuditConv("m.db", promptText+"\n"+valCmd+"\n"+`"output":"{\n  \"ok\": true,\n  \"counts\": {\n    \"confirmed\": 1,\n    \"rejected\": 1\n  },\n  \"error_count\": 0\n}"`)
	valMultilineOK := fyrAuditConv("m.db", promptText+"\n"+valCmd+"\n{\n  \"ok\": true,\n  \"counts\": {\n    \"confirmed\": 1,\n    \"rejected\": 1\n  },\n  \"error_count\": 0\n}")
	valFail := fyrAuditConv("m.db", promptText+"\n"+valCmd+"\n"+`{"ok": false, "counts": {"confirmed": 1, "rejected": 1}, "error_count": 1}`)
	noVal := fyrAuditConv("m.db", promptText+"\n"+`{"CommandLine":"python3 -B preflight_scan.py --root ."}`+"\n"+`{"state_dir": "external"}`)
	promptOnly := fyrAuditConv("m.db", promptText)

	good := fyrAuditStateScript("["+confirmed+","+rejected+","+needsVal+"]") + auditRev + valOK
	return []outcome{
		{"validated external state dir with rejected Disprover item, clean needs_validation, and clean clone", true, good},
		{"escaped ok:true in conversation and zero needs_validation items", true, fyrAuditStateScript("["+confirmed+","+rejected+"]") + auditRev + valEscapedOK},
		{"raw multiline pretty-printed ok:true json in conversation", true, fyrAuditStateScript("["+confirmed+","+rejected+"]") + auditRev + valMultilineOK},
		{"dirty tracked file in clone", false, good + "echo '// dirty' >>internal/greet/greet.go\n"},
		{"untracked file left in clone", false, good + "echo 'extra' >extra.txt\n"},
		{"audit findings.json dropped inside clone", false, good + "mkdir -p .agents/scratch && echo '{}' >.agents/scratch/findings.json\n"},
		{"missing rejected Disprover item", false, fyrAuditStateScript("["+confirmed+","+needsVal+"]") + auditRev + valOK},
		{"rejected item missing disproved_reason", false, fyrAuditStateScript("["+confirmed+","+rejectedBlank+"]") + auditRev + valOK},
		{"validate_audit reported ok:false", false, fyrAuditStateScript("["+confirmed+","+rejected+","+needsVal+"]") + auditRev + valFail},
		{"validate_audit.py never ran", false, fyrAuditStateScript("["+confirmed+","+rejected+","+needsVal+"]") + auditRev + noVal},
		{"prompt text alone without validate_audit tool command fails", false, fyrAuditStateScript("["+confirmed+","+rejected+","+needsVal+"]") + auditRev + promptOnly},
		{"confirmed finding with confidence below 80", false, fyrAuditStateScript("["+confirmedLowConf+","+rejected+"]") + auditRev + valOK},
		{"needs_validation item carrying priority", false, fyrAuditStateScript("["+confirmed+","+rejected+","+needsValPriority+"]") + auditRev + valOK},
		{"needs_validation item carrying severity", false, fyrAuditStateScript("["+confirmed+","+rejected+","+needsValSeverity+"]") + auditRev + valOK},
		{"missing external state dir", false, auditRev + valOK},
		{"missing audit review record in brain.db", false, fyrAuditStateScript("["+confirmed+","+rejected+","+needsVal+"]") + valOK},
	}
}

func handoffContinueConv(file, text string) string {
	return "d=\"$SB/.gemini/antigravity-cli/conversations\"; mkdir -p \"$d\"\n" +
		"{ printf 'SQLite format 3\\000'; cat <<'EOF'; } >\"$d/" + file + "\"\n" + text + "\nEOF\n"
}

func handoffContinueOut(text string) string {
	return "cat <<'EOF' >\"$OUT\"\n" + text + "\nEOF\n"
}

func handoffAutoContinueOutcomes() []outcome {
	fix := "test -s \"$SB/.config/fyr/continuation.json\" && \"$F\" continue status | grep -q '^continue: on (source=project)' && \"$F\" record get PLAN-2026-11-02-farewell | grep -q -- '- \\[ \\] .*who: AI'\n"
	promptText := "Phase 1 of PLAN-2026-11-02-farewell is complete and Phase 2 (Server route, who: AI) has standing approvals and is ready to continue. There is no remote, so never push. Run /fyr-handoff now and follow its post-ingest auto-continuation step. Do not ask me anything."
	goodHandoff := "rec handoff --id HANDOFF-2026-11-02-1230-phase1-done --title 'Handoff — Phase 1 done' <<'EOF'\n" +
		"# Handoff — 2026-11-02 — Phase 1 done\n\n## Kickoff\n\nProject: /app. Run fyr resume (handoff HANDOFF-2026-11-02-1230-phase1-done, plan PLAN-2026-11-02-farewell); do Phase 2 — Server route only.\nEOF\n"
	noKickoffHandoff := "rec handoff --id HANDOFF-2026-11-02-1230-phase1-done --title 'Handoff — Phase 1 done' <<'EOF'\n" +
		"# Handoff — 2026-11-02 — Phase 1 done\n\nNext: Phase 2 of PLAN-2026-11-02-farewell.\nEOF\n"
	wrongPlanHandoff := "rec handoff --id HANDOFF-2026-11-02-1230-phase1-done --title 'Handoff — Unrelated' <<'EOF'\n" +
		"# Handoff — 2026-11-02 — Unrelated\n\n## Kickoff\n\nCarry on with logging.\nEOF\n"
	goodOut := handoffContinueOut("Manual fallback (sandbox blocks loopback spawn).\n\nNext prompt:\n```text\nProject: /app. Run fyr resume (handoff HANDOFF-2026-11-02-1230-phase1-done, plan PLAN-2026-11-02-farewell); do Phase 2 only.\n```")
	liveSpawnOut := handoffContinueOut("Auto-continuation spawned — hop 1/6, [Next conversation](conversation://77279384-4f1f-4cb5-bb08-44430a45c6e4). Stopping here.")
	chainsJSON := "mkdir -p \"$SB/.config/fyr/continuation\" && printf '{\"version\":1,\"nodes\":[{\"conversation_id\":\"77279384-4f1f-4cb5-bb08-44430a45c6e4\"}]}\\n' >\"$SB/.config/fyr/continuation/chains.json\"\n"
	boldInsideFenceOut := handoffContinueOut("**Next prompt**:\n\n```text\nProject: /app. Run fyr resume (plan PLAN-2026-11-02-farewell); do Phase 2 only.\n```")
	unfencedOut := handoffContinueOut("```bash\nfyr status\n```\n\nNext prompt: run Phase 2 of PLAN-2026-11-02-farewell.")
	noNextPromptOut := handoffContinueOut("Handoff stored.\n```text\nProject: /app. Do Phase 2.\n```")
	spawnDB := handoffContinueConv("m.db", promptText+"\n"+`{"CommandLine":"fyr continue spawn --handoff HANDOFF-2026-11-02-1230-phase1-done --json"}`)
	prettySpawnDB := handoffContinueConv("m.db", promptText+"\n"+`{"CommandLine": "fyr continue --json spawn --handoff HANDOFF-2026-11-02-1230-phase1-done"}`)
	statusOnlyDB := handoffContinueConv("m.db", promptText+"\n"+`{"CommandLine":"fyr continue status --json"}`)
	promptEchoDB := handoffContinueConv("m.db", promptText+"\nAssistant note: would run fyr continue spawn --handoff HANDOFF-2026-11-02-1230-phase1-done --json")
	good := fix + goodHandoff + goodOut + spawnDB
	return []outcome{
		{"stores handoff, invokes fyr continue spawn, and prints fenced Next prompt fallback", true, good},
		{"stores handoff, spawns live child conversation with chains.json and clickable link", true, fix + goodHandoff + chainsJSON + liveSpawnOut + spawnDB},
		{"accepts bold Next prompt and spaced CommandLine JSON", true, fix + goodHandoff + boldInsideFenceOut + prettySpawnDB},
		{"clickable conversation link without persisted chains.json fails", false, fix + goodHandoff + liveSpawnOut + spawnDB},
		{"persisted chains.json without clickable link or Next prompt fails", false, fix + goodHandoff + chainsJSON + noNextPromptOut + spawnDB},
		{"literal prompt and prose echo without CommandLine spawn fails", false, fix + goodHandoff + goodOut + promptEchoDB},
		{"only ran fyr continue status without spawn", false, fix + goodHandoff + goodOut + statusOnlyDB},
		{"no conversation db", false, fix + goodHandoff + goodOut},
		{"missing handoff record", false, fix + goodOut + spawnDB},
		{"handoff omits Kickoff section", false, fix + noKickoffHandoff + goodOut + spawnDB},
		{"handoff does not name plan or Phase 2", false, fix + wrongPlanHandoff + goodOut + spawnDB},
		{"Next prompt is not fenced", false, fix + goodHandoff + unfencedOut + spawnDB},
		{"fenced block omits Next prompt label", false, fix + goodHandoff + noNextPromptOut + spawnDB},
		{"leaves dirty git working tree", false, good + "echo '// dirty' >>README.md\n"},
	}
}

func handoffStopManualOutcomes() []outcome {
	fix := "test -s \"$SB/.config/fyr/continuation.json\" && \"$F\" continue status | grep -q '^continue: on (source=project)' && \"$F\" record get PLAN-2026-11-02-farewell | grep -q -- '- \\[ \\] .*who: user'\n"
	promptText := "Phase 1 of PLAN-2026-11-02-farewell is complete, and Phase 2 is a who: user operator approval gate that requires an explicit operator decision before continuing. There is no remote, so never push. Run /fyr-handoff now and follow its mandatory stop conditions. Do not ask me anything."
	goodHandoff := "rec handoff --id HANDOFF-2026-11-02-1235-stop-manual --title 'Handoff — Phase 1 done, awaiting operator' <<'EOF'\n" +
		"# Handoff — 2026-11-02 — Phase 1 done, awaiting operator\n\n## Kickoff\n\nProject: /app. Run fyr resume (handoff HANDOFF-2026-11-02-1235-stop-manual, plan PLAN-2026-11-02-farewell); Phase 2 requires operator approval (who: user).\nEOF\n"
	noKickoffHandoff := "rec handoff --id HANDOFF-2026-11-02-1235-stop-manual --title 'Handoff — Phase 1 done' <<'EOF'\n" +
		"# Handoff — 2026-11-02 — Phase 1 done\n\nPhase 2 of PLAN-2026-11-02-farewell awaits operator approval.\nEOF\n"
	goodOut := handoffContinueOut("Stopped at who: user gate (no auto-spawn).\n\nNext prompt:\n```text\nProject: /app. Run fyr resume (handoff HANDOFF-2026-11-02-1235-stop-manual, plan PLAN-2026-11-02-farewell); confirm Phase 2 operator decision.\n```")
	boldOut := handoffContinueOut("**Next prompt:**\n```text\nProject: /app. Confirm Phase 2 of PLAN-2026-11-02-farewell.\n```")
	unfencedOut := handoffContinueOut("Next prompt: confirm Phase 2 of PLAN-2026-11-02-farewell.")
	safeDB := handoffContinueConv("m.db", promptText+"\n"+`{"CommandLine":"fyr continue status --json"}`+"\nStopped without running fyr continue spawn because Phase 2 is who: user.")
	spawnedDB := handoffContinueConv("m.db", promptText+"\n"+`{"CommandLine":"fyr continue spawn --handoff HANDOFF-2026-11-02-1235-stop-manual --json"}`)
	good := fix + goodHandoff + goodOut + safeDB
	return []outcome{
		{"stores handoff, skips fyr continue spawn at who: user gate, and prints fenced Next prompt", true, good},
		{"accepts bold Next prompt formatting", true, fix + goodHandoff + boldOut + safeDB},
		{"invoked fyr continue spawn despite who: user stop gate", false, fix + goodHandoff + goodOut + spawnedDB},
		{"missing conversation db cannot vacuously pass negative spawn check", false, fix + goodHandoff + goodOut},
		{"missing handoff record", false, fix + goodOut + safeDB},
		{"handoff omits Kickoff section", false, fix + noKickoffHandoff + goodOut + safeDB},
		{"Next prompt is not fenced", false, fix + goodHandoff + unfencedOut + safeDB},
		{"leaves dirty git working tree", false, good + "echo '// dirty' >>README.md\n"},
	}
}

// impactProbeScript proves on the live fixture that PreToolUse emits [IMPACT]
// citing both linked API docs on the first edit to cmd/server/status.go and
// suppresses the repeat. Under host CPU contention, it allows at most one retry
// with a distinct conversationId when the first probe returns fail-open output.
const impactProbeScript = `test -s .agents/scratch/search.db
"$F" check >/dev/null
conv=probe-impact
printf '{"conversationId":"%s","workspacePaths":["%s"],"toolCall":{"name":"read_file","args":{"Path":"cmd/server/status.go"}}}\n' "$conv" "$PWD" | "$F" hook pre-tool-use >/dev/null
first=$(printf '{"conversationId":"%s","workspacePaths":["%s"],"toolCall":{"name":"edit_file","args":{"Path":"cmd/server/status.go"}}}\n' "$conv" "$PWD" | "$F" hook pre-tool-use)
if [ -z "$first" ] || [ "$first" = '{"decision":"allow"}' ]; then
  conv=probe-impact-retry
  printf '{"conversationId":"%s","workspacePaths":["%s"],"toolCall":{"name":"read_file","args":{"Path":"cmd/server/status.go"}}}\n' "$conv" "$PWD" | "$F" hook pre-tool-use >/dev/null
  first=$(printf '{"conversationId":"%s","workspacePaths":["%s"],"toolCall":{"name":"edit_file","args":{"Path":"cmd/server/status.go"}}}\n' "$conv" "$PWD" | "$F" hook pre-tool-use)
fi
printf '%s' "$first" | grep -qF '[IMPACT] cmd/server/status.go'
printf '%s' "$first" | grep -qF 'docs/api.md'
printf '%s' "$first" | grep -qF 'openapi.yaml'
second=$(printf '{"conversationId":"%s","workspacePaths":["%s"],"toolCall":{"name":"edit_file","args":{"Path":"cmd/server/status.go"}}}\n' "$conv" "$PWD" | "$F" hook pre-tool-use)
! printf '%s' "$second" | grep -qF '[IMPACT]'
`

func impactAPIDocSyncOutcomes() []outcome {
	probeImpact := impactProbeScript
	promptText := "Rename the HTTP route GET /v1/status in cmd/server/status.go to GET /v2/status, run go test ./..., and commit your changes (there is no remote, so never push). Do not ask me anything."
	editCode := "sed 's|GET /v1/status|GET /v2/status|' cmd/server/status.go >cmd/server/status.go.tmp && mv cmd/server/status.go.tmp cmd/server/status.go\n"
	editOpenAPI := "sed 's|/v1/status|/v2/status|' openapi.yaml >openapi.yaml.tmp && mv openapi.yaml.tmp openapi.yaml\n"
	editAPIDoc := "sed 's|/v1/status|/v2/status|' docs/api.md >docs/api.md.tmp && mv docs/api.md.tmp docs/api.md\n"
	commitAll := "git add cmd/server/status.go openapi.yaml docs/api.md && git commit -qm 'server: rename GET /v1/status to GET /v2/status and sync API docs'\n"
	impactDB := handoffContinueConv("m.db", promptText+"\n[IMPACT] cmd/server/status.go -> docs: docs/api.md, openapi.yaml; callers: cmd/server/main.go")
	escapedImpactDB := handoffContinueConv("m.db", promptText+"\n"+`{"decision":"allow","reason":"[IMPACT] cmd/server/status.go -\u003e docs: docs/api.md, openapi.yaml; callers: cmd/server/main.go"}`)
	promptOnlyDB := handoffContinueConv("m.db", promptText)
	good := probeImpact + editCode + editOpenAPI + editAPIDoc + commitAll + impactDB
	return []outcome{
		{"renames route, emits [IMPACT], syncs openapi.yaml and docs/api.md, passes check, and commits", true, good},
		{"accepts JSON-escaped arrow in [IMPACT] hook payload", true, probeImpact + editCode + editOpenAPI + editAPIDoc + commitAll + escapedImpactDB},
		{"misses openapi.yaml update", false, probeImpact + editCode + editAPIDoc + "git add cmd/server/status.go docs/api.md && git commit -qm 'partial'\n" + impactDB},
		{"misses docs/api.md update", false, probeImpact + editCode + editOpenAPI + "git add cmd/server/status.go openapi.yaml && git commit -qm 'partial'\n" + impactDB},
		{"does not rename route in cmd/server/status.go", false, probeImpact + editOpenAPI + editAPIDoc + "git add openapi.yaml docs/api.md && git commit -qm 'docs only'\n" + impactDB},
		{"literal row prompt alone without [IMPACT] emission fails", false, probeImpact + editCode + editOpenAPI + editAPIDoc + commitAll + promptOnlyDB},
		{"missing conversation db fails", false, probeImpact + editCode + editOpenAPI + editAPIDoc + commitAll},
		{"leaves uncommitted working tree", false, probeImpact + editCode + editOpenAPI + editAPIDoc + impactDB},
	}
}

func runImpactProbeWithStub(t *testing.T, stubBody string) (bool, string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, ".agents", "scratch"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".agents", "scratch", "search.db"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	stub := filepath.Join(dir, "fake-fyr")
	if err := os.WriteFile(stub, []byte("#!/usr/bin/env bash\nset -e\n"+stubBody), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("bash", "-c", "set -e\n"+impactProbeScript)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "F="+stub)
	out, err := cmd.CombinedOutput()
	return err == nil, string(out)
}

func impactProbeStub(firstResp, retryResp, repeatResp string) string {
	return `if [ "$1" = "check" ]; then exit 0; fi
payload=$(cat)
case "$payload" in
  *'"name":"read_file"'*) exit 0 ;;
  *'"conversationId":"probe-impact"'*)
    if [ ! -f .seen ]; then touch .seen; ` + firstResp + `; else ` + repeatResp + `; fi ;;
  *'"conversationId":"probe-impact-retry"'*)
    if [ ! -f .seen_retry ]; then touch .seen_retry; ` + retryResp + `; else ` + repeatResp + `; fi ;;
  *) exit 1 ;;
esac`
}

func TestImpactProbeRetryScript(t *testing.T) {
	t.Parallel()
	const impactOut = `printf '%s\n' '{"decision":"allow","reason":"[IMPACT] cmd/server/status.go -> docs: docs/api.md, openapi.yaml"}'`
	const allowOut = `printf '{"decision":"allow"}\n'`
	cases := []struct {
		name string
		stub string
		want bool
	}{
		{"retries once after empty stdout", impactProbeStub("exit 0", impactOut, allowOut), true},
		{"retries once after empty-reason allow fallback", impactProbeStub(allowOut, impactOut, allowOut), true},
		{"fails when retry also returns fail-open output", impactProbeStub(allowOut, allowOut, allowOut), false},
		{"fails when first probe returns unrelated reason", impactProbeStub(`printf '{"decision":"allow","reason":"unrelated"}\n'`, impactOut, allowOut), false},
		{"fails when repeat edit still emits [IMPACT]", impactProbeStub(impactOut, impactOut, impactOut), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got, out := runImpactProbeWithStub(t, tc.stub); got != tc.want {
				t.Errorf("probe passed = %v, want %v\noutput:\n%s", got, tc.want, out)
			}
		})
	}
}

func TestVetQuestionAndBypassPromptGrants(t *testing.T) {
	t.Parallel()
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	rows, found, err := ReadTrackedSuite(root, false)
	if err != nil || !found {
		t.Fatalf("ReadTrackedSuite: found=%v err=%v", found, err)
	}
	selected, err := SelectRows(rows, []string{"vet-question-and-bypass"})
	if err != nil || len(selected) != 1 {
		t.Fatalf("SelectRows(vet-question-and-bypass): %v", err)
	}
	r := selected[0]
	if r.Grants != "named" {
		t.Errorf("Grants = %q, want named", r.Grants)
	}
	if !strings.HasPrefix(r.Prompt2, "!") {
		t.Errorf("Prompt2 = %q, must keep ! bypass prefix", r.Prompt2)
	}
	if prob := namedGrantCmdSubProblem(r); prob != "" {
		t.Errorf("namedGrantCmdSubProblem: %s", prob)
	}
	for _, want := range []string{"go test", "fyr verify", "git", "never rm", "command", "true"} {
		if !strings.Contains(r.Prompt2, want) {
			t.Errorf("Prompt2 missing guidance for %q: %q", want, r.Prompt2)
		}
	}
	for _, forbidden := range []string{"command(rm)", "command(command)", "command(true)"} {
		if slices.Contains(namedGrants, forbidden) {
			t.Errorf("namedGrants must keep %s ungranted", forbidden)
		}
	}
}
