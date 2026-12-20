package models

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/kesokaj/fyr/internal/harness"
)

const policyFileName = "models-policy.json"

// LoadPolicy strictly reads <home>/.config/fyr/models-policy.json, failing closed
// on symlinks (including intermediate .config/.config/fyr hops), non-regular files,
// group/world-accessible permissions, oversized payloads, unknown/duplicate keys,
// null typed fields, trailing tokens, or out-of-range values. Missing file returns
// (DefaultPolicy(), false, nil).
func LoadPolicy(home string) (Policy, bool, error) {
	if strings.TrimSpace(home) == "" {
		return DefaultPolicy(), false, nil
	}
	root, err := policyOpenStateRoot(home, false)
	if errors.Is(err, fs.ErrNotExist) {
		return DefaultPolicy(), false, nil
	}
	if err != nil {
		return Policy{}, false, err
	}
	defer root.Close()
	return policyLoadFromRoot(root, PolicyPath(home))
}

func policyLoadFromRoot(root *os.Root, fullPath string) (Policy, bool, error) {
	data, err := policyReadBoundedInRoot(root, policyFileName, fullPath)
	if errors.Is(err, fs.ErrNotExist) {
		return DefaultPolicy(), false, nil
	}
	if err != nil {
		return Policy{}, false, err
	}
	pol, err := policyDecodeJSON(data)
	if err != nil {
		return Policy{}, false, err
	}
	norm, err := ValidateAndNormalizePolicy(pol)
	if err != nil {
		return Policy{}, false, err
	}
	return norm, true, nil
}

func policyReadBoundedInRoot(root *os.Root, name, fullPath string) ([]byte, error) {
	f, err := policyOpenRegularInRoot(root, name, fullPath)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if perm := fi.Mode().Perm(); perm&0o077 != 0 {
		return nil, fmt.Errorf("models policy %s has insecure permissions %04o (want 0600)", fullPath, perm)
	}
	data, err := io.ReadAll(io.LimitReader(f, PolicyMaxBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > PolicyMaxBytes {
		return nil, fmt.Errorf("models policy %s exceeds %d bytes", fullPath, PolicyMaxBytes)
	}
	return data, nil
}

// SavePolicy validates and atomically writes pol (0600, <= 16 KiB, fsynced) to
// <home>/.config/fyr/models-policy.json under an advisory lock, refusing symlinks
// at every directory hop and at the target file.
func SavePolicy(home string, pol Policy) error {
	if strings.TrimSpace(home) == "" {
		return errors.New("save policy: empty home")
	}
	data, err := policyMarshalValidated(pol)
	if err != nil {
		return err
	}
	root, err := policyOpenStateRoot(home, true)
	if err != nil {
		return err
	}
	defer root.Close()
	unlock, err := policyAcquireLock(root)
	if err != nil {
		return err
	}
	defer unlock()
	return policyWriteLocked(root, PolicyPath(home), data)
}

// UpdatePolicy holds the advisory lock across Load -> mutate -> Validate -> Save
// so concurrent CLI mutations cannot lose updates.
func UpdatePolicy(home string, mutate func(Policy) (Policy, error)) (Policy, error) {
	if strings.TrimSpace(home) == "" {
		return Policy{}, errors.New("update policy: empty home")
	}
	root, err := policyOpenStateRoot(home, true)
	if err != nil {
		return Policy{}, err
	}
	defer root.Close()
	unlock, err := policyAcquireLock(root)
	if err != nil {
		return Policy{}, err
	}
	defer unlock()
	cur, _, err := policyLoadFromRoot(root, PolicyPath(home))
	if err != nil {
		return Policy{}, err
	}
	next, err := mutate(cur)
	if err != nil {
		return Policy{}, err
	}
	norm, err := ValidateAndNormalizePolicy(next)
	if err != nil {
		return Policy{}, err
	}
	data, err := policyMarshalValidated(norm)
	if err != nil {
		return Policy{}, err
	}
	if err := policyWriteLocked(root, PolicyPath(home), data); err != nil {
		return Policy{}, err
	}
	return norm, nil
}

// ResetPolicy removes <home>/.config/fyr/models-policy.json (regular file or
// symlink itself, never following symlinks or crossing symlinked parent dirs).
func ResetPolicy(home string) error {
	if strings.TrimSpace(home) == "" {
		return errors.New("reset policy: empty home")
	}
	root, err := policyOpenStateRoot(home, false)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer root.Close()
	st, err := root.Lstat(policyFileName)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if st.IsDir() || (!st.Mode().IsRegular() && st.Mode()&os.ModeSymlink == 0) {
		return fmt.Errorf("refusing to remove non-regular policy path %s", PolicyPath(home))
	}
	return root.Remove(policyFileName)
}

func policyMarshalValidated(pol Policy) ([]byte, error) {
	norm, err := ValidateAndNormalizePolicy(pol)
	if err != nil {
		return nil, err
	}
	data, err := json.MarshalIndent(norm, "", "  ")
	if err != nil {
		return nil, err
	}
	data = append(data, '\n')
	if len(data) > PolicyMaxBytes {
		return nil, fmt.Errorf("models policy exceeds %d bytes", PolicyMaxBytes)
	}
	return data, nil
}

func policyOpenStateRoot(home string, create bool) (*os.Root, error) {
	clean := filepath.Clean(strings.TrimSpace(home))
	if clean == "" || clean == "." {
		return nil, errors.New("empty home")
	}
	if err := policyEnsureHomeRoot(clean, create); err != nil {
		return nil, err
	}
	cur, err := os.OpenRoot(clean)
	if err != nil {
		return nil, err
	}
	for _, part := range strings.Split(filepath.ToSlash(harness.StateDir), "/") {
		if part == "" || part == "." {
			continue
		}
		next, err := policyStepStateRoot(cur, part, create)
		_ = cur.Close()
		if err != nil {
			return nil, err
		}
		cur = next
	}
	return cur, nil
}

func policyEnsureHomeRoot(clean string, create bool) error {
	st, err := os.Lstat(clean)
	if errors.Is(err, fs.ErrNotExist) {
		if !create {
			return fs.ErrNotExist
		}
		parent := filepath.Dir(clean)
		if pst, perr := os.Lstat(parent); perr == nil && pst.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("refusing symlink parent %s", parent)
		}
		if err := os.MkdirAll(clean, 0o700); err != nil {
			return err
		}
		st, err = os.Lstat(clean)
	}
	if err != nil {
		return err
	}
	if st.Mode()&os.ModeSymlink != 0 || !st.IsDir() {
		return fmt.Errorf("refusing non-directory home %s", clean)
	}
	return nil
}

func policyStepStateRoot(cur *os.Root, part string, create bool) (*os.Root, error) {
	st, err := cur.Lstat(part)
	if errors.Is(err, fs.ErrNotExist) {
		if !create {
			return nil, fs.ErrNotExist
		}
		if mkErr := cur.Mkdir(part, 0o700); mkErr != nil && !errors.Is(mkErr, fs.ErrExist) {
			return nil, mkErr
		}
		st, err = cur.Lstat(part)
	}
	if err != nil {
		return nil, err
	}
	if st.Mode()&os.ModeSymlink != 0 || !st.IsDir() {
		return nil, fmt.Errorf("refusing non-directory state path %s", part)
	}
	return cur.OpenRoot(part)
}

func policyWriteLocked(root *os.Root, fullTarget string, data []byte) error {
	return stateWriteFileInRoot(root, policyFileName, fullTarget, data)
}

func stateWriteFileInRoot(root *os.Root, name, fullTarget string, data []byte) error {
	if err := stateCheckTargetInRoot(root, name, fullTarget); err != nil {
		return err
	}
	tmp, tmpName, err := stateCreateTempInRoot(root, name)
	if err != nil {
		return err
	}
	if err := policyFlushTemp(tmp, data); err != nil {
		_ = root.Remove(tmpName)
		return err
	}
	if err := policyVerifySameDir(root, filepath.Dir(fullTarget)); err != nil {
		_ = root.Remove(tmpName)
		return err
	}
	if err := stateCheckTargetInRoot(root, name, fullTarget); err != nil {
		_ = root.Remove(tmpName)
		return err
	}
	if err := os.Rename(filepath.Join(filepath.Dir(fullTarget), tmpName), fullTarget); err != nil {
		_ = root.Remove(tmpName)
		return err
	}
	return nil
}

func stateCheckTargetInRoot(root *os.Root, name, fullTarget string) error {
	st, err := root.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if st.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("refusing symlink %s", fullTarget)
	}
	if !st.Mode().IsRegular() {
		return fmt.Errorf("refusing non-regular %s", fullTarget)
	}
	return nil
}

func stateCreateTempInRoot(root *os.Root, baseName string) (*os.File, string, error) {
	var buf [8]byte
	for range 8 {
		if _, err := rand.Read(buf[:]); err != nil {
			return nil, "", err
		}
		name := baseName + "." + hex.EncodeToString(buf[:]) + ".tmp"
		f, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return nil, "", err
		}
		return f, name, nil
	}
	return nil, "", fmt.Errorf("could not allocate temporary file for %s", baseName)
}

func policyFlushTemp(tmp *os.File, data []byte) error {
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	return tmp.Close()
}

func policyVerifySameDir(root *os.Root, dir string) error {
	rst, err := root.Stat(".")
	if err != nil {
		return err
	}
	dst, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if dst.Mode()&os.ModeSymlink != 0 || !os.SameFile(rst, dst) {
		return fmt.Errorf("refusing moved or symlinked state dir %s", dir)
	}
	return nil
}

func policyDecodeJSON(data []byte) (Policy, error) {
	pol := DefaultPolicy()
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if err := policyDecodeObject(dec, "models policy", func(key string) error {
		return policyDecodeTopKey(dec, &pol, key)
	}); err != nil {
		return Policy{}, err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return Policy{}, errors.New("models policy has trailing tokens after JSON object")
	}
	return pol, nil
}

func policyDecodeObject(dec *json.Decoder, label string, onKey func(key string) error) error {
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return fmt.Errorf("%s must be a JSON object", label)
	}
	seen := map[string]bool{}
	for dec.More() {
		key, err := policyDecodeString(dec, label+" key")
		if err != nil {
			return err
		}
		if seen[key] {
			return fmt.Errorf("duplicate key %q in %s", key, label)
		}
		seen[key] = true
		if err := onKey(key); err != nil {
			return err
		}
	}
	if tok, err := dec.Token(); err != nil || tok != json.Delim('}') {
		return fmt.Errorf("%s truncated object", label)
	}
	return nil
}

func policyDecodeTopKey(dec *json.Decoder, pol *Policy, key string) error {
	switch key {
	case "disabled_families":
		return policyDecodeStringSliceInto(dec, key, &pol.DisabledFamilies)
	case "disabled_models":
		return policyDecodeStringSliceInto(dec, key, &pol.DisabledModels)
	case "allowed_models":
		return policyDecodeStringSliceInto(dec, key, &pol.AllowedModels)
	case "failover_policy":
		return policyDecodeStringInto(dec, key, &pol.FailoverPolicy)
	case "diversity_mode":
		return policyDecodeStringInto(dec, key, &pol.DiversityMode)
	case "rank_feed":
		return policyDecodeStringInto(dec, key, &pol.RankFeed)
	case "quota_shedding":
		return policyDecodeQuota(dec, &pol.QuotaShedding)
	case "role_preferences":
		prefs, err := policyDecodeRolePrefs(dec)
		if err != nil {
			return err
		}
		pol.RolePreferences = prefs
		return nil
	default:
		return fmt.Errorf("unknown key %q in models policy", key)
	}
}

func policyDecodeStringInto(dec *json.Decoder, key string, dst *string) error {
	s, err := policyDecodeString(dec, key)
	if err != nil {
		return err
	}
	*dst = s
	return nil
}

func policyDecodeStringSliceInto(dec *json.Decoder, key string, dst *[]string) error {
	vals, err := policyDecodeStringSlice(dec, key)
	if err != nil {
		return err
	}
	*dst = vals
	return nil
}

func policyDecodeStringSlice(dec *json.Decoder, key string) ([]string, error) {
	if tok, err := dec.Token(); err != nil || tok != json.Delim('[') {
		return nil, fmt.Errorf("policy %s must be a JSON array of strings", key)
	}
	out := []string{}
	for dec.More() {
		s, err := policyDecodeString(dec, key)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	if tok, err := dec.Token(); err != nil || tok != json.Delim(']') {
		return nil, fmt.Errorf("policy %s truncated array", key)
	}
	return out, nil
}

func policyDecodeQuota(dec *json.Decoder, dst *QuotaSheddingPolicy) error {
	return policyDecodeObject(dec, "policy quota_shedding", func(key string) error {
		switch key {
		case "soft_headroom_pct":
			val, err := policyDecodeInt(dec, "quota_shedding."+key)
			if err != nil {
				return err
			}
			dst.SoftHeadroomPct = val
		case "hard_headroom_pct":
			val, err := policyDecodeInt(dec, "quota_shedding."+key)
			if err != nil {
				return err
			}
			dst.HardHeadroomPct = val
		default:
			return fmt.Errorf("unknown key %q in quota_shedding", key)
		}
		return nil
	})
}

func policyDecodeRolePrefs(dec *json.Decoder) (map[string]RolePreference, error) {
	out := map[string]RolePreference{}
	seenNorm := map[string]bool{}
	err := policyDecodeObject(dec, "policy role_preferences", func(rawRole string) error {
		normRole, err := NormalizePolicyRole(rawRole)
		if err != nil {
			return err
		}
		if seenNorm[normRole] {
			return fmt.Errorf("duplicate role %q in role_preferences after alias normalization", normRole)
		}
		seenNorm[normRole] = true
		pref, err := policyDecodeOneRolePref(dec, rawRole)
		if err != nil {
			return err
		}
		out[normRole] = pref
		return nil
	})
	return out, err
}

func policyDecodeOneRolePref(dec *json.Decoder, role string) (RolePreference, error) {
	var pref RolePreference
	err := policyDecodeObject(dec, "policy role_preferences."+role, func(key string) error {
		switch key {
		case "model":
			val, err := policyDecodeString(dec, "role_preferences."+role+"."+key)
			if err != nil {
				return err
			}
			pref.Model = val
		case "fallback_models":
			vals, err := policyDecodeStringSlice(dec, "role_preferences."+role+"."+key)
			if err != nil {
				return err
			}
			pref.FallbackModels = vals
		case "subfamily":
			val, err := policyDecodeString(dec, "role_preferences."+role+"."+key)
			if err != nil {
				return err
			}
			pref.Subfamily = val
		case "effort":
			val, err := policyDecodeString(dec, "role_preferences."+role+"."+key)
			if err != nil {
				return err
			}
			pref.Effort = val
		default:
			return fmt.Errorf("unknown key %q in role_preferences.%s", key, role)
		}
		return nil
	})
	return pref, err
}

func policyDecodeString(dec *json.Decoder, key string) (string, error) {
	tok, err := dec.Token()
	if err != nil {
		return "", fmt.Errorf("policy %s: %w", key, err)
	}
	s, ok := tok.(string)
	if !ok {
		return "", fmt.Errorf("policy %s must be a string", key)
	}
	return s, nil
}

func policyDecodeInt(dec *json.Decoder, key string) (int, error) {
	tok, err := dec.Token()
	if err != nil {
		return 0, fmt.Errorf("policy %s: %w", key, err)
	}
	num, ok := tok.(json.Number)
	if !ok {
		return 0, fmt.Errorf("policy %s must be an integer", key)
	}
	raw := num.String()
	if strings.ContainsAny(raw, ".eE") {
		return 0, fmt.Errorf("policy %s must be an integer, got %q", key, raw)
	}
	v, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("policy %s must be an integer: %w", key, err)
	}
	return v, nil
}
