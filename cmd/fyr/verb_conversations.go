package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"github.com/kesokaj/fyr/internal/auto"
	"github.com/kesokaj/fyr/internal/conversations"
	"github.com/kesokaj/fyr/internal/dream"
	"github.com/kesokaj/fyr/internal/harness"
	"github.com/kesokaj/fyr/internal/metrics"
	"github.com/kesokaj/fyr/internal/search"
)

const (
	convEnvLSAddr = "ANTIGRAVITY_LS_ADDRESS"
	convEnvLSCSRF = "ANTIGRAVITY_CSRF_TOKEN"
	convEnvConvID = "ANTIGRAVITY_CONVERSATION_ID"
)

var (
	convEnv                = os.Getenv
	convSpawnDetachedPrune = convDefaultSpawnDetachedPrune
)

type convOpts struct {
	archiveAfter, deleteAfter, hookInterval string
	maxArchive, maxDelete, limit, lines     int
	dryRun, force, fromHook, all, jsonOut   bool
}

func convOptsOf(c *runtimeCtx) *convOpts {
	if o, ok := c.opts.(*convOpts); ok {
		return o
	}
	o := &convOpts{}
	c.opts = o
	return o
}

func conversationsVerb() verb {
	return verb{flags: registerConversationsFlags, writesState: conversationsWritesState, positional: true, run: runConversations}
}

func conversationsWritesState(c *runtimeCtx) bool {
	sub := c.fs.Arg(0)
	return !convOptsOf(c).dryRun && (sub == "on" || sub == "off" || sub == "prune")
}

func registerConversationsFlags(c *runtimeCtx) {
	o := &convOpts{}
	c.opts = o
	c.fs.StringVar(&o.archiveAfter, "archive-after", "", "on: archive idle conversations after `D`, 1h to 365d (default 2d)")
	c.fs.StringVar(&o.deleteAfter, "delete-after", "", "on: delete archived conversations after `D`, 0 or archive-after to 3650d (default 14d)")
	c.fs.StringVar(&o.hookInterval, "hook-interval", "", "on: minimum interval between hook prunes, `D`, 15m to 7d (default 1h)")
	c.fs.IntVar(&o.maxArchive, "max-archive", 0, "on: max conversations archived per hook run, `N`, 1 to 500 (default 25)")
	c.fs.IntVar(&o.maxDelete, "max-delete", 0, "on: max conversations deleted per hook run, `N`, 1 to 500 (default 25)")
	c.fs.BoolVar(&o.dryRun, "dry-run", false, "print what would change, change nothing")
	c.fs.BoolVar(&o.force, "force", false, "prune: skip readiness gates (cannot combine with --from-hook)")
	c.fs.BoolVar(&o.fromHook, "from-hook", false, "prune: enforce hook_interval throttle and automatic per-run caps")
	c.fs.BoolVar(&o.all, "all", false, "log: print every line of retention.log")
	c.fs.BoolVar(&o.jsonOut, "json", false, "print the result as JSON")
	c.fs.IntVar(&o.limit, "limit", 0, "prune: cap mutations at `N`; log: alias for --lines")
	c.fs.IntVar(&o.lines, "lines", 0, "log: print the last `N` lines of retention.log (default 50)")
}

var conversationsFlags = map[string]map[string]bool{
	"on":     {"archive-after": true, "delete-after": true, "hook-interval": true, "max-archive": true, "max-delete": true, "dry-run": true, "json": true},
	"off":    {"dry-run": true, "json": true},
	"status": {"json": true},
	"prune":  {"dry-run": true, "force": true, "limit": true, "from-hook": true, "json": true},
	"log":    {"lines": true, "limit": true, "all": true, "json": true},
}

func runConversations(c *runtimeCtx) error {
	co := convOptsOf(c)
	sub, given, err := convParseSub(c, co)
	if err != nil {
		return err
	}
	switch sub {
	case "on":
		return convRunOn(c, co, given)
	case "off":
		cfg, msg, err := conversations.Off(c.home, co.dryRun)
		return convWriteAction(c, "off", co, cfg, msg, err)
	case "status":
		return convRunStatus(c, co)
	case "prune":
		return convRunPrune(c, co)
	case "log":
		return convRunLog(c, co, given)
	}
	return nil
}

func convParseSub(c *runtimeCtx, co *convOpts) (string, map[string]bool, error) {
	args := c.fs.Args()
	if len(args) != 1 {
		return "", nil, usageErr(c.out, "conversations", "")
	}
	sub := args[0]
	own, ok := conversationsFlags[sub]
	if !ok {
		return "", nil, usageErr(c.out, "conversations", fmt.Sprintf("fyr conversations: unknown subcommand %q", sub))
	}
	given, stray := map[string]bool{}, ""
	c.fs.Visit(func(f *flag.Flag) {
		given[f.Name] = true
		if !isGlobalFlag(f.Name) && !own[f.Name] && stray == "" {
			stray = f.Name
		}
	})
	if stray != "" {
		return "", nil, usageErr(c.out, "conversations", fmt.Sprintf("fyr conversations %s takes no --%s", sub, stray))
	}
	if co.fromHook && co.force {
		return "", nil, usageErr(c.out, "conversations", "fyr conversations prune: --force cannot be combined with --from-hook")
	}
	if co.limit < 0 || co.lines < 0 {
		return "", nil, usageErr(c.out, "conversations", "fyr conversations: --limit and --lines must be >= 0")
	}
	return sub, given, nil
}

func convRunOn(c *runtimeCtx, co *convOpts, given map[string]bool) error {
	if (given["max-archive"] && co.maxArchive <= 0) || (given["max-delete"] && co.maxDelete <= 0) {
		return usageErr(c.out, "conversations", "fyr conversations on: --max-archive and --max-delete must be 1 to 500")
	}
	opts := conversations.OnOptions{
		ArchiveAfter: co.archiveAfter, DeleteAfter: co.deleteAfter,
		HookInterval: co.hookInterval, MaxArchive: co.maxArchive, MaxDelete: co.maxDelete, DryRun: true,
	}
	cfg, msg, err := conversations.On(c.home, opts)
	if err != nil {
		return usageErr(c.out, "conversations", "fyr conversations on: "+err.Error())
	}
	if !co.dryRun {
		opts.DryRun = false
		cfg, msg, err = conversations.On(c.home, opts)
	}
	return convWriteAction(c, "on", co, cfg, msg, err)
}

func convWriteAction(c *runtimeCtx, sub string, co *convOpts, cfg conversations.Config, msg string, err error) error {
	if err != nil {
		return err
	}
	if !co.jsonOut {
		fmt.Fprintln(c.out, msg)
		return nil
	}
	return writeVerbJSON(c.out, map[string]any{"ok": true, "subcommand": sub, "dry_run": co.dryRun, "config": cfg, "output": msg})
}

func convRunStatus(c *runtimeCtx, co *convOpts) error {
	rep, msg, err := conversations.Status(c.home)
	if !co.jsonOut {
		fmt.Fprintln(c.out, msg)
	} else if jerr := writeVerbJSON(c.out, rep); jerr != nil {
		return jerr
	}
	if err != nil {
		return exitCode(1)
	}
	return nil
}

func convRunLog(c *runtimeCtx, co *convOpts, given map[string]bool) error {
	if (given["lines"] && given["limit"]) || ((given["lines"] || given["limit"]) && co.all) {
		return usageErr(c.out, "conversations", "fyr conversations log: --lines, --limit and --all exclude each other")
	}
	n := max(co.lines, co.limit)
	if n == 0 && !co.all {
		n = 50
	}
	lines, found, err := conversations.ReadLogLines(c.home, n, co.all)
	if err != nil {
		return err
	}
	if co.jsonOut {
		if lines == nil {
			lines = []string{}
		}
		return writeVerbJSON(c.out, map[string]any{"ok": true, "path": conversations.LogPath(c.home), "found": found, "lines": lines})
	}
	out := "retention: no log entries yet"
	if found && len(lines) > 0 {
		out = strings.Join(lines, "\n")
	}
	fmt.Fprintln(c.out, out)
	return nil
}

func convRunPrune(c *runtimeCtx, co *convOpts) error {
	addr, csrf := strings.TrimSpace(convEnv(convEnvLSAddr)), strings.TrimSpace(convEnv(convEnvLSCSRF))
	if addr == "" || csrf == "" {
		return convFailMsg(c, co.jsonOut, "conversations prune: "+convEnvLSAddr+" and "+convEnvLSCSRF+" are required (run inside an Antigravity session)", 1)
	}
	client, err := conversations.NewHTTPClient(addr, csrf, nil)
	if errors.Is(err, conversations.ErrNonLoopback) {
		return convFailMsg(c, co.jsonOut, "conversations prune: "+err.Error(), 2)
	}
	if err != nil {
		return err
	}
	ctx := context.Background()
	if co.fromHook {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
	}
	sum, err := conversations.Prune(ctx, conversations.PruneOptions{
		Home: c.home, Out: c.out, Client: client, Store: convReadinessAdapter{},
		CurrentConvID: strings.TrimSpace(convEnv(convEnvConvID)),
		DryRun:        co.dryRun, Force: co.force, FromHook: co.fromHook, Limit: co.limit, JSON: co.jsonOut,
	})
	return convFinishPrune(c, co, sum, err)
}

func convFailMsg(c *runtimeCtx, jsonOut bool, msg string, code int) error {
	if !jsonOut {
		fmt.Fprintln(c.out, msg)
		return exitCode(code)
	}
	if err := writeVerbExitErrorJSON(c.out, "conversations", msg, msg); err != nil {
		return err
	}
	return exitCode(code)
}

func convFinishPrune(c *runtimeCtx, co *convOpts, sum conversations.PruneSummary, err error) error {
	if errors.Is(err, conversations.ErrLockHeld) {
		msg := "retention: lock held by another run"
		if co.jsonOut {
			return writeVerbJSON(c.out, map[string]any{"ok": true, "dry_run": co.dryRun, "lock_held": true, "output": msg})
		}
		fmt.Fprintln(c.out, msg)
		return nil
	}
	if errors.Is(err, conversations.ErrUsage) {
		return usageErr(c.out, "conversations", err.Error())
	}
	line := convFormatPruneLine(sum, co.dryRun)
	if !co.jsonOut {
		fmt.Fprintln(c.out, line)
		if err != nil {
			fmt.Fprintln(c.out, "conversations prune:", err)
			return exitCode(1)
		}
		return nil
	}
	payload := map[string]any{"ok": err == nil, "dry_run": co.dryRun, "summary": sum, "output": line}
	if err != nil {
		payload["error"] = err.Error()
	}
	if jerr := writeVerbJSON(c.out, payload); jerr != nil {
		return jerr
	}
	if err != nil {
		return exitCode(1)
	}
	return nil
}

func convFormatPruneLine(s conversations.PruneSummary, dryRun bool) string {
	line := fmt.Sprintf("retention: scanned=%d archived=%d deleted=%d children=%d orphans=%d",
		s.Scanned, s.Archived, s.Deleted, s.ChildrenDeleted, s.OrphansDeleted)
	if dryRun {
		line = "[dry-run] " + line
	}
	deferred := 0
	for _, n := range s.Deferred {
		deferred += n
	}
	if deferred > 0 {
		line += fmt.Sprintf(" deferred=%d", deferred)
	}
	if len(s.Errors) > 0 {
		line += fmt.Sprintf(" errors=%d", len(s.Errors))
	}
	return line
}

type convReadinessAdapter struct{}

func (convReadinessAdapter) AutoEnabled(home string) (bool, error) { return auto.Enabled(home) }
func (convReadinessAdapter) WorkspaceRoot(home, id string) (string, bool, bool, error) {
	root, exists, err := search.ConversationWorkspaceRoot(home, id)
	return root, exists, auto.IsEphemeralOrRefused(root, home), err
}
func (convReadinessAdapter) IngestedThrough(h, id string) (time.Time, error) {
	return metrics.IngestedThrough(h, id)
}
func (convReadinessAdapter) DreamWatermark(h, r string) (time.Time, error) {
	return dream.ProjectWatermark(h, r)
}
func (convReadinessAdapter) AutoRetroWatermark(h, r string) (time.Time, bool, time.Time, error) {
	return auto.ProjectRetroWatermark(h, r)
}
func (convReadinessAdapter) OrphanChildren(h string, t time.Time) ([]string, error) {
	return search.ListOrphanChildConversations(h, t)
}
func (convReadinessAdapter) RunIngest(home string) error { _, err := autoIngest(home); return err }

func convDefaultSpawnDetachedPrune(home string) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(self, "conversations", "prune", "--from-hook", "--home", home)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Env = append(os.Environ(), harness.ChildEnv+"=1")
	return cmd.Start()
}

func sessionStartRetention(_ context.Context, home string, now time.Time) string {
	if strings.TrimSpace(home) == "" {
		return ""
	}
	cfg, ok := conversations.ShouldRunFromHook(home, now)
	if !ok {
		return ""
	}
	addr, csrf := strings.TrimSpace(convEnv(convEnvLSAddr)), strings.TrimSpace(convEnv(convEnvLSCSRF))
	if _, err := conversations.ValidateLoopbackAddress(addr); err == nil && csrf != "" {
		_ = conversations.StampAttempt(home, now)
		_ = convSpawnDetachedPrune(home)
		return ""
	}
	rows, err := search.ListLocalRetentionRows(home)
	if err != nil || len(rows) == 0 {
		return ""
	}
	items := make([]conversations.LocalConvSummary, len(rows))
	for i, r := range rows {
		items[i] = conversations.LocalConvSummary{ID: r.ID, ProjectID: r.ProjectID, WorkspaceRoot: r.WorkspaceRoot, UpdatedAt: r.UpdatedAt, Archived: r.Archived}
	}
	if toArch, toDel := conversations.EvaluateLocalNotice(now, cfg, items); toArch > 0 || toDel > 0 {
		return fmt.Sprintf("%d to archive, %d to delete -> run fyr conversations prune", toArch, toDel)
	}
	return ""
}
