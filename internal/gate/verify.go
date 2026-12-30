package gate

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kesokaj/fyr/internal/check"
	"github.com/kesokaj/fyr/internal/search"
	"github.com/kesokaj/fyr/internal/trail"
)

const (
	defaultVerifyTimeout  = 30 * time.Minute
	verifyTestParallelEnv = "FYR_VERIFY_TEST_P"
	minVerifyTestParallel = 1
	maxVerifyTestParallel = 64
)

// VerifyOptions configures Verify.
type VerifyOptions struct {
	Dir          string
	Home         string
	Vocab        check.Vocabulary
	Timeout      time.Duration
	TestCmd      string
	TestParallel int
	IfFresh      bool
	Now          func() time.Time
}

// StepResult records one deterministic verification step.
type StepResult struct {
	Name       string `json:"name"`
	OK         bool   `json:"ok"`
	DurationMs int64  `json:"durationMs"`
	Detail     string `json:"detail,omitempty"`
}

// VerifyReport summarizes a Verify run.
type VerifyReport struct {
	OK            bool         `json:"ok"`
	Skipped       string       `json:"skipped,omitempty"`
	Root          string       `json:"root"`
	Branch        string       `json:"branch,omitempty"`
	Head          string       `json:"head,omitempty"`
	TreeSHA256    string       `json:"treeSha256"`
	GitTreeSHA256 string       `json:"gitTreeSha256,omitempty"`
	StampPath     string       `json:"stampPath,omitempty"`
	UpdatedAt     string       `json:"updatedAt,omitempty"`
	Steps         []StepResult `json:"steps"`
}

// Verify runs deterministic repo checks and writes StampRelPath iff all pass
// and the source tree did not change mid-run.
func Verify(ctx context.Context, opts VerifyOptions) (VerifyReport, error) {
	if opts.IfFresh && strings.TrimSpace(opts.TestCmd) != "" {
		return VerifyReport{}, refusef("--if-fresh cannot be combined with --test")
	}
	testArgv, err := parseOptionalTestArgv(opts.TestCmd)
	if err != nil {
		return VerifyReport{}, err
	}
	testParallel, err := resolveVerifyTestParallel(opts.TestParallel, os.Getenv, runtime.NumCPU())
	if err != nil {
		return VerifyReport{}, err
	}
	rep, top, err := initVerify(ctx, opts)
	if err != nil {
		return rep, err
	}
	if freshRep, ok := tryFreshVerifyReport(ctx, top, opts, rep); ok {
		return freshRep, nil
	}
	goBefore, err := search.ComputeGoTreeState(top)
	if err != nil {
		return rep, err
	}
	gitBefore, err := computeGitTreeDigest(ctx, top)
	if err != nil {
		return rep, err
	}
	isGo := isGoWorkspace(top, goBefore)
	rep.GitTreeSHA256 = gitBefore
	rep.TreeSHA256 = selectVerifyTreeDigest(isGo, goBefore.TreeSHA256, gitBefore)
	rep.Branch = goBefore.Branch

	releaseLock, err := acquireVerifyLock(top, rep.TreeSHA256, opts.Now)
	if err != nil {
		return rep, err
	}
	defer releaseLock()

	if err := runVerifySteps(ctx, top, opts, testArgv, testParallel, &rep); err != nil {
		return rep, joinRemoveStaleStamp(top, err)
	}
	if err := checkTreeUnchangedAfterVerify(ctx, top, isGo, goBefore.TreeSHA256, gitBefore); err != nil {
		return rep, joinRemoveStaleStamp(top, err)
	}
	return finishVerify(top, opts, rep)
}

func tryFreshVerifyReport(ctx context.Context, top string, opts VerifyOptions, rep VerifyReport) (VerifyReport, bool) {
	if !opts.IfFresh {
		return VerifyReport{}, false
	}
	st, err := ReadStamp(top)
	if err != nil || !isStampFreshStrict(ctx, top, st) {
		return VerifyReport{}, false
	}
	rep.OK = true
	rep.Skipped = "fresh"
	rep.StampPath = filepath.Join(top, filepath.FromSlash(StampRelPath))
	rep.TreeSHA256 = st.TreeSHA256
	rep.GitTreeSHA256 = st.GitTreeSHA256
	rep.Branch = st.Branch
	if rep.Head == "" {
		rep.Head = st.Head
	}
	rep.UpdatedAt = st.UpdatedAt
	return rep, true
}

func isStampFreshStrict(ctx context.Context, top string, st Stamp) bool {
	if !st.OK || st.GitTreeSHA256 == "" {
		return false
	}
	fresh, err := isStampFresh(ctx, top, st)
	if err != nil || !fresh {
		return false
	}
	gitCur, err := computeGitTreeDigest(ctx, top)
	if err != nil {
		return false
	}
	return st.GitTreeSHA256 == gitCur
}

func isGoWorkspace(top string, st search.GoTreeState) bool {
	return st.GoFileCount > 0 || hasGoMod(top) || hasGoWork(top)
}

func selectVerifyTreeDigest(isGo bool, goSHA, gitSHA string) string {
	if isGo {
		return goSHA
	}
	return gitSHA
}

func checkTreeUnchangedAfterVerify(ctx context.Context, top string, isGo bool, goBefore, gitBefore string) error {
	if isGo {
		goAfter, err := search.ComputeGoTreeState(top)
		if err != nil {
			return err
		}
		if goAfter.TreeSHA256 != goBefore {
			return refusef("tree changed during verify (%s != %s)", shortVerifyDigest(goBefore), shortVerifyDigest(goAfter.TreeSHA256))
		}
	}
	gitAfter, err := computeGitTreeDigest(ctx, top)
	if err != nil {
		return err
	}
	if gitAfter != gitBefore {
		return refusef("tree changed during verify (%s != %s)", shortVerifyDigest(gitBefore), shortVerifyDigest(gitAfter))
	}
	return nil
}

func shortVerifyDigest(s string) string {
	if len(s) > 12 {
		return s[:12]
	}
	return s
}

func joinRemoveStaleStamp(top string, err error) error {
	if rmErr := removeStaleStamp(top); rmErr != nil {
		return errors.Join(err, fmt.Errorf("remove stale stamp: %w", rmErr))
	}
	return err
}

func initVerify(ctx context.Context, opts VerifyOptions) (VerifyReport, string, error) {
	dir := opts.Dir
	if dir == "" {
		dir = "."
	}
	_, top, err := trail.Roots(dir)
	if err != nil {
		return VerifyReport{}, "", refusef("resolve checkout root: %v", err)
	}
	if err := checkScratchNoSymlinks(top); err != nil {
		return VerifyReport{Root: top}, "", err
	}
	if err := ensureStampNotSymlink(top); err != nil {
		return VerifyReport{Root: top}, "", err
	}
	if err := ensureVerifyLockNotSymlink(top); err != nil {
		return VerifyReport{Root: top}, "", err
	}
	head, _ := gitLine(ctx, top, "rev-parse", "HEAD")
	return VerifyReport{Root: top, Head: head}, top, nil
}

func finishVerify(top string, opts VerifyOptions, rep VerifyReport) (VerifyReport, error) {
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	updatedAt := nowFn().UTC().Format(time.RFC3339)
	st := Stamp{
		TreeSHA256:    rep.TreeSHA256,
		GitTreeSHA256: rep.GitTreeSHA256,
		UpdatedAt:     updatedAt,
		Branch:        rep.Branch,
		Head:          rep.Head,
		OK:            true,
	}
	stampPath, err := WriteStamp(top, st)
	if err != nil {
		return rep, err
	}
	rep.OK = true
	rep.StampPath = stampPath
	rep.UpdatedAt = updatedAt
	return rep, nil
}

func runVerifySteps(ctx context.Context, top string, opts VerifyOptions, testArgv []string, testParallel int, rep *VerifyReport) error {
	timeout := verifyEffectiveTimeout(opts.Timeout)
	if hasGoWork(top) {
		if err := runGoWorkSteps(ctx, top, timeout, testParallel, rep); err != nil {
			return err
		}
	} else if hasGoMod(top) {
		if err := runGoModSteps(ctx, top, timeout, testParallel, rep); err != nil {
			return err
		}
	}
	if len(testArgv) > 0 {
		tctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		if err := runCmdStep(tctx, top, rep, "test", testArgv[0], testArgv[1:]...); err != nil {
			return err
		}
	}
	return runCheckStep(top, opts, rep)
}

func resolveVerifyTestParallel(opt int, env func(string) string, numCPU int) (int, error) {
	if opt != 0 {
		if opt < minVerifyTestParallel || opt > maxVerifyTestParallel {
			return 0, refusef("TestParallel %d out of range [%d..%d]", opt, minVerifyTestParallel, maxVerifyTestParallel)
		}
		return opt, nil
	}
	if env != nil {
		if raw := strings.TrimSpace(env(verifyTestParallelEnv)); raw != "" {
			v, err := strconv.Atoi(raw)
			if err != nil || v < minVerifyTestParallel || v > maxVerifyTestParallel {
				return 0, refusef("%s=%q must be an integer in [%d..%d]", verifyTestParallelEnv, raw, minVerifyTestParallel, maxVerifyTestParallel)
			}
			return v, nil
		}
	}
	return max(2, min(4, numCPU/4)), nil
}

func resolveVerifyIntraTestParallel(testParallel, numCPU int) int {
	if testParallel <= 0 || numCPU <= 0 {
		return 1
	}
	return max(1, min(4, (numCPU*3/4)/testParallel))
}

func verifyEffectiveTimeout(d time.Duration) time.Duration {
	if d <= 0 {
		return defaultVerifyTimeout
	}
	return d
}

func runGoModSteps(ctx context.Context, top string, timeout time.Duration, testParallel int, rep *VerifyReport) error {
	if err := runGofmtStep(ctx, top, rep); err != nil {
		return err
	}
	return runGoVetAndTestConcurrent(ctx, top, timeout, testParallel, rep, "go-vet", "go-test")
}

func runGoWorkSteps(ctx context.Context, top string, timeout time.Duration, testParallel int, rep *VerifyReport) error {
	mods, err := parseGoWorkUseDirs(top)
	if err != nil {
		return err
	}
	if err := runGofmtStep(ctx, top, rep); err != nil {
		return err
	}
	for _, rel := range mods {
		modDir := filepath.Join(top, filepath.FromSlash(rel))
		vetName, testName := "go-vet", "go-test"
		if rel != "." {
			vetName, testName = "go-vet:"+rel, "go-test:"+rel
		}
		if err := runGoVetAndTestConcurrent(ctx, modDir, timeout, testParallel, rep, vetName, testName); err != nil {
			return err
		}
	}
	return nil
}

func runGoVetAndTestConcurrent(ctx context.Context, dir string, timeout time.Duration, testParallel int, rep *VerifyReport, vetName, testName string) error {
	var (
		wg              sync.WaitGroup
		vetRes, testRes StepResult
		vetErr, testErr error
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		vetRes, vetErr = execCmdStep(ctx, dir, vetName, "go", "vet", "./...")
	}()
	go func() {
		defer wg.Done()
		intra := resolveVerifyIntraTestParallel(testParallel, runtime.NumCPU())
		testRes, testErr = execCmdStep(ctx, dir, testName, "go", "test", "-race", "-p", strconv.Itoa(testParallel), "-parallel", strconv.Itoa(intra), "-timeout", timeout.String(), "./...")
	}()
	wg.Wait()
	rep.Steps = append(rep.Steps, vetRes, testRes)
	if vetErr != nil && testErr != nil {
		return errors.Join(vetErr, testErr)
	}
	if vetErr != nil {
		return vetErr
	}
	return testErr
}

const gofmtBatchSize = 200

func runGofmtStep(ctx context.Context, top string, rep *VerifyReport) error {
	start := time.Now()
	files, err := nonHiddenGoFiles(top)
	if err != nil {
		rep.Steps = append(rep.Steps, StepResult{Name: "gofmt", DurationMs: time.Since(start).Milliseconds(), Detail: err.Error()})
		return err
	}
	if len(files) == 0 {
		rep.Steps = append(rep.Steps, StepResult{Name: "gofmt", OK: true, DurationMs: time.Since(start).Milliseconds(), Detail: "no non-hidden .go files"})
		return nil
	}
	unformatted, out, err := runGofmtBatches(ctx, top, files, gofmtBatchSize)
	dt := time.Since(start).Milliseconds()
	if err != nil {
		rep.Steps = append(rep.Steps, StepResult{Name: "gofmt", DurationMs: dt, Detail: out})
		return failf("gofmt failed: %s", out)
	}
	if len(unformatted) > 0 {
		joined := strings.Join(unformatted, "\n")
		rep.Steps = append(rep.Steps, StepResult{Name: "gofmt", DurationMs: dt, Detail: joined})
		return failf("gofmt unformatted files:\n%s", joined)
	}
	rep.Steps = append(rep.Steps, StepResult{Name: "gofmt", OK: true, DurationMs: dt})
	return nil
}

func runGofmtBatches(ctx context.Context, top string, files []string, batchSize int) ([]string, string, error) {
	if batchSize <= 0 {
		batchSize = gofmtBatchSize
	}
	var unformatted []string
	for i := 0; i < len(files); i += batchSize {
		end := min(i+batchSize, len(files))
		args := append([]string{"-l", "--"}, files[i:end]...)
		out, err := runTool(ctx, top, "gofmt", args...)
		if err != nil {
			return nil, out, err
		}
		for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
			if line = strings.TrimSpace(line); line != "" {
				unformatted = append(unformatted, line)
			}
		}
	}
	return unformatted, "", nil
}

func nonHiddenGoFiles(top string) ([]string, error) {
	var files []string
	err := filepath.WalkDir(top, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == top {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		name := d.Name()
		if d.IsDir() {
			if strings.HasPrefix(name, ".") || name == "vendor" {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(name, ".go") {
			rel, relErr := filepath.Rel(top, path)
			if relErr != nil {
				return relErr
			}
			files = append(files, filepath.ToSlash(rel))
		}
		return nil
	})
	sort.Strings(files)
	return files, err
}

func execCmdStep(ctx context.Context, top, name, bin string, args ...string) (StepResult, error) {
	start := time.Now()
	out, err := runTool(ctx, top, bin, args...)
	dt := time.Since(start).Milliseconds()
	if err != nil {
		return StepResult{Name: name, DurationMs: dt, Detail: out}, failf("%s failed: %s", name, out)
	}
	return StepResult{Name: name, OK: true, DurationMs: dt}, nil
}

func runCmdStep(ctx context.Context, top string, rep *VerifyReport, name, bin string, args ...string) error {
	step, err := execCmdStep(ctx, top, name, bin, args...)
	rep.Steps = append(rep.Steps, step)
	return err
}

func runTool(ctx context.Context, top, bin string, args ...string) (string, error) {
	var buf bytes.Buffer
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = top
	cmd.Env = withoutGitRepoVars(os.Environ())
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	err := cmd.Run()
	return strings.TrimSpace(buf.String()), err
}

func runCheckStep(top string, opts VerifyOptions, rep *VerifyReport) error {
	start := time.Now()
	var cr check.Report
	var err error
	if opts.Home != "" {
		cr, err = check.Run(top, opts.Vocab, opts.Home)
	} else {
		cr, err = check.Run(top, opts.Vocab)
	}
	dt := time.Since(start).Milliseconds()
	if err != nil {
		rep.Steps = append(rep.Steps, StepResult{Name: "fyr-check", DurationMs: dt, Detail: err.Error()})
		return err
	}
	if len(cr.Findings) > 0 {
		detail := formatCheckFindings(cr.Findings)
		rep.Steps = append(rep.Steps, StepResult{Name: "fyr-check", DurationMs: dt, Detail: detail})
		return failf("fyr check: %d finding(s)\n%s", len(cr.Findings), detail)
	}
	rep.Steps = append(rep.Steps, StepResult{Name: "fyr-check", OK: true, DurationMs: dt})
	return nil
}

func formatCheckFindings(findings []check.Finding) string {
	lines := make([]string, 0, len(findings))
	for _, f := range findings {
		if f.Line > 0 {
			lines = append(lines, fmt.Sprintf("[%s] %s:%d: %s", f.Rule, f.Where, f.Line, f.Text))
		} else {
			lines = append(lines, fmt.Sprintf("[%s] %s: %s", f.Rule, f.Where, f.Text))
		}
	}
	return strings.Join(lines, "\n")
}
