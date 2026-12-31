package trail

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	// TodoProposalsStart marks the start of the fenced Auto / Proposals block in DREAM.md (and legacy TODO.md).
	TodoProposalsStart = "<!-- fyr:auto-proposals:start -->"
	// TodoProposalsEnd marks the end of the fenced Auto / Proposals block in DREAM.md (and legacy TODO.md).
	TodoProposalsEnd = "<!-- fyr:auto-proposals:end -->"
	// TodoProposalsHeading is the Markdown heading prepended when appending a new block.
	TodoProposalsHeading = "## Auto / Proposals"
	// MaxLogEntryRunes caps brain.db activity_log entry summaries in Unicode runes.
	MaxLogEntryRunes = 240
	// MaxTodoProposals caps rendered rows in DREAM.md (and legacy TODO.md) ## Auto / Proposals.
	MaxTodoProposals = 20
	// MaxProposalSummaryRunes caps rendered DREAM.md proposal row summaries in Unicode runes.
	MaxProposalSummaryRunes = 80
)

const todoLogMaxFileBytes = 16 << 20

// TodoProposalEntry represents one open proposal line projected into DREAM.md (and legacy TODO.md).
type TodoProposalEntry struct {
	Date    string
	Target  string
	Kind    string
	Summary string
	ID      string
}

// LogEntry represents one chronological activity log entry stored in brain.db activity_log.
type LogEntry struct {
	Date    string
	Time    string
	Tag     string
	Summary string
	ID      string
}

// HasHarnessTree reports whether root holds a non-symlink harness layout with
// context/AGENTS.md as a regular file and skills as a real directory.
func HasHarnessTree(root string) bool {
	if strings.TrimSpace(root) == "" {
		return false
	}
	fsRoot, err := os.OpenRoot(root)
	if err != nil {
		return false
	}
	defer fsRoot.Close()
	return todoLogIsRealDir(fsRoot, "context") &&
		todoLogIsRegularFile(fsRoot, filepath.FromSlash("context/AGENTS.md")) &&
		todoLogIsRealDir(fsRoot, "skills")
}

func todoLogIsRealDir(fsRoot *os.Root, rel string) bool {
	fi, err := fsRoot.Lstat(rel)
	return err == nil && fi.Mode()&os.ModeSymlink == 0 && fi.IsDir()
}

func todoLogIsRegularFile(fsRoot *os.Root, rel string) bool {
	fi, err := fsRoot.Lstat(rel)
	return err == nil && fi.Mode()&os.ModeSymlink == 0 && fi.Mode().IsRegular()
}

// ReplaceTodoProposalsBlock updates only the fenced Auto / Proposals block in
// root/TODO.md while preserving everything outside the markers byte-for-byte.
func ReplaceTodoProposalsBlock(root string, entries []TodoProposalEntry) (bool, error) {
	if strings.TrimSpace(root) == "" {
		return false, os.ErrInvalid
	}
	fsRoot, err := os.OpenRoot(root)
	if err != nil {
		return false, err
	}
	defer fsRoot.Close()
	orig, mode, exists, err := todoLogReadRegular(fsRoot, root, "TODO.md")
	if err != nil {
		return false, err
	}
	if !exists {
		return false, fmt.Errorf("TODO.md: %w", os.ErrNotExist)
	}
	updated, err := todoLogRenderTodo(orig, entries)
	if err != nil || bytes.Equal(updated, orig) {
		return false, err
	}
	if err := todoLogWriteAtomic(fsRoot, root, "TODO.md", updated, mode, false); err != nil {
		return false, err
	}
	return true, nil
}

// ValidateTodoAndDreamFiles verifies root/TODO.md and root/DREAM.md are regular,
// size-bounded files with valid auto-proposals markers (never reading LOG.md).
func ValidateTodoAndDreamFiles(root string) error {
	if strings.TrimSpace(root) == "" {
		return os.ErrInvalid
	}
	fsRoot, err := os.OpenRoot(root)
	if err != nil {
		return err
	}
	defer fsRoot.Close()
	orig, _, todoExists, err := todoLogReadRegular(fsRoot, root, "TODO.md")
	if err != nil {
		return err
	}
	if todoExists {
		if _, _, _, err := todoLogFindMarkers(orig); err != nil {
			return err
		}
	}
	_, err = dreamValidateFile(fsRoot, root)
	return err
}

func todoLogReadRegular(fsRoot *os.Root, root, name string) ([]byte, fs.FileMode, bool, error) {
	fi, err := fsRoot.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		return nil, 0, false, nil
	}
	if err != nil {
		return nil, 0, false, err
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return nil, 0, false, fmt.Errorf("%w: %s is a symlink", ErrStampSymlink, name)
	}
	if !fi.Mode().IsRegular() {
		return nil, 0, false, fmt.Errorf("%w: %s is not a regular file", ErrStampNotRegular, name)
	}
	f, err := OpenRegular(filepath.Join(root, name))
	if err != nil {
		return nil, 0, false, err
	}
	defer f.Close()
	if finfo, err := f.Stat(); err != nil {
		return nil, 0, false, err
	} else if !os.SameFile(fi, finfo) {
		return nil, 0, false, fmt.Errorf("%w: %s changed during open", ErrStampNotRegular, name)
	}
	data, err := io.ReadAll(io.LimitReader(f, todoLogMaxFileBytes+1))
	if err != nil {
		return nil, 0, false, err
	}
	if len(data) > todoLogMaxFileBytes {
		return nil, 0, false, fmt.Errorf("%s exceeds %d bytes", name, todoLogMaxFileBytes)
	}
	return data, fi.Mode().Perm(), true, nil
}

func todoLogWriteAtomic(fsRoot *os.Root, root, name string, data []byte, mode fs.FileMode, allowCreate bool) error {
	tmp, err := os.CreateTemp(root, "."+name+".*.tmp")
	if err != nil {
		return err
	}
	tmpName, renamed := tmp.Name(), false
	defer func() {
		if !renamed {
			_ = tmp.Close()
			_ = os.Remove(tmpName)
		}
	}()
	if err := todoLogWriteTemp(tmp, data, mode); err != nil {
		return err
	}
	if err := todoLogCheckPreRename(fsRoot, name, allowCreate); err != nil {
		return err
	}
	if err := os.Rename(tmpName, filepath.Join(root, name)); err != nil {
		return err
	}
	renamed = true
	return nil
}

func todoLogWriteTemp(tmp *os.File, data []byte, mode fs.FileMode) error {
	if mode == 0 {
		mode = 0o644
	}
	if err := tmp.Chmod(mode); err != nil {
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	return tmp.Close()
}

func todoLogCheckPreRename(fsRoot *os.Root, name string, allowCreate bool) error {
	fi, err := fsRoot.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		if allowCreate {
			return nil
		}
		return err
	}
	if err != nil {
		return err
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%w: %s is a symlink", ErrStampSymlink, name)
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("%w: %s is not a regular file", ErrStampNotRegular, name)
	}
	return nil
}

type todoLogLineSpan struct {
	start      int
	contentEnd int
	end        int
}

func todoLogScanLines(data []byte) []todoLogLineSpan {
	if len(data) == 0 {
		return nil
	}
	var out []todoLogLineSpan
	for i := 0; i < len(data); {
		relNL := bytes.IndexByte(data[i:], '\n')
		if relNL < 0 {
			cEnd := len(data)
			if cEnd > i && data[cEnd-1] == '\r' {
				cEnd--
			}
			out = append(out, todoLogLineSpan{start: i, contentEnd: cEnd, end: len(data)})
			break
		}
		end := i + relNL + 1
		cEnd := i + relNL
		if cEnd > i && data[cEnd-1] == '\r' {
			cEnd--
		}
		out = append(out, todoLogLineSpan{start: i, contentEnd: cEnd, end: end})
		i = end
	}
	return out
}

func todoLogFindMarkers(data []byte) (startSpan, endSpan todoLogLineSpan, found bool, err error) {
	var startCount, endCount int
	for _, sp := range todoLogScanLines(data) {
		line := strings.TrimSpace(string(data[sp.start:sp.contentEnd]))
		switch line {
		case TodoProposalsStart:
			startSpan, startCount = sp, startCount+1
		case TodoProposalsEnd:
			endSpan, endCount = sp, endCount+1
		}
	}
	if startCount > 1 || endCount > 1 {
		return startSpan, endSpan, false, errors.New("TODO.md has duplicate auto-proposals markers")
	}
	if startCount != endCount {
		return startSpan, endSpan, false, errors.New("TODO.md has unmatched auto-proposals marker")
	}
	if startCount == 0 {
		return startSpan, endSpan, false, nil
	}
	if endSpan.start < startSpan.start {
		return startSpan, endSpan, false, errors.New("TODO.md has end marker before start marker")
	}
	return startSpan, endSpan, true, nil
}

func todoLogRenderTodo(orig []byte, entries []TodoProposalEntry) ([]byte, error) {
	startSpan, endSpan, hasMarkers, err := todoLogFindMarkers(orig)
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
	b.Write(orig[:startSpan.end])
	if len(rows) > 0 {
		b.WriteString(strings.Join(rows, "\n") + "\n")
	}
	b.Write(orig[endSpan.start:])
	return []byte(b.String()), nil
}

func todoLogAppendSep(data []byte) string {
	if len(data) == 0 || bytes.HasSuffix(data, []byte("\n\n")) {
		return ""
	}
	if bytes.HasSuffix(data, []byte("\n")) {
		return "\n"
	}
	return "\n\n"
}

// SortAndCapTodoProposalEntries returns a cloned slice sorted by Date DESC,
// ID DESC, Summary ASC, capped at limit when limit > 0, plus the omitted count.
func SortAndCapTodoProposalEntries(entries []TodoProposalEntry, limit int) ([]TodoProposalEntry, int) {
	if len(entries) == 0 {
		return nil, 0
	}
	out := slices.Clone(entries)
	slices.SortStableFunc(out, func(a, b TodoProposalEntry) int {
		if a.Date != b.Date {
			return strings.Compare(b.Date, a.Date)
		}
		if a.ID != b.ID {
			return strings.Compare(b.ID, a.ID)
		}
		return strings.Compare(a.Summary, b.Summary)
	})
	if limit > 0 && len(out) > limit {
		return out[:limit:limit], len(out) - limit
	}
	return out, 0
}

func todoLogFormatProposalRows(entries []TodoProposalEntry) []string {
	shown, omitted := SortAndCapTodoProposalEntries(entries, MaxTodoProposals)
	if len(shown) == 0 {
		return nil
	}
	rows := make([]string, 0, len(shown)+1)
	for _, e := range shown {
		rows = append(rows, todoLogFormatProposalRow(e))
	}
	if omitted > 0 {
		rows = append(rows, fmt.Sprintf("- … +%d older queued proposals omitted (run `fyr record list --global --kind proposal --open`)", omitted))
	}
	return rows
}

func todoLogClampSummary(s string, maxRunes int) string {
	s = strings.TrimSpace(s)
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	if maxRunes == 1 {
		return "…"
	}
	limit := maxRunes - 1
	cutByte := len(s)
	lastSpace := -1
	runes := 0
	for i, r := range s {
		if runes == limit {
			cutByte = i
			break
		}
		if r == ' ' && i > 0 {
			lastSpace = i
		}
		runes++
	}
	if lastSpace > 0 {
		cutByte = lastSpace
	}
	return strings.TrimRight(s[:cutByte], " ") + "…"
}

func todoLogFormatProposalRow(e TodoProposalEntry) string {
	date := todoLogSanitizeLine(e.Date)
	if date == "" {
		date = "-"
	}
	target := todoLogSanitizeLine(e.Target)
	if target == "" {
		target = "project"
	}
	kind := todoLogSanitizeLine(e.Kind)
	if kind == "" {
		kind = "proposal"
	}
	summary := todoLogClampSummary(todoLogSanitizeLine(e.Summary), MaxProposalSummaryRunes)
	if summary == "" {
		summary = "-"
	}
	id := todoLogSanitizeLine(strings.ReplaceAll(e.ID, "`", ""))
	if id == "" {
		id = "-"
	}
	return fmt.Sprintf("- %s · [%s/%s] %s (`%s`)", date, target, kind, summary, id)
}

func todoLogSanitizeLine(s string) string {
	s = strings.ToValidUTF8(s, "\ufffd")
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch {
		case r == '\r' || r == '\n' || r == '\t' || r == '\u2028' || r == '\u2029':
			b.WriteByte(' ')
		case unicode.IsControl(r) || unicode.Is(unicode.Cf, r):
			continue
		default:
			b.WriteRune(r)
		}
	}
	out := b.String()
	for strings.Contains(out, "<!--") || strings.Contains(out, "-->") {
		out = strings.NewReplacer("<!--", " ", "-->", " ").Replace(out)
	}
	return strings.Join(strings.Fields(out), " ")
}
