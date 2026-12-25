# Field Report Read-Only Queries & Fallbacks

All commands below are strictly read-only. Never open `metrics.db`, `search.db`, or `brain.db` read-write, never follow symlinks under `~/.config/fyr/`, and never print unredacted paths, usernames, hostnames, emails, or credentials into the output bundle.

## 1. Read-Only SQLite Helpers (With Fallbacks)

Use `sqlite3 -readonly` first; fall back cleanly to Python's stdlib `sqlite3` module in URI read-only mode (`mode=ro`) when the `sqlite3` CLI is absent. If an older client `metrics.db` schema lacks a newer table or column (such as `orchestration_runs` or `background_runs.halt_reason`), record the missing-table note in `summary.md` and continue with the remaining queries.

```bash
ro_sql() {
  local db="$1"
  local sql="$2"
  if [ ! -f "$db" ] || [ -L "$db" ]; then
    echo "unavailable: missing or symlinked DB"
    return 0
  fi
  if command -v sqlite3 >/dev/null 2>&1; then
    sqlite3 -readonly -cmd ".timeout 2000" -header -column "$db" "$sql"
  elif command -v python3 >/dev/null 2>&1; then
    python3 - "$db" "$sql" <<'PY'
import sqlite3, sys, urllib.parse
db, sql = sys.argv[1], sys.argv[2]
uri = "file:" + urllib.parse.quote(db, safe="/") + "?mode=ro"
conn = sqlite3.connect(uri, uri=True, timeout=2.0)
try:
    cur = conn.execute(sql)
    cols = [d[0] for d in (cur.description or [])]
    if cols:
        print("\t".join(cols))
        for row in cur.fetchall():
            print("\t".join("" if v is None else str(v) for v in row))
finally:
    conn.close()
PY
  else
    echo "sqlite3_unavailable"
  fi
}

# Headerless tab-separated variant for safe shell iteration (handles spaces in paths).
ro_sql_tsv() {
  local db="$1"
  local sql="$2"
  if [ ! -f "$db" ] || [ -L "$db" ]; then
    return 1
  fi
  if command -v sqlite3 >/dev/null 2>&1; then
    sqlite3 -readonly -cmd ".timeout 2000" -noheader -separator $'\t' "$db" "$sql"
  elif command -v python3 >/dev/null 2>&1; then
    python3 - "$db" "$sql" <<'PY'
import sqlite3, sys, urllib.parse
db, sql = sys.argv[1], sys.argv[2]
uri = "file:" + urllib.parse.quote(db, safe="/") + "?mode=ro"
conn = sqlite3.connect(uri, uri=True, timeout=2.0)
try:
    for row in conn.execute(sql).fetchall():
        print("\t".join("" if v is None else str(v) for v in row))
finally:
    conn.close()
PY
  else
    return 1
  fi
}
```

If both `sqlite3` and `python3` are missing (`sqlite3_unavailable`), derive workload and failure aggregates from `"$RAW_DIR/report-30d.json"`, `"$RAW_DIR/trajectory.txt"`, `"$RAW_DIR/gc-status.txt"`, `fyr auto log --lines 50`, and the disk commands in Section 3, and record `query_mode: cli-only (sqlite3 unavailable)` in `summary.md`.

## 2. Read-Only `metrics.db` & `search.db` Queries

Set `METRICS_DB="$HOME/.config/fyr/metrics.db"` and `SEARCH_DB="$HOME/.config/fyr/search.db"`. Timestamp expressions below normalize both Unix seconds and Unix milliseconds cleanly. If `--since <YYYY-MM-DD>` was provided, replace `'now', '-30 days'` with `'<YYYY-MM-DD>'`.

### Q1. `orchestration_runs` (30d and All-Time)

```sql
-- 30-day orchestration runs (ts is RFC3339 TEXT)
SELECT kind, status,
       COALESCE(NULLIF(halt_code, ''), '(none)') AS halt_code_norm,
       COALESCE(NULLIF(worker_model, ''), '(empty)') AS worker_model_norm,
       COALESCE(NULLIF(judge_model, ''), '(empty)') AS judge_model_norm,
       COALESCE(NULLIF(verdict, ''), '(empty)') AS verdict_norm,
       COUNT(*) AS runs, SUM(units) AS units, SUM(defect_rounds) AS defect_rounds,
       SUM(passed) AS passed, SUM(failed) AS failed,
       ROUND(AVG(duration_ms) / 1000.0, 1) AS avg_wall_s
FROM orchestration_runs
WHERE ts >= strftime('%Y-%m-%dT%H:%M:%SZ', 'now', '-30 days')
GROUP BY kind, status, halt_code_norm, worker_model_norm, judge_model_norm, verdict_norm
ORDER BY runs DESC;
```

Drop the `WHERE ts >= ...` clause for the all-time aggregate.

### Q2. `background_runs` (`auto` & `dream`, 30d and All-Time)

```sql
-- 30-day background runs (normalizes seconds or milliseconds)
SELECT kind, outcome,
       COALESCE(NULLIF(halt_reason, ''), '(none)') AS halt_reason_norm,
       COUNT(*) AS runs,
       SUM(projects_checked) AS projects_checked,
       SUM(proposals_written) AS proposals,
       SUM(ratings_written) AS ratings,
       SUM(worker_ran) AS workers_ran,
       SUM(applied) AS applied,
       ROUND(AVG(duration_ms) / 1000.0, 1) AS avg_wall_s,
       ROUND(MAX(duration_ms) / 1000.0, 1) AS max_wall_s
FROM background_runs
WHERE (CASE WHEN ts >= 100000000 AND ts < 100000000000 THEN ts * 1000 ELSE ts END)
      >= (CAST(strftime('%s', 'now', '-30 days') AS INTEGER) * 1000)
GROUP BY kind, outcome, halt_reason_norm
ORDER BY kind, runs DESC;
```

Drop the `WHERE` clause for all-time totals.

### Q3. `session_ratings` (Aggregates Only — Never Raw `summary`)

```sql
-- Alignment and score distribution (30d)
SELECT COALESCE(NULLIF(plan_alignment, ''), '(none)') AS plan_alignment_norm,
       COUNT(*) AS sessions,
       ROUND(AVG(outcome_score), 2) AS avg_outcome,
       ROUND(AVG(token_efficiency), 2) AS avg_tok_eff
FROM session_ratings
WHERE (CASE WHEN evaluated_at >= 100000000 AND evaluated_at < 100000000000
            THEN evaluated_at * 1000 ELSE evaluated_at END)
      >= (CAST(strftime('%s', 'now', '-30 days') AS INTEGER) * 1000)
GROUP BY plan_alignment_norm
ORDER BY sessions DESC;

-- Skill action hotspots (30d, top 20)
SELECT skill_action,
       COALESCE(NULLIF(target_skill, ''), '(none)') AS target_skill_norm,
       COUNT(*) AS votes
FROM session_ratings
WHERE (CASE WHEN evaluated_at >= 100000000 AND evaluated_at < 100000000000
            THEN evaluated_at * 1000 ELSE evaluated_at END)
      >= (CAST(strftime('%s', 'now', '-30 days') AS INTEGER) * 1000)
GROUP BY skill_action, target_skill_norm
ORDER BY votes DESC
LIMIT 20;
```

### Q4. `judge_verdicts` (Pairing Diversity & Outcomes)

```sql
-- 30-day judge verdicts with worker/judge pairing shape
SELECT COALESCE(NULLIF(row_kind, ''), 'single') AS row_kind_norm,
       verdict,
       model AS judge_model,
       COALESCE(NULLIF(worker_model, ''), '(unknown)') AS worker_model_norm,
       CASE
         WHEN COALESCE(worker_model, '') = '' THEN 'unattributed'
         WHEN model = worker_model THEN 'same_model'
         ELSE 'distinct_model'
       END AS pairing,
       SUM(CASE WHEN COALESCE(fallback_reason, '') != '' THEN 1 ELSE 0 END) AS fallback_rows,
       COUNT(*) AS verdicts
FROM judge_verdicts
WHERE (CASE WHEN ts >= 100000000 AND ts < 100000000000 THEN ts * 1000 ELSE ts END)
      >= (CAST(strftime('%s', 'now', '-30 days') AS INTEGER) * 1000)
GROUP BY row_kind_norm, verdict, judge_model, worker_model_norm, pairing
ORDER BY verdicts DESC;
```

### Q5. Hook Denials, `step_verbs`, and Ambiguous Commit Events (30d)

```sql
-- Hook denials by tool and target_kind (30d; distinct alias avoids SQLite column shadowing)
SELECT tool,
       COALESCE(NULLIF(target_kind, ''), '(none)') AS target_kind_norm,
       COUNT(*) AS denied_calls, COUNT(DISTINCT session_id) AS sessions
FROM steps
WHERE denied = 1
  AND (CASE WHEN ts >= 100000000 AND ts < 100000000000 THEN ts * 1000 ELSE ts END)
      >= (CAST(strftime('%s', 'now', '-30 days') AS INTEGER) * 1000)
GROUP BY tool, target_kind_norm
ORDER BY denied_calls DESC
LIMIT 25;

-- Top bash verbs (30d)
SELECT sv.verb, COUNT(*) AS calls
FROM step_verbs sv
JOIN steps st ON st.session_id = sv.session_id AND st.ext_id = sv.ext_id
WHERE (CASE WHEN st.ts >= 100000000 AND st.ts < 100000000000 THEN st.ts * 1000 ELSE st.ts END)
      >= (CAST(strftime('%s', 'now', '-30 days') AS INTEGER) * 1000)
GROUP BY sv.verb
ORDER BY calls DESC
LIMIT 25;

-- Commit event attribution vs ambiguity (30d; distinct alias avoids SQLite column shadowing)
SELECT kind,
       COALESCE(NULLIF(value, ''), '(empty)') AS value_norm,
       COUNT(*) AS rows
FROM events
WHERE kind IN ('commit', 'handoff', 'review', 'verify')
  AND (CASE WHEN ts >= 100000000 AND ts < 100000000000 THEN ts * 1000 ELSE ts END)
      >= (CAST(strftime('%s', 'now', '-30 days') AS INTEGER) * 1000)
GROUP BY kind, value_norm
ORDER BY kind, rows DESC;
```

### Q6. Projects & Ghost Count (Unified Deterministic Alias Mapping)

Never copy raw `project_root` or `projects.root` values into `$BUNDLE`. Order active repos deterministically by `sessions DESC, project_root ASC` (followed by any 0-session active `search.db` roots ordered by `root ASC`) so `repo-A` is always the primary workload repo across `summary.md` and `report-*.{md,json}`. Write the ephemeral lookup map only to `"$RAW_DIR/repo-map.tsv"` (for scrubbing and Section 5 Check #3) and emit only anonymized aliases and totals to stdout:

```bash
REPO_MAP="$RAW_DIR/repo-map.tsv"
: > "$REPO_MAP"
ALPHABET="ABCDEFGHIJKLMNOPQRSTUVWXYZ"
idx=0; ghosts=0; ghost_sessions=0

# 1. Distinct metrics.db session roots ordered deterministically: sessions DESC, project_root ASC
if METRICS_ROWS="$(ro_sql_tsv "$HOME/.config/fyr/metrics.db" \
  "SELECT COUNT(*) AS sessions, project_root FROM sessions WHERE project_root != '' GROUP BY project_root ORDER BY sessions DESC, project_root ASC;")"; then
  while IFS=$'\t' read -r cnt root; do
    [ -n "$root" ] || continue
    base="$(basename "$root")"
    if [ -d "$root" ]; then
      idx=$((idx + 1))
      if [ "$idx" -le 26 ]; then
        letter="$(printf '%s' "$ALPHABET" | cut -c "$idx")"
        label="repo-${letter}"
      else
        label="repo-${idx}"
      fi
      printf "%s\tactive\t%s\t%s\n" "$label" "$root" "$base" >> "$REPO_MAP"
      printf "%s\tactive\t%s\n" "$label" "$cnt"
    else
      ghosts=$((ghosts + 1))
      ghost_sessions=$((ghost_sessions + cnt))
      printf "<ghost-path>\tghost\t%s\t%s\n" "$root" "$base" >> "$REPO_MAP"
    fi
  done <<EOF
$METRICS_ROWS
EOF
  printf "ghost_roots=%d\tghost_sessions=%d\n" "$ghosts" "$ghost_sessions"
else
  echo "metrics_db_unavailable"
fi

# 2. Registered search.db projects (count active vs ghost; append any 0-session roots to repo-map.tsv)
if SEARCH_ROWS="$(ro_sql_tsv "$HOME/.config/fyr/search.db" "SELECT root FROM projects WHERE root != '' ORDER BY root ASC;")"; then
  s_active=0; s_ghost=0
  while IFS= read -r p; do
    [ -n "$p" ] || continue
    base="$(basename "$p")"
    if [ -d "$p" ]; then
      s_active=$((s_active + 1))
      if ! awk -F'\t' -v r="$p" '$3 == r {found=1} END {exit !found}' "$REPO_MAP"; then
        idx=$((idx + 1))
        if [ "$idx" -le 26 ]; then
          letter="$(printf '%s' "$ALPHABET" | cut -c "$idx")"
          label="repo-${letter}"
        else
          label="repo-${idx}"
        fi
        printf "%s\tactive\t%s\t%s\n" "$label" "$p" "$base" >> "$REPO_MAP"
      fi
    else
      s_ghost=$((s_ghost + 1))
      if ! awk -F'\t' -v r="$p" '$3 == r {found=1} END {exit !found}' "$REPO_MAP"; then
        printf "<ghost-path>\tghost\t%s\t%s\n" "$p" "$base" >> "$REPO_MAP"
      fi
    fi
  done <<EOF
$SEARCH_ROWS
EOF
  printf "search_db_active=%d\tsearch_db_ghost=%d\n" "$s_active" "$s_ghost"
else
  echo "search_db_unavailable"
fi
```

## 3. `~/.config/fyr/` Disk Breakdown & Leak Counts

Run read-only filesystem checks (never delete or modify anything under `~/.config/fyr/`). Use `find` with temp prefixes excluded rather than `"$FYR_DIR"/*` to avoid `ARG_MAX` glob blowup when hundreds of leaked temp directories exist:

```bash
FYR_DIR="$HOME/.config/fyr"
du -sh "$FYR_DIR" 2>/dev/null | sed "s|$HOME|<HOME>|g"

# Non-temp top-level entries (safe even with thousands of ret-rows-* directories)
find "$FYR_DIR" -mindepth 1 -maxdepth 1 \
  ! -name 'ret-rows-*' ! -name 'ret-wsmap-*' ! -name 'ret-orphans-*' \
  ! -name 'metrics-agy-*' ! -name 'metrics-ret-*' ! -name 'dream-agy-*' \
  -exec du -sh {} + 2>/dev/null | sed "s|$HOME|<HOME>|g" | sort -hr

# Grouped temp SQLite copy directory counts + combined KiB (leaked or in-flight)
for pfx in ret-rows- ret-wsmap- ret-orphans- metrics-agy- metrics-ret- dream-agy- dream-agy-ws-; do
  cnt="$(find "$FYR_DIR" -maxdepth 1 -type d -name "${pfx}*" 2>/dev/null | wc -l | tr -d ' ')"
  kb="$(find "$FYR_DIR" -maxdepth 1 -type d -name "${pfx}*" -exec du -sk {} + 2>/dev/null | awk '{s+=$1} END {printf "%d", s+0}')"
  printf "%-16s count=%-6s size_kb=%s\n" "${pfx}*" "$cnt" "$kb"
done

# Sandbox and dev/fyr-eval inventory (counts + sizes only, never project subdir names)
if [ -d "$FYR_DIR/sandbox" ]; then
  echo "sandbox_dirs=$(find "$FYR_DIR/sandbox" -mindepth 1 -maxdepth 2 -type d 2>/dev/null | wc -l | tr -d ' ')"
  du -sh "$FYR_DIR/sandbox" 2>/dev/null | sed "s|$HOME|<HOME>|g"
fi
if [ -d "$FYR_DIR/dev" ]; then
  du -sh "$FYR_DIR/dev" 2>/dev/null | sed "s|$HOME|<HOME>|g"
fi
```

## 4. Scrubbed `auto.log` & `dream.log` Tails

Read bounded tails only; scrub `$HOME`, `$USER`, local hostnames, and repo names before quoting lines in `summary.md`:

```bash
# Auto daemon log (read-only CLI subverb)
fyr auto log --lines 50 2>&1 || true

# Dream log (bounded tail when regular file exists)
if [ -f "$HOME/.config/fyr/dream.log" ] && [ ! -L "$HOME/.config/fyr/dream.log" ]; then
  tail -n 50 "$HOME/.config/fyr/dream.log"
fi
```

Summarize repeated failure/halt signatures as counts (for example `G9_USAGE_UNREADABLE: 466`) and keep any quoted log excerpts to `<= 10` redacted lines.

## 5. Post-Scrub Verification Gate (Fail-Closed)

After scrubbing from `$RAW_DIR` into `$BUNDLE/summary.md`, `$BUNDLE/report-30d.md`, `$BUNDLE/report-30d.json`, and `$BUNDLE/report-alltime.md`, run this fail-closed gate. It exits `1` on **any** leak hit, missing repo map, missing bundle file, or invalid JSON:

```bash
FAIL=0
REPO_MAP="${REPO_MAP:-$RAW_DIR/repo-map.tsv}"

# 1. Confirm zero home path, username, or local hostname literals remain (case-insensitive for macOS variants)
CUR_USER="${USER:-$(whoami 2>/dev/null || true)}"
HOST_SHORT="$(hostname -s 2>/dev/null || true)"
HOST_FQDN="$(hostname -f 2>/dev/null || hostname 2>/dev/null || true)"
MAC_LOCAL_HOST=""
if command -v scutil >/dev/null 2>&1; then
  MAC_LOCAL_HOST="$(scutil --get LocalHostName 2>/dev/null || true)"
fi
for needle in "$HOME" "/home/$CUR_USER" "/Users/$CUR_USER" "$CUR_USER" "$HOST_SHORT" "$HOST_FQDN" "$MAC_LOCAL_HOST"; do
  [ -n "$needle" ] || continue
  if grep -rniF -- "$needle" "$BUNDLE"; then
    echo "FAIL: literal identity/host leak found ($needle)" >&2
    FAIL=1
  fi
done

# 2. Confirm zero generic home paths, email addresses, or remote git/HTTP URLs remain
if grep -rnE -- '(/home/|/Users/)[A-Za-z0-9._-]+' "$BUNDLE"; then
  echo "FAIL: generic home-path leak found" >&2; FAIL=1
fi
if grep -rnE -- '[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}' "$BUNDLE"; then
  echo "FAIL: email-like leak found" >&2; FAIL=1
fi
if grep -rnE -- '(https?://|ssh://|git@)[^[:space:]")]+' "$BUNDLE"; then
  echo "FAIL: remote URL leak found" >&2; FAIL=1
fi

# 3. Confirm none of the mapped local repo roots or basenames (active or ghost) appear
if [ ! -f "$REPO_MAP" ]; then
  echo "FAIL: missing repo map ($REPO_MAP) — cannot verify repo-name scrubbing" >&2
  FAIL=1
else
  while IFS=$'\t' read -r _alias _status root base; do
    for needle in "$root" "$base"; do
      [ -n "$needle" ] && [ "${#needle}" -ge 2 ] || continue
      if grep -rniF -- "$needle" "$BUNDLE"; then
        echo "FAIL: local repo leak found ($needle)" >&2
        FAIL=1
      fi
    done
  done < "$REPO_MAP"
fi

# 4. Confirm zero secrets, credentials, private IPs, or .local/.internal hostnames remain
if grep -rnE -- '-{5}B[E]GIN[[:space:]]([A-Z0-9 ]+[[:space:]])?PRIV[A]TE[[:space:]]KEY-{5}' "$BUNDLE"; then
  echo "FAIL: private-key header leak found" >&2; FAIL=1
fi
if grep -rniE -- '(^|[^A-Za-z0-9_])(Bearer[[:space:]]+[A-Za-z0-9._~+/=-]{8,}|Authorization["'\'']?[[:space:]]*:[[:space:]]*[^[:space:]]+)' "$BUNDLE"; then
  echo "FAIL: Bearer/Authorization header leak found" >&2; FAIL=1
fi
if grep -rnE -- '([A]KIA|[A]SIA)[0-9A-Z]{16}|[A]Iza[0-9A-Za-z_-]{20,}|[y]a29\.[0-9A-Za-z._-]{20,}|[G]OCSPX-[0-9A-Za-z_-]{12,}|[g]h[pousr]_[A-Za-z0-9]{20,}|[g]ithub_pat_[A-Za-z0-9_]{20,}|[g]l(pat|dt|rt|ptt)-[A-Za-z0-9_-]{16,}|[s]k-(ant|proj|svcacct|admin|None)-[A-Za-z0-9_-]{16,}|[s]k-[A-Za-z0-9]{32,}|[e]yJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.|[w]hsec_[A-Za-z0-9]{16,}|[d]o[por]_v1_[A-Za-z0-9]{16,}|[n]pm_[A-Za-z0-9]{30,}|[h]f_[A-Za-z0-9]{24,}|[A]GE-SECRET-KEY-[0-9A-Z]{20,}' "$BUNDLE"; then
  echo "FAIL: SCM/cloud/model token leak found" >&2; FAIL=1
fi
if grep -rniE -- '(^|[^A-Za-z0-9_])[A-Z0-9_]*(TOKEN|SECRET|PASS(WORD|WD|PHRASE)|API[_-]?KEY|ACCESS[_-]?KEY|PRIVATE[_-]?KEY|AUTH[_-]?KEY)["'\'']?[[:space:]]*[=:][[:space:]]*["'\'']?[^[:space:]"'\''<,{}]{6,}' "$BUNDLE"; then
  echo "FAIL: secret env/config assignment leak found" >&2; FAIL=1
fi
if grep -rnE -- '(^|[^0-9.])(10\.[0-9]{1,3}\.[0-9]{1,3}\.[0-9]{1,3}|172\.(1[6-9]|2[0-9]|3[01])\.[0-9]{1,3}\.[0-9]{1,3}|192\.168\.[0-9]{1,3}\.[0-9]{1,3}|169\.254\.[0-9]{1,3}\.[0-9]{1,3})([^0-9.]|$)' "$BUNDLE"; then
  echo "FAIL: private IPv4 leak found" >&2; FAIL=1
fi
if grep -rniE -- '(^|[^A-Za-z0-9._-])[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)*\.(local|internal|lan)([^A-Za-z0-9._-]|$)' "$BUNDLE"; then
  echo "FAIL: local/internal hostname leak found" >&2; FAIL=1
fi

# 5. Confirm all 4 bundle files exist and report-30d.json parses cleanly as valid JSON
for f in summary.md report-30d.md report-30d.json report-alltime.md; do
  if [ ! -s "$BUNDLE/$f" ]; then
    echo "FAIL: missing or empty bundle file ($BUNDLE/$f)" >&2; FAIL=1
  fi
done
if command -v python3 >/dev/null 2>&1; then
  python3 -m json.tool "$BUNDLE/report-30d.json" >/dev/null || { echo "FAIL: invalid JSON" >&2; FAIL=1; }
elif command -v jq >/dev/null 2>&1; then
  jq empty "$BUNDLE/report-30d.json" >/dev/null || { echo "FAIL: invalid JSON" >&2; FAIL=1; }
fi

# 6. Fail closed on any violation
if [ "$FAIL" -ne 0 ]; then
  echo "GATE FAILED: scrub violations remain in $BUNDLE — do not share" >&2
  exit 1
fi
echo "GATE PASSED: 0 leak hits and valid JSON in $BUNDLE"
```

After the gate exits `0`, remove the temporary staging directory and confirm zero tracked git mutations:

```bash
rm -rf "$RAW_DIR"
git status --short
```

If the gate exits `1`, fix every reported hit across all 4 files in `$BUNDLE` and re-run Section 5 until it exits `0`.
