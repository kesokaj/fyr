package hooks

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const (
	binaryMagicMaxBytes    = 16
	binaryPrefixSniffBytes = 512
)

var binaryOrMediaExts = map[string]bool{
	".png": true, ".jpg": true, ".jpeg": true, ".webp": true,
	".gif": true, ".heic": true, ".heif": true, ".bmp": true,
	".ico": true, ".avif": true, ".tif": true, ".tiff": true,
	".pdf": true, ".docx": true, ".doc": true, ".pptx": true,
	".ppt": true, ".odt": true, ".odp": true, ".xlsx": true,
	".xls": true, ".ods": true, ".mp3": true, ".wav": true,
	".m4a": true, ".aac": true, ".ogg": true, ".opus": true,
	".flac": true, ".mp4": true, ".webm": true,
}

var binaryMagicPrefixes = [][]byte{
	{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}, // PNG
	{0xff, 0xd8, 0xff},     // JPEG
	[]byte("GIF87a"),       // GIF87a
	[]byte("GIF89a"),       // GIF89a
	[]byte("%PDF-"),        // PDF
	{'P', 'K', 0x03, 0x04}, // ZIP / OOXML / ODF
	{0xd0, 0xcf, 0x11, 0xe0, 0xa1, 0xb1, 0x1a, 0xe1}, // OLE2 (.doc/.xls/.ppt)
	{0x1f, 0x8b, 0x08},            // GZIP
	{0x7f, 'E', 'L', 'F'},         // ELF
	[]byte("SQLite format 3\x00"), // SQLite
	{0x1a, 0x45, 0xdf, 0xa3},      // WebM / EBML
	{'O', 'g', 'g', 'S', 0x00},    // Ogg
	[]byte("fLaC"),                // FLAC
	{'I', 'D', '3', 0x02},         // ID3v2.2
	{'I', 'D', '3', 0x03},         // ID3v2.3
	{'I', 'D', '3', 0x04},         // ID3v2.4
}

func isBinaryOrMediaExt(resolved string) bool {
	return binaryOrMediaExts[strings.ToLower(filepath.Ext(resolved))]
}

func hasBinaryContentHeader(data []byte) bool {
	for _, magic := range binaryMagicPrefixes {
		if bytes.HasPrefix(data, magic) {
			return true
		}
	}
	return hasContainerBinaryHeader(data)
}

func hasContainerBinaryHeader(data []byte) bool {
	if len(data) < 12 {
		return false
	}
	if bytes.HasPrefix(data, []byte("RIFF")) {
		fourCC := data[8:12]
		return bytes.Equal(fourCC, []byte("WEBP")) || bytes.Equal(fourCC, []byte("WAVE"))
	}
	if bytes.Equal(data[4:8], []byte("ftyp")) {
		boxSize := binary.BigEndian.Uint32(data[0:4])
		return boxSize >= 12 && boxSize <= 4096
	}
	return false
}

func isBinaryOrMediaRead(resolved string, data []byte) bool {
	return isBinaryOrMediaExt(resolved) || hasBinaryContentHeader(data)
}

// IsBinaryFilePrefix reports whether path is a known binary/media file or
// begins with a binary magic header or NUL byte within its first 512 bytes.
// Non-regular files (FIFOs, symlinks, directories) and open/read errors fail
// open (false, nil) without blocking or leaking file bytes.
func IsBinaryFilePrefix(path string) (bool, error) {
	if path == "" {
		return false, nil
	}
	if isBinaryOrMediaExt(path) {
		if fi, err := os.Lstat(path); err == nil && !fi.Mode().IsRegular() {
			return false, nil
		}
		return true, nil
	}
	f, err := os.OpenFile(path, verifyLockOpenFlags, 0)
	if err != nil {
		return false, nil
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		return false, nil
	}
	var buf [binaryPrefixSniffBytes]byte
	n, err := io.ReadFull(f, buf[:])
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return false, nil
	}
	prefix := buf[:n]
	return hasBinaryContentHeader(prefix) || bytes.IndexByte(prefix, 0) >= 0, nil
}
