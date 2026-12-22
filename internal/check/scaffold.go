package check

import (
	"strings"

	"github.com/kesokaj/fyr/internal/trail"
)

const (
	scaffoldMissingText = "mandatory scaffold doc missing (run /fyr-init-project)"
	scaffoldLogNote     = "scaffold-log-note: LOG.md is retired; activity log lives in brain.db (query via fyr record log; remove LOG.md with git rm LOG.md)"
)

// scaffoldDocsRule verifies the mandatory 9-item scaffold on disk (ADR-549).
// Unscaffolded repos (no non-symlink .agents/) stay silent; enforced scaffolds
// emit blocking scaffold-docs findings; minimal .agents/ fixtures emit an
// advisory scaffold-docs-note; legacy LOG.md emits an advisory scaffold-log-note.
func (k *checker) scaffoldDocsRule() ([]Finding, []string) {
	hasAgentsDir, missing := trail.MissingScaffoldDocs(k.top)
	if !hasAgentsDir {
		return nil, nil
	}
	var findings []Finding
	var notes []string
	if trail.IsEnforcedScaffoldRepo(k.top) {
		for _, item := range missing {
			findings = append(findings, Finding{
				Where: item,
				Rule:  "scaffold-docs",
				Text:  scaffoldMissingText,
			})
		}
	} else if len(missing) > 0 {
		notes = append(notes, "scaffold-docs-note: .agents/ exists with incomplete scaffold (missing: "+strings.Join(missing, ", ")+") — run /fyr-init-project")
	}
	if trail.HasLegacyLogFile(k.top) {
		notes = append(notes, scaffoldLogNote)
	}
	return findings, notes
}
