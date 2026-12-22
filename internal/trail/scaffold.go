package trail

import (
	"os"
	"strings"
)

// MandatoryScaffoldFiles lists the 8 root files required in every fyr-scaffolded repository.
var MandatoryScaffoldFiles = []string{
	"README.md", "AGENTS.md", "PRD.md", "SDD.md", "TDD.md",
	"TODO.md", "ROADMAP.md", "DREAM.md",
}

// MandatoryScaffoldDirs lists the root directories required in every fyr-scaffolded repository.
var MandatoryScaffoldDirs = []string{"docs"}

// ScaffoldStatus summarizes the on-disk scaffold state of a repository inspected
// in a single os.OpenRoot pass (ADR-549).
type ScaffoldStatus struct {
	HasAgentsDir bool
	Enforced     bool
	Missing      []string
	HasLegacyLog bool
}

// InspectScaffold opens root once via os.OpenRoot and inspects its non-symlink
// .agents/ directory, mandatory 9-item scaffold files/dirs, enforcement
// threshold (>= 3 regular mandatory files), and legacy LOG.md presence.
func InspectScaffold(root string) ScaffoldStatus {
	if strings.TrimSpace(root) == "" {
		return ScaffoldStatus{}
	}
	fsRoot, err := os.OpenRoot(root)
	if err != nil {
		return ScaffoldStatus{}
	}
	defer fsRoot.Close()
	if !todoLogIsRealDir(fsRoot, ".agents") {
		return ScaffoldStatus{}
	}
	st := ScaffoldStatus{HasAgentsDir: true}
	present := 0
	for _, name := range MandatoryScaffoldFiles {
		if todoLogIsRegularFile(fsRoot, name) {
			present++
		} else {
			st.Missing = append(st.Missing, name)
		}
	}
	st.Enforced = present >= 3
	for _, dir := range MandatoryScaffoldDirs {
		if !todoLogIsRealDir(fsRoot, dir) {
			st.Missing = append(st.Missing, dir+"/")
		}
	}
	if fi, err := fsRoot.Lstat("LOG.md"); err == nil {
		mode := fi.Mode()
		st.HasLegacyLog = mode.IsRegular() || mode&os.ModeSymlink != 0
	}
	return st
}

// MissingScaffoldDocs checks whether root has a non-symlink .agents/ directory
// and, if so, returns missing mandatory files (regular non-symlink on disk) and
// directories (non-symlink dir on disk, suffixed with "/").
func MissingScaffoldDocs(root string) (hasAgentsDir bool, missing []string) {
	st := InspectScaffold(root)
	return st.HasAgentsDir, st.Missing
}

// IsEnforcedScaffoldRepo reports whether root is a full fyr-scaffolded repo
// eligible for hard scaffold-docs check findings: non-symlink .agents/ exists
// AND >= 3 of MandatoryScaffoldFiles exist as regular non-symlink files.
func IsEnforcedScaffoldRepo(root string) bool {
	return InspectScaffold(root).Enforced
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
