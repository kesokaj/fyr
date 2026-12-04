package isolate

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/kesokaj/fyr/internal/harness"
	"github.com/kesokaj/fyr/internal/trail"
)

// resolve returns p with every symlink resolved, for a path that may not
// exist yet: the nearest existing ancestor is resolved and the rest joined
// on, so a refused root is judged without creating it (preamble :41-43).
func resolve(p string) (string, error) {
	p = filepath.Clean(p)
	var rest []string
	for cur := p; ; cur = filepath.Dir(cur) {
		if _, err := os.Stat(cur); err == nil {
			r, err := filepath.EvalSymlinks(cur)
			if err != nil {
				return "", err
			}
			for i := len(rest) - 1; i >= 0; i-- {
				r = filepath.Join(r, rest[i])
			}
			return r, nil
		}
		if filepath.Dir(cur) == cur {
			return "", fmt.Errorf("no part of %s exists", p)
		}
		rest = append(rest, filepath.Base(cur))
	}
}

// nearestExisting is the deepest ancestor of p, p included, that exists.
func nearestExisting(p string) string {
	for cur := filepath.Clean(p); ; cur = filepath.Dir(cur) {
		if _, err := os.Stat(cur); err == nil || filepath.Dir(cur) == cur {
			return cur
		}
	}
}

// within reports whether p is root or lies under it; both resolved.
func within(p, root string) bool {
	return p == root || strings.HasPrefix(p, strings.TrimSuffix(root, string(filepath.Separator))+string(filepath.Separator))
}

// checkRoots is safety check a (preamble :31-50): leftover processes are
// sent SIGTERM under these roots and the sandbox is written there, so each
// must be absolute and, resolved, neither /, nor the real home or a parent
// of it, nor the install source's tree or a parent of it. The sandbox home
// may not even literally be $HOME.
func checkRoots(realHome, source string, roots ...string) error {
	rh, err := resolve(realHome)
	if err != nil {
		return fmt.Errorf("the real home %s: %v", realHome, err)
	}
	var src string
	if source != "" {
		if src, err = resolve(source); err != nil {
			return fmt.Errorf("the install source %s: %v", source, err)
		}
	}
	for _, r := range roots {
		if !filepath.IsAbs(r) {
			return fmt.Errorf("%s is not an absolute path", r)
		}
		if filepath.Clean(r) == filepath.Clean(realHome) {
			return fmt.Errorf("%s is the real home; refusing", r)
		}
		res, err := resolve(r)
		if err != nil {
			return err
		}
		switch {
		case res == string(filepath.Separator):
			return fmt.Errorf("%s resolves to /; refusing", r)
		case within(rh, res):
			return fmt.Errorf("%s is the real home or a parent of it; refusing", r)
		case src != "" && within(src, res):
			return fmt.Errorf("%s is the install source %s or a parent of it; refusing", r, source)
		}
	}
	return nil
}

// errInsideCheckout is safety check b's refusal (BUG-106): an ancestor
// AGENTS.md would load into the run, and git from the sandbox would reach
// another repository.
var errInsideCheckout = errors.New("inside a git checkout")

// outsideCheckout is safety check b (preamble :54-58): git run in dir must
// find no repository. It fails closed: only git's discovery failure, "not a
// git repository (or any of the parent directories)" in the C locale so the
// words are git's English, counts as outside; a .git file whose gitdir is
// gone (a stale worktree) says only "not a git repository: <path>" and is
// inside, since the CLI still loads that checkout's AGENTS.md; a
// repository git refuses for its owner, a directory it cannot enter or any
// other error is inside. Discovery crosses mounts, because the CLI's loading
// of an ancestor AGENTS.md does (BUG-106).
func outsideCheckout(dir string) error {
	// trail.Command for its hardened options (SD43 of the 2026-10-27 audit);
	// the env below replaces its own, which is stricter (plan D13).
	cmd := trail.Command(dir, "rev-parse", "--git-dir")
	env := []string{"LC_ALL=C", "GIT_DISCOVERY_ACROSS_FILESYSTEM=1"}
	for _, kv := range WithoutGit(os.Environ()) {
		if k, _, _ := strings.Cut(kv, "="); k != "LC_ALL" && k != "LANGUAGE" {
			env = append(env, kv)
		}
	}
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	if err != nil && strings.Contains(string(out), "not a git repository (or any of the parent directories)") {
		return nil
	}
	return fmt.Errorf("%s is %w", dir, errInsideCheckout)
}

// WithoutGit drops every GIT_* variable: an inherited GIT_DIR or
// GIT_WORK_TREE would point git at another repository (run.sh:26).
func WithoutGit(env []string) []string {
	var out []string
	for _, kv := range env {
		if k, _, _ := strings.Cut(kv, "="); !strings.HasPrefix(k, "GIT_") {
			out = append(out, kv)
		}
	}
	return out
}

// watched are the real home's paths check c fingerprints: fyr's state
// directory less its sandboxDirs, eval/, work/, sandbox/, dev/ and auto/,
// but with work/'s three fixed files, agy-linux, config.json and
// antigravity-oauth-token (fingerprintWorkDir, ADR-503); and the CLI's
// installed customizations and settings, which a grant written there would
// outlive the run in. The CLI's own token and its conversations are not
// watched: a sandboxed session refreshes the one through its link, and the
// operator's own sessions write the other.
var watched = []string{harness.StateDir, ".gemini/config", ".gemini/antigravity-cli/settings.json"}

// sandboxDirs are the state directory's children check c skips: Root's
// verbs, holding the sandboxes and the work runs' locks and pid files
// (eval/, work/, sandbox/: D8, PLAN-2026-10-29-workers D10 and D9 of
// PLAN-2026-11-02-1806-fyr-speed), dev homes (dev/) and auto's run data
// (auto/: the fyr auto plan's D6). Matched as a whole top-level name, so
// auto.json, beside auto/, is not in it and stays watched. audit/ is NOT
// in sandboxDirs: it is skipped only under Config.SkipStores via
// auditStoreEntry with strict <slug>-<8hex> and non-symlink checks.
var sandboxDirs = []string{"eval", "work", "sandbox", "dev", "auto"}

// storeFile, storeFileNames, storeDirNames, storeTemps, atomicTemp,
// reportHTMLFile, reportTempFile and auditSlugDir are the state directory's
// entries the operator's own sessions, the metrics ingest/report writers,
// /fyr-audit runs and the dream write, which Config.SkipStores leaves out
// (D45 of PLAN-2026-10-29-workers, as D64 and D70 amend it, ADR-506 for eval,
// where Config.BrainWatch still watches brain.db by mode and per-scope digest,
// and ADR-542 for audit/): a worker or eval trial that runs beside those
// writers would otherwise fail check c falsely. Each is a writer's exact name
// and expected file type (regular file or directory), never a bare prefix,
// symlink, special file, or whole reports/ or audit/ subtree, so unknown
// files, wrong-kind entries, subdirectories or symlinks (including inside
// reports/ and audit/) stay watched (the Phase 3 security review, finding 4).
// Under reports/, only regular files matching latest-daily-digest.json,
// YYYY-MM-DD(-HHMM|-daily)-metrics.html or .fyr-<digits> (WriteAtomic temp
// files) are skipped. Under audit/, only the audit/ dir, valid <slug>-<8hex>
// subdirs, evidence/ and agents/ subdirs, and regular files directly inside
// them are skipped. state.json is not one of them: only an install writes it,
// and the lead installs nothing while workers run.
var (
	// the three stores and their SQLite companions (regular files)
	storeFile = regexp.MustCompile(`^(brain|search|metrics)\.db(-wal|-shm|-journal)?$`)
	// top-level regular store/cache files (dream log/lock/state and models cache)
	storeFileNames = []string{"dream.log", "dream.lock", "dream-state.json", "models.json"}
	// top-level directories dream writes
	storeDirNames = []string{"dream-failed", "dream-work", "proposals"}
	// os.MkdirTemp's directory names: a writer's prefix, then digits
	storeTemps = regexp.MustCompile(`^(dream-agy-home-|dream-agy-|dream-projects-|dream-metrics-|dream-brain-|dream-coupling-|metrics-agy-)[0-9]+$`)
	// WriteAtomic's temporary regular file names: .fyr- followed by digits
	atomicTemp = regexp.MustCompile(`^\.fyr-[0-9]+$`)
	// metrics HTML reports and WriteAtomic temp files inside reports/
	reportHTMLFile = regexp.MustCompile(`^reports/[0-9]{4}-[0-9]{2}-[0-9]{2}(?:-[0-9]{4}|-daily)-metrics\.html$`)
	reportTempFile = regexp.MustCompile(`^reports/\.fyr-[0-9]+$`)
	// external /fyr-audit working-state directory names under audit/
	auditSlugDir = regexp.MustCompile(`^[A-Za-z0-9._-]+-[0-9a-f]{8}$`)
)

// storeEntry reports whether rel, relative to the state directory, is one
// of the top-level entries SkipStores leaves out with its expected entry kind:
// regular SQLite stores, dream state files, models.json refreshes (BUG-543),
// and WriteAtomic temp files; or real dream/temp directories. Symlinks,
// special files, and wrong-kind entries return false so they stay watched.
// Exact regular files under reports/ and audit/ are matched separately by
// reportStoreEntry and auditStoreEntry so unknown children and symlinks stay watched.
func storeEntry(rel string, mode fs.FileMode) bool {
	if strings.ContainsRune(rel, filepath.Separator) || mode&fs.ModeSymlink != 0 {
		return false
	}
	if mode.IsRegular() {
		return storeFile.MatchString(rel) || slices.Contains(storeFileNames, rel) || atomicTemp.MatchString(rel)
	}
	if mode.IsDir() {
		return slices.Contains(storeDirNames, rel) || storeTemps.MatchString(rel)
	}
	return false
}

// reportStoreEntry reports whether slash-normalized rel, relative to the state
// directory, is a regular file written by metrics report/digest writers under
// reports/: latest-daily-digest.json, stamped/daily metrics HTML reports, or
// WriteAtomic temp files. Unknown files, subdirectories, and symlinks stay watched.
func reportStoreEntry(rel string, mode fs.FileMode) bool {
	if !mode.IsRegular() {
		return false
	}
	return rel == "reports/latest-daily-digest.json" || reportHTMLFile.MatchString(rel) || reportTempFile.MatchString(rel)
}

// auditStoreEntry reports whether slash-normalized rel, relative to the state
// directory, is an allowed concurrent /fyr-audit working-state entry under
// audit/ (ADR-542): the audit/ root dir, a valid <slug>-<8hex> dir, its
// evidence/ or agents/ subdir, or a regular file directly inside them.
// Symlinks, unexpected subdirs, and stray top-level files stay watched;
// callers never return filepath.SkipDir so WalkDir inspects every child.
func auditStoreEntry(rel string, mode fs.FileMode) bool {
	parts := strings.Split(rel, "/")
	if parts[0] != "audit" {
		return false
	}
	switch len(parts) {
	case 1:
		return mode.IsDir()
	case 2:
		return mode.IsDir() && auditSlugDir.MatchString(parts[1])
	case 3:
		if !auditSlugDir.MatchString(parts[1]) {
			return false
		}
		return mode.IsRegular() || (mode.IsDir() && (parts[2] == "evidence" || parts[2] == "agents"))
	case 4:
		return auditSlugDir.MatchString(parts[1]) && (parts[2] == "evidence" || parts[2] == "agents") && mode.IsRegular()
	default:
		return false
	}
}

// fingerprintWith is safety check c (preamble :85-117, BUG-107, 123, 158):
// every entry under the watched paths, as path relative to the home → type,
// mode, size and a SHA-256 of a file's content or a link's target. A link to
// a regular file is read through; no link is walked. A path that does not
// exist is no entry (BUG-158). skipStores leaves out every storeEntry, the
// reports/ dir node and every reportStoreEntry, and every auditStoreEntry,
// canonicalizes valid regular auto.json to pin mode, enabled, and
// conversation_idle while ignoring valid paused_until-only transitions,
// and with it a non-nil brainWatch still watches brain.db by mode and
// per-scope digest (fingerprintBrainFile, ADR-506).
type fingerprinter struct {
	skipStores bool
	brainWatch func(string) (string, bool)
	fp         map[string]string
}

func fingerprintWith(realHome string, skipStores bool, brainWatch func(string) (string, bool)) map[string]string {
	f := fingerprinter{
		skipStores: skipStores,
		brainWatch: brainWatch,
		fp:         map[string]string{},
	}
	for _, dir := range watched {
		f.walkWatched(realHome, dir)
	}
	return f.fp
}

func (f *fingerprinter) walkWatched(realHome, dir string) {
	name := filepath.FromSlash(dir)
	top := filepath.Join(realHome, name)
	root, ok := resolveWatchedRoot(top)
	if !ok {
		return
	}
	isState := dir == harness.StateDir
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		return f.visit(root, name, isState, p, d, err)
	})
}

func resolveWatchedRoot(top string) (string, bool) {
	r, err := filepath.EvalSymlinks(top)
	if err == nil {
		return r, true // the directory itself may be a link (a dotfiles setup)
	}
	if errors.Is(err, fs.ErrNotExist) {
		return "", false
	}
	return top, true
}

func (f *fingerprinter) visit(root, name string, isState bool, p string, d fs.DirEntry, err error) error {
	rel, _ := filepath.Rel(root, p)
	key := filepath.Join(name, rel)
	if err != nil {
		f.fp[key] = "unreadable: " + err.Error()
		return nil
	}
	if isState {
		if handled, walkErr := f.visitStateEntry(p, d, name, rel, key); handled {
			return walkErr
		}
	}
	f.fp[key] = entryPrint(p, d)
	return nil
}

func (f *fingerprinter) visitStateEntry(p string, d fs.DirEntry, name, rel, key string) (bool, error) {
	if d.IsDir() && slices.Contains(sandboxDirs, rel) {
		if rel == "work" {
			fingerprintWorkDir(p, name, f.fp)
		}
		return true, filepath.SkipDir
	}
	if !f.skipStores {
		return false, nil
	}
	return f.visitSkippedStore(p, d, rel, key)
}

func (f *fingerprinter) visitSkippedStore(p string, d fs.DirEntry, rel, key string) (bool, error) {
	if rel == "auto.json" && d.Type().IsRegular() {
		fingerprintAutoConfig(p, d, key, f.fp)
		return true, nil
	}
	if storeEntry(rel, d.Type()) {
		if f.brainWatch != nil && strings.HasPrefix(rel, "brain.db") {
			fingerprintBrainFile(p, d, rel, key, f.brainWatch, f.fp)
		}
		if d.IsDir() {
			return true, filepath.SkipDir
		}
		return true, nil
	}
	slash := filepath.ToSlash(rel)
	// Skip reports/ and allowlisted audit/ nodes without SkipDir so WalkDir still checks every child.
	if (d.IsDir() && rel == "reports") || reportStoreEntry(slash, d.Type()) || auditStoreEntry(slash, d.Type()) {
		return true, nil
	}
	return false, nil
}

// fingerprintWorkDir watches the fixed files inside ~/.config/fyr/work while
// skipping worker sandboxes, locks and pid directories under work/ (ADR-503):
// agy-linux, config.json and antigravity-oauth-token are fingerprinted in
// full (type, mode, size and SHA-256).
func fingerprintWorkDir(workDir, stateName string, fp map[string]string) {
	for _, file := range []string{"agy-linux", "config.json", "antigravity-oauth-token"} {
		full := filepath.Join(workDir, file)
		info, err := os.Lstat(full)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		key := filepath.Join(stateName, "work", file)
		if err != nil {
			fp[key] = "unreadable: " + err.Error()
			continue
		}
		fp[key] = entryPrint(full, fs.FileInfoToDirEntry(info))
	}
}

func entryPrint(p string, d fs.DirEntry) string {
	info, err := d.Info()
	if err != nil {
		return "unreadable: " + err.Error()
	}
	desc := fmt.Sprintf("%s %v", info.Mode().Type(), info.Mode().Perm())
	switch {
	case info.Mode()&fs.ModeSymlink != 0:
		target, _ := os.Readlink(p)
		desc += " -> " + target
		if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() {
			desc += fmt.Sprintf(" size %d sha256 %s", st.Size(), fileSum(p))
		}
	case info.Mode().IsRegular():
		return formatRegularEntryPrint(info.Mode(), info.Size(), fileSum(p))
	}
	return desc
}

func formatRegularEntryPrint(perm fs.FileMode, size int64, sha256Hex string) string {
	return fmt.Sprintf("%s %v size %d sha256 %s", fs.FileMode(0).Type(), perm.Perm(), size, sha256Hex)
}

func fileSum(p string) string {
	f, err := os.Open(p)
	if err != nil {
		return "unreadable"
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "unreadable"
	}
	return hex.EncodeToString(h.Sum(nil))
}

// changedPaths lists every relative path whose fingerprint differs, sorted:
// paths only, never content. Every path that appears or changes counts, the
// work token included (BUG-511); changedPathsIn filters out a macOS Keychain
// sync under slots.lock (BUG-513).
func changedPaths(before, after map[string]string) []string {
	var out []string
	for k, v := range before {
		if after[k] != v {
			out = append(out, k)
		}
	}
	for k := range after {
		if _, ok := before[k]; !ok {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

// changedPathsIn is check c's comparison for realHome: changedPaths, less a
// WorkTokenRel that a concurrent SyncWorkToken wrote from realHome's macOS
// Keychain under the work root's slots.lock (BUG-513, ADR-503). Any planted,
// modified, deleted or re-permissioned token stays in the list (BUG-511).
func changedPathsInForOS(realHome string, before, after map[string]string, goos string) []string {
	out := changedPaths(before, after)
	tokKey := filepath.FromSlash(WorkTokenRel)
	if slices.Contains(out, tokKey) && isKeychainSyncedWorkTokenForOS(realHome, after[tokKey], goos) {
		out = slices.DeleteFunc(out, func(p string) bool { return p == tokKey })
	}
	return out
}

// fingerprintBrainFile watches ~/.config/fyr/brain.db by its file mode and
// brainWatch's per-scope digest (ADR-506, BUG-504), falling back to entryPrint
// when brain.db is not a readable SQLite store. Regular -wal, -shm and
// -journal companions are skipped; non-regular ones are fingerprinted.
func fingerprintBrainFile(p string, d fs.DirEntry, rel, key string, brainWatch func(string) (string, bool), fp map[string]string) {
	if rel != "brain.db" {
		if !d.Type().IsRegular() {
			fp[key] = entryPrint(p, d)
		}
		return
	}
	if d.Type().IsRegular() {
		if info, err := d.Info(); err == nil {
			if digest, ok := brainWatch(p); ok {
				fp[key] = fmt.Sprintf("%s %v scope-sha256 %s", info.Mode().Type(), info.Mode().Perm(), digest)
				return
			}
		}
	}
	fp[key] = entryPrint(p, d)
}

const autoConfigLimit = 4 << 10

type autoConfigRaw struct {
	enabled                       *bool
	conversationIdle, pausedUntil *string
}

// fingerprintAutoConfig watches a valid regular ~/.config/fyr/auto.json by its
// file mode, enabled flag, and conversation_idle while ignoring valid
// paused_until-only transitions under SkipStores. Any unreadable, oversized,
// non-regular, or malformed file falls back to entryPrint so creation,
// deletion, symlink swap, chmod, and tampering still trip ReasonRealConfig.
func fingerprintAutoConfig(p string, d fs.DirEntry, key string, fp map[string]string) {
	if canonical, ok := canonicalAutoConfigPrint(p); ok {
		fp[key] = canonical
		return
	}
	fp[key] = entryPrint(p, d)
}

func canonicalAutoConfigPrint(p string) (string, bool) {
	f, err := OpenRegular(p, os.O_RDONLY)
	if err != nil {
		return "", false
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		return "", false
	}
	data, err := io.ReadAll(io.LimitReader(f, autoConfigLimit+1))
	if err != nil || int64(len(data)) > autoConfigLimit {
		return "", false
	}
	enabled, idle, ok := parseAutoConfigFingerprint(data)
	if !ok {
		return "", false
	}
	return fmt.Sprintf("%s %v auto-config enabled=%t conversation_idle=%q", st.Mode().Type(), st.Mode(), enabled, idle), true
}

func parseAutoConfigFingerprint(data []byte) (bool, string, bool) {
	dec := json.NewDecoder(bytes.NewReader(data))
	tok, err := dec.Token()
	if err != nil || tok != json.Delim('{') {
		return false, "", false
	}
	var raw autoConfigRaw
	seen := map[string]bool{}
	for dec.More() {
		kt, err := dec.Token()
		if err != nil {
			return false, "", false
		}
		key, isStr := kt.(string)
		if !isStr || seen[key] || !decodeAutoConfigField(dec, &raw, key) {
			return false, "", false
		}
		seen[key] = true
	}
	if endTok, err := dec.Token(); err != nil || endTok != json.Delim('}') {
		return false, "", false
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return false, "", false
	}
	return validateAutoConfigRaw(raw)
}

func decodeAutoConfigField(dec *json.Decoder, raw *autoConfigRaw, key string) bool {
	if key == "enabled" {
		var v *bool
		if err := dec.Decode(&v); err != nil || v == nil {
			return false
		}
		raw.enabled = v
		return true
	}
	var dst **string
	switch key {
	case "conversation_idle":
		dst = &raw.conversationIdle
	case "paused_until":
		dst = &raw.pausedUntil
	case "level", "project_idle", "user_idle":
		// Legacy string keys allowed for pre-v10 migration; value must be a non-null string.
	default:
		return false
	}
	var v *string
	if err := dec.Decode(&v); err != nil || v == nil {
		return false
	}
	if dst != nil {
		*dst = v
	}
	return true
}

func validateAutoConfigRaw(raw autoConfigRaw) (bool, string, bool) {
	if raw.enabled == nil {
		return false, "", false
	}
	idle := "1h"
	if raw.conversationIdle != nil {
		if !validAutoConfigIdle(*raw.conversationIdle) {
			return false, "", false
		}
		idle = *raw.conversationIdle
	}
	if raw.pausedUntil != nil && !validAutoConfigPausedUntil(*raw.pausedUntil) {
		return false, "", false
	}
	return *raw.enabled, idle, true
}

func validAutoConfigPausedUntil(s string) bool {
	if len(s) != len("2006-01-02T15:04:05Z") || !strings.HasSuffix(s, "Z") {
		return false
	}
	t, err := time.Parse(time.RFC3339, s)
	return err == nil && t.UTC().Format(time.RFC3339) == s
}

func validAutoConfigIdle(s string) bool {
	if digits, ok := strings.CutSuffix(s, "d"); ok {
		n, err := strconv.Atoi(digits)
		return err == nil && n >= 1 && n <= 7
	}
	d, err := time.ParseDuration(s)
	return err == nil && d >= 5*time.Minute && d <= 7*24*time.Hour
}
