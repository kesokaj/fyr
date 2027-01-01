package gate

import (
	"context"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kesokaj/fyr/internal/check"
	"github.com/kesokaj/fyr/internal/trail"
)

// WaveEntry configures one slice branch inside a wave-staging integration run.
type WaveEntry struct {
	Branch   string   `json:"branch"`
	Message  string   `json:"message,omitempty"`
	Lease    []string `json:"lease,omitempty"`
	MaxFiles int      `json:"maxFiles,omitempty"`
	MaxLines int      `json:"maxLines,omitempty"`
}

// LandWaveOptions configures deterministic multi-stack wave landing onto main.
type LandWaveOptions struct {
	Dir          string
	WaveFile     string
	Entries      []WaveEntry
	Home         string
	RealHome     string
	Vocab        check.Vocabulary
	Timeout      time.Duration
	TestCmd      string
	TestParallel int
}

// LandWaveSliceResult records per-slice staging status inside LandWave.
type LandWaveSliceResult struct {
	Branch       string `json:"branch"`
	StagedCommit string `json:"stagedCommit,omitempty"`
	OK           bool   `json:"ok"`
	Detail       string `json:"detail,omitempty"`
}

// LandWaveReport summarizes a LandWave attempt.
type LandWaveReport struct {
	OK             bool                  `json:"ok"`
	MainRoot       string                `json:"mainRoot"`
	Target         string                `json:"targetBranch"`
	LandCommit     string                `json:"landCommit,omitempty"`
	Slices         []LandWaveSliceResult `json:"slices"`
	FinalVerify    *VerifyReport         `json:"finalVerify,omitempty"`
	BisectedBranch string                `json:"bisectedBranch,omitempty"`
	Detail         string                `json:"detail,omitempty"`
	StampPath      string                `json:"stampPath,omitempty"`
}

type wavePkgInfo struct {
	importPath, relDir string
	imports            []string
}

// LandWave stages disjoint worker branches in land-wt, runs one authoritative Verify,
// fast-forwards main once, deletes wave branches, and refreshes verify.stamp.
func LandWave(ctx context.Context, opts LandWaveOptions) (LandWaveReport, error) {
	testParallel, lc, entries, err := initLandWave(ctx, opts)
	if err != nil {
		return LandWaveReport{Detail: firstLineCompact(err.Error(), 300)}, err
	}
	opts.Entries = entries
	rep := LandWaveReport{MainRoot: lc.root, Target: lc.mainBranch, Slices: make([]LandWaveSliceResult, 0, len(entries))}
	wtDir, release, err := landWorktreeDir(ctx, lc.root, lc.baseHead)
	if err != nil {
		rep.Detail = firstLineCompact(err.Error(), 300)
		return rep, err
	}
	defer release()
	gatedHeads, stagedCommits, err := stageWaveSlices(ctx, lc, wtDir, opts, testParallel, &rep)
	if err != nil {
		return rep, err
	}
	if err := runFinalWaveVerify(ctx, wtDir, opts, testParallel, stagedCommits, &rep); err != nil {
		return rep, err
	}
	release()
	return finishLandWave(ctx, lc, opts.Entries, gatedHeads, stagedCommits[len(stagedCommits)-1], &rep)
}

func initLandWave(ctx context.Context, opts LandWaveOptions) (int, landCtx, []WaveEntry, error) {
	if _, err := parseOptionalTestArgv(opts.TestCmd); err != nil {
		return 0, landCtx{}, nil, err
	}
	testParallel, err := resolveVerifyTestParallel(opts.TestParallel, os.Getenv, runtime.NumCPU())
	if err != nil {
		return 0, landCtx{}, nil, err
	}
	entries, extraAllowedScratch, err := loadWaveEntriesAndScratch(opts)
	if err != nil {
		return 0, landCtx{}, nil, err
	}
	if err := validateWaveEntries(entries); err != nil {
		return 0, landCtx{}, nil, err
	}
	branches := make([]string, len(entries))
	for i, e := range entries {
		branches[i] = e.Branch
	}
	lc, err := prepareMainLandCtx(ctx, opts.Dir, extraAllowedScratch, branches...)
	return testParallel, lc, entries, err
}

func loadWaveEntriesAndScratch(opts LandWaveOptions) ([]WaveEntry, []string, error) {
	if len(opts.Entries) > 0 || strings.TrimSpace(opts.WaveFile) == "" {
		return opts.Entries, nil, nil
	}
	dir := opts.Dir
	if dir == "" {
		dir = "."
	}
	mainRoot, top, err := trail.Roots(dir)
	if err != nil {
		return nil, nil, refusef("resolve checkout root: %v", err)
	}
	if mainRoot != "" && top != mainRoot {
		return nil, nil, refusef("land must run from main checkout %s, not %s", mainRoot, top)
	}
	entries, err := loadWaveManifest(top, opts.WaveFile)
	if err != nil {
		return nil, nil, err
	}
	rel, err := waveAllowedScratchPath(top, opts.WaveFile)
	if err != nil {
		return nil, nil, err
	}
	if rel == "" {
		return entries, nil, nil
	}
	return entries, []string{rel}, nil
}

// waveAllowedScratchPath validates manifestPath as a confined, symlink-rejected
// regular file under .agents/scratch/ via os.OpenRoot and returns its
// slash-normalized repo-relative path, or "" if it is outside .agents/scratch/.
func waveAllowedScratchPath(root, manifestPath string) (string, error) {
	rel, err := waveResolveRelPath(root, manifestPath)
	if err != nil {
		return "", err
	}
	if !strings.HasPrefix(rel, ".agents/scratch/") || len(rel) <= len(".agents/scratch/") {
		return "", nil
	}
	r, err := os.OpenRoot(root)
	if err != nil {
		return "", refusef("open wave manifest root: %v", err)
	}
	defer r.Close()
	if _, err := waveLstatNoSymlinks(r, rel); err != nil {
		return "", err
	}
	return rel, nil
}

func stageWaveSlices(ctx context.Context, lc landCtx, wtDir string, opts LandWaveOptions, testParallel int, rep *LandWaveReport) ([]string, []string, error) {
	gatedHeads, stagedCommits := make([]string, 0, len(opts.Entries)), make([]string, 0, len(opts.Entries))
	for _, entry := range opts.Entries {
		gh, sc, res, err := stageOneWaveSlice(ctx, lc, wtDir, opts, entry, testParallel)
		rep.Slices = append(rep.Slices, res)
		if err != nil {
			rep.Detail = fmt.Sprintf("slice %s: %s", entry.Branch, res.Detail)
			return nil, nil, err
		}
		gatedHeads, stagedCommits = append(gatedHeads, gh), append(stagedCommits, sc)
	}
	return gatedHeads, stagedCommits, nil
}

func stageOneWaveSlice(ctx context.Context, lc landCtx, wtDir string, opts LandWaveOptions, entry WaveEntry, testParallel int) (string, string, LandWaveSliceResult, error) {
	res := LandWaveSliceResult{Branch: entry.Branch}
	fail := func(err error) (string, string, LandWaveSliceResult, error) {
		res.Detail = firstLineCompact(err.Error(), 300)
		return "", "", res, err
	}
	gateRep, err := Gate(ctx, GateOptions{
		Dir: lc.root, Target: entry.Branch, BranchOnly: true, Base: lc.baseHead, Home: opts.Home, RealHome: opts.RealHome,
		Lease: entry.Lease, MaxFiles: entry.MaxFiles, MaxLines: entry.MaxLines,
	})
	if err != nil {
		res.Detail = summarizeLandFailure(LandReport{Gate: &gateRep}, err)
		return "", "", res, err
	}
	if gateRep.Head == "" {
		return fail(refusef("gate returned empty head for branch %s", entry.Branch))
	}
	prevHead, err := gitLine(ctx, wtDir, "rev-parse", "HEAD")
	if err != nil {
		return fail(err)
	}
	sliceLC := lc
	if sliceLC.msg, err = resolveLandMessage(LandOptions{Branch: entry.Branch, Message: entry.Message}); err != nil {
		return fail(err)
	}
	stagedCommit, err := commitSquashInWorktree(ctx, sliceLC, wtDir, gateRep.Head)
	if err != nil {
		return fail(err)
	}
	res.StagedCommit = stagedCommit
	changed, err := waveChangedFiles(ctx, wtDir, prevHead, stagedCommit)
	if err != nil {
		return fail(err)
	}
	if err := runWaveSliceFastVerify(ctx, wtDir, opts, testParallel, changed); err != nil {
		return fail(err)
	}
	res.OK = true
	return gateRep.Head, stagedCommit, res, nil
}

func waveChangedFiles(ctx context.Context, wtDir, prevHead, curHead string) ([]string, error) {
	out, err := gitBytes(ctx, wtDir, "diff", "--name-only", "-z", prevHead+".."+curHead)
	if err != nil {
		return nil, err
	}
	files := strings.FieldsFunc(string(out), func(r rune) bool { return r == 0 })
	for i, f := range files {
		files[i] = filepath.ToSlash(f)
	}
	return files, nil
}

func runWaveSliceFastVerify(ctx context.Context, wtDir string, opts LandWaveOptions, testParallel int, changed []string) error {
	var vRep VerifyReport
	checkOpts := VerifyOptions{Dir: wtDir, Home: opts.Home, Vocab: opts.Vocab}
	if !hasGoWork(wtDir) && !hasGoMod(wtDir) {
		return runCheckStep(wtDir, checkOpts, &vRep)
	}
	mods, err := []string{"."}, error(nil)
	if hasGoWork(wtDir) {
		if mods, err = parseGoWorkUseDirs(wtDir); err != nil {
			return err
		}
	}
	if err := runGofmtStep(ctx, wtDir, &vRep); err != nil {
		return err
	}
	timeout := verifyEffectiveTimeout(opts.Timeout)
	for _, rel := range mods {
		if err := runWaveGoModFastVerify(ctx, filepath.Join(wtDir, filepath.FromSlash(rel)), timeout, testParallel, waveFilterModuleFiles(rel, changed), &vRep); err != nil {
			return err
		}
	}
	return runCheckStep(wtDir, checkOpts, &vRep)
}

func waveFilterModuleFiles(modRel string, changed []string) []string {
	if modRel == "." {
		return changed
	}
	var out []string
	for _, f := range changed {
		if sub, ok := strings.CutPrefix(f, modRel+"/"); ok {
			out = append(out, sub)
		}
	}
	return out
}

func runWaveGoModFastVerify(ctx context.Context, modDir string, timeout time.Duration, testParallel int, changed []string, rep *VerifyReport) error {
	if err := runCmdStep(ctx, modDir, rep, "go-vet", "go", "vet", "./..."); err != nil {
		return err
	}
	pkgs, err := waveListGoPackages(ctx, modDir)
	if err != nil {
		return err
	}
	affected, hasRoot, rootSelected := waveSelectAffectedGoPkgs(pkgs, changed)
	intraP := strconv.Itoa(resolveVerifyIntraTestParallel(testParallel, runtime.NumCPU()))
	if len(affected) > 0 {
		args := append([]string{"test", "-race", "-count=1", "-p", strconv.Itoa(testParallel), "-parallel", intraP, "-timeout", timeout.String()}, affected...)
		if err := runCmdStep(ctx, modDir, rep, "go-test-affected", "go", args...); err != nil {
			return err
		}
	}
	if hasRoot && !rootSelected && slices.ContainsFunc(changed, waveNeedsRootFile) {
		return runCmdStep(ctx, modDir, rep, "go-test-root", "go", "test", "-count=1", "-parallel", intraP, "-timeout", timeout.String(), ".")
	}
	return nil
}

func waveNeedsRootFile(f string) bool {
	return !strings.Contains(f, "/") || strings.HasSuffix(f, ".go") ||
		f == "workflows" || strings.HasPrefix(f, "workflows/") || f == "skills" || strings.HasPrefix(f, "skills/")
}

func waveListGoPackages(ctx context.Context, modDir string) ([]wavePkgInfo, error) {
	const format = `{{.ImportPath}}	{{.Dir}}	{{join .Imports ","}},{{join .TestImports ","}},{{join .XTestImports ","}}`
	out, err := runTool(ctx, modDir, "go", "list", "-f", format, "./...")
	if err != nil {
		return nil, failf("go list failed: %s", out)
	}
	evalModDir := modDir
	if e, err := filepath.EvalSymlinks(modDir); err == nil {
		evalModDir = e
	}
	var pkgs []wavePkgInfo
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if pkg, ok := waveParsePkgLine(evalModDir, line); ok {
			pkgs = append(pkgs, pkg)
		}
	}
	return pkgs, nil
}

func waveParsePkgLine(evalModDir, line string) (wavePkgInfo, bool) {
	parts := strings.Split(line, "\t")
	if len(parts) < 2 || strings.TrimSpace(parts[0]) == "" {
		return wavePkgInfo{}, false
	}
	pkgDir := parts[1]
	if e, err := filepath.EvalSymlinks(pkgDir); err == nil {
		pkgDir = e
	}
	rel, err := filepath.Rel(evalModDir, pkgDir)
	if err != nil {
		rel = "."
	}
	var imports []string
	if len(parts) >= 3 {
		imports = strings.FieldsFunc(parts[2], func(r rune) bool { return r == ',' || r == ' ' || r == '\t' })
	}
	return wavePkgInfo{importPath: parts[0], relDir: filepath.ToSlash(rel), imports: imports}, true
}

func waveSelectAffectedGoPkgs(pkgs []wavePkgInfo, changed []string) ([]string, bool, bool) {
	changedDirs := waveChangedGoDirs(changed)
	changedImports, selected := make(map[string]bool), make(map[string]bool)
	hasRoot, rootImport := false, ""
	for _, p := range pkgs {
		if p.relDir == "." {
			hasRoot, rootImport = true, p.importPath
		}
		if changedDirs[p.relDir] {
			changedImports[p.importPath], selected[p.importPath] = true, true
		}
	}
	for _, p := range pkgs {
		if !selected[p.importPath] && p.relDir != "cmd/fyr" && !strings.HasPrefix(p.relDir, "cmd/fyr/") &&
			slices.ContainsFunc(p.imports, func(imp string) bool { return changedImports[imp] }) {
			selected[p.importPath] = true
		}
	}
	return slices.Sorted(maps.Keys(selected)), hasRoot, rootImport != "" && selected[rootImport]
}

func waveChangedGoDirs(changed []string) map[string]bool {
	dirs := make(map[string]bool)
	for _, f := range changed {
		if strings.HasSuffix(f, ".go") || f == "go.mod" || f == "go.sum" {
			dirs[path.Dir(f)] = true
		}
	}
	return dirs
}

func runFinalWaveVerify(ctx context.Context, wtDir string, opts LandWaveOptions, testParallel int, stagedCommits []string, rep *LandWaveReport) error {
	verifyOpts := VerifyOptions{Dir: wtDir, Home: opts.Home, Vocab: opts.Vocab, Timeout: opts.Timeout, TestCmd: opts.TestCmd, TestParallel: testParallel}
	vRep, err := Verify(ctx, verifyOpts)
	rep.FinalVerify = &vRep
	if err == nil {
		return nil
	}
	rep.BisectedBranch = bisectWaveCommits(ctx, wtDir, verifyOpts, opts.Entries, stagedCommits)
	rep.Detail = summarizeLandFailure(LandReport{Verify: &vRep}, err)
	if rep.BisectedBranch != "" {
		rep.Detail = fmt.Sprintf("final verify failed (bisected %s): %s", rep.BisectedBranch, rep.Detail)
	}
	return err
}

func bisectWaveCommits(ctx context.Context, wtDir string, verifyOpts VerifyOptions, entries []WaveEntry, stagedCommits []string) string {
	if len(stagedCommits) == 0 || len(stagedCommits) != len(entries) {
		return ""
	}
	lo, hi := 0, len(stagedCommits)-1
	for lo < hi && ctx.Err() == nil {
		mid := lo + (hi-lo)/2
		if _, err := gitBytes(ctx, wtDir, "checkout", "-f", "--detach", stagedCommits[mid]); err != nil {
			return ""
		}
		if _, err := gitBytes(ctx, wtDir, "clean", "-ffdx"); err != nil {
			return ""
		}
		if _, err := Verify(ctx, verifyOpts); err != nil {
			hi = mid
		} else {
			lo = mid + 1
		}
	}
	if ctx.Err() != nil {
		return ""
	}
	return entries[lo].Branch
}

func finishLandWave(ctx context.Context, lc landCtx, entries []WaveEntry, gatedHeads []string, finalCommit string, rep *LandWaveReport) (LandWaveReport, error) {
	fail := func(err error) (LandWaveReport, error) {
		rep.Detail = firstLineCompact(err.Error(), 300)
		return *rep, err
	}
	if err := landCheckoutUnchanged(ctx, lc.root, lc.snap, lc.landStatusHash, lc.extraAllowedScratch); err != nil {
		return fail(err)
	}
	for i, e := range entries {
		if curHead, err := verifyCommitRef(ctx, lc.root, "refs/heads/"+e.Branch); err != nil || curHead != gatedHeads[i] {
			return fail(refusef("branch %s changed or unreadable during wave land", e.Branch))
		}
	}
	if _, err := gitBytes(ctx, lc.root, "merge", "--ff-only", finalCommit); err != nil {
		return fail(err)
	}
	rep.LandCommit = finalCommit
	for i, e := range entries {
		if _, err := gitBytes(ctx, lc.root, "update-ref", "-d", "refs/heads/"+e.Branch, gatedHeads[i]); err != nil {
			return fail(err)
		}
	}
	if rep.FinalVerify != nil {
		if stampPath, err := refreshMainStamp(ctx, lc.root, lc.mainBranch, finalCommit, rep.FinalVerify); err != nil {
			return fail(err)
		} else {
			rep.StampPath = stampPath
		}
	}
	rep.OK = true
	return *rep, nil
}
