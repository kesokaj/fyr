package search

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"
)

// ContractsSession holds a single read-only copy of .agents/scratch/search.db
// so callers can project multiple targets without copying search.db repeatedly.
type ContractsSession struct {
	sc  *scope
	tmp string
}

// OpenContractsSnapshot copies .agents/scratch/search.db once into an ADR-005
// GC-labeled scratch temp dir and opens it strictly read-only.
func OpenContractsSnapshot(dir string) (*ContractsSession, error) {
	root, err := checkoutRoot(dir)
	if err != nil {
		return nil, errNotCheckout
	}
	if err := checkScratchNoSymlinks(root); err != nil {
		return nil, err
	}
	scratchDir := filepath.Join(root, ".agents", "scratch")
	dbPath := filepath.Join(scratchDir, "search.db")
	fi, err := os.Lstat(dbPath)
	if err != nil {
		return nil, fmt.Errorf("search: contracts snapshot: %w", err)
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("search: contracts snapshot: %s: %w", dbPath, ErrNotRegular)
	}
	tmp, err := os.MkdirTemp(scratchDir, "fyr-contracts-*")
	if err != nil {
		return nil, fmt.Errorf("search: contracts temp dir: %w", err)
	}
	marker := fmt.Sprintf("{\"version\":1,\"mode\":\"dir\",\"producer\":\"fyr-contracts\",\"created_at\":%q,\"ttl\":\"24h\",\"owner_pid\":%d}\n", time.Now().UTC().Format(time.RFC3339), os.Getpid())
	_ = os.WriteFile(filepath.Join(tmp, ".fyr-gc.json"), []byte(marker), 0o600)
	db, err := openCopy(scratchDir, "search.db", tmp)
	if err != nil {
		_ = os.RemoveAll(tmp)
		return nil, fmt.Errorf("search: contracts snapshot: %w", err)
	}
	return &ContractsSession{sc: &scope{st: &store{db: db, path: filepath.Join(tmp, "search.db")}, projects: []string{root}}, tmp: tmp}, nil
}

// Project writes one target's contracts projection from the opened snapshot.
func (cs *ContractsSession) Project(o Options, out io.Writer) error {
	if cs == nil || cs.sc == nil {
		return usageError{"search: contracts snapshot session is closed"}
	}
	if strings.TrimSpace(o.Contracts) == "" {
		return usageError{"search: --contracts requires a target path, directory, or symbol"}
	}
	if out == nil {
		return usageError{"search: contracts snapshot requires a non-nil output writer"}
	}
	return cs.sc.buildContractsProjection(o, out)
}

// Close releases the read-only DB copy and removes its temporary directory.
func (cs *ContractsSession) Close() error {
	if cs == nil {
		return nil
	}
	var err error
	if cs.sc != nil && cs.sc.st != nil && cs.sc.st.db != nil {
		err = cs.sc.st.db.Close()
	}
	if cs.tmp != "" {
		_ = os.RemoveAll(cs.tmp)
	}
	cs.sc, cs.tmp = nil, ""
	return err
}

// ContractsSnapshot projects AST code signatures and linked SPEC/ADR contracts
// from a read-only copy of .agents/scratch/search.db without mutating it.
func ContractsSnapshot(o Options, out io.Writer) error {
	if strings.TrimSpace(o.Contracts) == "" {
		return usageError{"search: --contracts requires a target path, directory, or symbol"}
	}
	if out == nil {
		return usageError{"search: contracts snapshot requires a non-nil output writer"}
	}
	cs, err := OpenContractsSnapshot(o.Dir)
	if err != nil {
		return err
	}
	defer cs.Close()
	return cs.Project(o, out)
}

type faultTable struct {
	headers []string
	rows    [][]string
}

type parsedSpecSections struct {
	interfaces []string
	invariants []string
	faults     []faultTable
}

func parseSpecSections(body string) parsedSpecSections {
	sections := splitLevel2Sections(body)
	return parsedSpecSections{
		interfaces: extractFencedBlocks(sections["interfaces"]),
		invariants: extractDataBullets(sections["data"]),
		faults:     extractFailureTables(sections["failure modes"]),
	}
}

func splitLevel2Sections(body string) map[string][]string {
	norm := strings.ReplaceAll(strings.ReplaceAll(body, "\r\n", "\n"), "\r", "\n")
	lines := strings.Split(norm, "\n")
	out := map[string][]string{}
	cur := ""
	var f fence
	for _, line := range lines {
		if f.Step(line) || f.Inside() {
			if cur != "" {
				out[cur] = append(out[cur], line)
			}
			continue
		}
		if level, title, ok := parseATXHeading(line); ok {
			if level == 2 {
				cur = strings.ToLower(title)
				continue
			}
			if level == 1 {
				cur = ""
				continue
			}
		}
		if cur != "" {
			out[cur] = append(out[cur], line)
		}
	}
	return out
}

func parseATXHeading(line string) (int, string, bool) {
	t := strings.TrimSpace(line)
	if !strings.HasPrefix(t, "#") {
		return 0, "", false
	}
	n := 0
	for n < len(t) && t[n] == '#' {
		n++
	}
	if n > 6 || n == len(t) || (t[n] != ' ' && t[n] != '\t') {
		return 0, "", false
	}
	title := strings.TrimSpace(t[n:])
	title = strings.TrimSpace(strings.TrimRight(title, "#"))
	if title == "" {
		return 0, "", false
	}
	return n, title, true
}

func extractFencedBlocks(lines []string) []string {
	var blocks []string
	var cur []string
	var f fence
	for _, line := range lines {
		wasInside := f.Inside()
		isFence := f.Step(line)
		switch {
		case isFence && !wasInside:
			cur = []string{sanitizeCodeLine(strings.TrimSpace(line))}
		case isFence && wasInside:
			cur = append(cur, sanitizeCodeLine(strings.TrimSpace(line)))
			if len(cur) > 2 {
				blocks = append(blocks, strings.Join(cur, "\n"))
			}
			cur = nil
		case wasInside:
			cur = append(cur, sanitizeCodeLine(line))
		}
	}
	return blocks
}

func extractDataBullets(lines []string) []string {
	var out []string
	var f fence
	for _, line := range lines {
		if f.Step(line) || f.Inside() {
			continue
		}
		expanded := strings.ReplaceAll(strings.TrimRight(line, "\r"), "\t", "  ")
		trimmed := strings.TrimLeft(expanded, " ")
		if len(trimmed) < 2 || (trimmed[0] != '-' && trimmed[0] != '*' && trimmed[0] != '+') || trimmed[1] != ' ' {
			continue
		}
		content := strings.TrimSpace(printable(trimmed[2:]))
		if content == "" {
			continue
		}
		indent := ""
		if len(expanded)-len(trimmed) >= 2 {
			indent = "  "
		}
		out = append(out, indent+"- "+content)
	}
	return out
}

func extractFailureTables(lines []string) []faultTable {
	var out []faultTable
	var f fence
	fenced := make([]bool, len(lines))
	for i, line := range lines {
		fenced[i] = f.Step(line) || f.Inside()
	}
	for i := 0; i+1 < len(lines); i++ {
		if fenced[i] || fenced[i+1] {
			continue
		}
		headers := splitPipeCells(lines[i])
		if len(headers) < 2 || !isPipeTableSeparator(lines[i+1], len(headers)) {
			continue
		}
		tbl := faultTable{headers: cleanCells(headers)}
		j := i + 2
		for j < len(lines) && !fenced[j] {
			row := splitPipeCells(lines[j])
			if len(row) < 2 {
				break
			}
			tbl.rows = append(tbl.rows, normalizeRowCells(cleanCells(row), len(tbl.headers)))
			j++
		}
		if len(tbl.rows) > 0 {
			out = append(out, tbl)
		}
		i = j - 1
	}
	return out
}

func splitPipeCells(line string) []string {
	t := strings.TrimSpace(line)
	if t == "" || !strings.Contains(t, "|") {
		return nil
	}
	t = strings.TrimPrefix(t, "|")
	if strings.HasSuffix(t, "|") && !hasTrailingOddBackslashes(t[:len(t)-1]) {
		t = t[:len(t)-1]
	}
	var cells []string
	var cur strings.Builder
	for i := 0; i < len(t); i++ {
		if t[i] == '\\' && i+1 < len(t) && t[i+1] == '|' {
			cur.WriteByte('|')
			i++
			continue
		}
		if t[i] == '|' {
			cells = append(cells, strings.TrimSpace(cur.String()))
			cur.Reset()
			continue
		}
		cur.WriteByte(t[i])
	}
	cells = append(cells, strings.TrimSpace(cur.String()))
	return cells
}

func hasTrailingOddBackslashes(s string) bool {
	n := 0
	for i := len(s) - 1; i >= 0 && s[i] == '\\'; i-- {
		n++
	}
	return n%2 == 1
}

func isPipeTableSeparator(line string, cols int) bool {
	cells := splitPipeCells(line)
	if len(cells) != cols {
		return false
	}
	for _, c := range cells {
		c = strings.TrimSpace(c)
		c = strings.TrimPrefix(c, ":")
		c = strings.TrimSuffix(c, ":")
		if len(c) == 0 || strings.Trim(c, "-") != "" {
			return false
		}
	}
	return true
}

func cleanCells(raw []string) []string {
	out := make([]string, len(raw))
	for i, c := range raw {
		out[i] = printable(strings.Join(strings.Fields(c), " "))
	}
	return out
}

func normalizeRowCells(row []string, cols int) []string {
	if len(row) == cols {
		return row
	}
	out := make([]string, cols)
	copy(out, row)
	return out
}

func formatFaultTable(t faultTable) string {
	var b strings.Builder
	if len(t.rows) >= faultsTSVThreshold {
		hdrs := make([]string, len(t.headers))
		for i, h := range t.headers {
			hdrs[i] = strings.ReplaceAll(h, ",", ";")
		}
		fmt.Fprintf(&b, "faults[%d]{%s}:\n", len(t.rows), strings.Join(hdrs, ","))
		for _, r := range t.rows {
			b.WriteString(strings.Join(r, "\t") + "\n")
		}
		return strings.TrimRight(b.String(), "\n")
	}
	b.WriteString("| " + strings.Join(t.headers, " | ") + " |\n")
	seps := make([]string, len(t.headers))
	for i := range seps {
		seps[i] = "---"
	}
	b.WriteString("| " + strings.Join(seps, " | ") + " |\n")
	for _, r := range t.rows {
		b.WriteString("| " + strings.Join(r, " | ") + " |\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

func sanitizeCodeLine(line string) string {
	return printable(strings.ReplaceAll(strings.TrimRight(line, "\r"), "\t", "  "))
}

func truncateMultilineUTF8(s string, maxB int) string {
	if maxB <= 0 {
		return ""
	}
	if len(s) <= maxB {
		return s
	}
	i := maxB
	for i > 0 && !utf8.RuneStart(s[i]) {
		i--
	}
	return strings.TrimRight(s[:i], " \t")
}

// FormatContractDigest returns a deterministic, Printable-sanitized, UTF-8 safe
// digest of linked SPEC-* contracts and accepted ADR guardrails capped at
// <= 600 bytes (and <= maxBytes) for slice extras and worker capsules.
func FormatContractDigest(sources []SpecContractSource, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if maxBytes > defaultContractDigestBytes {
		maxBytes = defaultContractDigestBytes
	}
	specs, adrs := partitionContractSources(sources)
	lines := buildContractDigestLines(specs, adrs)
	if len(lines) == 0 {
		return ""
	}
	var out strings.Builder
	for _, line := range lines {
		sep := ""
		if out.Len() > 0 {
			sep = "\n"
		}
		if out.Len()+len(sep)+len(line) <= maxBytes {
			out.WriteString(sep + line)
			continue
		}
		if out.Len() == 0 {
			return truncateBytesUTF8(line, maxBytes)
		}
		if rem := maxBytes - out.Len() - len(sep); rem >= 24 {
			if clipped := truncateBytesUTF8(line, rem); clipped != "" {
				out.WriteString(sep + clipped)
			}
		}
		break
	}
	return out.String()
}

func buildContractDigestLines(specs []SpecContractSource, adrs []SpecADRRef) []string {
	var lines []string
	for _, sp := range specs {
		id := printable(strings.TrimSpace(sp.ID))
		sec := parseSpecSections(sp.Body)
		title := printable(strings.Join(strings.Fields(sp.Title), " "))
		if title != "" {
			lines = append(lines, fmt.Sprintf("%s: %s", id, title))
		} else {
			lines = append(lines, id+":")
		}
		lines = append(lines, digestInterfaceLines(sec.interfaces, 2)...)
		lines = append(lines, digestBulletLines(sec.invariants, 3)...)
		lines = append(lines, digestFaultLines(sec.faults, 2)...)
	}
	for _, a := range adrs {
		lines = append(lines, fmt.Sprintf("- %s: %s", printable(a.ID), printable(strings.Join(strings.Fields(a.Title), " "))))
	}
	return lines
}

func digestInterfaceLines(blocks []string, limit int) []string {
	var out []string
	for _, blk := range blocks {
		for _, line := range strings.Split(blk, "\n") {
			t := strings.TrimSpace(line)
			if t == "" || strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~") || strings.HasPrefix(t, "//") {
				continue
			}
			out = append(out, "  iface: "+t)
			if len(out) >= limit {
				return out
			}
		}
	}
	return out
}

func digestBulletLines(bullets []string, limit int) []string {
	if len(bullets) > limit {
		bullets = bullets[:limit]
	}
	out := make([]string, 0, len(bullets))
	for _, b := range bullets {
		out = append(out, "  "+strings.TrimSpace(b))
	}
	return out
}

func digestFaultLines(tables []faultTable, limit int) []string {
	var out []string
	for _, t := range tables {
		for _, r := range t.rows {
			if len(r) == 0 {
				continue
			}
			out = append(out, "  fault: "+strings.Join(r, " | "))
			if len(out) >= limit {
				return out
			}
		}
	}
	return out
}
