package gate

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

const (
	maxWaveManifestBytes   = 256 << 10
	maxWaveEntries         = 64
	maxWaveTotalPatterns   = 512
	maxWavePatternLen      = 256
	maxWavePatternSegments = 32
)

// loadWaveManifest reads and validates a JSON wave manifest confined under root via os.OpenRoot.
func loadWaveManifest(root, manifestPath string) ([]WaveEntry, error) {
	rel, err := waveResolveRelPath(root, manifestPath)
	if err != nil {
		return nil, err
	}
	raw, err := waveReadConfinedFile(root, rel)
	if err != nil {
		return nil, err
	}
	entries, err := waveDecodeManifest(raw)
	if err != nil {
		return nil, err
	}
	return entries, validateWaveEntries(entries)
}

func waveResolveRelPath(root, manifestPath string) (string, error) {
	if strings.TrimSpace(root) == "" || strings.TrimSpace(manifestPath) == "" || strings.ContainsRune(manifestPath, '\x00') {
		return "", refusef("invalid wave manifest path %q", manifestPath)
	}
	if slices.Contains(strings.Split(strings.ReplaceAll(filepath.ToSlash(manifestPath), "\\", "/"), "/"), "..") {
		return "", refusef("wave manifest path %q contains parent traversal", manifestPath)
	}
	rel := manifestPath
	if filepath.IsAbs(manifestPath) {
		var err error
		if rel, err = waveRelFromRoot(root, manifestPath); err != nil {
			return "", refusef("wave manifest path %q escapes root", manifestPath)
		}
	}
	clean := filepath.ToSlash(filepath.Clean(rel))
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") || strings.HasPrefix(clean, "/") {
		return "", refusef("invalid wave manifest path %q", manifestPath)
	}
	return clean, nil
}

func waveRelFromRoot(root, manifestPath string) (string, error) {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	if rel, ok := waveRelWithin(absRoot, manifestPath); ok {
		return rel, nil
	}
	evalRoot, rerr := filepath.EvalSymlinks(absRoot)
	if rerr != nil || evalRoot == "" {
		return "", refusef("wave manifest path %q escapes root", manifestPath)
	}
	if evalRoot != absRoot {
		if rel, ok := waveRelWithin(evalRoot, manifestPath); ok {
			return rel, nil
		}
	}
	if rel, ok := waveRelViaSymlinkPrefix(evalRoot, manifestPath); ok {
		return rel, nil
	}
	return "", refusef("wave manifest path %q escapes root", manifestPath)
}

// waveRelViaSymlinkPrefix walks manifest ancestors shallowest-first so an external
// symlinked root prefix (e.g. macOS /var -> /private/var) matches evalRoot while any
// in-repo symlink remains in the returned relative path for waveLstatNoSymlinks to refuse.
func waveRelViaSymlinkPrefix(evalRoot, manifestPath string) (string, bool) {
	var ancestors []string
	for cur := filepath.Dir(filepath.Clean(manifestPath)); ; cur = filepath.Dir(cur) {
		ancestors = append(ancestors, cur)
		if filepath.Dir(cur) == cur {
			break
		}
	}
	for i := len(ancestors) - 1; i >= 0; i-- {
		evalCur, cerr := filepath.EvalSymlinks(ancestors[i])
		if cerr == nil && evalCur == evalRoot {
			if rel, ok := waveRelWithin(ancestors[i], manifestPath); ok {
				return rel, true
			}
		}
	}
	return "", false
}

func waveRelWithin(base, target string) (string, bool) {
	rel, err := filepath.Rel(base, target)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	return rel, true
}

func waveReadConfinedFile(root, rel string) ([]byte, error) {
	r, err := os.OpenRoot(root)
	if err != nil {
		return nil, refusef("open wave manifest root: %v", err)
	}
	defer r.Close()
	lInfo, err := waveLstatNoSymlinks(r, rel)
	if err != nil {
		return nil, err
	}
	f, err := r.Open(rel)
	if err != nil {
		return nil, refusef("open wave manifest %q: %v", rel, err)
	}
	defer f.Close()
	if fInfo, err := f.Stat(); err != nil || !fInfo.Mode().IsRegular() || !os.SameFile(lInfo, fInfo) {
		return nil, refusef("wave manifest %q is not a regular file", rel)
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxWaveManifestBytes+1))
	if err != nil || len(raw) > maxWaveManifestBytes {
		return nil, refusef("read wave manifest %q: exceeds %d bytes or unreadable", rel, maxWaveManifestBytes)
	}
	return raw, nil
}

func waveLstatNoSymlinks(r *os.Root, rel string) (os.FileInfo, error) {
	segs := strings.Split(rel, "/")
	for i, cur := 0, ""; i < len(segs)-1; i++ {
		cur = path.Join(cur, segs[i])
		if info, err := r.Lstat(cur); err != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return nil, refusef("wave manifest path %q traverses symlink or non-directory %q", rel, cur)
		}
	}
	info, err := r.Lstat(rel)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return nil, refusef("wave manifest %q is missing, symlinked, or non-regular", rel)
	}
	return info, nil
}

func waveDecodeManifest(raw []byte) ([]WaveEntry, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, refusef("wave manifest is empty")
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	var entries []WaveEntry
	var wrap struct {
		Entries []WaveEntry `json:"entries"`
	}
	var err error
	if trimmed[0] == '[' {
		err = dec.Decode(&entries)
	} else if err = dec.Decode(&wrap); err == nil {
		entries = wrap.Entries
	}
	if err != nil || dec.Decode(&struct{}{}) != io.EOF {
		return nil, refusef("decode wave manifest: invalid JSON or trailing data")
	}
	return entries, nil
}

func validateWaveEntries(entries []WaveEntry) error {
	if len(entries) == 0 {
		return refusef("wave manifest contains no entries")
	}
	if len(entries) > maxWaveEntries {
		return refusef("wave manifest exceeds maximum %d entries", maxWaveEntries)
	}
	seen, leases, totalPatterns := make(map[string]bool, len(entries)), make([][]string, len(entries)), 0
	for i, e := range entries {
		pats, err := validateOneWaveEntry(e, len(entries), seen)
		if err != nil {
			return err
		}
		leases[i] = pats
		totalPatterns += len(pats)
		if totalPatterns > maxWaveTotalPatterns {
			return refusef("wave manifest exceeds maximum %d total lease patterns", maxWaveTotalPatterns)
		}
	}
	return waveCheckDisjointLeases(entries, leases)
}

func validateOneWaveEntry(e WaveEntry, totalEntries int, seen map[string]bool) ([]string, error) {
	if !validLocalBranchRef(e.Branch) || seen[e.Branch] {
		return nil, refusef("invalid or duplicate branch %q in wave manifest", e.Branch)
	}
	seen[e.Branch] = true
	if _, err := resolveLandMessage(LandOptions{Branch: e.Branch, Message: e.Message}); err != nil {
		return nil, err
	}
	if e.MaxFiles < 0 || e.MaxLines < 0 {
		return nil, refusef("negative gate limit for branch %q", e.Branch)
	}
	pats, err := loadLeasePatterns(GateOptions{Lease: e.Lease})
	if err != nil {
		return nil, err
	}
	if totalEntries > 1 && len(pats) == 0 {
		return nil, refusef("branch %q requires non-empty lease in multi-slice wave manifest", e.Branch)
	}
	return pats, waveValidateLeaseBounds(e.Branch, pats)
}

func validateMainLandBranches(mainBranch string, branches []string) error {
	for _, b := range branches {
		if !validLocalBranchRef(b) {
			return refusef("invalid local branch %q", b)
		}
		if b == mainBranch {
			return refusef("cannot land current branch %s onto itself", mainBranch)
		}
	}
	return nil
}

func waveValidateLeaseBounds(branch string, pats []string) error {
	for _, pat := range pats {
		if len(pat) > maxWavePatternLen {
			return refusef("lease pattern for %q exceeds %d bytes", branch, maxWavePatternLen)
		}
		rawSegments := len(strings.Split(strings.TrimSuffix(pat, "/"), "/"))
		if strings.HasSuffix(pat, "/") {
			rawSegments++
		}
		if rawSegments > maxWavePatternSegments {
			return refusef("lease pattern for %q exceeds %d path segments", branch, maxWavePatternSegments)
		}
	}
	return nil
}

func validLocalBranchRef(name string) bool {
	if name == "" || name == "@" || name == "HEAD" || strings.HasPrefix(name, "-") ||
		strings.HasPrefix(name, "/") || strings.HasSuffix(name, "/") || strings.HasSuffix(name, ".") ||
		strings.Contains(name, "..") || strings.Contains(name, "//") || strings.Contains(name, "@{") ||
		strings.ContainsAny(name, "~^:?*[\\") || strings.IndexFunc(name, func(r rune) bool { return r <= 0x20 || r == 0x7f }) >= 0 {
		return false
	}
	return !slices.ContainsFunc(strings.Split(name, "/"), func(seg string) bool {
		return seg == "" || strings.HasPrefix(seg, ".") || strings.HasSuffix(seg, ".lock")
	})
}

func waveCheckDisjointLeases(entries []WaveEntry, leases [][]string) error {
	for i := range entries {
		for j := i + 1; j < len(entries); j++ {
			if p, q, overlap := waveLeaseListsOverlap(leases[i], leases[j]); overlap {
				return refusef("overlapping leases between %q (%q) and %q (%q)", entries[i].Branch, p, entries[j].Branch, q)
			}
		}
	}
	return nil
}

func waveLeaseListsOverlap(a, b []string) (string, string, bool) {
	for _, pa := range a {
		for _, pb := range b {
			if waveLeasePatternsOverlap(pa, pb) {
				return pa, pb, true
			}
		}
	}
	return "", "", false
}

func wavePatternSegments(pat string) []string {
	raw := strings.Split(strings.TrimSuffix(pat, "/"), "/")
	if strings.HasSuffix(pat, "/") {
		raw = append(raw, "**")
	}
	out := make([]string, 0, len(raw))
	for _, seg := range raw {
		if seg == "**" && len(out) > 0 && out[len(out)-1] == "**" {
			continue
		}
		out = append(out, seg)
	}
	return out
}

func waveLeasePatternsOverlap(a, b string) bool {
	sa, sb := wavePatternSegments(a), wavePatternSegments(b)
	if !slices.Contains(sa, "**") && !slices.Contains(sb, "**") {
		if len(sa) != len(sb) {
			return false
		}
		for i := range sa {
			if !waveSegmentGlobsOverlap(sa[i], sb[i]) {
				return false
			}
		}
		return true
	}
	return waveSegmentsOverlap(sa, sb, 0, 0, make(map[[2]int]bool))
}

func waveSegmentsOverlap(sa, sb []string, i, j int, memo map[[2]int]bool) bool {
	key := [2]int{i, j}
	if v, ok := memo[key]; ok {
		return v
	}
	var res bool
	switch {
	case i == len(sa) && j == len(sb):
		res = true
	case i < len(sa) && sa[i] == "**":
		res = waveSegmentsOverlap(sa, sb, i+1, j, memo) || (j < len(sb) && waveSegmentsOverlap(sa, sb, i, j+1, memo))
	case j < len(sb) && sb[j] == "**":
		res = waveSegmentsOverlap(sa, sb, i, j+1, memo) || (i < len(sa) && waveSegmentsOverlap(sa, sb, i+1, j, memo))
	case i < len(sa) && j < len(sb):
		res = waveSegmentGlobsOverlap(sa[i], sb[j]) && waveSegmentsOverlap(sa, sb, i+1, j+1, memo)
	}
	memo[key] = res
	return res
}

func waveSegmentGlobsOverlap(a, b string) bool {
	if a == b {
		return true
	}
	aGlob, bGlob := strings.ContainsAny(a, "*?[\\"), strings.ContainsAny(b, "*?[\\")
	if !aGlob && !bGlob {
		return false
	}
	if !aGlob || !bGlob {
		if !aGlob {
			a, b = b, a
		}
		ok, err := path.Match(a, b)
		return err == nil && ok
	}
	ap, as := a[:strings.IndexAny(a, "*?[\\")], a[strings.LastIndexAny(a, "*?[]\\")+1:]
	bp, bs := b[:strings.IndexAny(b, "*?[\\")], b[strings.LastIndexAny(b, "*?[]\\")+1:]
	return (strings.HasPrefix(ap, bp) || strings.HasPrefix(bp, ap)) && (strings.HasSuffix(as, bs) || strings.HasSuffix(bs, as))
}
