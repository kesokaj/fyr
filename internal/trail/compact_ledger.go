package trail

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

// CompactLedgerMaxBytes is the hard upper size bound (2 KiB) for compact-ledger files.
const CompactLedgerMaxBytes = 2048

// CompactLedger holds the anchored working-state summary persisted before /compact
// and injected once after compaction into the next turn's context.
type CompactLedger struct {
	Version        int
	ConversationID string
	UpdatedAt      string
	Branch         string
	Head           string
	PlanID         string
	ActivePhase    string
	NextBox        string
	VerifyStatus   string
	NextStep       string
	ModifiedFiles  []string
	HotFiles       []string
	Decisions      []string
	DeadEnds       []string
}

// SanitizeConvIDForFile keeps only [A-Za-z0-9_-] up to 64 characters; empty results become "default".
func SanitizeConvIDForFile(convID string) string {
	const maxLen = 64
	var b strings.Builder
	b.Grow(min(len(convID), maxLen))
	for i := 0; i < len(convID) && b.Len() < maxLen; i++ {
		if compactLedgerSafeIDByte(convID[i]) {
			b.WriteByte(convID[i])
		}
	}
	if b.Len() == 0 {
		return "default"
	}
	return b.String()
}

func compactLedgerSafeIDByte(c byte) bool {
	return (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_' || c == '-'
}

// CompactLedgerPath returns the repository scratch path for convID's compact ledger.
func CompactLedgerPath(root, convID string) string {
	return filepath.Join(root, ".agents", "scratch", "compact-ledger-"+SanitizeConvIDForFile(convID)+".md")
}

// FormatCompactLedger formats l as deterministic structured Markdown bounded to CompactLedgerMaxBytes,
// dropping tail items in strict order HotFiles -> ModifiedFiles -> DeadEnds -> Decisions,
// then UTF-8-safely truncating NextStep if needed.
func FormatCompactLedger(l CompactLedger) string {
	l.Decisions = compactLedgerCleanSlice(l.Decisions)
	l.DeadEnds = compactLedgerCleanSlice(l.DeadEnds)
	l.ModifiedFiles = compactLedgerCleanSlice(l.ModifiedFiles)
	l.HotFiles = compactLedgerCleanSlice(l.HotFiles)
	l.NextStep = compactLedgerMultiline(l.NextStep)

	if out := compactLedgerRender(l); len(out) <= CompactLedgerMaxBytes {
		return out
	}
	if out, ok := compactLedgerDropLists(&l); ok {
		return out
	}
	return compactLedgerTruncateRender(l)
}

func compactLedgerDropLists(l *CompactLedger) (string, bool) {
	for _, list := range []*[]string{&l.HotFiles, &l.ModifiedFiles, &l.DeadEnds, &l.Decisions} {
		for len(*list) > 0 {
			*list = (*list)[:len(*list)-1]
			if out := compactLedgerRender(*l); len(out) <= CompactLedgerMaxBytes {
				return out, true
			}
		}
	}
	return "", false
}

func compactLedgerTruncateRender(l CompactLedger) string {
	fullNext := l.NextStep
	l.NextStep = ""
	base := compactLedgerRender(l)
	const nextHeaderBytes = len("\n## Next Step\n\n")
	avail := CompactLedgerMaxBytes - len(base) - nextHeaderBytes
	if avail > 0 {
		l.NextStep = compactLedgerTruncateNext(fullNext, avail)
	}
	out := compactLedgerRender(l)
	if len(out) <= CompactLedgerMaxBytes {
		return out
	}
	return compactLedgerTruncateUTF8(out, CompactLedgerMaxBytes)
}

func compactLedgerRender(l CompactLedger) string {
	var b strings.Builder
	ver := l.Version
	if ver <= 0 {
		ver = 1
	}
	fmt.Fprintf(&b, "# Compact Ledger\n\n- Version: %d\n", ver)
	compactLedgerWriteMeta(&b, l)
	if next := compactLedgerMultiline(l.NextStep); next != "" {
		fmt.Fprintf(&b, "\n## Next Step\n%s\n", next)
	}
	compactLedgerWriteSection(&b, "Decisions", l.Decisions)
	compactLedgerWriteSection(&b, "Dead Ends", l.DeadEnds)
	compactLedgerWriteSection(&b, "Modified Files", l.ModifiedFiles)
	compactLedgerWriteSection(&b, "Hot Files", l.HotFiles)
	return b.String()
}

func compactLedgerWriteMeta(b *strings.Builder, l CompactLedger) {
	fields := []struct {
		label string
		val   string
	}{
		{"Conversation", l.ConversationID},
		{"Updated", l.UpdatedAt},
		{"Branch", l.Branch},
		{"Head", l.Head},
		{"Plan", l.PlanID},
		{"Phase", l.ActivePhase},
		{"Next Box", l.NextBox},
		{"Verify", l.VerifyStatus},
	}
	for _, f := range fields {
		if v := compactLedgerLine(f.val); v != "" {
			fmt.Fprintf(b, "- %s: %s\n", f.label, v)
		}
	}
}

func compactLedgerWriteSection(b *strings.Builder, title string, items []string) {
	if len(items) == 0 {
		return
	}
	fmt.Fprintf(b, "\n## %s\n", title)
	for _, item := range items {
		fmt.Fprintf(b, "- %s\n", item)
	}
}

func compactLedgerLine(v string) string {
	v = strings.ReplaceAll(v, "\r\n", " ")
	v = strings.ReplaceAll(v, "\n", " ")
	v = strings.ReplaceAll(v, "\r", " ")
	v = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, v)
	return strings.TrimSpace(v)
}

func compactLedgerMultiline(v string) string {
	v = strings.ReplaceAll(v, "\r\n", "\n")
	v = strings.Map(func(r rune) rune {
		if r == '\n' {
			return '\n'
		}
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, v)
	return strings.TrimSpace(v)
}

func compactLedgerCleanSlice(items []string) []string {
	var out []string
	for _, item := range items {
		if clean := compactLedgerLine(item); clean != "" {
			out = append(out, clean)
		}
	}
	return out
}

func compactLedgerTruncateNext(s string, avail int) string {
	if avail <= 0 {
		return ""
	}
	if len(s) <= avail {
		return s
	}
	if avail <= 3 {
		return strings.TrimSpace(compactLedgerTruncateUTF8(s, avail))
	}
	head := strings.TrimRight(compactLedgerTruncateUTF8(s, avail-3), " \t\n\r")
	if head == "" {
		return strings.TrimSpace(compactLedgerTruncateUTF8(s, avail))
	}
	return head + "..."
}

func compactLedgerTruncateUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	cut := 0
	for cut < len(s) {
		_, size := utf8.DecodeRuneInString(s[cut:])
		if cut+size > maxBytes {
			break
		}
		cut += size
	}
	return s[:cut]
}

// WriteCompactLedger atomically writes content (<= CompactLedgerMaxBytes) to convID's
// compact ledger with 0600 permissions after verifying scratch directories and target have no symlinks.
func WriteCompactLedger(root, convID string, content []byte) (string, error) {
	if strings.TrimSpace(root) == "" {
		return "", os.ErrInvalid
	}
	if err := CheckScratchNoSymlinks(root); err != nil {
		return "", err
	}
	dst := CompactLedgerPath(root, convID)
	if err := compactLedgerCheckTarget(dst); err != nil {
		return "", err
	}
	if len(content) > CompactLedgerMaxBytes {
		return "", fmt.Errorf("write %s: exceeds %d bytes", filepath.Base(dst), CompactLedgerMaxBytes)
	}
	scratchDir := filepath.Join(root, ".agents", "scratch")
	if err := os.MkdirAll(scratchDir, 0o755); err != nil {
		return "", err
	}
	return compactLedgerWriteAtomic(scratchDir, dst, content)
}

func compactLedgerCheckTarget(dst string) error {
	info, err := os.Lstat(dst)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%w: %s is a symlink", ErrStampSymlink, dst)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%w: %s is not a regular file", ErrStampNotRegular, dst)
	}
	return nil
}

func compactLedgerWriteAtomic(scratchDir, dst string, data []byte) (string, error) {
	tmp, err := os.CreateTemp(scratchDir, "compact-ledger.*.tmp")
	if err != nil {
		return "", err
	}
	tmpName, renamed := tmp.Name(), false
	defer func() {
		if !renamed {
			_ = tmp.Close()
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		return "", err
	}
	if _, err := tmp.Write(data); err != nil {
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	if err := os.Rename(tmpName, dst); err != nil {
		return "", err
	}
	renamed = true
	return dst, nil
}

// ReadCompactLedger safely reads convID's compact ledger without following symlinks,
// returning (nil, false, nil) when absent or rejecting files exceeding CompactLedgerMaxBytes.
func ReadCompactLedger(root, convID string) ([]byte, bool, error) {
	if strings.TrimSpace(root) == "" {
		return nil, false, os.ErrInvalid
	}
	if err := CheckScratchNoSymlinks(root); err != nil {
		return nil, false, err
	}
	dst := CompactLedgerPath(root, convID)
	f, err := OpenRegular(dst)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, CompactLedgerMaxBytes+1))
	if err != nil {
		return nil, false, err
	}
	if len(data) > CompactLedgerMaxBytes {
		return nil, false, fmt.Errorf("read %s: exceeds %d bytes", filepath.Base(dst), CompactLedgerMaxBytes)
	}
	return data, true, nil
}

// RemoveCompactLedger removes convID's compact ledger after verifying scratch directories
// and target are not symlinks or non-regular files.
func RemoveCompactLedger(root, convID string) error {
	if strings.TrimSpace(root) == "" {
		return os.ErrInvalid
	}
	if err := CheckScratchNoSymlinks(root); err != nil {
		return err
	}
	dst := CompactLedgerPath(root, convID)
	if err := compactLedgerCheckTarget(dst); err != nil {
		return err
	}
	if err := os.Remove(dst); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
