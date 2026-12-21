package cochange

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// IsolatedGitCommand constructs an untrusted-repo-hardened git command targeting
// repoRoot: resolves git strictly outside repoRoot (rejecting relative PATH
// entries), strips inherited GIT_* env vars, disables fsmonitor/pagers/GPG/
// submodules, and neutralizes repo-defined clean/smudge/process filters.
func IsolatedGitCommand(ctx context.Context, repoRoot string, args ...string) (*exec.Cmd, error) {
	gitBin, err := resolveIsolatedGitBinary(repoRoot)
	if err != nil {
		return nil, err
	}
	env := isolatedGitEnv(os.Environ())
	filterOverrides, err := discoverGitFilterOverrides(ctx, gitBin, repoRoot, env)
	if err != nil {
		return nil, err
	}
	fullArgs := make([]string, 0, 16+len(filterOverrides)+len(args))
	fullArgs = append(fullArgs,
		"-C", repoRoot,
		"--no-optional-locks",
		"--no-pager",
		"-c", "core.fsmonitor=false",
		"-c", "status.submoduleSummary=false",
		"-c", "diff.ignoreSubmodules=all",
		"-c", "log.showSignature=false",
		"-c", "gpg.program=",
		"-c", "gpg.ssh.program=",
		"-c", "diff.external=",
	)
	fullArgs = append(fullArgs, filterOverrides...)
	fullArgs = append(fullArgs, args...)
	cmd := exec.CommandContext(ctx, gitBin, fullArgs...)
	cmd.Env = env
	return cmd, nil
}

func isolatedGitEnv(base []string) []string {
	out := make([]string, 0, len(base)+5)
	for _, kv := range base {
		k, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(k, "GIT_") {
			continue
		}
		out = append(out, kv)
	}
	return append(out,
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_TERMINAL_PROMPT=0",
		"GIT_NO_LAZY_FETCH=1",
		"GIT_PAGER=cat",
	)
}

func resolveIsolatedGitBinary(repoRoot string) (string, error) {
	canonRoot := canonicalGitPath(repoRoot)
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if dir == "" || !filepath.IsAbs(dir) {
			continue
		}
		cand := filepath.Join(dir, "git")
		fi, err := os.Stat(cand)
		if err != nil || fi.IsDir() || fi.Mode()&0o111 == 0 {
			continue
		}
		canonBin := canonicalGitPath(cand)
		if canonBin == "" || pathWithinDir(canonBin, canonRoot) {
			continue
		}
		return canonBin, nil
	}
	return "", errors.New("cochange: no trusted absolute git binary found outside repository")
}

func canonicalGitPath(p string) string {
	if strings.TrimSpace(p) == "" {
		return ""
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return ""
	}
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		return real
	}
	return abs
}

func pathWithinDir(target, dir string) bool {
	if target == "" || dir == "" {
		return false
	}
	rel, err := filepath.Rel(dir, target)
	if err != nil {
		return true
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

func discoverGitFilterOverrides(ctx context.Context, gitBin, repoRoot string, env []string) ([]string, error) {
	cmd := exec.CommandContext(ctx, gitBin,
		"-C", repoRoot,
		"--no-optional-locks",
		"--no-pager",
		"-c", "core.fsmonitor=false",
		"config", "--includes", "--name-only", "-z",
		"--get-regexp", `^filter\..*\.(clean|smudge|process)$`,
	)
	cmd.Env = env
	out, err := cmd.Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) && ee.ExitCode() == 1 {
			return nil, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("cochange: discover git filters: %w", err)
	}
	return buildGitFilterOverrideArgs(out)
}

func buildGitFilterOverrideArgs(raw []byte) ([]string, error) {
	var overrides []string
	seenPrefix := map[string]bool{}
	for _, part := range bytes.Split(raw, []byte{0}) {
		if len(part) == 0 {
			continue
		}
		key := string(part)
		if strings.ContainsAny(key, "=\n\r\x00") {
			return nil, fmt.Errorf("cochange: refusing unsafe git filter key %q", key)
		}
		overrides = append(overrides, "-c", key+"=")
		if prefix, ok := trimGitFilterSuffix(key); ok && !seenPrefix[prefix] {
			seenPrefix[prefix] = true
			overrides = append(overrides, "-c", prefix+".required=false")
		}
	}
	return overrides, nil
}

func trimGitFilterSuffix(key string) (string, bool) {
	for _, suf := range []string{".clean", ".smudge", ".process"} {
		if strings.HasSuffix(key, suf) {
			return strings.TrimSuffix(key, suf), true
		}
	}
	return "", false
}
