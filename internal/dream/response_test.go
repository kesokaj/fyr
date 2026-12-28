package dream

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/kesokaj/fyr/internal/redact"
)

func TestParseEmptyObjectAndMalformedPayloads(t *testing.T) {
	t.Parallel()

	t.Run("sole empty object passes", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name string
			out  string
		}{
			{"bare", `{}`},
			{"whitespace", "  \n\t { \n } \r\n "},
			{"fenced json", "```json\n{}\n```"},
			{"fenced bare", "```\n{}\n```"},
			{"fenced uppercase crlf", "  ```JSON\r\n  {}  \r\n```  "},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				r, ok := parse(tc.out)
				if !ok {
					t.Fatalf("parse(%q) = false, want true", tc.out)
				}
				if len(r.Proposals) != 0 || len(r.Skills) != 0 || len(r.Ratings) != 0 {
					t.Fatalf("parse(%q) = %+v, want empty response", tc.out, r)
				}
			})
		}
	})

	t.Run("prose empty object with valid payload passes", func(t *testing.T) {
		t.Parallel()
		ratingsJSON, err := json.Marshal(response{
			Ratings: []sessionRating{{
				ConversationID:  "c1",
				OutcomeScore:    4,
				TokenEfficiency: 4,
				PlanAlignment:   "matched",
				SkillAction:     "none",
				Summary:         "ok",
			}},
		})
		if err != nil {
			t.Fatalf("marshal ratings payload: %v", err)
		}
		cases := []struct {
			name      string
			out       string
			proposals int
			skills    int
			ratings   int
		}{
			{
				name:      "proposals payload",
				out:       `Prose mentioning {} before payload: {"proposals":[{"title":"ok","kind":"rule","target":"project","file":"x","text":"body","evidence":"e"}]}`,
				proposals: 1,
			},
			{
				name:   "skills payload",
				out:    `Go struct{} note {"skills":[{"name":"s","description":"d","body":"b"}]}`,
				skills: 1,
			},
			{
				name:    "ratings payload",
				out:     "Empty {} note " + string(ratingsJSON),
				ratings: 1,
			},
			{
				name: "empty proposals array",
				out:  `Prose {} before schema {"proposals":[]}`,
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				r, ok := parse(tc.out)
				if !ok {
					t.Fatalf("parse(%q) = false, want true", tc.out)
				}
				if len(r.Proposals) != tc.proposals || len(r.Skills) != tc.skills || len(r.Ratings) != tc.ratings {
					t.Fatalf("parse(%q) = %+v, want counts (%d,%d,%d)", tc.out, r, tc.proposals, tc.skills, tc.ratings)
				}
			})
		}
	})

	t.Run("incidental empty object or malformed payload fails closed", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name string
			out  string
		}{
			{"prose empty plus truncated proposals", `Note about {} in Go.` + "\n" + `{"proposals":[{"title":"cut off`},
			{"prose empty plus truncated with inner object", `Note {} {"proposals":[{"title":"ok"},{"title":"cut`},
			{"prose empty plus malformed json", `Note {} {"proposals": [bad]}`},
			{"prose empty plus error object", `Note {} {"error":"rate limited"}`},
			{"prose empty plus unknown object", `Note {} {"other":1}`},
			{"prose empty only", `Empty struct {} mentioned in prose without a JSON response.`},
			{"two empty objects", `{} {}`},
			{"empty object with trailing prose", `{} trailing explanation`},
			{"fenced empty plus truncated second block", "```json\n{}\n```\n```json\n{\"proposals\":[{\"title\":\"cut"},
			{"fenced empty plus trailing text", "```json\n{}\n```\ntrailing"},
			{"fenced empty plus second fenced empty", "```json\n{}\n```\n```json\n{}\n```"},
			{"backticks with prose info string", "``` not a json fence\n{}\n```"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				if r, ok := parse(tc.out); ok {
					t.Fatalf("parse(%q) = (%+v, true), want fail closed (false)", tc.out, r)
				}
			})
		}
	})
}

func TestResponseFilesNoSecretPatterns(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"response.go", "response_test.go"} {
		raw, err := os.ReadFile(name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		for i, line := range strings.Split(string(raw), "\n") {
			if needle, ok := redact.FirstNeedle(line); ok {
				t.Errorf("%s:%d matched redact.FirstNeedle (%s)", name, i+1, needle)
			}
		}
	}
}
