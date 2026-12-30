package gate

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/kesokaj/fyr/internal/brain"
)

const fuzzPlanID = "PLAN-2026-12-30-1200-fuzz"

func spawnPlanFenceSeeds() []string {
	return []string{
		// BUG-010 unclosed EOF backtick and tilde fences (exec and non-exec).
		"## Phases\n\n### Phase 1 (who: AI)\n- [ ] run tests\n```text\nwho: user\n",
		"## Phases\n\n### Phase 1 (who: AI)\n- [ ] run tests\n~~~~markdown\n/fyr-release v1.2.3\n",
		"## Decisions\n```md\n- **Open**: choose region\n",
		"## Decisions\n~~~\nOpen: approve schema\n",
		"```bash\n/fyr-release v9.9.9\n",
		"~~~~\nwho: user\n",
		// Bare \r and mixed CRLF line endings with fences and guards.
		"## Phases\r### Phase 1 (who: AI)\r- [ ] task\r```text\rwho: user\r",
		"## Decisions\r- Open: pick rollout\r\n## Phases\r\n### Phase 1\r\n- [ ] go\r\n",
		"### Phase 1\r- [x] done\r### Phase 2 (who: user)\r- [ ] sign off\r",
		// Nested fences (4-backtick outer wrapping 3-backtick inner, tilde inside backtick).
		"## Phases\n### Phase 1 (who: AI)\n````md\n```bash\n/fyr-release v1.0.0\n```\n````\n- [ ] safe task\n",
		"## Phases\n### Phase 1 (who: AI)\n~~~~text\n```bash\nwho: user\n```\n~~~~\n- [ ] safe task\n",
		"## Phases\n### Phase 1 (who: AI)\n````md\n~~~\n/fyr-release v1.0.0\n~~~\n",
		// Inline backticks on opening line (not a fence) and mismatched close lengths.
		"## Phases\n### Phase 1\n```inline``` /fyr-release v1.0.0\n- [ ] task\n",
		"## Phases\n### Phase 1\n````\n```\nwho: user\n",
		// who: user, Open: rows, /fyr-release, git tag, and negative caveats.
		"## Phase 1 (who: AI)\n- [x] done\n\n## Phase 2 (who: user)\n### Subtasks\n- [ ] approve\n",
		"## Phases\n### Phase 1 (who: AI)\nNever: run /fyr-release or touch a who: user box or Open: row.\n- [ ] tests\n",
		"## Phases\n### Phase 1 (who: AI)\nStop before who: user phase.\n- [ ] tests\n",
		"## Phases\n### Phase 1 (who: AI)\nNever: /fyr-release v1.0.0. Done when: git tag -a v1.0.1\n- [ ] ship\n",
		"## Decisions\n- D1: decided\n- **Open**: unresolved choice\n",
		"## Phases\n### Phase 1\n- [ ] run `go test ./...`\n```bash\ngit tag v2.0.0\n```\n",
		"",
	}
}

func assertSpawnPlanFenceInvariants(t *testing.T, body string) {
	t.Helper()
	norm := spawnNormalizeNewlines(body)
	if strings.ContainsRune(norm, '\r') || spawnNormalizeNewlines(norm) != norm {
		t.Fatalf("spawnNormalizeNewlines failed on %q", body)
	}
	prose1, fenced1 := spawnSplitFences(body)
	prose2, fenced2 := spawnSplitFences(body)
	if prose1 != prose2 || fenced1 != fenced2 {
		t.Fatalf("non-deterministic spawnSplitFences on %q", body)
	}
	if strings.ContainsRune(prose1, '\r') || strings.ContainsRune(fenced1, '\r') {
		t.Fatalf("spawnSplitFences retained CR on %q", body)
	}
	unclosed := spawnHasUnclosedFence(body)
	var st spawnFenceState
	for _, ln := range strings.Split(norm, "\n") {
		_ = st.step(strings.TrimSpace(ln))
	}
	if (st.n > 0) != unclosed {
		t.Fatalf("spawnFenceState/spawnHasUnclosedFence mismatch on %q: %v vs %v", body, st.n > 0, unclosed)
	}
	nonFence1 := spawnNonFenceLines(body)
	nonFence2 := spawnNonFenceLines(body)
	if !slices.Equal(nonFence1, nonFence2) {
		t.Fatalf("non-deterministic spawnNonFenceLines on %q", body)
	}
	for _, ln := range nonFence1 {
		if strings.ContainsAny(ln, "\r\n") || ln != strings.TrimSpace(ln) {
			t.Fatalf("malformed non-fence line %q for %q", ln, body)
		}
	}
}

func assertSpawnReasonValid(t *testing.T, label, body, reason string) {
	t.Helper()
	switch reason {
	case "", "/fyr-release or git tag", "who: user", "Open: human-decision row":
	default:
		t.Fatalf("unexpected %s reason %q on %q", label, reason, body)
	}
}

func FuzzSpawnPlanFences(f *testing.F) {
	for _, seed := range spawnPlanFenceSeeds() {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, body string) {
		assertSpawnPlanFenceInvariants(t, body)

		phaseProse, phaseFenced := spawnNextOpenPlanPhase(body)
		p2, f2 := spawnNextOpenPlanPhase(body)
		if phaseProse != p2 || phaseFenced != f2 {
			t.Fatalf("non-deterministic spawnNextOpenPlanPhase on %q", body)
		}
		if strings.ContainsRune(phaseProse, '\r') || strings.ContainsRune(phaseFenced, '\r') {
			t.Fatalf("spawnNextOpenPlanPhase retained CR on %q", body)
		}

		openRow := spawnPlanUnresolvedOpenRow(body)
		if openRow != spawnPlanUnresolvedOpenRow(body) {
			t.Fatalf("non-deterministic spawnPlanUnresolvedOpenRow on %q", body)
		}
		proseReason := spawnHumanOrReleaseReason(stripNegativeGuardCaveats(stripNeverClauses(phaseProse)))
		fencedReason := spawnHumanOrReleaseReason(phaseFenced)
		assertSpawnReasonValid(t, "prose", body, proseReason)
		assertSpawnReasonValid(t, "fenced", body, fencedReason)

		rec := brain.Record{ID: fuzzPlanID, Status: "open", Body: body}
		refReason := spawnCheckReferencedPlans([]brain.Record{rec}, []string{fuzzPlanID})
		if refReason != spawnCheckReferencedPlans([]brain.Record{rec}, []string{fuzzPlanID}) {
			t.Fatalf("non-deterministic spawnCheckReferencedPlans on %q", body)
		}
		wantBlocked := openRow || proseReason != "" || fencedReason != ""
		if (refReason != "") != wantBlocked {
			t.Fatalf("referenced plan guard mismatch on %q: got=%q wantBlocked=%v", body, refReason, wantBlocked)
		}
		if spawnCheckReferencedPlans([]brain.Record{rec}, nil) != "" {
			t.Fatalf("unreferenced plan blocked on %q", body)
		}
		// BUG-010 fail-closed unclosed-fence invariants: an unclosed EOF fence
		// must never swallow trailing lines or hide a release/human-gate cue.
		if spawnHasUnclosedFence(body) {
			if !slices.Contains(spawnNonFenceLines(body+"\nSENTINEL_UNCLOSED\n"), "SENTINEL_UNCLOSED") {
				t.Fatalf("BUG-010: unclosed fence hid trailing line in spawnNonFenceLines on %q", body)
			}
			probeBody := body + "\n/fyr-release v9.9.9\n"
			if !strings.Contains(spawnNormalizeNewlines(body), "- [ ]") {
				probeRec := brain.Record{ID: fuzzPlanID, Status: "open", Body: probeBody}
				if spawnCheckReferencedPlans([]brain.Record{probeRec}, []string{fuzzPlanID}) == "" {
					t.Fatalf("BUG-010: unclosed fence masked /fyr-release in spawnCheckReferencedPlans on %q", body)
				}
			}
		}
	})
}

func closeGuardKickoffSeeds() []struct {
	body     string
	planBody string
} {
	return []struct {
		body     string
		planBody string
	}{
		{"Summary\n\n## Kickoff\n\n```text\nProject: /repo. Execute " + fuzzPlanID + " Phase 1.\nNever: /fyr-release v1.0.0; earliest 2027-02-01.\nDone when: tests pass.\n```\n",
			"## Phases\n\n### Phase 1 (who: AI)\n- [ ] run tests (earliest: 2026-12-01)\n"},
		// BUG-010 unclosed EOF backtick/tilde fences before ## Kickoff must not hide ## Kickoff.
		{"## Notes\n```text\nunclosed example\n## Kickoff\n\nRun /fyr-release v1.0.0; earliest: 2027-05-01.\n",
			"## Phases\n### Phase 1\n- [ ] cut release (earliest: 2027-05-01)\n"},
		{"## Notes\n~~~~md\nunclosed tilde fence\n## Kickoff\n\nExecute " + fuzzPlanID + " Phase 2.\n",
			"## Phases\n### Phase 2 (after: Phase 1)\n- [ ] deploy [earliest 2027-03-10]\n"},
		// Closed fence wrapping a decoy ## Kickoff heading vs real ## Kickoff.
		{"## Notes\n```md\n## Kickoff\nfake\n```\n\n## Kickoff\n\n~~~~text\nDone when: verify.\n~~~~\n", ""},
		// Bare \r line endings and nested fences in Kickoff and Plan.
		{"## Notes\r```text\rdecoy\r```\r## Kickoff\r````text\r```sh\r/fyr-release v2.0.0\r```\r````\r",
			"## Phases\r### Phase 1\r```text\runclosed\r- [ ] task earliest: 2027-08-01\r"},
		// Standalone and inline Never: clauses, continuation bullets, and headers.
		{"## Kickoff\n\nNever:\n- /fyr-release v1.0.0\n- earliest: 2027-06-01\n  indented continuation\nDone when: earliest 2027-07-01.\n",
			"## Phases\n### Phase 1\n- [ ] task (earliest: 2027-07-01) — verify: go test\n"},
		{"## Kickoff\n\nStanding approvals: tests. Never: /fyr-release v1.0.0. Done when: run `/fyr-release v1.0.0`.\n",
			"## Phases\n### Phase 1\n- [ ] ship release\n"},
		{"## Kickoff\n\nProject: this clone. Run as a worker on work/slice.\nStanding approvals: tests.\n", ""},
		{"## Kickoff\n\nNothing queued — waiting for operator.\n", ""},
		{"## Kickoff\n\nDone when: note \"earliest 2027-09-09\" and \"/fyr-release v1.0.0\" (earliest: 2026-02-30).\n",
			"## Phases\n### Phase 1\n- [ ] invalid date earliest: 2026-02-30\n"},
		{"", ""},
	}
}

func assertMaxCloseAfterValid(t *testing.T, body string) {
	t.Helper()
	lines := strings.Split(spawnNormalizeNewlines(body), "\n")
	maxBT, maxTilde := computeMaxCloseAfter(lines)
	if len(maxBT) != len(lines) || len(maxTilde) != len(lines) {
		t.Fatalf("computeMaxCloseAfter length mismatch on %q", body)
	}
	if len(lines) > 0 && (maxBT[len(lines)-1] != 0 || maxTilde[len(lines)-1] != 0) {
		t.Fatalf("computeMaxCloseAfter non-zero tail on %q", body)
	}
	for i := 0; i+1 < len(lines); i++ {
		if maxBT[i] < maxBT[i+1] || maxTilde[i] < maxTilde[i+1] || maxBT[i+1] < 0 || maxTilde[i+1] < 0 {
			t.Fatalf("computeMaxCloseAfter non-monotonic at %d on %q", i, body)
		}
	}
}

func assertCloseDateMonotonic(t *testing.T, label string, check func(today string) error) {
	t.Helper()
	if err := check("9999-12-31"); err != nil {
		t.Fatalf("%s refused on far-future date: %v", label, err)
	}
	midErr := check("2026-12-30")
	if midErr != nil && !errors.Is(midErr, ErrRefused) {
		t.Fatalf("%s returned non-ErrRefused: %v", label, midErr)
	}
	pastErr := check("0000-01-01")
	if pastErr != nil && !errors.Is(pastErr, ErrRefused) {
		t.Fatalf("%s returned non-ErrRefused on past date: %v", label, pastErr)
	}
	if midErr != nil && pastErr == nil {
		t.Fatalf("%s violated date monotonicity: mid=%v past=nil", label, midErr)
	}
}

func FuzzCloseGuardKickoff(f *testing.F) {
	for _, seed := range closeGuardKickoffSeeds() {
		f.Add(seed.body, seed.planBody)
	}
	f.Fuzz(func(t *testing.T, body, planBody string) {
		assertMaxCloseAfterValid(t, body)

		section := extractKickoffSection(body)
		if section != extractKickoffSection(body) {
			t.Fatalf("non-deterministic extractKickoffSection on %q", body)
		}
		if strings.ContainsRune(section, '\r') {
			t.Fatalf("extractKickoffSection retained CR on %q", body)
		}
		if !strings.Contains(body, "## Kickoff") {
			if section != "" {
				t.Fatalf("extracted kickoff without heading on %q: %q", body, section)
			}
			// BUG-010 fail-closed invariant: an unclosed EOF fence in body must
			// never hide a subsequent ## Kickoff section.
			appended := extractKickoffSection(body + "\n## Kickoff\n\nSentinelKickoff\n")
			if !strings.Contains(appended, "SentinelKickoff") {
				t.Fatalf("BUG-010: extractKickoffSection missed appended ## Kickoff on %q: got %q", body, appended)
			}
		}

		unwrapped := unwrapKickoffFence(section)
		if unwrapped != unwrapKickoffFence(section) || strings.ContainsRune(unwrapped, '\r') || unwrapped != strings.TrimSpace(unwrapped) {
			t.Fatalf("invalid unwrapKickoffFence on %q: %q", section, unwrapped)
		}
		if len(unwrapped) > len(strings.TrimSpace(spawnNormalizeNewlines(section))) {
			t.Fatalf("unwrapKickoffFence grew section on %q", section)
		}

		nonNever := stripNeverClauses(unwrapped)
		if strings.ContainsRune(nonNever, '\r') || stripNeverClauses(nonNever) != nonNever {
			t.Fatalf("stripNeverClauses failed CR/idempotency on %q -> %q", unwrapped, nonNever)
		}
		assertCloseDateMonotonic(t, "checkKickoffEarliestDate", func(today string) error {
			return checkKickoffEarliestDate(nonNever, today)
		})
		rec := brain.Record{ID: fuzzPlanID, Status: "open", Body: planBody}
		assertCloseDateMonotonic(t, "matchOpenPlanPhaseBoxes", func(today string) error {
			return matchOpenPlanPhaseBoxes(rec, nonNever, today)
		})

		_ = spawnHasWorkerKickoffMarkers(unwrapped)
		_ = spawnIsNothingQueued(unwrapped)
		if containsPlanID(nonNever, "") || !containsPlanID(fuzzPlanID, fuzzPlanID) {
			t.Fatalf("containsPlanID boundary invariant failed")
		}
	})
}
