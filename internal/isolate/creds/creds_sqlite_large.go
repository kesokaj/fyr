package creds

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"syscall"
)

// maxSQLiteScan bounds full credential scanning of verified regular SQLite
// database files at known sandbox paths when they exceed maxScan (64 MiB),
// such as a self-hosted search.db index. All bytes (including >MaxScan
// overflow cells) are still scanned; larger, non-SQLite, WAL, unallowlisted,
// or symlinked files fail closed.
var maxSQLiteScan int64 = 256 << 20

// hardMaxSQLiteScan caps caller-supplied Options.MaxSQLiteScan so +1 and int
// conversions never overflow on 32-bit or 64-bit platforms.
const (
	hardMaxSQLiteScan int64 = 1 << 30
	sqliteInitialGrow int64 = 4 << 20
)

var largeSQLiteRel = regexp.MustCompile(
	`^(?:(?:app/)?\.agents/scratch/search\.db|(?:home/)?\.config/fyr/(?:brain|metrics)\.db|(?:home/)?\.gemini/antigravity-cli/conversations/[^/]+\.db)$`,
)

func scanLargeSQLite(root, p string, d fs.DirEntry, opts Options) (f Finding, handled, ok bool) {
	if opts.MaxSQLiteScan <= opts.MaxScan || d == nil || !d.Type().IsRegular() {
		return Finding{}, false, false
	}
	rel, err := filepath.Rel(root, p)
	if err != nil || !largeSQLiteRel.MatchString(filepath.ToSlash(rel)) {
		return Finding{}, false, false
	}
	fd, err := openLargeSQLiteConfined(root, rel)
	if err != nil {
		return Finding{problem: "unreadable"}, true, true
	}
	defer fd.Close()
	st, err := fd.Stat()
	if err != nil || !st.Mode().IsRegular() {
		return Finding{problem: "unreadable"}, true, true
	}
	return readAndScanLargeSQLite(fd, st.Size(), opts)
}

func openLargeSQLiteConfined(root, rel string) (*os.File, error) {
	r, err := os.OpenRoot(root)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	fd, err := r.OpenFile(rel, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	st, err := fd.Stat()
	if err != nil || !st.Mode().IsRegular() {
		fd.Close()
		return nil, fmt.Errorf("%s is not a regular file", rel)
	}
	return fd, nil
}

func readAndScanLargeSQLite(fd *os.File, statSize int64, opts Options) (Finding, bool, bool) {
	var hdr [100]byte
	n, err := io.ReadFull(fd, hdr[:])
	if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		return Finding{problem: "unreadable"}, true, true
	}
	ps, ok := validLargeSQLiteHeader(hdr[:n], statSize)
	if !ok {
		return Finding{}, false, false
	}
	if statSize > opts.MaxSQLiteScan {
		return Finding{problem: fmt.Sprintf("larger than %d bytes, not read", opts.MaxSQLiteScan)}, true, true
	}
	var buf bytes.Buffer
	if statSize > 0 {
		buf.Grow(int(min(statSize, sqliteInitialGrow)))
	}
	buf.Write(hdr[:n])
	rem := opts.MaxSQLiteScan - int64(n) + 1
	if _, err := io.Copy(&buf, io.LimitReader(fd, rem)); err != nil {
		return Finding{problem: "unreadable"}, true, true
	}
	b := buf.Bytes()
	if int64(len(b)) > opts.MaxSQLiteScan {
		return Finding{problem: fmt.Sprintf("larger than %d bytes, not read", opts.MaxSQLiteScan)}, true, true
	}
	if _, ok := validLargeSQLiteHeader(b, int64(len(b))); !ok || int64(len(b))%int64(ps) != 0 {
		return Finding{}, false, false
	}
	if detectSQLiteOrigin(b).mode != sqliteFile {
		return Finding{}, false, false
	}
	kinds, unparsed, digests := credKindsLimit(b, opts.MaxSQLiteScan)
	if len(kinds) == 0 {
		return Finding{}, true, false
	}
	return Finding{kinds: kinds, unparsed: unparsed, digests: digests}, true, true
}

func validLargeSQLiteHeader(hdr []byte, fileSize int64) (int, bool) {
	ps, _, ok := sqliteDBHeader(hdr)
	if !ok {
		return 0, false
	}
	if (hdr[18] != 1 && hdr[18] != 2) || (hdr[19] != 1 && hdr[19] != 2) {
		return 0, false
	}
	if fileSize < int64(ps) || fileSize%int64(ps) != 0 {
		return 0, false
	}
	if dbPages := binary.BigEndian.Uint32(hdr[28:32]); dbPages > 0 {
		if uint64(dbPages)*uint64(ps) != uint64(fileSize) {
			return 0, false
		}
	}
	return ps, true
}
