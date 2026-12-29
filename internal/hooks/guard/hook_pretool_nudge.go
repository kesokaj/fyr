package guard

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"github.com/kesokaj/fyr/internal/readledger"
	"github.com/kesokaj/fyr/internal/redact"
	"github.com/kesokaj/fyr/internal/trail"
)

const (
	grepGuardRule1MaxBytes  = 1500
	grepGuardRule2MaxBytes  = 1200
	grepGuardMaxLocations   = 5
	grepGuardMaxCallers     = 5
	grepGuardMaxSnippetDefs = 2
	grepGuardMaxSnippetLine = 40
	grepGuardMaxFTSHits     = 3
)

// NudgeInput carries the hook tool-call fields evaluated for [GREP_GUARD].
type NudgeInput struct {
	Home           string
	Dir            string
	ConversationID string
	ToolName       string
	ToolArgs       map[string]any
}

// NudgeDeps supplies disable-check, DB, sentinel, redaction, and writer callbacks for [GREP_GUARD].
type NudgeDeps struct {
	HooksDisabled     func(home, dir string) bool
	NormalizeToolName func(raw string) string
	OpenLedgerDB      func(root string) (*sql.DB, func(), error)
	MarkSentinelOnce  func(db *sql.DB, convID string, genID, turnNum int, key string) bool
	WriteDecision     func(out io.Writer, decision, reason string) error
	Redact            func(string) string
	Printable         func(string) string
}

type grepGuardRequest struct {
	tool, pattern, workDir                         string
	targets, globs                                 []string
	isToolSearch, recursive, dashDash, fixedString bool
}

type grepGuardSymbolDef struct {
	path, oid, sig     string
	startLine, endLine int
}

type grepGuardCaller struct {
	path, fromSym string
	line          int
}

type grepGuardFTSHit struct {
	path, snippet string
	line          int
}

// HandlePreToolGrepNudgeCtx handles grep_search PreToolUse calls via [GREP_GUARD] (SPEC-fyr-ast-retrieval § 3).
func HandlePreToolGrepNudgeCtx(ctx context.Context, in NudgeInput, wdDB *sql.DB, wdRoot string, deps NudgeDeps, out io.Writer) error {
	if deps.WriteDecision == nil {
		return errors.New("[GREP_GUARD] grep_search guard misconfigured: missing WriteDecision callback")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil || (deps.HooksDisabled != nil && deps.HooksDisabled(in.Home, in.Dir)) {
		return deps.WriteDecision(out, "allow", "")
	}
	pattern := ExtractStringArg(in.ToolArgs, "Query", "query", "Pattern", "pattern", "Regex", "regex")
	var targets, globs []string
	if p := ExtractStringArg(in.ToolArgs, "SearchPath", "searchPath", "search_path", "Path", "path", "Dir", "dir", "Glob", "glob"); p != "" {
		targets = append(targets, p)
	}
	globs = append(globs, ExtractStringSliceArg(in.ToolArgs, "Includes", "includes", "Include", "include")...)
	if inc := ExtractStringArg(in.ToolArgs, "Includes", "includes", "Include", "include"); inc != "" {
		globs = append(globs, inc)
	}
	toolLabel := "grep_search"
	if deps.NormalizeToolName != nil {
		if lbl := deps.NormalizeToolName(in.ToolName); lbl != "" {
			toolLabel = lbl
		}
	}
	dec, reason, _ := evaluateGrepGuardCtx(ctx, in, wdDB, wdRoot, deps, grepGuardRequest{tool: toolLabel, pattern: pattern, targets: targets, globs: globs, isToolSearch: true}, false)
	return deps.WriteDecision(out, dec, reason)
}

// CheckBashGrepGuardCtx evaluates bash grep/rg/egrep/fgrep (and repo-wide git grep per O2)
// ahead of enforceBashFileReads so code grep calls receive [GREP_GUARD] instead of [CLAMPED].
// Returns decision ("deny" | "allow"), reason (redacted and printable), and matched bool.
func CheckBashGrepGuardCtx(ctx context.Context, in NudgeInput, wdDB *sql.DB, wdRoot string, deps NudgeDeps, cmd string) (decision, reason string, matched bool) {
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil || strings.TrimSpace(cmd) == "" {
		return "allow", "", false
	}
	reqs := extractBashGrepInvocations(cmd)
	if len(reqs) == 0 {
		return "allow", "", false
	}
	for i, req := range reqs {
		if ctx.Err() != nil {
			return "allow", "", true
		}
		effIn, effDB, effRoot := grepGuardScopeForWorkDir(in, wdDB, wdRoot, req.workDir)
		if dec, why, isRule2 := evaluateGrepGuardCtx(ctx, effIn, effDB, effRoot, deps, req, false); dec == "deny" {
			if isRule2 {
				grepGuardMarkRestRule2Ctx(ctx, in, wdDB, wdRoot, deps, reqs[i+1:])
			}
			return "deny", why, true
		}
	}
	return "allow", "", true
}

func grepGuardMarkRestRule2Ctx(ctx context.Context, in NudgeInput, wdDB *sql.DB, wdRoot string, deps NudgeDeps, rest []grepGuardRequest) {
	for _, rem := range rest {
		if ctx.Err() != nil {
			return
		}
		rIn, rDB, rRoot := grepGuardScopeForWorkDir(in, wdDB, wdRoot, rem.workDir)
		evaluateGrepGuardCtx(ctx, rIn, rDB, rRoot, deps, rem, true)
	}
}

func grepGuardScopeForWorkDir(in NudgeInput, wdDB *sql.DB, wdRoot, workDir string) (NudgeInput, *sql.DB, string) {
	if workDir == "" {
		return in, wdDB, wdRoot
	}
	in.Dir = grepGuardJoinDir(in.Dir, workDir)
	if wdRoot != "" {
		if root, _, ok := FindGitRootFast(in.Dir); ok && SameAutoInitPath(root, wdRoot) {
			return in, wdDB, wdRoot
		}
	}
	return in, nil, ""
}

func evaluateGrepGuardCtx(ctx context.Context, in NudgeInput, wdDB *sql.DB, wdRoot string, deps NudgeDeps, req grepGuardRequest, markOnly bool) (string, string, bool) {
	if ctx.Err() != nil || strings.TrimSpace(req.pattern) == "" || grepGuardIsSingleFileGitGrep(in.Dir, req) {
		return "allow", "", false
	}
	root := grepGuardResolveActiveRoot(in, wdRoot, deps, req)
	if root == "" {
		return "allow", "", false
	}
	db, cleanup := openIndexedNudgeDB(root, wdDB, wdRoot, deps.OpenLedgerDB)
	if db == nil {
		return "allow", "", false
	}
	if cleanup != nil {
		defer cleanup()
	}
	if !grepGuardHasIndexedSymbolsCtx(ctx, db) {
		return "allow", "", false
	}
	if !markOnly {
		if sym := extractCodeSymbolQuery(req.pattern); sym != "" {
			if reason, ok := grepGuardEvalRule1Ctx(ctx, db, deps, req.tool, sym); ok {
				return "deny", reason, false
			}
		}
	}
	if reason, ok := grepGuardEvalRule2Ctx(ctx, db, root, in, deps, req, markOnly); ok {
		return "deny", reason, true
	}
	return "allow", "", false
}

func grepGuardResolveActiveRoot(in NudgeInput, wdRoot string, deps NudgeDeps, req grepGuardRequest) string {
	root := resolveSearchNudgeRoot(in.Dir, wdRoot, append(slices.Clone(req.targets), req.globs...))
	if root == "" || (deps.HooksDisabled != nil && deps.HooksDisabled(in.Home, root)) {
		return ""
	}
	if isNonCodeSearchScope(root, root, req.globs) || isNonCodeSearchScope(root, in.Dir, req.targets) {
		return ""
	}
	return root
}

func grepGuardHasIndexedSymbolsCtx(ctx context.Context, db *sql.DB) bool {
	var hasAny int
	return db.QueryRowContext(ctx, `SELECT 1 FROM symbols LIMIT 1`).Scan(&hasAny) == nil && hasAny == 1 && ctx.Err() == nil
}

func resolveSearchNudgeRoot(dir, wdRoot string, paths []string) string {
	if dir != "" {
		if root, _, ok := FindGitRootFast(dir); ok && IsRegularFileFast(ProjectDB(root)) {
			return root
		}
	}
	if wdRoot != "" && IsRegularFileFast(ProjectDB(wdRoot)) {
		return wdRoot
	}
	for _, p := range paths {
		if filepath.IsAbs(p) {
			if root, _, ok := FindGitRootFast(ExistingAncestorDir(p)); ok && IsRegularFileFast(ProjectDB(root)) {
				return root
			}
		}
	}
	return ""
}

func openIndexedNudgeDB(root string, wdDB *sql.DB, wdRoot string, openLedgerDB func(root string) (*sql.DB, func(), error)) (*sql.DB, func()) {
	if wdDB != nil && wdRoot != "" && SameAutoInitPath(root, wdRoot) {
		return wdDB, nil
	}
	if openLedgerDB == nil || !IsRegularFileFast(ProjectDB(root)) || trail.CheckScratchNoSymlinks(root) != nil {
		return nil, nil
	}
	if db, cleanup, err := openLedgerDB(root); err == nil && db != nil {
		return db, cleanup
	}
	return nil, nil
}

func extractBashGrepQuery(cmd string) (string, string, []string, bool) {
	if reqs := extractBashGrepInvocations(cmd); len(reqs) > 0 {
		return reqs[0].tool, reqs[0].pattern, append(slices.Clone(reqs[0].targets), reqs[0].globs...), true
	}
	return "", "", nil, false
}

func extractBashGrepInvocations(cmd string) []grepGuardRequest {
	var out []grepGuardRequest
	for _, seg := range SplitShellSegmentsWithSep(cmd) {
		if seg.PrevSep == "|" || seg.PrevSep == "|&" {
			continue
		}
		cleaned, _, _, unparsed := stripRawSegmentRedirectsMode(seg.Text, true)
		if unparsed && strings.TrimSpace(cleaned) == "" {
			cleaned = seg.Text
		}
		cmdTok, rest := UnwrapSegmentCommand(TokenizeShellSegment(cleaned))
		if req, ok := parseBashGrepSegment(cmdTok, rest); ok {
			out = append(out, req)
		}
	}
	return out
}

func parseBashGrepSegment(cmdTok string, rest []string) (grepGuardRequest, bool) {
	switch cmdTok {
	case "grep", "rg", "egrep", "fgrep":
		return parseGrepCommandRequest(cmdTok, rest)
	case "git":
		return parseGitGrepRequest(rest)
	}
	return grepGuardRequest{}, false
}

var grepValFlags = []string{"--type", "--type-not", "--max-count", "--context", "--after-context", "--before-context", "--threads", "--color", "--colors", "--sort", "--engine", "--exclude", "--exclude-dir", "--exclude-from", "--label", "--binary-files", "--devices"}

var grepShortValRunes = map[string]string{"grep": "ABCmdD", "egrep": "ABCmdD", "fgrep": "ABCmdD", "rg": "ABCmgtTjrd", "git grep": "ABCmO"}

func parseGrepCommandRequest(tool string, args []string) (grepGuardRequest, bool) {
	req := grepGuardRequest{tool: tool}
	for i := 0; i < len(args); i++ {
		if args[i] == "--" {
			appendGrepPositionals(args[i+1:], &req.pattern, &req.targets)
			return req, req.pattern != ""
		}
		next, handled, abort := stepGrepFlagArg(tool, args, i, &req)
		if abort {
			return grepGuardRequest{}, false
		}
		if handled {
			i = next
			continue
		}
		appendGrepPositional(args[i], &req.pattern, &req.targets)
	}
	return req, req.pattern != ""
}

func appendGrepPositionals(items []string, pat *string, paths *[]string) {
	for _, rem := range items {
		appendGrepPositional(rem, pat, paths)
	}
}

func appendGrepPositional(tok string, pat *string, paths *[]string) {
	if *pat == "" {
		*pat = tok
	} else {
		*paths = append(*paths, tok)
	}
}

func stepGrepFlagArg(tool string, args []string, i int, req *grepGuardRequest) (int, bool, bool) {
	a := args[i]
	switch {
	case a == "-f" || a == "--file" || strings.HasPrefix(a, "--file="):
		return i, true, true
	case a == "-e" || a == "--regexp":
		return grepGuardConsumePatternArg(args, i, &req.pattern)
	case strings.HasPrefix(a, "--regexp="):
		if req.pattern == "" {
			req.pattern = strings.TrimPrefix(a, "--regexp=")
		}
		return i, true, false
	case strings.HasPrefix(a, "--include=") || strings.HasPrefix(a, "--glob="):
		_, v, _ := strings.Cut(a, "=")
		req.globs = append(req.globs, v)
		return i, true, false
	case (a == "--glob" || a == "--include") && i+1 < len(args):
		req.globs = append(req.globs, args[i+1])
		return i + 1, true, false
	case a == "--directories" && i+1 < len(args):
		req.recursive = req.recursive || (tool != "rg" && args[i+1] == "recurse")
		return i + 1, true, false
	case (tool == "rg" && a == "--replace" || slices.Contains(grepValFlags, a)) && i+1 < len(args):
		return i + 1, true, false
	case strings.HasPrefix(a, "-") && a != "-":
		grepGuardApplyFixedStringFlag(tool, a, &req.fixedString)
		return grepGuardStepShortCluster(tool, args, i, req)
	default:
		return i, false, false
	}
}

func grepGuardConsumePatternArg(args []string, i int, pat *string) (int, bool, bool) {
	if i+1 >= len(args) {
		return i, true, true
	}
	if *pat == "" {
		*pat = args[i+1]
	}
	return i + 1, true, false
}

func grepGuardApplyFixedStringFlag(tool, a string, fixed *bool) {
	if (tool != "grep" && tool != "git grep") || len(a) < 2 || a[0] != '-' {
		return
	}
	if a[1] == '-' {
		switch a {
		case "--fixed-strings":
			*fixed = true
		case "--no-fixed-strings", "--extended-regexp", "--basic-regexp", "--perl-regexp":
			*fixed = false
		}
		return
	}
	for _, r := range a[1:] {
		if r == 'e' || r == 'f' || strings.ContainsRune(grepShortValRunes[tool], r) {
			return
		}
		if r == 'F' {
			*fixed = true
		} else if r == 'E' || r == 'G' || r == 'P' {
			*fixed = false
		}
	}
}

func grepGuardStepShortCluster(tool string, args []string, i int, req *grepGuardRequest) (int, bool, bool) {
	a := args[i]
	if strings.HasPrefix(a, "--") {
		if tool != "rg" && tool != "git grep" && (a == "--recursive" || a == "--dereference-recursive" || a == "--directories=recurse") {
			req.recursive = true
		}
		return i, true, false
	}
	if len(a) < 2 {
		return i, true, false
	}
	cluster := a[1:]
	for idx, r := range cluster {
		switch {
		case r == 'f':
			return i, true, true
		case r == 'e':
			if rest := cluster[idx+1:]; rest == "" {
				return grepGuardConsumePatternArg(args, i, &req.pattern)
			} else if req.pattern == "" {
				req.pattern = rest
			}
			return i, true, false
		case strings.ContainsRune(grepShortValRunes[tool], r):
			return grepGuardConsumeShortVal(tool, r, cluster[idx+1:], args, i, req)
		case tool != "rg" && tool != "git grep" && (r == 'r' || r == 'R'):
			req.recursive = true
		}
	}
	return i, true, false
}

func grepGuardConsumeShortVal(tool string, r rune, rest string, args []string, i int, req *grepGuardRequest) (int, bool, bool) {
	val := rest
	if val == "" && i+1 < len(args) {
		val, i = args[i+1], i+1
	}
	if tool == "rg" && r == 'g' && val != "" {
		req.globs = append(req.globs, val)
	} else if r == 'd' && val == "recurse" && tool != "rg" && tool != "git grep" {
		req.recursive = true
	}
	return i, true, false
}

var gitGrepValFlags = []string{"--max-count", "--max-depth", "--threads", "--context", "--after-context", "--before-context", "--open-files-in-pager", "--parent-basename"}

func parseGitGrepRequest(args []string) (grepGuardRequest, bool) {
	sub, subIdx, subArgs := skipGitGlobalFlagsIdx(args, true)
	if sub != "grep" {
		return grepGuardRequest{}, false
	}
	req := grepGuardRequest{tool: "git grep", workDir: grepGuardExtractGitCDir(args[:subIdx])}
	for i := 0; i < len(subArgs); i++ {
		if subArgs[i] == "--" {
			if req.pattern != "" {
				req.targets, req.dashDash = slices.Clone(subArgs[i+1:]), true
			} else {
				appendGrepPositionals(subArgs[i+1:], &req.pattern, &req.targets)
			}
			return req, req.pattern != ""
		}
		next, handled, abort := stepGitGrepFlagArg(subArgs, i, &req)
		if abort {
			return grepGuardRequest{}, false
		}
		if handled {
			i = next
			continue
		}
		appendGrepPositional(subArgs[i], &req.pattern, &req.targets)
	}
	return req, req.pattern != ""
}

func stepGitGrepFlagArg(args []string, i int, req *grepGuardRequest) (int, bool, bool) {
	a := args[i]
	switch {
	case a == "--file" || strings.HasPrefix(a, "--file="):
		return i, true, true
	case slices.Contains(gitGrepValFlags, a) && i+1 < len(args):
		return i + 1, true, false
	case strings.HasPrefix(a, "-") && a != "-":
		grepGuardApplyFixedStringFlag("git grep", a, &req.fixedString)
		return grepGuardStepShortCluster("git grep", args, i, req)
	default:
		return i, false, false
	}
}

func grepGuardExtractGitCDir(globalArgs []string) string {
	dir := ""
	for i := 0; i < len(globalArgs); i++ {
		if a := globalArgs[i]; a == "-C" && i+1 < len(globalArgs) {
			dir, i = grepGuardJoinDir(dir, globalArgs[i+1]), i+1
		} else if strings.HasPrefix(a, "-C") && len(a) > 2 {
			dir = grepGuardJoinDir(dir, a[2:])
		}
	}
	return dir
}

func grepGuardEvalRule1Ctx(ctx context.Context, db *sql.DB, deps NudgeDeps, tool, sym string) (string, bool) {
	defs := grepGuardQuerySymbolDefsCtx(ctx, db, sym)
	if len(defs) == 0 || ctx.Err() != nil {
		return "", false
	}
	if callers, snippet := grepGuardQuerySymbolCallersCtx(ctx, db, sym), ""; ctx.Err() == nil {
		if snippet = grepGuardBuildRule1SnippetCtx(ctx, db, deps, defs); ctx.Err() == nil {
			return grepGuardFormatRule1(deps, tool, sym, defs, callers, snippet), true
		}
	}
	return "", false
}

func grepGuardQuerySymbolDefsCtx(ctx context.Context, db *sql.DB, sym string) []grepGuardSymbolDef {
	q := `SELECT DISTINCT f.path, sy.oid, sy.start_line, sy.end_line, sy.sig FROM symbols sy JOIN files f ON f.oid = sy.oid WHERE sy.name = ? ORDER BY f.path, sy.start_line LIMIT ?`
	args := []any{sym, grepGuardMaxLocations}
	if before, after, hasDot := strings.Cut(sym, "."); hasDot && before != "" && after != "" {
		q = `SELECT DISTINCT f.path, sy.oid, sy.start_line, sy.end_line, sy.sig FROM symbols sy JOIN files f ON f.oid = sy.oid WHERE ((sy.recv = ? OR sy.recv = ?) AND sy.name = ?) OR (sy.pkg = ? AND sy.name = ?) ORDER BY f.path, sy.start_line LIMIT ?`
		args = []any{before, "*" + before, after, before, after, grepGuardMaxLocations}
	}
	rows, err := db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var defs []grepGuardSymbolDef
	for rows.Next() {
		var d grepGuardSymbolDef
		if rows.Scan(&d.path, &d.oid, &d.startLine, &d.endLine, &d.sig) == nil {
			defs = append(defs, d)
		}
	}
	return defs
}

func grepGuardQuerySymbolCallersCtx(ctx context.Context, db *sql.DB, sym string) []grepGuardCaller {
	lookup := sym
	if _, after, ok := strings.Cut(sym, "."); ok && after != "" {
		lookup = after
	}
	rows, err := db.QueryContext(ctx, `SELECT f.path, r.line, r.from_sym FROM sym_refs r JOIN files f ON f.oid = r.oid WHERE (r.to_name = ? OR r.to_name = ?) AND r.kind != 'doc_ref' GROUP BY f.path, r.line, r.from_sym ORDER BY MAX(r.weight) DESC, f.path, r.line LIMIT ?`, sym, lookup, grepGuardMaxCallers)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []grepGuardCaller
	for rows.Next() {
		var c grepGuardCaller
		if rows.Scan(&c.path, &c.line, &c.fromSym) == nil {
			out = append(out, c)
		}
	}
	return out
}

func grepGuardBuildRule1SnippetCtx(ctx context.Context, db *sql.DB, deps NudgeDeps, defs []grepGuardSymbolDef) string {
	if len(defs) < 1 || len(defs) > grepGuardMaxSnippetDefs {
		return ""
	}
	totalLines := 0
	for _, d := range defs {
		if totalLines += max(1, d.endLine-d.startLine+1); totalLines > grepGuardMaxSnippetLine {
			return ""
		}
	}
	var lines []string
	for _, d := range defs {
		got := grepGuardReadChunkLinesCtx(ctx, db, deps, d.oid, d.startLine, d.endLine)
		if len(got) > 0 && len(defs) > 1 {
			lines = append(lines, "  // "+grepGuardScrubSingle(deps, d.path))
		}
		lines = append(lines, got...)
	}
	if len(lines) == 0 {
		return ""
	}
	return "Snippet:\n" + strings.Join(lines, "\n")
}

func grepGuardReadChunkLinesCtx(ctx context.Context, db *sql.DB, deps NudgeDeps, oid string, startLine, endLine int) []string {
	if oid == "" || startLine < 1 || endLine < startLine || ctx.Err() != nil {
		return nil
	}
	rows, err := db.QueryContext(ctx, `SELECT line, body FROM chunks WHERE oid = ? AND line <= ? AND line >= COALESCE((SELECT MAX(line) FROM chunks WHERE oid = ? AND line <= ?), 1) ORDER BY line ASC`, oid, endLine, oid, startLine)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var cLine int
		var body string
		if rows.Scan(&cLine, &body) == nil {
			grepGuardExtractScrubbedLines(deps, cLine, body, startLine, endLine, &out)
		}
	}
	return out
}

func grepGuardExtractScrubbedLines(deps NudgeDeps, chunkStart int, rawBody string, startLine, endLine int, out *[]string) {
	redLines := strings.Split(grepGuardRedact(deps, rawBody), "\n")
	if len(redLines) != len(strings.Split(rawBody, "\n")) {
		*out = append(*out, fmt.Sprintf("  %d: %s", startLine, grepGuardScrubSingle(deps, "[redacted by fyr]")))
		return
	}
	for i, rl := range redLines {
		if ln := chunkStart + i; ln >= startLine && ln <= endLine {
			*out = append(*out, fmt.Sprintf("  %d: %s", ln, grepGuardPrintable(deps, strings.ReplaceAll(strings.TrimSuffix(rl, "\r"), "\t", "  "))))
		}
	}
}

func grepGuardFormatRule1(deps NudgeDeps, tool, sym string, defs []grepGuardSymbolDef, callers []grepGuardCaller, snippet string) string {
	safeSym, safeTool := grepGuardScrubSingle(deps, sym), grepGuardScrubSingle(deps, tool)
	var sb strings.Builder
	fmt.Fprintf(&sb, "[GREP_GUARD] %s is indexed in AST; use `fyr ast --slice %s` or `fyr ast --affected %s` instead of %s.\nLocations:", safeSym, safeSym, safeSym, safeTool)
	for _, d := range defs {
		line := fmt.Sprintf("\n  %s:%d-%d", grepGuardScrubSingle(deps, d.path), d.startLine, d.endLine)
		if sig := trail.TruncateUTF8(grepGuardScrubSingle(deps, d.sig), 140); sig != "" {
			line += "  " + sig
		}
		if sb.Len()+len(line) > grepGuardRule1MaxBytes {
			break
		}
		sb.WriteString(line)
	}
	grepGuardAppendCallers(&sb, deps, callers, grepGuardRule1MaxBytes)
	if snippet != "" && sb.Len()+1+len(snippet) <= grepGuardRule1MaxBytes {
		sb.WriteString("\n" + snippet)
	}
	return trail.TruncateUTF8(sb.String(), grepGuardRule1MaxBytes)
}

func grepGuardAppendCallers(sb *strings.Builder, deps NudgeDeps, callers []grepGuardCaller, capBytes int) {
	wroteHeader := false
	for _, c := range callers {
		entry := fmt.Sprintf("\n  %s:%d", grepGuardScrubSingle(deps, c.path), c.line)
		if from := grepGuardScrubSingle(deps, c.fromSym); from != "" {
			entry += " (" + from + ")"
		}
		if !wroteHeader {
			entry = "\nCallers:" + entry
		}
		if sb.Len()+len(entry) > capBytes {
			break
		}
		sb.WriteString(entry)
		wroteHeader = true
	}
}

func grepGuardEvalRule2Ctx(ctx context.Context, db *sql.DB, root string, in NudgeInput, deps NudgeDeps, req grepGuardRequest, markOnly bool) (string, bool) {
	if req.fixedString || len(strings.TrimSpace(req.pattern)) < 3 || !grepGuardIsBroadCodeScope(in.Dir, req) || deps.MarkSentinelOnce == nil || ctx.Err() != nil {
		return "", false
	}
	normScope := grepGuardNormalizeScope(root, in.Dir, req.targets, req.globs)
	convID := readledger.NormalizeConvID(in.ConversationID)
	genID, turnNum := readledger.CurrentGeneration(db, convID)
	sum := sha256.Sum256([]byte(req.pattern + "\x00" + normScope))
	marked := deps.MarkSentinelOnce(db, convID, genID, turnNum, "__grep_guard__:"+hex.EncodeToString(sum[:6]))
	if markOnly || !marked {
		return "", false
	}
	hits := grepGuardQueryFTSHitsCtx(ctx, db, deps, req.pattern, root, in.Dir, req.targets)
	if ctx.Err() != nil {
		return "", false
	}
	return grepGuardFormatRule2(deps, req.tool, hits), true
}

func grepGuardQueryFTSHitsCtx(ctx context.Context, db *sql.DB, deps NudgeDeps, pattern, root, dir string, targets []string) []grepGuardFTSHit {
	words := grepGuardFTSWords(pattern)
	if len(words) == 0 || ctx.Err() != nil {
		return nil
	}
	dirPrefix := grepGuardDirFilterPrefix(root, dir, targets)
	quoted := make([]string, len(words))
	for i, w := range words {
		quoted[i] = `"` + strings.ReplaceAll(w, `"`, `""`) + `"`
	}
	if len(quoted) >= 2 {
		if hits := grepGuardRunFTSPassCtx(ctx, db, deps, strings.Join(quoted, " AND "), words, root, dirPrefix); len(hits) > 0 {
			return hits
		}
	}
	return grepGuardRunFTSPassCtx(ctx, db, deps, strings.Join(quoted, " OR "), words, root, dirPrefix)
}

func grepGuardRunFTSPassCtx(ctx context.Context, db *sql.DB, deps NudgeDeps, matchExpr string, words []string, root, dirPrefix string) []grepGuardFTSHit {
	if matchExpr == "" || ctx.Err() != nil {
		return nil
	}
	rows, err := db.QueryContext(ctx, `WITH m AS MATERIALIZED (SELECT rowid AS id, bm25(chunks_fts, 2.0, 1.0, 0.8) AS score FROM chunks_fts WHERE chunks_fts MATCH ? ORDER BY score LIMIT 64) SELECT f.path, c.line, c.body FROM m JOIN chunks c ON c.id = m.id JOIN files f ON f.oid = c.oid WHERE (? = '' OR substr(f.path, 1, length(?)) = ?) ORDER BY m.score, f.path, c.line LIMIT 12`, matchExpr, dirPrefix, dirPrefix, dirPrefix)
	if err != nil {
		return nil
	}
	defer rows.Close()
	hits, seen := []grepGuardFTSHit(nil), map[string]bool{}
	var fPath, body string
	var cLine int
	for rows.Next() && len(hits) < grepGuardMaxFTSHits {
		if rows.Scan(&fPath, &cLine, &body) != nil || isNonCodePathTarget(root, "", fPath, grepGuardNonCodeExts) {
			continue
		}
		lineNo, snip := grepGuardBestChunkLine(deps, cLine, body, words)
		if dedupKey := fmt.Sprintf("%s:%d", fPath, lineNo); snip != "" && !seen[dedupKey] {
			seen[dedupKey] = true
			hits = append(hits, grepGuardFTSHit{path: fPath, line: lineNo, snippet: snip})
		}
	}
	return hits
}

func grepGuardBestChunkLine(deps NudgeDeps, chunkStart int, rawBody string, words []string) (int, string) {
	redLines := strings.Split(grepGuardRedact(deps, rawBody), "\n")
	if len(redLines) != len(strings.Split(rawBody, "\n")) {
		return chunkStart, grepGuardScrubSingle(deps, strings.TrimSpace(redLines[0]))
	}
	firstIdx := -1
	for i, rl := range redLines {
		trimmed := strings.TrimSpace(rl)
		if trimmed == "" {
			continue
		}
		if firstIdx < 0 {
			firstIdx = i
		}
		if low := strings.ToLower(trimmed); slices.ContainsFunc(words, func(w string) bool { return strings.Contains(low, strings.ToLower(w)) }) {
			return chunkStart + i, grepGuardScrubSingle(deps, trimmed)
		}
	}
	if firstIdx < 0 {
		return chunkStart, ""
	}
	return chunkStart + firstIdx, grepGuardScrubSingle(deps, strings.TrimSpace(redLines[firstIdx]))
}

func grepGuardFormatRule2(deps NudgeDeps, tool string, hits []grepGuardFTSHit) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "[GREP_GUARD] broad code %s blocked (one-shot); top search.db hits below — use `fyr search <words>` or `fyr ast --slice <query>`, or retry for exact literal/regex scan:", grepGuardScrubSingle(deps, tool))
	for _, h := range hits {
		line := fmt.Sprintf("\n  %s:%d  %s", grepGuardScrubSingle(deps, h.path), h.line, trail.TruncateUTF8(h.snippet, 160))
		if sb.Len()+len(line) > grepGuardRule2MaxBytes {
			break
		}
		sb.WriteString(line)
	}
	return trail.TruncateUTF8(sb.String(), grepGuardRule2MaxBytes)
}

func grepGuardFTSWords(pattern string) []string {
	parts := strings.FieldsFunc(pattern, func(r rune) bool { return r != '_' && !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	out, seen := []string(nil), map[string]bool{}
	for _, p := range parts {
		if low := strings.ToLower(p); len(p) >= 2 && !seen[low] {
			seen[low] = true
			out = append(out, p)
			if len(out) >= 6 {
				break
			}
		}
	}
	return out
}

func grepGuardDirFilterPrefix(root, dir string, targets []string) string {
	if len(targets) == 1 && !strings.ContainsAny(strings.TrimSpace(targets[0]), "*?[") {
		if rel, inside := relPathWithinRoot(root, dir, targets[0]); inside && rel != "" && rel != "." {
			return strings.TrimSuffix(rel, "/") + "/"
		}
	}
	return ""
}

func grepGuardNormalizeScope(root, dir string, targets, globs []string) string {
	var parts, cleanGlobs []string
	for _, t := range targets {
		if rel, inside := relPathWithinRoot(root, dir, t); inside && rel != "" {
			parts = append(parts, rel)
		} else if clean := filepath.ToSlash(filepath.Clean(strings.TrimSpace(t))); clean != "" {
			parts = append(parts, clean)
		}
	}
	if len(parts) == 0 {
		parts = []string{"."}
	}
	for _, g := range globs {
		if cg := strings.TrimSpace(g); cg != "" {
			cleanGlobs = append(cleanGlobs, cg)
		}
	}
	slices.Sort(parts)
	slices.Sort(cleanGlobs)
	if len(cleanGlobs) == 0 {
		return strings.Join(parts, ",")
	}
	return strings.Join(parts, ",") + "\x01" + strings.Join(cleanGlobs, ",")
}

func grepGuardRedact(deps NudgeDeps, s string) string {
	if deps.Redact != nil {
		return deps.Redact(s)
	}
	return redact.Redact(s)
}

func grepGuardPrintable(deps NudgeDeps, s string) string {
	if deps.Printable != nil {
		return deps.Printable(s)
	}
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) || unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r) || unicode.Is(unicode.Cf, r) || unicode.Is(unicode.Variation_Selector, r) || unicode.Is(unicode.Other_Default_Ignorable_Code_Point, r) {
			return '?'
		}
		return r
	}, s)
}

func grepGuardScrubSingle(deps NudgeDeps, s string) string {
	return grepGuardPrintable(deps, strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ", "\t", "  ").Replace(grepGuardRedact(deps, s)))
}

func grepGuardJoinDir(baseDir, p string) string {
	if t := strings.TrimSpace(p); t == "" || filepath.IsAbs(t) || baseDir == "" {
		return filepath.Clean(t)
	}
	return filepath.Clean(filepath.Join(baseDir, strings.TrimSpace(p)))
}

func grepGuardIsDirOrGlob(dir, p string) bool {
	t := strings.TrimSpace(p)
	if t == "" || t == "." || t == ".." || strings.HasSuffix(t, "/") || strings.HasSuffix(t, "\\") || strings.ContainsAny(t, "*?[") {
		return true
	}
	fi, err := os.Stat(grepGuardJoinDir(dir, t))
	return err == nil && fi.IsDir()
}

func grepGuardIsRegularFile(dir, p string) bool {
	if t := strings.TrimSpace(p); t != "" && !grepGuardIsDirOrGlob(dir, t) {
		fi, err := os.Stat(grepGuardJoinDir(dir, t))
		return err == nil && fi.Mode().IsRegular()
	}
	return false
}

func grepGuardIsSingleFileGitGrep(dir string, req grepGuardRequest) bool {
	return req.tool == "git grep" && len(req.targets) == 1 && !grepGuardIsDirOrGlob(dir, req.targets[0]) && (req.dashDash || grepGuardIsRegularFile(dir, req.targets[0]))
}

func grepGuardIsBroadCodeScope(dir string, req grepGuardRequest) bool {
	if len(req.targets) == 1 && grepGuardIsRegularFile(dir, req.targets[0]) {
		return false
	}
	if len(req.targets) == 0 {
		return req.isToolSearch || req.tool == "rg" || req.tool == "git grep" || req.recursive
	}
	if req.tool == "git grep" {
		return true
	}
	return slices.ContainsFunc(req.targets, func(t string) bool { return grepGuardIsDirOrGlob(dir, t) })
}

func extractCodeSymbolQuery(raw string) string {
	s := strings.TrimSpace(raw)
	for _, pair := range [][2]string{{"^", "$"}, {`\b`, `\b`}, {`\<`, `\>`}} {
		s = strings.TrimSuffix(strings.TrimPrefix(s, pair[0]), pair[1])
	}
	s = strings.TrimSpace(s)
	for _, pfx := range []string{"func ", `func\s+`, "type ", `type\s+`, "def ", `def\s+`, "class ", `class\s+`, "interface ", `interface\s+`, "struct ", `struct\s+`} {
		if strings.HasPrefix(s, pfx) {
			s = strings.TrimSpace(s[len(pfx):])
			break
		}
	}
	s = strings.TrimSuffix(s, "(")
	if len(s) < 4 || len(s) > 80 || strings.HasPrefix(s, ".") || strings.HasSuffix(s, ".") || strings.Contains(s, "..") {
		return ""
	}
	for i := 0; i < len(s); i++ {
		if c := s[i]; (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (c < '0' || c > '9') && c != '_' && c != '.' {
			return ""
		}
	}
	return s
}

var grepGuardNonCodeExts = []string{".log", ".txt", ".jsonl", ".csv", ".tsv", ".out", ".env", ".lock", ".sum", ".md", ".json", ".yaml", ".yml", ".toml", ".html", ".css", ".svg"}

func isNonCodeSearchScope(root, dir string, paths []string) bool {
	if len(paths) == 0 {
		return false
	}
	checked := 0
	for _, raw := range paths {
		p := filepath.ToSlash(strings.TrimSpace(raw))
		if p == "" || strings.HasPrefix(p, "!") {
			continue
		}
		checked++
		if !isNonCodePathTarget(root, dir, p, grepGuardNonCodeExts) {
			return false
		}
	}
	return checked > 0
}

func isNonCodePathTarget(root, dir, p string, nonCodeExts []string) bool {
	checkPath, outside := normalizeNonCodePathTarget(root, dir, p)
	if outside {
		return true
	}
	low := strings.ToLower(strings.TrimPrefix(checkPath, "./"))
	if wrapped := "/" + low + "/"; strings.Contains(wrapped, "/.agents/scratch/") || strings.Contains(wrapped, "/logs/") {
		return true
	}
	ext := strings.ToLower(filepath.Ext(low))
	return ext != "" && slices.Contains(nonCodeExts, ext)
}

func normalizeNonCodePathTarget(root, dir, p string) (string, bool) {
	clean := filepath.ToSlash(strings.TrimSpace(p))
	if clean == "" {
		return "", false
	}
	if filepath.IsAbs(clean) {
		rel, inside := relPathWithinRoot(root, dir, clean)
		return rel, !inside
	}
	if !strings.Contains(clean, "/") && strings.ContainsAny(clean, "*?[") {
		return clean, false
	}
	if root != "" {
		base := dir
		if base == "" {
			base = root
		}
		if _, baseInside := relPathWithinRoot(root, "", base); baseInside {
			rel, inside := relPathWithinRoot(root, base, clean)
			return rel, !inside
		}
	}
	return path.Clean(clean), false
}

func relPathWithinRoot(root, dir, p string) (string, bool) {
	cleanRoot, cleanP := strings.TrimSpace(root), strings.TrimSpace(p)
	if cleanRoot == "" || cleanP == "" {
		return "", false
	}
	base := strings.TrimSpace(dir)
	if base == "" {
		base = cleanRoot
	}
	canonRoot, canonPath := ResolveTargetWithAncestors("", cleanRoot), ResolveTargetWithAncestors(base, cleanP)
	if canonRoot == "" || canonPath == "" {
		return "", false
	}
	rel, err := filepath.Rel(filepath.FromSlash(canonRoot), filepath.FromSlash(canonPath))
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", false
	}
	return filepath.ToSlash(rel), true
}
