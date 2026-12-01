package conversations

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestPruneForceRootResolutionAndDeleteDisabled(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	d20 := now.Add(-20 * 24 * time.Hour)

	t.Run("force bypasses readiness but keeps safety and resolves current root", func(t *testing.T) {
		t.Parallel()
		cLatest := makeConv("p-latest", "p", now, false)
		cRoot := makeConv("root-1", "p", d20, true)
		cSibling := makeConv("sib-1", "p", d20, true)
		cSibling.Metadata.RootConversationID = "root-1"
		cPinned := makeConv("pin-1", "p", d20, true)
		cPinned.Annotations.Pinned = true
		cDel := makeConv("del-1", "p", d20, true)

		curChild := makeConv("cur-child", "p", now, false)
		curChild.Metadata.RootConversationID = "root-1"

		cli := &fakeClient{
			top:  []Conversation{cLatest, cRoot, cSibling, cPinned, cDel},
			byID: map[string]Conversation{"cur-child": curChild},
		}
		st := &fakeStore{autoOn: true} // zero watermarks; Force must bypass
		sum, err := Prune(context.Background(), PruneOptions{
			Home:          t.TempDir(),
			Client:        cli,
			Store:         st,
			Now:           func() time.Time { return now },
			CurrentConvID: "cur-child",
			Force:         true,
		})
		if err != nil {
			t.Fatalf("Prune(force): %v", err)
		}
		if sum.Deleted != 1 || sum.Protected["current-session"] != 2 || sum.Protected["pinned"] != 1 {
			t.Fatalf("sum = %+v", sum)
		}
	})

	t.Run("delete_after 0 disables stage 2 and orphans", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		cfg := DefaultConfig()
		cfg.Enabled = true
		cfg.DeleteAfter = "0"
		if err := SaveConfig(home, cfg); err != nil {
			t.Fatal(err)
		}
		cli := &fakeClient{
			top: []Conversation{
				makeConv("new", "p", now, false),
				makeConv("arch", "p", d20, false),
				makeConv("already-arch", "p", d20, true),
			},
			byID: map[string]Conversation{"orph": makeConv("orph", "p", d20, true)},
		}
		st := &fakeStore{
			autoOn:   false,
			ingested: map[string]time.Time{"already-arch": now, "orph": now},
			orphans:  []string{"orph"},
		}
		sum, err := Prune(context.Background(), PruneOptions{
			Home:   home,
			Client: cli,
			Store:  st,
			Now:    func() time.Time { return now },
		})
		if err != nil {
			t.Fatalf("Prune(delete=0): %v", err)
		}
		if sum.Archived != 1 || sum.Deleted != 0 || sum.OrphansDeleted != 0 {
			t.Fatalf("sum = %+v, want archived=1 deleted=0 orphans=0", sum)
		}
	})
}

func TestPruneLimitErrorsFallbackGroupAndHookThrottle(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	d3 := now.Add(-72 * time.Hour)
	d20 := now.Add(-20 * 24 * time.Hour)

	t.Run("manual limit caps total mutations across stages", func(t *testing.T) {
		t.Parallel()
		cli := &fakeClient{top: []Conversation{
			makeConv("new", "p", now, false),
			makeConv("a1", "p", d3, false),
			makeConv("a2", "p", d3.Add(-time.Hour), false),
			makeConv("d1", "p", d20, true),
		}}
		st := &fakeStore{autoOn: false, ingested: map[string]time.Time{"d1": now}}
		sum, err := Prune(context.Background(), PruneOptions{
			Home:   t.TempDir(),
			Client: cli,
			Store:  st,
			Now:    func() time.Time { return now },
			Limit:  2,
		})
		if err != nil {
			t.Fatalf("Prune(limit=2): %v", err)
		}
		if sum.Archived != 2 || sum.Deleted != 0 || sum.Deferred["cap-reached"] != 1 {
			t.Fatalf("sum = %+v", sum)
		}
	})

	t.Run("per-ID API error continues remaining IDs and persists LastError", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		cli := &fakeClient{
			top: []Conversation{
				makeConv("new", "p", now, false),
				makeConv("a-bad", "p", d3.Add(-time.Hour), false),
				makeConv("a-good", "p", d3, false),
			},
			archiveEr: map[string]error{"a-bad": errors.New("HTTP 500")},
		}
		st := &fakeStore{autoOn: false}
		sum, err := Prune(context.Background(), PruneOptions{
			Home:   home,
			Client: cli,
			Store:  st,
			Now:    func() time.Time { return now },
		})
		if err == nil {
			t.Fatal("expected error when archive fails for one ID")
		}
		if sum.Archived != 1 || len(sum.Errors) != 1 {
			t.Fatalf("sum = %+v, want archived=1 errors=1", sum)
		}
		saved, found, serr := LoadState(home)
		if serr != nil || !found || saved.LastError == "" {
			t.Fatalf("state = (%+v, %v, %v)", saved, found, serr)
		}
	})

	t.Run("empty projectId falls back to workspace root and ephemeral skips dream", func(t *testing.T) {
		t.Parallel()
		c1 := makeConv("c1", "", d3, false)
		c2 := makeConv("c2", "", d3, false)
		c2.Metadata.CreateTime = d3.Add(-2 * time.Hour).Format(time.RFC3339)
		c1.Metadata.CreateTime = d3.Add(-time.Hour).Format(time.RFC3339)

		cli := &fakeClient{top: []Conversation{c1, c2}}
		st := &fakeStore{
			autoOn: true,
			roots: map[string]struct {
				root      string
				exists    bool
				ephemeral bool
			}{
				"c1": {"/tmp/ephemeral", true, true},
				"c2": {"/tmp/ephemeral", true, true},
			},
			ingested: map[string]time.Time{"c1": now, "c2": now},
		}
		sum, err := Prune(context.Background(), PruneOptions{
			Home:   t.TempDir(),
			Client: cli,
			Store:  st,
			Now:    func() time.Time { return now },
		})
		if err != nil {
			t.Fatalf("Prune(ephemeral): %v", err)
		}
		if sum.Archived != 1 || len(cli.archived) != 1 || cli.archived[0] != "c2" {
			t.Fatalf("sum=%+v archived=%v, want c2 archived and c1 kept by createTime tie-break", sum, cli.archived)
		}
	})

	t.Run("from-hook disabled and throttled return zero without calling client", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		sum, err := Prune(context.Background(), PruneOptions{Home: home, FromHook: true, Now: func() time.Time { return now }})
		if err != nil || sum.Scanned != 0 {
			t.Fatalf("Prune(from-hook missing) = (%+v, %v)", sum, err)
		}
		cfg := DefaultConfig()
		cfg.Enabled = true
		if err := SaveConfig(home, cfg); err != nil {
			t.Fatal(err)
		}
		if err := SaveState(home, State{LastPrune: now.Add(-10 * time.Minute)}); err != nil {
			t.Fatal(err)
		}
		sum, err = Prune(context.Background(), PruneOptions{Home: home, FromHook: true, Now: func() time.Time { return now }})
		if err != nil || sum.Scanned != 0 {
			t.Fatalf("Prune(from-hook throttled) = (%+v, %v)", sum, err)
		}
	})
}

func TestPruneReviewRegressions(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	d3 := now.Add(-72 * time.Hour)
	d20 := now.Add(-20 * 24 * time.Hour)

	t.Run("sub-ms updateTime matches millisecond ingest watermark", func(t *testing.T) {
		t.Parallel()
		ut := d20.Add(123*time.Millisecond + 456*time.Microsecond + 789*time.Nanosecond)
		cDel := makeConv("d-nano", "p", ut, true)
		cDel.State.UpdateTime = ut.Format(time.RFC3339Nano)
		cli := &fakeClient{top: []Conversation{makeConv("new", "p", now, false), cDel}}
		st := &fakeStore{
			autoOn:   false,
			ingested: map[string]time.Time{"d-nano": ut.Truncate(time.Millisecond)},
		}
		sum, err := Prune(context.Background(), PruneOptions{
			Home: t.TempDir(), Client: cli, Store: st, Now: func() time.Time { return now },
		})
		if err != nil || sum.Deleted != 1 || sum.Deferred["awaiting-ingest"] != 0 {
			t.Fatalf("sum = (%+v, %v), want deleted=1", sum, err)
		}
	})

	t.Run("invalid ID cannot steal latest-in-project protection", func(t *testing.T) {
		t.Parallel()
		badNewest := makeConv("../escape", "p", now, false)
		realLatest := makeConv("valid-latest", "p", d3, false)
		older := makeConv("valid-older", "p", d3.Add(-time.Hour), false)
		cli := &fakeClient{top: []Conversation{badNewest, realLatest, older}}
		st := &fakeStore{autoOn: false}
		sum, err := Prune(context.Background(), PruneOptions{
			Home: t.TempDir(), Client: cli, Store: st, Now: func() time.Time { return now },
		})
		if err != nil {
			t.Fatalf("Prune: %v", err)
		}
		if sum.Archived != 1 || len(cli.archived) != 1 || cli.archived[0] != "valid-older" {
			t.Fatalf("sum=%+v archived=%v, want only valid-older archived (valid-latest protected)", sum, cli.archived)
		}
		if sum.Protected["invalid-id"] != 1 || sum.Protected["latest-in-project"] != 1 {
			t.Fatalf("protected = %+v", sum.Protected)
		}
	})

	t.Run("list error and corrupt auto config preserve prior LastPrune and LastSummary", func(t *testing.T) {
		t.Parallel()
		prevTime := now.Add(-2 * time.Hour)
		prevSummary := PruneSummary{Scanned: 9, Archived: 3, Deleted: 1}
		for _, tc := range []struct {
			name string
			cli  *fakeClient
			st   *fakeStore
		}{
			{
				name: "listFailed",
				cli:  &fakeClient{listErr: errors.New("connection refused")},
				st:   &fakeStore{},
			},
			{
				name: "abortedCorrupt",
				cli:  &fakeClient{top: []Conversation{makeConv("new", "p", now, false), makeConv("old", "p", d3, false)}},
				st:   &fakeStore{autoErr: errors.New("corrupt auto.json")},
			},
		} {
			home := t.TempDir()
			if err := SaveState(home, State{LastAttempt: prevTime, LastPrune: prevTime, LastSummary: prevSummary}); err != nil {
				t.Fatal(err)
			}
			_, err := Prune(context.Background(), PruneOptions{
				Home: home, Client: tc.cli, Store: tc.st, Now: func() time.Time { return now },
			})
			if err == nil {
				t.Fatalf("%s: expected error", tc.name)
			}
			got, found, serr := LoadState(home)
			if serr != nil || !found {
				t.Fatalf("%s: LoadState = (%+v, %v, %v)", tc.name, got, found, serr)
			}
			if !got.LastAttempt.Equal(now) || got.LastError == "" {
				t.Errorf("%s: LastAttempt=%v LastError=%q", tc.name, got.LastAttempt, got.LastError)
			}
			if !got.LastPrune.Equal(prevTime) || got.LastSummary.Archived != 3 || got.LastSummary.Deleted != 1 {
				t.Errorf("%s: prior LastPrune/LastSummary overwritten: %+v", tc.name, got)
			}
		}
	})
}

func TestPruneEmptyUpdateTimeFallback(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	d3 := now.Add(-72 * time.Hour)
	d19 := now.Add(-19 * 24 * time.Hour)
	d20 := now.Add(-20 * 24 * time.Hour)

	makeRaw := func(id, proj, updateRaw, createRaw string, archived bool) Conversation {
		return Conversation{
			ID:          id,
			Metadata:    Metadata{ProjectID: proj, CreateTime: createRaw},
			Annotations: Annotations{Archived: archived},
			State:       ConvState{RunState: "RUN_STATE_IDLE", UpdateTime: updateRaw},
		}
	}

	t.Run("eligibility and fail-closed table", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name        string
			conv        Conversation
			ingested    map[string]time.Time
			afterIngest map[string]time.Time
			nilSt       bool
			wantArch    int
			wantDel     int
			wantInvalid int
		}{
			{
				name:     "empty updateTime + aged createTime archived -> deleted",
				conv:     makeRaw("c1", "p", "", d20.Format(time.RFC3339), true),
				ingested: map[string]time.Time{"c1": d20},
				wantDel:  1,
			},
			{
				name:     "whitespace updateTime + aged createTime unarchived -> archived",
				conv:     makeRaw("c2", "p", "   ", d3.Format(time.RFC3339Nano), false),
				wantArch: 1,
			},
			{
				name:     "empty updateTime + recent createTime -> not pruned",
				conv:     makeRaw("c3", "p", "", now.Add(-time.Hour).Format(time.RFC3339), false),
				wantArch: 0,
			},
			{
				name:     "empty updateTime + aged createTime + newer IngestedThrough prevents premature delete",
				conv:     makeRaw("c4", "p", "", d20.Format(time.RFC3339), true),
				ingested: map[string]time.Time{"c4": now.Add(-time.Hour)},
				wantDel:  0,
			},
			{
				name:     "empty updateTime + aged createTime + newer IngestedThrough prevents premature archive",
				conv:     makeRaw("c5", "p", "", d20.Format(time.RFC3339), false),
				ingested: map[string]time.Time{"c5": now.Add(-time.Hour)},
				wantArch: 0,
			},
			{
				name:        "empty updateTime + aged createTime + newer afterIngest prevents premature delete",
				conv:        makeRaw("c6", "p", "", d20.Format(time.RFC3339), true),
				afterIngest: map[string]time.Time{"c6": now.Add(-time.Hour)},
				wantDel:     0,
			},
			{
				name:     "empty updateTime + aged createTime + older-than-cutoff newer IngestedThrough -> deleted",
				conv:     makeRaw("c7", "p", "", d20.Format(time.RFC3339), true),
				ingested: map[string]time.Time{"c7": d19},
				wantDel:  1,
			},
			{
				name:        "empty updateTime + aged createTime + future IngestedThrough -> invalid-timestamp",
				conv:        makeRaw("c8", "p", "", d3.Format(time.RFC3339), false),
				ingested:    map[string]time.Time{"c8": now.Add(10 * time.Minute)},
				wantInvalid: 1,
			},
			{
				name:        "empty updateTime + aged createTime + pre-1970 IngestedThrough -> invalid-timestamp",
				conv:        makeRaw("c8b", "p", "", d3.Format(time.RFC3339), false),
				ingested:    map[string]time.Time{"c8b": time.Date(1969, 12, 31, 23, 59, 59, 0, time.UTC)},
				wantInvalid: 1,
			},
			{
				name:    "empty updateTime + aged createTime + nil store with Force -> deleted",
				conv:    makeRaw("c8c", "p", "", d20.Format(time.RFC3339), true),
				nilSt:   true,
				wantDel: 1,
			},
			{
				name:        "empty updateTime + missing createTime -> invalid-timestamp",
				conv:        makeRaw("c9", "p", "", "", true),
				ingested:    map[string]time.Time{"c9": d20},
				wantInvalid: 1,
			},
			{
				name:        "empty updateTime + malformed createTime -> invalid-timestamp",
				conv:        makeRaw("c10", "p", "", "not-a-timestamp", true),
				ingested:    map[string]time.Time{"c10": d20},
				wantInvalid: 1,
			},
			{
				name:        "empty updateTime + pre-1970 createTime -> invalid-timestamp",
				conv:        makeRaw("c11", "p", "", "1969-12-31T23:59:59Z", true),
				ingested:    map[string]time.Time{"c11": d20},
				wantInvalid: 1,
			},
			{
				name:        "empty updateTime + zero-year createTime -> invalid-timestamp",
				conv:        makeRaw("c12", "p", "", "0001-01-01T00:00:00Z", true),
				ingested:    map[string]time.Time{"c12": d20},
				wantInvalid: 1,
			},
			{
				name:        "empty updateTime + future createTime (>5m skew) -> invalid-timestamp",
				conv:        makeRaw("c13", "p", "", now.Add(6*time.Minute).Format(time.RFC3339), true),
				ingested:    map[string]time.Time{"c13": d20},
				wantInvalid: 1,
			},
			{
				name:        "non-empty malformed updateTime + valid createTime -> fail-closed NO fallback",
				conv:        makeRaw("c14", "p", "not-a-time", d20.Format(time.RFC3339), true),
				ingested:    map[string]time.Time{"c14": d20},
				wantInvalid: 1,
			},
			{
				name:        "non-empty pre-1970 updateTime + valid createTime -> fail-closed NO fallback",
				conv:        makeRaw("c15", "p", "1969-12-31T23:59:59Z", d20.Format(time.RFC3339), true),
				ingested:    map[string]time.Time{"c15": d20},
				wantInvalid: 1,
			},
			{
				name:        "non-empty zero-year updateTime + valid createTime -> fail-closed NO fallback",
				conv:        makeRaw("c16", "p", "0001-01-01T00:00:00Z", d20.Format(time.RFC3339), true),
				ingested:    map[string]time.Time{"c16": d20},
				wantInvalid: 1,
			},
			{
				name:        "non-empty future updateTime + valid createTime -> fail-closed NO fallback",
				conv:        makeRaw("c17", "p", now.Add(6*time.Minute).Format(time.RFC3339), d20.Format(time.RFC3339), true),
				ingested:    map[string]time.Time{"c17": d20},
				wantInvalid: 1,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				cli := &fakeClient{
					top: []Conversation{makeConv("anchor-latest", "p", now, false), tc.conv},
				}
				var store ReadinessStore = &fakeStore{
					autoOn:      false,
					ingested:    tc.ingested,
					afterIngest: tc.afterIngest,
				}
				if tc.nilSt {
					store = nil
				}
				sum, err := Prune(context.Background(), PruneOptions{
					Home: t.TempDir(), Client: cli, Store: store, Now: func() time.Time { return now }, Force: tc.nilSt,
				})
				if err != nil {
					t.Fatalf("Prune: %v", err)
				}
				if sum.Archived != tc.wantArch || sum.Deleted != tc.wantDel || sum.Protected["invalid-timestamp"] != tc.wantInvalid {
					t.Fatalf("sum = %+v, want archived=%d deleted=%d invalid-timestamp=%d",
						sum, tc.wantArch, tc.wantDel, tc.wantInvalid)
				}
			})
		}
	})

	t.Run("latest-in-project grouping with fallback and IngestedThrough", func(t *testing.T) {
		t.Parallel()
		// p1: fallback createTime (now-1h) beats older regular updateTime (d3).
		p1Fallback := makeRaw("p1-fb", "p1", "", now.Add(-time.Hour).Format(time.RFC3339), false)
		p1Older := makeConv("p1-old", "p1", d3, false)
		// p2: fallback aged createTime (d20) bounded by newer IngestedThrough (now-1h) wins latest-in-project.
		p2Fallback := makeRaw("p2-fb", "p2", "", d20.Format(time.RFC3339), false)
		p2Older := makeConv("p2-old", "p2", d3, false)
		// p3: malformed non-empty updateTime with recent createTime must NOT steal latest-in-project.
		p3Bad := makeRaw("p3-bad", "p3", "bogus", now.Format(time.RFC3339), false)
		p3Latest := makeConv("p3-latest", "p3", d3, false)
		p3Older := makeConv("p3-older", "p3", d3.Add(-time.Hour), false)

		cli := &fakeClient{
			top: []Conversation{p1Fallback, p1Older, p2Fallback, p2Older, p3Bad, p3Latest, p3Older},
		}
		st := &fakeStore{
			autoOn:   false,
			ingested: map[string]time.Time{"p2-fb": now.Add(-time.Hour)},
		}
		sum, err := Prune(context.Background(), PruneOptions{
			Home: t.TempDir(), Client: cli, Store: st, Now: func() time.Time { return now },
		})
		if err != nil {
			t.Fatalf("Prune: %v", err)
		}
		if sum.Archived != 3 || sum.Protected["latest-in-project"] != 3 || sum.Protected["invalid-timestamp"] != 1 {
			t.Fatalf("sum = %+v, archived=%v", sum, cli.archived)
		}
		gotArch := map[string]bool{}
		for _, id := range cli.archived {
			gotArch[id] = true
		}
		for _, want := range []string{"p1-old", "p2-old", "p3-older"} {
			if !gotArch[want] {
				t.Errorf("expected %s to be archived; got %v", want, cli.archived)
			}
		}
	})

	t.Run("orphans apply fallback and post-ingest freshness bound", func(t *testing.T) {
		t.Parallel()
		orphOld := makeRaw("orph-old", "p", "", d20.Format(time.RFC3339), true)
		orphRecentIng := makeRaw("orph-recent", "p", "", d20.Format(time.RFC3339), true)
		orphAfterIng := makeRaw("orph-after", "p", "", d20.Format(time.RFC3339), true)
		orphBad := makeRaw("orph-bad", "p", "bad-ts", d20.Format(time.RFC3339), true)

		cli := &fakeClient{
			top: []Conversation{makeConv("anchor", "p", now, false)},
			byID: map[string]Conversation{
				"orph-old":    orphOld,
				"orph-recent": orphRecentIng,
				"orph-after":  orphAfterIng,
				"orph-bad":    orphBad,
			},
		}
		st := &fakeStore{
			autoOn:      false,
			ingested:    map[string]time.Time{"orph-old": d20, "orph-recent": now.Add(-time.Hour), "orph-bad": d20},
			afterIngest: map[string]time.Time{"orph-after": now.Add(-time.Hour)},
			orphans:     []string{"orph-old", "orph-recent", "orph-after", "orph-bad"},
		}
		sum, err := Prune(context.Background(), PruneOptions{
			Home: t.TempDir(), Client: cli, Store: st, Now: func() time.Time { return now },
		})
		if err != nil {
			t.Fatalf("Prune: %v", err)
		}
		if sum.OrphansDeleted != 1 || len(cli.deleted) != 1 || cli.deleted[0] != "orph-old" {
			t.Fatalf("sum=%+v deleted=%v, want only orph-old deleted", sum, cli.deleted)
		}
	})
}

type ingestedErrStore struct {
	*fakeStore
	ingestedErr map[string]error
}

func (s *ingestedErrStore) IngestedThrough(home, id string) (time.Time, error) {
	if err := s.ingestedErr[id]; err != nil {
		return time.Time{}, err
	}
	return s.fakeStore.IngestedThrough(home, id)
}

func TestPruneEmptyUpdateTimeStaleIngestAndFailClosed(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	d18 := now.Add(-18 * 24 * time.Hour)
	d19 := now.Add(-19 * 24 * time.Hour)
	d20 := now.Add(-20 * 24 * time.Hour)
	recent := now.Add(-time.Hour)

	makeEmpty := func(id string, archived bool) Conversation {
		return Conversation{
			ID:          id,
			Metadata:    Metadata{ProjectID: "p", CreateTime: d20.Format(time.RFC3339)},
			Annotations: Annotations{Archived: archived},
			State:       ConvState{RunState: "RUN_STATE_IDLE"},
		}
	}

	t.Run("stale pre-cutoff IngestedThrough refreshes via RunIngest", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name            string
			autoOn          bool
			dryRun          bool
			archived        bool
			orphan          bool
			afterIngest     time.Time
			dreamWM         time.Time
			ingestErr       error
			wantIngestCalls int
			wantArch        int
			wantDel         int
			wantOrph        int
			wantDeferredKey string
			wantDeferredVal int
			wantErr         bool
		}{
			{
				name:            "stage2 auto-off refreshes and blocks delete",
				archived:        true,
				afterIngest:     recent,
				wantIngestCalls: 1,
			},
			{
				name:            "stage1 auto-off refreshes and blocks archive",
				archived:        false,
				afterIngest:     recent,
				wantIngestCalls: 1,
			},
			{
				name:            "auto-on stage2 refreshes and blocks delete",
				autoOn:          true,
				archived:        true,
				afterIngest:     recent,
				dreamWM:         now,
				wantIngestCalls: 1,
			},
			{
				name:            "auto-on stage1 refreshes and blocks archive",
				autoOn:          true,
				archived:        false,
				afterIngest:     recent,
				dreamWM:         now,
				wantIngestCalls: 1,
			},
			{
				name:            "processOrphan auto-off refreshes and blocks delete",
				orphan:          true,
				archived:        true,
				afterIngest:     recent,
				wantIngestCalls: 1,
			},
			{
				name:            "processOrphan auto-on refreshes and blocks delete",
				autoOn:          true,
				orphan:          true,
				archived:        true,
				afterIngest:     recent,
				wantIngestCalls: 1,
			},
			{
				name:            "auto-on refreshed aged timestamp re-checks dream watermark",
				autoOn:          true,
				archived:        true,
				afterIngest:     d18,
				dreamWM:         d19,
				wantIngestCalls: 1,
				wantDeferredKey: "awaiting-dream",
				wantDeferredVal: 1,
			},
			{
				name:            "stage1 auto-off RunIngest error defers awaiting-ingest",
				archived:        false,
				ingestErr:       errors.New("db locked"),
				wantIngestCalls: 1,
				wantDeferredKey: "awaiting-ingest",
				wantDeferredVal: 1,
				wantErr:         true,
			},
			{
				name:            "stage2 auto-off RunIngest error defers awaiting-ingest",
				archived:        true,
				ingestErr:       errors.New("db locked"),
				wantIngestCalls: 1,
				wantDeferredKey: "awaiting-ingest",
				wantDeferredVal: 1,
				wantErr:         true,
			},
			{
				name:            "auto-on RunIngest error defers awaiting-ingest",
				autoOn:          true,
				archived:        true,
				dreamWM:         now,
				ingestErr:       errors.New("db locked"),
				wantIngestCalls: 1,
				wantDeferredKey: "awaiting-ingest",
				wantDeferredVal: 1,
				wantErr:         true,
			},
			{
				name:            "processOrphan RunIngest error defers awaiting-ingest",
				orphan:          true,
				archived:        true,
				ingestErr:       errors.New("db locked"),
				wantIngestCalls: 1,
				wantDeferredKey: "awaiting-ingest",
				wantDeferredVal: 1,
				wantErr:         true,
			},
			{
				name:            "dry-run stage2 auto-off never calls RunIngest",
				dryRun:          true,
				archived:        true,
				afterIngest:     recent,
				wantIngestCalls: 0,
				wantDel:         1,
			},
			{
				name:            "dry-run stage1 auto-off never calls RunIngest",
				dryRun:          true,
				archived:        false,
				afterIngest:     recent,
				wantIngestCalls: 0,
				wantArch:        1,
			},
			{
				name:            "dry-run auto-on never calls RunIngest",
				autoOn:          true,
				dryRun:          true,
				archived:        true,
				afterIngest:     recent,
				dreamWM:         now,
				wantIngestCalls: 0,
				wantDel:         1,
			},
			{
				name:            "dry-run processOrphan never calls RunIngest",
				dryRun:          true,
				orphan:          true,
				archived:        true,
				afterIngest:     recent,
				wantIngestCalls: 0,
				wantOrph:        1,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				const targetID = "target-conv"
				cli := &fakeClient{top: []Conversation{makeConv("anchor", "p", now, false)}}
				st := &fakeStore{
					autoOn:    tc.autoOn,
					ingested:  map[string]time.Time{targetID: d19},
					ingestErr: tc.ingestErr,
					roots: map[string]struct {
						root      string
						exists    bool
						ephemeral bool
					}{
						targetID: {"/ws/p", true, false},
					},
					dreamWM: map[string]time.Time{"/ws/p": tc.dreamWM},
					retroWM: map[string]struct {
						retro   time.Time
						pending bool
						mem     time.Time
					}{
						"/ws/p": {retro: now},
					},
				}
				if !tc.afterIngest.IsZero() {
					st.afterIngest = map[string]time.Time{targetID: tc.afterIngest}
				}
				if tc.orphan {
					cli.byID = map[string]Conversation{targetID: makeEmpty(targetID, tc.archived)}
					st.orphans = []string{targetID}
				} else {
					cli.top = append(cli.top, makeEmpty(targetID, tc.archived))
				}

				sum, err := Prune(context.Background(), PruneOptions{
					Home:   t.TempDir(),
					Client: cli,
					Store:  st,
					Now:    func() time.Time { return now },
					DryRun: tc.dryRun,
				})
				if (err != nil) != tc.wantErr {
					t.Fatalf("err = %v, wantErr=%v (sum=%+v)", err, tc.wantErr, sum)
				}
				if st.ingestCalls != tc.wantIngestCalls {
					t.Fatalf("ingestCalls = %d, want %d (sum=%+v)", st.ingestCalls, tc.wantIngestCalls, sum)
				}
				if sum.Archived != tc.wantArch || sum.Deleted != tc.wantDel || sum.OrphansDeleted != tc.wantOrph {
					t.Fatalf("sum = %+v, want archived=%d deleted=%d orphans=%d",
						sum, tc.wantArch, tc.wantDel, tc.wantOrph)
				}
				if tc.wantDeferredKey != "" && sum.Deferred[tc.wantDeferredKey] != tc.wantDeferredVal {
					t.Fatalf("deferred[%q] = %d, want %d (all=%+v)",
						tc.wantDeferredKey, sum.Deferred[tc.wantDeferredKey], tc.wantDeferredVal, sum.Deferred)
				}
			})
		}
	})

	t.Run("IngestedThrough error or invalid timestamp fails closed", func(t *testing.T) {
		t.Parallel()
		futureTS := now.Add(10 * time.Minute)
		pre1970 := time.Date(1969, 12, 31, 23, 59, 59, 0, time.UTC)

		cases := []struct {
			name        string
			archived    bool
			orphan      bool
			force       bool
			ingestedTS  time.Time
			ingestedErr error
			wantArch    int
			wantDel     int
			wantOrph    int
			wantInvalid int
		}{
			{
				name:        "IngestedThrough error + auto-off stage1 -> invalid-timestamp",
				archived:    false,
				ingestedErr: errors.New("sqlite busy"),
				wantInvalid: 1,
			},
			{
				name:        "IngestedThrough error + auto-off stage2 -> invalid-timestamp",
				archived:    true,
				ingestedErr: errors.New("sqlite busy"),
				wantInvalid: 1,
			},
			{
				name:        "IngestedThrough error + force stage1 -> invalid-timestamp",
				archived:    false,
				force:       true,
				ingestedErr: errors.New("sqlite busy"),
				wantInvalid: 1,
			},
			{
				name:        "IngestedThrough error + force stage2 -> invalid-timestamp",
				archived:    true,
				force:       true,
				ingestedErr: errors.New("sqlite busy"),
				wantInvalid: 1,
			},
			{
				name:        "IngestedThrough error + force orphan -> zero orphan delete",
				orphan:      true,
				archived:    true,
				force:       true,
				ingestedErr: errors.New("sqlite busy"),
			},
			{
				name:        "future-skewed IngestedThrough + auto-off stage1 -> invalid-timestamp",
				archived:    false,
				ingestedTS:  futureTS,
				wantInvalid: 1,
			},
			{
				name:        "future-skewed IngestedThrough + force stage2 -> invalid-timestamp",
				archived:    true,
				force:       true,
				ingestedTS:  futureTS,
				wantInvalid: 1,
			},
			{
				name:       "future-skewed IngestedThrough + force orphan -> zero orphan delete",
				orphan:     true,
				archived:   true,
				force:      true,
				ingestedTS: futureTS,
			},
			{
				name:        "pre-1970 IngestedThrough + force stage2 -> invalid-timestamp",
				archived:    true,
				force:       true,
				ingestedTS:  pre1970,
				wantInvalid: 1,
			},
			{
				name:     "zero IngestedThrough (un-ingested) + auto-off stage1 -> archived",
				archived: false,
				wantArch: 1,
			},
			{
				name:     "zero IngestedThrough (un-ingested) + force stage2 -> deleted",
				archived: true,
				force:    true,
				wantDel:  1,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				const targetID = "bad-ing-conv"
				cli := &fakeClient{top: []Conversation{makeConv("anchor", "p", now, false)}}
				base := &fakeStore{
					autoOn:   false,
					ingested: map[string]time.Time{},
				}
				if !tc.ingestedTS.IsZero() {
					base.ingested[targetID] = tc.ingestedTS
				}
				st := &ingestedErrStore{fakeStore: base, ingestedErr: map[string]error{}}
				if tc.ingestedErr != nil {
					st.ingestedErr[targetID] = tc.ingestedErr
				}
				if tc.orphan {
					cli.byID = map[string]Conversation{targetID: makeEmpty(targetID, tc.archived)}
					base.orphans = []string{targetID}
				} else {
					cli.top = append(cli.top, makeEmpty(targetID, tc.archived))
				}

				sum, err := Prune(context.Background(), PruneOptions{
					Home:   t.TempDir(),
					Client: cli,
					Store:  st,
					Now:    func() time.Time { return now },
					Force:  tc.force,
				})
				if err != nil {
					t.Fatalf("Prune: %v (sum=%+v)", err, sum)
				}
				if sum.Archived != tc.wantArch || sum.Deleted != tc.wantDel ||
					sum.OrphansDeleted != tc.wantOrph || sum.Protected["invalid-timestamp"] != tc.wantInvalid {
					t.Fatalf("sum = %+v, want archived=%d deleted=%d orphans=%d invalid-timestamp=%d",
						sum, tc.wantArch, tc.wantDel, tc.wantOrph, tc.wantInvalid)
				}
			})
		}
	})
}

func TestPrunePrePartitionIngestSkipsProtected(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	d2p5 := now.Add(-60*time.Hour + 250*time.Millisecond)
	d3 := now.Add(-72*time.Hour + 500*time.Millisecond)
	d4 := now.Add(-96*time.Hour + 100*time.Millisecond)
	d5 := now.Add(-120*time.Hour + 100*time.Millisecond)
	d16 := now.Add(-16*24*time.Hour + 250*time.Millisecond)
	d19 := now.Add(-19*24*time.Hour + 500*time.Millisecond)
	d22 := now.Add(-22*24*time.Hour + 100*time.Millisecond)
	d25 := now.Add(-25*24*time.Hour + 100*time.Millisecond)

	t.Run("protected stale empty-updateTime conversations skip RunIngest", func(t *testing.T) {
		t.Parallel()
		makeProt := func(mod func(*Conversation)) Conversation {
			c := makeEmptyUpdateConv("prot-empty", "proj1", d5, false)
			mod(&c)
			return c
		}
		curChildRoot := makeConv("cur-child", "proj1", now, false)
		curChildRoot.Metadata.RootConversationID = "prot-empty"
		curChildSibling := makeConv("cur-child", "proj1", now, false)
		curChildSibling.Metadata.RootConversationID = "root-shared"

		cases := []struct {
			name          string
			conv          Conversation
			currentConvID string
			currentRootID string
			resolvedRoot  string
			byID          map[string]Conversation
			ingested      map[string]time.Time
			wantReason    string
		}{
			{
				name:       "pinned",
				conv:       makeProt(func(c *Conversation) { c.Annotations.Pinned = true }),
				wantReason: "pinned",
			},
			{
				name:       "starred",
				conv:       makeProt(func(c *Conversation) { c.Annotations.Starred = true }),
				wantReason: "starred",
			},
			{
				name:       "keep-tag annotations",
				conv:       makeProt(func(c *Conversation) { c.Annotations.Tags = []string{"Keep"} }),
				wantReason: "keep-tag",
			},
			{
				name:       "keep-tag metadata no-prune",
				conv:       makeProt(func(c *Conversation) { c.Metadata.Tags = []string{"NO-PRUNE"} }),
				wantReason: "keep-tag",
			},
			{
				name:       "running",
				conv:       makeProt(func(c *Conversation) { c.State.RunState = "RUN_STATE_RUNNING" }),
				wantReason: "running",
			},
			{
				name:          "current-session direct ID",
				conv:          makeProt(func(*Conversation) {}),
				currentConvID: "prot-empty",
				wantReason:    "current-session",
			},
			{
				name:          "current-session explicit root ID",
				conv:          makeProt(func(*Conversation) {}),
				currentRootID: "prot-empty",
				resolvedRoot:  "prot-empty",
				wantReason:    "current-session",
			},
			{
				name:          "current-session resolved root ID",
				conv:          makeProt(func(*Conversation) {}),
				currentConvID: "cur-child",
				resolvedRoot:  "prot-empty",
				byID:          map[string]Conversation{"cur-child": curChildRoot},
				wantReason:    "current-session",
			},
			{
				name: "current-session resolved sibling root ID",
				conv: makeProt(func(c *Conversation) {
					c.Metadata.RootConversationID = "root-shared"
				}),
				currentConvID: "cur-child",
				resolvedRoot:  "root-shared",
				byID:          map[string]Conversation{"cur-child": curChildSibling},
				wantReason:    "current-session",
			},
			{
				name:       "invalid-id",
				conv:       makeEmptyUpdateConv("../escape", "proj1", d5, false),
				wantReason: "invalid-id",
			},
			{
				name:       "invalid-timestamp malformed createTime",
				conv:       makeProt(func(c *Conversation) { c.Metadata.CreateTime = "not-a-time" }),
				wantReason: "invalid-timestamp",
			},
			{
				name:       "invalid-timestamp future ingestedThrough",
				conv:       makeProt(func(*Conversation) {}),
				ingested:   map[string]time.Time{"prot-empty": now.Add(10 * time.Minute)},
				wantReason: "invalid-timestamp",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				top := []Conversation{
					makeConv("conv-latest", "proj1", d3, false),
					makeConv("conv-old", "proj1", d4, false),
					tc.conv,
				}
				cli := &fakeClient{top: top, byID: tc.byID}
				st := &fakeStore{
					autoOn:    false,
					ingested:  tc.ingested,
					ingestErr: errors.New("unexpected RunIngest"),
				}
				opts := PruneOptions{
					Home:          t.TempDir(),
					Client:        cli,
					Store:         st,
					Now:           func() time.Time { return now },
					CurrentConvID: tc.currentConvID,
					CurrentRootID: tc.currentRootID,
				}
				if retNeedsPrePartitionIngest(opts, top, now, tc.resolvedRoot, 72*time.Hour, 14*24*time.Hour) {
					t.Fatal("retNeedsPrePartitionIngest = true, want false")
				}
				sum, err := Prune(context.Background(), opts)
				if err != nil {
					t.Fatalf("Prune: %v (sum=%+v)", err, sum)
				}
				if st.ingestCalls != 0 {
					t.Fatalf("ingestCalls = %d, want 0 (sum=%+v)", st.ingestCalls, sum)
				}
				if sum.Archived != 1 || len(cli.archived) != 1 || cli.archived[0] != "conv-old" {
					t.Fatalf("archived=%v sum=%+v, want [conv-old]", cli.archived, sum)
				}
				if sum.Protected[tc.wantReason] != 1 || sum.Protected["latest-in-project"] != 1 {
					t.Fatalf("protected = %+v, want %s=1 and latest-in-project=1", sum.Protected, tc.wantReason)
				}
			})
		}
	})

	t.Run("protected candidate-age thread does not pair with non-candidate stale empty-updateTime", func(t *testing.T) {
		t.Parallel()
		cPinned := makeConv("conv-pin", "proj1", d4, false)
		cPinned.Annotations.Pinned = true
		cArchNotDel := makeEmptyUpdateConv("conv-arch-young", "proj1", d5, true)
		top := []Conversation{cPinned, cArchNotDel}
		cli := &fakeClient{top: top}
		st := &fakeStore{autoOn: false, ingestErr: errors.New("unexpected RunIngest")}
		opts := PruneOptions{
			Home:   t.TempDir(),
			Client: cli,
			Store:  st,
			Now:    func() time.Time { return now },
		}
		if retNeedsPrePartitionIngest(opts, top, now, "", 72*time.Hour, 14*24*time.Hour) {
			t.Fatal("retNeedsPrePartitionIngest = true, want false")
		}
		sum, err := Prune(context.Background(), opts)
		if err != nil {
			t.Fatalf("Prune: %v (sum=%+v)", err, sum)
		}
		if st.ingestCalls != 0 || sum.Archived != 0 || sum.Deleted != 0 {
			t.Fatalf("ingestCalls=%d sum=%+v, want 0 ingest calls and zero mutations", st.ingestCalls, sum)
		}
	})

	t.Run("from-hook with protected stale empty-updateTime skips RunIngest", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		cfg := DefaultConfig()
		cfg.Enabled = true
		if err := SaveConfig(home, cfg); err != nil {
			t.Fatal(err)
		}
		cPin := makeEmptyUpdateConv("prot-pin", "proj1", d5, false)
		cPin.Annotations.Pinned = true
		top := []Conversation{
			makeConv("conv-latest", "proj1", d3, false),
			makeConv("conv-old", "proj1", d4, false),
			cPin,
		}
		cli := &fakeClient{top: top}
		st := &fakeStore{autoOn: false, ingestErr: errors.New("unexpected RunIngest")}
		sum, err := Prune(context.Background(), PruneOptions{
			Home: home, Client: cli, Store: st, Now: func() time.Time { return now }, FromHook: true,
		})
		if err != nil {
			t.Fatalf("Prune(from-hook): %v (sum=%+v)", err, sum)
		}
		if st.ingestCalls != 0 || sum.Archived != 1 || sum.Protected["pinned"] != 1 {
			t.Fatalf("ingestCalls=%d sum=%+v, want ingestCalls=0 archived=1 pinned=1", st.ingestCalls, sum)
		}
	})

	t.Run("unprotected stale empty-updateTime with candidate-age triggers RunIngest across stages", func(t *testing.T) {
		t.Parallel()
		makeReadyStore := func(autoOn bool, ingested, afterIngest map[string]time.Time) *fakeStore {
			return &fakeStore{
				autoOn:      autoOn,
				ingested:    ingested,
				afterIngest: afterIngest,
				roots: map[string]struct {
					root      string
					exists    bool
					ephemeral bool
				}{
					"conv-a": {"/ws/proj1", true, false},
					"conv-b": {"/ws/proj1", true, false},
				},
				dreamWM: map[string]time.Time{"/ws/proj1": now},
				retroWM: map[string]struct {
					retro   time.Time
					pending bool
					mem     time.Time
				}{"/ws/proj1": {retro: now}},
			}
		}

		for _, autoOn := range []bool{false, true} {
			mode := map[bool]string{false: "auto-off", true: "auto-on"}[autoOn]

			t.Run("stage1 "+mode, func(t *testing.T) {
				t.Parallel()
				cPin := makeEmptyUpdateConv("conv-pin", "proj1", d5, false)
				cPin.Annotations.Pinned = true
				top := []Conversation{
					makeConv("conv-a", "proj1", d3, false),
					cPin,
					makeEmptyUpdateConv("conv-b", "proj1", d5, false),
				}
				cli := &fakeClient{top: top}
				st := makeReadyStore(autoOn,
					map[string]time.Time{"conv-a": d3, "conv-b": d5},
					map[string]time.Time{"conv-b": d2p5},
				)
				opts := PruneOptions{
					Home: t.TempDir(), Client: cli, Store: st, Now: func() time.Time { return now },
				}
				if !retNeedsPrePartitionIngest(opts, top, now, "", 72*time.Hour, 14*24*time.Hour) {
					t.Fatal("retNeedsPrePartitionIngest = false, want true")
				}
				sum, err := Prune(context.Background(), opts)
				if err != nil {
					t.Fatalf("Prune: %v (sum=%+v)", err, sum)
				}
				if st.ingestCalls != 1 || sum.Archived != 1 || sum.Protected["latest-in-project"] != 1 || sum.Protected["pinned"] != 1 {
					t.Fatalf("ingestCalls=%d sum=%+v, want ingestCalls=1 archived=1 latest=1 pinned=1", st.ingestCalls, sum)
				}
				if len(cli.archived) != 1 || cli.archived[0] != "conv-a" {
					t.Fatalf("archived = %v, want [conv-a] (conv-b must win latest-in-project)", cli.archived)
				}
			})

			t.Run("stage2 "+mode, func(t *testing.T) {
				t.Parallel()
				cPin := makeEmptyUpdateConv("conv-pin", "proj1", d25, true)
				cPin.Annotations.Pinned = true
				top := []Conversation{
					makeConv("conv-a", "proj1", d19, true),
					cPin,
					makeEmptyUpdateConv("conv-b", "proj1", d25, true),
				}
				cli := &fakeClient{top: top}
				st := makeReadyStore(autoOn,
					map[string]time.Time{"conv-a": d19, "conv-b": d22},
					map[string]time.Time{"conv-b": d16},
				)
				opts := PruneOptions{
					Home: t.TempDir(), Client: cli, Store: st, Now: func() time.Time { return now },
				}
				if !retNeedsPrePartitionIngest(opts, top, now, "", 72*time.Hour, 14*24*time.Hour) {
					t.Fatal("retNeedsPrePartitionIngest = false, want true")
				}
				sum, err := Prune(context.Background(), opts)
				if err != nil {
					t.Fatalf("Prune: %v (sum=%+v)", err, sum)
				}
				if st.ingestCalls != 1 || sum.Deleted != 1 || sum.Protected["latest-in-project"] != 1 || sum.Protected["pinned"] != 1 {
					t.Fatalf("ingestCalls=%d sum=%+v, want ingestCalls=1 deleted=1 latest=1 pinned=1", st.ingestCalls, sum)
				}
				if len(cli.deleted) != 1 || cli.deleted[0] != "conv-a" {
					t.Fatalf("deleted = %v, want [conv-a] (conv-b must win latest-in-project)", cli.deleted)
				}
			})
		}
	})
}
