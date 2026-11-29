package guard

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/kesokaj/fyr/internal/harness"
	"github.com/kesokaj/fyr/internal/readledger"
	"github.com/kesokaj/fyr/internal/trail"
	"github.com/kesokaj/fyr/internal/vet"
)

// CoordinatorInput carries workspace and prompt fields needed by coordinator guards.
type CoordinatorInput struct {
	Home           string
	Dir            string
	ConversationID string
	WorkspacePaths []string
	Cwd            string
	LastUserInput  string
}

// IsRegularFileFast reports whether path exists as a non-symlink regular file.
func IsRegularFileFast(path string) bool {
	fi, err := os.Lstat(path)
	return err == nil && fi.Mode().IsRegular()
}

// IsCoordinatorOnlyMode reports whether repo-local or global coordinator-only marker files are present.
func IsCoordinatorOnlyMode(home, root string) bool {
	if root != "" && trail.CheckScratchNoSymlinks(root) == nil {
		if IsRegularFileFast(filepath.Join(root, ".agents", "scratch", "coordinator-only")) {
			return true
		}
	}
	if h := strings.TrimSpace(home); h != "" {
		stateDir := filepath.Join(h, harness.StateDir)
		if fi, err := os.Lstat(stateDir); err == nil && fi.Mode()&os.ModeSymlink == 0 && fi.IsDir() {
			if IsRegularFileFast(filepath.Join(stateDir, "coordinator-only")) {
				return true
			}
		}
	}
	return false
}

// ResolveExplicitHookDirs returns the resolved git root and first explicit workspace directory.
func ResolveExplicitHookDirs(in CoordinatorInput) (string, string) {
	firstDir := ""
	cands := append(append([]string{}, in.WorkspacePaths...), in.Cwd, in.Dir)
	for _, raw := range cands {
		p := strings.TrimSpace(raw)
		if p == "" {
			continue
		}
		if firstDir == "" {
			firstDir = p
		}
		if root, _, ok := FindGitRootFast(p); ok {
			return root, root
		}
	}
	return "", firstDir
}

func coordToggleMarkdownFence(trimmed, curClose string) (string, bool) {
	if curClose != "" {
		if strings.HasPrefix(trimmed, curClose) && strings.TrimLeft(trimmed, string(curClose[0])) == "" {
			return "", true
		}
		return curClose, false
	}
	if len(trimmed) < 3 || (trimmed[0] != '`' && trimmed[0] != '~') {
		return "", false
	}
	ch := trimmed[0]
	rest := strings.TrimLeft(trimmed, string(ch))
	n := len(trimmed) - len(rest)
	if n < 3 || (ch == '`' && strings.ContainsRune(rest, '`')) {
		return "", false
	}
	return strings.Repeat(string(ch), n), true
}

func coordIsUntrustedPromptBoundary(trimmed string) bool {
	return strings.EqualFold(trimmed, "[fyr_worker_capsule]") ||
		(strings.HasPrefix(trimmed, "=====") && strings.Contains(strings.ToLower(trimmed), " begin data "))
}

func coordCheckFenceOrStop(trimmed, mdClose string, hasHeader bool) (string, bool, bool) {
	if next, toggled := coordToggleMarkdownFence(trimmed, mdClose); toggled {
		return next, true, hasHeader && next != ""
	}
	if mdClose != "" {
		return mdClose, true, false
	}
	return mdClose, false, coordIsUntrustedPromptBoundary(trimmed)
}

func coordCleanWorkerHeaderToken(tok string) string {
	clean := strings.Trim(strings.TrimSpace(tok), "`'\",;()[]")
	low := strings.ToLower(clean)
	if clean == "" || low == "none" || low == "<none>" || low == "(none)" {
		return ""
	}
	return clean
}

func coordAppendWorkerHeaderTokens(out []string, raw string, splitSpace bool) []string {
	parts := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || (splitSpace && (r == ' ' || r == '\t'))
	})
	for _, part := range parts {
		if tok := coordCleanWorkerHeaderToken(part); tok != "" {
			out = append(out, tok)
		}
	}
	return out
}

func coordStepWorkerHeaderBullets(trimmed string, sawBullet *bool, out *[]string) bool {
	if trimmed == "" {
		return !*sawBullet
	}
	if !strings.HasPrefix(trimmed, "- ") && !strings.HasPrefix(trimmed, "* ") {
		return false
	}
	*sawBullet = true
	if fields := strings.Fields(trimmed[2:]); len(fields) > 0 {
		*out = coordAppendWorkerHeaderTokens(*out, fields[0], false)
	}
	return true
}

func coordStepWorkerHeaderLine(trimmed string, hasHeader, inBullets, sawBullet *bool, out *[]string) bool {
	if *inBullets {
		return coordStepWorkerHeaderBullets(trimmed, sawBullet, out)
	}
	if !strings.HasPrefix(strings.ToLower(trimmed), "files:") {
		return true
	}
	*hasHeader = true
	rest := strings.TrimSpace(trimmed[len("files:"):])
	if rest != "" {
		*out = coordAppendWorkerHeaderTokens(*out, rest, true)
		return false
	}
	*inBullets = true
	return true
}

func extractWorkerFilesHeaderTokens(prompt string) ([]string, bool) {
	var tokens []string
	mdClose := ""
	hasHeader, inBullets, sawBullet := false, false, false
	for _, raw := range strings.Split(strings.ReplaceAll(prompt, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(raw)
		var skip, stop bool
		mdClose, skip, stop = coordCheckFenceOrStop(trimmed, mdClose, hasHeader)
		if stop {
			break
		}
		if skip {
			continue
		}
		if !coordStepWorkerHeaderLine(trimmed, &hasHeader, &inBullets, &sawBullet, &tokens) {
			break
		}
	}
	return tokens, hasHeader
}

// ParseWorkerFilesHeader extracts leased file paths from a worker brief's Files: header.
func ParseWorkerFilesHeader(prompt string) ([]string, bool) {
	tokens, hasHeader := extractWorkerFilesHeaderTokens(prompt)
	if !hasHeader {
		return nil, false
	}
	var files []string
	seen := map[string]bool{}
	for _, tok := range tokens {
		addWorkerFileToken(tok, seen, &files)
	}
	return files, true
}

func addWorkerFileToken(tok string, seen map[string]bool, files *[]string) {
	clean := vet.NormalizeSlashPath(strings.Trim(tok, "`'\",;()[]"))
	low := strings.ToLower(clean)
	if clean == "" || low == "none" || low == "<none>" || low == "(none)" || seen[clean] {
		return
	}
	seen[clean] = true
	*files = append(*files, clean)
}

// CheckCoordinatorWriteGuard returns a denial reason if direct edits are blocked for the Coordinator.
func CheckCoordinatorWriteGuard(in CoordinatorInput, dir, toolDir, target string, openLedgerDB func(root string) (*sql.DB, func(), error)) string {
	guardRoot, skipTargetRoot, linkedWT := resolveCoordinatorGuardContext(dir, toolDir, target)
	if linkedWT || isCoordinatorWriteExemptPath(guardRoot, toolDir, target) {
		return ""
	}
	if hasBangOrWorkerSignal(in.LastUserInput) {
		return ""
	}
	var lastVet *vet.HistoryRow
	if !skipTargetRoot {
		lastVet = readLatestVetHistoryFast(guardRoot, in.ConversationID, openLedgerDB)
	}
	if lastVet != nil && hasBangOrWorkerSignal(lastVet.RawPrompt) {
		return ""
	}
	if lastVet != nil && (lastVet.Directive == "COORDINATE_SUBTASKS" || lastVet.SubtaskCount >= 2) && !isSinglePackageNonParallelVet(lastVet) {
		label := fmt.Sprintf("multi-subtask turn (%d subtasks)", max(2, lastVet.SubtaskCount))
		if lastVet.Directive == "COORDINATE_SUBTASKS" {
			label = fmt.Sprintf("active COORDINATE_SUBTASKS turn (%d subtasks)", max(2, lastVet.SubtaskCount))
		}
		return fmt.Sprintf("[COORDINATOR_GUARD] %s blocks direct Coordinator source edits; dispatch an isolated worker (invoke_subagent / swarm with Files: and workspace=\"share\") or prefix prompt with `!` to bypass.", label)
	}
	coordRoot := guardRoot
	if skipTargetRoot {
		coordRoot = ""
	}
	if IsCoordinatorOnlyMode(in.Home, coordRoot) {
		return "[COORDINATOR_GUARD] coordinator-only mode blocks direct Coordinator source edits; dispatch an isolated worker (invoke_subagent / swarm with Files: and workspace=\"share\") or prefix prompt with `!` to bypass."
	}
	return ""
}

func isCoordinatorLinkedWorktree(root, commonDir string) bool {
	if root == "" || commonDir == "" {
		return false
	}
	dotGit := filepath.Join(root, ".git")
	return filepath.Clean(commonDir) != filepath.Clean(dotGit) && !SameAutoInitPath(commonDir, dotGit)
}

func coordHasScratchNoHooks(root string) bool {
	return root != "" && trail.CheckScratchNoSymlinks(root) == nil && IsRegularFileFast(filepath.Join(root, ".agents", "scratch", "no-hooks"))
}

func resolveCoordinatorGuardContext(dir, toolDir, target string) (guardRoot string, skipTargetRoot, linkedWT bool) {
	var sessionRoot, sessionCommon string
	var sessionIsGit bool
	if strings.TrimSpace(dir) != "" {
		sessionRoot, sessionCommon, sessionIsGit = FindGitRootFast(dir)
	}
	targetRoot, targetCommon, targetIsGit := resolveWriteGuardGitRoot(toolDir, dir, target)
	if sessionIsGit {
		if isCoordinatorLinkedWorktree(sessionRoot, sessionCommon) {
			return sessionRoot, false, true
		}
		if targetIsGit && isCoordinatorLinkedWorktree(targetRoot, targetCommon) && SameAutoInitPath(targetCommon, sessionCommon) {
			return sessionRoot, false, true
		}
		return sessionRoot, false, false
	}
	if targetIsGit && isCoordinatorLinkedWorktree(targetRoot, targetCommon) {
		return targetRoot, false, true
	}
	skipTarget := targetIsGit && coordHasScratchNoHooks(targetRoot) && os.Getenv("FYR_RELAY") != "1"
	return targetRoot, skipTarget, false
}

func resolveWriteGuardGitRoot(toolDir, dir, target string) (string, string, bool) {
	var cands []string
	if strings.TrimSpace(target) != "" {
		if resolved := ResolveTargetWithAncestors(toolDir, target); resolved != "" {
			if anc := ExistingAncestorDir(filepath.FromSlash(resolved)); anc != "" {
				cands = append(cands, anc)
			}
		}
	}
	cands = append(cands, toolDir, dir)
	for _, d := range cands {
		if strings.TrimSpace(d) == "" {
			continue
		}
		if root, commonDir, ok := FindGitRootFast(d); ok {
			return root, commonDir, true
		}
	}
	return "", "", false
}

// ExistingAncestorDir walks upward from path until an existing directory is found.
func ExistingAncestorDir(path string) string {
	for cur := filepath.Clean(path); ; {
		if fi, err := os.Stat(cur); err == nil && fi.IsDir() {
			return cur
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return ""
		}
		cur = parent
	}
}

func isCoordinatorWriteExemptPath(root, toolDir, target string) bool {
	base := root
	if base == "" {
		base = toolDir
	}
	if base == "" {
		return false
	}
	relBase := toolDir
	if relBase == "" {
		relBase = base
	}
	resolved := ResolveTargetWithAncestors(relBase, target)
	canonBase := readledger.CanonicalizePath("", base)
	r, err := filepath.Rel(filepath.FromSlash(canonBase), filepath.FromSlash(resolved))
	if err != nil {
		return false
	}
	rel := filepath.ToSlash(filepath.Clean(r))
	if rel != "TODO.md" && rel != ".agents/scratch" && !strings.HasPrefix(rel, ".agents/scratch/") {
		return false
	}
	if HasSymlinkSegmentUnder(base, relBase, target) || HasSymlinkSegmentUnder(canonBase, canonBase, filepath.FromSlash(resolved)) {
		return false
	}
	if trail.CheckScratchNoSymlinks(base) != nil {
		return rel == "TODO.md"
	}
	return true
}

const maxTargetSymlinkHops = 40

func coordPathStrictlyUnder(base, p string) bool {
	if base == "" {
		return false
	}
	rel, err := filepath.Rel(base, p)
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

func coordEvalExistingPrefix(p string) string {
	clean := filepath.Clean(p)
	for cur, tail := clean, ""; ; {
		if real, err := filepath.EvalSymlinks(cur); err == nil {
			return filepath.Join(real, tail)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return clean
		}
		tail = filepath.Join(filepath.Base(cur), tail)
		cur = parent
	}
}

func coordWalkPrefixSymlink(base, cur string) bool {
	rel, err := filepath.Rel(base, cur)
	if err != nil {
		return false
	}
	walk := base
	for _, seg := range strings.Split(filepath.ToSlash(rel), "/") {
		if seg == "" || seg == "." {
			continue
		}
		walk = filepath.Join(walk, seg)
		if fi, err := os.Lstat(walk); err == nil && fi.Mode()&os.ModeSymlink != 0 {
			return true
		}
	}
	return false
}

func coordSplitAbsRaw(raw string) (string, []string) {
	vol := filepath.VolumeName(raw)
	rest := strings.TrimPrefix(filepath.ToSlash(raw[len(vol):]), "/")
	return vol + string(filepath.Separator), strings.Split(rest, "/")
}

func coordInitSymlinkWalk(cleanRoot, canonRoot, relBase, raw string) (string, []string, bool) {
	if filepath.IsAbs(raw) {
		cur, segs := coordSplitAbsRaw(raw)
		return cur, segs, false
	}
	cur := cleanRoot
	if strings.TrimSpace(relBase) != "" {
		cur = filepath.Clean(relBase)
		if filepath.IsAbs(cleanRoot) && !filepath.IsAbs(cur) {
			if abs, err := filepath.Abs(cur); err == nil {
				cur = abs
			}
		}
	}
	if coordPathStrictlyUnder(cleanRoot, cur) {
		return cur, strings.Split(filepath.ToSlash(raw), "/"), coordWalkPrefixSymlink(cleanRoot, cur)
	}
	if coordPathStrictlyUnder(canonRoot, cur) {
		return cur, strings.Split(filepath.ToSlash(raw), "/"), coordWalkPrefixSymlink(canonRoot, cur)
	}
	return coordEvalExistingPrefix(cur), strings.Split(filepath.ToSlash(raw), "/"), false
}

func coordStepSymlinkSeg(cleanRoot, canonRoot, cur, seg string) (string, bool) {
	if seg == ".." {
		return filepath.Dir(cur), false
	}
	next := filepath.Join(cur, seg)
	fi, err := os.Lstat(next)
	if err != nil || fi.Mode()&os.ModeSymlink == 0 {
		return next, false
	}
	if coordPathStrictlyUnder(cleanRoot, next) || coordPathStrictlyUnder(canonRoot, next) {
		return next, true
	}
	if real, eErr := filepath.EvalSymlinks(next); eErr == nil {
		return real, false
	}
	return next, false
}

// HasSymlinkSegmentUnder reports whether any path component of target under root is a symlink.
func HasSymlinkSegmentUnder(root, relBase, target string) bool {
	raw := strings.TrimSpace(target)
	if strings.TrimSpace(root) == "" || raw == "" {
		return false
	}
	cleanRoot := filepath.Clean(root)
	canonRoot := filepath.FromSlash(readledger.CanonicalizePath("", root))
	cur, segs, found := coordInitSymlinkWalk(cleanRoot, canonRoot, relBase, raw)
	if found {
		return true
	}
	for _, seg := range segs {
		if seg == "" || seg == "." {
			continue
		}
		var hit bool
		if cur, hit = coordStepSymlinkSeg(cleanRoot, canonRoot, cur, seg); hit {
			return true
		}
	}
	return false
}

func coordInitTargetWalk(toolDir, raw string) (string, []string) {
	if filepath.IsAbs(raw) {
		return coordSplitAbsRaw(raw)
	}
	base := strings.TrimSpace(toolDir)
	if base == "" {
		if wd, err := os.Getwd(); err == nil && wd != "" {
			base = wd
		} else {
			base = "."
		}
	}
	if abs, err := filepath.Abs(base); err == nil {
		base = abs
	}
	return coordEvalExistingPrefix(base), strings.Split(filepath.ToSlash(raw), "/")
}

func coordStepExistingSeg(cur, seg string, rest []string, hops *int, missing *[]string) (string, []string, bool) {
	next := filepath.Join(cur, seg)
	fi, err := os.Lstat(next)
	if err != nil {
		*missing = append(*missing, seg)
		return cur, rest, false
	}
	if fi.Mode()&os.ModeSymlink == 0 {
		return next, rest, false
	}
	*hops++
	if *hops > maxTargetSymlinkHops {
		*missing = append(*missing, seg)
		*missing = append(*missing, rest...)
		return cur, nil, true
	}
	linkTarget, rErr := os.Readlink(next)
	if rErr != nil {
		*missing = append(*missing, seg)
		return cur, rest, false
	}
	if filepath.IsAbs(linkTarget) {
		newCur, linkSegs := coordSplitAbsRaw(linkTarget)
		return newCur, append(linkSegs, rest...), false
	}
	return cur, append(strings.Split(filepath.ToSlash(linkTarget), "/"), rest...), false
}

// ResolveTargetWithAncestors resolves target relative to toolDir, walking raw segments left-to-right.
func ResolveTargetWithAncestors(toolDir, target string) string {
	cur, segs := coordInitTargetWalk(toolDir, strings.TrimSpace(target))
	var missing []string
	hops := 0
	for len(segs) > 0 {
		seg := segs[0]
		segs = segs[1:]
		if seg == "" || seg == "." {
			continue
		}
		if seg == ".." {
			if len(missing) > 0 {
				missing = missing[:len(missing)-1]
			} else {
				cur = filepath.Dir(cur)
			}
			continue
		}
		if len(missing) > 0 {
			missing = append(missing, seg)
			continue
		}
		var stop bool
		cur, segs, stop = coordStepExistingSeg(cur, seg, segs, &hops, &missing)
		if stop {
			break
		}
	}
	return filepath.ToSlash(filepath.Join(append([]string{cur}, missing...)...))
}

func hasBangOrWorkerSignal(raw string) bool {
	trimmed := vet.StripAnySandboxPreamble(raw)
	return trimmed != "" && (strings.HasPrefix(trimmed, "!") || vet.IsWorkerBriefPrompt(trimmed))
}

func isSinglePackageNonParallelVet(row *vet.HistoryRow) bool {
	if row == nil || vet.HasExplicitMultiPhaseOrParallelCues(strings.ToLower(row.RawPrompt)) {
		return false
	}
	files := vet.ExtractPromptAndSliceFiles(row.RawPrompt, nil)
	if len(files) == 0 {
		files = row.PivotFiles
	}
	if len(files) == 0 {
		return false
	}
	dirs := map[string]bool{}
	for _, f := range files {
		if n := vet.NormalizeSlashPath(f); n != "" {
			dirs[vet.PackageDirKey(n)] = true
		}
	}
	return len(dirs) == 1
}

func readLatestVetHistoryFast(root, convID string, openLedgerDB func(root string) (*sql.DB, func(), error)) *vet.HistoryRow {
	if root == "" || openLedgerDB == nil || trail.CheckScratchNoSymlinks(root) != nil || !IsRegularFileFast(ProjectDB(root)) {
		return nil
	}
	db, cleanup, err := openLedgerDB(root)
	if err != nil || db == nil {
		return nil
	}
	if cleanup != nil {
		defer cleanup()
	}
	row, err := vet.LastHistoryCtx(context.Background(), db, convID, 0)
	if err != nil {
		return nil
	}
	return row
}
