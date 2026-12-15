package gc

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/kesokaj/fyr/internal/trail"
)

// Explicit labeling constants and marker modes.
const (
	DirMarkerFile    = ".fyr-gc.json"
	KeepFile         = ".fyr-keep"
	ManifestFile     = ".gc-manifest.json"
	ManifestLockFile = ".gc-manifest.lock"
	MarkerVersion    = 1
	ManifestVersion  = 1

	ModeDir      = "dir"
	ModeChildren = "children"
	ModeStrip    = "strip"

	gcDirMarkerLimit = 8 << 10
	gcManifestLimit  = 256 << 10
	gcMaxPinWalk     = 64
)

// DirMarker is <dir>/.fyr-gc.json.
type DirMarker struct {
	Version    int      `json:"version"`
	Mode       string   `json:"mode"`
	Producer   string   `json:"producer"`
	CreatedAt  string   `json:"created_at"`
	TTL        string   `json:"ttl"`
	OwnerPID   int      `json:"owner_pid"`
	StripPaths []string `json:"strip_paths,omitempty"`
}

// Manifest is <repoRoot>/.agents/scratch/.gc-manifest.json.
type Manifest struct {
	Version int                      `json:"version"`
	Entries map[string]ManifestEntry `json:"entries"`
}

// ManifestEntry records disposable metadata for one file under .agents/scratch/.
type ManifestEntry struct {
	Producer  string `json:"producer"`
	CreatedAt string `json:"created_at"`
	TTL       string `json:"ttl"`
	OwnerPID  int    `json:"owner_pid"`
	ConvID    string `json:"conv_id"`
	Keep      bool   `json:"keep"`
}

// DirMarkerPath returns <dir>/.fyr-gc.json.
func DirMarkerPath(dir string) string { return filepath.Join(dir, DirMarkerFile) }

// ManifestPath returns <repoRoot>/.agents/scratch/.gc-manifest.json.
func ManifestPath(repoRoot string) string {
	return filepath.Join(repoRoot, ".agents", "scratch", ManifestFile)
}

// ManifestLockPath returns <repoRoot>/.agents/scratch/.gc-manifest.lock.
func ManifestLockPath(repoRoot string) string {
	return filepath.Join(repoRoot, ".agents", "scratch", ManifestLockFile)
}

func (m DirMarker) validate() error {
	if m.Version != MarkerVersion {
		return fmt.Errorf("marker version %d: want %d", m.Version, MarkerVersion)
	}
	if m.Mode != ModeDir && m.Mode != ModeChildren && m.Mode != ModeStrip {
		return fmt.Errorf("marker mode %q: want dir, children, or strip", m.Mode)
	}
	if strings.TrimSpace(m.Producer) == "" || gcHasControlChar(m.Producer) {
		return errors.New("marker producer required without control chars")
	}
	if err := gcValidateTimestampAndTTL(m.CreatedAt, m.TTL, m.OwnerPID); err != nil {
		return err
	}
	return gcValidateStripPaths(m.Mode, m.StripPaths)
}

func gcValidateStripPaths(mode string, paths []string) error {
	if mode == ModeStrip && len(paths) == 0 {
		return errors.New("strip marker requires non-empty strip_paths")
	}
	for _, raw := range paths {
		clean, err := gcCleanRelSubpath(raw)
		if err != nil {
			return fmt.Errorf("strip_path %q: %w", raw, err)
		}
		base := path.Base(clean)
		if base == DirMarkerFile || base == KeepFile || strings.HasSuffix(base, KeepFile) {
			return fmt.Errorf("strip_path %q targets protected file", raw)
		}
	}
	return nil
}

func gcValidateTimestampAndTTL(createdAt, ttl string, pid int) error {
	if _, err := time.Parse(time.RFC3339, createdAt); err != nil {
		return fmt.Errorf("created_at %q: %w", createdAt, err)
	}
	if _, err := gcParseSpan(ttl); err != nil {
		return fmt.Errorf("ttl %q: %w", ttl, err)
	}
	if pid < 0 {
		return fmt.Errorf("owner_pid %d must be >= 0", pid)
	}
	return nil
}

func (e ManifestEntry) validate() error {
	if strings.TrimSpace(e.Producer) == "" || gcHasControlChar(e.Producer) {
		return errors.New("manifest producer required without control chars")
	}
	if gcHasControlChar(e.ConvID) {
		return errors.New("manifest conv_id must not contain control chars")
	}
	return gcValidateTimestampAndTTL(e.CreatedAt, e.TTL, e.OwnerPID)
}

// WriteDirMarker writes <dir>/.fyr-gc.json atomically at 0600, refusing symlinks.
func WriteDirMarker(dir string, m DirMarker) error {
	if strings.TrimSpace(dir) == "" {
		return errors.New("marker dir required")
	}
	if err := gcCheckDir(dir); err != nil {
		return err
	}
	if m.Version == 0 {
		m.Version = MarkerVersion
	}
	if m.CreatedAt == "" {
		m.CreatedAt = time.Now().UTC().Format(time.RFC3339)
	}
	if err := m.validate(); err != nil {
		return err
	}
	return gcWriteJSONAtomic(DirMarkerPath(dir), m, gcDirMarkerLimit)
}

// ReadDirMarker reads and strictly validates <dir>/.fyr-gc.json (<= 8 KiB, non-symlink).
func ReadDirMarker(dir string) (DirMarker, error) {
	if strings.TrimSpace(dir) == "" {
		return DirMarker{}, errors.New("marker dir required")
	}
	if err := gcCheckDir(dir); err != nil {
		return DirMarker{}, err
	}
	data, err := gcReadBounded(DirMarkerPath(dir), gcDirMarkerLimit)
	if err != nil {
		return DirMarker{}, err
	}
	return gcDecodeDirMarker(data)
}

func gcDecodeDirMarker(data []byte) (DirMarker, error) {
	var m DirMarker
	dec := json.NewDecoder(bytes.NewReader(data))
	seen, err := gcWalkJSONObject(dec, func(key string) error {
		return gcDecodeDirMarkerKey(dec, &m, key)
	})
	if err != nil {
		return DirMarker{}, err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return DirMarker{}, errors.New("more after the JSON value")
	}
	for _, req := range []string{"version", "mode", "producer", "created_at", "ttl"} {
		if !seen[req] {
			return DirMarker{}, fmt.Errorf("marker missing required field %q", req)
		}
	}
	if err := m.validate(); err != nil {
		return DirMarker{}, err
	}
	return m, nil
}

func gcDecodeDirMarkerKey(dec *json.Decoder, m *DirMarker, key string) error {
	strs := map[string]*string{
		"mode": &m.Mode, "producer": &m.Producer, "created_at": &m.CreatedAt, "ttl": &m.TTL,
	}
	if dst, ok := strs[key]; ok {
		return gcDecodeVal(dec, dst, key, "string")
	}
	switch key {
	case "version":
		return gcDecodeVal(dec, &m.Version, key, "integer")
	case "owner_pid":
		return gcDecodeVal(dec, &m.OwnerPID, key, "integer")
	case "strip_paths":
		vals, err := gcDecodeStringSlice(dec, key)
		m.StripPaths = vals
		return err
	default:
		return fmt.Errorf("unknown key %q", key)
	}
}

// ReadManifest reads <repoRoot>/.agents/scratch/.gc-manifest.json strictly (<= 256 KiB).
func ReadManifest(repoRoot string) (Manifest, bool, error) {
	if strings.TrimSpace(repoRoot) == "" {
		return Manifest{}, false, errors.New("repo root required")
	}
	if err := trail.CheckScratchNoSymlinks(repoRoot); err != nil {
		return Manifest{}, false, err
	}
	data, err := gcReadBounded(ManifestPath(repoRoot), gcManifestLimit)
	if errors.Is(err, fs.ErrNotExist) {
		return Manifest{}, false, nil
	}
	if err != nil {
		return Manifest{}, false, err
	}
	m, err := gcDecodeManifest(data)
	if err != nil {
		return Manifest{}, false, err
	}
	return m, true, nil
}

func gcDecodeManifest(data []byte) (Manifest, error) {
	var ver int
	entries := map[string]ManifestEntry{}
	dec := json.NewDecoder(bytes.NewReader(data))
	seen, err := gcWalkJSONObject(dec, func(key string) error {
		switch key {
		case "version":
			return gcDecodeVal(dec, &ver, key, "integer")
		case "entries":
			return gcDecodeManifestEntries(dec, entries)
		default:
			return fmt.Errorf("unknown key %q", key)
		}
	})
	if err != nil {
		return Manifest{}, err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return Manifest{}, errors.New("more after the JSON value")
	}
	if !seen["version"] || !seen["entries"] || ver != ManifestVersion {
		return Manifest{}, errors.New("invalid manifest version or entries")
	}
	return Manifest{Version: ver, Entries: entries}, nil
}

func gcDecodeManifestEntries(dec *json.Decoder, out map[string]ManifestEntry) error {
	_, err := gcWalkJSONObject(dec, func(relKey string) error {
		clean, err := gcCleanRelSubpath(relKey)
		if err != nil || clean != relKey {
			return fmt.Errorf("invalid manifest key %q", relKey)
		}
		entry, err := gcDecodeManifestEntry(dec)
		if err != nil {
			return fmt.Errorf("entry %q: %w", relKey, err)
		}
		out[relKey] = entry
		return nil
	})
	return err
}

func gcDecodeManifestEntry(dec *json.Decoder) (ManifestEntry, error) {
	var e ManifestEntry
	seen, err := gcWalkJSONObject(dec, func(key string) error {
		return gcDecodeManifestEntryField(dec, &e, key)
	})
	if err != nil {
		return ManifestEntry{}, err
	}
	if !seen["producer"] || !seen["created_at"] || !seen["ttl"] {
		return ManifestEntry{}, errors.New("missing required manifest entry field")
	}
	if err := e.validate(); err != nil {
		return ManifestEntry{}, err
	}
	return e, nil
}

func gcDecodeManifestEntryField(dec *json.Decoder, e *ManifestEntry, key string) error {
	strs := map[string]*string{
		"producer": &e.Producer, "created_at": &e.CreatedAt, "ttl": &e.TTL, "conv_id": &e.ConvID,
	}
	if dst, ok := strs[key]; ok {
		return gcDecodeVal(dec, dst, key, "string")
	}
	switch key {
	case "owner_pid":
		return gcDecodeVal(dec, &e.OwnerPID, key, "integer")
	case "keep":
		return gcDecodeVal(dec, &e.Keep, key, "bool")
	default:
		return fmt.Errorf("unknown key %q", key)
	}
}

// MarkFile records or updates target inside <repoRoot>/.agents/scratch/.gc-manifest.json
// under .gc-manifest.lock, refusing protected basenames, outside paths, and symlinks.
func MarkFile(repoRoot, target string, entry ManifestEntry) error {
	rel, err := gcScratchKey(repoRoot, target)
	if err != nil {
		return err
	}
	if IsProtectedScratchBase(path.Base(rel)) {
		return fmt.Errorf("refusing protected scratch file %q", rel)
	}
	if entry.CreatedAt == "" {
		entry.CreatedAt = time.Now().UTC().Format(time.RFC3339)
	}
	if err := entry.validate(); err != nil {
		return err
	}
	if err := trail.CheckScratchNoSymlinks(repoRoot); err != nil {
		return err
	}
	if err := gcEnsureScratchSubdir(repoRoot, ""); err != nil {
		return err
	}
	if err := gcCheckScratchTargetRegular(repoRoot, rel); err != nil {
		return err
	}
	return gcWithManifestLock(repoRoot, func() error {
		m, found, err := ReadManifest(repoRoot)
		if err != nil {
			return err
		}
		if !found {
			m = Manifest{Version: ManifestVersion, Entries: map[string]ManifestEntry{}}
		}
		m.Entries[rel] = entry
		return gcWriteJSONAtomic(ManifestPath(repoRoot), m, gcManifestLimit)
	})
}

// RemoveManifestEntry deletes target's entry from .gc-manifest.json under .gc-manifest.lock.
func RemoveManifestEntry(repoRoot, target string) error {
	rel, err := gcScratchKey(repoRoot, target)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(ManifestPath(repoRoot)); errors.Is(err, fs.ErrNotExist) {
		return trail.CheckScratchNoSymlinks(repoRoot)
	}
	return gcWithManifestLock(repoRoot, func() error {
		m, found, err := ReadManifest(repoRoot)
		if err != nil || !found {
			return err
		}
		if _, ok := m.Entries[rel]; !ok {
			return nil
		}
		delete(m.Entries, rel)
		return gcWriteJSONAtomic(ManifestPath(repoRoot), m, gcManifestLimit)
	})
}

func gcWithManifestLock(repoRoot string, fn func() error) error {
	if err := trail.CheckScratchNoSymlinks(repoRoot); err != nil {
		return err
	}
	f, err := gcOpenOrCreateRegular(ManifestLockPath(repoRoot), os.O_RDWR)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := gcFlockBlocking(f); err != nil {
		return err
	}
	defer func() { _ = gcFlockUnlock(f) }()
	return fn()
}

func gcScratchKey(repoRoot, target string) (string, error) {
	if strings.TrimSpace(repoRoot) == "" || strings.TrimSpace(target) == "" {
		return "", errors.New("repo root and target required")
	}
	absRepo, err := filepath.Abs(repoRoot)
	if err != nil {
		return "", err
	}
	if filepath.IsAbs(target) {
		cleanTarget := filepath.Clean(target)
		for _, base := range gcRepoCandidates(absRepo) {
			scratch := filepath.Join(base, ".agents", "scratch")
			if rel, err := filepath.Rel(scratch, cleanTarget); err == nil {
				if cleanRel, cerr := gcCleanRelSubpath(rel); cerr == nil {
					return cleanRel, nil
				}
			}
		}
		return "", fmt.Errorf("path %q is outside .agents/scratch", target)
	}
	slash := filepath.ToSlash(filepath.Clean(target))
	if trimmed, ok := strings.CutPrefix(slash, ".agents/scratch/"); ok {
		return gcCleanRelSubpath(trimmed)
	}
	return gcCleanRelSubpath(slash)
}

func gcCheckScratchTargetRegular(repoRoot, rel string) error {
	scratch := filepath.Join(repoRoot, ".agents", "scratch")
	segs := strings.Split(rel, "/")
	cur := scratch
	for i, seg := range segs {
		cur = filepath.Join(cur, seg)
		fi, err := os.Lstat(cur)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("refusing symlink %s", cur)
		}
		if i < len(segs)-1 && !fi.IsDir() {
			return fmt.Errorf("%s is not a directory", cur)
		}
		if i == len(segs)-1 && !fi.Mode().IsRegular() {
			return fmt.Errorf("%s is not a regular file", cur)
		}
	}
	return nil
}

// PinPath creates <dir>/.fyr-keep for directories or <file>.fyr-keep for files.
func PinPath(target string) error {
	if strings.TrimSpace(target) == "" {
		return errors.New("pin target required")
	}
	clean := filepath.Clean(target)
	fi, err := os.Lstat(clean)
	if err != nil {
		return err
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("refusing symlink %s", clean)
	}
	var pinFile string
	switch {
	case fi.IsDir():
		pinFile = filepath.Join(clean, KeepFile)
	case fi.Mode().IsRegular():
		pinFile = clean + KeepFile
	default:
		return fmt.Errorf("%s is neither regular file nor directory", clean)
	}
	if err := gcRefuseSymlinkOrNonRegular(pinFile); err != nil {
		return err
	}
	body := fmt.Sprintf("pinned %s\n", time.Now().UTC().Format(time.RFC3339))
	return gcWriteAtomic(pinFile, []byte(body))
}

// IsPinned reports whether target is pinned via .fyr-keep (on itself, an ancestor dir,
// <file>.fyr-keep) or manifest keep: true. Fails closed (true) on unreadable pins.
func IsPinned(target string) bool {
	if strings.TrimSpace(target) == "" {
		return false
	}
	clean := filepath.Clean(target)
	if gcPathExistsOrErr(clean + KeepFile) {
		return true
	}
	fi, err := os.Lstat(clean)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return true
	}
	if err == nil && fi.IsDir() && gcPathExistsOrErr(filepath.Join(clean, KeepFile)) {
		return true
	}
	if gcHasAncestorKeepPin(filepath.Dir(clean)) {
		return true
	}
	return gcPinnedInScratchManifest(clean)
}

func gcHasAncestorKeepPin(dir string) bool {
	cur, err := filepath.Abs(dir)
	if err != nil {
		return true
	}
	for range gcMaxPinWalk {
		parent := filepath.Dir(cur)
		if parent == cur {
			return false
		}
		if gcPathExistsOrErr(filepath.Join(cur, KeepFile)) {
			return true
		}
		if filepath.Base(cur) == "scratch" && filepath.Base(parent) == ".agents" {
			return false
		}
		cur = parent
	}
	return true
}

func gcPinnedInScratchManifest(clean string) bool {
	abs, err := filepath.Abs(clean)
	if err != nil {
		return false
	}
	const needle = "/.agents/scratch/"
	slash := filepath.ToSlash(abs)
	idx := strings.LastIndex(slash, needle)
	if idx <= 0 || idx+len(needle) >= len(slash) {
		return false
	}
	m, found, err := ReadManifest(filepath.FromSlash(slash[:idx]))
	if err != nil {
		return true
	}
	return found && m.Entries[slash[idx+len(needle):]].Keep
}

// EnsureAgentsDirMarker creates <repoRoot>/.agents/scratch/agents/.fyr-gc.json
// (mode: children, ttl: 7d) if missing without following symlinks.
func EnsureAgentsDirMarker(repoRoot string) error {
	if strings.TrimSpace(repoRoot) == "" {
		return errors.New("repo root required")
	}
	if err := trail.CheckScratchNoSymlinks(repoRoot); err != nil {
		return err
	}
	if err := gcEnsureScratchSubdir(repoRoot, "agents"); err != nil {
		return err
	}
	agentsDir := filepath.Join(repoRoot, ".agents", "scratch", "agents")
	markerPath := DirMarkerPath(agentsDir)
	_, err := os.Lstat(markerPath)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err == nil {
		m, rerr := ReadDirMarker(agentsDir)
		if rerr != nil {
			return rerr
		}
		if m.Mode != ModeChildren {
			return fmt.Errorf("%s mode = %q, want %q", markerPath, m.Mode, ModeChildren)
		}
		return nil
	}
	return WriteDirMarker(agentsDir, DirMarker{
		Version: MarkerVersion, Mode: ModeChildren, Producer: "agents",
		CreatedAt: time.Now().UTC().Format(time.RFC3339), TTL: TTLDraft,
	})
}

// IsProtectedScratchBase reports whether base is a protected .agents/scratch/ filename.
func IsProtectedScratchBase(name string) bool {
	if name == "search.db" || strings.HasPrefix(name, "search.db-") || strings.HasSuffix(name, KeepFile) {
		return true
	}
	switch name {
	case ".gitkeep", "verify.stamp", "intent.stamp", "intent-check.stamp",
		"no-hooks", "no-gc", "coordinator-only", "release.lock",
		"preflight.lock", ManifestFile, ManifestLockFile, DirMarkerFile, KeepFile:
		return true
	default:
		return false
	}
}

// IsProtectedConfigEntry reports whether name is a protected <StateDir> file, directory, or prefix.
func IsProtectedConfigEntry(name string) bool {
	if strings.HasPrefix(name, "brain.db") || strings.HasPrefix(name, "metrics.db") ||
		strings.HasPrefix(name, "search.db") || strings.HasSuffix(name, KeepFile) {
		return true
	}
	switch name {
	case "auto", "auto.json", "retention", "retention.json", "continuation",
		"continuation.json", "gc", ConfigFile, "models-policy.json", "state.json",
		"no-hooks", "no-gc", "coordinator-only", KeepFile:
		return true
	default:
		return false
	}
}
