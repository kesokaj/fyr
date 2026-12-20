package hooks

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/kesokaj/fyr/internal/trail"
)

const (
	// verifyLockRelPath is the workspace-relative path of the in-flight verify lock.
	verifyLockRelPath       = ".agents/scratch/verify.lock"
	verifyLockFileName      = "verify.lock"
	maxVerifyLockBytes      = 4096
	verifyLockMaxAge        = 45 * time.Minute
	verifyLockMaxFutureSkew = 5 * time.Minute
)

type verifyLockDoc struct {
	PID        int    `json:"pid"`
	TreeSHA256 string `json:"treeSha256"`
	StartedAt  string `json:"startedAt"`
}

func verifyLockMatchesLiveRun(root, treeSHA string, now time.Time) bool {
	if strings.TrimSpace(root) == "" || strings.TrimSpace(treeSHA) == "" {
		return false
	}
	if trail.CheckScratchNoSymlinks(root) != nil {
		return false
	}
	dirRoot, err := os.OpenRoot(filepath.Join(root, ".agents", "scratch"))
	if err != nil {
		return false
	}
	defer dirRoot.Close()
	doc, ok := readVerifyLockDocFromRoot(dirRoot)
	if !ok {
		return false
	}
	if !strings.EqualFold(strings.TrimSpace(doc.TreeSHA256), strings.TrimSpace(treeSHA)) {
		return false
	}
	if !verifyLockTimestampFresh(doc.StartedAt, now) {
		return false
	}
	return verifyLockPIDAlive(doc.PID)
}

func readVerifyLockDocFromRoot(dirRoot *os.Root) (verifyLockDoc, bool) {
	info, err := dirRoot.Lstat(verifyLockFileName)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return verifyLockDoc{}, false
	}
	f, err := dirRoot.OpenFile(verifyLockFileName, verifyLockOpenFlags, 0)
	if err != nil {
		return verifyLockDoc{}, false
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() || !os.SameFile(info, fi) {
		return verifyLockDoc{}, false
	}
	if !verifyLockFlockHeld(f) {
		return verifyLockDoc{}, false
	}
	data, err := io.ReadAll(io.LimitReader(f, maxVerifyLockBytes+1))
	if err != nil || len(data) == 0 || len(data) > maxVerifyLockBytes {
		return verifyLockDoc{}, false
	}
	var doc verifyLockDoc
	if json.Unmarshal(data, &doc) != nil {
		return verifyLockDoc{}, false
	}
	if doc.PID <= 1 || strings.TrimSpace(doc.TreeSHA256) == "" {
		return verifyLockDoc{}, false
	}
	return doc, true
}

func verifyLockTimestampFresh(raw string, now time.Time) bool {
	startedAt, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	if now.IsZero() {
		now = time.Now()
	}
	age := now.Sub(startedAt)
	return age <= verifyLockMaxAge && age >= -verifyLockMaxFutureSkew
}

func verifyLockPIDAlive(pid int) bool {
	if pid <= 1 {
		return false
	}
	if !verifyLockSignalOwnedAlive(pid) {
		return false
	}
	return !isVerifyLockPIDZombie(pid)
}

func isVerifyLockPIDZombie(pid int) bool {
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return false
	}
	s := string(data)
	idx := strings.LastIndexByte(s, ')')
	if idx < 0 || idx+1 >= len(s) {
		return false
	}
	state := strings.TrimSpace(s[idx+1:])
	return len(state) > 0 && (state[0] == 'Z' || state[0] == 'X')
}
