package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"syscall"
	"time"

	"github.com/kesokaj/fyr/internal/brain"
	"github.com/kesokaj/fyr/internal/gate"
	"github.com/kesokaj/fyr/internal/metrics"
	"github.com/kesokaj/fyr/internal/search"
)

// gateOpts holds parsed flags for `fyr verify`, `gate`, `land`, and `close`.
type gateOpts struct {
	base, leaseFile, landMessage, waveFile, closeID, closeTitle, closeBodyFile          string
	lease                                                                               stringSliceFlag
	maxFiles, maxLines                                                                  int
	timeout                                                                             time.Duration
	testCmd, judge, judgeModel, panelConsensus, judgeModels, workerModel, workerSession string
	jsonOut, judgePanel, ifFresh                                                        bool
}

func gateOptsOf(c *runtimeCtx) *gateOpts {
	o, _ := c.opts.(*gateOpts)
	return cmp.Or(o, &gateOpts{})
}

func registerGateVerbs(m map[string]verb) {
	m["verify"] = verb{flags: registerVerifyFlags, run: runVerify}
	m["gate"] = verb{flags: registerGateFlags, positional: true, run: runGate}
	m["land"] = verb{flags: registerLandFlags, positional: true, run: runLand}
	m["close"] = verb{flags: registerCloseFlags, run: runClose}
	m["checkpoint"] = verb{flags: registerCheckpointFlags, positional: true, run: runCheckpoint}
}

type stringSliceFlag []string

func (s *stringSliceFlag) String() string { return strings.Join(*s, ",") }
func (s *stringSliceFlag) Set(v string) error {
	*s = append(*s, v)
	return nil
}

func newGateOpts(c *runtimeCtx) *gateOpts {
	o := &gateOpts{}
	c.opts = o
	return o
}

func registerVerifyFlags(c *runtimeCtx) {
	o := newGateOpts(c)
	c.fs.BoolVar(&o.jsonOut, "json", false, "print report as JSON")
	c.fs.DurationVar(&o.timeout, "timeout", 0, "per-command test timeout `D` (default 30m)")
	c.fs.StringVar(&o.testCmd, "test", "", "explicit test command `CMD` (no shell; rejects metacharacters)")
	c.fs.BoolVar(&o.ifFresh, "if-fresh", false, "skip verify when verify.stamp matches the current tree")
}

func registerGateCommonFlags(fs *flag.FlagSet, o *gateOpts) {
	fs.Var(&o.lease, "lease", "allowed path pattern `GLOB` (repeatable)")
	fs.StringVar(&o.leaseFile, "lease-file", "", "read lease patterns from `FILE`")
	fs.IntVar(&o.maxFiles, "max-files", 0, "maximum changed files `N` (default 50)")
	fs.IntVar(&o.maxLines, "max-lines", 0, "maximum changed lines `N` (default 1500)")
	fs.StringVar(&o.judge, "judge", "", "cross-family LLM judge acceptance criterion `TEXT`")
	fs.StringVar(&o.judgeModel, "judge-model", "", "explicit judge model `ID` (with --judge)")
	fs.BoolVar(&o.judgePanel, "judge-panel", false, "run 3-sandbox diverse judge panel (with --judge)")
	fs.StringVar(&o.panelConsensus, "panel-consensus", "", "judge panel consensus `POLICY`: 2/3 or 3/3 (with --judge-panel)")
	fs.StringVar(&o.judgeModels, "judge-models", "", "comma-separated 3 explicit judge model `IDS` (with --judge-panel)")
	fs.StringVar(&o.workerModel, "worker-model", "", "worker model `ID` attributed on judge verdict")
	fs.StringVar(&o.workerSession, "worker-session", "", "worker session `ID` attributed on judge verdict")
	fs.BoolVar(&o.jsonOut, "json", false, "print report as JSON")
}

func registerGateFlags(c *runtimeCtx) {
	o := newGateOpts(c)
	c.fs.StringVar(&o.base, "base", "", "base commit or branch `REF` (default HEAD)")
	registerGateCommonFlags(c.fs, o)
}

func registerLandFlags(c *runtimeCtx) {
	o := newGateOpts(c)
	c.fs.StringVar(&o.landMessage, "message", "", "squash commit subject/body `TEXT`")
	c.fs.DurationVar(&o.timeout, "timeout", 0, "per-command verify timeout `D` (default 30m)")
	c.fs.StringVar(&o.waveFile, "wave-file", "", "stage and land slices from JSON manifest `FILE`")
	c.fs.StringVar(&o.testCmd, "test", "", "explicit verify test command `CMD` (with --wave-file)")
	registerGateCommonFlags(c.fs, o)
}

func registerCloseFlags(c *runtimeCtx) {
	o := newGateOpts(c)
	c.fs.StringVar(&o.closeID, "id", "", "explicit handoff record `ID` (HANDOFF-<stamp>-<slug>)")
	c.fs.StringVar(&o.closeTitle, "title", "", "handoff record title `TEXT` (required)")
	c.fs.StringVar(&o.closeBodyFile, "body-file", "", "read handoff body from `FILE` instead of stdin")
	c.fs.BoolVar(&o.jsonOut, "json", false, "print report as JSON")
}

func runVerify(c *runtimeCtx) error {
	wd, err := c.projectDir()
	if err != nil {
		return err
	}
	o := gateOptsOf(c)
	rep, err := gate.Verify(context.Background(), gate.VerifyOptions{Dir: wd, Home: c.home, Vocab: vocabulary(), Timeout: o.timeout, TestCmd: o.testCmd, IfFresh: o.ifFresh})
	if err == nil && rep.OK && rep.Skipped == "" {
		search.RefreshIndexCleanTree(wd, c.home)
	}
	return emitGateOutcome(c, rep, len(rep.Steps) > 0 || err == nil, err, printVerifyText)
}

func prepareGateRun(c *runtimeCtx, verb, usageMsg string) (*gateOpts, []string, string, error) {
	if c.fs.NArg() != 1 {
		return nil, nil, "", usageErr(c.out, verb, usageMsg)
	}
	o := gateOptsOf(c)
	judgeModels, err := validateGatePanelFlags(c.out, verb, o)
	if err != nil {
		return nil, nil, "", err
	}
	wd, err := c.projectDir()
	return o, judgeModels, wd, err
}

func runGate(c *runtimeCtx) error {
	o, judgeModels, wd, err := prepareGateRun(c, "gate", "fyr gate requires <worktree> or <branch>")
	if err != nil {
		return err
	}
	rep, err := gate.Gate(context.Background(), gate.GateOptions{
		Dir: wd, Target: c.fs.Arg(0), Base: o.base, Home: c.home, RealHome: realUserHomeFor(c.home), AgyPath: cliAgyPath(c.home), Env: cliEnvFunc(c.home),
		Lease: o.lease, LeaseFile: o.leaseFile, MaxFiles: o.maxFiles, MaxLines: o.maxLines, Judge: o.judge, JudgeModel: o.judgeModel, JudgePanel: o.judgePanel,
		PanelConsensus: strings.TrimSpace(o.panelConsensus), JudgeModels: judgeModels, WorkerModel: strings.TrimSpace(o.workerModel),
		WorkerSessionID: strings.TrimSpace(o.workerSession), RecordVerdict: recordGateJudgeVerdict(c.home),
	})
	return emitGateOutcome(c, rep, rep.MainRoot != "", err, printGateText)
}

var landWaveFlags = map[string]bool{"wave-file": true, "timeout": true, "test": true, "json": true}

func visitFlags(fs *flag.FlagSet, allow map[string]bool) (map[string]bool, string) {
	given, stray := map[string]bool{}, ""
	fs.Visit(func(f *flag.Flag) {
		given[f.Name] = true
		if !isGlobalFlag(f.Name) && !allow[f.Name] && stray == "" {
			stray = f.Name
		}
	})
	return given, stray
}

func landWaveCheck(c *runtimeCtx) (bool, error) {
	given, stray := visitFlags(c.fs, landWaveFlags)
	if !given["wave-file"] {
		if given["test"] {
			return false, usageErr(c.out, "land", "fyr land: --test requires --wave-file")
		}
		return false, nil
	}
	switch {
	case strings.TrimSpace(gateOptsOf(c).waveFile) == "":
		return false, usageErr(c.out, "land", "fyr land: --wave-file requires a manifest path")
	case c.fs.NArg() > 0:
		return false, usageErr(c.out, "land", "fyr land --wave-file takes no <branch> argument")
	case stray != "":
		return false, usageErr(c.out, "land", "fyr land --wave-file cannot be combined with --"+stray)
	}
	return true, nil
}

func runLand(c *runtimeCtx) error {
	if wave, err := landWaveCheck(c); err != nil {
		return err
	} else if wave {
		return runLandWave(c)
	}
	o, judgeModels, wd, err := prepareGateRun(c, "land", "fyr land requires <branch>")
	if err != nil {
		return err
	}
	rep, err := gate.Land(context.Background(), gate.LandOptions{
		Dir: wd, Branch: c.fs.Arg(0), Message: o.landMessage, Home: c.home, RealHome: realUserHomeFor(c.home), AgyPath: cliAgyPath(c.home), Env: cliEnvFunc(c.home), Vocab: vocabulary(), Timeout: o.timeout,
		Lease: o.lease, LeaseFile: o.leaseFile, MaxFiles: o.maxFiles, MaxLines: o.maxLines, Judge: o.judge, JudgeModel: o.judgeModel, JudgePanel: o.judgePanel,
		PanelConsensus: strings.TrimSpace(o.panelConsensus), JudgeModels: judgeModels, WorkerModel: strings.TrimSpace(o.workerModel),
		WorkerSessionID: strings.TrimSpace(o.workerSession), RecordVerdict: recordGateJudgeVerdict(c.home),
	})
	return emitGateOutcome(c, rep, rep.MainRoot != "", err, printLandText)
}

func runLandWave(c *runtimeCtx) error {
	wd, err := c.projectDir()
	if err != nil {
		return err
	}
	o := gateOptsOf(c)
	rep, err := gate.LandWave(context.Background(), gate.LandWaveOptions{Dir: wd, WaveFile: o.waveFile, Home: c.home, RealHome: realUserHomeFor(c.home), Vocab: vocabulary(), Timeout: o.timeout, TestCmd: o.testCmd})
	return emitGateOutcome(c, rep, rep.MainRoot != "", err, printLandWaveText)
}

func validateGatePanelFlags(out io.Writer, verb string, o *gateOpts) ([]string, error) {
	if msg := judgePanelFlagError(o); msg != "" {
		return nil, usageErr(out, verb, "fyr "+verb+": "+msg)
	}
	if o.judgeModels == "" {
		return nil, nil
	}
	parts := strings.Split(o.judgeModels, ",")
	if len(parts) != gate.JudgePanelSize {
		return nil, usageErr(out, verb, fmt.Sprintf("fyr %s: --judge-models requires %d comma-separated model IDs, got %d", verb, gate.JudgePanelSize, len(parts)))
	}
	for i, p := range parts {
		if parts[i] = strings.TrimSpace(p); parts[i] == "" {
			return nil, usageErr(out, verb, fmt.Sprintf("fyr %s: --judge-models entry %d is empty", verb, i+1))
		}
	}
	return parts, nil
}

func judgePanelFlagError(o *gateOpts) string {
	noJudge, hasModel := strings.TrimSpace(o.judge) == "", strings.TrimSpace(o.judgeModel) != ""
	hasCons, hasModels, cons := o.panelConsensus != "", o.judgeModels != "", strings.TrimSpace(o.panelConsensus)
	rules := []struct {
		bad bool
		msg string
	}{
		{noJudge && hasModel, "--judge-model requires --judge"},
		{noJudge && o.judgePanel, "--judge-panel requires --judge"},
		{noJudge && hasCons, "--panel-consensus requires --judge"},
		{noJudge && hasModels, "--judge-models requires --judge"},
		{hasModel && (o.judgePanel || hasModels), "--judge-model cannot be combined with --judge-panel or --judge-models"},
		{!o.judgePanel && hasCons, "--panel-consensus requires --judge-panel"},
		{!o.judgePanel && hasModels, "--judge-models requires --judge-panel"},
		{hasCons && cons != gate.ConsensusTwoOfThree && cons != gate.ConsensusThreeOfThree, "--panel-consensus must be 2/3 or 3/3"},
	}
	for _, r := range rules {
		if r.bad {
			return r.msg
		}
	}
	return ""
}

func recordGateJudgeVerdict(home string) func(gate.JudgeVerdictRecord) error {
	return func(rec gate.JudgeVerdictRecord) error {
		workerModel, workerSession := rec.WorkerModel, rec.WorkerSessionID
		if rec.RowKind == "panel_seat" {
			workerModel, workerSession = "", ""
		} else if workerModel == "" || workerSession == "" {
			infModel, infSess := metrics.InferWorkerAttribution(home, rec.ProjectRoot, rec.Target)
			workerModel, workerSession = cmp.Or(workerModel, infModel), cmp.Or(workerSession, infSess)
		}
		repoID := rec.RepoID
		if repoID == "" && rec.ProjectRoot != "" {
			repoID = metrics.ResolveRepoID(rec.ProjectRoot)
		}
		return metrics.RecordJudgeVerdict(home, metrics.JudgeVerdictRow{
			TS: rec.TS, ProjectRoot: rec.ProjectRoot, RepoID: repoID, Target: rec.Target, Model: rec.Model,
			WorkerModel: workerModel, WorkerSessionID: workerSession, FallbackReason: rec.FallbackReason,
			CriterionHash: rec.CriterionHash, Verdict: rec.Verdict, FailureCause: rec.FailureCause, PanelID: rec.PanelID,
			PanelRound: rec.PanelRound, PanelSeat: rec.PanelSeat, ConsensusPolicy: rec.ConsensusPolicy, RowKind: rec.RowKind,
		})
	}
}

func runClose(c *runtimeCtx) error {
	o := gateOptsOf(c)
	if strings.TrimSpace(o.closeTitle) == "" {
		return usageErr(c.out, "close", "fyr close requires --title")
	}
	wd, err := c.projectDir()
	if err != nil {
		return err
	}
	bodyText, err := readCloseBody(c)
	if err != nil {
		return gateErrCode(c, err)
	}
	if err := brain.PreflightSyncRepoTodoAndLog(wd); err != nil {
		return gateErrCode(c, err)
	}
	rep, err := gate.Close(context.Background(), gate.CloseOptions{Dir: wd, Home: c.home, ID: o.closeID, Title: o.closeTitle, Body: bodyText, ConvID: strings.TrimSpace(cliEnv(c.home, convEnvConvID))})
	if err != nil {
		return gateErrCode(c, err)
	}
	warnRedactableTo(cliStderr(c.home), o.closeID, o.closeTitle, bodyText)
	if err := cliTodoSyncAfterClose(c, wd, rep); err != nil {
		fmt.Fprintln(cliStderr(c.home), search.Printable("fyr "+c.cmd+": warning: "+err.Error()))
	}
	search.RefreshIndexCleanTree(wd, c.home)
	if o.jsonOut {
		return writeVerbJSON(c.out, rep)
	}
	fmt.Fprintln(c.out, rep.ID)
	return nil
}

func readCloseBody(c *runtimeCtx) (string, error) {
	given, _ := visitFlags(c.fs, nil)
	var r io.Reader
	cleanup, err := func() {}, error(nil)
	if !given["body-file"] {
		var ok bool
		if r, ok = peekCloseStdin(cliStdin(c.home)); !ok {
			return "", fmt.Errorf("%w: no body on stdin; pass --body-file <file> or pipe a handoff body on stdin", gate.ErrRefused)
		}
	} else if r, cleanup, err = openBodyReaderFor(c.home, gateOptsOf(c).closeBodyFile, true); err != nil {
		if brain.IsRefusal(err) || brain.IsUsage(err) {
			return "", fmt.Errorf("%w: %v", gate.ErrRefused, err)
		}
		return "", err
	}
	defer cleanup()
	raw, err := io.ReadAll(io.LimitReader(r, brain.MaxBodyBytes+1))
	if err != nil {
		return "", err
	}
	if len(raw) > brain.MaxBodyBytes {
		return "", fmt.Errorf("%w: handoff body exceeds %d bytes", gate.ErrRefused, brain.MaxBodyBytes)
	}
	return string(raw), nil
}

// peekCloseStdin checks whether stdin carries immediate data without blocking
// on a TTY or idle open pipe and without discarding the first read byte.
func peekCloseStdin(r io.Reader) (io.Reader, bool) {
	if r == nil {
		return nil, false
	}
	if f, ok := r.(*os.File); ok {
		if fi, err := f.Stat(); err != nil || fi.Mode()&os.ModeCharDevice != 0 {
			return nil, false
		} else if fi.Mode().IsRegular() {
			return peekOneByte(f)
		}
		return peekNonBlockPipe(f)
	}
	return peekOneByte(r)
}

func peekOneByte(r io.Reader) (io.Reader, bool) {
	var b [1]byte
	if n, _ := r.Read(b[:]); n > 0 {
		return io.MultiReader(bytes.NewReader(b[:n]), r), true
	}
	return nil, false
}

const closePipeReadyWindow = 150 * time.Millisecond

func peekNonBlockPipe(f *os.File) (io.Reader, bool) {
	if err := f.SetReadDeadline(time.Now().Add(closePipeReadyWindow)); err == nil {
		defer f.SetReadDeadline(time.Time{})
		return peekOneByte(f)
	}
	return peekPipeSyscallConn(f)
}

func peekPipeSyscallConn(f *os.File) (io.Reader, bool) {
	raw, err := f.SyscallConn()
	if err != nil {
		return nil, false
	}
	var b [1]byte
	got, readErr := 0, error(nil)
	deadline := time.Now().Add(closePipeReadyWindow)
	cerr := raw.Control(func(fd uintptr) {
		for {
			if !waitPipeReady(fd, max(time.Until(deadline), 0)) {
				return
			}
			n, rerr := syscall.Read(int(fd), b[:])
			if errors.Is(rerr, syscall.EINTR) && time.Now().Before(deadline) {
				continue
			}
			if (errors.Is(rerr, syscall.EAGAIN) || errors.Is(rerr, syscall.EWOULDBLOCK)) && time.Now().Before(deadline) {
				time.Sleep(5 * time.Millisecond)
				continue
			}
			got, readErr = n, rerr
			return
		}
	})
	if cerr != nil || readErr != nil || got <= 0 {
		return nil, false
	}
	return io.MultiReader(bytes.NewReader(b[:got]), f), true
}

func emitGateOutcome[T any](c *runtimeCtx, rep T, hasReport bool, err error, printText func(io.Writer, T)) error {
	if err != nil && (!hasReport || !errors.Is(err, gate.ErrFailed)) {
		return gateErrCode(c, err)
	}
	if !gateOptsOf(c).jsonOut {
		printText(c.out, rep)
	} else if jerr := writeJSONLine(c.out, rep); jerr != nil {
		return jerr
	}
	if err != nil {
		return exitCode(1)
	}
	return nil
}

func writeJSONLine(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func printVerifyText(w io.Writer, rep gate.VerifyReport) {
	for _, s := range rep.Steps {
		state := "FAIL"
		if s.OK {
			state = "PASS"
		}
		fmt.Fprintf(w, "verify %-8s %s (%dms)\n", s.Name+":", state, s.DurationMs)
		if !s.OK && s.Detail != "" {
			fmt.Fprintln(w, search.Printable(s.Detail))
		}
	}
	if rep.OK && rep.Skipped != "" {
		fmt.Fprintf(w, "verify: PASS (skipped: %s, %s)\n", rep.Skipped, shortHash(rep.TreeSHA256, 12))
	} else if rep.OK {
		fmt.Fprintf(w, "verify: PASS (%s)\n", shortHash(rep.TreeSHA256, 12))
	}
}

func printGateText(w io.Writer, rep gate.GateReport) {
	if rep.OK {
		base := fmt.Sprintf("gate: PASS (%d file(s), +%d/-%d", rep.FilesChanged, rep.LinesAdded, rep.LinesDeleted)
		if rep.JudgePanel != nil {
			fmt.Fprintf(w, "%s; judge %s=%s, %d/%d tries)\n", base, cmp.Or(rep.JudgeModel, "panel:"+rep.JudgePanel.Consensus), cmp.Or(rep.JudgeVerdict, rep.JudgePanel.Verdict), rep.JudgePanel.Tries, rep.JudgePanel.MaxTries)
		} else if rep.JudgeModel != "" {
			fmt.Fprintf(w, "%s; judge %s=%s)\n", base, rep.JudgeModel, rep.JudgeVerdict)
		} else {
			fmt.Fprintln(w, base+")")
		}
		return
	}
	for _, f := range rep.Findings {
		loc := f.Path
		if f.Line > 0 {
			loc = fmt.Sprintf("%s:%d", f.Path, f.Line)
		}
		if loc != "" {
			loc += ": "
		}
		fmt.Fprintf(w, "[%s] %s%s\n", f.Check, loc, search.Printable(f.Detail))
	}
}

func printLandText(w io.Writer, rep gate.LandReport) {
	if rep.OK {
		fmt.Fprintf(w, "land: PASS %s -> %s (%s)\n", search.Printable(rep.Branch), search.Printable(rep.Target), shortHash(rep.LandCommit, 12))
		return
	}
	printed := false
	if rep.Gate != nil && len(rep.Gate.Findings) > 0 {
		printGateText(w, *rep.Gate)
		printed = true
	}
	if rep.Verify != nil && len(rep.Verify.Steps) > 0 {
		printVerifyText(w, *rep.Verify)
		printed = true
	}
	if !printed && rep.Detail != "" {
		fmt.Fprintf(w, "land: FAIL %s\n", search.Printable(rep.Detail))
	}
}

func printLandWaveText(w io.Writer, rep gate.LandWaveReport) {
	if rep.OK {
		fmt.Fprintf(w, "land: PASS wave (%d slice(s)) -> %s (%s)\n", len(rep.Slices), search.Printable(rep.Target), shortHash(rep.LandCommit, 12))
		return
	}
	if rep.FinalVerify != nil && len(rep.FinalVerify.Steps) > 0 {
		printVerifyText(w, *rep.FinalVerify)
	}
	if rep.Detail != "" {
		fmt.Fprintf(w, "land: FAIL wave: %s\n", search.Printable(rep.Detail))
	}
}

type checkpointOpts struct {
	conv, plan, base, next string
	decisions, deadEnds    stringSliceFlag
	jsonOut                bool
}

var checkpointFlags = map[string]map[string]bool{
	"save":  {"conv": true, "plan": true, "base": true, "next": true, "decision": true, "dead-end": true, "json": true},
	"show":  {"conv": true, "json": true},
	"clear": {"conv": true, "json": true},
}

func checkpointOptsOf(c *runtimeCtx) *checkpointOpts {
	o, _ := c.opts.(*checkpointOpts)
	return cmp.Or(o, &checkpointOpts{})
}

func registerCheckpointFlags(c *runtimeCtx) {
	o := &checkpointOpts{}
	c.opts = o
	c.fs.StringVar(&o.base, "base", "", "save: base commit or branch `REF` for modified files")
	c.fs.StringVar(&o.conv, "conv", "", "conversation `ID` (default latest active or default)")
	c.fs.Var(&o.deadEnds, "dead-end", "save: dead-end note `TEXT` to record (repeatable)")
	c.fs.Var(&o.decisions, "decision", "save: decision note `TEXT` to record (repeatable)")
	c.fs.BoolVar(&o.jsonOut, "json", false, "print the result as JSON")
	c.fs.StringVar(&o.next, "next", "", "save: next step `TEXT` after compaction")
	c.fs.StringVar(&o.plan, "plan", "", "save: open plan record `ID` to anchor")
}

func runCheckpoint(c *runtimeCtx) error {
	co := checkpointOptsOf(c)
	sub, err := checkpointParseSub(c, co)
	if err != nil {
		return err
	}
	wd, err := c.projectDir()
	if err != nil {
		return err
	}
	var rep gate.CheckpointResult
	switch sub {
	case "save":
		rep, err = gate.SaveCheckpoint(gate.CheckpointSaveOptions{Dir: wd, Home: c.home, ConvID: co.conv, PlanID: co.plan, Base: co.base, Next: co.next, Decisions: co.decisions, DeadEnds: co.deadEnds})
	case "show":
		rep, err = gate.ShowCheckpoint(wd, co.conv)
	case "clear":
		rep, err = gate.ClearCheckpoint(wd, co.conv)
	}
	if err != nil {
		return gateErrCode(c, err)
	}
	if co.jsonOut {
		return writeVerbJSON(c.out, rep)
	}
	printCheckpointText(c.out, rep)
	return nil
}

func checkpointParseSub(c *runtimeCtx, co *checkpointOpts) (string, error) {
	if c.fs.NArg() != 1 {
		return "", usageErr(c.out, "checkpoint", "")
	}
	sub := c.fs.Arg(0)
	own, ok := checkpointFlags[sub]
	if !ok {
		return "", usageErr(c.out, "checkpoint", fmt.Sprintf("fyr checkpoint: unknown subcommand %q", sub))
	}
	given, stray := visitFlags(c.fs, own)
	switch {
	case stray != "":
		return "", usageErr(c.out, "checkpoint", fmt.Sprintf("fyr checkpoint %s takes no --%s", sub, stray))
	case given["plan"] && strings.TrimSpace(co.plan) == "":
		return "", usageErr(c.out, "checkpoint", "fyr checkpoint save: --plan requires a record ID")
	case given["base"] && strings.TrimSpace(co.base) == "":
		return "", usageErr(c.out, "checkpoint", "fyr checkpoint save: --base requires a commit or branch ref")
	}
	return sub, nil
}

func printCheckpointText(w io.Writer, rep gate.CheckpointResult) {
	switch rep.Action {
	case "save":
		fmt.Fprintf(w, "checkpoint: saved %s (conv %s, gen %d, %d bytes)\n", search.Printable(rep.LedgerPath), search.Printable(rep.ConversationID), rep.GenerationID, rep.Bytes)
		if rep.CompactCommand != "" {
			fmt.Fprintln(w, search.Printable(rep.CompactCommand))
		}
	case "show":
		if !rep.Found {
			fmt.Fprintf(w, "checkpoint: no ledger for %s (%s)\n", search.Printable(rep.ConversationID), search.Printable(rep.LedgerPath))
			return
		}
		for _, line := range strings.Split(strings.TrimSuffix(rep.Content, "\n"), "\n") {
			fmt.Fprintln(w, search.Printable(line))
		}
	case "clear":
		if !rep.Found {
			fmt.Fprintf(w, "checkpoint: no ledger to clear (%s)\n", search.Printable(rep.LedgerPath))
			return
		}
		fmt.Fprintf(w, "checkpoint: cleared %s (conv %s)\n", search.Printable(rep.LedgerPath), search.Printable(rep.ConversationID))
	}
}
