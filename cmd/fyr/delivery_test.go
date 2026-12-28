package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/kesokaj/fyr/internal/brain"
)

const (
	deliverySpecID      = "SPEC-fyr-delivery"
	deliverySpecFixture = "testdata/spec-fyr-delivery.md"
)

// trailRecords returns the records in this repository's .agents/trail.jsonl
// when present on disk; it never reads ambient $HOME brain.db state.
func trailRecords(t *testing.T) []brain.Record {
	t.Helper()
	root := filepath.Join("..", "..")
	recs, ok, err := brain.ReadTrail(root)
	if err != nil {
		t.Fatal(err)
	}
	if !ok {
		t.Skipf("no .agents/trail.jsonl in %s", root)
	}
	return recs
}

// trailSentinel is a dated historical record every store that imported this
// repository's original trail holds (never a low auto-numbered BUG-00N ID,
// which collides once a fresh brain.db records its Nth bug). A store without
// it is one that never imported the historical trail (D1 of
// PLAN-2026-11-02-1806-fyr-speed: a second machine), where a missing record is
// a skip or fixture fallback, not a failure; with it, a missing record still fails.
const trailSentinel = "PLAN-2026-09-03-research-hooks"

// holdsTrail reports whether recs hold the imported trail (trailSentinel).
func holdsTrail(recs []brain.Record) bool {
	for _, r := range recs {
		if r.ID == trailSentinel {
			return true
		}
	}
	return false
}

// trailRecord is the body of the record id in this repository's
// .agents/trail.jsonl when present on disk.
func trailRecord(t *testing.T, id string) string {
	t.Helper()
	recs := trailRecords(t)
	for _, r := range recs {
		if r.ID == id {
			return r.Body
		}
	}
	if !holdsTrail(recs) {
		t.Skipf("record %s: trail in ../.. does not hold %s", id, trailSentinel)
	}
	t.Fatalf("no record %s in ../..", id)
	return ""
}

// loadDeliverySpec loads SPEC-fyr-delivery from root's .agents/trail.jsonl when
// present and containing the record, otherwise falling back to the tracked
// fixture at fixturePath. It never reads ambient $HOME brain.db state.
func loadDeliverySpec(root, fixturePath string) (string, error) {
	recs, ok, err := brain.ReadTrail(root)
	if err != nil {
		return "", err
	}
	if ok {
		for _, r := range recs {
			if r.ID == deliverySpecID {
				return r.Body, nil
			}
		}
	}
	data, err := os.ReadFile(fixturePath)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

func checkDeliverySpecCurrent(t *testing.T, root, fixturePath string) {
	t.Helper()
	data, err := loadDeliverySpec(root, fixturePath)
	if err != nil {
		t.Fatal(err)
	}
	_, para, ok := strings.Cut(data, "\n**Built and shipped**")
	if !ok {
		t.Fatal("SPEC-fyr-delivery has no **Built and shipped** paragraph")
	}
	para, _, _ = strings.Cut(para, "\n\n")
	for name := range allVerbs() {
		if !regexp.MustCompile(`\b` + name + `\b`).MatchString(para) {
			t.Errorf("SPEC-fyr-delivery § Where things stand does not name the verb %q", name)
		}
	}
	// The version to name is the newest of git's tags and any release change
	// records in .agents/trail.jsonl when present on disk. Without tags (a
	// shallow tree with no history), nothing can be compared.
	out, err := exec.Command("git", "-C", root, "tag", "--list", "v*").Output()
	versions := strings.Fields(string(out))
	if err != nil || len(versions) == 0 {
		t.Skipf("no vX.Y.Z tag to compare with (%v)", err)
	}
	trailData, err := os.ReadFile(filepath.Join(root, ".agents", "trail.jsonl"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	newest, found := newestVersion(versions, trailData)
	if !found {
		t.Skip("no vX.Y.Z tag in this clone")
	}
	if !strings.Contains(para, "newest tag "+newest+",") {
		t.Errorf("SPEC-fyr-delivery (or fallback fixture %s) § Where things stand does not say \"newest tag %s\"; preflight updates it before tagging (DEPLOY-remote § Releases)", fixturePath, newest)
	}
}

// The delivery claim's one home (AGENTS.md rule 6), SPEC-fyr-delivery
// § Where things stand, names the newest tag and every verb the binary ships.
// It said v2.4.1 and left out `metrics` while the repository was at v2.6.2
// (project review 2026-10-09, row 3, BUG-167).
func TestDeliverySpecCurrent(t *testing.T) {
	t.Parallel()
	checkDeliverySpecCurrent(t, filepath.Join("..", ".."), filepath.FromSlash(deliverySpecFixture))
}

// TestDeliverySpecCurrentEmptyHOME proves TestDeliverySpecCurrent runs
// deterministically without ambient $HOME brain.db state (IN5, D4).
// It omits t.Parallel() because it calls t.Setenv("HOME", "").
func TestDeliverySpecCurrentEmptyHOME(t *testing.T) {
	t.Setenv("HOME", "")
	checkDeliverySpecCurrent(t, filepath.Join("..", ".."), filepath.FromSlash(deliverySpecFixture))
}

func TestDeliverySpecLoadPrecedence(t *testing.T) {
	t.Parallel()
	fixture := filepath.Join(t.TempDir(), "spec-fyr-delivery.md")
	const fixtureBody = "# Spec — fyr: delivery\n\n**Built and shipped** from fixture\n"
	if err := os.WriteFile(fixture, []byte(fixtureBody), 0o644); err != nil {
		t.Fatal(err)
	}

	t.Run("falls back to tracked fixture when trail absent", func(t *testing.T) {
		t.Parallel()
		got, err := loadDeliverySpec(t.TempDir(), fixture)
		if err != nil {
			t.Fatalf("loadDeliverySpec fallback: %v", err)
		}
		if got != fixtureBody {
			t.Fatalf("got %q, want %q", got, fixtureBody)
		}
	})

	t.Run("trail.jsonl takes precedence when present", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		agentsDir := filepath.Join(root, ".agents")
		if err := os.MkdirAll(agentsDir, 0o755); err != nil {
			t.Fatal(err)
		}
		line := `{"id":"SPEC-fyr-delivery","kind":"spec","status":"current","date":"2026-12-27","updated":"2026-12-27T00:00:00Z","title":"Spec","body":"# Spec\n\n**Built and shipped** from trail\n"}` + "\n"
		if err := os.WriteFile(filepath.Join(agentsDir, "trail.jsonl"), []byte(line), 0o644); err != nil {
			t.Fatal(err)
		}
		got, err := loadDeliverySpec(root, fixture)
		if err != nil {
			t.Fatalf("loadDeliverySpec trail precedence: %v", err)
		}
		if !strings.Contains(got, "from trail") {
			t.Fatalf("got %q, want trail body to take precedence over fixture", got)
		}
	})

	t.Run("trail.jsonl without SPEC-fyr-delivery falls back to fixture", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		agentsDir := filepath.Join(root, ".agents")
		if err := os.MkdirAll(agentsDir, 0o755); err != nil {
			t.Fatal(err)
		}
		line := `{"id":"ADR-001","kind":"adr","status":"accepted","date":"2026-12-27","updated":"2026-12-27T00:00:00Z","title":"ADR","body":"body"}` + "\n"
		if err := os.WriteFile(filepath.Join(agentsDir, "trail.jsonl"), []byte(line), 0o644); err != nil {
			t.Fatal(err)
		}
		got, err := loadDeliverySpec(root, fixture)
		if err != nil {
			t.Fatalf("loadDeliverySpec partial trail fallback: %v", err)
		}
		if got != fixtureBody {
			t.Fatalf("got %q, want %q", got, fixtureBody)
		}
	})

	t.Run("missing fixture fails closed", func(t *testing.T) {
		t.Parallel()
		if _, err := loadDeliverySpec(t.TempDir(), filepath.Join(t.TempDir(), "missing.md")); err == nil {
			t.Fatal("loadDeliverySpec with missing fixture returned nil error, want error")
		}
	})

	t.Run("malformed trail.jsonl fails closed", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		agentsDir := filepath.Join(root, ".agents")
		if err := os.MkdirAll(agentsDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(agentsDir, "trail.jsonl"), []byte("{not-json\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := loadDeliverySpec(root, fixture); err == nil {
			t.Fatal("loadDeliverySpec with malformed trail.jsonl returned nil error, want error")
		}
	})
}

// newestVersion is the newest vX.Y.Z among the tags and the release change
// records in a trail.jsonl (an ID ending -release-vX.Y.Z, or -release-vX-Y-Z
// as a title's slug gives it, with an optional trailing -YYYY-MM-DD when the
// title ends with a date).
func newestVersion(tags []string, trail []byte) (string, bool) {
	versions := append([]string(nil), tags...)
	release := regexp.MustCompile(`"id":"CHANGE-[^"]*-release-v(\d+)[.-](\d+)[.-](\d+)(?:-\d{4}-\d{2}-\d{2})?"`)
	for _, m := range release.FindAllStringSubmatch(string(trail), -1) {
		versions = append(versions, "v"+m[1]+"."+m[2]+"."+m[3])
	}
	var newest [3]int
	version := regexp.MustCompile(`^v(\d+)\.(\d+)\.(\d+)$`)
	found := false
	for _, e := range versions {
		m := version.FindStringSubmatch(e)
		if m == nil {
			continue
		}
		found = true
		var v [3]int
		for i := range v {
			v[i], _ = strconv.Atoi(m[i+1])
		}
		if v[0] > newest[0] || v[0] == newest[0] && (v[1] > newest[1] || v[1] == newest[1] && v[2] > newest[2]) {
			newest = v
		}
	}
	return fmt.Sprintf("v%d.%d.%d", newest[0], newest[1], newest[2]), found
}

// Before the tag is cut the release record is ahead of the tags, and the
// paragraph must name it (DEPLOY-remote § Releases runs the test before the tag).
func TestNewestVersion(t *testing.T) {
	t.Parallel()
	trail := []byte(`{"date":"2026-10-25","id":"CHANGE-2026-10-25-1200-release-v3-0-0","kind":"change"}` + "\n" + `{"id":"CHANGE-2026-09-18-release-v1.2.3"}`)
	if got, ok := newestVersion([]string{"v2.7.0", "v2.10.1", "junk"}, trail); !ok || got != "v3.0.0" {
		t.Errorf("newestVersion = %s %v, want v3.0.0", got, ok)
	}
	dated := []byte(`{"id":"CHANGE-2026-11-01-2004-change-release-v6-1-0-2026-11-01"}`)
	if got, ok := newestVersion([]string{"v6.0.0"}, dated); !ok || got != "v6.1.0" {
		t.Errorf("dated release record = %s %v, want v6.1.0", got, ok)
	}
	if got, _ := newestVersion([]string{"v2.10.1", "v2.9.9"}, nil); got != "v2.10.1" {
		t.Errorf("tags only = %s, want v2.10.1 (numbers, not text)", got)
	}
}

const deliverySpecMaxBytes = 32 << 10 // 32 KiB (32768 B), ADR-543 O3

// checkSpecBodyCeiling returns a descriptive error when a spec record body
// exceeds maxBytes (<= 0 defaults to deliverySpecMaxBytes).
func checkSpecBodyCeiling(id, body string, maxBytes int) error {
	if maxBytes <= 0 {
		maxBytes = deliverySpecMaxBytes
	}
	if len(body) > maxBytes {
		return fmt.Errorf("%s body is %d B, over %d B (%d KiB) ceiling; compact historical notes into CHANGE-* records (ADR-543)", id, len(body), maxBytes, maxBytes>>10)
	}
	return nil
}

func TestDeliverySpecBounded(t *testing.T) {
	t.Parallel()
	data, err := loadDeliverySpec(filepath.Join("..", ".."), filepath.FromSlash(deliverySpecFixture))
	if err != nil {
		t.Fatal(err)
	}
	if err := checkSpecBodyCeiling(deliverySpecID, data, deliverySpecMaxBytes); err != nil {
		t.Fatal(err)
	}
}

func TestDeliverySpecSizeHelper(t *testing.T) {
	t.Parallel()
	if deliverySpecMaxBytes != 32768 {
		t.Fatalf("deliverySpecMaxBytes = %d, want 32768 (32 KiB)", deliverySpecMaxBytes)
	}
	cases := []struct {
		name    string
		id      string
		size    int
		max     int
		wantErr bool
	}{
		{name: "empty body passes", id: "SPEC-fyr-delivery", size: 0, max: deliverySpecMaxBytes, wantErr: false},
		{name: "typical body passes", id: "SPEC-fyr-delivery", size: 20480, max: deliverySpecMaxBytes, wantErr: false},
		{name: "exact 32 KiB boundary passes", id: "SPEC-fyr-delivery", size: 32768, max: deliverySpecMaxBytes, wantErr: false},
		{name: "one byte over 32 KiB fails", id: "SPEC-fyr-delivery", size: 32769, max: deliverySpecMaxBytes, wantErr: true},
		{name: "uncompacted 101 KiB body fails", id: "SPEC-fyr-delivery", size: 101600, max: deliverySpecMaxBytes, wantErr: true},
		{name: "zero max defaults to 32 KiB", id: "SPEC-demo", size: 32769, max: 0, wantErr: true},
		{name: "custom max respected", id: "SPEC-demo", size: 101, max: 100, wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := checkSpecBodyCeiling(tc.id, strings.Repeat("a", tc.size), tc.max)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("checkSpecBodyCeiling(%s, %d B, %d) = nil, want error", tc.id, tc.size, tc.max)
				}
				if !strings.Contains(err.Error(), tc.id) {
					t.Errorf("error %q does not name record ID %q", err.Error(), tc.id)
				}
				return
			}
			if err != nil {
				t.Fatalf("checkSpecBodyCeiling(%s, %d B, %d) = %v, want nil", tc.id, tc.size, tc.max, err)
			}
		})
	}
}
