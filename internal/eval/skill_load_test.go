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

func pbBytes(fieldNum byte, data []byte) []byte {
	var out []byte
	out = append(out, (fieldNum<<3)|2)
	n := len(data)
	for n >= 0x80 {
		out = append(out, byte(n)|0x80)
		n >>= 7
	}
	out = append(out, byte(n))
	return append(out, data...)
}

func agyProtoToolRecord(tool, argsJSON string) string {
	return string(pbBytes(4, append(pbBytes(2, []byte(tool)), pbBytes(3, []byte(argsJSON))...)))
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
			name: "Path in main session containing subagents marker via read_file JSON",
			files: map[string]string{
				"main.db": "SQLite format 3\x00<subagents>\n{\"name\":\"read_file\",\"args\":{\"Path\":\"/repo/.agents/skills/fyr-auto/SKILL.md\"}}\x00",
			},
			skills: []string{"fyr-auto"},
			want:   []string{"fyr-auto"},
		},
		{
			name: "AbsolutePath with spaces around colon via view_file JSON",
			files: map[string]string{
				"sub.db": "SQLite format 3\x00{\"name\" : \"view_file\" , \"arguments\" : {\"AbsolutePath\" : \"/home/u/.agents/skills/golang/SKILL.md\"}}\x00",
			},
			skills: []string{"golang"},
			want:   []string{"golang"},
		},
		{
			name: "file_path with backslash before skills via read_file JSON",
			files: map[string]string{
				"win.db": "SQLite format 3\x00{\"tool\":\"read_file\",\"input\":{\"file_path\":\"C:\\repo\\.agents\\skills/fyr-review/SKILL.md\"}}\x00",
			},
			skills: []string{"fyr-review"},
			want:   []string{"fyr-review"},
		},
		{
			name: "reversed JSON key order with args before name",
			files: map[string]string{
				"rev.db": "SQLite format 3\x00{\"args\":{\"StartLine\":1,\"Path\":\"/repo/skills/golang/SKILL.md\"},\"name\":\"read_file\"}\x00",
			},
			skills: []string{"golang"},
			want:   []string{"golang"},
		},
		{
			name: "earlier sibling string containing opening brace before read_file args",
			files: map[string]string{
				"brace.db": "SQLite format 3\x00{\"note\":\"see {ctx}\",\"name\":\"read_file\",\"args\":{\"Path\":\"/repo/skills/golang/SKILL.md\"}}\x00",
			},
			skills: []string{"golang"},
			want:   []string{"golang"},
		},
		{
			name: "earlier sibling string ending in brace or key containing brace before read_file args",
			files: map[string]string{
				"brace2.db": "SQLite format 3\x00{\"a{\":\"{\",\"name\":\"read_file\",\"args\":{\"Path\":\"/repo/skills/golang/SKILL.md\"}}\x00",
			},
			skills: []string{"golang"},
			want:   []string{"golang"},
		},
		{
			name: "protobuf step metadata read_file and view_file",
			files: map[string]string{
				"proto.db": "SQLite format 3\x00" +
					agyProtoToolRecord("read_file", `{"Path":"/repo/skills/golang/SKILL.md","StartLine":1,"EndLine":50}`) +
					"\x00" +
					agyProtoToolRecord("view_file", `{"AbsolutePath":"/home/u/.gemini/config/skills/fyr-auto/SKILL.md"}`) +
					"\x00",
			},
			skills: []string{"golang", "fyr-auto"},
			want:   []string{"fyr-auto", "golang"},
		},
		{
			name: "multi-skill any-match when only one loaded",
			files: map[string]string{
				"main.db": "SQLite format 3\x00{\"name\":\"read_file\",\"args\":{\"Path\":\"/repo/skills/golang/SKILL.md\"}}\x00",
			},
			skills: []string{"fyr-auto", "golang"},
			want:   []string{"golang"},
		},
		{
			name: "multi-skill across multiple DBs sorted and deduplicated",
			files: map[string]string{
				"a.db": "SQLite format 3\x00{\"name\":\"read_file\",\"args\":{\"Path\":\"/repo/skills/golang/SKILL.md\"}}\x00",
				"b.db": "SQLite format 3\x00{\"name\":\"view_file\",\"args\":{\"AbsolutePath\":\"/repo/skills/fyr-auto/SKILL.md\"}}\x00",
			},
			skills: []string{"golang", "fyr-auto", "golang"},
			want:   []string{"fyr-auto", "golang"},
		},
		{
			name: "pretty-printed functionCall wrapper and Gemini model envelope",
			files: map[string]string{
				"gemini.db": "SQLite format 3\x00{\"role\":\"model\",\"parts\":[{\"functionCall\": {\"name\": \"read_file\", \"args\": {\"Path\": \"/repo/skills/golang/SKILL.md\"}}}]}\x00",
			},
			skills: []string{"golang"},
			want:   []string{"golang"},
		},
		{
			name: "SQLite adjacent text column directly before JSON tool object",
			files: map[string]string{
				"sqlite.db": "SQLite format 3\x00tool_call{\"name\":\"read_file\",\"args\":{\"Path\":\"/repo/skills/golang/SKILL.md\"}}\x00",
			},
			skills: []string{"golang"},
			want:   []string{"golang"},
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
		`{"name":"read_file","args":{"Path":"/x/other.go","Content":"see /x/skills/foo/SKILL.md"}}`,
		`{"name":"read_file","args":{"Path":"/x/skills/foo-extra/SKILL.md"}}`,
		`{"name":"read_file","args":{"Path":"/x/skills/foo/other.md"}}`,
		`{"name":"read_file","args":{"Path":"/x/my-skills/foo/SKILL.md"}}`,
	}, "\n"), 0o600)
	put(t, filepath.Join(conv, "main.db-wal"), `{"name":"read_file","args":{"Path":"/x/skills/foo/SKILL.md"}}`, 0o600)
	put(t, filepath.Join(conv, "main.db-shm"), `{"name":"read_file","args":{"Path":"/x/skills/foo/SKILL.md"}}`, 0o600)
	put(t, filepath.Join(conv, "notes.txt"), `{"name":"read_file","args":{"Path":"/x/skills/foo/SKILL.md"}}`, 0o600)

	got, notes := CheckSkillLoaded(sb, []string{"foo"})
	if len(got) != 0 || len(notes) != 0 {
		t.Errorf("negative fixtures matched: got=%v notes=%v", got, notes)
	}

	// Context-requiring negative cases: bare Path, prompt text, assistant prose,
	// non-read tools, and adjacent separate records must NOT attribute skill_loaded.
	falsePositiveFixtures := []struct {
		name string
		body string
	}{
		{
			name: "bare Path object without tool call context",
			body: "SQLite format 3\x00{\"Path\":\"/x/skills/foo/SKILL.md\"}\x00",
		},
		{
			name: "prompt text mentioning read_file and raw Path JSON snippet",
			body: "SQLite format 3\x00User prompt: call read_file with {\"Path\":\"/x/skills/foo/SKILL.md\"}\x00",
		},
		{
			name: "prompt JSON message with escaped Path snippet",
			body: `SQLite format 3` + "\x00" + `{"role":"user","text":"Invoke read_file {\"Path\":\"/x/skills/foo/SKILL.md\"}"}` + "\x00",
		},
		{
			name: "assistant prose quoting view_file and file_path snippet",
			body: "SQLite format 3\x00Assistant prose: you could run view_file {\"file_path\":\"/x/skills/foo/SKILL.md\"} later\x00",
		},
		{
			name: "assistant JSON prose with escaped read_file tool snippet",
			body: `SQLite format 3` + "\x00" + `{"role":"assistant","content":"Example: {\"name\":\"read_file\",\"args\":{\"Path\":\"/x/skills/foo/SKILL.md\"}}"}` + "\x00",
		},
		{
			name: "non-read write_file tool payload JSON",
			body: "SQLite format 3\x00{\"name\":\"write_file\",\"args\":{\"Path\":\"/x/skills/foo/SKILL.md\",\"Content\":\"read_file\"}}\x00",
		},
		{
			name: "non-read tool whose args carry a decoy name=read_file key",
			body: "SQLite format 3\x00{\"name\":\"write_file\",\"args\":{\"name\":\"read_file\",\"Path\":\"/x/skills/foo/SKILL.md\"}}\x00",
		},
		{
			name: "non-read edit_file tool payload JSON",
			body: "SQLite format 3\x00{\"name\":\"edit_file\",\"args\":{\"file_path\":\"/x/skills/foo/SKILL.md\",\"Target\":\"a\",\"Replacement\":\"b\"}}\x00",
		},
		{
			name: "non-read run_command payload quoting Path JSON",
			body: `SQLite format 3` + "\x00" + `{"name":"run_command","args":{"CommandLine":"echo '{\"Path\":\"/x/skills/foo/SKILL.md\"}'"}}` + "\x00",
		},
		{
			name: "non-read protobuf write_file step",
			body: "SQLite format 3\x00" + agyProtoToolRecord("write_file", `{"Path":"/x/skills/foo/SKILL.md"}`) + "\x00",
		},
		{
			name: "separate read_file record adjacent to edit_file record",
			body: "SQLite format 3\x00{\"name\":\"read_file\",\"args\":{\"Path\":\"/x/other.go\"}}\n{\"name\":\"edit_file\",\"args\":{\"Path\":\"/x/skills/foo/SKILL.md\"}}\x00",
		},
		{
			name: "separate protobuf read_file adjacent to bare Path",
			body: "SQLite format 3\x00" + agyProtoToolRecord("read_file", `{"Path":"/x/other.go"}`) + "\x00{\"Path\":\"/x/skills/foo/SKILL.md\"}\x00",
		},
		{
			name: "nested read_file object inside non-read write_file args",
			body: `SQLite format 3` + "\x00" + `{"name":"write_file","args":{"content":{"name":"read_file","args":{"Path":"/x/skills/foo/SKILL.md"}}}}` + "\x00",
		},
		{
			name: "nested flat read_file object inside non-read edit_file args",
			body: `SQLite format 3` + "\x00" + `{"name":"edit_file","args":{"payload":{"name":"read_file","Path":"/x/skills/foo/SKILL.md"}}}` + "\x00",
		},
		{
			name: "conflicting top-level non-read name and read tool keys",
			body: `SQLite format 3` + "\x00" + `{"name":"write_file","tool":"read_file","args":{"Path":"/x/skills/foo/SKILL.md"}}` + "\x00",
		},
		{
			name: "conflicting top-level read name followed by non-read tool key",
			body: `SQLite format 3` + "\x00" + `{"name":"read_file","tool":"write_file","args":{"Path":"/x/skills/foo/SKILL.md"}}` + "\x00",
		},
		{
			name: "user chat message envelope carrying nested read_file object",
			body: `SQLite format 3` + "\x00" + `{"role":"user","example":{"name":"read_file","args":{"Path":"/x/skills/foo/SKILL.md"}}}` + "\x00",
		},
		{
			name: "same object carrying role and name=read_file",
			body: `SQLite format 3` + "\x00" + `{"role":"user","name":"read_file","args":{"Path":"/x/skills/foo/SKILL.md"}}` + "\x00",
		},
		{
			name: "inline prose prefix before literal read_file JSON snippet",
			body: "SQLite format 3\x00User prompt: {\"name\":\"read_file\",\"args\":{\"Path\":\"/x/skills/foo/SKILL.md\"}}\x00",
		},
		{
			name: "inline prose word before literal read_file JSON snippet",
			body: "SQLite format 3\x00call read_file with {\"name\":\"read_file\",\"args\":{\"Path\":\"/x/skills/foo/SKILL.md\"}}\x00",
		},
		{
			name: "backtick-quoted literal read_file JSON snippet",
			body: "SQLite format 3\x00`{\"name\":\"read_file\",\"args\":{\"Path\":\"/x/skills/foo/SKILL.md\"}}`\x00",
		},
		{
			name: "single-quoted literal read_file JSON snippet",
			body: "SQLite format 3\x00'{\"name\":\"read_file\",\"args\":{\"Path\":\"/x/skills/foo/SKILL.md\"}}'\x00",
		},
		{
			name: "outer JSON object beyond maxSkillRecordWindow 4096-byte bound",
			body: "SQLite format 3\x00{\"name\":\"read_file\",\"pad\":\"" + strings.Repeat("x", maxSkillRecordWindow+64) + "\",\"args\":{\"Path\":\"/x/skills/foo/SKILL.md\"}}\x00",
		},
	}
	for _, tc := range falsePositiveFixtures {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sbFP := t.TempDir()
			put(t, filepath.Join(sbFP, ".gemini", "antigravity-cli", "conversations", "main.db"), tc.body, 0o600)
			if gotFP, notesFP := CheckSkillLoaded(sbFP, []string{"foo"}); len(gotFP) != 0 || len(notesFP) != 0 {
				t.Errorf("false positive for %s: got=%v notes=%v", tc.name, gotFP, notesFP)
			}
		})
	}

	gotBad, notesBad := CheckSkillLoaded(sb, []string{"../evil"})
	if len(gotBad) != 0 || len(notesBad) != 1 || !strings.Contains(notesBad[0], "invalid skill slug") {
		t.Errorf("invalid slug directly: got=%v notes=%v, want explicit note", gotBad, notesBad)
	}
}

func TestCheckSkillLoadedOversizedDB(t *testing.T) {
	sb := t.TempDir()
	conv := filepath.Join(sb, ".gemini", "antigravity-cli", "conversations")
	put(t, filepath.Join(conv, "big.db"), "SQLite format 3\x00{\"name\":\"read_file\",\"args\":{\"Path\":\"/x/skills/foo/SKILL.md\"}}", 0o600)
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
	put(t, target, `{"name":"read_file","args":{"Path":"/x/skills/foo/SKILL.md"}}`, 0o600)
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
		put(t, locked, `{"name":"read_file","args":{"Path":"/x/skills/foo/SKILL.md"}}`, 0o000)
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
		put(t, filepath.Join(realConv, "main.db"), `{"name":"read_file","args":{"Path":"/x/skills/foo/SKILL.md"}}`, 0o600)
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
		put(t, filepath.Join(outside, "antigravity-cli", "conversations", "main.db"), `{"name":"read_file","args":{"Path":"/x/skills/foo/SKILL.md"}}`, 0o600)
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

func TestEnclosingJSONObjectBudgetAndKeyStart(t *testing.T) {
	t.Parallel()

	t.Run("crafted repeated object prefixes stay within per-call budget", func(t *testing.T) {
		t.Parallel()
		prefix := strings.Repeat(`{"a":`, 800)
		payload := []byte(prefix + `{"Path":"/x/skills/foo/SKILL.md"`)
		matchStart := strings.Index(string(payload), `"Path"`)
		budget := maxSkillDBScanSteps
		_, _, ok := enclosingJSONObject(payload, matchStart, len(payload), &budget)
		if ok {
			t.Fatal("enclosingJSONObject matched unclosed crafted object")
		}
		spent := maxSkillDBScanSteps - budget
		if spent <= 0 || spent > maxSkillObjectScanSteps {
			t.Fatalf("enclosingJSONObject spent %d steps, want in (0, %d]", spent, maxSkillObjectScanSteps)
		}
	})

	t.Run("zero budget fails closed immediately", func(t *testing.T) {
		t.Parallel()
		payload := []byte(`{"name":"read_file","args":{"Path":"/x/skills/foo/SKILL.md"}}`)
		matchStart := strings.Index(string(payload), `"Path"`)
		budget := 0
		if _, _, ok := enclosingJSONObject(payload, matchStart, len(payload)-2, &budget); ok {
			t.Fatal("enclosingJSONObject succeeded with zero budget")
		}
		if budget != 0 {
			t.Fatalf("budget mutated from 0 to %d", budget)
		}
	})

	t.Run("hasJSONObjectKeyStart handles valid and unclosed keys", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			raw  string
			want bool
		}{
			{`{"key":1}`, true},
			{"{ \t\n \"k\\\"v\" : 1}", true},
			{`{"unclosed`, false},
			{`{"no_colon"}`, false},
			{`{123:4}`, false},
			{`{`, false},
		}
		for _, tc := range cases {
			got, steps := hasJSONObjectKeyStart([]byte(tc.raw), 0, len(tc.raw))
			if got != tc.want {
				t.Errorf("hasJSONObjectKeyStart(%q) = %v, want %v", tc.raw, got, tc.want)
			}
			if steps < 0 || steps > len(tc.raw) {
				t.Errorf("hasJSONObjectKeyStart(%q) steps = %d, out of [0,%d]", tc.raw, steps, len(tc.raw))
			}
		}
	})

	t.Run("crafted DB with many unclosed prefixes respects DB scan budget", func(t *testing.T) {
		t.Parallel()
		sb := t.TempDir()
		chunk := strings.Repeat(`{"a":`, 400) + `{"Path":"/x/skills/foo/SKILL.md"` + "\x00"
		put(t, filepath.Join(sb, ".gemini", "antigravity-cli", "conversations", "crafted.db"), "SQLite format 3\x00"+strings.Repeat(chunk, 80), 0o600)
		got, notes := CheckSkillLoaded(sb, []string{"foo"})
		if len(got) != 0 || len(notes) != 0 {
			t.Errorf("crafted DB got=%v notes=%v, want empty", got, notes)
		}
	})

	t.Run("per-matcher budget prevents starvation of later skills", func(t *testing.T) {
		t.Parallel()
		sb := t.TempDir()
		noise := strings.Repeat(`{"a":`+strings.Repeat(`{"b":`, 50)+`"skills/alpha/SKILL.md"`, 80)
		valid := `{"name":"read_file","args":{"Path":"/x/skills/beta/SKILL.md"}}`
		put(t, filepath.Join(sb, ".gemini", "antigravity-cli", "conversations", "starve.db"), "SQLite format 3\x00"+noise+"\x00"+valid, 0o600)
		got, notes := CheckSkillLoaded(sb, []string{"alpha", "beta"})
		if len(notes) != 0 {
			t.Errorf("unexpected notes: %v", notes)
		}
		if len(got) != 1 || got[0] != "beta" {
			t.Errorf("got=%v, want [beta] (earlier matcher noise must not starve beta)", got)
		}
	})
}

func TestEnclosingJSONObjectExactBudgetBoundaryOnBrace(t *testing.T) {
	t.Parallel()

	t.Run("explicit budget landing on brace never overshoots", func(t *testing.T) {
		t.Parallel()
		payload := []byte(`{"k":1234"Path"}`)
		innerStart := strings.Index(string(payload), `"Path"`)
		objBudget := innerStart // pos==0 ('{') is reached at used==objBudget
		budget := objBudget
		if _, _, ok := enclosingJSONObject(payload, innerStart, innerStart+len(`"Path"`), &budget); ok {
			t.Fatal("enclosingJSONObject matched when budget exhausted on opening brace")
		}
		spent := objBudget - budget
		if spent > objBudget || budget < 0 {
			t.Fatalf("enclosingJSONObject spent %d steps (remaining budget=%d), want spent <= %d", spent, budget, objBudget)
		}
	})

	t.Run("maxSkillObjectScanSteps boundary landing on brace never overshoots", func(t *testing.T) {
		t.Parallel()
		// Three unclosed {"a": prefixes + 4096-byte tail spend 12363 steps; 4020 'x' bytes + '{' hit 16384 exactly.
		payload := []byte("{" + strings.Repeat("x", 4020) + strings.Repeat(`{"a":`, 3) + `"Path"` + strings.Repeat("x", maxSkillRecordWindow))
		innerStart := strings.Index(string(payload), `"Path"`)
		budget := maxSkillDBScanSteps
		if _, _, ok := enclosingJSONObject(payload, innerStart, innerStart+len(`"Path"`), &budget); ok {
			t.Fatal("enclosingJSONObject matched unclosed boundary payload")
		}
		spent := maxSkillDBScanSteps - budget
		if spent != maxSkillObjectScanSteps {
			t.Fatalf("enclosingJSONObject spent %d steps, want exact cap %d", spent, maxSkillObjectScanSteps)
		}
	})

	t.Run("hasJSONObjectKeyStart empty slice after pos spends zero steps", func(t *testing.T) {
		t.Parallel()
		for _, limit := range []int{0, 1} {
			ok, steps := hasJSONObjectKeyStart([]byte("{"), 0, limit)
			if ok || steps != 0 {
				t.Errorf("hasJSONObjectKeyStart('{', 0, %d) = (%v, %d), want (false, 0)", limit, ok, steps)
			}
		}
	})

	t.Run("sufficient budget still matches valid enclosing object", func(t *testing.T) {
		t.Parallel()
		payload := []byte(`{"Path":"/x/skills/foo/SKILL.md"}`)
		innerStart := strings.Index(string(payload), `"Path"`)
		budget := maxSkillObjectScanSteps
		start, end, ok := enclosingJSONObject(payload, innerStart, len(payload)-1, &budget)
		if !ok || start != 0 || end != len(payload)-1 {
			t.Fatalf("enclosingJSONObject valid object = (%d, %d, %v), want (0, %d, true)", start, end, ok, len(payload)-1)
		}
		if spent := maxSkillObjectScanSteps - budget; spent <= 0 || spent > maxSkillObjectScanSteps {
			t.Fatalf("valid object spent %d steps, want in (0, %d]", spent, maxSkillObjectScanSteps)
		}
	})
}
