package trail

import (
	"os"
	"path/filepath"
	"strings"
)

// MandatoryScaffoldFiles lists the 8 root files required in every fyr-scaffolded repository.
var MandatoryScaffoldFiles = []string{
	"README.md", "AGENTS.md", "PRD.md", "SDD.md", "TDD.md",
	"TODO.md", "ROADMAP.md", "DREAM.md",
}

// MandatoryScaffoldDirs lists the root directories required in every fyr-scaffolded repository.
var MandatoryScaffoldDirs = []string{"docs"}

// MissingScaffoldDocs checks whether root has a non-symlink .agents/ directory
// and, if so, returns missing mandatory files (regular non-symlink on disk) and
// directories (non-symlink dir on disk, suffixed with "/").
func MissingScaffoldDocs(root string) (hasAgentsDir bool, missing []string) {
	if strings.TrimSpace(root) == "" {
		return false, nil
	}
	fsRoot, err := os.OpenRoot(root)
	if err != nil {
		return false, nil
	}
	defer fsRoot.Close()
	if !todoLogIsRealDir(fsRoot, ".agents") {
		return false, nil
	}
	for _, name := range MandatoryScaffoldFiles {
		if !todoLogIsRegularFile(fsRoot, name) {
			missing = append(missing, name)
		}
	}
	for _, dir := range MandatoryScaffoldDirs {
		if !todoLogIsRealDir(fsRoot, dir) {
			missing = append(missing, dir+"/")
		}
	}
	return true, missing
}

// IsEnforcedScaffoldRepo reports whether root is a full fyr-scaffolded repo
// eligible for hard scaffold-docs check findings: non-symlink .agents/ exists
// AND either non-symlink .agents/scratch/ exists OR >= 2 of MandatoryScaffoldFiles
// exist as regular non-symlink files.
func IsEnforcedScaffoldRepo(root string) bool {
	if strings.TrimSpace(root) == "" {
		return false
	}
	fsRoot, err := os.OpenRoot(root)
	if err != nil {
		return false
	}
	defer fsRoot.Close()
	if !todoLogIsRealDir(fsRoot, ".agents") {
		return false
	}
	if todoLogIsRealDir(fsRoot, filepath.FromSlash(".agents/scratch")) {
		return true
	}
	present := 0
	for _, name := range MandatoryScaffoldFiles {
		if todoLogIsRegularFile(fsRoot, name) {
			present++
			if present >= 2 {
				return true
			}
		}
	}
	return false
}

// HasLegacyLogFile reports whether root has a regular or symlinked LOG.md.
func HasLegacyLogFile(root string) bool {
	if strings.TrimSpace(root) == "" {
		return false
	}
	fsRoot, err := os.OpenRoot(root)
	if err != nil {
		return false
	}
	defer fsRoot.Close()
	fi, err := fsRoot.Lstat("LOG.md")
	if err != nil {
		return false
	}
	mode := fi.Mode()
	return mode.IsRegular() || mode&os.ModeSymlink != 0
}
