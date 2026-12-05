package isolate

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/kesokaj/fyr/internal/harness"
)

const (
	modelsCatalogFile         = "models.json"
	modelsPolicyFile          = "models-policy.json"
	maxModelsStageBytes       = 4 << 20
	maxModelsPolicyStageBytes = 16 << 10
)

var forbiddenBundleRoots = []string{
	"/", "/home", "/Users", "/tmp", "/var", "/var/tmp", "/opt", "/srv",
	"/usr", "/usr/local", "/bin", "/sbin", "/etc", "/root",
	"/Applications", "/Library", "/System",
}

// StageModelsCatalog copies a regular models.json from realHome into
// scratchHome under harness.StateDir with mode 0400. Missing source files are
// a no-op; symlinked directories or non-regular files are refused.
func StageModelsCatalog(realHome, scratchHome string) error {
	return stageModelsFile(realHome, scratchHome, modelsCatalogFile, maxModelsStageBytes)
}

// StageModelsPolicy copies a regular models-policy.json (<= 16 KiB) from
// realHome into scratchHome under harness.StateDir with mode 0400. Missing
// source files are a no-op; symlinks, non-regular files, and oversized files
// are refused fail-closed.
func StageModelsPolicy(realHome, scratchHome string) error {
	return stageModelsFile(realHome, scratchHome, modelsPolicyFile, maxModelsPolicyStageBytes)
}

// CheckModelsPolicyPresent verifies that home contains a regular, non-symlink
// models-policy.json within size limits under harness.StateDir.
func CheckModelsPolicyPresent(home string) error {
	clean := filepath.Clean(strings.TrimSpace(home))
	if clean == "" || clean == "." {
		return errors.New("--stage-models-policy requires a non-empty --home")
	}
	ok, err := checkStateDirChain(clean, false)
	if err != nil {
		return err
	}
	src := filepath.Join(clean, harness.StateDir, modelsPolicyFile)
	if !ok {
		return fmt.Errorf("--stage-models-policy: missing %s", src)
	}
	_, present, err := readRegularModelsFile(src, maxModelsPolicyStageBytes)
	if err != nil {
		return fmt.Errorf("--stage-models-policy: %w", err)
	}
	if !present {
		return fmt.Errorf("--stage-models-policy: missing %s", src)
	}
	return nil
}

func stageModelsFile(realHome, scratchHome, fileName string, maxBytes int) error {
	realClean := filepath.Clean(strings.TrimSpace(realHome))
	scratchClean := filepath.Clean(strings.TrimSpace(scratchHome))
	if realClean == "" || realClean == "." || scratchClean == "" || scratchClean == "." {
		return nil
	}
	ok, err := checkStateDirChain(realClean, false)
	if err != nil || !ok {
		return err
	}
	src := filepath.Join(realClean, harness.StateDir, fileName)
	data, present, err := readRegularModelsFile(src, maxBytes)
	if err != nil || !present {
		return err
	}
	if _, err := checkStateDirChain(scratchClean, true); err != nil {
		return err
	}
	dst := filepath.Join(scratchClean, harness.StateDir, fileName)
	return writeReadOnlyFileAtomic(dst, data, 0o400)
}

func checkStateDirChain(home string, create bool) (bool, error) {
	st, err := os.Lstat(home)
	if errors.Is(err, fs.ErrNotExist) {
		if !create {
			return false, nil
		}
		if err := os.MkdirAll(home, 0o700); err != nil {
			return false, err
		}
		st, err = os.Lstat(home)
	}
	if err != nil {
		return false, err
	}
	if st.Mode()&os.ModeSymlink != 0 || !st.IsDir() {
		return false, fmt.Errorf("%s is not a regular directory", home)
	}
	cur := home
	for _, part := range strings.Split(filepath.ToSlash(harness.StateDir), "/") {
		if part == "" || part == "." {
			continue
		}
		cur = filepath.Join(cur, part)
		if create {
			if err := mkdirExisting(cur); err != nil {
				return false, err
			}
		}
		st, err := os.Lstat(cur)
		if errors.Is(err, fs.ErrNotExist) && !create {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if st.Mode()&os.ModeSymlink != 0 || !st.IsDir() {
			return false, fmt.Errorf("%s is not a regular directory", cur)
		}
	}
	return true, nil
}

func readRegularModelsFile(src string, maxBytes int) ([]byte, bool, error) {
	st, err := os.Lstat(src)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if !st.Mode().IsRegular() {
		return nil, false, fmt.Errorf("%s is not a regular file", src)
	}
	f, err := OpenRegular(src, os.O_RDONLY)
	if err != nil {
		return nil, false, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, int64(maxBytes)+1))
	if err != nil {
		return nil, false, err
	}
	if len(data) > maxBytes {
		return nil, false, fmt.Errorf("%s exceeds %d bytes", src, maxBytes)
	}
	return data, true, nil
}

func writeReadOnlyFileAtomic(dst string, data []byte, mode os.FileMode) error {
	if st, err := os.Lstat(dst); err == nil && !st.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file", dst)
	}
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".models-stage-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, dst); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}

func appendAgyROPaths(dst []string, realHome, bin string) []string {
	if strings.TrimSpace(bin) == "" {
		return dst
	}
	dst = addPathPair(dst, bin)
	if bundle := agyInstallBundleDir(realHome, bin); bundle != "" {
		dst = addPathPair(dst, bundle)
	}
	return dst
}

func agyInstallBundleDir(realHome, bin string) string {
	resolved := filepath.Clean(bin)
	if r, err := filepath.EvalSymlinks(resolved); err == nil && r != "" {
		resolved = filepath.Clean(r)
	}
	if !filepath.IsAbs(resolved) {
		return ""
	}
	home := normalizeHomePath(effectiveRealHome(realHome))
	for cur := filepath.Dir(resolved); cur != "" && cur != filepath.Dir(cur); cur = filepath.Dir(cur) {
		if strings.HasSuffix(strings.ToLower(filepath.Base(cur)), ".app") {
			if isSafeAgyBundleDir(cur, home) {
				return cur
			}
			return ""
		}
	}
	if !isAgyExecutableName(resolved) {
		return ""
	}
	dir := filepath.Dir(resolved)
	if strings.EqualFold(filepath.Base(dir), "bin") {
		grand := filepath.Dir(dir)
		if hasAgyBundleName(grand) && isSafeAgyBundleDir(grand, home) {
			return grand
		}
		return ""
	}
	if hasAgyBundleName(dir) && isSafeAgyBundleDir(dir, home) {
		return dir
	}
	return ""
}

func normalizeHomePath(home string) string {
	home = strings.TrimSpace(home)
	if home == "" {
		return ""
	}
	clean := filepath.Clean(home)
	if r, err := filepath.EvalSymlinks(clean); err == nil && r != "" {
		return filepath.Clean(r)
	}
	return clean
}

func isAgyExecutableName(p string) bool {
	base := strings.ToLower(filepath.Base(p))
	return base == "agy" || strings.HasPrefix(base, "agy-") || strings.Contains(base, "antigravity")
}

func hasAgyBundleName(dir string) bool {
	base := strings.ToLower(filepath.Base(dir))
	return strings.Contains(base, "antigravity") || base == "agy" || strings.HasPrefix(base, "agy-") || strings.HasPrefix(base, ".agy")
}

func isSafeAgyBundleDir(dir, realHome string) bool {
	clean := filepath.Clean(dir)
	if !filepath.IsAbs(clean) || clean == "/" || filepath.Dir(clean) == clean {
		return false
	}
	if strings.TrimSpace(realHome) == "" {
		return false
	}
	if isBroadOrTempDir(clean) {
		return false
	}
	return !violatesHomeConfinement(clean, realHome)
}

func pathEqualOS(a, b string, caseInsensitive bool) bool {
	if caseInsensitive {
		return strings.EqualFold(a, b)
	}
	return a == b
}

func withinOS(p, root string, caseInsensitive bool) bool {
	if caseInsensitive {
		return within(strings.ToLower(p), strings.ToLower(root))
	}
	return within(p, root)
}

func isBroadOrTempDir(clean string) bool {
	return isBroadOrTempDirForOS(clean, runtime.GOOS == "darwin")
}

func isBroadOrTempDirForOS(clean string, caseInsensitive bool) bool {
	tmp := filepath.Clean(os.TempDir())
	if pathEqualOS(clean, tmp, caseInsensitive) {
		return true
	}
	if resTmp, err := filepath.EvalSymlinks(tmp); err == nil && pathEqualOS(clean, filepath.Clean(resTmp), caseInsensitive) {
		return true
	}
	for _, b := range forbiddenBundleRoots {
		if pathEqualOS(clean, b, caseInsensitive) {
			return true
		}
	}
	return false
}

func violatesHomeConfinement(clean, realHome string) bool {
	return violatesHomeConfinementForOS(clean, realHome, runtime.GOOS == "darwin")
}

func violatesHomeConfinementForOS(clean, realHome string, caseInsensitive bool) bool {
	if withinOS(realHome, clean, caseInsensitive) {
		return true
	}
	protectedContainers := []string{".local", filepath.Join(".local", "bin"), filepath.Join(".local", "share"), "Applications", "Library"}
	for _, rel := range protectedContainers {
		if withinOS(filepath.Join(realHome, rel), clean, caseInsensitive) {
			return true
		}
	}
	forbiddenTrees := []string{".config", harness.StateDir, ".ssh", ".gnupg", ".gemini", ".aws", ".kube"}
	for _, rel := range forbiddenTrees {
		target := filepath.Join(realHome, rel)
		if withinOS(clean, target, caseInsensitive) || withinOS(target, clean, caseInsensitive) {
			return true
		}
	}
	return false
}
