package brain

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/kesokaj/fyr/internal/search"
	"github.com/kesokaj/fyr/internal/trail"
)

const (
	resumeHandoffCapBytes   = 4096
	resumeOpenPlansCapBytes = 3072
	designStatusReadCap     = 4096
	designRefEntryCap       = 256
)

var designStatusRe = regexp.MustCompile(`^Status:[ \t]*([a-z][a-z0-9-]{0,31})`)

// ResumeOptions configures ResumeWithOptions. Full=false emits the compact
// default view; Full=true preserves verbatim legacy output.
type ResumeOptions struct {
	Full bool
}

// Resume assembles the compact default read-only session resume text for
// o.Dir's checkout. Use ResumeWithOptions with ResumeOptions{Full: true} for
// verbatim legacy output. It never creates brain.db when Path(o.Home) does not exist.
func Resume(o Options) (string, error) {
	return ResumeWithOptions(o, ResumeOptions{})
}

// ResumeWithOptions assembles the read-only session resume text for o.Dir's
// checkout in compact (ro.Full=false) or verbatim legacy (ro.Full=true) mode.
func ResumeWithOptions(o Options, ro ResumeOptions) (string, error) {
	sc, top, err := trail.Roots(o.Dir)
	if err != nil {
		if errors.Is(err, trail.ErrNotCheckout) {
			return "", refuse("%s is not a git checkout", o.Dir)
		}
		return "", refuse("%v", err)
	}
	recs, projCount, err := resumeRecords(o.Home, sc, top)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	if err := writeResumeAgents(&b, top, projCount, ro.Full); err != nil {
		return "", err
	}
	writeResumeOpen(&b, recs)
	writeResumeNewestHandoff(&b, recs, ro.Full)
	if err := writeResumeTodoNow(&b, top); err != nil {
		return "", err
	}
	writeResumeOpenPlans(&b, recs, ro.Full)
	writeResumeRecentChanges(&b, recs, ro.Full)
	writeResumeMemory(&b, top, recs, o.now(), ro.Full)
	writeResumeDailyDigest(&b, o.Home)
	return b.String(), nil
}

// resumeRecords reads sc's records newest-first (date DESC, updated DESC,
// id DESC) from Path(home) when the database exists on disk, falling back to
// <top>/.agents/trail.jsonl without creating brain.db, then appends global
// memories and feedbacks from brain.db when present.
func resumeRecords(home, sc, top string) ([]Record, int, error) {
	var projRecs []Record
	var globals []Record
	if home != "" {
		if _, err := os.Stat(Path(home)); err == nil {
			var err error
			projRecs, globals, err = queryScopeAndGlobalsDesc(home, sc)
			if err != nil {
				return nil, 0, err
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, 0, err
		}
	}
	if len(projRecs) == 0 {
		trailRecs, ok, err := ReadTrail(top)
		if err != nil {
			return nil, 0, err
		}
		if ok {
			sort.Slice(trailRecs, func(i, j int) bool {
				if trailRecs[i].Date != trailRecs[j].Date {
					return trailRecs[i].Date > trailRecs[j].Date
				}
				if trailRecs[i].Updated != trailRecs[j].Updated {
					return trailRecs[i].Updated > trailRecs[j].Updated
				}
				return trailRecs[i].ID > trailRecs[j].ID
			})
			projRecs = trailRecs
		}
	}
	projCount := len(projRecs)
	all := append(projRecs, globals...)
	return all, projCount, nil
}

func queryScopeAndGlobalsDesc(home, sc string) (proj, globals []Record, err error) {
	st, ver, err := openStoreReadOnly(home)
	if err != nil {
		return nil, nil, err
	}
	defer st.close()
	if ver < 1 {
		return nil, nil, nil
	}
	cols := selectRecordCols(ver)
	rows, err := st.db.Query(
		`SELECT `+cols+` FROM records WHERE scope = ? OR (scope = '' AND (kind = 'memory' OR (kind = 'feedback' AND (project = '' OR project = ?)))) ORDER BY date DESC, updated DESC, id DESC`,
		sc, sc,
	)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	all, err := scanRecordsRows(rows)
	if err != nil {
		return nil, nil, err
	}
	for _, r := range all {
		if r.Scope == "" {
			globals = append(globals, r)
		} else {
			proj = append(proj, r)
		}
	}
	return proj, globals, nil
}

func writeResumeAgents(b *strings.Builder, top string, count int, full bool) error {
	b.WriteString("## AGENTS.md\n")
	data, err := readRegular(filepath.Join(top, "AGENTS.md"), maxBody)
	switch {
	case errors.Is(err, os.ErrNotExist):
		b.WriteString("(missing: AGENTS.md)\n")
	case err != nil:
		return err
	case !full:
		fmt.Fprintf(b, "present (%d B; loaded in system rules)\n", len(data))
	default:
		b.WriteString(formatPrintableBody(strings.TrimSuffix(string(data), "\n")))
	}
	if _, err := os.Stat(filepath.Join(top, "PRD.md")); errors.Is(err, os.ErrNotExist) {
		b.WriteString("(missing: PRD.md)\n")
	}
	if line := resumeDesignSummary(top); line != "" {
		b.WriteString(line + "\n")
	}
	if count == 0 && hasFileEraTrail(top) {
		b.WriteString("(trail is still files; run 'fyr record import')\n")
	}
	if adv := resumePartialScaffoldAdvisory(top); adv != "" {
		b.WriteString(adv + "\n")
	}
	return nil
}

func resumeDesignSummary(top string) string {
	designPath := filepath.Join(top, "DESIGN.md")
	fi, err := os.Lstat(designPath)
	if err != nil || !fi.Mode().IsRegular() {
		return ""
	}
	f, err := openNonBlocking(designPath)
	if err != nil {
		return ""
	}
	defer f.Close()
	fi2, err := f.Stat()
	if err != nil || !fi2.Mode().IsRegular() || !os.SameFile(fi, fi2) {
		return ""
	}
	head, err := io.ReadAll(io.LimitReader(f, designStatusReadCap))
	if err != nil {
		return ""
	}
	return fmt.Sprintf("DESIGN.md: present (%s; %d ref image(s))", parseDesignStatus(head), countDesignRefImages(top))
}

func parseDesignStatus(head []byte) string {
	var fenceChar byte
	fenceLen := 0
	for _, raw := range strings.Split(string(head), "\n") {
		line := strings.TrimSuffix(raw, "\r")
		if ch, n, ok := updateMarkdownFence(line, fenceChar, fenceLen); ok {
			fenceChar, fenceLen = ch, n
			continue
		}
		if fenceLen > 0 {
			continue
		}
		if m := designStatusRe.FindStringSubmatch(line); m != nil {
			return m[1]
		}
	}
	return "unknown"
}

func countDesignRefImages(top string) int {
	refsRoot, dirFile, ok := openDesignRefsDir(top)
	if !ok {
		return 0
	}
	defer refsRoot.Close()
	defer dirFile.Close()
	entries, err := dirFile.ReadDir(designRefEntryCap)
	if err != nil && !errors.Is(err, io.EOF) && len(entries) == 0 {
		return 0
	}
	count := 0
	for _, entry := range entries {
		if entry.IsDir() || entry.Type()&os.ModeSymlink != 0 || !isRefImageExt(entry.Name()) {
			continue
		}
		if fi, err := refsRoot.Lstat(entry.Name()); err == nil && fi.Mode().IsRegular() {
			count++
		}
	}
	return count
}

func openDesignRefsDir(top string) (*os.Root, *os.File, bool) {
	cur, err := os.OpenRoot(top)
	if err != nil {
		return nil, nil, false
	}
	var dirFile *os.File
	for _, seg := range []string{"docs", "design", "references"} {
		next, df, ok := stepDesignDir(cur, seg)
		_ = cur.Close()
		if dirFile != nil {
			_ = dirFile.Close()
		}
		if !ok {
			return nil, nil, false
		}
		cur, dirFile = next, df
	}
	return cur, dirFile, true
}

func stepDesignDir(parent *os.Root, seg string) (*os.Root, *os.File, bool) {
	fi, err := parent.Lstat(seg)
	if err != nil || fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
		return nil, nil, false
	}
	child, err := parent.OpenRoot(seg)
	if err != nil {
		return nil, nil, false
	}
	df, err := child.Open(".")
	if err != nil {
		_ = child.Close()
		return nil, nil, false
	}
	fi2, err := df.Stat()
	if err != nil || !fi2.IsDir() || !os.SameFile(fi, fi2) {
		_ = df.Close()
		_ = child.Close()
		return nil, nil, false
	}
	return child, df, true
}

func isRefImageExt(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".png", ".webp", ".jpg", ".jpeg", ".svg":
		return true
	default:
		return false
	}
}

func resumePartialScaffoldAdvisory(top string) string {
	fi, err := os.Lstat(filepath.Join(top, ".agents"))
	if err != nil || fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
		return ""
	}
	if afi, err := os.Lstat(filepath.Join(top, "AGENTS.md")); err == nil && afi.Mode().IsRegular() {
		return ""
	}
	var missing []string
	for _, doc := range []string{"AGENTS.md", "PRD.md", "SDD.md", "TDD.md", "TODO.md", "LOG.md"} {
		if dfi, err := os.Lstat(filepath.Join(top, doc)); err != nil || !dfi.Mode().IsRegular() {
			missing = append(missing, doc)
		}
	}
	return fmt.Sprintf("partial-scaffold: .agents/ exists without root AGENTS.md (missing: %s) — run /fyr-init-project", strings.Join(missing, ", "))
}

func hasFileEraTrail(top string) bool {
	return unmigratedDocsDir(top) != ""
}

func isOpenRecord(r Record) bool {
	switch r.Kind {
	case "plan", "bug":
		return r.Status == "open"
	case "spec", "deploy", "guide":
		return r.Status == "current"
	case "proposal":
		return r.Status == "queued"
	default:
		return false
	}
}

func writeResumeOpen(b *strings.Builder, recs []Record) {
	b.WriteString("\n## Open records\n")
	n := 0
	for _, r := range recs {
		if isOpenRecord(r) {
			b.WriteString(FormatLine(r, false) + "\n")
			n++
		}
	}
	if n == 0 {
		b.WriteString("(none)\n")
	}
}

func writeResumeNewestHandoff(b *strings.Builder, recs []Record, full bool) {
	b.WriteString("\n## Newest handoff\n")
	for _, r := range recs {
		if r.Kind == "handoff" {
			if full {
				writeRecordFull(b, r)
			} else {
				b.WriteString(formatCompactHandoff(r, resumeHandoffCapBytes))
			}
			return
		}
	}
	b.WriteString("(none)\n")
}

func formatCompactHandoff(r Record, capBytes int) string {
	rendered := FormatGet(r)
	if len(rendered) <= capBytes {
		return rendered
	}
	header := FormatRecordHeader(r) + "\n"
	notice := fmt.Sprintf("… (truncated; run 'fyr record get %s' or 'fyr resume --full')\n", search.Printable(r.ID))
	prio := collectHandoffPrioritySections(r.Body)
	if len(prio) == 0 {
		return truncateResumeUTF8Lines(rendered, capBytes-len(notice)) + notice
	}
	preamble := handoffBodyPreamble(r.Body)
	tail := formatPrintableBody(strings.TrimSuffix(JoinSectionBodies(prio), "\n"))
	avail := capBytes - len(header) - len(notice)
	if avail <= 0 {
		return truncateResumeUTF8Lines(header+notice, capBytes)
	}
	if len(preamble) > avail/2 && len(preamble)+len(tail) > avail {
		preamble = truncateResumeUTF8Lines(preamble, avail/2)
	}
	tailCap := avail - len(preamble)
	if len(tail) > tailCap {
		tail = truncateResumeUTF8Lines(tail, tailCap)
	}
	return truncateResumeUTF8Lines(header+preamble+notice+tail, capBytes)
}

func collectHandoffPrioritySections(body string) []RecordSection {
	var out []RecordSection
	for _, s := range ParseRecordSections(body) {
		if s.Level == 2 && isHandoffPriorityHeading(s.Heading) {
			out = append(out, s)
		}
	}
	return out
}

func isHandoffPriorityHeading(heading string) bool {
	h := strings.ToLower(strings.TrimSpace(heading))
	switch {
	case strings.HasPrefix(h, "next step"):
		return true
	case strings.HasPrefix(h, "kickoff"):
		return true
	case strings.HasPrefix(h, "next prompt"):
		return true
	case strings.HasPrefix(h, "open / in progress"):
		return true
	}
	return false
}

func handoffBodyPreamble(body string) string {
	lines := splitMarkdownBodyLines(body)
	if len(lines) == 0 {
		return ""
	}
	end := len(lines)
	for _, s := range ParseRecordSections(body) {
		if s.Level == 2 {
			end = s.StartLine - 1
			break
		}
	}
	for end > 0 && strings.TrimSpace(lines[end-1]) == "" {
		end--
	}
	if end == 0 {
		return ""
	}
	return formatPrintableBody(strings.Join(lines[:end], "\n"))
}

func writeResumeTodoNow(b *strings.Builder, top string) error {
	b.WriteString("\n## TODO.md Now\n")
	data, err := readRegular(filepath.Join(top, "TODO.md"), maxBody)
	switch {
	case errors.Is(err, os.ErrNotExist):
		b.WriteString("(missing: TODO.md)\n")
		return nil
	case err != nil:
		return err
	}
	now := todoNowSection(string(data))
	if now == "" {
		b.WriteString("(no ## Now section in TODO.md)\n")
		return nil
	}
	b.WriteString(formatPrintableBody(now))
	return nil
}

func todoNowSection(text string) string {
	var out []string
	inNow, inFence := false, false
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") {
			inFence = !inFence
		}
		if !inFence && (strings.HasPrefix(line, "## ") || strings.HasPrefix(line, "# ")) {
			if strings.TrimSpace(strings.TrimPrefix(line, "## ")) == "Now" {
				inNow = true
				out = append(out, line)
				continue
			}
			if inNow {
				break
			}
		}
		if inNow {
			out = append(out, line)
		}
	}
	return strings.TrimRight(strings.Join(out, "\n"), "\n")
}

func writeResumeOpenPlans(b *strings.Builder, recs []Record, full bool) {
	b.WriteString("\n## Open plans\n")
	var plans []Record
	for _, r := range recs {
		if r.Kind == "plan" && r.Status == "open" {
			plans = append(plans, r)
		}
	}
	if len(plans) == 0 {
		b.WriteString("(none)\n")
		return
	}
	if full {
		writeOpenPlansFull(b, plans)
		return
	}
	var probe strings.Builder
	writeOpenPlansFull(&probe, plans)
	if probe.Len() <= resumeOpenPlansCapBytes {
		b.WriteString(probe.String())
		return
	}
	remaining := resumeOpenPlansCapBytes
	for i, r := range plans {
		if i > 0 {
			b.WriteByte('\n')
			remaining--
		}
		share := remaining / (len(plans) - i)
		chunk := formatCompactPlan(r, share)
		b.WriteString(chunk)
		remaining -= len(chunk)
	}
}

func writeOpenPlansFull(b *strings.Builder, plans []Record) {
	for i, r := range plans {
		if i > 0 {
			b.WriteByte('\n')
		}
		writePlanRecordFull(b, r)
	}
}

func formatCompactPlan(r Record, capBytes int) string {
	head := FormatLine(r, false) + "\n"
	if ready := ReadyPhasesLine(r.Body); ready != "" {
		head += ready + "\n"
	}
	if capBytes <= len(head) {
		return head
	}
	bodyText := ""
	if r.Body != "" {
		bodyText = formatPrintableBody(r.Body)
	}
	if len(head)+len(bodyText) <= capBytes {
		return head + bodyText
	}
	notice := fmt.Sprintf("… (truncated; run 'fyr record get %s --toc' or 'fyr resume --full')\n", search.Printable(r.ID))
	bodyBudget := capBytes - len(head) - len(notice)
	if bodyBudget <= 0 {
		return head
	}
	return head + truncateResumeUTF8Lines(bodyText, bodyBudget) + notice
}

func truncateResumeUTF8Lines(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	limit := maxBytes - 1
	if limit <= 0 {
		return "\n"
	}
	n := limit
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	cut := s[:n]
	if nl := strings.LastIndexByte(cut, '\n'); nl > 0 && nl >= len(cut)-256 {
		cut = cut[:nl]
	}
	return cut + "\n"
}

func writePlanRecordFull(b *strings.Builder, r Record) {
	ready := ReadyPhasesLine(r.Body)
	if ready == "" {
		writeRecordFull(b, r)
		return
	}
	b.WriteString(FormatLine(r, false) + "\n")
	b.WriteString(ready + "\n")
	if r.Body != "" {
		b.WriteString(formatPrintableBody(r.Body))
	}
}

func writeResumeRecentChanges(b *strings.Builder, recs []Record, full bool) {
	b.WriteString("\n## Recent changes\n")
	n := 0
	for _, r := range recs {
		if r.Kind != "change" {
			continue
		}
		if full {
			if n > 0 {
				b.WriteByte('\n')
			}
			writeRecordFull(b, r)
		} else {
			b.WriteString(FormatLine(r, false) + "\n")
		}
		n++
		if n == 3 {
			break
		}
	}
	if n == 0 {
		b.WriteString("(none)\n")
	}
}

func writeRecordFull(b *strings.Builder, r Record) {
	b.WriteString(FormatGet(r))
}
