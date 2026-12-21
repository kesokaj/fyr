package cochange

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path"
	"sort"
	"strconv"
	"strings"
)

const maxCoChangeGitRefBytes = 256

// FileDelta summarizes commit frequency for one qualifying file in a mined range.
type FileDelta struct {
	File         string
	Commits      int
	LastCommitTS int64
}

// PairDelta summarizes co-commit frequency for a canonical pair (FileA < FileB).
type PairDelta struct {
	FileA        string
	FileB        string
	CoCommits    int
	LastCommitTS int64
}

// Delta is the incremental or full-reset output of MineIncremental.
type Delta struct {
	Reset   bool
	HeadSHA string
	Files   []FileDelta
	Pairs   []PairDelta
	Skipped bool
}

var ignoredLockfileBasenames = map[string]bool{
	"go.sum":              true,
	"package-lock.json":   true,
	"yarn.lock":           true,
	"pnpm-lock.yaml":      true,
	"Cargo.lock":          true,
	"poetry.lock":         true,
	"Gemfile.lock":        true,
	"composer.lock":       true,
	"flake.lock":          true,
	"uv.lock":             true,
	"bun.lock":            true,
	"bun.lockb":           true,
	"Pipfile.lock":        true,
	"Podfile.lock":        true,
	"pubspec.lock":        true,
	"mix.lock":            true,
	"npm-shrinkwrap.json": true,
	".DS_Store":           true,
}

// MineIncremental mines git commit co-change deltas from lastSHA..HEAD, or
// performs a bounded full reset (Delta.Reset = true) when lastSHA is empty or
// no longer an ancestor of HEAD. Non-git, empty, or shallow repos return
// Delta{Skipped: true}, nil.
func MineIncremental(ctx context.Context, repoRoot, lastSHA string) (Delta, error) {
	return mineIncrementalWithLimit(ctx, repoRoot, lastSHA, MaxHistoryCommits)
}

func resolveCoChangeTarget(ctx context.Context, repoRoot string) (string, bool, error) {
	if strings.TrimSpace(repoRoot) == "" {
		return "", true, nil
	}
	shallow, okRepo, err := checkCoChangeRepoStatus(ctx, repoRoot)
	if err != nil || !okRepo || shallow {
		return "", true, err
	}
	head, okHead, err := resolveCoChangeHead(ctx, repoRoot)
	if err != nil || !okHead {
		return "", true, err
	}
	return head, false, nil
}

func mineIncrementalWithLimit(ctx context.Context, repoRoot, lastSHA string, maxCommits int) (Delta, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return Delta{}, err
	}
	if maxCommits <= 0 {
		maxCommits = MaxHistoryCommits
	}
	head, skip, err := resolveCoChangeTarget(ctx, repoRoot)
	if err != nil || skip {
		return Delta{Skipped: skip}, err
	}
	lastSHA = strings.TrimSpace(lastSHA)
	if lastSHA != "" && head == lastSHA {
		return Delta{HeadSHA: head}, nil
	}
	reset, err := shouldResetCoChangeHistory(ctx, repoRoot, lastSHA, head)
	if err != nil {
		return Delta{}, err
	}
	revRange := head
	if !reset {
		revRange = lastSHA + ".." + head
	}
	acc, commitCount, err := streamCoChangeLog(ctx, repoRoot, revRange, maxCommits)
	if err != nil {
		return Delta{}, err
	}
	if !reset && commitCount >= maxCommits {
		reset = true
	}
	return Delta{
		Reset:   reset,
		HeadSHA: head,
		Files:   acc.sortedFiles(),
		Pairs:   acc.sortedPairs(),
	}, nil
}

// ReadHeadSHAFast reads the current HEAD commit SHA from gitDir (falling back
// to commonDir for linked worktree refs) without spawning git. It validates
// ref targets strictly under refs/ and reads bounded regular files via
// os.OpenRoot, returning "" on any symlink, non-regular file, traversal, or
// error so callers safely fall back to MineIncremental.
func ReadHeadSHAFast(gitDir, commonDir string) string {
	if gitDir == "" {
		return ""
	}
	head, ok := readCoChangeRefFile(gitDir, "HEAD")
	if !ok || head == "" {
		return ""
	}
	ref, isRef := strings.CutPrefix(head, "ref:")
	if !isRef {
		if isCoChangeHexSHA(head) {
			return head
		}
		return ""
	}
	ref = strings.TrimSpace(ref)
	if !isCoChangeSafeRef(ref) {
		return ""
	}
	bases := []string{gitDir}
	if commonDir != "" && commonDir != gitDir {
		bases = append(bases, commonDir)
	}
	for _, base := range bases {
		if sha, ok := readCoChangeRefFile(base, ref); ok && isCoChangeHexSHA(sha) {
			return sha
		}
	}
	return ""
}

func isCoChangeSafeRef(ref string) bool {
	if !strings.HasPrefix(ref, "refs/") || len(ref) <= len("refs/") {
		return false
	}
	if strings.Contains(ref, "..") || strings.ContainsAny(ref, "\\\x00\r\n") {
		return false
	}
	return path.Clean(ref) == ref
}

func readCoChangeRefFile(base, rel string) (string, bool) {
	root, err := os.OpenRoot(base)
	if err != nil {
		return "", false
	}
	defer root.Close()
	lfi, err := root.Lstat(rel)
	if err != nil || !lfi.Mode().IsRegular() || lfi.Size() > maxCoChangeGitRefBytes {
		return "", false
	}
	f, err := root.Open(rel)
	if err != nil {
		return "", false
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() || !os.SameFile(lfi, fi) || fi.Size() > maxCoChangeGitRefBytes {
		return "", false
	}
	buf, err := io.ReadAll(io.LimitReader(f, maxCoChangeGitRefBytes+1))
	if err != nil || len(buf) > maxCoChangeGitRefBytes {
		return "", false
	}
	return strings.TrimSpace(string(buf)), true
}

func checkCoChangeRepoStatus(ctx context.Context, repoRoot string) (shallow, okRepo bool, err error) {
	cmd, err := IsolatedGitCommand(ctx, repoRoot, "rev-parse", "--is-shallow-repository")
	if err != nil {
		return false, false, err
	}
	out, runErr := cmd.Output()
	if ctx.Err() != nil {
		return false, false, ctx.Err()
	}
	if runErr != nil {
		return false, false, nil
	}
	return strings.TrimSpace(string(out)) == "true", true, nil
}

func resolveCoChangeHead(ctx context.Context, repoRoot string) (head string, ok bool, err error) {
	cmd, err := IsolatedGitCommand(ctx, repoRoot, "rev-parse", "--verify", "--end-of-options", "HEAD")
	if err != nil {
		return "", false, err
	}
	out, runErr := cmd.Output()
	if ctx.Err() != nil {
		return "", false, ctx.Err()
	}
	if runErr != nil {
		return "", false, nil
	}
	head = strings.TrimSpace(string(out))
	if !isCoChangeHexSHA(head) {
		return "", false, nil
	}
	return head, true, nil
}

func shouldResetCoChangeHistory(ctx context.Context, repoRoot, lastSHA, head string) (bool, error) {
	if lastSHA == "" || !isCoChangeHexSHA(lastSHA) || !isCoChangeHexSHA(head) {
		return true, nil
	}
	cmd, err := IsolatedGitCommand(ctx, repoRoot, "merge-base", "--is-ancestor", "--end-of-options", lastSHA, head)
	if err != nil {
		return false, err
	}
	err = cmd.Run()
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	return err != nil, nil
}

func isCoChangeHexSHA(s string) bool {
	if len(s) < 7 || len(s) > 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

func streamCoChangeLog(ctx context.Context, repoRoot, revRange string, maxCommits int) (*coChangeAcc, int, error) {
	cmdCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd, err := IsolatedGitCommand(
		cmdCtx,
		repoRoot,
		"-c", "core.quotepath=false",
		"log",
		"-z",
		"--no-merges",
		"--no-ext-diff",
		"--no-textconv",
		fmt.Sprintf("--max-count=%d", maxCommits),
		"--name-only",
		"--format=%x00COMMIT:%ct%x00",
		"--end-of-options",
		revRange,
		"--",
	)
	if err != nil {
		return nil, 0, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, 0, fmt.Errorf("cochange: stdout pipe: %w", err)
	}
	if err := cmd.Start(); err != nil {
		return nil, 0, fmt.Errorf("cochange: start git log: %w", err)
	}
	acc, commitCount, scanErr := parseCoChangeLogStream(stdout)
	if scanErr != nil {
		cancel()
	}
	waitErr := cmd.Wait()
	if ctx.Err() != nil {
		return nil, 0, ctx.Err()
	}
	if scanErr != nil {
		return nil, 0, fmt.Errorf("cochange: scan git log: %w", scanErr)
	}
	if waitErr != nil {
		return nil, 0, fmt.Errorf("cochange: git log: %w", waitErr)
	}
	return acc, commitCount, nil
}

func scanCoChangeNull(data []byte, atEOF bool) (int, []byte, error) {
	if atEOF && len(data) == 0 {
		return 0, nil, nil
	}
	if i := bytes.IndexByte(data, 0); i >= 0 {
		return i + 1, data[:i], nil
	}
	if atEOF {
		return len(data), data, nil
	}
	return 0, nil, nil
}

const (
	coChangeStateIdle = iota
	coChangeStateHeader
	coChangeStateAfterHeader
	coChangeStateFirstFile
	coChangeStateFiles
)

func parseCoChangeCommitHeader(tok string) (int64, error) {
	tsStr, ok := strings.CutPrefix(tok, "COMMIT:")
	if !ok {
		return 0, fmt.Errorf("unexpected commit header %q", tok)
	}
	ts, err := strconv.ParseInt(strings.TrimSpace(tsStr), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("parse commit timestamp %q: %w", tsStr, err)
	}
	return ts, nil
}

type coChangeLogParser struct {
	acc         *coChangeAcc
	state       int
	inCommit    bool
	commitTS    int64
	commitCount int
	seen        map[string]struct{}
}

func (p *coChangeLogParser) step(tok string) error {
	switch p.state {
	case coChangeStateIdle:
		return p.expectEmpty(tok, coChangeStateHeader)
	case coChangeStateAfterHeader:
		return p.expectEmpty(tok, coChangeStateFirstFile)
	case coChangeStateHeader:
		return p.startCommit(tok)
	case coChangeStateFirstFile:
		return p.consumeFile(tok, true)
	default:
		return p.consumeFile(tok, false)
	}
}

func (p *coChangeLogParser) expectEmpty(tok string, next int) error {
	if tok != "" {
		return fmt.Errorf("unexpected framing token %q", tok)
	}
	p.state = next
	return nil
}

func (p *coChangeLogParser) startCommit(tok string) error {
	ts, err := parseCoChangeCommitHeader(tok)
	if err != nil {
		return err
	}
	if p.inCommit {
		p.acc.flushCommit(p.commitTS, p.seen)
		clear(p.seen)
	}
	p.inCommit, p.commitTS = true, ts
	p.commitCount++
	p.state = coChangeStateAfterHeader
	return nil
}

func (p *coChangeLogParser) consumeFile(tok string, first bool) error {
	if tok == "" {
		p.state = coChangeStateHeader
		return nil
	}
	if first {
		tok = strings.TrimPrefix(tok, "\n")
		p.state = coChangeStateFiles
	}
	if norm := normalizeCoChangePath(tok); norm != "" && !isIgnoredCoChangePath(norm) {
		p.seen[norm] = struct{}{}
	}
	return nil
}

func parseCoChangeLogStream(r io.Reader) (*coChangeAcc, int, error) {
	p := &coChangeLogParser{
		acc:  &coChangeAcc{files: map[string]FileDelta{}, pairs: map[coChangePairKey]PairDelta{}},
		seen: map[string]struct{}{},
	}
	sc := bufio.NewScanner(r)
	sc.Split(scanCoChangeNull)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		if err := p.step(sc.Text()); err != nil {
			return nil, 0, err
		}
	}
	if p.inCommit {
		p.acc.flushCommit(p.commitTS, p.seen)
	}
	return p.acc, p.commitCount, sc.Err()
}

func normalizeCoChangePath(raw string) string {
	for i := 0; i < len(raw); i++ {
		if raw[i] < 0x20 || raw[i] == 0x7f {
			return ""
		}
	}
	s := strings.TrimSpace(strings.ReplaceAll(raw, `\`, "/"))
	if s == "" {
		return ""
	}
	cleaned := path.Clean(s)
	cleaned = strings.TrimPrefix(cleaned, "./")
	if cleaned == "" || cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.HasPrefix(cleaned, "/") {
		return ""
	}
	return cleaned
}

func isIgnoredCoChangePath(p string) bool {
	if p == ".agents/scratch" || strings.HasPrefix(p, ".agents/scratch/") {
		return true
	}
	if p == ".git" || strings.HasPrefix(p, ".git/") {
		return true
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "vendor" || seg == "node_modules" || seg == ".git" {
			return true
		}
	}
	return ignoredLockfileBasenames[path.Base(p)]
}

type coChangePairKey struct {
	a, b string
}

type coChangeAcc struct {
	files map[string]FileDelta
	pairs map[coChangePairKey]PairDelta
}

func (a *coChangeAcc) flushCommit(ts int64, seen map[string]struct{}) {
	if len(seen) == 0 || len(seen) > MaxFilesPerCommit {
		return
	}
	files := make([]string, 0, len(seen))
	for f := range seen {
		files = append(files, f)
	}
	sort.Strings(files)
	for _, f := range files {
		cur := a.files[f]
		cur.File = f
		cur.Commits++
		if ts > cur.LastCommitTS {
			cur.LastCommitTS = ts
		}
		a.files[f] = cur
	}
	for i := 0; i < len(files); i++ {
		for j := i + 1; j < len(files); j++ {
			k := coChangePairKey{a: files[i], b: files[j]}
			cur := a.pairs[k]
			cur.FileA = k.a
			cur.FileB = k.b
			cur.CoCommits++
			if ts > cur.LastCommitTS {
				cur.LastCommitTS = ts
			}
			a.pairs[k] = cur
		}
	}
}

func (a *coChangeAcc) sortedFiles() []FileDelta {
	if len(a.files) == 0 {
		return nil
	}
	out := make([]FileDelta, 0, len(a.files))
	for _, f := range a.files {
		out = append(out, f)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].File < out[j].File })
	return out
}

func (a *coChangeAcc) sortedPairs() []PairDelta {
	if len(a.pairs) == 0 {
		return nil
	}
	out := make([]PairDelta, 0, len(a.pairs))
	for _, p := range a.pairs {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].FileA != out[j].FileA {
			return out[i].FileA < out[j].FileA
		}
		return out[i].FileB < out[j].FileB
	})
	return out
}
