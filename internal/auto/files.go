package auto

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unicode"

	"github.com/kesokaj/fyr/internal/isolate"
)

const (
	// modelRunsPerDay is the budget's day limit (D1, row 7): a constant, not a
	// setting.
	modelRunsPerDay  = 4
	modelRunCooldown = 4 * time.Hour
	// stateLimit bounds runs.json; logLimit bounds the prune's read.
	stateLimit = 1 << 20
	logLimit   = 16 << 20
	logKeep    = 30 * 24 * time.Hour
)

// State is runs.json. Only a run holding the lock writes it.
type State struct {
	Date              string             `json:"date"`
	ModelRuns         int                `json:"model_runs"`
	LastModelRun      time.Time          `json:"last_model_run,omitempty"`
	LastRun           time.Time          `json:"last_run"`
	Verdict           string             `json:"verdict"`
	OpenAsks          int                `json:"open_asks"`
	Budget            string             `json:"budget,omitempty"` // the last `/usage` reading's line
	InstallPending    bool               `json:"install_pending,omitempty"`
	InstallPendingSHA string             `json:"install_pending_sha,omitempty"`
	Machine           Mark               `json:"machine"`
	Projects          map[string]Project `json:"projects,omitempty"`
}

// Mark is the last report of one scope: an unchanged set of findings writes no
// second record, so a finding left open does not file one an hour.
type Mark struct {
	Hash   string `json:"hash,omitempty"`
	Report string `json:"report,omitempty"`
}

// Project is one project's last run, for the gates and `status`.
type Project struct {
	LastRun                 time.Time `json:"last_run"`
	LastClass               string    `json:"last_class,omitempty"`
	LastMemoryConsolidation time.Time `json:"last_memory_consolidation,omitempty"`
	LastRetroLite           time.Time `json:"last_retro_lite,omitempty"`
	LastMemoryCandidates    time.Time `json:"last_memory_candidates,omitempty"`
	LastEvalRerun           time.Time `json:"last_eval_rerun,omitempty"`
	LastEvalCLI             string    `json:"last_eval_cli,omitempty"`
	LastMiniAudit           time.Time `json:"last_mini_audit,omitempty"`
	PendingMemoryCandidates int       `json:"pending_memory_candidates,omitempty"`
	GoneSince               time.Time `json:"gone_since,omitempty"`
	Verdict                 string    `json:"verdict"`
	Mark                    Mark      `json:"mark"`
}

func dir(home string) string { return isolate.Root(home, "auto") }

// ensureDir makes auto/ at 0700 and refuses it as a link: the files below it
// are refused as links too, and a linked parent would walk round that.
func ensureDir(home string) error {
	if err := os.MkdirAll(isolate.Root(home, ""), 0o700); err != nil {
		return err
	}
	d := dir(home)
	if err := os.Mkdir(d, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	return checkDir(d)
}

func checkDir(d string) error {
	info, err := os.Lstat(d)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("%s is not a directory", d)
	}
	return nil
}

func ensureSubdir(home, sub string) error {
	if err := ensureDir(home); err != nil {
		return err
	}
	p := filepath.Join(dir(home), sub)
	if err := os.Mkdir(p, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	return checkDir(p)
}

// loadState reads runs.json; a missing one is a zero State, found false.
func loadState(home string) (st State, found bool, err error) {
	d := dir(home)
	if _, lerr := os.Lstat(d); errors.Is(lerr, fs.ErrNotExist) {
		return State{}, false, nil
	}
	if err := checkDir(d); err != nil {
		return State{}, false, err
	}
	data, err := readBounded(filepath.Join(d, "runs.json"), stateLimit)
	if errors.Is(err, fs.ErrNotExist) {
		return State{}, false, nil
	}
	if err != nil {
		return State{}, false, err
	}
	return parseState(data)
}

// parseState refuses a null, an unknown key and a date that is no date, each
// of which would otherwise reach the day's reset and hand the budget back. It
// is not as strict as auto.json's parse: this file is a run's own, and a
// repeated or case-folded key here changes a count, never the switch.
func parseState(data []byte) (State, bool, error) {
	var p *State
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&p); err != nil {
		return State{}, false, err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return State{}, false, errors.New("more after the JSON value")
	}
	if p == nil {
		return State{}, false, errors.New("null")
	}
	if p.ModelRuns < 0 || p.OpenAsks < 0 {
		return State{}, false, errors.New("a negative count")
	}
	if _, err := time.Parse("2006-01-02", p.Date); err != nil {
		return State{}, false, fmt.Errorf("date %q", p.Date)
	}
	return *p, true, nil
}

// usableState is the state a run may go on from: what the real run and a dry
// run both refuse. A date past tomorrow is refused; one day of grace covers a
// move across time zones. A missing file is a zero state with no date.
func usableState(home string, now time.Time) (State, error) {
	st, _, err := loadState(home)
	if err != nil {
		return State{}, err
	}
	if st.Date > now.AddDate(0, 0, 1).Format("2006-01-02") {
		return State{}, fmt.Errorf("date %s is ahead of the clock", st.Date)
	}
	return st, nil
}

func saveState(home string, st State) error {
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomicFile(filepath.Join(dir(home), "runs.json"), append(data, '\n'))
}

// modelRunsToday is the count that belongs to the day of now.
func (st State) modelRunsToday(now time.Time) int {
	if st.Date < now.Format("2006-01-02") {
		return 0
	}
	return st.ModelRuns
}

// oneLine keeps a log or status line one line: an error can quote a file's
// bytes, and a config is not trusted to be printable.
func oneLine(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
}

// lineLimit bounds a quoted line in the log, the state and a report: a tool's
// output or a project's file is not trusted to be short. maxBeforeBranch caps
// any error/reason prefix before "; branch <b> kept" so the kept branch never
// falls past lineLimit (BUG-506).
const (
	lineLimit       = 500
	maxBeforeBranch = 200
)

// short is oneLine cut to lineLimit runes, which says it was cut.
func short(s string) string {
	s = capBeforeBranch(oneLine(s))
	if r := []rune(s); len(r) > lineLimit {
		return string(r[:lineLimit]) + "..."
	}
	return s
}

func capBeforeBranch(line string) string {
	head, tail, ok := strings.Cut(line, "; branch ")
	if !ok {
		return line
	}
	prop := ""
	if h, p, ok := strings.Cut(head, "; proposal "); ok {
		head, prop = h, "; proposal "+p
	}
	if r := []rune(head); len(r) > maxBeforeBranch {
		suffix := "..."
		if strings.HasSuffix(head, ")") && strings.Contains(head, "(") {
			suffix = "...)"
		}
		head = string(r[:maxBeforeBranch]) + suffix
	}
	return head + prop + "; branch " + tail
}

// openOrCreateRegular creates or opens a writable file through no link, and
// refuses anything but a regular file; O_NONBLOCK keeps a fifo from hanging
// the timer here too. Read-only files use trail.OpenRegular.
func openOrCreateRegular(path string, flags int) (*os.File, error) {
	f, err := os.OpenFile(path, flags|os.O_CREATE|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0o600)
	if err != nil {
		return nil, err
	}
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() {
		f.Close()
		return nil, fmt.Errorf("%s is not a regular file", path)
	}
	return f, nil
}

// appendLog adds one timestamped line to auto.log, through no link.
func appendLog(home string, now time.Time, line string) error {
	if err := ensureDir(home); err != nil {
		return err
	}
	f, err := openOrCreateRegular(filepath.Join(dir(home), "auto.log"), os.O_WRONLY|os.O_APPEND)
	if err != nil {
		return err
	}
	_, werr := fmt.Fprintf(f, "%s %s\n", now.UTC().Format(time.RFC3339), oneLine(line))
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	return werr
}

// pruneLog drops lines over 30 days old. A line with no readable time is
// kept: the prune removes only what it can date. Called under the lock; a
// stop at G1 or G2 can still append during the rewrite and lose that one
// line, which is a line of a run that did nothing.
func pruneLog(home string, now time.Time) error {
	path := filepath.Join(dir(home), "auto.log")
	data, err := readBounded(path, logLimit)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	lines := strings.SplitAfter(string(data), "\n")
	kept := lines[:0]
	for _, l := range lines {
		stamp, _, _ := strings.Cut(l, " ")
		if t, err := time.Parse(time.RFC3339, stamp); err == nil && now.Sub(t) > logKeep {
			continue
		}
		kept = append(kept, l)
	}
	text := strings.Join(kept, "")
	if len(text) == len(data) {
		return nil
	}
	return writeAtomicFile(path, []byte(text))
}

func writeAtomicFile(dest string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(dest), ".fyr-*")
	if err != nil {
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		return abandonTempFile(tmp, err)
	}
	if err := tmp.Chmod(0o600); err != nil {
		return abandonTempFile(tmp, err)
	}
	if err := tmp.Sync(); err != nil {
		return abandonTempFile(tmp, err)
	}
	if err := tmp.Close(); err != nil {
		return abandonTempFile(tmp, err)
	}
	if err := os.Rename(tmp.Name(), dest); err != nil {
		return abandonTempFile(tmp, err)
	}
	return nil
}

func abandonTempFile(tmp *os.File, err error) error {
	tmp.Close()
	if rm := os.Remove(tmp.Name()); rm != nil {
		return fmt.Errorf("%w; temp file %s left behind: %v", err, tmp.Name(), rm)
	}
	return err
}

// lock takes auto.lock without waiting, through no link: held is true when
// another run has it. The kernel lets go when that run ends, however it ends,
// so no stale lock can stop the timer's job.
func lock(home string) (unlock func(), held bool, err error) {
	f, err := openOrCreateRegular(filepath.Join(dir(home), "auto.lock"), os.O_RDWR)
	if err != nil {
		return nil, false, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, true, nil
		}
		return nil, false, err
	}
	return func() {
		syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		f.Close()
	}, false, nil
}

const homeKickoffJSONLineCap, homeKickoffPlainLineCap = 24, 80

func parseTranscriptWorkspaceToken(raw, home string) string {
	s := strings.TrimSpace(raw)
	if len(s) >= 2 && s[0] == s[len(s)-1] && strings.ContainsRune("\"'`", rune(s[0])) {
		s = strings.TrimSpace(s[1 : len(s)-1])
	}
	if s == "" || strings.ContainsAny(s, "\r\n\x00") {
		return ""
	}
	if s == "~" || s == "~/" {
		if home == "" {
			return "~"
		}
		return filepath.Clean(home)
	}
	if rest, ok := strings.CutPrefix(s, "~/"); ok {
		if home == "" {
			return ""
		}
		return filepath.Clean(filepath.Join(home, rest))
	}
	return parseWorkspacePathToken(s)
}

func parseExplicitTargetPath(raw, home string) string {
	tok, _ := nextQuotedOrSpaceToken(raw)
	return cleanExplicitTargetToken(tok, home)
}

func cleanExplicitTargetToken(tok, home string) string {
	if p := parseTranscriptWorkspaceToken(strings.TrimRight(tok, ".,;:!?)]}>\"'`"), home); p != "/" {
		return p
	}
	return ""
}

func transcriptHomeTargetsMatchRoot(text, root, home string) bool {
	if isHomeWorkspacePath(root, home) {
		return false
	}
	for _, block := range collectHomeKickoffBlocks(text) {
		if homeKickoffBlockMatchesRoot(block, root, home) {
			return true
		}
	}
	return false
}

func homeKickoffBlockMatchesRoot(block, root, home string) bool {
	scanned := 0
	for _, rawLine := range strings.Split(block, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		if scanned++; scanned > homeKickoffPlainLineCap {
			return false
		}
		if homeLineMatchesRoot(line, root, home) {
			return true
		}
	}
	return false
}

func homeLineMatchesRoot(line, root, home string) bool {
	return homeTargetMatchesRoot(extractProjectHeaderTarget(line, home), root, home) ||
		extractFyrCMatchesRoot(line, root, home) ||
		homeTargetMatchesRoot(extractHandoffLineTarget(line, home), root, home)
}

func homeTargetMatchesRoot(target, root, home string) bool {
	return target != "" && !isHomeWorkspacePath(target, home) && workspaceMatchesRoot(target, root)
}

func collectHomeKickoffBlocks(text string) []string {
	var blocks []string
	seenUser, jsonLines, plainLines := false, 0, 0
	for _, rawLine := range strings.Split(text, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		if parsed, stop := stepHomeKickoffJSON(line, &seenUser, &jsonLines, &blocks); parsed {
			if stop {
				break
			}
			continue
		}
		if plainLines++; plainLines > homeKickoffPlainLineCap {
			break
		}
		blocks = append(blocks, line)
	}
	return blocks
}

func stepHomeKickoffJSON(line string, seenUser *bool, jsonLines *int, blocks *[]string) (bool, bool) {
	if !strings.HasPrefix(line, "{") {
		return false, false
	}
	var obj map[string]any
	if json.Unmarshal([]byte(line), &obj) != nil {
		return false, false
	}
	if *jsonLines++; *jsonLines > homeKickoffJSONLineCap {
		return true, true
	}
	switch homeKickoffEventKind(obj) {
	case "skip":
		return true, *seenUser
	case "user":
		*seenUser = true
	}
	appendHomeJSONTexts(obj, 0, blocks)
	return true, false
}

func homeKickoffEventKind(obj map[string]any) string {
	role, _ := obj["role"].(string)
	typ, _ := obj["type"].(string)
	if role == "" {
		if msg, ok := obj["message"].(map[string]any); ok {
			role, _ = msg["role"].(string)
		}
	}
	role, typ = strings.ToLower(strings.TrimSpace(role)), strings.ToLower(strings.TrimSpace(typ))
	switch {
	case role == "user" || typ == "user_input" || typ == "user":
		return "user"
	case role == "assistant" || role == "model" || role == "tool" ||
		typ == "planner_response" || typ == "assistant" || typ == "tool_call" || typ == "tool_output" || typ == "tool_result":
		return "skip"
	default:
		return "other"
	}
}

func appendHomeJSONTexts(v any, depth int, out *[]string) {
	if depth > 4 || v == nil {
		return
	}
	switch x := v.(type) {
	case string:
		if x != "" {
			*out = append(*out, x)
		}
	case map[string]any:
		for _, k := range []string{"content", "text", "prompt", "msg", "system", "system_prompt", "message", "parts"} {
			appendHomeJSONTexts(x[k], depth+1, out)
		}
	case []any:
		for _, elem := range x {
			appendHomeJSONTexts(elem, depth+1, out)
		}
	}
}

func extractProjectHeaderTarget(line, home string) string {
	clean := strings.TrimLeft(strings.TrimSpace(line), "#-*> \t")
	if label, rest, ok := strings.Cut(clean, ":"); ok && !strings.ContainsAny(label, "/\\") {
		label = strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(label, "**", ""), "__", ""))
		clean = label + ":" + strings.TrimPrefix(strings.TrimPrefix(rest, "**"), "__")
	}
	if rest, ok := recordFieldVal(clean, "project:", "project root:", "target project:", "target repo:", "kickoff target:", "kickoff repo:", "kickoff:", "kickoff for "); ok {
		if p := parseExplicitTargetPath(rest, home); p != "" {
			return p
		}
	}
	for at := 0; at+len("project:") <= len(clean); at++ {
		if (at == 0 || !isPathWordByte(clean[at-1])) && autoHasASCIIPrefixFold(clean[at:], "project:") {
			if p := parseExplicitTargetPath(strings.TrimPrefix(strings.TrimPrefix(clean[at+len("project:"):], "**"), "__"), home); p != "" {
				return p
			}
		}
	}
	return ""
}

func extractFyrCMatchesRoot(line, root, home string) bool {
	for pos := 0; pos < len(line); {
		idx := strings.Index(line[pos:], "fyr")
		if idx < 0 {
			return false
		}
		at := pos + idx
		pos = at + 3
		if at > 0 && isPathWordByte(line[at-1]) {
			continue
		}
		if rest, ok := cutFyrCFlagArg(line[pos:]); ok && homeTargetMatchesRoot(parseExplicitTargetPath(rest, home), root, home) {
			return true
		}
	}
	return false
}

func cutFyrCFlagArg(afterFyr string) (string, bool) {
	if afterFyr == "" || (afterFyr[0] != ' ' && afterFyr[0] != '\t') {
		return "", false
	}
	rest := strings.TrimLeft(afterFyr, " \t")
	if !strings.HasPrefix(rest, "-C") || len(rest) < 3 || (rest[2] != '=' && rest[2] != ' ' && rest[2] != '\t') {
		return "", false
	}
	return strings.TrimLeft(rest[3:], " \t"), true
}

func extractHandoffLineTarget(line, home string) string {
	idx := strings.Index(line, "HANDOFF-")
	if idx < 0 || (idx > 0 && isPathWordByte(line[idx-1])) {
		return ""
	}
	after := line[idx+len("HANDOFF-"):]
	if after == "" || !isPathWordByte(after[0]) {
		return ""
	}
	end := 0
	for end < len(after) && isPathWordByte(after[end]) {
		end++
	}
	if idx > 0 && end < len(after) && after[end] == line[idx-1] && strings.ContainsRune("\"'`", rune(after[end])) {
		end++
	}
	if p := findFirstPairedPath(strings.TrimLeft(after[end:], " \t\r.,:;)]}>"), home); p != "" {
		return p
	}
	return findFirstPairedPath(line[:idx], home)
}

func findFirstPairedPath(s, home string) string {
	for tok, rest := nextQuotedOrSpaceToken(s); tok != "" || rest != ""; tok, rest = nextQuotedOrSpaceToken(rest) {
		if p := cleanExplicitTargetToken(tok, home); p != "" && !isHomeWorkspacePath(p, home) && strings.Count(p, "/") >= 2 {
			return p
		}
	}
	return ""
}

func nextQuotedOrSpaceToken(s string) (string, string) {
	s = strings.TrimLeft(s, " \t\r\n([<")
	if s == "" {
		return "", ""
	}
	if s[0] == '"' || s[0] == '\'' || s[0] == '`' {
		if end := strings.IndexByte(s[1:], s[0]); end >= 0 {
			return s[1 : end+1], s[end+2:]
		}
		s = s[1:]
	}
	if sp := strings.IndexAny(s, " \t\r\n"); sp >= 0 {
		return s[:sp], s[sp+1:]
	}
	return s, ""
}
