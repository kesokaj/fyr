package trail

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// IntentStampRelPath is the repository-relative path of the mid-flight intent
// verification stamp written by `fyr check-intent` in dirty working-tree mode.
const IntentStampRelPath = ".agents/scratch/intent-check.stamp"

const (
	maxIntentStampBytes = 16 << 10
	maxIntentReftableB  = 8 << 20
	maxIntentSmallGitB  = 64 << 10
	maxIntentSymrefHops = 5
	intentDeletedMarker = "DELETED"
	intentSymlinkPrefix = "SYMLINK:"
)

// IntentTouchedFile records a repo-relative modified or deleted file digest.
type IntentTouchedFile struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
}

// IntentStamp records a cached cross-family intent evaluation bound to a git
// working-tree state, HEAD, index digest, and touched file digests.
type IntentStamp struct {
	TreeSHA256       string              `json:"treeSha256"`
	IntentSHA256     string              `json:"intentSha256"`
	ScopeSHA256      string              `json:"scopeSha256,omitempty"`
	Head             string              `json:"head,omitempty"`
	GitIndexSHA256   string              `json:"gitIndexSha256,omitempty"`
	Branch           string              `json:"branch,omitempty"`
	ConversationID   string              `json:"conversationId,omitempty"`
	TurnNum          int                 `json:"turnNum,omitempty"`
	Verdict          string              `json:"verdict"`
	Confidence       string              `json:"confidence"`
	Summary          string              `json:"summary"`
	Drifts           []string            `json:"drifts,omitempty"`
	CourseCorrection string              `json:"courseCorrection,omitempty"`
	Model            string              `json:"model,omitempty"`
	WorkerModel      string              `json:"workerModel,omitempty"`
	WorkerSessionID  string              `json:"workerSessionId,omitempty"`
	FallbackReason   string              `json:"fallbackReason,omitempty"`
	TouchedFiles     []IntentTouchedFile `json:"touchedFiles,omitempty"`
	TouchedTruncated bool                `json:"touchedTruncated,omitempty"`
	UpdatedAt        string              `json:"updatedAt"`
	UpdatedAtMS      int64               `json:"updatedAtMs"`
}

// ReadIntentStamp safely reads and decodes IntentStampRelPath under root
// without following symlinks and bounded to 16 KiB.
func ReadIntentStamp(root string) (IntentStamp, error) {
	if strings.TrimSpace(root) == "" {
		return IntentStamp{}, os.ErrInvalid
	}
	if err := CheckScratchNoSymlinks(root); err != nil {
		return IntentStamp{}, err
	}
	data, err := intentStampReadBounded(filepath.Join(root, filepath.FromSlash(IntentStampRelPath)), maxIntentStampBytes)
	if err != nil {
		return IntentStamp{}, err
	}
	trimmed := bytes.TrimSpace(data)
	if !bytes.HasPrefix(trimmed, []byte("{")) {
		return IntentStamp{}, fmt.Errorf("parse %s: expected JSON object", IntentStampRelPath)
	}
	var st IntentStamp
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	if err := dec.Decode(&st); err != nil {
		return IntentStamp{}, fmt.Errorf("parse %s: %w", IntentStampRelPath, err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return IntentStamp{}, fmt.Errorf("parse %s: unexpected trailing tokens", IntentStampRelPath)
	}
	return st, nil
}

// WriteIntentStamp atomically writes IntentStampRelPath under root with 0600
// permissions after verifying scratch directories and target have no symlinks.
func WriteIntentStamp(root string, st IntentStamp) (string, error) {
	if strings.TrimSpace(root) == "" {
		return "", os.ErrInvalid
	}
	if err := CheckScratchNoSymlinks(root); err != nil {
		return "", err
	}
	dst := filepath.Join(root, filepath.FromSlash(IntentStampRelPath))
	if info, err := os.Lstat(dst); err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("%w: %s is a symlink", ErrStampSymlink, dst)
		}
		if !info.Mode().IsRegular() {
			return "", fmt.Errorf("%w: %s is not a regular file", ErrStampNotRegular, dst)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return "", err
	}
	if data = append(data, '\n'); len(data) > maxIntentStampBytes {
		return "", fmt.Errorf("write %s: exceeds %d bytes", IntentStampRelPath, maxIntentStampBytes)
	}
	scratchDir := filepath.Join(root, ".agents", "scratch")
	if err := os.MkdirAll(scratchDir, 0o755); err != nil {
		return "", err
	}
	return intentStampWriteAtomic(scratchDir, dst, data)
}

func intentStampWriteAtomic(scratchDir, dst string, data []byte) (string, error) {
	tmp, err := os.CreateTemp(scratchDir, "intent-check.stamp.*")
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

// IsIntentStampLiveOnDisk verifies in pure Go (zero git subprocesses) that
// root's HEAD, index SHA-256, and every recorded TouchedFiles digest (or
// absence when SHA256 == "DELETED") still match st.
func IsIntentStampLiveOnDisk(root string, st IntentStamp) bool {
	if strings.TrimSpace(root) == "" || st.Head == "" || st.GitIndexSHA256 == "" {
		return false
	}
	gitDir, commonDir, ok := intentStampResolveGitDirs(root)
	if !ok {
		return false
	}
	if head, ok := intentStampResolveHead(gitDir, commonDir); !ok || !strings.EqualFold(head, st.Head) {
		return false
	}
	idxFile, err := OpenRegular(filepath.Join(gitDir, "index"))
	if err != nil {
		return false
	}
	idxSHA, ok := intentStampSHA256Reader(idxFile)
	_ = idxFile.Close()
	if !ok || idxSHA != st.GitIndexSHA256 || len(st.TouchedFiles) == 0 {
		return ok && idxSHA == st.GitIndexSHA256
	}
	fsRoot, err := os.OpenRoot(root)
	if err != nil {
		return false
	}
	defer fsRoot.Close()
	for _, tf := range st.TouchedFiles {
		if !intentStampMatchTouchedEntry(fsRoot, root, tf) {
			return false
		}
	}
	return true
}

func intentStampMatchTouchedEntry(fsRoot *os.Root, root string, tf IntentTouchedFile) bool {
	local := filepath.FromSlash(tf.Path)
	if tf.Path == "" || strings.Contains(tf.Path, "\\") || !filepath.IsLocal(local) {
		return false
	}
	fi, err := fsRoot.Lstat(local)
	if tf.SHA256 == intentDeletedMarker {
		return errors.Is(err, os.ErrNotExist)
	}
	if err != nil {
		return false
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return intentStampMatchSymlink(os.Readlink, filepath.Join(root, local), tf.SHA256)
	}
	if !fi.Mode().IsRegular() {
		return false
	}
	f, err := fsRoot.Open(local)
	if err != nil {
		return false
	}
	defer f.Close()
	if finfo, err := f.Stat(); err != nil || !finfo.Mode().IsRegular() {
		return false
	}
	sum, ok := intentStampSHA256Reader(f)
	return ok && sum == tf.SHA256
}

func intentStampMatchSymlink(readlink func(string) (string, error), path, want string) bool {
	target, err := readlink(path)
	if err != nil {
		return false
	}
	sum := sha256.Sum256([]byte(target))
	return intentSymlinkPrefix+hex.EncodeToString(sum[:]) == want
}

func intentStampSHA256Reader(r io.Reader) (string, bool) {
	h := sha256.New()
	_, err := io.Copy(h, r)
	return hex.EncodeToString(h.Sum(nil)), err == nil
}

func intentStampReadBounded(path string, maxBytes int64) ([]byte, error) {
	f, err := OpenRegular(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("parse %s: exceeds %d bytes", filepath.Base(path), maxBytes)
	}
	return data, nil
}

func intentStampResolveDirPtr(base, filePath, prefix string) (string, bool) {
	data, err := intentStampReadBounded(filePath, 4096)
	if err != nil {
		return "", false
	}
	raw := strings.TrimSpace(string(data))
	if prefix != "" {
		var has bool
		if raw, has = strings.CutPrefix(raw, prefix); !has {
			return "", false
		}
		raw = strings.TrimSpace(raw)
	}
	if raw == "" || strings.ContainsAny(raw, "\r\n") {
		return "", false
	}
	if !filepath.IsAbs(raw) {
		raw = filepath.Join(base, raw)
	}
	resolved := filepath.Clean(raw)
	fi, err := os.Lstat(resolved)
	return resolved, err == nil && fi.Mode()&os.ModeSymlink == 0 && fi.IsDir()
}

func intentStampResolveGitDirs(root string) (gitDir, commonDir string, ok bool) {
	dotGit := filepath.Join(root, ".git")
	fi, err := os.Lstat(dotGit)
	if err != nil || fi.Mode()&os.ModeSymlink != 0 {
		return "", "", false
	}
	switch {
	case fi.IsDir():
		gitDir = dotGit
	case fi.Mode().IsRegular():
		if gitDir, ok = intentStampResolveDirPtr(root, dotGit, "gitdir:"); !ok {
			return "", "", false
		}
	default:
		return "", "", false
	}
	cdPath := filepath.Join(gitDir, "commondir")
	if _, err := os.Lstat(cdPath); errors.Is(err, os.ErrNotExist) {
		return gitDir, gitDir, true
	} else if err != nil {
		return "", "", false
	}
	commonDir, ok = intentStampResolveDirPtr(gitDir, cdPath, "")
	return gitDir, commonDir, ok
}

func intentStampGitDirList(gitDir, commonDir string) []string {
	if commonDir != "" && commonDir != gitDir {
		return []string{gitDir, commonDir}
	}
	return []string{gitDir}
}

func intentStampResolveHead(gitDir, commonDir string) (string, bool) {
	b, err := intentStampReadBounded(filepath.Join(gitDir, "HEAD"), 4096)
	if err != nil {
		return "", false
	}
	dirs, cur := intentStampGitDirList(gitDir, commonDir), strings.TrimSpace(string(b))
	if cur == "ref: refs/heads/.invalid" {
		return intentStampResolveReftableHead(dirs)
	}
	for hop := 0; hop < maxIntentSymrefHops; hop++ {
		ref, isRef := strings.CutPrefix(cur, "ref:")
		if !isRef {
			return intentStampHexOID(cur)
		}
		next, ok := intentStampFollowFilesRef(dirs, strings.TrimSpace(ref))
		if !ok {
			return "", false
		}
		cur = next
	}
	return "", false
}

func intentStampFollowFilesRef(dirs []string, ref string) (string, bool) {
	if ref == "" || strings.HasPrefix(ref, "/") || strings.Contains(ref, "\\") || strings.Contains(ref, "..") || !filepath.IsLocal(filepath.FromSlash(ref)) {
		return "", false
	}
	for _, d := range dirs {
		p := filepath.Join(d, filepath.FromSlash(ref))
		if _, err := os.Lstat(p); errors.Is(err, os.ErrNotExist) {
			continue
		} else if err != nil {
			return "", false
		}
		data, err := intentStampReadBounded(p, 4096)
		return strings.TrimSpace(string(data)), err == nil
	}
	for _, d := range dirs {
		if oid, ok := intentStampLookupPackedRef(d, ref); ok {
			return oid, true
		}
	}
	return "", false
}

func intentStampLookupPackedRef(dir, ref string) (string, bool) {
	data, err := intentStampReadBounded(filepath.Join(dir, "packed-refs"), 4<<20)
	if err != nil {
		return "", false
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || line[0] == '#' || line[0] == '^' {
			continue
		}
		if oid, name, cut := strings.Cut(line, " "); cut && strings.TrimSpace(name) == ref {
			return intentStampHexOID(strings.TrimSpace(oid))
		}
	}
	return "", false
}

func intentStampResolveReftableHead(dirs []string) (string, bool) {
	target := "HEAD"
	for hop := 0; hop < maxIntentSymrefHops; hop++ {
		kind, val, found := "", "", false
		for _, d := range dirs {
			if kind, val, found = intentStampLookupReftable(filepath.Join(d, "reftable"), target); found {
				break
			}
		}
		if !found || kind == "DEL" {
			return "", false
		}
		if kind != "SYM" {
			return intentStampHexOID(val)
		}
		target = val
	}
	return "", false
}

func intentStampLookupReftable(rtDir, refName string) (string, string, bool) {
	data, err := intentStampReadBounded(filepath.Join(rtDir, "tables.list"), maxIntentSmallGitB)
	if err != nil {
		return "", "", false
	}
	lines := strings.Split(string(data), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		name := strings.TrimSpace(lines[i])
		if name == "" {
			continue
		}
		if !filepath.IsLocal(name) || strings.ContainsAny(name, "/\\") {
			return "", "", false
		}
		if kind, val, found := intentStampScanReftableFile(filepath.Join(rtDir, name), refName); found {
			return kind, val, true
		}
	}
	return "", "", false
}

func intentStampParseReftableHeader(data []byte) (hdr, oidLen, bs, refEnd int, ok bool) {
	if len(data) < 24 || string(data[:4]) != "REFT" || (data[4] != 1 && data[4] != 2) {
		return 0, 0, 0, 0, false
	}
	hdr, oidLen, footer := 24, 20, 68
	if data[4] == 2 {
		hdr, oidLen, footer = 28, 32, 72
	}
	if len(data) < hdr+footer {
		return 0, 0, 0, 0, false
	}
	bs = int(data[5])<<16 | int(data[6])<<8 | int(data[7])
	refEnd, f := len(data)-footer, data[len(data)-footer:]
	for _, cand := range []uint64{binary.BigEndian.Uint64(f[hdr : hdr+8]), binary.BigEndian.Uint64(f[hdr+8:hdr+16]) >> 5, binary.BigEndian.Uint64(f[hdr+24 : hdr+32])} {
		if cand > 0 && cand < uint64(refEnd) {
			refEnd = int(cand)
		}
	}
	return hdr, oidLen, bs, refEnd, true
}

func intentStampExtractRefRecords(data []byte, off, hdr, refEnd int) ([]byte, bool) {
	start := 0
	if off == 0 {
		start = hdr
	}
	if off+start+4 > refEnd || data[off+start] != 'r' {
		return nil, false
	}
	blen := int(data[off+start+1])<<16 | int(data[off+start+2])<<8 | int(data[off+start+3])
	if off+blen > refEnd || blen < start+6 {
		return nil, false
	}
	restarts := int(binary.BigEndian.Uint16(data[off+blen-2 : off+blen]))
	recEnd := off + blen - 2 - 3*restarts
	return data[off+start+4 : max(off+start+4, recEnd)], recEnd > off+start+4
}

func intentStampScanReftableFile(path, refName string) (string, string, bool) {
	data, err := intentStampReadBounded(path, maxIntentReftableB)
	if err != nil {
		return "", "", false
	}
	hdr, oidLen, bs, refEnd, ok := intentStampParseReftableHeader(data)
	if !ok {
		return "", "", false
	}
	for off := 0; off < refEnd; off += bs {
		recs, recOK := intentStampExtractRefRecords(data, off, hdr, refEnd)
		if !recOK {
			break
		}
		if kind, val, found := intentStampScanRefBlock(recs, oidLen, refName); found {
			return kind, val, true
		}
		if bs == 0 {
			break
		}
	}
	return "", "", false
}

func intentStampScanRefBlock(blk []byte, oidLen int, refName string) (string, string, bool) {
	pos, prev := 0, ""
	for pos < len(blk) {
		plen, p1, ok1 := intentStampReadVarint(blk, pos)
		vt, p2, ok2 := intentStampReadVarint(blk, p1)
		slen, vtype := vt>>3, vt&7
		if !ok1 || !ok2 || plen < 0 || slen < 0 || plen > len(prev) || p2+slen > len(blk) {
			return "", "", false
		}
		key := prev[:plen] + string(blk[p2:p2+slen])
		if _, pos, ok2 = intentStampReadVarint(blk, p2+slen); !ok2 {
			return "", "", false
		}
		kind, val, nextPos, ok := intentStampReadRefVal(blk, pos, vtype, oidLen)
		if !ok || key > refName {
			return "", "", false
		}
		if key == refName {
			return kind, val, true
		}
		prev, pos = key, nextPos
	}
	return "", "", false
}

func intentStampReadRefVal(blk []byte, pos, vtype, oidLen int) (string, string, int, bool) {
	switch vtype {
	case 0:
		return "DEL", "", pos, true
	case 1, 2:
		step := oidLen * vtype
		if pos+step > len(blk) {
			return "", "", 0, false
		}
		return "OID", hex.EncodeToString(blk[pos : pos+oidLen]), pos + step, true
	case 3:
		tlen, p, ok := intentStampReadVarint(blk, pos)
		if !ok || tlen < 0 || p+tlen > len(blk) {
			return "", "", 0, false
		}
		return "SYM", string(blk[p : p+tlen]), p + tlen, true
	default:
		return "", "", 0, false
	}
}

func intentStampReadVarint(b []byte, idx int) (int, int, bool) {
	if idx >= len(b) {
		return 0, idx, false
	}
	c := b[idx]
	val, idx := int(c&0x7f), idx+1
	for (c & 0x80) != 0 {
		if idx >= len(b) || val >= (1<<23) {
			return 0, idx, false
		}
		c = b[idx]
		idx++
		val = ((val + 1) << 7) | int(c&0x7f)
	}
	return val, idx, true
}

func intentStampHexOID(s string) (string, bool) {
	if len(s) != 40 && len(s) != 64 {
		return "", false
	}
	_, err := hex.DecodeString(s)
	return strings.ToLower(s), err == nil
}
