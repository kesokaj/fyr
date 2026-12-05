package gate

import (
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/kesokaj/fyr/internal/trail"
)

const (
	maxGoWorkBytes        = 64 << 10
	forbiddenTestMetachar = ";|&$()`<>\n\r\x00"
)

func hasGoMod(top string) bool {
	info, err := os.Lstat(filepath.Join(top, "go.mod"))
	return err == nil && info.Mode().IsRegular()
}

func hasGoWork(top string) bool {
	info, err := os.Lstat(filepath.Join(top, "go.work"))
	return err == nil && info.Mode().IsRegular()
}

func parseGoWorkUseDirs(top string) ([]string, error) {
	f, err := trail.OpenRegular(filepath.Join(top, "go.work"))
	if err != nil {
		return nil, refusef("open go.work: %v", err)
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxGoWorkBytes+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > maxGoWorkBytes {
		return nil, refusef("go.work exceeds %d bytes", maxGoWorkBytes)
	}
	rawPaths, err := extractGoWorkUseTokens(string(raw))
	if err != nil {
		return nil, err
	}
	return validateGoWorkModules(top, rawPaths)
}

func extractGoWorkUseTokens(content string) ([]string, error) {
	var out []string
	inBlock := false
	for _, rawLine := range strings.Split(content, "\n") {
		line := strings.TrimSpace(stripGoWorkComment(rawLine))
		if line == "" {
			continue
		}
		var err error
		inBlock, out, err = parseGoWorkLine(line, inBlock, out)
		if err != nil {
			return nil, err
		}
	}
	if inBlock {
		return nil, refusef("go.work: unterminated use block")
	}
	if len(out) == 0 {
		return nil, refusef("go.work: no use directories declared")
	}
	return out, nil
}

func parseGoWorkLine(line string, inBlock bool, out []string) (bool, []string, error) {
	if inBlock {
		if line == ")" {
			return false, out, nil
		}
		tok, err := unquoteGoWorkToken(line)
		if err != nil {
			return false, nil, err
		}
		return true, append(out, tok), nil
	}
	if !strings.HasPrefix(line, "use") || (len(line) > 3 && line[3] != ' ' && line[3] != '\t' && line[3] != '(') {
		return false, out, nil
	}
	rest := strings.TrimSpace(line[3:])
	if rest == "(" {
		return true, out, nil
	}
	if strings.HasPrefix(rest, "(") && strings.HasSuffix(rest, ")") {
		inner := strings.TrimSpace(rest[1 : len(rest)-1])
		if inner == "" {
			return false, out, nil
		}
		tok, err := unquoteGoWorkToken(inner)
		return false, append(out, tok), err
	}
	tok, err := unquoteGoWorkToken(rest)
	return false, append(out, tok), err
}

func stripGoWorkComment(line string) string {
	inQuote := byte(0)
	for i := 0; i < len(line); i++ {
		ch := line[i]
		if inQuote != 0 {
			if ch == '\\' && inQuote == '"' && i+1 < len(line) {
				i++
				continue
			}
			if ch == inQuote {
				inQuote = 0
			}
			continue
		}
		if ch == '"' || ch == '`' {
			inQuote = ch
		} else if ch == '/' && i+1 < len(line) && line[i+1] == '/' {
			return line[:i]
		}
	}
	return line
}

func unquoteGoWorkToken(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", refusef("go.work: empty use entry")
	}
	if s[0] == '"' || s[0] == '`' {
		u, err := strconv.Unquote(s)
		if err != nil {
			return "", refusef("go.work: invalid quoted path %q: %v", s, err)
		}
		return u, nil
	}
	if fields := strings.Fields(s); len(fields) == 1 {
		return fields[0], nil
	}
	return "", refusef("go.work: invalid use entry %q", s)
}

func validateGoWorkModules(top string, rawPaths []string) ([]string, error) {
	seen := make(map[string]bool, len(rawPaths))
	var mods []string
	for _, raw := range rawPaths {
		rel, err := validateOneGoWorkModule(top, raw)
		if err != nil {
			return nil, err
		}
		if !seen[rel] {
			seen[rel] = true
			mods = append(mods, rel)
		}
	}
	sort.Strings(mods)
	return mods, nil
}

func validateOneGoWorkModule(top, raw string) (string, error) {
	clean, err := cleanLocalGoWorkRel(raw)
	if err != nil {
		return "", err
	}
	modDir, err := walkRegularSubdir(top, clean)
	if err != nil {
		return "", err
	}
	modInfo, err := os.Lstat(filepath.Join(modDir, "go.mod"))
	if err != nil || !modInfo.Mode().IsRegular() {
		return "", refusef("go.work: module %q lacks regular go.mod", clean)
	}
	return clean, nil
}

func cleanLocalGoWorkRel(raw string) (string, error) {
	if raw == "" || filepath.IsAbs(raw) || strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, `\`) {
		return "", refusef("go.work: unsafe use path %q", raw)
	}
	clean := filepath.ToSlash(filepath.Clean(filepath.FromSlash(raw)))
	if clean == ".." || strings.HasPrefix(clean, "../") {
		return "", refusef("go.work: use path escapes repo root: %q", raw)
	}
	return clean, nil
}

func walkRegularSubdir(top, clean string) (string, error) {
	cur := top
	if clean == "." {
		return cur, nil
	}
	for _, seg := range strings.Split(clean, "/") {
		cur = filepath.Join(cur, seg)
		info, err := os.Lstat(cur)
		if err != nil {
			return "", refusef("go.work: stat %q: %v", clean, err)
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return "", refusef("go.work: use path %q is not a regular directory", clean)
		}
	}
	return cur, nil
}

func parseOptionalTestArgv(raw string) ([]string, error) {
	if raw == "" {
		return nil, nil
	}
	if strings.ContainsAny(raw, forbiddenTestMetachar) {
		return nil, refusef("invalid --test command: shell metacharacters are forbidden")
	}
	var argv []string
	for i := 0; i < len(raw); {
		for i < len(raw) && (raw[i] == ' ' || raw[i] == '\t') {
			i++
		}
		if i >= len(raw) {
			break
		}
		tok, next, err := scanSafeTestToken(raw, i)
		if err != nil {
			return nil, err
		}
		if tok == "" {
			return nil, refusef("invalid --test command: empty argument token")
		}
		argv = append(argv, tok)
		i = next
	}
	if len(argv) == 0 {
		return nil, refusef("invalid --test command: empty command")
	}
	return argv, nil
}

func scanSafeTestToken(raw string, start int) (string, int, error) {
	var b strings.Builder
	quote := byte(0)
	i := start
	for i < len(raw) {
		nextQuote, step, done, err := consumeSafeTestByte(raw, i, quote, &b)
		if err != nil {
			return "", 0, err
		}
		if done {
			break
		}
		quote = nextQuote
		i += step
	}
	if quote != 0 {
		return "", 0, refusef("invalid --test command: unterminated quote")
	}
	return b.String(), i, nil
}

func consumeSafeTestByte(raw string, i int, quote byte, b *strings.Builder) (byte, int, bool, error) {
	ch := raw[i]
	if quote == 0 && (ch == ' ' || ch == '\t') {
		return 0, 0, true, nil
	}
	if quote == 0 && (ch == '\'' || ch == '"') {
		return ch, 1, false, nil
	}
	if quote != 0 && ch == quote {
		return 0, 1, false, nil
	}
	if ch == '\\' && quote != '\'' {
		if i+1 >= len(raw) {
			return 0, 0, false, refusef("invalid --test command: trailing backslash")
		}
		b.WriteByte(raw[i+1])
		return quote, 2, false, nil
	}
	b.WriteByte(ch)
	return quote, 1, false, nil
}
