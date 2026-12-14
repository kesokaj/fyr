package eval

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
)

func TestValidateSkillSlug(t *testing.T) {
	t.Parallel()
	good := []string{"a", "0", "fyr-auto", "docs-ste100-80", "a0-b1", "skill-1-2"}
	for _, s := range good {
		if !ValidateSkillSlug(s) {
			t.Errorf("ValidateSkillSlug(%q) = false, want true", s)
		}
	}
	bad := []string{"", "-a", "Fyr-auto", "a_b", "a.b", "a/b", "../a", "a b", "a,b", "a\nb"}
	for _, s := range bad {
		if ValidateSkillSlug(s) {
			t.Errorf("ValidateSkillSlug(%q) = true, want false", s)
		}
	}
}

func TestParseExpectSkills(t *testing.T) {
	t.Parallel()
	cases := []struct {
		raw  string
		want []string
	}{
		{"fyr-auto", []string{"fyr-auto"}},
		{" fyr-auto , golang ", []string{"fyr-auto", "golang"}},
		{"golang, fyr-auto, golang", []string{"golang", "fyr-auto"}},
		{"a,b,c,a", []string{"a", "b", "c"}},
	}
	for _, tc := range cases {
		got, err := ParseExpectSkills(tc.raw)
		if err != nil {
			t.Errorf("ParseExpectSkills(%q) error = %v", tc.raw, err)
			continue
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("ParseExpectSkills(%q) = %v, want %v", tc.raw, got, tc.want)
		}
	}
	bad := []string{"", "   ", ",", "a,,b", "a, ,b", "a,", ",a", "Fyr", "a_b", "../a", "a/b"}
	for _, raw := range bad {
		if got, err := ParseExpectSkills(raw); err == nil {
			t.Errorf("ParseExpectSkills(%q) = %v, nil; want error", raw, got)
		}
	}
}

func TestCheckSkillLoadedStructuredToolKeys(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		files  map[string]string
		skills []string
		want   []string
	}{
		{
			name: "Path in main session containing subagents marker",
			files: map[string]string{
				"main.db": "SQLite format 3\x00<subagents>\n{\"Path\":\"/repo/.agents/skills/fyr-auto/SKILL.md\"}\x00",
			},
			skills: []string{"fyr-auto"},
			want:   []string{"fyr-auto"},
		},
		{
			name: "AbsolutePath with spaces around colon",
			files: map[string]string{
				"sub.db": "SQLite format 3\x00{\"AbsolutePath\" : \"/home/u/.agents/skills/golang/SKILL.md\"}\x00",
			},
			skills: []string{"golang"},
			want:   []string{"golang"},
		},
		{
			name: "file_path with backslash before skills",
			files: map[string]string{
				"win.db": "SQLite format 3\x00{\"file_path\":\"C:\\repo\\.agents\\skills/fyr-review/SKILL.md\"}\x00",
			},
			skills: []string{"fyr-review"},
			want:   []string{"fyr-review"},
		},
		{
			name: "multi-skill any-match when only one loaded",
			files: map[string]string{
				"main.db": "SQLite format 3\x00{\"Path\":\"/repo/skills/golang/SKILL.md\"}\x00",
			},
			skills: []string{"fyr-auto", "golang"},
			want:   []string{"golang"},
		},
		{
			name: "multi-skill across multiple DBs sorted and deduplicated",
			files: map[string]string{
				"a.db": "SQLite format 3\x00{\"Path\":\"/repo/skills/golang/SKILL.md\"}\x00",
				"b.db": "SQLite format 3\x00{\"AbsolutePath\":\"/repo/skills/fyr-auto/SKILL.md\"}\x00",
			},
			skills: []string{"golang", "fyr-auto", "golang"},
			want:   []string{"fyr-auto", "golang"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sb := t.TempDir()
			conv := filepath.Join(sb, ".gemini", "antigravity-cli", "conversations")
			for name, body := range tc.files {
				put(t, filepath.Join(conv, name), body, 0o600)
			}
			got, notes := CheckSkillLoaded(sb, tc.skills)
			if len(notes) != 0 {
				t.Errorf("unexpected notes: %v", notes)
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("CheckSkillLoaded = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestCheckSkillLoadedNegativeCases(t *testing.T) {
	t.Parallel()
	t.Run("no conversations dir or empty skills", func(t *testing.T) {
		t.Parallel()
		sb := t.TempDir()
		if got, notes := CheckSkillLoaded(sb, []string{"foo"}); len(got) != 0 || len(notes) != 0 {
			t.Errorf("missing conv dir: got %v, notes %v; want empty", got, notes)
		}
		if got, notes := CheckSkillLoaded(sb, nil); len(got) != 0 || len(notes) != 0 {
			t.Errorf("empty skills: got %v, notes %v; want empty", got, notes)
		}
	})

	sb := t.TempDir()
	conv := filepath.Join(sb, ".gemini", "antigravity-cli", "conversations")
	put(t, filepath.Join(conv, "main.db"), strings.Join([]string{
		"SQLite format 3\x00<subagents>",
		"- foo (/x/skills/foo/SKILL.md): desc",
		"User prompt: please read /x/skills/foo/SKILL.md now",
		`{"Path":"/x/other.go","Content":"see /x/skills/foo/SKILL.md"}`,
		`{"Path":"/x/skills/foo-extra/SKILL.md"}`,
		`{"Path":"/x/skills/foo/other.md"}`,
		`{"Path":"/x/my-skills/foo/SKILL.md"}`,
	}, "\n"), 0o600)
	put(t, filepath.Join(conv, "main.db-wal"), `{"Path":"/x/skills/foo/SKILL.md"}`, 0o600)
	put(t, filepath.Join(conv, "main.db-shm"), `{"Path":"/x/skills/foo/SKILL.md"}`, 0o600)
	put(t, filepath.Join(conv, "notes.txt"), `{"Path":"/x/skills/foo/SKILL.md"}`, 0o600)

	got, notes := CheckSkillLoaded(sb, []string{"foo"})
	if len(got) != 0 || len(notes) != 0 {
		t.Errorf("negative fixtures matched: got=%v notes=%v", got, notes)
	}

	gotBad, notesBad := CheckSkillLoaded(sb, []string{"../evil"})
	if len(gotBad) != 0 || len(notesBad) != 1 || !strings.Contains(notesBad[0], "invalid skill slug") {
		t.Errorf("invalid slug directly: got=%v notes=%v, want explicit note", gotBad, notesBad)
	}
}

func TestCheckSkillLoadedOversizedDB(t *testing.T) {
	sb := t.TempDir()
	conv := filepath.Join(sb, ".gemini", "antigravity-cli", "conversations")
	put(t, filepath.Join(conv, "big.db"), `SQLite format 3\x00{"Path":"/x/skills/foo/SKILL.md"}`, 0o600)
	orig := maxScan
	maxScan = 8
	t.Cleanup(func() { maxScan = orig })

	got, notes := CheckSkillLoaded(sb, []string{"foo"})
	if len(got) != 0 {
		t.Errorf("oversized db was treated as loaded: %v", got)
	}
	if len(notes) != 1 || !strings.Contains(notes[0], "big.db") || !strings.Contains(notes[0], "not read") {
		t.Errorf("notes = %q, want one naming big.db and not read", notes)
	}
}

func TestCheckSkillLoadedSymlinkUnreadableAndNonRegularDBs(t *testing.T) {
	t.Parallel()
	sb := t.TempDir()
	conv := filepath.Join(sb, ".gemini", "antigravity-cli", "conversations")
	target := filepath.Join(t.TempDir(), "real.db")
	put(t, target, `{"Path":"/x/skills/foo/SKILL.md"}`, 0o600)
	if err := os.MkdirAll(conv, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(conv, "link.db")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(t.TempDir(), "missing.db"), filepath.Join(conv, "dangling.db")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(conv, "dir.db"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(conv, "fifo.db"), 0o600); err != nil {
		t.Fatal(err)
	}

	got, notes := CheckSkillLoaded(sb, []string{"foo"})
	if len(got) != 0 {
		t.Errorf("non-regular/symlink dbs matched: %v", got)
	}
	joined := strings.Join(notes, "\n")
	for _, want := range []string{"link.db", "dangling.db", "dir.db", "fifo.db", "symlink", "not read"} {
		if !strings.Contains(joined, want) {
			t.Errorf("notes %q missing %q", joined, want)
		}
	}

	t.Run("unreadable db", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root ignores chmod 000")
		}
		sb2 := t.TempDir()
		locked := filepath.Join(sb2, ".gemini", "antigravity-cli", "conversations", "locked.db")
		put(t, locked, `{"Path":"/x/skills/foo/SKILL.md"}`, 0o000)
		t.Cleanup(func() { _ = os.Chmod(locked, 0o600) })

		got2, notes2 := CheckSkillLoaded(sb2, []string{"foo"})
		if len(got2) != 0 {
			t.Errorf("unreadable db matched: %v", got2)
		}
		if len(notes2) != 1 || !strings.Contains(notes2[0], "locked.db") || !strings.Contains(notes2[0], "not read") {
			t.Errorf("notes2 = %q, want locked.db and not read", notes2)
		}
	})

	t.Run("symlink conversations dir", func(t *testing.T) {
		sb3 := t.TempDir()
		realConv := t.TempDir()
		put(t, filepath.Join(realConv, "main.db"), `{"Path":"/x/skills/foo/SKILL.md"}`, 0o600)
		cliDir := filepath.Join(sb3, ".gemini", "antigravity-cli")
		if err := os.MkdirAll(cliDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(realConv, filepath.Join(cliDir, "conversations")); err != nil {
			t.Fatal(err)
		}
		got3, notes3 := CheckSkillLoaded(sb3, []string{"foo"})
		if len(got3) != 0 {
			t.Errorf("symlink conversations dir matched: %v", got3)
		}
		if len(notes3) != 1 || !strings.Contains(notes3[0], "symlink") || !strings.Contains(notes3[0], "not read") {
			t.Errorf("notes3 = %q, want symlink and not read", notes3)
		}
	})

	t.Run("symlink dot-gemini dir outside sandbox", func(t *testing.T) {
		sb4 := t.TempDir()
		outside := t.TempDir()
		put(t, filepath.Join(outside, "antigravity-cli", "conversations", "main.db"), `{"Path":"/x/skills/foo/SKILL.md"}`, 0o600)
		if err := os.Symlink(outside, filepath.Join(sb4, ".gemini")); err != nil {
			t.Fatal(err)
		}
		got4, notes4 := CheckSkillLoaded(sb4, []string{"foo"})
		if len(got4) != 0 {
			t.Errorf("symlink .gemini dir matched: %v", got4)
		}
		if len(notes4) != 1 || !strings.Contains(notes4[0], "symlink") || !strings.Contains(notes4[0], "not read") {
			t.Errorf("notes4 = %q, want symlink and not read", notes4)
		}
	})
}
