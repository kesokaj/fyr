package conversations

import (
	"context"
	"errors"
	"testing"
	"time"
)

type fakeClient struct {
	top       []Conversation
	children  map[string][]Conversation
	byID      map[string]Conversation
	archived  []string
	deleted   []string
	listErr   error
	archiveEr map[string]error
	deleteEr  map[string]error
}

func (f *fakeClient) List(_ context.Context, req ListRequest) (ListResponse, error) {
	if f.listErr != nil {
		return ListResponse{}, f.listErr
	}
	if req.ParentConversationID != nil {
		return ListResponse{Conversations: f.children[*req.ParentConversationID]}, nil
	}
	return ListResponse{Conversations: f.top}, nil
}

func (f *fakeClient) Get(_ context.Context, id string) (Conversation, error) {
	if c, ok := f.byID[id]; ok {
		return c, nil
	}
	return Conversation{}, ErrNotFound
}

func (f *fakeClient) Archive(_ context.Context, id string) error {
	if err := f.archiveEr[id]; err != nil {
		return err
	}
	f.archived = append(f.archived, id)
	return nil
}

func (f *fakeClient) Delete(_ context.Context, id string) error {
	if err := f.deleteEr[id]; err != nil {
		return err
	}
	f.deleted = append(f.deleted, id)
	return nil
}

type fakeStore struct {
	autoOn  bool
	autoErr error
	roots   map[string]struct {
		root      string
		exists    bool
		ephemeral bool
	}
	ingested map[string]time.Time
	dreamWM  map[string]time.Time
	retroWM  map[string]struct {
		retro   time.Time
		pending bool
		mem     time.Time
	}
	orphans     []string
	ingestCalls int
	ingestErr   error
	afterIngest map[string]time.Time
}

func (s *fakeStore) AutoEnabled(string) (bool, error) { return s.autoOn, s.autoErr }
func (s *fakeStore) WorkspaceRoot(_, id string) (string, bool, bool, error) {
	r := s.roots[id]
	return r.root, r.exists, r.ephemeral, nil
}
func (s *fakeStore) IngestedThrough(_, id string) (time.Time, error) {
	return s.ingested[id], nil
}
func (s *fakeStore) DreamWatermark(_, root string) (time.Time, error) {
	return s.dreamWM[root], nil
}
func (s *fakeStore) AutoRetroWatermark(_, root string) (time.Time, bool, time.Time, error) {
	r := s.retroWM[root]
	return r.retro, r.pending, r.mem, nil
}
func (s *fakeStore) OrphanChildren(_ string, _ time.Time) ([]string, error) {
	return s.orphans, nil
}
func (s *fakeStore) RunIngest(string) error {
	s.ingestCalls++
	if s.ingestErr != nil {
		return s.ingestErr
	}
	for k, v := range s.afterIngest {
		if s.ingested == nil {
			s.ingested = map[string]time.Time{}
		}
		s.ingested[k] = v
	}
	return nil
}

func makeConv(id, proj string, updated time.Time, archived bool) Conversation {
	return Conversation{
		ID:          id,
		Metadata:    Metadata{ProjectID: proj, CreateTime: updated.Add(-time.Hour).Format(time.RFC3339)},
		Annotations: Annotations{Archived: archived},
		State:       ConvState{RunState: "RUN_STATE_IDLE", UpdateTime: updated.Format(time.RFC3339)},
	}
}

func TestPruneSafetyAndGroupingMatrix(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	d3 := now.Add(-72 * time.Hour)
	d20 := now.Add(-20 * 24 * time.Hour)

	cLatest := makeConv("p1-latest", "proj1", d3, false)
	cArchive := makeConv("p1-old", "proj1", d3.Add(-time.Hour), false)
	cDelete := makeConv("p1-del", "proj1", d20, true)
	cRunning := makeConv("p1-run", "proj1", d20, false)
	cRunning.State.RunState = "RUN_STATE_RUNNING"
	cCurrent := makeConv("p1-cur", "proj1", d20, false)
	cPinned := makeConv("p1-pin", "proj1", d20, true)
	cPinned.Annotations.Pinned = true
	cStarred := makeConv("p1-star", "proj1", d20, true)
	cStarred.Annotations.Starred = true
	cKeep := makeConv("p1-keep", "proj1", d20, false)
	cKeep.Annotations.Tags = []string{"Keep"}
	cNoPrune := makeConv("p1-noprune", "proj1", d20, true)
	cNoPrune.Metadata.Tags = []string{"NO-PRUNE"}
	cBadTS := makeConv("p1-badts", "proj1", now.Add(time.Hour), false)
	cStage1First := makeConv("p1-old-unarch", "proj1", d20, false)

	cli := &fakeClient{
		top: []Conversation{
			cLatest, cArchive, cDelete, cRunning, cCurrent,
			cPinned, cStarred, cKeep, cNoPrune, cBadTS, cStage1First,
		},
	}
	st := &fakeStore{
		autoOn:   false,
		ingested: map[string]time.Time{"p1-del": now},
	}

	home := t.TempDir()
	sum, err := Prune(context.Background(), PruneOptions{
		Home:          home,
		Client:        cli,
		Store:         st,
		Now:           func() time.Time { return now },
		CurrentConvID: "p1-cur",
	})
	if err != nil {
		t.Fatalf("Prune: %v", err)
	}
	if sum.Archived != 2 || sum.Deleted != 1 {
		t.Fatalf("sum = %+v, want archived=2 deleted=1", sum)
	}
	if sum.Protected["latest-in-project"] != 1 || sum.Protected["running"] != 1 ||
		sum.Protected["current-session"] != 1 || sum.Protected["pinned"] != 1 ||
		sum.Protected["starred"] != 1 || sum.Protected["keep-tag"] != 2 ||
		sum.Protected["invalid-timestamp"] != 1 {
		t.Fatalf("unexpected protected map: %+v", sum.Protected)
	}
}

func TestPruneReadinessMatrix(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	d3 := now.Add(-72 * time.Hour)
	d20 := now.Add(-20 * 24 * time.Hour)

	t.Run("auto on present workspace requires ingest dream and retro", func(t *testing.T) {
		t.Parallel()
		cNew := makeConv("new", "p", now, false)
		cArchWaitDream := makeConv("a-dream", "p", d3, false)
		cDelWaitRetro := makeConv("d-retro", "p", d20, true)
		cDelWaitMem := makeConv("d-mem", "p2", d20, true)
		cNew2 := makeConv("new2", "p2", now, false)
		cGoneOK := makeConv("gone-ok", "p3", d20, true)
		cNew3 := makeConv("new3", "p3", now, false)

		cli := &fakeClient{top: []Conversation{cNew, cArchWaitDream, cDelWaitRetro, cDelWaitMem, cNew2, cGoneOK, cNew3}}
		st := &fakeStore{
			autoOn: true,
			roots: map[string]struct {
				root      string
				exists    bool
				ephemeral bool
			}{
				"a-dream": {"/ws/p", true, false},
				"d-retro": {"/ws/p", true, false},
				"d-mem":   {"/ws/p2", true, false},
				"gone-ok": {"/ws/gone", false, false},
			},
			ingested: map[string]time.Time{"a-dream": now, "d-retro": now, "d-mem": now, "gone-ok": now},
			dreamWM:  map[string]time.Time{"/ws/p": d20, "/ws/p2": now},
			retroWM: map[string]struct {
				retro   time.Time
				pending bool
				mem     time.Time
			}{
				"/ws/p":  {retro: d20.Add(-time.Hour)},
				"/ws/p2": {retro: now, pending: true, mem: d20.Add(-time.Hour)},
			},
		}
		sum, err := Prune(context.Background(), PruneOptions{
			Home:   t.TempDir(),
			Client: cli,
			Store:  st,
			Now:    func() time.Time { return now },
		})
		if err != nil {
			t.Fatalf("Prune: %v", err)
		}
		if sum.Archived != 0 || sum.Deleted != 1 {
			t.Fatalf("sum = %+v, want archived=0 deleted=1 (gone-ok)", sum)
		}
		if sum.Deferred["awaiting-dream"] != 1 || sum.Deferred["awaiting-retro-lite"] != 2 {
			t.Fatalf("deferred = %+v", sum.Deferred)
		}
	})

	t.Run("auto off triggers RunIngest once for stage 2", func(t *testing.T) {
		t.Parallel()
		cli := &fakeClient{top: []Conversation{
			makeConv("new", "p", now, false),
			makeConv("d1", "p", d20, true),
			makeConv("d2", "p", d20.Add(-time.Hour), true),
		}}
		st := &fakeStore{
			autoOn:      false,
			ingested:    map[string]time.Time{},
			afterIngest: map[string]time.Time{"d1": now, "d2": now},
		}
		sum, err := Prune(context.Background(), PruneOptions{
			Home:   t.TempDir(),
			Client: cli,
			Store:  st,
			Now:    func() time.Time { return now },
		})
		if err != nil {
			t.Fatalf("Prune: %v", err)
		}
		if st.ingestCalls != 1 || sum.Deleted != 2 {
			t.Fatalf("ingestCalls=%d sum=%+v, want 1 and deleted=2", st.ingestCalls, sum)
		}
	})

	t.Run("auto config corrupt defers all with zero mutations", func(t *testing.T) {
		t.Parallel()
		cli := &fakeClient{top: []Conversation{
			makeConv("new", "p", now, false),
			makeConv("a1", "p", d3, false),
			makeConv("d1", "p", d20, true),
		}}
		st := &fakeStore{autoErr: errors.New("corrupt auto.json")}
		sum, err := Prune(context.Background(), PruneOptions{
			Home:   t.TempDir(),
			Client: cli,
			Store:  st,
			Now:    func() time.Time { return now },
		})
		if err == nil {
			t.Fatal("expected error on auto config corrupt")
		}
		if sum.Archived != 0 || sum.Deleted != 0 || sum.Deferred["auto-config-corrupt"] != 2 {
			t.Fatalf("sum = %+v", sum)
		}
	})

	t.Run("ingest failure defers stage 2 but allows stage 1", func(t *testing.T) {
		t.Parallel()
		cli := &fakeClient{top: []Conversation{
			makeConv("new", "p", now, false),
			makeConv("a1", "p", d3, false),
			makeConv("d1", "p", d20, true),
		}}
		st := &fakeStore{autoOn: false, ingestErr: errors.New("db locked")}
		sum, err := Prune(context.Background(), PruneOptions{
			Home:   t.TempDir(),
			Client: cli,
			Store:  st,
			Now:    func() time.Time { return now },
		})
		if err == nil {
			t.Fatal("expected error when RunIngest fails")
		}
		if sum.Archived != 1 || sum.Deleted != 0 || sum.Deferred["awaiting-ingest"] != 1 {
			t.Fatalf("sum = %+v", sum)
		}
	})
}
