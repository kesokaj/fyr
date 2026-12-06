package check

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"regexp"
	"strings"

	"github.com/kesokaj/fyr/internal/brain"
	"github.com/kesokaj/fyr/internal/redact"
	"github.com/kesokaj/fyr/internal/trail"
)

const maxTodoProposalNoteIDs = 5

var (
	todoWorkIDRe     = regexp.MustCompile(`\b(?:PLAN|BUG)-[A-Za-z0-9._-]+\b`)
	todoProposalIDRe = regexp.MustCompile(`\bPROPOSAL-[A-Za-z0-9._-]+\b`)
)

func (k *checker) todoSyncRule(recs []brain.Record, home string) ([]Finding, []string) {
	text, ok, fail := k.readTodoForSync()
	if fail != nil {
		return []Finding{*fail}, nil
	}
	if !ok {
		return nil, nil
	}
	workIDs, propIDs, markerErr := parseTodoSyncIDs(text)
	findings := missingTodoWorkFindings(recs, workIDs)
	notes := k.todoProposalSyncNotes(home, propIDs, markerErr)
	return findings, notes
}

func (k *checker) readTodoForSync() (string, bool, *Finding) {
	fi, err := k.root.Lstat("TODO.md")
	if errors.Is(err, fs.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, &Finding{Where: "TODO.md", Rule: "todo-sync", Text: fmt.Sprintf("TODO.md unreadable: %v", err)}
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return "", false, &Finding{Where: "TODO.md", Rule: "todo-sync", Text: "TODO.md is a symlink (refused fail-closed)"}
	}
	data, err := k.readFile("TODO.md")
	if err != nil {
		return "", false, &Finding{Where: "TODO.md", Rule: "todo-sync", Text: fmt.Sprintf("TODO.md unreadable: %v", err)}
	}
	return string(data), true, nil
}

func parseTodoSyncIDs(text string) (workIDs, propIDs map[string]bool, markerErr string) {
	workIDs = map[string]bool{}
	propIDs = map[string]bool{}
	rawLines := splitNormalizedLines(text)
	fenced, _ := scanFences(rawLines)
	startIdx, endIdx, markerErr := scanTodoProposalMarkers(rawLines, fenced)
	inComment := false
	for i, l := range rawLines {
		if fenced[i] {
			continue
		}
		var clean string
		clean, inComment = todoSyncStripComments(l, inComment)
		for _, id := range todoWorkIDRe.FindAllString(clean, -1) {
			workIDs[id] = true
		}
		if markerErr == "" && startIdx >= 0 && i > startIdx && i < endIdx {
			for _, id := range todoProposalIDRe.FindAllString(clean, -1) {
				propIDs[id] = true
			}
		}
	}
	return workIDs, propIDs, markerErr
}

func scanTodoProposalMarkers(rawLines []string, fenced []bool) (startIdx, endIdx int, markerErr string) {
	startIdx, endIdx = -1, -1
	var startCount, endCount int
	inComment := false
	for i, l := range rawLines {
		if fenced[i] {
			continue
		}
		wasInComment := inComment
		_, inComment = todoSyncStripComments(l, inComment)
		if wasInComment {
			continue
		}
		switch strings.TrimSpace(l) {
		case trail.TodoProposalsStart:
			startIdx = i
			startCount++
		case trail.TodoProposalsEnd:
			endIdx = i
			endCount++
		}
	}
	return startIdx, endIdx, validateTodoMarkerCounts(startIdx, endIdx, startCount, endCount)
}

func validateTodoMarkerCounts(startIdx, endIdx, startCount, endCount int) string {
	if startCount > 1 || endCount > 1 {
		return "TODO.md has duplicate auto-proposals markers"
	}
	if startCount != endCount {
		return "TODO.md has unmatched auto-proposals marker"
	}
	if startCount == 0 {
		return ""
	}
	if endIdx < startIdx {
		return "TODO.md has end marker before start marker"
	}
	return ""
}

func missingTodoWorkFindings(recs []brain.Record, workIDs map[string]bool) []Finding {
	var out []Finding
	for _, r := range recs {
		if r.Kind != "plan" && r.Kind != "bug" {
			continue
		}
		if strings.ToLower(strings.TrimSpace(r.Status)) != "open" {
			continue
		}
		if !workIDs[r.ID] {
			out = append(out, Finding{
				Where: "TODO.md",
				Rule:  "todo-sync",
				Text:  fmt.Sprintf("open %s %s is missing from TODO.md", r.Kind, redact.Redact(r.ID)),
			})
		}
	}
	return out
}

func (k *checker) todoProposalSyncNotes(home string, propIDs map[string]bool, markerErr string) []string {
	var notes []string
	if markerErr != "" {
		notes = append(notes, "todo-proposal-sync: "+markerErr)
	}
	if len(propIDs) > trail.MaxTodoProposals {
		notes = append(notes, fmt.Sprintf("todo-proposal-sync: TODO.md lists %d proposals (display cap %d); run fyr record sync-todo", len(propIDs), trail.MaxTodoProposals))
	}
	if strings.TrimSpace(home) == "" {
		return notes
	}
	openProps, err := brain.DisplayedRepoProposals(home, k.top)
	if err != nil {
		return append(notes, fmt.Sprintf("todo-proposal-sync: could not read open proposals: %v", err))
	}
	var missing []string
	for _, r := range openProps {
		if !propIDs[r.ID] {
			missing = append(missing, redact.Redact(r.ID))
		}
	}
	if len(missing) > 0 {
		notes = append(notes, formatTodoProposalSyncNote(missing))
	}
	return notes
}

func formatTodoProposalSyncNote(missing []string) string {
	shown := missing
	extra := ""
	if len(missing) > maxTodoProposalNoteIDs {
		shown = missing[:maxTodoProposalNoteIDs]
		extra = fmt.Sprintf(", +%d more", len(missing)-maxTodoProposalNoteIDs)
	}
	noun := "proposals"
	if len(missing) == 1 {
		noun = "proposal"
	}
	return fmt.Sprintf("todo-proposal-sync: %d open %s missing from TODO.md (%s%s); run fyr record sync-todo", len(missing), noun, strings.Join(shown, ", "), extra)
}

func todoSyncStripComments(l string, inComment bool) (string, bool) {
	masked, _ := lineCodeSpans(l)
	var b strings.Builder
	for i := 0; i < len(masked); {
		if inComment {
			if end := strings.Index(masked[i:], "-->"); end >= 0 {
				i += end + 3
				inComment = false
				continue
			}
			return b.String(), true
		}
		if start := strings.Index(masked[i:], "<!--"); start >= 0 {
			b.WriteString(l[i : i+start])
			i += start + 4
			inComment = true
			continue
		}
		b.WriteString(l[i:])
		break
	}
	return b.String(), inComment
}
