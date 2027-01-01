package gate

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/kesokaj/fyr/internal/check"
	"github.com/kesokaj/fyr/internal/models"
	"github.com/kesokaj/fyr/internal/search"
	"github.com/kesokaj/fyr/internal/trail"
)

const (
	landWorktreeDirName  = "land-wt"
	landWorktreeLockName = "land-wt.lock"
)

// LandOptions configures deterministic squash-landing of a branch onto main.
type LandOptions struct {
	Dir             string
	Branch          string
	Message         string
	Home            string
	RealHome        string
	AgyPath         string
	Env             func(string) string
	Vocab           check.Vocabulary
	Timeout         time.Duration
	Lease           []string
	LeaseFile       string
	MaxFiles        int
	MaxLines        int
	Judge           string
	JudgeModel      string
	JudgePanel      bool
	PanelConsensus  string
	JudgeModels     []string
	WorkerModel     string
	WorkerSessionID string
	JudgeRunner     func(context.Context, JudgeRequest) (JudgeResult, error)
	PanelResolver   func(context.Context, models.ResolveRoleOptions, int, []string) (models.PanelPickResult, error)
	RecordVerdict   func(JudgeVerdictRecord) error
}

// LandReport summarizes a Land attempt.
type LandReport struct {
	OK         bool          `json:"ok"`
	MainRoot   string        `json:"mainRoot"`
	Target     string        `json:"targetBranch"`
	Branch     string        `json:"branch"`
	LandCommit string        `json:"landCommit,omitempty"`
	BranchDel  bool          `json:"branchDeleted"`
	StampPath  string        `json:"stampPath,omitempty"`
	Detail     string        `json:"detail,omitempty"`
	Gate       *GateReport   `json:"gate,omitempty"`
	Verify     *VerifyReport `json:"verify,omitempty"`
}

type landCtx struct {
	root                string
	mainBranch          string
	baseHead            string
	msg                 string
	snap                checkoutSnapshot
	landStatusHash      string
	extraAllowedScratch []string
}

// Land runs deterministic Gate checks on opts.Branch, squash-merges into a
// detached scratch worktree, runs Verify (and any Judge check against the fresh
// verify.stamp) there, fast-forwards the current branch, deletes opts.Branch,
// and refreshes verify.stamp on the main checkout.
func Land(ctx context.Context, opts LandOptions) (LandReport, error) {
	if err := validateLandJudgePanelOptions(opts); err != nil {
		return LandReport{Branch: opts.Branch, Detail: search.Printable(err.Error())}, err
	}
	lc, err := prepareLand(ctx, opts)
	if err != nil {
		return LandReport{Branch: opts.Branch, Detail: search.Printable(err.Error())}, err
	}
	rep := LandReport{MainRoot: lc.root, Target: lc.mainBranch, Branch: opts.Branch}
	gateOpts := GateOptions{
		Dir: lc.root, Target: opts.Branch, BranchOnly: true, Base: lc.baseHead, Home: opts.Home, RealHome: opts.RealHome, AgyPath: opts.AgyPath, Env: opts.Env,
		Lease: opts.Lease, LeaseFile: opts.LeaseFile, MaxFiles: opts.MaxFiles, MaxLines: opts.MaxLines,
		JudgeModel: opts.JudgeModel, WorkerModel: opts.WorkerModel, WorkerSessionID: opts.WorkerSessionID,
		JudgeRunner: opts.JudgeRunner, RecordVerdict: opts.RecordVerdict,
	}
	gateRep, err := Gate(ctx, gateOpts)
	rep.Gate = &gateRep
	if err != nil {
		rep.Detail = summarizeLandFailure(rep, err)
		return rep, err
	}
	gatedHead := gateRep.Head
	if gatedHead == "" {
		err = refusef("gate returned empty head for branch %s", opts.Branch)
		rep.Detail = search.Printable(err.Error())
		return rep, err
	}
	gateOpts.Judge = opts.Judge
	gateOpts.JudgePanel = opts.JudgePanel
	gateOpts.PanelConsensus = opts.PanelConsensus
	gateOpts.JudgeModels = opts.JudgeModels
	gateOpts.PanelResolver = opts.PanelResolver
	landCommit, verifyRep, judgeRep, err := verifyInScratchWorktree(ctx, lc, gatedHead, opts, gateOpts)
	rep.Verify = verifyRep
	mergeGateJudgeReport(rep.Gate, judgeRep, err)
	if err != nil {
		rep.Detail = summarizeLandFailure(rep, err)
		return rep, err
	}
	return finishLand(ctx, lc, opts.Branch, gatedHead, landCommit, &rep)
}

func prepareLand(ctx context.Context, opts LandOptions) (landCtx, error) {
	if strings.TrimSpace(opts.Branch) == "" {
		return landCtx{}, refusef("missing branch name")
	}
	lc, err := prepareMainLandCtx(ctx, opts.Dir, nil, opts.Branch)
	if err != nil {
		return landCtx{}, err
	}
	lc.msg, err = resolveLandMessage(opts)
	return lc, err
}

func prepareMainLandCtx(ctx context.Context, dir string, extraAllowedScratch []string, branches ...string) (landCtx, error) {
	if dir == "" {
		dir = "."
	}
	mainRoot, top, err := trail.Roots(dir)
	if err != nil {
		return landCtx{}, refusef("resolve checkout root: %v", err)
	}
	if mainRoot != "" && top != mainRoot {
		return landCtx{}, refusef("land must run from main checkout %s, not %s", mainRoot, top)
	}
	branch, err := gitLine(ctx, top, "symbolic-ref", "--short", "-q", "HEAD")
	if err != nil || branch == "" {
		return landCtx{}, refusef("main checkout HEAD is detached")
	}
	if err := validateMainLandBranches(branch, branches); err != nil {
		return landCtx{}, err
	}
	if dirty, err := landCheckoutDirty(ctx, top, extraAllowedScratch); err != nil {
		return landCtx{}, err
	} else if dirty {
		return landCtx{}, refusef("main checkout is dirty; commit or clean before landing")
	}
	for _, b := range branches {
		if err := checkBranchPreconditions(ctx, top, b); err != nil {
			return landCtx{}, err
		}
	}
	snap, err := takeSnapshot(ctx, top)
	if err != nil {
		return landCtx{}, err
	}
	statusHash, err := landFilteredStatusHash(ctx, top, extraAllowedScratch)
	return landCtx{root: top, mainBranch: branch, baseHead: snap.head, snap: snap, landStatusHash: statusHash, extraAllowedScratch: extraAllowedScratch}, err
}

func checkBranchPreconditions(ctx context.Context, root, branch string) error {
	if _, err := verifyCommitRef(ctx, root, "refs/heads/"+branch); err != nil {
		return refusef("local branch %q does not exist", branch)
	}
	if wt, ok, err := branchCheckedOutAt(ctx, root, branch); err != nil {
		return err
	} else if ok {
		return refusef("branch %s is checked out in worktree %s; remove or detach it first", branch, wt)
	}
	if gitConfigValue(ctx, root, "user.name") == "" || gitConfigValue(ctx, root, "user.email") == "" {
		return refusef("git user.name and user.email must be configured")
	}
	return checkScratchNoSymlinks(root)
}

func branchCheckedOutAt(ctx context.Context, root, branch string) (string, bool, error) {
	out, err := gitBytes(ctx, root, "worktree", "list", "--porcelain")
	if err != nil {
		return "", false, err
	}
	targetRef := "refs/heads/" + branch
	var curWT string
	for _, line := range strings.Split(string(out), "\n") {
		if strings.HasPrefix(line, "worktree ") {
			curWT = strings.TrimPrefix(line, "worktree ")
		} else if line == "branch "+targetRef && curWT != "" {
			return curWT, true, nil
		}
	}
	return "", false, nil
}

func resolveLandMessage(opts LandOptions) (string, error) {
	msg := strings.TrimSpace(opts.Message)
	if msg == "" {
		msg = "squash: land " + opts.Branch
	}
	if key, bad := hasForbiddenTrailer(msg); bad {
		return "", refusef("commit message contains forbidden trailer %s:", key)
	}
	return msg, nil
}

func verifyInScratchWorktree(ctx context.Context, lc landCtx, gatedHead string, opts LandOptions, judgeOpts GateOptions) (string, *VerifyReport, *GateReport, error) {
	wtDir, release, err := landWorktreeDir(ctx, lc.root, lc.baseHead)
	if err != nil {
		return "", nil, nil, err
	}
	defer release()
	landCommit, err := commitSquashInWorktree(ctx, lc, wtDir, gatedHead)
	if err != nil {
		return "", nil, nil, err
	}
	vRep, err := Verify(ctx, VerifyOptions{Dir: wtDir, Home: opts.Home, Vocab: opts.Vocab, Timeout: opts.Timeout})
	if err != nil || strings.TrimSpace(judgeOpts.Judge) == "" {
		return landCommit, &vRep, nil, err
	}
	var jRep GateReport
	jTgt := gateTarget{
		mainRoot:  lc.root,
		wtRoot:    wtDir,
		branch:    opts.Branch,
		head:      landCommit,
		base:      lc.baseHead,
		mergeBase: lc.baseHead,
	}
	jErr := applyGateJudge(ctx, judgeOpts, jTgt, &jRep)
	return landCommit, &vRep, &jRep, jErr
}

func landWorktreeDir(ctx context.Context, root, commit string) (string, func(), error) {
	if err := checkScratchNoSymlinks(root); err != nil {
		return "", nil, err
	}
	lockFile, locked, err := tryLockLandWorktree(root)
	if err != nil {
		return "", nil, err
	}
	scratchDir := filepath.Join(root, ".agents", "scratch")
	if !locked {
		return fallbackTempLandWorktree(ctx, root, scratchDir, commit)
	}
	wtDir := filepath.Join(scratchDir, landWorktreeDirName)
	if err := ensureLandWorktreeNotSymlink(wtDir); err != nil {
		releaseLandLock(lockFile)
		return "", nil, err
	}
	if err := preparePersistentLandWorktree(ctx, root, wtDir, commit); err != nil {
		releaseLandLock(lockFile)
		return fallbackTempLandWorktree(ctx, root, scratchDir, commit)
	}
	var once sync.Once
	release := func() { once.Do(func() { releaseLandLock(lockFile) }) }
	return wtDir, release, nil
}

func tryLockLandWorktree(root string) (*os.File, bool, error) {
	dirRoot, err := openScratchRoot(root)
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = dirRoot.Close() }()
	if info, err := dirRoot.Lstat(landWorktreeLockName); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return nil, false, refusef("land worktree lock %s is not a regular file", landWorktreeLockName)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, false, err
	}
	f, err := dirRoot.OpenFile(landWorktreeLockName, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, false, err
	}
	fInfo, fErr := f.Stat()
	lInfo, lErr := dirRoot.Lstat(landWorktreeLockName)
	if fErr != nil || lErr != nil || !fInfo.Mode().IsRegular() || lInfo.Mode()&os.ModeSymlink != 0 || !os.SameFile(lInfo, fInfo) {
		_ = f.Close()
		return nil, false, refusef("land worktree lock %s is not a regular file", landWorktreeLockName)
	}
	locked, err := lockVerifyFile(f)
	if err != nil || !locked {
		_ = f.Close()
		return nil, false, err
	}
	return f, true, nil
}

func releaseLandLock(f *os.File) {
	if f == nil {
		return
	}
	unlockVerifyFile(f)
	_ = f.Close()
}

func ensureLandWorktreeNotSymlink(wtDir string) error {
	info, err := os.Lstat(wtDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return refusef("land worktree path %s is a symlink", wtDir)
	}
	return nil
}

func preparePersistentLandWorktree(ctx context.Context, root, wtDir, commit string) error {
	if isRegisteredLandWorktree(ctx, root, wtDir) {
		if _, err := gitBytes(ctx, wtDir, "checkout", "-f", "--detach", commit); err != nil {
			return err
		}
		_, err := gitBytes(ctx, wtDir, "clean", "-ffdx")
		return err
	}
	if _, err := os.Lstat(wtDir); err == nil {
		_ = removeWorktree(ctx, root, wtDir)
		if err := os.RemoveAll(wtDir); err != nil {
			return err
		}
	}
	if _, err := gitBytes(ctx, root, "worktree", "prune"); err != nil {
		return err
	}
	_, err := gitBytes(ctx, root, "worktree", "add", "--detach", wtDir, commit)
	return err
}

func isRegisteredLandWorktree(ctx context.Context, root, wtDir string) bool {
	if !hasLandWorktreeGitFile(wtDir) || !isLandWorktreeListed(ctx, root, wtDir) {
		return false
	}
	inside, err := gitLine(ctx, wtDir, "rev-parse", "--is-inside-work-tree")
	return err == nil && inside == "true"
}

func hasLandWorktreeGitFile(wtDir string) bool {
	info, err := os.Lstat(wtDir)
	if err != nil || !info.IsDir() {
		return false
	}
	gitFile, err := os.Lstat(filepath.Join(wtDir, ".git"))
	return err == nil && gitFile.Mode()&os.ModeSymlink == 0 && gitFile.Mode().IsRegular()
}

func isLandWorktreeListed(ctx context.Context, root, wtDir string) bool {
	out, err := gitBytes(ctx, root, "worktree", "list", "--porcelain")
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(out), "\n") {
		if p, ok := strings.CutPrefix(line, "worktree "); ok && trail.SameDir(p, wtDir) {
			return true
		}
	}
	return false
}

func fallbackTempLandWorktree(ctx context.Context, root, scratchDir, commit string) (string, func(), error) {
	wtDir, err := os.MkdirTemp(scratchDir, landWorktreeDirName+"-*")
	if err != nil {
		return "", nil, err
	}
	if _, err := gitBytes(ctx, root, "worktree", "add", "--detach", wtDir, commit); err != nil {
		_ = removeWorktree(context.Background(), root, wtDir)
		_ = os.RemoveAll(wtDir)
		return "", nil, err
	}
	var once sync.Once
	release := func() {
		once.Do(func() {
			_ = removeWorktree(context.Background(), root, wtDir)
			_ = os.RemoveAll(wtDir)
		})
	}
	return wtDir, release, nil
}

func landCheckoutDirty(ctx context.Context, root string, extraAllowedScratch []string) (bool, error) {
	dirty, err := checkoutDirty(ctx, root)
	if err != nil || !dirty {
		return dirty, err
	}
	if _, err := gitBytes(ctx, root, "diff", "--quiet"); err != nil {
		return true, nil
	}
	if _, err := gitBytes(ctx, root, "diff", "--cached", "--quiet"); err != nil {
		return true, nil
	}
	out, err := gitBytes(ctx, root, "status", "--porcelain=v1", "-z", "--untracked-files=all")
	if err != nil {
		return true, err
	}
	for _, entry := range bytes.Split(out, []byte{0}) {
		if len(entry) > 0 && !isAllowedLandScratchEntry(string(entry), extraAllowedScratch) {
			return true, nil
		}
	}
	return false, nil
}

func isAllowedLandScratchEntry(entry string, extraAllowedScratch []string) bool {
	if entry == "?? "+StampRelPath || entry == "?? .agents/scratch/stop-nudge.stamp" || isLandWorktreeStatusEntry(entry) {
		return true
	}
	rel, ok := strings.CutPrefix(entry, "?? ")
	return ok && strings.HasPrefix(rel, ".agents/scratch/") && slices.Contains(extraAllowedScratch, rel)
}

func isLandWorktreeStatusEntry(entry string) bool {
	const prefix = "?? .agents/scratch/" + landWorktreeDirName
	if entry == "?? .agents/scratch/"+landWorktreeLockName || entry == prefix+"/" || strings.HasPrefix(entry, prefix+"/") {
		return true
	}
	rest, ok := strings.CutPrefix(entry, prefix+"-")
	slash := strings.IndexByte(rest, '/')
	return ok && slash > 0 && strings.TrimFunc(rest[:slash], func(r rune) bool { return r >= '0' && r <= '9' }) == ""
}

func landFilteredStatusHash(ctx context.Context, root string, extraAllowedScratch []string) (string, error) {
	out, err := gitBytes(ctx, root, "status", "--porcelain=v1", "-z", "--untracked-files=all")
	if err != nil {
		return "", err
	}
	h := sha256.New()
	for _, entry := range bytes.Split(out, []byte{0}) {
		if len(entry) == 0 || isAllowedLandScratchEntry(string(entry), extraAllowedScratch) {
			continue
		}
		h.Write(entry)
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func landCheckoutUnchanged(ctx context.Context, root string, snap checkoutSnapshot, beforeHash string, extraAllowedScratch []string) error {
	err := checkoutUnchanged(ctx, root, snap)
	if err == nil || !errors.Is(err, ErrRefused) {
		return err
	}
	now, snapErr := takeSnapshot(ctx, root)
	if snapErr != nil {
		return snapErr
	}
	if now.raw.Head != snap.raw.Head || now.raw.Branch != snap.raw.Branch {
		return err
	}
	afterHash, hashErr := landFilteredStatusHash(ctx, root, extraAllowedScratch)
	if hashErr != nil {
		return hashErr
	}
	if afterHash != beforeHash {
		return err
	}
	return nil
}

func commitSquashInWorktree(ctx context.Context, lc landCtx, wtDir, gatedHead string) (string, error) {
	if _, err := gitBytes(ctx, wtDir, "merge", "--squash", "--no-commit", "--", gatedHead); err != nil {
		return "", failf("squash merge failed: %v", err)
	}
	if _, err := gitBytes(ctx, wtDir, "commit", "-m", lc.msg); err != nil {
		return "", err
	}
	return gitLine(ctx, wtDir, "rev-parse", "HEAD")
}

func mergeGateJudgeReport(dst, src *GateReport, err error) {
	if dst == nil || src == nil {
		return
	}
	dst.JudgeModel = src.JudgeModel
	dst.JudgeVerdict = src.JudgeVerdict
	dst.JudgeFallback = src.JudgeFallback
	dst.DiffTruncated = src.DiffTruncated
	dst.JudgePanel = src.JudgePanel
	dst.Findings = append(dst.Findings, src.Findings...)
	if err != nil {
		dst.OK = false
	}
}

func finishLand(ctx context.Context, lc landCtx, branch, gatedHead, landCommit string, rep *LandReport) (LandReport, error) {
	fail := func(err error) (LandReport, error) {
		rep.Detail = search.Printable(err.Error())
		return *rep, err
	}
	if err := landCheckoutUnchanged(ctx, lc.root, lc.snap, lc.landStatusHash, lc.extraAllowedScratch); err != nil {
		return fail(err)
	}
	curHead, err := verifyCommitRef(ctx, lc.root, "refs/heads/"+branch)
	if err != nil {
		return fail(refusef("verify branch %s head: %v", branch, err))
	}
	if curHead != gatedHead {
		return fail(refusef("branch %s changed during land (%s != %s)", branch, curHead[:min(12, len(curHead))], gatedHead[:min(12, len(gatedHead))]))
	}
	if _, err := gitBytes(ctx, lc.root, "merge", "--ff-only", landCommit); err != nil {
		return fail(err)
	}
	rep.LandCommit = landCommit
	if _, err := gitBytes(ctx, lc.root, "update-ref", "-d", "refs/heads/"+branch, gatedHead); err != nil {
		return fail(err)
	}
	rep.BranchDel = true
	if rep.Verify != nil {
		stampPath, err := refreshMainStamp(ctx, lc.root, lc.mainBranch, landCommit, rep.Verify)
		if err != nil {
			return fail(err)
		}
		rep.StampPath = stampPath
	}
	rep.OK = true
	return *rep, nil
}

func summarizeLandFailure(rep LandReport, err error) string {
	if rep.Verify != nil {
		for _, s := range rep.Verify.Steps {
			if !s.OK {
				detail := firstLineCompact(s.Detail, 300)
				if detail != "" {
					return fmt.Sprintf("verify %s failed: %s", s.Name, detail)
				}
				return fmt.Sprintf("verify %s failed", s.Name)
			}
		}
	}
	if rep.Gate != nil && len(rep.Gate.Findings) > 0 {
		parts := make([]string, 0, min(len(rep.Gate.Findings), 3))
		for _, f := range rep.Gate.Findings {
			if len(parts) >= 3 {
				break
			}
			if f.Path != "" {
				parts = append(parts, fmt.Sprintf("[%s] %s: %s", f.Check, f.Path, search.Printable(f.Detail)))
			} else {
				parts = append(parts, fmt.Sprintf("[%s] %s", f.Check, search.Printable(f.Detail)))
			}
		}
		return strings.Join(parts, "; ")
	}
	if err != nil {
		return firstLineCompact(err.Error(), 300)
	}
	return "land failed"
}

func firstLineCompact(raw string, maxLen int) string {
	s := strings.TrimSpace(search.Printable(raw))
	if idx := strings.IndexByte(s, '\n'); idx >= 0 {
		s = strings.TrimSpace(s[:idx])
	}
	if maxLen > 0 && len(s) > maxLen {
		return string(trail.TruncateUTF8Bytes([]byte(s), maxLen)) + "..."
	}
	return s
}

func refreshMainStamp(ctx context.Context, root, branch, head string, vRep *VerifyReport) (string, error) {
	st, err := search.ComputeGoTreeState(root)
	if err != nil {
		return "", err
	}
	gitCur, err := computeGitTreeDigest(ctx, root)
	if err != nil {
		return "", err
	}
	if vRep.GitTreeSHA256 != "" && gitCur != vRep.GitTreeSHA256 {
		return "", refusef("post-land tree digest mismatch (%s != %s)", shortVerifyDigest(gitCur), shortVerifyDigest(vRep.GitTreeSHA256))
	}
	treeSHA := selectVerifyTreeDigest(isGoWorkspace(root, st), st.TreeSHA256, gitCur)
	if treeSHA != vRep.TreeSHA256 {
		return "", refusef("post-land tree digest mismatch (%s != %s)", shortVerifyDigest(treeSHA), shortVerifyDigest(vRep.TreeSHA256))
	}
	return WriteStamp(root, Stamp{
		TreeSHA256:    treeSHA,
		GitTreeSHA256: gitCur,
		UpdatedAt:     vRep.UpdatedAt,
		Branch:        branch,
		Head:          head,
		OK:            true,
	})
}
