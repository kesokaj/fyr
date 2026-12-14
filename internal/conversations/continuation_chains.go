package conversations

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"time"

	"github.com/kesokaj/fyr/internal/harness"
)

const (
	contChainsLimit   = 2 << 20
	contMaxChainNodes = 1000
	contChainKeep     = 30 * 24 * time.Hour
)

// ChainNode records one auto-handoff hop in continuation/chains.json.
type ChainNode struct {
	ConversationID       string    `json:"conversation_id"`
	RootConversationID   string    `json:"root_conversation_id"`
	ParentConversationID string    `json:"parent_conversation_id"`
	ProjectRoot          string    `json:"project_root"`
	HandoffID            string    `json:"handoff_id,omitempty"`
	PlanID               string    `json:"plan_id,omitempty"`
	Hop                  int       `json:"hop"`
	MaxHops              int       `json:"max_hops"`
	GitHead              string    `json:"git_head,omitempty"`
	DirtyTreeSHA         string    `json:"dirty_tree_sha,omitempty"`
	PlanCheckboxDigest   string    `json:"plan_checkbox_digest,omitempty"`
	Model                string    `json:"model"`
	CreatedAt            time.Time `json:"created_at"`
}

// ChainStore is the bounded lineage ledger persisted in continuation/chains.json.
type ChainStore struct {
	Version int         `json:"version"`
	Nodes   []ChainNode `json:"nodes"`
}

// ContinuationDir returns <home>/.config/fyr/continuation.
func ContinuationDir(home string) string {
	return filepath.Join(home, harness.StateDir, "continuation")
}

// ContinuationChainsPath returns <home>/.config/fyr/continuation/chains.json.
func ContinuationChainsPath(home string) string {
	return filepath.Join(ContinuationDir(home), "chains.json")
}

// ContinuationLockPath returns <home>/.config/fyr/continuation/continuation.lock.
func ContinuationLockPath(home string) string {
	return filepath.Join(ContinuationDir(home), "continuation.lock")
}

// ContinuationLogPath returns <home>/.config/fyr/continuation/continuation.log.
func ContinuationLogPath(home string) string {
	return filepath.Join(ContinuationDir(home), "continuation.log")
}

func contEnsureDir(home string) error {
	d := ContinuationDir(home)
	parent := filepath.Dir(d)
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return err
	}
	if err := retCheckDir(parent); err != nil {
		return err
	}
	if err := os.Mkdir(d, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	return retCheckDir(d)
}

// AcquireContinuationLock takes an exclusive flock on continuation.lock.
// When nonBlocking is true and another process holds the lock, it returns (nil, true, nil).
func AcquireContinuationLock(home string, nonBlocking bool) (unlock func(), held bool, err error) {
	if err := contEnsureDir(home); err != nil {
		return nil, false, err
	}
	f, err := retOpenOrCreateRegular(ContinuationLockPath(home), os.O_RDWR)
	if err != nil {
		return nil, false, err
	}
	flags := syscall.LOCK_EX
	if nonBlocking {
		flags |= syscall.LOCK_NB
	}
	if err := syscall.Flock(int(f.Fd()), flags); err != nil {
		_ = f.Close()
		if nonBlocking && errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, true, nil
		}
		return nil, false, err
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
	}, false, nil
}

// LoadContinuationChains reads continuation/chains.json through O_NOFOLLOW (<= 2 MiB),
// refusing a symlinked continuation directory or file. Missing returns found=false.
func LoadContinuationChains(home string) (ChainStore, bool, error) {
	d := ContinuationDir(home)
	if _, err := os.Lstat(d); errors.Is(err, fs.ErrNotExist) {
		return ChainStore{Version: 1}, false, nil
	}
	if err := retCheckDir(d); err != nil {
		return ChainStore{}, false, err
	}
	data, err := retReadBounded(ContinuationChainsPath(home), contChainsLimit)
	if errors.Is(err, fs.ErrNotExist) {
		return ChainStore{Version: 1}, false, nil
	}
	if err != nil {
		return ChainStore{}, false, err
	}
	return contParseChains(data)
}

func contParseChains(data []byte) (ChainStore, bool, error) {
	var st *ChainStore
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&st); err != nil {
		return ChainStore{}, false, err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return ChainStore{}, false, errors.New("more after the JSON value")
	}
	if st == nil {
		return ChainStore{}, false, errors.New("null")
	}
	if st.Version == 0 {
		st.Version = 1
	}
	return *st, true, nil
}

// SaveContinuationChains writes continuation/chains.json atomically at mode 0600,
// refusing a symlinked continuation directory.
func SaveContinuationChains(home string, st ChainStore) error {
	if err := contEnsureDir(home); err != nil {
		return err
	}
	if st.Version == 0 {
		st.Version = 1
	}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	return retWriteAtomic(ContinuationChainsPath(home), append(data, '\n'))
}

// FindByConvID returns the matching chain node for convID.
func (s ChainStore) FindByConvID(convID string) (ChainNode, bool) {
	if convID == "" {
		return ChainNode{}, false
	}
	for i := len(s.Nodes) - 1; i >= 0; i-- {
		if s.Nodes[i].ConversationID == convID {
			return s.Nodes[i], true
		}
	}
	return ChainNode{}, false
}

// FindByParentConvID returns a child node spawned by parentConvID (double-spawn lookup).
func (s ChainStore) FindByParentConvID(parentConvID string) (ChainNode, bool) {
	if parentConvID == "" {
		return ChainNode{}, false
	}
	for i := len(s.Nodes) - 1; i >= 0; i-- {
		if s.Nodes[i].ParentConversationID == parentConvID {
			return s.Nodes[i], true
		}
	}
	return ChainNode{}, false
}

// Prune removes nodes older than 30 days and keeps at most the 1,000 newest entries.
func (s *ChainStore) Prune(now time.Time) {
	kept := make([]ChainNode, 0, len(s.Nodes))
	for _, n := range s.Nodes {
		if !n.CreatedAt.IsZero() && now.Sub(n.CreatedAt) > contChainKeep {
			continue
		}
		kept = append(kept, n)
	}
	if len(kept) > contMaxChainNodes {
		slices.SortStableFunc(kept, func(a, b ChainNode) int {
			return a.CreatedAt.Compare(b.CreatedAt)
		})
		kept = kept[len(kept)-contMaxChainNodes:]
	}
	s.Nodes = kept
}

// Record upserts node into the store and prunes expired or excess entries.
func (s *ChainStore) Record(node ChainNode, now time.Time) {
	if s.Version == 0 {
		s.Version = 1
	}
	if node.CreatedAt.IsZero() {
		node.CreatedAt = now.UTC()
	} else {
		node.CreatedAt = node.CreatedAt.UTC()
	}
	replaced := false
	if node.ConversationID != "" {
		for i := range s.Nodes {
			if s.Nodes[i].ConversationID == node.ConversationID {
				s.Nodes[i] = node
				replaced = true
				break
			}
		}
	}
	if !replaced {
		s.Nodes = append(s.Nodes, node)
	}
	s.Prune(now)
}

// RecordChainNode loads chains.json, records node with 30-day / 1,000-entry pruning,
// and saves atomically at mode 0600. Callers should hold AcquireContinuationLock.
func RecordChainNode(home string, node ChainNode, now time.Time) (ChainStore, error) {
	st, _, err := LoadContinuationChains(home)
	if err != nil {
		return ChainStore{}, err
	}
	st.Record(node, now)
	if err := SaveContinuationChains(home, st); err != nil {
		return ChainStore{}, err
	}
	return st, nil
}

// AppendContinuationLog sanitizes line to a single printable line and appends a UTC
// RFC3339 entry to continuation.log through O_NOFOLLOW|O_NONBLOCK at mode 0600.
func AppendContinuationLog(home string, now time.Time, line string) error {
	if err := contEnsureDir(home); err != nil {
		return err
	}
	f, err := retOpenOrCreateRegular(ContinuationLogPath(home), os.O_WRONLY|os.O_APPEND)
	if err != nil {
		return err
	}
	_, werr := fmt.Fprintf(f, "%s %s\n", now.UTC().Format(time.RFC3339), retShort(line))
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	return werr
}

// PruneContinuationLog drops lines older than 30 days from continuation.log (<= 16 MiB).
func PruneContinuationLog(home string, now time.Time) error {
	d := ContinuationDir(home)
	if _, err := os.Lstat(d); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err := retCheckDir(d); err != nil {
		return err
	}
	path := ContinuationLogPath(home)
	data, err := retReadBounded(path, retLogLimit)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	kept := retFilterRecentLines(string(data), now)
	if len(kept) == len(data) {
		return nil
	}
	return retWriteAtomic(path, []byte(kept))
}
