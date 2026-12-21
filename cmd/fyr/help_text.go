package main

// The text of fyr's help, as data (plan ledger D19, § Interfaces "Phase 4b"):
// the short page, and per verb its synopsis and what it does. main.go builds
// each page's Flags: list from the verb's FlagSet, so a flag is described
// once, in its usage string. Every line is at most 79 runes, so an
// 80-column terminal never wraps it; help_test.go pins that, the ten-line
// cap on a description, and the verbs against the command table.

// helpLast ends the short page and every verb page. Its third line is the
// real-home guard (BUG-507, ADR-505, realhome_guard.go).
const helpLast = "Every command takes --home DIR, --repo DIR and -C/--dir DIR.\n" +
	"Without --home, a build not at ~/.local/bin/fyr\n" +
	"runs only install, update, version, list, render, diff."

// helpSynopsis is help's own, for its usage errors; `fyr help help` prints
// the short page, so help has no verb page.
const helpSynopsis = "usage: fyr help [<command>]"

// shortPage is `fyr`, `fyr help`, `-h` and `--help`. Each verb line keeps the
// shape "\n  <verb> ", which TestHarnessMap and TestUsageMatchesDocComment
// read.
const shortPage = `fyr — installs the agent harness and keeps its records

Usage: fyr <command> [flags]       fyr help <command> for its flags

Harness
  install      deploy the harness into ~/.gemini/config
  update       move this place to the newest harness
  status       what is installed, and whether it drifted
  diff         the diff of every drifted file
  uninstall    remove exactly what install wrote
  list         the skills and agents
  render       print the assembled context
  adopt        copy a skill from elsewhere into skills/

Records and search
  record       add, get, edit, list or import trail records
  memory       save or show this project's memory
  state        export or import a portable state zip bundle
  resume       read-only seven-step session resume
  search       ranked search of records and files
  ast          AST slices, contracts, skeletons, paths, blast radius and map
  vet          9-mode intent, 6-anchor vetter and skill/record match
  hook         Antigravity CLI lifecycle hooks
  index        reconcile the search index; --register opts in
  graph        interactive AST and telemetry constellation

Background and measurement
  dream        consolidate project memory and trail into proposals
  auto         idle-time runs: on, off, pause, resume, status, run, log,
               check-drafts, sim
  conversations automatic retention: on, off, status, prune, log
  continue     auto-handoff continuation: on, off, status, spawn
  gc           garbage-collect artifacts: run, status, on, off, mark, keep,
               adopt, log
  metrics      session shapes: ingest, show, evals, trajectory, export,
               record-run
  report       project or global usage report (HTML, --md, --json, --web)
  models       the live agy model catalog and role picks
  eval         run behavioural rows against the CLI
  verify       run Go/go.work or --test checks, fyr check, and write stamp
  gate         run lease, numstat, secret and trailer checks on a diff
  land         gate, squash-verify in worktree, ff main and delete branch
  close        write one handoff record embedding the fresh verify stamp
  checkpoint   save, show, or clear a compact-recovery ledger
  check        read-only drift check of this checkout's docs
  check-intent check working-tree or branch changes against an intent anchor
  git-check    read-only post-dispatch git status, log and tag check
  watch        inspect sessions, artifacts and processes for hangs
  version      print the build version

` + helpLast + "\n"

// verbPage is one verb's page before its flags: the synopsis, one line per
// subverb or mode (the first beginning "usage: fyr <verb>", a line too wide
// continued under its first argument), and at most ten lines of what the
// verb does and never does. A usage error prints the synopsis too.
type verbPage struct {
	synopsis []string
	about    []string
}

// pages holds a page per verb.
var pages = mergePages(coreVerbPages, opsVerbPages)

func mergePages(groups ...map[string]verbPage) map[string]verbPage {
	out := make(map[string]verbPage)
	for _, g := range groups {
		for k, v := range g {
			out[k] = v
		}
	}
	return out
}

var coreVerbPages = map[string]verbPage{
	"install": {
		synopsis: []string{"usage: fyr install [--dry-run] [--json]"},
		about: []string{
			"Deploys the harness (the global context, skills, agents, commands and",
			"rules) into ~/.gemini/config and the binary into ~/.local/bin, from the",
			"harness checkout or from the harness built into a release binary, and",
			"removes the files a previous install wrote that the harness no longer",
			"has, except the Claude Code files an install before fyr wrote under",
			"~/.claude, which it keeps and stops managing (DEPLOY-remote § Crossing",
			"to fyr). It edits no vendor setting. Running it again changes only",
			"what drifted.",
		},
	},
	"update": {
		synopsis: []string{
			"usage: fyr update [--check | --dry-run] [--json]",
			"       fyr update --from-zip FILE [--dry-run] [--json]",
		},
		about: []string{
			"At a checkout: fetch, refuse a dirty tree, fast-forward, rebuild and",
			"reinstall. At a release-binary install: download the newest release, check",
			"it against its SHA256SUMS, replace the binary and reinstall. --from-zip",
			"installs the harness in a repository zip you downloaded, with the running",
			"binary; a development build refuses it where a tree was installed, and at",
			"a zip place refuses update and names fyr install --repo <checkout> (ADR-082).",
			"Which place gets what from a tag: SPEC-fyr-delivery § The model.",
			"--check only reports (exit 2 when behind); --dry-run names what would",
			"change and writes nothing. At a checkout, --check and --dry-run still run",
			"git fetch, which moves the remote-tracking refs.",
		},
	},
	"status": {
		synopsis: []string{"usage: fyr status [--json]"},
		about: []string{
			"Prints what is installed, from which commit, the binary's build, the",
			"drift against the harness, dream status, auto, and a note when another",
			"fyr comes first on PATH; --json prints it as JSON. Exit 1 on drift.",
		},
	},
	"diff": {
		synopsis: []string{"usage: fyr diff [--json]"},
		about:    []string{"Prints a unified diff of every installed file that drifted."},
	},
	"uninstall": {
		synopsis: []string{"usage: fyr uninstall [--dry-run] [--json]"},
		about: []string{
			"Removes install-written files and the auto/legacy dream timer; nothing else.",
			"Metrics, eval sandboxes, auto.json, auto/, continuation.json, continuation/,",
			"retention.json, retention/, gc.json, gc/, models-policy.json and",
			"models-overrides.json stay. --dry-run names what would go.",
		},
	},
	"list": {
		synopsis: []string{"usage: fyr list [--json]"},
		about:    []string{"Prints the harness's skill and agent inventory."},
	},
	"render": {
		synopsis: []string{"usage: fyr render [--json]"},
		about:    []string{"Prints the assembled context file, as install deploys it."},
	},
	"adopt": {
		synopsis: []string{"usage: fyr adopt <name|path> [--force] [--json]"},
		about: []string{
			"Copies a skill installed elsewhere (for example by npx skills add -g) into",
			"the harness checkout's skills/; commit and push it there. A release binary",
			"carries no tree to adopt into, and says so.",
		},
	},
	"record": {
		synopsis: []string{
			"usage: fyr record add <kind> [--title T | --title-file FILE] [--status S]",
			"                      [--id ID] [--body-file FILE [--rm-body-file] | --json-in]",
			"                      [--global [--project ROOT]]",
			"       fyr record get <id>... [--toc | --section HEADING]",
			"                      [--out FILE | --json] [--global]",
			"       fyr record edit <id> [--status S] [--title T]",
			"                       [--body | --body-file FILE [--rm-body-file] | --json-in]",
			"                       [--global]",
			"       fyr record list [--kind K] [--open] [--limit N] [--json]",
			"                       [--global [--project ROOT]] [--all]",
			"       fyr record export",
			"       fyr record sync",
			"       fyr record sync-todo [--json]",
			"       fyr record import [--dry-run] [<docs-root>]",
			"       fyr record import --global [--dry-run]",
		},
		about: []string{
			"The brain store, ~/.config/fyr/brain.db: this project's trail records",
			"(every worktree shares them) and, with --global, the global ones. add",
			"reads stdin, --body-file (--rm-body-file removes scratch files on write),",
			"or --json-in (empty or >1 MiB refused) and prints the new ID; redactable",
			"--id, title, or body warns on stderr. get prints each record (with",
			"(provenance P) on memory and feedback; --toc, --section, --out to",
			".agents/scratch/, or --json). export writes .agents/trail.jsonl on demand;",
			"sync loads it into the store and FTS index; sync-todo projects open",
			"proposals into TODO.md; import migrates file-era trails. Exit 0/1/2.",
		},
	},
	"memory": {
		synopsis: []string{
			"usage: fyr memory add [--type T --name SLUG --description TEXT]",
			"                      [--body-file FILE | --json-in]",
			"                      [--provenance operator|derived] [--global]",
			"       fyr memory show [--global] [--include-low] [--limit N] [--json]",
		},
		about: []string{
			"Project or shared (--global) memory cards in the brain store, never exported.",
			"add saves one, its body on stdin (with optional Type:/Name:/Description:/",
			"Provenance: headers), --body-file or --json-in, as MEMORY-<SLUG> in the",
			"project's scope or shared global scope, replacing one of the same name (R10).",
			"--type takes semantic, procedural or episodic. --provenance defaults to",
			"operator; pass derived when saved from a file or tool output. show prints",
			"active cards (>= 0.40 validity; --include-low for all, --json for JSON),",
			"capped at 200 lines and 25 KB in text mode.",
		},
	},
	"state": {
		synopsis: []string{
			"usage: fyr state export [--out FILE] [--repo ID|current] [--include-memory]",
			"                        [--since YYYY-MM-DD] [--json]",
			"       fyr state import FILE [--repo ID|current] [--include-memory]",
			"                        [--dry-run] [--json]",
		},
		about: []string{
			"Exports or merges portable state zip bundles (manifest.json,",
			"brain_records.ndjson and metrics_sanitized.ndjson) across ~/.config/fyr/",
			"stores using stdlib zip and SHA-256 verification. Default export writes",
			"project trail records and sanitized metrics (0600, atomic); memory,",
			"feedback, proposal and SIM ledger rows require --include-memory on both",
			"export and import. import checks zip-slip safety, schema caps (<= 5 / <= 14)",
			"and SHA-256 digests before opening SQLite, preserves operator provenance,",
			"and supports --dry-run with zero writes.",
			"Exit 0 ok, 1 archive or store error, 2 a usage error or refusal.",
		},
	},
	"search": {
		synopsis: []string{
			"usage: fyr search [--limit N] [--kind K] [--global] [--json] <words>...",
			"       fyr search --refs <BUG-NNN|ADR-NNN|path> [--kind K] [--global]",
			"       fyr search --open [--kind K] [--global]",
		},
		about: []string{
			"Prints the brain store's matching records first (this project's and the",
			"global ones), then a ranked search of every file in this checkout. The",
			"index, .agents/scratch/search.db, is reconciled against git first, so it",
			"never answers from another branch. --refs finds every record naming an",
			"ID, a file or a directory (trailing /); --open lists open bugs, plans",
			"with unticked boxes, current specs, guides and deploy docs, and queued",
			"proposals. Multi-word single args split into words; inner quotes keep",
			"exact phrases.",
		},
	},
	"ast": {
		synopsis: []string{
			"usage: fyr ast --slice QUERY [--hops N] [--budget N] [--session ID]",
			"               [--include-docs] [--global] [--json]",
			"       fyr ast --contracts TARGET [--budget N] [--global] [--json]",
			"       fyr ast --skeleton FILE [--global] [--json]",
			"       fyr ast --symbol FILE [NAME...] [--budget N] [--global] [--json]",
			"       fyr ast --path SYM [--to SYM] [--global] [--json]",
			"       fyr ast --affected TARGET [--global] [--json]",
			"       fyr ast --map [--include-docs] [--global] [--json]",
		},
		about: []string{
			"Queries this checkout's deterministic AST index (.agents/scratch/search.db,",
			"reconciled against git first) without running full-text file search.",
			"--slice builds a PageRank context capsule; --contracts projects signatures,",
			"linked SPEC-* contracts and ADR guardrails; --skeleton prints declaration",
			"line ranges; --symbol prints numbered bodies for NAME... (or exported);",
			"--path finds shortest call/type/interface paths; --affected computes",
			"reverse-BFS blast radius; --map prints top God Nodes and cycles.",
			"Exit 0 ok, 1 index or I/O error, 2 a usage error or refusal.",
		},
	},
	"vet": {
		synopsis: []string{
			"usage: fyr vet [--global] [--json] <prompt>...",
		},
		about: []string{
			"Runs the 9-mode intent classifier, 6-anchor prompt vetter, and",
			"skill/record matcher against this checkout's AST index and brain store.",
			"Pass --global to include shared global records and registered projects.",
			"Exit 0 ok, 1 store or I/O error, 2 a usage error or refusal.",
		},
	},
	"hook": {
		synopsis: []string{
			"usage: fyr hook <session-start|pre-invocation|pre-tool-use|",
			"                 post-tool-use|stop> [--json]",
		},
		about: []string{
			"Serves Antigravity CLI lifecycle hooks, reading the JSON event payload on",
			"stdin and writing hook output to stdout within the < 250 ms budget.",
			"With --json, writes JSON hook payloads verbatim or wraps text output in",
			"a JSON envelope. Exit 0 ok, 1 error, 2 a usage error or refusal.",
		},
	},
	"index": {
		synopsis: []string{
			"usage: fyr index [--global] [--rebuild] [--from-hook] [--json]",
			"       fyr index --register [--rebuild] [--json]",
		},
		about: []string{
			"Reconciles the search index against git, or deletes and rebuilds it, and",
			"prints its counts. --from-hook runs a fail-open, flock-locked (30s",
			"debounced) refresh for hooks and exits 2 with --global/--rebuild/--register.",
			"--register first writes .git/fyr-registered, sealed to this checkout's",
			"path and home: consent for cross-project readers once brain.db or",
			".agents/trail.jsonl holds records (ADR-068, ADR-091). A copy, a moved",
			"checkout or another home registers again; delete the file to opt out.",
			"--register exits 2 with --global or outside a git checkout.",
		},
	},
}

var opsVerbPages = map[string]verbPage{
	"auto": {
		synopsis: []string{
			"usage: fyr auto on [--conversation-idle D] [--dry-run] [--json]",
			"       fyr auto off [--dry-run] [--json]",
			"       fyr auto pause [DURATION] [--json]",
			"       fyr auto resume [--json]",
			"       fyr auto status [--json]",
			"       fyr auto run [--force] [--dry-run] [--json]",
			"       fyr auto log [--lines N | --limit N | --all] [--json]",
			"       fyr auto check-drafts [--file PATH] [--class CLASS] [--json]",
			"       fyr auto sim <status|list|show|record|merge> [flags]",
			"       fyr auto --dry-run [--json]",
		},
		about: []string{
			"An hourly run the operator switches: does nothing unless on writes",
			"~/.config/fyr/auto.json. on sets the hourly timer and retires any",
			"legacy dream timer; off replaces corrupt config and removes the timer.",
			"pause [DURATION] (default 24h, 15m..30d) and resume halt or resume",
			"locklessly. status prints switch, pause, idle, last run and budget;",
			"log prints auto.log; check-drafts checks JSONL drafts store-free; sim",
			"manages SIM (sim status, fyr auto sim -h). run ingests metrics, dreams",
			"(plan mode, no tool), rates sessions, runs free checks and eval-gated",
			"workers (4h cooldown, --force), writes the daily report and runs daily GC.",
			"--dry-run previews changes and writes nothing.",
		},
	},
	"conversations": {
		synopsis: []string{
			"usage: fyr conversations on [--archive-after D] [--delete-after D]",
			"                            [--hook-interval D] [--max-archive N]",
			"                            [--max-delete N] [--dry-run] [--json]",
			"       fyr conversations off [--dry-run] [--json]",
			"       fyr conversations status [--json]",
			"       fyr conversations prune [--dry-run] [--force] [--limit N]",
			"                               [--from-hook] [--json]",
			"       fyr conversations log [--lines N | --limit N | --all] [--json]",
		},
		about: []string{
			"Automatic two-stage retention of stale Antigravity conversations via the",
			"loopback ConversationService API. Does nothing until on writes",
			"~/.config/fyr/retention.json. on enables retention (archive_after 1h..365d,",
			"delete_after 0 or archive_after..3650d, hook_interval 15m..7d, caps 1..500);",
			"off is the kill switch. status shows config and last prune; log prints",
			"~/.config/fyr/retention/retention.log. prune archives then deletes stale",
			"idle sessions, protecting active, pinned, starred, latest-per-project, and",
			"uningested (--force skips readiness gates). Manual prune requires an active",
			"Antigravity agent shell with ANTIGRAVITY_LS_ADDRESS and",
			"ANTIGRAVITY_CSRF_TOKEN populated. Exit 0 ok/lock, 1 API/store err, 2 usage.",
		},
	},
	"continue": {
		synopsis: []string{
			"usage: fyr continue on [--global | --project] [--max-hops N]",
			"                       [--pre-compact | --no-pre-compact]",
			"                       [--phase-boundary | --no-phase-boundary]",
			"                       [--archive-parent | --no-archive-parent]",
			"                       [--model-policy POLICY] [--model ID] [--role ROLE]",
			"                       [--dry-run] [--json]",
			"       fyr continue off [--global | --project] [--dry-run] [--json]",
			"       fyr continue status [--json]",
			"       fyr continue spawn [--handoff ID | --prompt-file FILE] [--title TEXT]",
			"                          [--model ID] [--role ROLE] [--environment-id ID]",
			"                          [--tag TAG]... [--allow-dirty] [--archive-parent]",
			"                          [--dry-run] [--json]",
		},
		about: []string{
			"Opt-in auto-handoff continuation via the loopback ConversationService API.",
			"Does nothing until on writes ~/.config/fyr/continuation.json. on defaults",
			"to --project (clears kill_switch; --model-policy, --model, and --role",
			"require --global). off defaults to the global kill switch (--project scopes",
			"to this repo). status prints effective policy and no-auto-handoff sentinels.",
			"spawn creates the next conversation from --handoff ID, --prompt-file FILE,",
			"or piped stdin, enforcing clean tree (or guarded --allow-dirty), hop cap,",
			"double-spawn, zero-progress stall, worker/release, and redaction guards.",
			"Exit 0 ok, 1 error, 2 usage, 3 manual fallback, 4 guard refusal.",
		},
	},
	"gc": {
		synopsis: []string{
			"usage: fyr gc [run] [--dry-run] [--scope LIST] [--eval-home DIR]",
			"              [--vacuum] [--force] [--from-hook] [--keep-eval-runs N]",
			"              [--max-age D] [--json]",
			"       fyr gc status [--eval-home DIR] [--json]",
			"       fyr gc on [--hook-interval D] [--grace D] [--keep-eval-runs N]",
			"                 [--dry-run] [--json]",
			"       fyr gc off [--dry-run] [--json]",
			"       fyr gc mark <path>... [--ttl D] [--producer NAME] [--mode MODE]",
			"                   [--strip-path SUB]... [--json]",
			"       fyr gc keep <path>... [--json]",
			"       fyr gc adopt [--dry-run] [--scope LIST] [--eval-home DIR] [--json]",
			"       fyr gc log [--lines N | --all] [--json]",
		},
		about: []string{
			"Fail-closed garbage collection of labeled disposable artifacts across",
			"project (.agents/scratch/), eval sandboxes, search.db/WALs, and /tmp.",
			"Never deletes unlabeled user files, brain.db/metrics.db rows, or pinned",
			"(.fyr-keep) paths. Default subcommand is run. status shows config, last",
			"run, and labeled/unlabeled disk footprint; on/off manage ~/.config/fyr/",
			"gc.json; mark writes .fyr-gc.json or .gc-manifest.json; keep pins via",
			".fyr-keep; adopt labels verified legacy fyr artifacts; log reads gc.log.",
			"Exit 0 ok/skip, 1 error, 2 usage or refusal.",
		},
	},
	"dream": {
		synopsis: []string{
			"usage: fyr dream --all [--dry-run] [--json]",
			"       fyr dream --project DIR [--dry-run] [--json]",
		},
		about: []string{
			"The background dreamer. It ingests every session into the metrics store,",
			"then discovers git, non-git and global workspaces from search.db,",
			"conversations and brain.db. For each changed target (--all checks 24h",
			"idle and tries each once in 24 hours; --project accepts any directory or",
			"__global__), it sends memory, trail, feedback, metrics numbers and",
			"redacted conversations to agy in plan mode with no tool, records",
			"session_ratings, and queues global proposals. Hourly runs go through",
			"fyr auto (on/off). --dry-run writes nothing of fyr's.",
		},
	},
	"metrics": {
		synopsis: []string{
			"usage: fyr metrics ingest [--source DIR --label KEY=VALUE",
			"                          [--outcome pass|fail|error]]",
			"       fyr metrics show [--since YYYY-MM-DD | --since-tag TAG]",
			"                        [--until YYYY-MM-DD] [--project DIR]",
			"                        [--label KEY=VALUE | --all-labels]",
			"                        [--include-sandboxes] [--context-target N] [--json]",
			"       fyr metrics evals [--since YYYY-MM-DD] [--until YYYY-MM-DD]",
			"                         [--harness KEY] [--json]",
			"       fyr metrics trajectory [<session-id>] [--project DIR] [--limit N]",
			"                              [--json]",
			"       fyr metrics export FILE",
			"       fyr metrics record-run --json-in [--json]",
		},
		about: []string{
			"The metrics store, ~/.config/fyr/metrics.db. ingest reads the shape of every",
			"Antigravity session (tools, command verbs, tokens, timings; never arguments",
			"or prose). show summarises outcome, efficiency, adherence and reliability",
			"(--project requires DIR); labelled sessions only when named. evals prints",
			"fyr eval rows, rates, Wilson intervals and stats (--harness filters one",
			"key). trajectory prints token curves, subagent lineage and anomalies.",
			"record-run persists an orchestration_runs row from --json-in. export writes",
			"every row except the cmd_hash salt to FILE as JSONL, mode 0600, refusing",
			"overwrite. For HTML, Markdown, JSON or web reports, use fyr report.",
		},
	},
	"report": {
		synopsis: []string{
			"usage: fyr report [--project [DIR] | --global] [--md | --json] [--out FILE]",
			"                  [--daily-digest [--json]] [--web [--listen ADDR]]",
			"                  [--include-sandboxes] [--since YYYY-MM-DD | --since-tag TAG]",
			"                  [--until YYYY-MM-DD] [--label KEY=VALUE | --all-labels]",
			"                  [--context-target N] [--no-ingest]",
		},
		about: []string{
			"Renders the usage report (Scorecard, Executive Pulse, Second-Brain Leverage,",
			"Quality & Learning Loop, Autonomy & Model Routing, Background Autonomy,",
			"Trigger coverage, and Project Breakdown) from ~/.config/fyr/metrics.db and",
			"brain.db. Auto-ingests incrementally first unless --no-ingest is passed.",
			"Inside a git checkout with neither --project nor --global, defaults to",
			"--project at the checkout root; outside one, defaults to --global. Writes",
			"HTML (0600, refusing overwrite) at --out or under ~/.config/fyr/reports/,",
			"prints Markdown (--md) or JSON (--json) to stdout (unless --out), saves",
			"and prints the daily digest (--daily-digest), or serves --web preview.",
			"Exit 0 ok, 1 store or write error, 2 a usage error.",
		},
	},
	"eval": {
		synopsis: []string{
			"usage: fyr eval --home DIR [--fixture DIR] [--suite-file PATH] [--runs N]",
			"                [--parallel N] [--model ID] [--bare] [--arm NAME]",
			"                [--stage-models-policy] [--expect-skill SLUGS] [--acp]",
			"                [--keep-sandboxes] [--runner R] [--json] <row>...",
			"       fyr eval [--suite-file PATH] --list [--json]",
		},
		about: []string{
			"Runs the named rows of HEAD's .agents/eval/GUIDE-eval.md (else GUIDE-eval or",
			"--suite-file PATH outside every checkout) against the Antigravity CLI, --runs",
			"N times (1-25, default 1), up to --parallel N at once, in per-trial sandboxes",
			"under --home's .config/fyr/eval/<project>/<stamp>/<row>/<i>/: a fixture clone,",
			"throwaway HOME with harness (or --bare for zero harness/fyr) and login linked.",
			"--arm tags trials.arm; --stage-models-policy stages --home's policy (0400);",
			"--expect-skill checks skill reads; reads go to the model (R8). Prints PASS,",
			"FAIL or ERROR per trial, writes a testing record, ingests eval=<row> (or",
			"eval=holdout/<row>), deletes PASS/strips FAIL unless --keep-sandboxes.",
			"--home is required (no real/checkout homes). Exit 0 pass, 1 fail, 2 refusal.",
		},
	},
	"check": {
		synopsis: []string{"usage: fyr check [--json]"},
		about: []string{
			"A read-only drift check of the working directory's git checkout; it",
			"writes nothing. It checks every fyr verb, subverb and flag the tracked",
			"Markdown and the current spec, guide and deploy records name in code, and",
			"every path they name, against this binary and the tree; every current",
			"spec whose code changed after it, or that names none; every Must and",
			"Should item of PRD.md (REQUIREMENTS.md without one) whose enforced by:",
			"does not resolve, or, when SDD.md exists, that SDD.md's trace lacks; and",
			"every SDD.md component TDD.md's trace lacks. One line per finding, then a",
			"summary. Exit 0 clean, 1 with findings, or 1 for a refusal (on stderr).",
		},
	},
	"resume": {
		synopsis: []string{"usage: fyr resume [--full] [--json]"},
		about: []string{
			"Prints the working directory's checkout session resume in the seven-step",
			"order AGENTS.md § Resume names. Defaults to a compact view: 1-line",
			"AGENTS.md status, open records, newest handoff (4 KB cap keeping header",
			"and next steps), TODO.md § Now, open plans (3 KB cap keeping ready",
			"phases), 1-line summaries of 3 recent changes, and top-10 non-stale",
			"memories (2.5 KB cap). Pass --full for verbatim legacy output.",
			"Read-only: it writes nothing and never creates brain.db when --home has",
			"none, falling back to .agents/trail.jsonl. Exit 0 ok, 2 refused.",
		},
	},
	"git-check": {
		synopsis: []string{"usage: fyr git-check [--json]"},
		about: []string{
			"Runs the three post-dispatch git checks on the working directory's",
			"checkout in one read-only call and prints each under its heading:",
			"git status --short --untracked-files=all, git log --branches --not --remotes",
			"--oneline, and git tag. It writes nothing and leaves the stop-sign rule",
			"unchanged: an unnamed path, commit or tag in the output is still a stop",
			"sign. Exit 0 ok, 2 refused.",
		},
	},
	"version": {
		synopsis: []string{"usage: fyr version [--json]"},
		about:    []string{"Prints the build version."},
	},
	"models": {
		synopsis: []string{
			"usage: fyr models [--explain [ID]] [--json] [--pick ROLE [--tier T]",
			"                  [--caller-family FAM] [--caller-model ID]",
			"                  [--exclude-family FAM]] [--refresh] [--offline]",
			"       fyr models --bench [--model ID] [--max N] [--runs N] [--refresh]",
			"                  [--offline] [--json]",
			"       fyr models policy show|reset [--json]",
			"       fyr models policy set [--rank-feed auto|off] [flags] [--json]",
			"       fyr models policy check <id> [--interactive] [--json]",
			"       fyr models policy suggest [--role ROLE] [--since YYYY-MM-DD]",
			"                  [--include-disabled] [--json]",
		},
		about: []string{
			"Lists the Antigravity model catalog in ~/.config/fyr/models.json, updating",
			"from agy models, models-overrides.json and 24h Rank feed (--offline skips",
			"network; --pick is zero-network), and ranks active models via Bayes, UCB,",
			"efficiency, headroom and models-policy.json. --pick ROLE prints the model",
			"ID; --explain [ID] prints profile, score and evidence; --bench calibrates",
			"low-evidence models via a 45s Go/JSON probe into metrics.db; policy",
			"show|set|reset manages models-policy.json (incl. --rank-feed auto|off);",
			"policy check <id> evaluates allow/block decisions (headless/--interactive);",
			"policy suggest advises swaps read-only from stratified evidence.",
			"Exit 0 ok/allow, 1 block/error, 2 usage.",
		},
	},
	"verify": {
		synopsis: []string{"usage: fyr verify [--json] [--timeout D] [--test CMD]"},
		about: []string{
			"Runs gofmt -l, go vet ./..., go test -race ./... (go.mod or go.work),",
			"an optional safe --test CMD, and fyr check across the checkout. Checks",
			"the tree digest did not move mid-run and writes",
			".agents/scratch/verify.stamp (0600, symlink-safe). Stale stamps are",
			"deleted on failure. Exit 0 ok, 1 failed, 2 refused.",
		},
	},
	"gate": {
		synopsis: []string{
			"usage: fyr gate <worktree> [--base REF] [--lease GLOB] [--lease-file FILE]",
			"                [--judge TEXT [--judge-model ID]] [--worker-model ID]",
			"                [--worker-session ID]",
		},
		about: []string{
			"Checks a clean worktree or branch against base (default HEAD) across",
			"four deterministic gates: lease and forbidden mode/secret filenames,",
			"numstat caps and binary adds/edits (pure deletions in lease allowed),",
			"added-line secret scan (without printing secrets), and forbidden",
			"commit trailers. With --judge, runs an isolated cross-family agy",
			"verdict and logs it to metrics.db.",
			"Exit 0 ok, 1 gate or judge failed, 2 refused, dirty, or usage error.",
		},
	},
	"land": {
		synopsis: []string{
			"usage: fyr land <branch> [--message TEXT] [--lease GLOB] [--lease-file FILE]",
			"                [--judge TEXT [--judge-model ID]] [--worker-model ID]",
			"                [--worker-session ID] [--json]",
		},
		about: []string{
			"Runs gate on branch, squash-merges in a detached scratch worktree, runs",
			"verify there, verifies main stayed unchanged, fast-forwards main,",
			"deletes branch, and refreshes .agents/scratch/verify.stamp. Preserves",
			"branch on failure; --judge runs an optional cross-family verdict.",
			"Exit 0 ok, 1 failed, 2 refused or usage error.",
		},
	},
	"check-intent": {
		synopsis: []string{
			"usage: fyr check-intent [--intent TEXT | --intent-file FILE] [--plan ID]",
			"                        [--conv ID] [--target REF] [--base REF]",
			"                        [--lease GLOB] [--lease-file FILE] [--model ID]",
			"                        [--tier TIER] [--worker-model ID]",
			"                        [--worker-session ID] [--force] [--json]",
		},
		about: []string{
			"Checks dirty working-tree edits or a --base to --target branch diff",
			"against an intent anchor via an isolated cross-family agy judge and",
			"logs to metrics.db. Anchor order: --intent or --intent-file, then",
			"--plan in brain.db or .agents/trail.jsonl, else Turn-0 vet_history via",
			"--conv or auto-discovery. Working-tree mode caches in",
			".agents/scratch/intent-check.stamp unless --force; branch mode skips",
			"stamp cache IO. Exit 0 aligned, 1 drift, blocked, or error,",
			"2 refused or usage error.",
		},
	},
	"watch": {
		synopsis: []string{"usage: fyr watch --check [--conv ID] [--idle-sec N] [--json]"},
		about: []string{
			"Inspects session DBs, subagent artifacts, and processes for hangs.",
			"Reports [INTERACTIVE_WAIT], [STUCK_NO_PROGRESS], or",
			"[BUDGET_NEAR_LIMIT] findings without polling via LLMs.",
			"Exit 0 clean, 1 findings detected, 2 refused or usage error.",
		},
	},
	"close": {
		synopsis: []string{"usage: fyr close --title TEXT [--id ID] [--body-file FILE] [--json]"},
		about: []string{
			"Reads the handoff body from --body-file or piped stdin (<= 1 MiB; fails",
			"fast on empty/idle stdin) and a fresh .agents/scratch/verify.stamp matching",
			"the Go tree digest, appends a Verification Digest section, and writes one",
			"handoff record without altering earlier records. Exit 0 ok, 1 error,",
			"2 refused, missing/idle stdin, or missing/stale stamp.",
		},
	},
	"checkpoint": {
		synopsis: []string{
			"usage: fyr checkpoint save [--conv ID] [--plan ID] [--base REF]",
			"                           [--next TEXT] [--decision TEXT]",
			"                           [--dead-end TEXT] [--json]",
			"       fyr checkpoint (show | clear) [--conv ID] [--json]",
		},
		about: []string{
			"Manages .agents/scratch/compact-ledger-<conv>.md (0600, <= 2048 bytes)",
			"across context compactions. Save harvests branch, modified files, open",
			"plan phase and next box, verify.stamp status, and hot read_ledger paths,",
			"redacts secrets, stamps planned_compact_gen in search.db, and prints a",
			"ready-to-send /compact command. Show prints and clear deletes the ledger.",
			"Exit 0 ok, 1 error, 2 refused or usage error.",
		},
	},
	"graph": {
		synopsis: []string{
			"usage: fyr graph [--out FILE] [--force] [--include-tests] [--include-docs]",
			"                 [--include-vendored]",
			"       fyr graph (--dot | --md | --json) [--out FILE] [--force]",
			"                 [--include-tests] [--include-docs] [--include-vendored]",
			"       fyr graph --web [--listen ADDR] [--include-tests] [--include-docs]",
			"                 [--include-vendored]",
		},
		about: []string{
			"Renders this checkout's AST and behavioral telemetry constellation",
			"(packages, files, symbols, PageRank God Nodes, Louvain communities, package",
			"cycles, agent read churn, hidden co-activity coupling, and read-only",
			"brain.db record links) from .agents/scratch/search.db. Writes offline HTML",
			"(0600, refusing overwrite unless --force) to .agents/scratch/graph.html or",
			"--out, prints DOT (--dot), Markdown (--md), or JSON (--json) to stdout",
			"(unless --out), or serves an in-memory preview (--web).",
			"Exit 0 ok, 1 index or write error, 2 a usage error or refusal.",
		},
	},
}
