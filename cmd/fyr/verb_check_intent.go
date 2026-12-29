package main

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/kesokaj/fyr/internal/brain"
	"github.com/kesokaj/fyr/internal/gate"
	"github.com/kesokaj/fyr/internal/search"
	"github.com/kesokaj/fyr/internal/trail"
	"github.com/kesokaj/fyr/internal/vet"
)

type checkIntentOpts struct {
	intent, intentFile, plan, conv       string
	base, target, leaseFile, model, tier string
	workerModel, workerSession           string
	lease                                stringSliceFlag
	force, jsonOut                       bool
}

func checkIntentOptsOf(c *runtimeCtx) *checkIntentOpts {
	if o, ok := c.opts.(*checkIntentOpts); ok {
		return o
	}
	o := &checkIntentOpts{}
	if c.opts == nil {
		c.opts = o
	}
	return o
}

func checkIntentVerb() verb {
	return verb{flags: registerCheckIntentFlags, run: runCheckIntent}
}

func registerCheckIntentFlags(c *runtimeCtx) {
	o := &checkIntentOpts{}
	c.opts = o
	c.fs.StringVar(&o.base, "base", "", "base commit or branch `REF` (with --target, default HEAD)")
	c.fs.StringVar(&o.conv, "conv", "", "conversation `ID` for Turn-0 vet_history lookup")
	c.fs.BoolVar(&o.force, "force", false, "ignore cached intent-check.stamp and re-run judge")
	c.fs.StringVar(&o.intent, "intent", "", "explicit intent anchor `TEXT`")
	c.fs.StringVar(&o.intentFile, "intent-file", "", "read explicit intent anchor from `FILE`")
	c.fs.BoolVar(&o.jsonOut, "json", false, "print report as JSON")
	c.fs.Var(&o.lease, "lease", "allowed path pattern `GLOB` (repeatable)")
	c.fs.StringVar(&o.leaseFile, "lease-file", "", "read lease patterns from `FILE`")
	c.fs.StringVar(&o.model, "model", "", "explicit judge model `ID`")
	c.fs.StringVar(&o.plan, "plan", "", "plan record `ID` in brain.db for intent anchor lookup")
	c.fs.StringVar(&o.target, "target", "", "branch or worktree `REF` to compare against --base")
	c.fs.StringVar(&o.tier, "tier", "", "deprecated no-op `TIER` (routing is role-only; warns on stderr)")
	c.fs.StringVar(&o.workerModel, "worker-model", "", "worker model `ID` attributed on judge verdict")
	c.fs.StringVar(&o.workerSession, "worker-session", "", "worker session `ID` attributed on judge verdict")
}

func runCheckIntent(c *runtimeCtx) error {
	o := checkIntentOptsOf(c)
	if err := validateCheckIntentFlags(c, o); err != nil {
		return err
	}
	if strings.TrimSpace(o.tier) != "" {
		fmt.Fprintf(cliStderr(c.home), "fyr check-intent: warning: --tier %q is deprecated and ignored (routing is role-only)\n", o.tier)
	}
	wd, err := c.projectDir()
	if err != nil {
		return err
	}
	rep, err := gate.CheckIntent(context.Background(), gate.CheckIntentOptions{
		Dir:             wd,
		Home:            c.home,
		RealHome:        realUserHomeFor(c.home),
		AgyPath:         cliAgyPath(c.home),
		Env:             cliEnvFunc(c.home),
		Intent:          o.intent,
		IntentFile:      o.intentFile,
		PlanID:          o.plan,
		ConvID:          o.conv,
		Base:            o.base,
		Target:          o.target,
		Lease:           o.lease,
		LeaseFile:       o.leaseFile,
		Model:           o.model,
		Tier:            o.tier,
		WorkerModel:     strings.TrimSpace(o.workerModel),
		WorkerSessionID: strings.TrimSpace(o.workerSession),
		Force:           o.force,
		ReadTurnIntent:  readTurnIntentForCLI(c.home),
		RecordVerdict:   recordGateJudgeVerdict(c.home),
	})
	return emitCheckIntentOutcome(c, rep, err)
}

func validateCheckIntentFlags(c *runtimeCtx, o *checkIntentOpts) error {
	set := map[string]bool{}
	c.fs.Visit(func(f *flag.Flag) { set[f.Name] = true })
	if strings.TrimSpace(o.intent) != "" && strings.TrimSpace(o.intentFile) != "" {
		return usageErr(c.out, "check-intent", "fyr check-intent: pass either --intent or --intent-file, not both")
	}
	for _, chk := range []struct {
		flag, val, msg string
	}{
		{"intent", o.intent, "fyr check-intent: --intent requires non-empty text"},
		{"intent-file", o.intentFile, "fyr check-intent: --intent-file requires a file path"},
		{"plan", o.plan, "fyr check-intent: --plan requires a record ID"},
	} {
		if set[chk.flag] && strings.TrimSpace(chk.val) == "" {
			return usageErr(c.out, "check-intent", chk.msg)
		}
	}
	if set["tier"] || strings.TrimSpace(o.tier) != "" {
		t := strings.ToLower(strings.TrimSpace(o.tier))
		if t != "pro" && t != "flash" {
			return usageErr(c.out, "check-intent", fmt.Sprintf("fyr check-intent: invalid --tier %q (want pro or flash)", o.tier))
		}
	}
	return nil
}

func readTurnIntentForCLI(home string) func(root, convID, planID string) (gate.TurnIntentLookup, error) {
	return func(root, convID, planID string) (gate.TurnIntentLookup, error) {
		if pid := strings.TrimSpace(planID); pid != "" {
			res, err := readPlanIntentFromBrain(home, root, pid)
			if err != nil {
				return gate.TurnIntentLookup{}, err
			}
			if cid := strings.TrimSpace(convID); cid != "" {
				if v, vErr := readVetIntentFromSearch(home, root, cid); vErr == nil {
					res.ConversationID, res.TurnNum, res.PivotFiles = v.ConversationID, v.TurnNum, v.PivotFiles
				}
			}
			return res, nil
		}
		return readVetIntentFromSearch(home, root, convID)
	}
}

func readPlanIntentFromBrain(home, root, planID string) (gate.TurnIntentLookup, error) {
	if res, ok, err := readPlanFromBrainDB(home, root, planID); err != nil || ok {
		return res, err
	}
	if res, ok, err := readPlanFromTrailFile(root, planID); err != nil || ok {
		return res, err
	}
	return gate.TurnIntentLookup{}, fmt.Errorf("%w: no record %s in this scope", gate.ErrRefused, planID)
}

func readPlanFromBrainDB(home, root, planID string) (gate.TurnIntentLookup, bool, error) {
	if _, err := os.Lstat(brain.Path(home)); errors.Is(err, os.ErrNotExist) {
		return gate.TurnIntentLookup{}, false, nil
	}
	recs, _, err := brain.Get(brain.Options{Home: home, Dir: root}, []string{planID})
	if err != nil {
		if brain.IsRefusal(err) {
			return gate.TurnIntentLookup{}, false, fmt.Errorf("%w: %v", gate.ErrRefused, err)
		}
		return gate.TurnIntentLookup{}, false, err
	}
	if len(recs) == 0 {
		return gate.TurnIntentLookup{}, false, nil
	}
	return turnIntentFromRecord(recs[0]), true, nil
}

func readPlanFromTrailFile(root, planID string) (gate.TurnIntentLookup, bool, error) {
	trailRecs, ok, err := brain.ReadTrail(root)
	if err != nil {
		if brain.IsRefusal(err) {
			return gate.TurnIntentLookup{}, false, fmt.Errorf("%w: %v", gate.ErrRefused, err)
		}
		return gate.TurnIntentLookup{}, false, nil
	}
	if !ok {
		return gate.TurnIntentLookup{}, false, nil
	}
	for _, r := range trailRecs {
		if r.ID == planID {
			return turnIntentFromRecord(r), true, nil
		}
	}
	return gate.TurnIntentLookup{}, false, nil
}

func turnIntentFromRecord(r brain.Record) gate.TurnIntentLookup {
	title, body := strings.TrimSpace(r.Title), strings.TrimSpace(r.Body)
	if title != "" && body != "" {
		return gate.TurnIntentLookup{RawPrompt: title + "\n\n" + body}
	}
	if body != "" {
		return gate.TurnIntentLookup{RawPrompt: body}
	}
	return gate.TurnIntentLookup{RawPrompt: title}
}

func readVetIntentFromSearch(home, root, convID string) (gate.TurnIntentLookup, error) {
	if err := trail.CheckScratchNoSymlinks(root); err != nil {
		return gate.TurnIntentLookup{}, fmt.Errorf("%w: %v", gate.ErrRefused, err)
	}
	scratchDir := filepath.Join(root, ".agents", "scratch")
	dbPath := filepath.Join(scratchDir, "search.db")
	fi, err := os.Lstat(dbPath)
	if errors.Is(err, os.ErrNotExist) {
		return gate.TurnIntentLookup{}, nil
	}
	if err != nil {
		return gate.TurnIntentLookup{}, fmt.Errorf("%w: %v", gate.ErrRefused, err)
	}
	if !fi.Mode().IsRegular() {
		return gate.TurnIntentLookup{}, fmt.Errorf("%w: %s is not a regular file", gate.ErrRefused, dbPath)
	}
	tmp, err := os.MkdirTemp(scratchDir, "fyr-intent-search-*")
	if err != nil {
		return gate.TurnIntentLookup{}, err
	}
	defer os.RemoveAll(tmp)
	db, err := search.OpenCopy(scratchDir, "search.db", tmp)
	if err != nil {
		if errors.Is(err, search.ErrNotRegular) {
			return gate.TurnIntentLookup{}, fmt.Errorf("%w: %v", gate.ErrRefused, err)
		}
		return gate.TurnIntentLookup{}, err
	}
	defer db.Close()
	row, err := selectActionableVetRow(db, home, convID)
	if err != nil || row == nil {
		return gate.TurnIntentLookup{}, err
	}
	return gate.TurnIntentLookup{
		RawPrompt: row.RawPrompt, ImprovedPrompt: row.ImprovedPrompt,
		PivotFiles: row.PivotFiles, ConversationID: row.ConversationID, TurnNum: row.TurnNum,
	}, nil
}

func selectActionableVetRow(db *sql.DB, home, convID string) (*vet.HistoryRow, error) {
	targetConv := resolveCheckIntentConvID(db, home, convID)
	if targetConv == "" {
		return nil, nil
	}
	rows, err := vet.ListConversationHistory(db, targetConv, 500)
	if err != nil {
		if strings.Contains(err.Error(), "no such table") {
			return nil, nil
		}
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}
	for i := len(rows) - 1; i >= 0; i-- {
		r := rows[i]
		if !isSkipIntentForAnchor(r.Intent) && (strings.TrimSpace(r.RawPrompt) != "" || strings.TrimSpace(r.ImprovedPrompt) != "") {
			return &r, nil
		}
	}
	last := rows[len(rows)-1]
	return &last, nil
}

func resolveCheckIntentConvID(db *sql.DB, home, explicit string) string {
	if id := strings.TrimSpace(explicit); id != "" {
		return id
	}
	for _, env := range []string{"CONVERSATION_ID", "ANTIGRAVITY_CONVERSATION_ID"} {
		if id := strings.TrimSpace(cliEnv(home, env)); id != "" {
			if row, err := vet.LastHistoryCtx(context.Background(), db, id, 0); err == nil && row != nil {
				return id
			}
		}
	}
	var picked string
	for _, q := range []string{
		`SELECT conversation_id FROM vet_history WHERE TRIM(COALESCE(raw_prompt, '') || COALESCE(improved_prompt, '')) != '' AND intent NOT IN ('APPROVAL', 'QUESTION', 'TRIVIAL', 'RELEASE') ORDER BY created_at DESC, turn_num DESC, rowid DESC LIMIT 1`,
		`SELECT conversation_id FROM vet_history WHERE TRIM(COALESCE(raw_prompt, '') || COALESCE(improved_prompt, '')) != '' ORDER BY created_at DESC, turn_num DESC, rowid DESC LIMIT 1`,
	} {
		if err := db.QueryRow(q).Scan(&picked); err == nil && strings.TrimSpace(picked) != "" {
			return picked
		}
	}
	return ""
}

func isSkipIntentForAnchor(intent vet.IntentMode) bool {
	switch intent {
	case vet.IntentApproval, vet.IntentQuestion, vet.IntentTrivial, vet.IntentRelease:
		return true
	default:
		return false
	}
}

func emitCheckIntentOutcome(c *runtimeCtx, rep gate.CheckIntentReport, err error) error {
	if err != nil {
		return gateErrCode(c, err)
	}
	if checkIntentOptsOf(c).jsonOut {
		if jerr := writeVerbJSON(c.out, rep); jerr != nil {
			return jerr
		}
	} else {
		printCheckIntentText(c.out, rep)
	}
	if !rep.OK {
		return exitCode(1)
	}
	return nil
}

func printCheckIntentText(w io.Writer, rep gate.CheckIntentReport) {
	var meta []string
	if rep.Confidence != "" {
		meta = append(meta, search.Printable(rep.Confidence))
	}
	if rep.Cached {
		meta = append(meta, "cached")
	}
	if rep.TreeSHA256 != "" {
		meta = append(meta, "tree "+shortHash(rep.TreeSHA256, 12))
	}
	if rep.Model != "" {
		meta = append(meta, "model "+search.Printable(rep.Model))
	}
	if rep.DiffTruncated {
		meta = append(meta, "diff-truncated")
	}
	fmt.Fprintf(w, "check-intent: %s (%s)\n", search.Printable(rep.Verdict), strings.Join(meta, ", "))
	if rep.Summary != "" {
		fmt.Fprintf(w, "summary: %s\n", search.Printable(rep.Summary))
	}
	for _, d := range rep.Drifts {
		fmt.Fprintf(w, "drift: %s\n", search.Printable(d))
	}
	if rep.CourseCorrection != "" {
		fmt.Fprintf(w, "course-correction: %s\n", search.Printable(rep.CourseCorrection))
	}
	if rep.StampPath != "" {
		fmt.Fprintf(w, "stamp: %s\n", search.Printable(rep.StampPath))
	}
}

func realUserHome() string {
	h, _ := os.UserHomeDir()
	return strings.TrimSpace(h)
}

func cliEnvFunc(home string) func(string) string {
	return func(key string) string { return cliEnv(home, key) }
}

func realUserHomeFor(home string) string {
	if ov, ok := cliTestOverrideFor(home); ok && ov.env != nil {
		if h, exists := ov.env["HOME"]; exists {
			return strings.TrimSpace(h)
		}
	}
	return realUserHome()
}

func cliAgyPath(home string) string {
	ov, ok := cliTestOverrideFor(home)
	if !ok || ov.env == nil {
		return ""
	}
	pathEnv, exists := ov.env["PATH"]
	if !exists {
		return ""
	}
	for _, dir := range filepath.SplitList(pathEnv) {
		if dir == "" {
			continue
		}
		cand := filepath.Join(dir, "agy")
		if fi, err := os.Stat(cand); err == nil && !fi.IsDir() && fi.Mode()&0o111 != 0 {
			return cand
		}
	}
	return ""
}

func gateErrCode(c *runtimeCtx, err error) error {
	fmt.Fprintln(cliStderr(c.home), search.Printable("fyr "+c.cmd+": "+err.Error()))
	if errors.Is(err, gate.ErrRefused) {
		return exitCode(2)
	}
	return exitCode(1)
}

func shortHash(s string, n int) string {
	if n <= 0 {
		return ""
	}
	return s[:min(len(s), n)]
}

var (
	gcNow           = func() time.Time { return time.Now().UTC() }
	gcEnv           = os.Getenv
	gcSpawnDetached = cliGCDefaultSpawnDetached
)

// gcTestHomes holds per-home test overrides keyed by cliHomeKey(home) so
// parallel GC CLI tests stay isolated without mutating package globals.
var gcTestHomes sync.Map // cliHomeKey(home) -> gcTestOverride

type gcTestOverride struct {
	now           func() time.Time
	env           func(string) string
	spawnDetached func(home, root string) error
}

func gcTestOverrideFor(home string) (gcTestOverride, bool) {
	key := cliHomeKey(home)
	if key == "" {
		return gcTestOverride{}, false
	}
	if v, ok := gcTestHomes.Load(key); ok {
		return v.(gcTestOverride), true
	}
	return gcTestOverride{}, false
}

func gcNowFor(home string) func() time.Time {
	if ov, ok := gcTestOverrideFor(home); ok && ov.now != nil {
		return ov.now
	}
	return gcNow
}

func gcEnvFor(home, key string) string {
	if ov, ok := gcTestOverrideFor(home); ok && ov.env != nil {
		return ov.env(key)
	}
	if ov, ok := cliTestOverrideFor(home); ok && ov.env != nil {
		if val, exists := ov.env[key]; exists {
			return val
		}
	}
	return gcEnv(key)
}

func gcSpawnDetachedFor(home, root string) error {
	if ov, ok := gcTestOverrideFor(home); ok && ov.spawnDetached != nil {
		return ov.spawnDetached(home, root)
	}
	return gcSpawnDetached(home, root)
}
