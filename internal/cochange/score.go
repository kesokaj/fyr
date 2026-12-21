// Package cochange mines bounded, incremental historical file co-change
// statistics from git history using only the Go standard library.
package cochange

const (
	// MaxHistoryCommits bounds each git log scan to the newest N non-merge commits.
	MaxHistoryCommits = 1000
	// MaxFilesPerCommit skips bulk commits touching more than N qualifying files.
	MaxFilesPerCommit = 25
	// MinCoCommits is the minimum shared commit count required for a co-change signal.
	MinCoCommits = 3
)

// DirectionalProb returns P(B|A) = coCommits / commitsTarget, or 0 when either
// count is non-positive.
func DirectionalProb(coCommits, commitsTarget int) float64 {
	if coCommits <= 0 || commitsTarget <= 0 {
		return 0
	}
	return float64(coCommits) / float64(commitsTarget)
}
