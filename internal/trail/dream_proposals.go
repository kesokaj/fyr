package trail

import (
	"bytes"
	"errors"
	"os"
	"strings"
)

// DreamProposalsHeader is the canonical header written when creating root/DREAM.md.
const DreamProposalsHeader = "# DREAM\n\n<!-- Track 3: queued global proposals (<= 20 rows, ADR-548, ADR-549, ADR-552).\n     One short row per entry; full details live in brain.db (fyr record get --global <ID>). -->\n\n## Auto / Proposals\n\n<!-- fyr:auto-proposals:start -->\n<!-- fyr:auto-proposals:end -->\n"

type dreamWritePlan struct {
	dreamData   []byte
	dreamMode   os.FileMode
	writeDream  bool
	todoData    []byte
	todoMode    os.FileMode
	todoCleaned bool
}

// ReplaceDreamProposalsBlock projects entries into root/DREAM.md (creating it
// when absent, even with 0 entries) and strips any legacy fenced Auto / Proposals
// block from root/TODO.md while preserving all outside bytes byte-for-byte.
func ReplaceDreamProposalsBlock(root string, entries []TodoProposalEntry) (dreamChanged bool, todoCleaned bool, err error) {
	if strings.TrimSpace(root) == "" {
		return false, false, os.ErrInvalid
	}
	fsRoot, err := os.OpenRoot(root)
	if err != nil {
		return false, false, err
	}
	defer fsRoot.Close()
	plan, err := dreamPlanUpdate(fsRoot, root, entries)
	if err != nil {
		return false, false, err
	}
	if plan.writeDream {
		if err := todoLogWriteAtomic(fsRoot, root, "DREAM.md", plan.dreamData, plan.dreamMode, true); err != nil {
			return false, false, err
		}
		dreamChanged = true
	}
	if plan.todoCleaned {
		if err := todoLogWriteAtomic(fsRoot, root, "TODO.md", plan.todoData, plan.todoMode, false); err != nil {
			return dreamChanged, false, err
		}
	}
	return dreamChanged, plan.todoCleaned, nil
}

func dreamPlanUpdate(fsRoot *os.Root, root string, entries []TodoProposalEntry) (dreamWritePlan, error) {
	dreamOrig, dreamMode, dreamExists, err := todoLogReadRegular(fsRoot, root, "DREAM.md")
	if err != nil {
		return dreamWritePlan{}, err
	}
	dreamBase := dreamOrig
	if !dreamExists {
		dreamBase, dreamMode = []byte(DreamProposalsHeader), 0o644
	}
	dreamUpdated, err := dreamRenderBlock(dreamBase, entries)
	if err != nil {
		return dreamWritePlan{}, err
	}
	todoOrig, todoMode, todoExists, err := todoLogReadRegular(fsRoot, root, "TODO.md")
	if err != nil {
		return dreamWritePlan{}, err
	}
	var todoUpdated []byte
	var todoCleaned bool
	if todoExists {
		if todoUpdated, todoCleaned, err = dreamStripLegacyTodoBlock(todoOrig); err != nil {
			return dreamWritePlan{}, err
		}
	}
	return dreamWritePlan{
		dreamData:   dreamUpdated,
		dreamMode:   dreamMode,
		writeDream:  !dreamExists || !bytes.Equal(dreamUpdated, dreamOrig),
		todoData:    todoUpdated,
		todoMode:    todoMode,
		todoCleaned: todoCleaned,
	}, nil
}

func dreamValidateFile(fsRoot *os.Root, root string) (bool, error) {
	orig, _, exists, err := todoLogReadRegular(fsRoot, root, "DREAM.md")
	if err != nil || !exists {
		return exists, err
	}
	_, _, _, _, err = dreamFindMarkersNamed("DREAM.md", orig)
	return true, err
}

func dreamFindMarkersNamed(name string, data []byte) (startIdx, endIdx int, spans []todoLogLineSpan, found bool, err error) {
	spans = todoLogScanLines(data)
	startIdx, endIdx = -1, -1
	var startCount, endCount int
	for i, sp := range spans {
		line := strings.TrimSpace(string(data[sp.start:sp.contentEnd]))
		switch line {
		case TodoProposalsStart:
			startIdx, startCount = i, startCount+1
		case TodoProposalsEnd:
			endIdx, endCount = i, endCount+1
		}
	}
	if startCount > 1 || endCount > 1 {
		return -1, -1, spans, false, errors.New(name + " has duplicate auto-proposals markers")
	}
	if startCount != endCount {
		return -1, -1, spans, false, errors.New(name + " has unmatched auto-proposals marker")
	}
	if startCount == 0 {
		return -1, -1, spans, false, nil
	}
	if endIdx < startIdx {
		return -1, -1, spans, false, errors.New(name + " has end marker before start marker")
	}
	return startIdx, endIdx, spans, true, nil
}

func dreamRenderBlock(orig []byte, entries []TodoProposalEntry) ([]byte, error) {
	startIdx, endIdx, spans, hasMarkers, err := dreamFindMarkersNamed("DREAM.md", orig)
	if err != nil {
		return nil, err
	}
	rows := todoLogFormatProposalRows(entries)
	if !hasMarkers {
		if len(rows) == 0 {
			return orig, nil
		}
		var b strings.Builder
		b.Write(orig)
		b.WriteString(todoLogAppendSep(orig))
		b.WriteString(TodoProposalsHeading + "\n\n" + TodoProposalsStart + "\n")
		b.WriteString(strings.Join(rows, "\n") + "\n" + TodoProposalsEnd + "\n")
		return []byte(b.String()), nil
	}
	var b strings.Builder
	b.Grow(len(orig) + 128)
	b.Write(orig[:spans[startIdx].end])
	if len(rows) > 0 {
		b.WriteString(strings.Join(rows, "\n") + "\n")
	}
	b.Write(orig[spans[endIdx].start:])
	return []byte(b.String()), nil
}

func dreamStripLegacyTodoBlock(orig []byte) ([]byte, bool, error) {
	startIdx, endIdx, spans, found, err := dreamFindMarkersNamed("TODO.md", orig)
	if err != nil || !found {
		return orig, false, err
	}
	blockStart := dreamFindHeadingStart(orig, spans, startIdx)
	updated := dreamRemoveBlockRange(orig, spans, blockStart, endIdx)
	return updated, !bytes.Equal(updated, orig), nil
}

func dreamFindHeadingStart(orig []byte, spans []todoLogLineSpan, startIdx int) int {
	for i := startIdx - 1; i >= 0; i-- {
		line := strings.TrimSpace(string(orig[spans[i].start:spans[i].contentEnd]))
		if line == "" {
			continue
		}
		if line == TodoProposalsHeading {
			return i
		}
		break
	}
	return startIdx
}

func dreamRemoveBlockRange(orig []byte, spans []todoLogLineSpan, blockStart, endIdx int) []byte {
	firstBlankBefore := blockStart
	for firstBlankBefore > 0 && strings.TrimSpace(string(orig[spans[firstBlankBefore-1].start:spans[firstBlankBefore-1].contentEnd])) == "" {
		firstBlankBefore--
	}
	afterBlanks := endIdx + 1
	for afterBlanks < len(spans) && strings.TrimSpace(string(orig[spans[afterBlanks].start:spans[afterBlanks].contentEnd])) == "" {
		afterBlanks++
	}
	hasBefore := firstBlankBefore > 0
	hasAfter := afterBlanks < len(spans)
	switch {
	case hasBefore && hasAfter:
		cutEnd := spans[endIdx].end
		if firstBlankBefore < blockStart {
			cutEnd = spans[afterBlanks].start
		}
		return append(append([]byte(nil), orig[:spans[blockStart].start]...), orig[cutEnd:]...)
	case hasBefore:
		return append([]byte(nil), orig[:spans[firstBlankBefore].start]...)
	case hasAfter:
		return append([]byte(nil), orig[spans[afterBlanks].start:]...)
	default:
		return nil
	}
}
