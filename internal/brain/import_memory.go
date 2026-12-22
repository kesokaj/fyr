package brain

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/kesokaj/fyr/internal/trail"
)

// readMemoryStore reads the old memory store at <root>/.agents/memory (the
// main worktree's, which every worktree shared) as memory records, with the
// trust checks the store always had (ADR-043): a symlinked or non-directory
// .agents or store is refused, and so is a store git tracks anything under (a
// committed memory is the repository's text, not the operator's). No store
// is no records. A file it cannot take is a problem, and only the files it
// took, with the store's index and lock, are listed for removal.
func readMemoryStore(root string, b *budget) ([]Imported, []string, []string, error) {
	store, entries, err := memoryEntries(root)
	if err != nil || store == "" {
		return nil, nil, nil, err
	}
	var recs []Imported
	var files, problems []string
	for _, e := range entries {
		rel := filepath.ToSlash(filepath.Join(".agents", "memory", e.Name()))
		if e.Name() == "MEMORY.md" || e.Name() == ".lock" {
			if e.Type().IsRegular() {
				files = append(files, rel)
			}
			continue
		}
		if !e.Type().IsRegular() || !strings.HasSuffix(e.Name(), ".md") {
			problems = append(problems, rel+": not a memory file; left alone")
			continue
		}
		data, err := readRegular(filepath.Join(store, e.Name()), maxBody)
		if err != nil {
			problems = append(problems, rel+": "+err.Error()+"; not imported")
			continue
		}
		if err := b.take(len(data), rel); err != nil {
			return nil, nil, nil, err
		}
		r, problem := memoryRecord(e, data)
		if problem != "" {
			problems = append(problems, rel+": "+problem+"; not imported")
			continue
		}
		files = append(files, rel)
		recs = append(recs, Imported{ID: r.ID, Kind: "memory", Status: "closed", Path: rel, rec: r})
	}
	return recs, files, problems, nil
}

// memoryEntries is the store's directory and its entries, after the trust
// checks; "" when there is no store.
func memoryEntries(root string) (string, []os.DirEntry, error) {
	if err := guardExportPath(root); err != nil {
		return "", nil, err
	}
	store := filepath.Join(root, ".agents", "memory")
	fi, err := os.Lstat(store)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil, nil
	}
	if err != nil {
		return "", nil, err
	}
	if !fi.IsDir() {
		return "", nil, refuse("%s is not a directory (a symlinked store is refused)", store)
	}
	tracked, err := trail.Command(root, "ls-files", "--", ".agents/memory").Output()
	if err != nil {
		return "", nil, fmt.Errorf("git ls-files .agents/memory: %w", err)
	}
	if len(bytes.TrimSpace(tracked)) > 0 {
		return "", nil, refuse("git tracks files under %s: a committed memory is the repository's text, never the operator's; not imported", store)
	}
	entries, err := os.ReadDir(store)
	if err != nil {
		return "", nil, err
	}
	return store, entries, nil
}

// memoryRecord is one memory file's record, or why the store would not
// take it.
func memoryRecord(e os.DirEntry, data []byte) (Record, string) {
	text := strings.ReplaceAll(string(data), "\r\n", "\n")
	meta, body := frontmatter(text)
	name := strings.TrimSuffix(e.Name(), ".md")
	typ, modified := "semantic", ""
	for _, l := range strings.Split(text, "\n") {
		l = strings.TrimSpace(l)
		if t, ok := strings.CutPrefix(l, "type: "); ok {
			if norm, err := NormalizeMemoryType(t); err == nil {
				typ = norm
			}
		}
		if t, ok := strings.CutPrefix(l, "modified: "); ok {
			modified = t
		}
	}
	body = strings.TrimSpace(body)
	if !memorySlug.MatchString(name) || body == "" {
		return Record{}, "not a memory the store takes (its name, or an empty body)"
	}
	day, updated := "", ""
	if t, err := time.Parse(time.RFC3339, modified); err == nil {
		day, updated = t.UTC().Format("2006-01-02"), t.UTC().Format(time.RFC3339)
	} else if info, err := e.Info(); err == nil {
		day, updated = info.ModTime().UTC().Format("2006-01-02"), info.ModTime().UTC().Format(time.RFC3339)
	}
	r := normalize(Record{ID: "MEMORY-" + name, Kind: "memory", Status: "closed", Date: day, Title: meta["description"],
		Body: "type: " + typ + "\n\n" + body, MemoryKind: typ, Validity: 0.70, VerifiedAt: updated, Updated: updated})
	// A file the store would refuse is reported and skipped here: left to
	// insertNew it would roll back the whole import, every project's under
	// --global (a body the type line pushes past maxBody, a day no clock
	// gave).
	if err := checkRecord(r); err != nil {
		return Record{}, err.Error()
	}
	return r, ""
}

// normalize makes an imported record one the load takes back: control
// characters but tab and newline as "?", a title of at most maxTitle bytes
// on one line, an empty title or body named.
func normalize(r Record) Record {
	clean := func(s string) string {
		return strings.Map(func(c rune) rune {
			if (c < 0x20 && c != '\t' && c != '\n') || c == 0x7f {
				return '?'
			}
			return c
		}, strings.ToValidUTF8(s, "?"))
	}
	r.Body = clean(r.Body)
	if strings.TrimSpace(r.Body) == "" {
		r.Body = "(empty)"
	}
	t := oneLine(clean(r.Title))
	for len(t) > maxTitle {
		_, size := utf8.DecodeLastRuneInString(t)
		t = t[:len(t)-size]
	}
	r.Title = t
	return r
}

// The import's read caps, over the docs tree, the files that reference it
// and the old memory stores together: far above this repository's (16 MB,
// 1,700 files). Variables so a test can lower them (security review of the
// import, 2026-10-25, finding 6).
var (
	maxImportBytes int64 = 256 << 20
	maxImportFiles       = 50000
)

// budget is what one import may still read.
type budget struct {
	bytes int64
	files int
}

func newBudget() *budget { return &budget{bytes: maxImportBytes, files: maxImportFiles} }

func (b *budget) take(n int, what string) error {
	b.bytes -= int64(n)
	b.files--
	if b.bytes < 0 || b.files < 0 {
		return refuse("the import is over %d bytes or %d files (at %s); import a smaller docs root", maxImportBytes, maxImportFiles, what)
	}
	return nil
}

// readRegular reads a file whole, opened without following a link or
// blocking on a FIFO (openNonBlocking), refusing what is not a regular file
// or is over max bytes, by its size and while reading: a file swapped after
// a check is never read through (security review of the import, finding 7).
func readRegular(path string, max int64) ([]byte, error) {
	f, err := openNonBlocking(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, refuse("%s is not a regular file", path)
	}
	if fi.Size() > max {
		return nil, refuse("%s is over %d bytes", path, max)
	}
	data, err := io.ReadAll(io.LimitReader(f, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > max {
		return nil, refuse("%s is over %d bytes", path, max)
	}
	return data, nil
}

// checkRecord refuses a record the store's own rules would not take back:
// an exported kind goes through the load's parser itself, so the import's
// check and the load's are one function (security review of the import,
// finding 1); the others get the same field rules by hand.
func checkRecord(r Record) error {
	if !unexported[r.Kind] {
		line, err := encodeTrail([]Record{r})
		if err != nil {
			return err
		}
		_, err = parseLine(bytes.TrimSuffix(line, []byte("\n")), 1)
		return err
	}
	_, derr := time.Parse("2006-01-02", r.Date)
	_, uerr := time.Parse(time.RFC3339, r.Updated)
	switch {
	case !validID(r.Kind, r.ID):
		return refuse("id %q is not a %s id", r.ID, r.Kind)
	case !allowed(r.Kind, r.Status):
		return refuse("status %q is not one a %s takes", r.Status, r.Kind)
	case derr != nil || uerr != nil:
		return refuse("date %q or updated %q is not a date", r.Date, r.Updated)
	case r.Title == "" || len(r.Title) > maxTitle || !titleText(r.Title):
		return refuse("the title is not one line of text of at most %d bytes", maxTitle)
	case len(r.Body) > maxBody || !bodyText(r.Body):
		return refuse("the body is over 1 MiB or not text")
	}
	return nil
}
