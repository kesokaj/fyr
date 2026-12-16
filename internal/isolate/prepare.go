package isolate

import (
	"context"
	"debug/buildinfo"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/kesokaj/fyr/internal/gc"
	"github.com/kesokaj/fyr/internal/harness"
	"github.com/kesokaj/fyr/internal/trail"
)

var buildSeq atomic.Uint64

// PrepareSelf builds ./cmd/fyr from repo once before a multi-sandbox run when
// repo is a fyr checkout, self is a Go binary (not a test script), and go is
// on PATH. If the build cannot run or fails, self is returned so each
// sandbox's Install records the failure in install.log as before.
func PrepareSelf(ctx context.Context, repo, self string) (string, func()) {
	nop := func() {}
	if repo == "" || self == "" || !harness.IsCheckout(repo) {
		return self, nop
	}
	if _, err := buildinfo.ReadFile(self); err != nil {
		return self, nop
	}
	if st, err := os.Stat(filepath.Join(repo, "cmd", "fyr")); err != nil || !st.IsDir() {
		return self, nop
	}
	if _, err := exec.LookPath("go"); err != nil {
		return self, nop
	}
	if err := trail.CheckScratchNoSymlinks(repo); err != nil {
		return self, nop
	}
	scratchDir := filepath.Join(repo, ".agents", "scratch")
	if err := os.MkdirAll(scratchDir, 0o755); err != nil {
		return self, nop
	}
	dir := filepath.Join(scratchDir, fmt.Sprintf("fyr-build-%d-%d", os.Getpid(), buildSeq.Add(1)))
	if err := os.Mkdir(dir, 0o755); err != nil {
		return self, nop
	}
	// Fail-open: GC dir marker is best-effort hygiene; cleanup still removes dir.
	_ = gc.WriteDirMarker(dir, gc.DirMarker{
		Version:   gc.MarkerVersion,
		Mode:      gc.ModeDir,
		Producer:  "prepare-self",
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
		TTL:       gc.TTLPrepareSelf,
		OwnerPID:  os.Getpid(),
	})
	bin := filepath.Join(dir, "fyr")
	cmd := exec.CommandContext(ctx, "go", "build", "-o", bin, "./cmd/fyr")
	cmd.Dir = repo
	cmd.Env = append(FyrEnv(), "GOTOOLCHAIN=local", "CGO_ENABLED=0")
	if err := cmd.Run(); err != nil {
		_ = os.RemoveAll(dir) // fail-open: best-effort cleanup of failed scratch build dir
		return self, nop
	}
	return bin, func() {
		_ = os.RemoveAll(dir) // fail-open: best-effort cleanup of scratch build dir
	}
}

func isPreparedSelf(repo, self string) bool {
	if repo == "" || self == "" {
		return false
	}
	wantDir := filepath.Join(repo, ".agents", "scratch")
	dir := filepath.Dir(self)
	return filepath.Dir(dir) == wantDir && strings.HasPrefix(filepath.Base(dir), "fyr-build-")
}

// wrapperScript is SB/bin/fyr, given SB and the installed binary. fyr's
// flags are last-wins, so a --home of the agent's own would override the one
// pinned here: the wrapper refuses it rather than pass it on.
const wrapperScript = `#!/usr/bin/env bash
for a in "$@"; do
  case "$a" in --home|--home=*|-home|-home=*) echo "fyr: this sandbox pins --home to "%[1]s >&2; exit 2 ;; esac
done
exec %[2]s "$1" --home %[1]s "${@:2}"
`

// Make is step 1: a directory of this invocation, never one that already
// exists. False means the box has failed and no later step runs.
func (b *Box) Make() bool {
	if err := os.MkdirAll(filepath.Dir(b.dir), 0o700); err != nil {
		b.Note("%v", err)
		b.Fail(ReasonSetup)
		return false
	}
	if err := os.Mkdir(b.dir, 0o700); os.IsExist(err) {
		b.Fail(ReasonExists)
		return false
	} else if err != nil {
		b.Note("%v", err)
		b.Fail(ReasonSetup)
		return false
	}
	if err := os.MkdirAll(filepath.Join(b.dir, "tmp"), 0o700); err != nil {
		b.Note("%v", err)
		b.Fail(ReasonSetup)
		return false
	}
	return true
}

// Clone is step 2, then SB's CLI directory, the resolved paths and the held
// root on SB.
func (b *Box) Clone(ctx context.Context) bool {
	return b.cloneApp(ctx) && b.openSandbox()
}

// ScratchApp prepares an isolated empty workspace in b.app (with
// .agents/scratch/agents/ ready for auto-drafts.jsonl) without cloning a git
// checkout, then opens the sandbox home.
func (b *Box) ScratchApp() bool {
	if err := os.MkdirAll(filepath.Join(b.app, ".agents", "scratch", "agents"), 0o700); err != nil {
		b.Note("%v", err)
		b.Fail(ReasonSetup)
		return false
	}
	if err := checkRoots(b.c.RealHome, b.c.Repo, b.app, b.sb); err != nil {
		b.Note("%v", err)
		b.Fail(ReasonSetup)
		return false
	}
	if err := outsideCheckout(b.dir); err != nil {
		b.Note("%v (BUG-106)", err)
		b.Fail(ReasonSetup)
		return false
	}
	return b.openSandbox()
}

func (b *Box) cloneApp(ctx context.Context) bool {
	// Step 2: the clone, its own toplevel, outside every checkout.
	// The clone stays a plain git call: it has no -C root for trail.Command
	// and clones the operator's own repository into a fresh directory (plan
	// 2026-10-27-harness-audit-fix D13).
	clone := exec.CommandContext(ctx, "git", "clone", "-q", "--template=", "--no-hardlinks", "--", b.c.Source, b.app)
	clone.Env = WithoutGit(os.Environ())
	if out, err := clone.CombinedOutput(); err != nil {
		b.Note("git clone: %v: %s", err, strings.TrimSpace(string(out)))
		b.Fail(ReasonClone)
		return false
	}
	top := trail.Command(b.app, "rev-parse", "--show-toplevel")
	top.Env = WithoutGit(os.Environ())
	gotTop, err := top.Output()
	wantTop, rerr := filepath.EvalSymlinks(b.app)
	if err != nil || rerr != nil || strings.TrimSpace(string(gotTop)) != wantTop {
		b.Note("%s is not its own repository", b.app)
		b.Fail(ReasonClone)
		return false
	}
	if err := checkRoots(b.c.RealHome, b.c.Repo, b.app, b.sb); err != nil {
		b.Note("%v", err)
		b.Fail(ReasonClone)
		return false
	}
	if err := outsideCheckout(b.dir); err != nil {
		b.Note("%v (BUG-106)", err)
		b.Fail(ReasonClone)
		return false
	}
	// Refresh the clone's index once so fyr search in the sandbox does not
	// see a racily clean index and re-hash every tracked file (Item 30).
	ref := exec.CommandContext(ctx, "git", "-C", b.app, "update-index", "-q", "--refresh")
	ref.Env = WithoutGit(os.Environ())
	_ = ref.Run() // fail-open: index refresh is an optimization; sandbox still runs
	return true
}

// openSandbox makes SB's CLI directory, records where the sandbox
// directory, the clone and SB resolve, as the guards approved them, and
// holds SB open.
func (b *Box) openSandbox() bool {
	if err := os.MkdirAll(filepath.Join(b.sb, ".gemini", "antigravity-cli"), 0o700); err != nil {
		b.Fail(ReasonSetup)
		return false
	}
	b.resolved = map[string]string{}
	for _, p := range []string{b.dir, b.app, b.sb} {
		r, err := filepath.EvalSymlinks(p)
		if err != nil {
			b.Fail(ReasonSetup)
			return false
		}
		b.resolved[p] = r
	}
	roots := make([]string, 0, len(b.resolved))
	for _, r := range b.resolved {
		roots = append(roots, r)
	}
	mounts, err := mountChains(roots...)
	if err != nil {
		b.Note("the mount table: %v", err)
		b.Fail(ReasonSetup)
		return false
	}
	b.mounts = mounts
	root, err := os.OpenRoot(b.sb)
	if err != nil {
		b.Fail(ReasonSetup)
		return false
	}
	b.root = root
	return true
}

// Fingerprint is step 4: the real config, before the verb's setup and
// before anything installs, so a setup that writes it is seen (IN50 of the
// 2026-10-27 audit).
func (b *Box) Fingerprint() {
	b.realBefore = fingerprintWith(b.c.RealHome, b.c.SkipStores, b.c.BrainWatch)
}

// Install is step 6: the harness, as `fyr install` gives it to a place
// (D16), and the wrapper that pins --home on every fyr call the agent makes.
func (b *Box) Install(ctx context.Context) bool {
	args := []string{"install", "--home", b.sb}
	if b.c.Repo != "" {
		args = append(args, "--repo", b.c.Repo)
	}
	inst := exec.CommandContext(ctx, b.c.Self, args...)
	inst.Dir = b.sb
	inst.Env = FyrEnv()
	if isPreparedSelf(b.c.Repo, b.c.Self) {
		inst.Env = append(inst.Env, harness.ChildEnv+"=1")
	}
	log, err := os.Create(filepath.Join(b.dir, "install.log"))
	if err != nil {
		b.Fail(ReasonInstall)
		return false
	}
	if isPreparedSelf(b.c.Repo, b.c.Self) {
		fmt.Fprintf(log, "building fyr from %s\n", b.c.Repo)
	}
	inst.Stdout, inst.Stderr = log, log
	err = inst.Run()
	log.Close()
	if err != nil {
		b.Note("fyr install: %v (see install.log)", err)
		b.Fail(ReasonInstall)
		return false
	}
	bin := filepath.Join(b.sb, "bin")
	self := b.hostWrapperSelf()
	if err := os.MkdirAll(bin, 0o700); err != nil || os.WriteFile(filepath.Join(bin, "fyr"), b.wrapperBytes(self), 0o755) != nil {
		b.Fail(ReasonInstall)
		return false
	}
	return b.stageSandboxModels()
}

func (b *Box) stageSandboxModels() bool {
	if err := StageModelsCatalog(b.c.RealHome, b.sb); err != nil {
		b.Note("stage models.json: %v", err)
		b.Fail(ReasonInstall)
		return false
	}
	if b.c.StageModelsPolicy {
		policyHome := b.c.PolicyHome
		if policyHome == "" {
			policyHome = b.c.RealHome
		}
		if err := StageModelsPolicy(policyHome, b.sb); err != nil {
			b.Note("stage models-policy.json: %v", err)
			b.Fail(ReasonInstall)
			return false
		}
	}
	return true
}

// VerifyBare is step 6 for --bare trials: asserts no harness config or sandbox
// fyr binary exists and no fyr executable is reachable on the sandbox PATH,
// recording the result in bare-check.log and failing closed on any leak.
func (b *Box) VerifyBare() bool {
	pathVal := b.agyPATH()
	checks := []struct{ key, path string }{
		{"gemini_config", filepath.Join(b.sb, ".gemini", "config")},
		{"sb_bin", filepath.Join(b.sb, "bin")},
		{"sb_local_fyr", b.hostWrapperSelf()},
		{"sb_fyr_state", filepath.Join(b.sb, harness.StateDir)},
	}
	var lines, errs []string
	lines = append(lines, "bare=true")
	for _, chk := range checks {
		if _, err := os.Lstat(chk.path); os.IsNotExist(err) {
			lines = append(lines, chk.key+"=absent")
		} else {
			lines = append(lines, chk.key+"=present")
			errs = append(errs, chk.key+" present at "+chk.path)
		}
	}
	sbBin := filepath.Clean(filepath.Join(b.sb, "bin"))
	for _, dir := range filepath.SplitList(pathVal) {
		if filepath.Clean(dir) == sbBin {
			errs = append(errs, "SB/bin present on PATH")
			break
		}
	}
	if fyrPath := findExecutableInPATH(pathVal, "fyr"); fyrPath != "" {
		lines = append(lines, "fyr_on_path="+fyrPath)
		errs = append(errs, "fyr reachable on PATH at "+fyrPath)
	} else {
		lines = append(lines, "fyr_on_path=absent")
	}
	lines = append(lines, "path="+pathVal)
	return b.finishBareLog(lines, errs)
}

func (b *Box) finishBareLog(lines, errs []string) bool {
	if len(errs) == 0 {
		lines = append(lines, "status=PASS")
	} else {
		lines = append(lines, "status=FAIL", "errors="+strings.Join(errs, "; "))
	}
	f, err := OpenRegular(filepath.Join(b.dir, "bare-check.log"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC)
	if err != nil {
		b.fileFailed(err, "%v", err)
		return false
	}
	_, werr := f.WriteString(strings.Join(lines, "\n") + "\n")
	cerr := f.Close()
	if werr != nil || cerr != nil {
		b.Fail(ReasonInstall)
		return false
	}
	if len(errs) > 0 {
		b.Note("bare check failed: %s (see bare-check.log)", strings.Join(errs, "; "))
		b.Fail(ReasonInstall)
		return false
	}
	return true
}

func findExecutableInPATH(pathVal, name string) string {
	for _, dir := range filepath.SplitList(pathVal) {
		if dir == "" || !filepath.IsAbs(dir) {
			continue
		}
		cand := filepath.Join(dir, name)
		if st, err := os.Stat(cand); err == nil && !st.IsDir() && st.Mode()&0o111 != 0 {
			return cand
		}
	}
	return ""
}

func (b *Box) hostWrapperSelf() string {
	return filepath.Join(b.sb, filepath.FromSlash(harness.BinPath))
}

func (b *Box) wrapperBytes(self string) []byte {
	return []byte(fmt.Sprintf(wrapperScript, ShellQuote(b.sb), ShellQuote(self)))
}

// Settings is step 7: the grants, and trust in the clone only.
func (b *Box) Settings() bool {
	settings, _ := json.MarshalIndent(map[string]any{"permissions": map[string]any{"allow": b.c.Grants}, "trustedWorkspaces": []string{b.app}}, "", " ")
	sp := filepath.Join(b.sb, ".gemini", "antigravity-cli", "settings.json")
	if err := os.WriteFile(sp, settings, 0o600); err != nil {
		b.Fail(ReasonSettings)
		return false
	}
	if got, err := os.ReadFile(sp); err != nil || strings.Contains(string(got), "toolPermission") {
		b.Fail(ReasonSettings)
		return false
	}
	return true
}

// Baseline is step 8: the credential baseline, before the token is linked
// (D17), over the whole sandbox directory: the clone, the CLI's output and
// the logs are kept as long as the home is.
func (b *Box) Baseline() { b.credsBefore = scanCreds(b.dir) }
