package gate

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"unicode"
	"unicode/utf8"

	"github.com/kesokaj/fyr/internal/brain"
	"github.com/kesokaj/fyr/internal/search"
	"github.com/kesokaj/fyr/internal/trail"
)

const (
	spawnMaxPromptBytes        = 1 << 20
	spawnMaxUntrackedHashBytes = 1 << 20
	spawnGitFlagOpt            = `(?:\s+--?[a-zA-Z0-9][a-zA-Z0-9._=-]*(?:\s+(?:"[^"\n]*"|'[^'\n]*'|[^\s"'` + "`" + `-][^\s"'` + "`" + `]*))?)*`
)

var (
	spawnReleaseDirectiveRe = regexp.MustCompile(
		`(?i)(?:^|[^a-zA-Z0-9_/-])/fyr-release(?:\s|$|[^a-zA-Z0-9_/-])|\bgit` +
			spawnGitFlagOpt + `\s+tag` + spawnGitFlagOpt + `(?:\s+--)?\s+["']?v(?:\d|[xX]\.)`,
	)
	spawnAsWorkerRe = regexp.MustCompile(`(?i)\bas\s+a\s+worker\b`)
	spawnWhoUserRe  = regexp.MustCompile(`(?i)\bwho\s*:\s*user\b`)
	spawnOpenRowRe  = regexp.MustCompile(`(?:^|[^a-zA-Z0-9_/-])Open:`)
	spawnPlanIDRe   = regexp.MustCompile(`\bPLAN-[0-9]{4}-[0-9]{2}-[0-9]{2}-[0-9]{4}-[a-z0-9._-]+\b`)
	spawnReadlink   = os.Readlink
)

func spawnValidateOptions(opts SpawnOptions) string {
	inputs := 0
	if strings.TrimSpace(opts.HandoffID) != "" {
		inputs++
	}
	if strings.TrimSpace(opts.PromptFile) != "" {
		inputs++
	}
	if opts.StdinPrompt != "" {
		inputs++
	}
	if inputs == 0 {
		return "spawn requires one input: --handoff ID, --prompt-file FILE, or stdin"
	}
	if inputs > 1 {
		return "inputs are mutually exclusive: pass only one of --handoff, --prompt-file, or stdin"
	}
	for _, pair := range [][2]string{
		{"environment_id", opts.EnvironmentID},
		{"model", opts.Model},
		{"role", opts.Role},
		{"handoff", opts.HandoffID},
		{"title", opts.Title},
	} {
		if spawnHasControlChar(pair[1]) {
			return pair[0] + " contains control characters"
		}
	}
	for _, tag := range opts.Tags {
		if spawnHasControlChar(tag) {
			return "tag contains control characters"
		}
	}
	return ""
}

func spawnCheckWorkerEnvAndGit(ctx context.Context, mainRoot, topRoot, convID string, getenv func(string) string, opts SpawnOptions) string {
	if !trail.SameDir(mainRoot, topRoot) {
		return "refused in linked git worktree (worker mode)"
	}
	if branch, err := gitLine(ctx, topRoot, "rev-parse", "--abbrev-ref", "HEAD"); err == nil && strings.HasPrefix(branch, "work/") {
		return fmt.Sprintf("refused on worker branch %q", branch)
	}
	if strings.TrimSpace(getenv("FYR_CHILD")) == "1" {
		return "refused when FYR_CHILD=1 (worker mode)"
	}
	if !opts.AllowEvalModel && strings.TrimSpace(getenv("FYR_EVAL_MODEL")) != "" {
		return "refused when FYR_EVAL_MODEL is set (eval/worker mode)"
	}
	roleFn := opts.SessionAgentRole
	if roleFn == nil {
		roleFn = search.SessionAgentRole
	}
	if role := strings.TrimSpace(roleFn(topRoot, convID)); role != "" && !strings.EqualFold(role, "main") {
		return fmt.Sprintf("refused for non-main session agent_role %q", role)
	}
	return ""
}

func spawnHasWorkerKickoffMarkers(kickoff string) string {
	nonNever := stripNeverClauses(kickoff)
	low := strings.ToLower(nonNever)
	if strings.Contains(low, "project: this clone") {
		return "refused worker brief kickoff (Project: this clone)"
	}
	if spawnAsWorkerRe.MatchString(nonNever) {
		return "refused worker brief kickoff (as a worker)"
	}
	if strings.Contains(low, "standing approvals") && strings.Contains(low, "work/") {
		return "refused worker brief kickoff (Standing approvals with work/ branch)"
	}
	return ""
}

func spawnCheckReleaseLocks(topRoot string) string {
	for _, name := range []string{"release.lock", "preflight.lock"} {
		p := filepath.Join(topRoot, ".agents", "scratch", name)
		_, err := os.Lstat(p)
		if err == nil {
			return fmt.Sprintf("refused while .agents/scratch/%s is active", name)
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return fmt.Sprintf("refused: cannot inspect .agents/scratch/%s: %v", name, err)
		}
	}
	return ""
}

func spawnHumanOrReleaseReason(text string) string {
	switch {
	case spawnReleaseDirectiveRe.MatchString(text):
		return "/fyr-release or git tag"
	case spawnWhoUserRe.MatchString(text):
		return "who: user"
	case spawnOpenRowRe.MatchString(text):
		return "Open: human-decision row"
	default:
		return ""
	}
}

func spawnCheckHumanOrReleaseGuard(home, topRoot, kickoff string) string {
	nonNever := stripNeverClauses(kickoff)
	if reason := spawnHumanOrReleaseReason(nonNever); reason != "" {
		return "kickoff targets " + reason
	}
	ids := spawnPlanIDRe.FindAllString(nonNever, -1)
	if len(ids) == 0 {
		return ""
	}
	for _, p := range spawnOpenPlans(home, topRoot) {
		if slices.Contains(ids, p.ID) {
			if reason := spawnHumanOrReleaseReason(spawnNextOpenPlanPhase(p.Body)); reason != "" {
				return fmt.Sprintf("referenced open plan %s next open phase targets %s", p.ID, reason)
			}
		}
	}
	return ""
}

func spawnIsSecretPromptPath(path string) bool {
	trimmed := strings.TrimSpace(path)
	base := strings.ToLower(filepath.Base(trimmed))
	if base == "" || strings.HasPrefix(base, ".env") {
		return true
	}
	switch base {
	case ".zsh_secrets", ".netrc", ".npmrc", ".pypirc", ".git-credentials":
		return true
	}
	if spawnIsSecretPathSegments(trimmed) {
		return true
	}
	return isSecretFilename(trimmed)
}

func spawnIsSecretPathSegments(path string) bool {
	segs := strings.Split(strings.ToLower(filepath.ToSlash(filepath.Clean(path))), "/")
	for i := range segs {
		if spawnIsSecretSegmentAt(segs, i) {
			return true
		}
	}
	return false
}

func spawnIsSecretSegmentAt(segs []string, i int) bool {
	switch segs[i] {
	case ".ssh", ".gnupg":
		return true
	case ".aws":
		return i+1 < len(segs) && segs[i+1] == "credentials"
	case ".kube":
		return i+1 < len(segs) && segs[i+1] == "config"
	case ".docker":
		return i+1 < len(segs) && segs[i+1] == "config.json"
	case ".config":
		return spawnIsSecretConfigSegment(segs[i+1:])
	default:
		return false
	}
}

func spawnIsSecretConfigSegment(rest []string) bool {
	if len(rest) == 0 {
		return false
	}
	if rest[0] == "gcloud" {
		return true
	}
	return rest[0] == "gh" && len(rest) >= 2 && rest[1] == "hosts.yml"
}

func spawnAllowedParentResolution(cleanParent, resolved, goos string) bool {
	if resolved == cleanParent {
		return true
	}
	return goos == "darwin" && resolved == "/private"+cleanParent
}

func spawnOpenPromptParentRoot(path string) (*os.Root, string, int, string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, "", SpawnExitError, SpawnCodeAPIError, fmt.Errorf("resolve prompt file: %v", err)
	}
	parent := filepath.Dir(abs)
	fi, err := os.Lstat(parent)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, "", SpawnExitUsage, SpawnCodeUsage, fmt.Errorf("prompt file not found: %v", err)
		}
		return nil, "", SpawnExitError, SpawnCodeAPIError, fmt.Errorf("stat prompt parent: %v", err)
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
		return nil, "", SpawnExitGuard, SpawnCodeSecretPath, fmt.Errorf("refusing symlinked parent directory for prompt file %q", path)
	}
	resolved, err := filepath.EvalSymlinks(parent)
	if err != nil {
		return nil, "", SpawnExitGuard, SpawnCodeSecretPath, fmt.Errorf("refusing unresolvable parent directory for prompt file %q: %v", path, err)
	}
	if !spawnAllowedParentResolution(filepath.Clean(parent), resolved, runtime.GOOS) {
		return nil, "", SpawnExitGuard, SpawnCodeSecretPath, fmt.Errorf("refusing symlinked parent directory for prompt file %q", path)
	}
	base := filepath.Base(abs)
	if spawnIsSecretPromptPath(filepath.Join(resolved, base)) {
		return nil, "", SpawnExitGuard, SpawnCodeSecretPath, fmt.Errorf("refusing secret prompt file path %q", base)
	}
	root, err := spawnPinParentRoot(resolved, fi)
	if err != nil {
		return nil, "", SpawnExitGuard, SpawnCodeSecretPath, fmt.Errorf("refusing changed or symlinked parent directory for prompt file %q: %v", path, err)
	}
	return root, base, SpawnExitOK, SpawnCodeOK, nil
}

func spawnPinParentRoot(resolved string, lstatInfo os.FileInfo) (*os.Root, error) {
	dirFD, err := os.OpenFile(resolved, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	defer dirFD.Close()
	fdStat, err := dirFD.Stat()
	if err != nil || !fdStat.IsDir() || !os.SameFile(lstatInfo, fdStat) {
		return nil, fmt.Errorf("parent directory changed during verification")
	}
	root, err := os.OpenRoot(resolved)
	if err != nil {
		return nil, err
	}
	rootStat, err := root.Stat(".")
	if err != nil || !os.SameFile(fdStat, rootStat) {
		_ = root.Close()
		return nil, fmt.Errorf("parent directory changed while opening root")
	}
	return root, nil
}

func spawnOpenPromptInRoot(root *os.Root, base, origPath string) (*os.File, int, string, error) {
	lst, err := root.Lstat(base)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, SpawnExitUsage, SpawnCodeUsage, fmt.Errorf("prompt file not found: %v", err)
		}
		return nil, SpawnExitError, SpawnCodeAPIError, fmt.Errorf("open prompt file: %v", err)
	}
	if lst.Mode()&os.ModeSymlink != 0 || !lst.Mode().IsRegular() {
		return nil, SpawnExitGuard, SpawnCodeSecretPath, fmt.Errorf("refusing symlink or non-regular prompt file %q", origPath)
	}
	f, err := root.OpenFile(base, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		if errors.Is(err, syscall.ELOOP) || strings.Contains(err.Error(), "escapes from parent") {
			return nil, SpawnExitGuard, SpawnCodeSecretPath, fmt.Errorf("refusing symlink or non-regular prompt file %q", origPath)
		}
		if errors.Is(err, fs.ErrNotExist) {
			return nil, SpawnExitUsage, SpawnCodeUsage, fmt.Errorf("prompt file not found: %v", err)
		}
		return nil, SpawnExitError, SpawnCodeAPIError, fmt.Errorf("open prompt file: %v", err)
	}
	st, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, SpawnExitError, SpawnCodeAPIError, fmt.Errorf("stat prompt file: %v", err)
	}
	if !st.Mode().IsRegular() {
		_ = f.Close()
		return nil, SpawnExitGuard, SpawnCodeSecretPath, fmt.Errorf("refusing symlink or non-regular prompt file %q", origPath)
	}
	return f, SpawnExitOK, SpawnCodeOK, nil
}

func spawnReadPromptFile(path string) (string, int, string, error) {
	if spawnIsSecretPromptPath(path) {
		return "", SpawnExitGuard, SpawnCodeSecretPath, fmt.Errorf("refusing secret prompt file path %q", filepath.Base(path))
	}
	parentRoot, base, exitCode, code, err := spawnOpenPromptParentRoot(path)
	if err != nil {
		return "", exitCode, code, err
	}
	defer parentRoot.Close()
	f, exitCode, code, err := spawnOpenPromptInRoot(parentRoot, base, path)
	if err != nil {
		return "", exitCode, code, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, spawnMaxPromptBytes+1))
	if err != nil {
		return "", SpawnExitError, SpawnCodeAPIError, fmt.Errorf("read prompt file: %v", err)
	}
	if len(data) > spawnMaxPromptBytes {
		return "", SpawnExitUsage, SpawnCodeUsage, fmt.Errorf("prompt file exceeds %d bytes", spawnMaxPromptBytes)
	}
	return string(data), SpawnExitOK, SpawnCodeOK, nil
}

func spawnIsNothingQueued(prompt string) bool {
	trimmed := strings.TrimSpace(prompt)
	if trimmed == "" {
		return true
	}
	if spawnStartsNothingQueued(strings.ToLower(trimmed)) {
		return true
	}
	for _, line := range strings.Split(strings.ReplaceAll(stripNeverClauses(trimmed), "\r\n", "\n"), "\n") {
		if spawnStartsNothingQueued(strings.ToLower(strings.TrimSpace(line))) {
			return true
		}
	}
	return false
}

func spawnStartsNothingQueued(low string) bool {
	const prefix = "nothing queued"
	if !strings.HasPrefix(low, prefix) {
		return false
	}
	if len(low) == len(prefix) {
		return true
	}
	r, _ := utf8.DecodeRuneInString(low[len(prefix):])
	return !unicode.IsLetter(r) && !unicode.IsDigit(r)
}

func spawnCheckTreeAndDigest(ctx context.Context, topRoot string, allowDirty, handoffVerified bool) (string, string, error) {
	statusOut, err := gitBytes(ctx, topRoot, "status", "--porcelain")
	if err != nil {
		return "", "", fmt.Errorf("git status: %w", err)
	}
	if len(bytes.TrimSpace(statusOut)) == 0 {
		return "", "", nil
	}
	if !allowDirty {
		return "", "working tree is dirty; commit changes or pass --allow-dirty with a stored handoff or compact ledger", nil
	}
	if !handoffVerified && !spawnHasCompactLedger(topRoot) {
		return "", "--allow-dirty requires a verified --handoff ID or a regular .agents/scratch/compact-*.md ledger", nil
	}
	sha, err := spawnComputeDirtyTreeSHA(ctx, topRoot)
	if err != nil {
		return "", "", err
	}
	return sha, "", nil
}

func spawnHasCompactLedger(topRoot string) bool {
	agentsDir := filepath.Join(topRoot, ".agents")
	scratchDir := filepath.Join(agentsDir, "scratch")
	for _, d := range []string{agentsDir, scratchDir} {
		fi, err := os.Lstat(d)
		if err != nil || fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
			return false
		}
	}
	entries, err := os.ReadDir(scratchDir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		name := e.Name()
		if !strings.HasPrefix(name, "compact-") || !strings.HasSuffix(name, ".md") {
			continue
		}
		fi, err := os.Lstat(filepath.Join(scratchDir, name))
		if err == nil && fi.Mode().IsRegular() {
			return true
		}
	}
	return false
}

func gitIsUnbornHead(ctx context.Context, topRoot string) bool {
	if _, err := gitLine(ctx, topRoot, "rev-parse", "--verify", "HEAD^{commit}"); err == nil {
		return false
	}
	symref, err := gitLine(ctx, topRoot, "symbolic-ref", "-q", "HEAD")
	if err != nil || symref == "" {
		return false
	}
	var exitErr *exec.ExitError
	if _, err := gitLine(ctx, topRoot, "show-ref", "--verify", "-q", symref); err == nil || !errors.As(err, &exitErr) || exitErr.ExitCode() != 1 {
		return false
	}
	refPath, err := gitLine(ctx, topRoot, "rev-parse", "--git-path", symref)
	if err != nil || refPath == "" {
		return false
	}
	if !filepath.IsAbs(refPath) {
		refPath = filepath.Join(topRoot, refPath)
	}
	_, err = os.Lstat(refPath)
	return errors.Is(err, fs.ErrNotExist)
}

func spawnResolveGitHead(ctx context.Context, topRoot string) (string, error) {
	head, err := gitLine(ctx, topRoot, "rev-parse", "--verify", "HEAD^{commit}")
	if err == nil {
		return head, nil
	}
	if gitIsUnbornHead(ctx, topRoot) {
		return "", nil
	}
	return "", fmt.Errorf("git rev-parse HEAD: %w", err)
}

func spawnComputeDirtyTreeSHA(ctx context.Context, topRoot string) (string, error) {
	h := sha256.New()
	diffHead, err := spawnDirtyDiffHead(ctx, topRoot)
	if err != nil {
		return "", err
	}
	diffCached, err := gitBytes(ctx, topRoot, "diff", "--cached", "--no-color", "--no-ext-diff")
	if err != nil {
		return "", fmt.Errorf("git diff --cached: %w", err)
	}
	_, _ = h.Write([]byte("diff-head\x00"))
	_, _ = h.Write(diffHead)
	_, _ = h.Write([]byte("\x00diff-cached\x00"))
	_, _ = h.Write(diffCached)
	if err := spawnHashUntrackedFiles(ctx, topRoot, h); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func spawnDirtyDiffHead(ctx context.Context, topRoot string) ([]byte, error) {
	diffHead, err := gitBytes(ctx, topRoot, "diff", "HEAD", "--no-color", "--no-ext-diff")
	if err == nil {
		return diffHead, nil
	}
	if !gitIsUnbornHead(ctx, topRoot) {
		return nil, fmt.Errorf("git diff HEAD: %w", err)
	}
	diffWork, err := gitBytes(ctx, topRoot, "diff", "--no-color", "--no-ext-diff")
	if err != nil {
		return nil, fmt.Errorf("git diff: %w", err)
	}
	return diffWork, nil
}

func spawnHashUntrackedFiles(ctx context.Context, topRoot string, h io.Writer) error {
	raw, err := gitBytes(ctx, topRoot, "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return fmt.Errorf("git ls-files: %w", err)
	}
	var paths []string
	for _, p := range bytes.Split(raw, []byte{0}) {
		if len(p) > 0 {
			paths = append(paths, string(p))
		}
	}
	slices.Sort(paths)
	for _, rel := range paths {
		spawnHashOneUntracked(topRoot, rel, h)
	}
	return nil
}

func spawnHashOneUntracked(topRoot, rel string, h io.Writer) {
	_, _ = io.WriteString(h, "\x00untracked\x00"+rel+"\x00")
	full := filepath.Join(topRoot, filepath.FromSlash(rel))
	fi, err := os.Lstat(full)
	if err != nil {
		_, _ = io.WriteString(h, "stat-err")
		return
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		target, err := spawnReadlink(full)
		if err != nil {
			_, _ = io.WriteString(h, "readlink-err")
			return
		}
		_, _ = io.WriteString(h, "symlink\x00"+target)
		return
	}
	if !fi.Mode().IsRegular() {
		_, _ = io.WriteString(h, "mode\x00"+fi.Mode().String())
		return
	}
	_, _ = fmt.Fprintf(h, "size\x00%d\x00", fi.Size())
	f, err := trail.OpenRegular(full)
	if err != nil {
		_, _ = io.WriteString(h, "open-err")
		return
	}
	defer f.Close()
	_, _ = io.Copy(h, io.LimitReader(f, spawnMaxUntrackedHashBytes))
}

func spawnOpenPlans(home, topRoot string) []brain.Record {
	recs, ok, err := brain.ReadScope(home, topRoot)
	if err != nil || !ok {
		return nil
	}
	var plans []brain.Record
	for _, r := range recs {
		if r.Kind == "plan" && r.Status == "open" {
			plans = append(plans, r)
		}
	}
	slices.SortFunc(plans, func(a, b brain.Record) int { return strings.Compare(a.ID, b.ID) })
	return plans
}

func spawnPlanCheckboxDigest(home, topRoot string) string {
	plans := spawnOpenPlans(home, topRoot)
	if len(plans) == 0 {
		return "none"
	}
	h := sha256.New()
	for _, p := range plans {
		for _, t := range spawnNonFenceLines(p.Body) {
			if spawnIsCheckboxLine(t) {
				_, _ = io.WriteString(h, p.ID+"|"+t+"\n")
			}
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

func spawnNonFenceLines(body string) []string {
	var out []string
	var fenceChar byte
	fenceLen := 0
	for _, line := range strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(line)
		if fenceLen > 0 {
			ch, n := kickoffFenceRun(trimmed)
			if ch == fenceChar && n >= fenceLen && strings.TrimLeft(trimmed, string(fenceChar)) == "" {
				fenceLen = 0
			}
			continue
		}
		if ch, n := kickoffFenceRun(trimmed); n >= 3 {
			fenceChar, fenceLen = ch, n
			continue
		}
		out = append(out, trimmed)
	}
	return out
}

func spawnIsCheckboxLine(trimmed string) bool {
	return len(trimmed) >= 6 && (trimmed[0] == '-' || trimmed[0] == '*') && trimmed[1:3] == " [" && trimmed[4:6] == "] " && strings.ContainsRune(" xX-", rune(trimmed[3]))
}

func spawnHasControlChar(s string) bool {
	return strings.IndexFunc(s, unicode.IsControl) >= 0
}

func spawnExtractPlanID(text string) string {
	return spawnPlanIDRe.FindString(text)
}
