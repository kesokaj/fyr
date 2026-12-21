package brain

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/kesokaj/fyr/internal/trail"
)

func TestMemoryPartsAndGlobalScope(t *testing.T) {
	t.Parallel()
	// 1. NormalizeMemoryType covers canonical parts and legacy aliases.
	cases := []struct {
		in   string
		want string
		ok   bool
	}{
		{"semantic", "semantic", true},
		{"procedural", "procedural", true},
		{"episodic", "episodic", true},
		{"user", "semantic", true},
		{"project", "semantic", true},
		{"reference", "semantic", true},
		{"feedback", "procedural", true},
		{"", "", false},
		{"unknown", "", false},
	}
	for _, tc := range cases {
		got, err := NormalizeMemoryType(tc.in)
		if tc.ok && (err != nil || got != tc.want) {
			t.Errorf("NormalizeMemoryType(%q) = (%q, %v), want (%q, nil)", tc.in, got, err, tc.want)
		}
		if !tc.ok && !IsRefusal(err) {
			t.Errorf("NormalizeMemoryType(%q) err = %v, want refusal", tc.in, err)
		}
	}

	// 2. Global memory works outside any git checkout.
	nonGitDir := t.TempDir()
	home := t.TempDir()
	g := Options{Home: home, Dir: nonGitDir, Global: true, Now: func() time.Time { return fixed }}

	idG, err := MemoryAdd(g, MemoryEntry{
		Type:           "procedural",
		Name:           "global-rule",
		Description:    "Always run -race",
		Global:         true,
		EvidenceCount:  2,
		SourceSessions: []string{"s2", "s1"},
	}, strings.NewReader("Use go test -race everywhere."))
	if err != nil {
		t.Fatalf("global MemoryAdd outside git checkout: %v", err)
	}
	if idG != "MEMORY-global-rule" {
		t.Errorf("global ID = %q, want MEMORY-global-rule", idG)
	}

	gShow, err := MemoryShow(g)
	if err != nil {
		t.Fatalf("global MemoryShow: %v", err)
	}
	if !strings.Contains(gShow, "- global-rule (procedural, 1.00) [global] — Always run -race") {
		t.Errorf("global MemoryShow = %q", gShow)
	}

	// Global semantic memory is loaded into project Resume when >= 0.40.
	if _, err := MemoryAdd(g, MemoryEntry{
		Type:        "semantic",
		Name:        "shared-sem",
		Description: "Global semantic fact",
		Global:      true,
	}, strings.NewReader("Global fact.")); err != nil {
		t.Fatal(err)
	}

	// 3. Project scope: Resume loads semantic >= 0.40 (project + global), hides procedural/episodic and < 0.40.
	dir := repo(t)
	o := opts(dir, home)
	if _, err := MemoryAdd(o, MemoryEntry{Type: "semantic", Name: "proj-sem", Description: "Project semantic"}, strings.NewReader("Proj fact.")); err != nil {
		t.Fatal(err)
	}
	if _, err := MemoryAdd(o, MemoryEntry{Type: "episodic", Name: "proj-ep", Description: "Recent episode"}, strings.NewReader("Ep body.")); err != nil {
		t.Fatal(err)
	}
	// Aged derived episodic card (validity 0.80 * 0.35 = 0.28 < 0.40).
	oldOpts := Options{Home: home, Dir: dir, Now: func() time.Time { return fixed.Add(-200 * 24 * time.Hour) }}
	if _, err := MemoryAdd(oldOpts, MemoryEntry{
		Type:        "episodic",
		Name:        "old-derived",
		Description: "Stale derived card",
		Provenance:  "derived",
	}, strings.NewReader("Old body.")); err != nil {
		t.Fatal(err)
	}

	showActive, err := MemoryShow(o)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(showActive, "old-derived") {
		t.Errorf("MemoryShow hid check failed; showed < 0.40 card:\n%s", showActive)
	}
	if !strings.Contains(showActive, "proj-sem (semantic, 1.00)") || !strings.Contains(showActive, "proj-ep (episodic, 1.00)") {
		t.Errorf("MemoryShow missing active cards:\n%s", showActive)
	}

	showAll, err := MemoryShowWithOptions(o, MemoryShowOptions{IncludeLow: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(showAll, "old-derived (episodic, 0.28)") {
		t.Errorf("MemoryShowWithOptions(IncludeLow: true) missing low card:\n%s", showAll)
	}

	rawJSON, err := MemoryShowJSONWithOptions(g, MemoryShowOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var items []MemorySummary
	if err := json.Unmarshal([]byte(rawJSON), &items); err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 || !items[0].Global || items[0].Validity <= 0 {
		t.Errorf("MemoryShowJSONWithOptions(global) = %+v", items)
	}

	res, err := Resume(o)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res, "proj-sem (semantic, 1.00)") || !strings.Contains(res, "shared-sem (semantic, 1.00) [global]") {
		t.Errorf("Resume missing project or global semantic card:\n%s", res)
	}
	if strings.Contains(res, "proj-ep") || strings.Contains(res, "global-rule") || strings.Contains(res, "old-derived") {
		t.Errorf("Resume leaked non-semantic or low-validity card:\n%s", res)
	}

	// 4. MemoryDraftWithOptions: global refuses retire/merge; source_sessions capped at 20 sorted deduplicated.
	if _, err := MemoryDraftWithOptions(g, "retire", "MEMORY-global-rule", "nope", MemoryDraftOptions{}); !IsRefusal(err) {
		t.Errorf("global draft retire: %v, want refusal", err)
	}
	if _, err := MemoryDraftWithOptions(g, "merge", "MEMORY-global-rule", "nope", MemoryDraftOptions{}); !IsRefusal(err) {
		t.Errorf("global draft merge: %v, want refusal", err)
	}
	var many []string
	for i := 25; i >= 1; i-- {
		many = append(many, fmt.Sprintf("sess-%02d", i))
	}
	many = append(many, "sess-01", "sess-05")
	idDraft, err := MemoryDraftWithOptions(o, "add", "draft-many", "Draft summary\n\nBody.", MemoryDraftOptions{
		Type:           "procedural",
		EvidenceCount:  3,
		SourceSessions: many,
	})
	if err != nil {
		t.Fatal(err)
	}
	recs, _, err := Get(o, []string{idDraft})
	if err != nil || len(recs) != 1 {
		t.Fatalf("Get draft: %v", err)
	}
	gotSessions := strings.Split(recs[0].SourceSessions, ",")
	if len(gotSessions) != 20 || gotSessions[0] != "sess-01" || gotSessions[19] != "sess-20" {
		t.Errorf("SourceSessions len=%d first=%q last=%q, want 20 sorted sess-01..sess-20", len(gotSessions), gotSessions[0], gotSessions[len(gotSessions)-1])
	}
	if recs[0].MemoryKind != "procedural" || recs[0].Validity != 0.90 {
		t.Errorf("draft MemoryKind=%q Validity=%.2f, want procedural 0.90", recs[0].MemoryKind, recs[0].Validity)
	}
}

func TestV910MemoryShowLimit(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	dir := repo(t)
	for i, name := range []string{"card-a", "card-b", "card-c"} {
		o := Options{Home: home, Dir: dir, Now: func() time.Time { return fixed.Add(time.Duration(i) * time.Minute) }}
		if _, err := MemoryAdd(o, MemoryEntry{Type: "semantic", Name: name, Description: "desc " + name}, strings.NewReader("body "+name)); err != nil {
			t.Fatal(err)
		}
	}
	o := Options{Home: home, Dir: dir, Now: func() time.Time { return fixed.Add(10 * time.Minute) }}
	text, err := MemoryShowWithOptions(o, MemoryShowOptions{Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	if len(lines) != 2 || !strings.Contains(lines[0], "card-c") || !strings.Contains(lines[1], "card-b") {
		t.Errorf("MemoryShowWithOptions(Limit:2) = %q, want newest 2 (card-c, card-b)", text)
	}
	rawJSON, err := MemoryShowJSONWithOptions(o, MemoryShowOptions{Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	var items []MemorySummary
	if err := json.Unmarshal([]byte(rawJSON), &items); err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 || items[0].Name != "card-c" || items[1].Name != "card-b" {
		t.Errorf("MemoryShowJSONWithOptions(Limit:2) = %+v, want [card-c, card-b]", items)
	}
}

func TestIsValidMemorySlug(t *testing.T) {
	t.Parallel()
	cases := []struct {
		slug string
		want bool
	}{
		{"a", true},
		{"0", true},
		{"good-slug-1", true},
		{strings.Repeat("a", 64), true},
		{"", false},
		{"-leading-hyphen", false},
		{"UpperCase", false},
		{"bad_slug", false},
		{"bad slug", false},
		{"MEMORY-good", false},
		{strings.Repeat("a", 65), false},
		{"good/slash", false},
		{"good\nslug", false},
	}
	for _, tc := range cases {
		if got := IsValidMemorySlug(tc.slug); got != tc.want {
			t.Errorf("IsValidMemorySlug(%q) = %v, want %v", tc.slug, got, tc.want)
		}
	}
}

func TestLoadShowMemoriesContextCancel(t *testing.T) {
	t.Parallel()
	dir := repo(t)
	home := t.TempDir()
	o := opts(dir, home)

	if _, err := MemoryAdd(o, MemoryEntry{
		Type:        "semantic",
		Name:        "ctx-cancel-card",
		Description: "Verify context cancellation",
	}, strings.NewReader("Body text.")); err != nil {
		t.Fatalf("MemoryAdd: %v", err)
	}
	sc, top, err := trail.Roots(dir)
	if err != nil {
		t.Fatalf("trail.Roots: %v", err)
	}
	st, _, err := openStoreReadOnlyBounded(home, HookReadOnlyBusyTimeoutMS)
	if err != nil {
		t.Fatalf("openStoreReadOnlyBounded: %v", err)
	}
	defer st.close()

	// Active context must succeed.
	recs, _, err := loadShowMemories(context.Background(), st.db, sc)
	if err != nil || len(recs) != 1 {
		t.Fatalf("loadShowMemories(active) = (%d recs, %v), want 1 rec and nil err", len(recs), err)
	}
	if got := reprimeBoundedMemoryText(context.Background(), st.db, sc, top, o); !strings.Contains(got, "Verify context cancellation") {
		t.Fatalf("reprimeBoundedMemoryText(active) = %q, want seeded memory", got)
	}

	// Pre-canceled context must fail with context.Canceled and return empty reprime text.
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := loadShowMemories(canceled, st.db, sc); !errors.Is(err, context.Canceled) {
		t.Fatalf("loadShowMemories(canceled) err = %v, want context.Canceled", err)
	}
	if got := reprimeBoundedMemoryText(canceled, st.db, sc, top, o); got != "" {
		t.Fatalf("reprimeBoundedMemoryText(canceled) = %q, want empty", got)
	}
	if _, _, err := ReprimeHookBounded(canceled, o, HookReadOnlyBusyTimeoutMS); !errors.Is(err, context.Canceled) {
		t.Fatalf("ReprimeHookBounded(canceled) err = %v, want context.Canceled", err)
	}
}
