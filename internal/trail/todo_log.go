package trail

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	// TodoProposalsStart marks the start of the fenced Auto / Proposals block in TODO.md.
	TodoProposalsStart = "<!-- fyr:auto-proposals:start -->"
	// TodoProposalsEnd marks the end of the fenced Auto / Proposals block in TODO.md.
	TodoProposalsEnd = "<!-- fyr:auto-proposals:end -->"
	// TodoProposalsHeading is the Markdown heading prepended when appending a new block.
	TodoProposalsHeading = "## Auto / Proposals"
	// MaxLogEntryRunes caps formatted LOG.md bullet lines in Unicode runes.
	MaxLogEntryRunes = 240
	// MaxTodoProposals caps rendered rows in TODO.md ## Auto / Proposals.
	MaxTodoProposals = 20
)

const (
	todoLogMaxFileBytes = 16 << 20
	todoLogHeader       = "# LOG\n\n<!-- Reverse-chronological activity ledger managed deterministically by fyr. -->\n"
)

// TodoProposalEntry represents one open proposal line projected into TODO.md.
type TodoProposalEntry struct {
	Date    string
	Target  string
	Kind    string
	Summary string
	ID      string
}

// LogEntry represents one chronological activity ledger line prepended to LOG.md.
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

// PrependLogEntry validates entry, deduplicates by (ID), and prepends one
// reverse-chronological entry to root/LOG.md (creating LOG.md when absent).
func PrependLogEntry(root string, entry LogEntry) (bool, error) {
	if strings.TrimSpace(root) == "" {
		return false, os.ErrInvalid
	}
	id, date, err := todoLogValidateEntry(entry)
	if err != nil {
		return false, err
	}
	fsRoot, err := os.OpenRoot(root)
	if err != nil {
		return false, err
	}
	defer fsRoot.Close()
	orig, mode, exists, err := todoLogReadRegular(fsRoot, root, "LOG.md")
	if err != nil {
		return false, err
	}
	if exists && strings.Contains(string(orig), "("+id+")") {
		return false, nil
	}
	updated := todoLogBuildUpdatedLog(orig, exists, date, todoLogFormatEntry(entry, id))
	if bytes.Equal(updated, orig) {
		return false, nil
	}
	if !exists {
		mode = 0o644
	}
	if err := todoLogWriteAtomic(fsRoot, root, "LOG.md", updated, mode, true); err != nil {
		return false, err
	}
	return true, nil
}

// ValidateTodoAndLogFiles verifies root/TODO.md and root/LOG.md are regular,
// size-bounded files and that any auto-proposals markers in TODO.md are valid.
func ValidateTodoAndLogFiles(root string) error {
	if strings.TrimSpace(root) == "" {
		return os.ErrInvalid
	}
	fsRoot, err := os.OpenRoot(root)
	if err != nil {
		return err
	}
	defer fsRoot.Close()
	orig, _, exists, err := todoLogReadRegular(fsRoot, root, "TODO.md")
	if err != nil || !exists {
		return err
	}
	if _, _, _, err := todoLogFindMarkers(orig); err != nil {
		return err
	}
	_, _, _, err = todoLogReadRegular(fsRoot, root, "LOG.md")
	return err
}

func todoLogValidateEntry(entry LogEntry) (id, date string, err error) {
	id = todoLogSanitizeLine(entry.ID)
	date = todoLogSanitizeLine(entry.Date)
	if id == "" || date == "" {
		return "", "", fmt.Errorf("%w: log entry requires non-empty Date and ID", os.ErrInvalid)
	}
	if _, perr := time.Parse("2006-01-02", date); len(date) != 10 || perr != nil {
		return "", "", fmt.Errorf("%w: invalid log entry date %q", os.ErrInvalid, entry.Date)
	}
	return id, date, nil
}

func todoLogBuildUpdatedLog(orig []byte, exists bool, date, bullet string) []byte {
	if !exists {
		return []byte(todoLogHeader + "\n## " + date + "\n\n" + bullet + "\n")
	}
	return todoLogInsertEntry(orig, date, bullet)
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

var todoLogGenericRoots = map[string]bool{
	"": true, ".": true, "skills": true, "rules": true, "workflows": true, "agents": true, "commands": true,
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

func todoLogIsUnsafeProposalPath(slashed string) bool {
	if strings.HasPrefix(slashed, "/") {
		return true
	}
	if len(slashed) >= 2 && slashed[1] == ':' && ((slashed[0] >= 'a' && slashed[0] <= 'z') || (slashed[0] >= 'A' && slashed[0] <= 'Z')) {
		return true
	}
	return slices.Contains(strings.Split(slashed, "/"), "..")
}

// NormalizeProposalFilePath canonicalizes comma-separated proposal File paths.
func NormalizeProposalFilePath(raw string) string {
	cleaned := strings.NewReplacer("`", "", "\"", "", "'", "").Replace(raw)
	seen := map[string]bool{}
	var out []string
	for _, part := range strings.Split(cleaned, ",") {
		slashed := strings.ReplaceAll(strings.TrimSpace(part), "\\", "/")
		if slashed == "" || todoLogIsUnsafeProposalPath(slashed) {
			continue
		}
		seg := strings.TrimSuffix(strings.ToLower(path.Clean(slashed)), "/")
		if todoLogIsUnsafeProposalPath(seg) || todoLogGenericRoots[seg] || seen[seg] {
			continue
		}
		seen[seg] = true
		out = append(out, seg)
	}
	slices.Sort(out)
	return strings.Join(out, ",")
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
	summary := todoLogSanitizeLine(e.Summary)
	if summary == "" {
		summary = "-"
	}
	id := todoLogSanitizeLine(e.ID)
	return fmt.Sprintf("- %s · [%s/%s] %s (%s)", date, target, kind, summary, id)
}

func todoLogFormatEntry(entry LogEntry, id string) string {
	tm := todoLogSanitizeLine(entry.Time)
	if tm == "" {
		tm = "00:00"
	}
	tag := todoLogSanitizeLine(entry.Tag)
	if tag == "" {
		tag = "log"
	}
	summary := todoLogSanitizeLine(entry.Summary)
	if summary == "" {
		summary = "-"
	}
	prefix := fmt.Sprintf("- %s · [%s] ", tm, tag)
	suffix := fmt.Sprintf(" (%s)", id)
	return todoLogClampLogLine(prefix, summary, suffix)
}

func todoLogClampLogLine(prefix, summary, suffix string) string {
	line := prefix + summary + suffix
	if utf8.RuneCountInString(line) <= MaxLogEntryRunes {
		return line
	}
	avail := MaxLogEntryRunes - utf8.RuneCountInString(prefix) - utf8.RuneCountInString(suffix)
	r := []rune(summary)
	switch {
	case avail > 3:
		head := strings.TrimRight(string(r[:avail-3]), " ")
		return prefix + head + "..." + suffix
	case avail > 0:
		return prefix + string(r[:avail]) + suffix
	default:
		trimmedPrefix := strings.TrimRight(prefix, " ")
		if utf8.RuneCountInString(trimmedPrefix+suffix) <= MaxLogEntryRunes {
			return trimmedPrefix + suffix
		}
		keep := MaxLogEntryRunes - utf8.RuneCountInString(suffix)
		if keep <= 0 {
			return strings.TrimSpace(suffix)
		}
		pr := []rune(trimmedPrefix)
		return string(pr[:keep]) + suffix
	}
}

func todoLogInsertEntry(orig []byte, date, bullet string) []byte {
	spans := todoLogScanLines(orig)
	for i, sp := range spans {
		hDate, ok := todoLogDateHeading(string(orig[sp.start:sp.contentEnd]))
		if !ok {
			continue
		}
		if hDate == date {
			return todoLogInsertSameDate(orig, spans, i, bullet)
		}
		if hDate < date {
			return todoLogInsertNewDateBefore(orig, sp.start, date, bullet)
		}
	}
	var b strings.Builder
	b.Write(orig)
	b.WriteString(todoLogAppendSep(orig))
	b.WriteString("## " + date + "\n\n" + bullet + "\n")
	return []byte(b.String())
}

func todoLogInsertSameDate(orig []byte, spans []todoLogLineSpan, headingIdx int, bullet string) []byte {
	headingEnd := spans[headingIdx].end
	for j := headingIdx + 1; j < len(spans); j++ {
		line := strings.TrimSpace(string(orig[spans[j].start:spans[j].contentEnd]))
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "#") {
			break
		}
		return todoLogSpliceAt(orig, spans[j].start, bullet+"\n")
	}
	prefix := orig[:headingEnd]
	suffix := orig[headingEnd:]
	ins := todoLogAppendSep(prefix) + bullet + "\n"
	if len(suffix) > 0 && suffix[0] != '\n' {
		ins += "\n"
	}
	return todoLogSpliceAt(orig, headingEnd, ins)
}

func todoLogInsertNewDateBefore(orig []byte, offset int, date, bullet string) []byte {
	ins := todoLogAppendSep(orig[:offset]) + "## " + date + "\n\n" + bullet + "\n\n"
	return todoLogSpliceAt(orig, offset, ins)
}

func todoLogSpliceAt(orig []byte, offset int, insert string) []byte {
	var b strings.Builder
	b.Grow(len(orig) + len(insert))
	b.Write(orig[:offset])
	b.WriteString(insert)
	b.Write(orig[offset:])
	return []byte(b.String())
}

func todoLogDateHeading(line string) (string, bool) {
	rest, ok := strings.CutPrefix(strings.TrimSpace(line), "## ")
	if !ok {
		return "", false
	}
	rest = strings.TrimSpace(rest)
	if _, err := time.Parse("2006-01-02", rest); len(rest) != 10 || err != nil {
		return "", false
	}
	return rest, true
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
