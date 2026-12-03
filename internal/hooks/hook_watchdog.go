package hooks

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/kesokaj/fyr/internal/hooks/guard"
	"github.com/kesokaj/fyr/internal/readledger"
	"github.com/kesokaj/fyr/internal/trail"
)

type watchdogPreState struct {
	active                             bool
	exempt                             bool
	ringTool, argHash, role, agentName string
	targetPath                         string
	turnNum                            int
	denyReason, budgetWarn, churnWarn  string
}

type watchdogEvalInput struct {
	convID     string
	dir        string
	root       string
	normTool   string
	ringTool   string
	argHash    string
	targetPath string
	role       string
	toolCalls  int
	turnNum    int
	exempt     bool
}

var watchdogToolMap = map[string]string{
	"managetask": "manage_task", "manage_task": "manage_task",
	"managesubagents": "manage_subagents", "manage_subagents": "manage_subagents",
	"sendmessage": "send_message", "send_message": "send_message",
	"invokesubagent": "invoke_subagent", "invoke_subagent": "invoke_subagent",
}

func normalizeWatchdogToolName(raw string) string {
	norm := NormalizeHookToolName(raw)
	if mapped, ok := watchdogToolMap[norm]; ok {
		return mapped
	}
	return norm
}

func watchdogRingTool(tc HookToolCall) string {
	norm := normalizeWatchdogToolName(tc.Name)
	if norm != "manage_task" && norm != "manage_subagents" {
		return norm
	}
	if act := strings.ToLower(strings.TrimSpace(extractStringArg(tc.Args, "Action", "action"))); act != "" && act != "list" && act != "status" {
		return norm + ":" + act
	}
	return norm
}

func watchdogArgHash(args map[string]any) string {
	raw, err := json.Marshal(args)
	if err != nil || args == nil {
		raw = []byte("{}")
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])[:16]
}

func watchdogShouldSkip(home, dir string, in HookInput) bool {
	return (!isRelaySession() && HooksDisabledForHome(home, dir)) || strings.TrimSpace(in.ConversationID) == "" || !guard.EnsureExistingCheckoutIgnored(dir)
}

func evaluateWatchdogPreCtx(ctx context.Context, d Deps, o Options, dir string, in HookInput) (watchdogPreState, *Store, string) {
	if ctx.Err() != nil || watchdogShouldSkip(o.Home, dir, in) || d.OpenLedgerStore == nil {
		return watchdogPreState{}, nil, ""
	}
	st, root, err := d.OpenLedgerStore(dir)
	if err != nil || st == nil {
		return watchdogPreState{}, nil, ""
	}
	convID := strings.TrimSpace(in.ConversationID)
	normTool, ringTool, argHash := normalizeWatchdogToolName(in.ToolCall.Name), watchdogRingTool(in.ToolCall), watchdogArgHash(in.ToolCall.Args)
	var role, name string
	var toolCalls, turnCount int
	_ = st.SQLDB.QueryRowContext(ctx,
		`SELECT COALESCE(agent_role, ''), COALESCE(agent_name, ''), COALESCE(tool_calls, 0), COALESCE(turn_count, 0) FROM session_meta WHERE conversation_id = ?`,
		convID,
	).Scan(&role, &name, &toolCalls, &turnCount)
	if role == "" && ctx.Err() == nil {
		role, name = guard.ResolveWatchdogRoleCtx(ctx, o.Home, convID, in.LastUserInput, d.guardWatchdogRoleDeps())
	}
	turnNum := max(1, turnCount)
	targetPath := wdNormalizeTargetPath(dir, root, in)
	exempt := isWatchdogExempt(dir, in, normTool)
	evalIn := watchdogEvalInput{
		convID: convID, dir: dir, root: root,
		normTool: normTool, ringTool: ringTool, argHash: argHash,
		targetPath: targetPath, role: role,
		toolCalls: toolCalls, turnNum: turnNum, exempt: exempt,
	}
	deny, budgetWarn, churnWarn := evaluateWatchdogBreach(ctx, st, evalIn)
	return watchdogPreState{
		active: true, exempt: exempt,
		ringTool: ringTool, argHash: argHash, role: role, agentName: name,
		targetPath: targetPath, turnNum: turnNum,
		denyReason: deny, budgetWarn: budgetWarn, churnWarn: churnWarn,
	}, st, root
}

func evaluateWatchdogBreach(ctx context.Context, st *Store, evalIn watchdogEvalInput) (string, string, string) {
	if ctx.Err() != nil {
		return "", "", ""
	}
	if deny := checkWatchdogPollLoop(ctx, st, evalIn.convID, evalIn.normTool, evalIn.ringTool); deny != "" {
		return deny, "", ""
	}
	if evalIn.exempt {
		return "", "", ""
	}
	if deny := checkWatchdogErrorLoop(ctx, st, evalIn.convID, evalIn.ringTool, evalIn.argHash); deny != "" {
		return deny, "", ""
	}
	budgetDeny, budgetWarn := checkWatchdogBudget(evalIn.role, evalIn.toolCalls)
	if budgetDeny != "" {
		return budgetDeny, "", ""
	}
	churnDeny, churnWarn := churnEvaluateBreach(ctx, st, evalIn)
	if churnDeny != "" {
		return churnDeny, "", ""
	}
	return "", budgetWarn, churnWarn
}

func wdNormalizeTargetPath(dir, root string, in HookInput) string {
	target := ExtractToolTargetPath(in.ToolCall.Args)
	if target == "" {
		return ""
	}
	toolDir := ResolveToolProjectDir(dir, in, target)
	resolved := guard.ResolveTargetWithAncestors(toolDir, target)
	base := root
	if base == "" {
		if found, _, ok := guard.FindGitRootFast(toolDir); ok {
			base = found
		} else if found, _, ok := guard.FindGitRootFast(dir); ok {
			base = found
		}
	}
	if base != "" {
		canonBase := readledger.CanonicalizePath("", base)
		if rel, err := filepath.Rel(filepath.FromSlash(canonBase), filepath.FromSlash(resolved)); err == nil {
			cleanRel := filepath.ToSlash(filepath.Clean(rel))
			if cleanRel != "." && !strings.HasPrefix(cleanRel, "..") {
				return cleanRel
			}
		}
	}
	return resolved
}

// IsBuilderSubagentRole reports whether role is a general builder role
// (self, builder, coder — optionally prefixed with workflow-/workflow_ and
// suffixed with -*/_*) that gets the higher 120-call watchdog budget. Unknown
// custom roles (e.g. worker-*, implementer) default to the 40-call audit cap.
func IsBuilderSubagentRole(role string) bool {
	r := strings.ToLower(strings.TrimSpace(role))
	if strings.HasPrefix(r, "workflow-") {
		r = strings.TrimPrefix(r, "workflow-")
	} else if strings.HasPrefix(r, "workflow_") {
		r = strings.TrimPrefix(r, "workflow_")
	}
	if r == "self" {
		return true
	}
	for _, p := range []string{"builder", "coder"} {
		if r == p || strings.HasPrefix(r, p+"-") || strings.HasPrefix(r, p+"_") {
			return true
		}
	}
	return false
}

// SubagentBudgetCap returns (warnAt, capAt) tool-call thresholds for a subagent
// role. Builder/self roles get (90, 120); all audit, specialized, and unknown
// subagent roles default to (25, 40).
func SubagentBudgetCap(role string) (warnAt, capAt int) {
	if IsBuilderSubagentRole(role) {
		return 90, 120
	}
	return 25, 40
}

func checkWatchdogBudget(role string, toolCalls int) (string, string) {
	r := strings.TrimSpace(role)
	if r == "" || strings.EqualFold(r, "main") {
		return "", ""
	}
	warnAt, capAt := SubagentBudgetCap(r)
	if toolCalls >= capAt {
		return fmt.Sprintf("[SUBAGENT_BUDGET] %s reached %d/%d tool calls; write final artifact or finish now", role, toolCalls, capAt), ""
	}
	if toolCalls >= warnAt {
		return "", fmt.Sprintf("[SUBAGENT_BUDGET_WARN] %s at %d/%d tool calls; finish soon", role, toolCalls, capAt)
	}
	return "", ""
}

// IsAuditSubagentRole reports whether role is a non-main, non-builder subagent
// role subject to the stricter 40-call audit budget.
func IsAuditSubagentRole(role string) bool {
	r := strings.ToLower(strings.TrimSpace(role))
	return r != "" && r != "main" && !IsBuilderSubagentRole(r)
}

func isWatchdogExempt(dir string, in HookInput, normTool string) bool {
	if normTool == "finish" || normTool == "send_message" {
		return true
	}
	if normTool == "run_command" {
		return IsWatchdogExemptBash(in.ToolCall.Args)
	}
	target := ExtractToolTargetPath(in.ToolCall.Args)
	if normTool != "write_or_edit" || target == "" {
		return false
	}
	toolDir := ResolveToolProjectDir(dir, in, target)
	base := dir
	if root, _, ok := guard.FindGitRootFast(toolDir); ok {
		base = root
	} else if root, _, ok := guard.FindGitRootFast(dir); ok {
		base = root
	}
	if base == "" || trail.CheckScratchNoSymlinks(base) != nil {
		return false
	}
	resolved, canonBase := guard.ResolveTargetWithAncestors(toolDir, target), readledger.CanonicalizePath("", base)
	rel, err := filepath.Rel(filepath.FromSlash(canonBase), filepath.FromSlash(resolved))
	if err != nil || !strings.HasPrefix(filepath.ToSlash(filepath.Clean(rel)), ".agents/scratch/agents/") {
		return false
	}
	return !guard.HasSymlinkSegmentUnder(base, toolDir, target) && !guard.HasSymlinkSegmentUnder(canonBase, canonBase, filepath.FromSlash(resolved))
}

// IsWatchdogExemptBash reports whether a bash command consists solely of bare,
// redirection-free, hook-safe git (status/diff/add/commit/checkout --detach) or
// fyr recovery commands (git-check, check-intent, checkpoint).
func IsWatchdogExemptBash(args map[string]any) bool {
	_, cmd := guard.ExtractBashCmdArg(args)
	segs, unparsed := guard.SplitShellSegmentsDetailed(cmd)
	if cmd == "" || unparsed || len(segs) == 0 || guard.HasShellExpansionOutsideSingleQuotes(cmd) || hasWatchdogShellVarOutsideSingleQuotes(cmd) {
		return false
	}
	if !allWatchdogSegmentsExempt(segs) {
		return false
	}
	if strings.Contains(cmd, "\\\r\n") {
		lfSegs, lfUnparsed := guard.SplitShellSegmentsPOSIXLF(cmd)
		if lfUnparsed || len(lfSegs) == 0 || !allWatchdogSegmentsExempt(lfSegs) {
			return false
		}
	}
	return true
}

func allWatchdogSegmentsExempt(segs []guard.ShellSegment) bool {
	for _, seg := range segs {
		if !isExemptWatchdogSegment(seg.Text) {
			return false
		}
	}
	return true
}

func isExemptWatchdogSegment(segText string) bool {
	if guard.HasUnquotedFileRedirect(segText) {
		return false
	}
	toks, ok := readledger.TokenizeShellSegmentChecked(segText)
	if !ok || len(toks) == 0 {
		return false
	}
	switch toks[0] {
	case "git":
		return guard.IsExemptWatchdogGitCmd(toks[1:])
	case "fyr":
		return isExemptFyrRecoveryCmd(toks[1:])
	default:
		return false
	}
}

func isExemptFyrRecoveryCmd(args []string) bool {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			return false
		}
		if !strings.HasPrefix(a, "-") {
			return a == "git-check" || a == "check-intent" || a == "checkpoint"
		}
		if slices.Contains([]string{"--home", "--repo", "--dir", "-C"}, a) && i+1 < len(args) {
			i++
		}
	}
	return false
}

func hasWatchdogShellVarOutsideSingleQuotes(cmd string) bool {
	prevLogical := byte(0)
	for i, q := 0, byte(0); i < len(cmd); i++ {
		if q != 0 {
			var hasVar bool
			if i, q, prevLogical, hasVar = stepWatchdogShellVarQuoted(cmd, i, q, prevLogical); hasVar {
				return true
			}
			continue
		}
		var hasVar bool
		if i, q, prevLogical, hasVar = stepWatchdogShellVarUnquoted(cmd, i, prevLogical); hasVar {
			return true
		}
	}
	return false
}

func stepWatchdogShellVarQuoted(cmd string, i int, q, prevLogical byte) (int, byte, byte, bool) {
	if q == '"' && cmd[i] == '$' {
		if j := readledger.SkipLineContinuations(cmd, i+1); j < len(cmd) && isWatchdogShellVarStart(cmd[j]) {
			return i, q, prevLogical, true
		}
	}
	i, q = readledger.AdvanceShellQuote(cmd, i, q)
	if q == 0 {
		prevLogical = 1
	}
	return i, q, prevLogical, false
}

func stepWatchdogShellVarUnquoted(cmd string, i int, prevLogical byte) (int, byte, byte, bool) {
	switch ch := cmd[i]; ch {
	case '\\':
		return stepWatchdogBackslash(cmd, i, prevLogical)
	case '$':
		return stepWatchdogDollar(cmd, i)
	case '\'', '"':
		return i, ch, 1, false
	case '\r':
		if i+1 < len(cmd) && cmd[i+1] == '\n' {
			return i, 0, ' ', false
		}
		return i, 0, ch, false
	case '#':
		if prevLogical == 0 || strings.ContainsRune(" \t\n;|&(", rune(prevLogical)) {
			return readledger.SkipLineComment(cmd, i), 0, 1, false
		}
		return i, 0, ch, false
	default:
		return i, 0, ch, false
	}
}

func stepWatchdogBackslash(cmd string, i int, prevLogical byte) (int, byte, byte, bool) {
	if next, ok := readledger.SkipLineContinuation(cmd, i); ok {
		return next, 0, prevLogical, false
	}
	return min(i+1, len(cmd)-1), 0, 1, false
}

func stepWatchdogDollar(cmd string, i int) (int, byte, byte, bool) {
	j := readledger.SkipLineContinuations(cmd, i+1)
	if j < len(cmd) && cmd[j] == '\'' {
		return j, '$', 1, false
	}
	return i, 0, '$', j < len(cmd) && isWatchdogShellVarStart(cmd[j])
}

func isWatchdogShellVarStart(c byte) bool {
	return (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || strings.ContainsRune("_{([@*#?-$!", rune(c))
}
