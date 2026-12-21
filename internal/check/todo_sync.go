package check

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"regexp"
	"sort"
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
	todoText, todoOK, todoFail := k.readSyncDoc("TODO.md")
	dreamText, dreamOK, dreamFail := k.readSyncDoc("DREAM.md")
	var findings []Finding
	if todoFail != nil {
		findings = append(findings, *todoFail)
	}
	if dreamFail != nil {
		findings = append(findings, *dreamFail)
	}
	var legacyNote string
	if todoOK {
		workIDs, hasLegacy, todoMarkerErr := parseTodoWorkAndLegacy(todoText)
		findings = append(findings, missingTodoWorkFindings(recs, workIDs)...)
		if todoMarkerErr != "" {
			legacyNote = "dream-proposal-sync: " + todoMarkerErr
		} else if hasLegacy {
			legacyNote = "dream-proposal-sync: TODO.md still has legacy auto-proposals markers; run fyr record sync-todo"
		}
	}
	if !todoOK && !dreamOK {
		return findings, nil
	}
	var notes []string
	if legacyNote != "" {
		notes = append(notes, legacyNote)
	}
	if dreamFail == nil {
		propIDs := map[string]bool{}
		var dreamMarkerErr string
		if dreamOK {
			propIDs, dreamMarkerErr = parseDreamProposalIDs(dreamText)
		}
		notes = append(notes, k.dreamProposalSyncNotes(home, propIDs, dreamMarkerErr)...)
	}
	return findings, notes
}

func (k *checker) readSyncDoc(name string) (string, bool, *Finding) {
	fi, err := k.root.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, &Finding{Where: name, Rule: "todo-sync", Text: fmt.Sprintf("%s unreadable: %v", name, err)}
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return "", false, &Finding{Where: name, Rule: "todo-sync", Text: fmt.Sprintf("%s is a symlink (refused fail-closed)", name)}
	}
	data, err := k.readFile(name)
	if err != nil {
		return "", false, &Finding{Where: name, Rule: "todo-sync", Text: fmt.Sprintf("%s unreadable: %v", name, err)}
	}
	return string(data), true, nil
}

func parseTodoWorkAndLegacy(text string) (workIDs map[string]bool, hasLegacy bool, markerErr string) {
	workIDs = map[string]bool{}
	rawLines := splitNormalizedLines(text)
	fenced, _ := scanFences(rawLines)
	_, _, hasLegacy, markerErr = scanProposalMarkers("TODO.md", rawLines, fenced)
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
	}
	return workIDs, hasLegacy, markerErr
}

func parseDreamProposalIDs(text string) (propIDs map[string]bool, markerErr string) {
	propIDs = map[string]bool{}
	rawLines := splitNormalizedLines(text)
	fenced, _ := scanFences(rawLines)
	startIdx, endIdx, _, markerErr := scanProposalMarkers("DREAM.md", rawLines, fenced)
	if markerErr != "" || startIdx < 0 {
		return propIDs, markerErr
	}
	inComment := false
	for i, l := range rawLines {
		if fenced[i] {
			continue
		}
		var clean string
		clean, inComment = todoSyncStripComments(l, inComment)
		if i > startIdx && i < endIdx {
			for _, id := range todoProposalIDRe.FindAllString(clean, -1) {
				propIDs[id] = true
			}
		}
	}
	return propIDs, ""
}

func scanProposalMarkers(name string, rawLines []string, fenced []bool) (startIdx, endIdx int, hasAny bool, markerErr string) {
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
	return startIdx, endIdx, startCount > 0 || endCount > 0, validateProposalMarkerCounts(name, startIdx, endIdx, startCount, endCount)
}

func validateProposalMarkerCounts(name string, startIdx, endIdx, startCount, endCount int) string {
	if startCount > 1 || endCount > 1 {
		return name + " has duplicate auto-proposals markers"
	}
	if startCount != endCount {
		return name + " has unmatched auto-proposals marker"
	}
	if startCount == 0 {
		return ""
	}
	if endIdx < startIdx {
		return name + " has end marker before start marker"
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

func (k *checker) dreamProposalSyncNotes(home string, propIDs map[string]bool, markerErr string) []string {
	var notes []string
	if markerErr != "" {
		notes = append(notes, "dream-proposal-sync: "+markerErr)
	}
	if len(propIDs) > trail.MaxTodoProposals {
		notes = append(notes, fmt.Sprintf("dream-proposal-sync: DREAM.md lists %d proposals (display cap %d); run fyr record sync-todo", len(propIDs), trail.MaxTodoProposals))
	}
	if strings.TrimSpace(home) == "" {
		return notes
	}
	openProps, err := brain.DisplayedRepoProposals(home, k.top)
	if err != nil {
		return append(notes, fmt.Sprintf("dream-proposal-sync: could not read open proposals: %v", err))
	}
	if missing := missingTodoProposalIDs(openProps, propIDs); len(missing) > 0 {
		notes = append(notes, formatDreamProposalSyncNote(missing))
	}
	orphanNote, err := k.dreamProposalOrphanNote(home, propIDs, openProps)
	if err != nil {
		return append(notes, fmt.Sprintf("dream-proposal-sync: could not read open proposals: %v", err))
	}
	if orphanNote != "" {
		notes = append(notes, orphanNote)
	}
	return notes
}

func missingTodoProposalIDs(openProps []brain.Record, propIDs map[string]bool) []string {
	var missing []string
	for _, r := range openProps {
		if !propIDs[r.ID] {
			missing = append(missing, redact.Redact(r.ID))
		}
	}
	return missing
}

func (k *checker) dreamProposalOrphanNote(home string, propIDs map[string]bool, displayed []brain.Record) (string, error) {
	if len(propIDs) == 0 {
		return "", nil
	}
	fi, err := os.Lstat(brain.Path(home))
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if !fi.Mode().IsRegular() || fi.Size() == 0 {
		return "", nil
	}
	allOpen := displayed
	if len(displayed) >= trail.MaxTodoProposals {
		allOpen, err = brain.OpenRepoProposals(home, k.top)
		if err != nil {
			return "", err
		}
	}
	orphans := orphanedTodoProposalIDs(allOpen, propIDs)
	if len(orphans) == 0 {
		return "", nil
	}
	return formatDreamProposalOrphanNote(orphans), nil
}

func orphanedTodoProposalIDs(openProps []brain.Record, propIDs map[string]bool) []string {
	openIDs := make(map[string]bool, len(openProps))
	for _, r := range openProps {
		openIDs[r.ID] = true
	}
	var orphans []string
	for id := range propIDs {
		if !openIDs[id] {
			orphans = append(orphans, id)
		}
	}
	sort.Strings(orphans)
	for i, id := range orphans {
		orphans[i] = redact.Redact(id)
	}
	return orphans
}

func summarizeTodoProposalIDs(ids []string) (shown, extra, noun string) {
	view := ids
	if len(ids) > maxTodoProposalNoteIDs {
		view = ids[:maxTodoProposalNoteIDs]
		extra = fmt.Sprintf(", +%d more", len(ids)-maxTodoProposalNoteIDs)
	}
	noun = "proposals"
	if len(ids) == 1 {
		noun = "proposal"
	}
	return strings.Join(view, ", "), extra, noun
}

func formatDreamProposalSyncNote(missing []string) string {
	shown, extra, noun := summarizeTodoProposalIDs(missing)
	return fmt.Sprintf("dream-proposal-sync: %d open %s missing from DREAM.md (%s%s); run fyr record sync-todo", len(missing), noun, shown, extra)
}

func formatDreamProposalOrphanNote(orphans []string) string {
	shown, extra, noun := summarizeTodoProposalIDs(orphans)
	return fmt.Sprintf("dream-proposal-orphan: %d DREAM.md %s absent or not open in brain.db (%s%s); run fyr record sync-todo", len(orphans), noun, shown, extra)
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
