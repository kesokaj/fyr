package trail

import "testing"

func TestNormalizeProposalFilePath(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		in   string
		want string
	}{
		{"empty", "", ""},
		{"whitespace_only", "  \t\r\n ", ""},
		{"quotes_and_backticks_only", "`'\"  \"'`", ""},
		{"single_backticked", "`skills/golang/SKILL.md`", "skills/golang/skill.md"},
		{"backslashes_and_slashes", "  .\\Skills//Golang///SKILL.md/  ", "skills/golang/skill.md"},
		{"leading_dot_slash_chain", "././rules/./Go-Review.md/", "rules/go-review.md"},
		{"multi_comma_sorted_deduped", "'workflows/z.py', \"./WORKFLOWS/a.py/\", `workflows\\z.py/`", "workflows/a.py,workflows/z.py"},
		{"wrapped_comma_list", "\"skills/b.md, skills/a.md\"", "skills/a.md,skills/b.md"},
		{"drops_all_generic_roots", " , . , ./ , '/' , skills , ./skills/ , RULES , workflows/ , agents , commands ", ""},
		{"drops_generic_keeps_concrete", "skills, ./rules/go-review.md, agents/, .", "rules/go-review.md"},
		{"keeps_subpath_of_generic_root", "skills/golang/", "skills/golang"},
		{"rejects_parent_traversal", "../etc/passwd", ""},
		{"rejects_nested_parent_traversal", "skills/../../x", ""},
		{"rejects_collapsing_parent_traversal", "skills/../x", ""},
		{"rejects_dotdot_only", "..", ""},
		{"rejects_unix_absolute", "/etc/passwd", ""},
		{"rejects_backslash_absolute", `\etc\passwd`, ""},
		{"rejects_windows_drive_path", `C:\foo\bar`, ""},
		{"rejects_windows_drive_only_and_dot_slash_drive", "c:, c:/foo/bar, ./c:/foo/bar", ""},
		{"mixed_traversal_and_valid", "../bad, skills/golang/SKILL.md", "skills/golang/skill.md"},
		{"keeps_double_dot_inside_filename", "docs/v1..v2.md", "docs/v1..v2.md"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := NormalizeProposalFilePath(tc.in); got != tc.want {
				t.Errorf("NormalizeProposalFilePath(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}
