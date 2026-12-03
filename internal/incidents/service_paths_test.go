package incidents

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

var errStore = errors.New("store down")

// scriptedStore is an in-memory Store for the service's paths: it hands
// back what the test put in, and fails the failAt-th call (1-based, 0 for
// the first) of the method named fail with errStore.
type scriptedStore struct {
	fail   string
	failAt int
	calls  map[string]int

	updates    map[uuid.UUID][]Update
	compPages  map[uuid.UUID]uuid.UUID
	alertHost  *uuid.UUID
	components []ComponentRef

	created  []Incident
	inserted []Update
	edited   []Update
	statuses []Status
	query    PageQuery
}

func newScripted() *scriptedStore {
	return &scriptedStore{calls: map[string]int{}, updates: map[uuid.UUID][]Update{}, compPages: map[uuid.UUID]uuid.UUID{}}
}

func (s *scriptedStore) hit(name string) error {
	s.calls[name]++
	if name == s.fail && (s.failAt == 0 || s.calls[name] == s.failAt) {
		return errStore
	}
	return nil
}

func (s *scriptedStore) InTx(ctx context.Context, _ uuid.UUID, fn func(ctx context.Context) error) error {
	if err := s.hit("InTx"); err != nil {
		return err
	}
	return fn(ctx)
}

func (s *scriptedStore) Lock(context.Context, uuid.UUID, uuid.UUID) error { return s.hit("Lock") }

func (s *scriptedStore) Create(_ context.Context, inc Incident) error {
	if err := s.hit("Create"); err != nil {
		return err
	}
	s.created = append(s.created, inc)
	return nil
}

func (s *scriptedStore) Get(_ context.Context, _, id uuid.UUID) (Incident, error) {
	if err := s.hit("Get"); err != nil {
		return Incident{}, err
	}
	for _, inc := range s.created {
		if inc.ID == id {
			return inc, nil
		}
	}
	return Incident{ID: id, Title: "stored"}, nil
}

func (s *scriptedStore) List(context.Context, uuid.UUID, Filter, int) ([]Incident, error) {
	return nil, s.hit("List")
}

func (s *scriptedStore) SetSettings(context.Context, uuid.UUID, uuid.UUID, string, Impact, time.Time) error {
	return s.hit("SetSettings")
}

func (s *scriptedStore) SetStatus(_ context.Context, _, _ uuid.UUID, st Status, _ *time.Time, _ time.Time) error {
	if err := s.hit("SetStatus"); err != nil {
		return err
	}
	s.statuses = append(s.statuses, st)
	return nil
}

func (s *scriptedStore) Delete(context.Context, uuid.UUID, uuid.UUID) error { return s.hit("Delete") }

func (s *scriptedStore) SetLinks(context.Context, uuid.UUID, uuid.UUID, []uuid.UUID, []uuid.UUID) error {
	return s.hit("SetLinks")
}

func (s *scriptedStore) ComponentPages(_ context.Context, _ uuid.UUID, ids []uuid.UUID) (map[uuid.UUID]uuid.UUID, error) {
	if err := s.hit("ComponentPages"); err != nil {
		return nil, err
	}
	out := map[uuid.UUID]uuid.UUID{}
	for _, id := range ids {
		if p, ok := s.compPages[id]; ok {
			out[id] = p
		}
	}
	return out, nil
}

func (s *scriptedStore) InsertUpdate(_ context.Context, _ uuid.UUID, u Update) error {
	if err := s.hit("InsertUpdate"); err != nil {
		return err
	}
	s.inserted = append(s.inserted, u)
	s.updates[u.IncidentID] = append(s.updates[u.IncidentID], u)
	return nil
}

func (s *scriptedStore) Updates(_ context.Context, _ uuid.UUID, ids []uuid.UUID) (map[uuid.UUID][]Update, error) {
	if err := s.hit("Updates"); err != nil {
		return nil, err
	}
	out := map[uuid.UUID][]Update{}
	for _, id := range ids {
		out[id] = s.updates[id]
	}
	return out, nil
}

func (s *scriptedStore) EditUpdate(_ context.Context, _ uuid.UUID, u Update) error {
	if err := s.hit("EditUpdate"); err != nil {
		return err
	}
	s.edited = append(s.edited, u)
	return nil
}

func (s *scriptedStore) DeleteUpdate(context.Context, uuid.UUID, uuid.UUID, uuid.UUID) error {
	return s.hit("DeleteUpdate")
}

func (s *scriptedStore) ComponentsForTargets(context.Context, uuid.UUID, []uuid.UUID, []uuid.UUID) ([]ComponentRef, error) {
	if err := s.hit("ComponentsForTargets"); err != nil {
		return nil, err
	}
	return s.components, nil
}

func (s *scriptedStore) AlertHost(context.Context, uuid.UUID, uuid.UUID) (*uuid.UUID, error) {
	if err := s.hit("AlertHost"); err != nil {
		return nil, err
	}
	return s.alertHost, nil
}

func (s *scriptedStore) PageIncidents(_ context.Context, _, _ uuid.UUID, q PageQuery) (PageRead, error) {
	s.query = q
	return PageRead{}, s.hit("PageIncidents")
}

// scriptedMembers is a Membership that fails when err is set.
type scriptedMembers struct {
	groups, hosts []uuid.UUID
	err           error
}

func (m scriptedMembers) GroupsForHost(context.Context, uuid.UUID, uuid.UUID) ([]uuid.UUID, error) {
	return m.groups, m.err
}

func (m scriptedMembers) GroupMembers(context.Context, uuid.UUID, uuid.UUID) ([]uuid.UUID, error) {
	return m.hosts, m.err
}

var t0 = time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

// onePage is the one status page an incident needs.
var onePage = []uuid.UUID{uuid.New()}

func fixedClock() Option { return WithClock(func() time.Time { return t0 }) }

// withIncident seeds one incident with an opening update and returns its id
// and the update's id.
func withIncident(s *scriptedStore) (uuid.UUID, uuid.UUID) {
	id, first := uuid.New(), uuid.New()
	s.updates[id] = []Update{{ID: first, IncidentID: id, Status: StatusInvestigating, Body: "opened", CreatedAt: t0.Add(-time.Hour)}}
	return id, first
}

// TestServiceRefusesInvalidInputBeforeTheStore: every write validates
// before it opens a transaction, so a refused input never reaches the store.
func TestServiceRefusesInvalidInputBeforeTheStore(t *testing.T) {
	ctx, org, id := context.Background(), uuid.New(), uuid.New()
	valid := Input{Title: "t", Impact: ImpactDegraded, Status: StatusInvestigating, Body: "b"}
	cases := []struct {
		name string
		call func(*Service) error
	}{
		{"list with an unknown status", func(s *Service) error {
			_, err := s.List(ctx, org, Filter{Status: "sleeping"})
			return err
		}},
		{"create without a title", func(s *Service) error {
			in := valid
			in.Title = " "
			_, err := s.Create(ctx, org, nil, in)
			return err
		}},
		{"update with an unknown impact", func(s *Service) error {
			_, _, err := s.Update(ctx, org, id, Settings{Title: "t", Impact: "meh"})
			return err
		}},
		{"post an unknown status", func(s *Service) error {
			_, _, err := s.PostUpdate(ctx, org, id, nil, "sleeping", "b")
			return err
		}},
		{"post an empty body", func(s *Service) error {
			_, _, err := s.PostUpdate(ctx, org, id, nil, StatusIdentified, "  \r\n ")
			return err
		}},
		{"edit to a body with a control character", func(s *Service) error {
			_, _, err := s.EditUpdate(ctx, org, id, uuid.New(), nil, "bad\x00")
			return err
		}},
		{"suggest from nothing", func(s *Service) error {
			_, err := s.Suggest(ctx, org, nil, nil, nil)
			return err
		}},
		{"suggest from a host and a group", func(s *Service) error {
			h, g := uuid.New(), uuid.New()
			_, err := s.Suggest(ctx, org, &h, &g, nil)
			return err
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			st := newScripted()
			err := c.call(NewService(st, scriptedMembers{}, fixedClock()))
			if !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("err = %v, want ErrInvalidInput", err)
			}
			if len(st.calls) != 0 {
				t.Fatalf("store calls %v, want none", st.calls)
			}
		})
	}
}

// TestServiceHandsStoreFailuresBack: a failing store call ends the
// operation with that error. The service adds no context of its own — the
// store wraps (backlog 7.128 tracks the store methods that do not) — so
// each row checks the error is the store's, unchanged.
func TestServiceHandsStoreFailuresBack(t *testing.T) {
	ctx, org := context.Background(), uuid.New()
	comp, page := uuid.New(), uuid.New()
	cases := []struct {
		name   string
		fail   string
		failAt int
		call   func(*Service, *scriptedStore) error
	}{
		{"create: components", "ComponentPages", 0, func(s *Service, st *scriptedStore) error {
			_, err := s.Create(ctx, org, nil, Input{Title: "t", Impact: ImpactOutage, Status: StatusInvestigating, Body: "b", PageIDs: []uuid.UUID{page}, ComponentIDs: []uuid.UUID{comp}})
			return err
		}},
		{"create: row", "Create", 0, createCall(ctx, org)},
		{"create: first update", "InsertUpdate", 0, createCall(ctx, org)},
		{"create: links", "SetLinks", 0, createCall(ctx, org)},
		{"create: transaction", "InTx", 0, createCall(ctx, org)},
		{"update: lock", "Lock", 0, updateCall(ctx, org)},
		{"update: read before", "Get", 0, updateCall(ctx, org)},
		{"update: settings", "SetSettings", 0, updateCall(ctx, org)},
		{"update: components", "ComponentPages", 0, func(s *Service, st *scriptedStore) error {
			_, _, err := s.Update(ctx, org, uuid.New(), Settings{Title: "t", Impact: ImpactOutage, PageIDs: []uuid.UUID{page}, ComponentIDs: []uuid.UUID{comp}})
			return err
		}},
		{"update: transaction", "InTx", 0, updateCall(ctx, org)},
		{"delete: lock", "Lock", 0, deleteCall(ctx, org)},
		{"delete: read", "Get", 0, deleteCall(ctx, org)},
		{"delete: row", "Delete", 0, deleteCall(ctx, org)},
		{"post: lock", "Lock", 0, postCall(ctx, org)},
		{"post: read updates", "Updates", 1, postCall(ctx, org)},
		{"post: insert", "InsertUpdate", 0, postCall(ctx, org)},
		{"post: settle reads updates", "Updates", 2, postCall(ctx, org)},
		{"post: settle sets status", "SetStatus", 0, postCall(ctx, org)},
		{"edit: lock", "Lock", 0, editCall(ctx, org)},
		{"edit: read updates", "Updates", 0, editCall(ctx, org)},
		{"edit: write", "EditUpdate", 0, editCall(ctx, org)},
		{"delete update: lock", "Lock", 0, deleteUpdateCall(ctx, org)},
		{"delete update: read updates", "Updates", 1, deleteUpdateCall(ctx, org)},
		{"delete update: row", "DeleteUpdate", 0, deleteUpdateCall(ctx, org)},
		{"delete update: settle", "SetStatus", 0, deleteUpdateCall(ctx, org)},
		{"suggest: alert host", "AlertHost", 0, func(s *Service, _ *scriptedStore) error {
			a := uuid.New()
			_, err := s.Suggest(ctx, org, nil, nil, &a)
			return err
		}},
		{"suggest: components", "ComponentsForTargets", 0, func(s *Service, _ *scriptedStore) error {
			g := uuid.New()
			_, err := s.Suggest(ctx, org, nil, &g, nil)
			return err
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			st := newScripted()
			st.compPages[comp] = page
			st.fail, st.failAt = c.fail, c.failAt
			err := c.call(NewService(st, scriptedMembers{}, fixedClock()), st)
			if !errors.Is(err, errStore) {
				t.Fatalf("err = %v, want the store's error", err)
			}
		})
	}
}

func createCall(ctx context.Context, org uuid.UUID) func(*Service, *scriptedStore) error {
	return func(s *Service, _ *scriptedStore) error {
		_, err := s.Create(ctx, org, nil, Input{Title: "t", Impact: ImpactOutage, Status: StatusInvestigating, Body: "b", PageIDs: onePage})
		return err
	}
}

func updateCall(ctx context.Context, org uuid.UUID) func(*Service, *scriptedStore) error {
	return func(s *Service, _ *scriptedStore) error {
		_, _, err := s.Update(ctx, org, uuid.New(), Settings{Title: "t", Impact: ImpactOutage, PageIDs: onePage})
		return err
	}
}

func deleteCall(ctx context.Context, org uuid.UUID) func(*Service, *scriptedStore) error {
	return func(s *Service, _ *scriptedStore) error {
		_, err := s.Delete(ctx, org, uuid.New())
		return err
	}
}

func postCall(ctx context.Context, org uuid.UUID) func(*Service, *scriptedStore) error {
	return func(s *Service, st *scriptedStore) error {
		id, _ := withIncident(st)
		_, _, err := s.PostUpdate(ctx, org, id, nil, StatusIdentified, "found it")
		return err
	}
}

func editCall(ctx context.Context, org uuid.UUID) func(*Service, *scriptedStore) error {
	return func(s *Service, st *scriptedStore) error {
		id, first := withIncident(st)
		_, _, err := s.EditUpdate(ctx, org, id, first, nil, "reworded")
		return err
	}
}

func deleteUpdateCall(ctx context.Context, org uuid.UUID) func(*Service, *scriptedStore) error {
	return func(s *Service, st *scriptedStore) error {
		id, _ := withIncident(st)
		second := Update{ID: uuid.New(), IncidentID: id, Status: StatusResolved, Body: "done", CreatedAt: t0}
		st.updates[id] = append(st.updates[id], second)
		_, err := s.DeleteUpdate(ctx, org, id, second.ID)
		return err
	}
}

// TestSuggestHandsMembershipFailuresBack: a host's groups are wrapped with
// context, a group's members are handed back as they are (they carry
// ErrNotFound for an unknown group).
func TestSuggestHandsMembershipFailuresBack(t *testing.T) {
	ctx, org := context.Background(), uuid.New()
	h, g := uuid.New(), uuid.New()
	s := NewService(newScripted(), scriptedMembers{err: errStore})

	_, err := s.Suggest(ctx, org, &h, nil, nil)
	if !errors.Is(err, errStore) || !strings.HasPrefix(err.Error(), "groups of host: ") {
		t.Fatalf("host: err = %v, want the membership error under %q", err, "groups of host: ")
	}
	if _, err := s.Suggest(ctx, org, nil, &g, nil); !errors.Is(err, errStore) {
		t.Fatalf("group: err = %v, want the membership error", err)
	}
}

// TestCreateResolvedStampsTheResolution: an incident opened as resolved
// (a post-mortem entry) is resolved at its creation time.
func TestCreateResolvedStampsTheResolution(t *testing.T) {
	st := newScripted()
	_, err := NewService(st, nil, fixedClock()).Create(context.Background(), uuid.New(), nil,
		Input{Title: "Past outage", Impact: ImpactOutage, Status: StatusResolved, Body: "it happened", PageIDs: onePage})
	if err != nil {
		t.Fatal(err)
	}
	if len(st.created) != 1 {
		t.Fatalf("created %d incidents, want 1", len(st.created))
	}
	inc := st.created[0]
	if inc.ResolvedAt == nil || !inc.ResolvedAt.Equal(t0) {
		t.Fatalf("resolved_at = %v, want %v", inc.ResolvedAt, t0)
	}
	if len(st.inserted) != 1 || st.inserted[0].Status != StatusResolved {
		t.Fatalf("first update %+v, want one resolved update", st.inserted)
	}
}

// TestPostUpdateNeverPrecedesTheNewest: with a clock that lags behind the
// newest update, the new one is stamped a microsecond after it (fix round
// 1, finding 4) and the incident takes its status.
func TestPostUpdateNeverPrecedesTheNewest(t *testing.T) {
	st := newScripted()
	id, _ := withIncident(st)
	newest := t0.Add(time.Hour)
	st.updates[id] = append(st.updates[id], Update{ID: uuid.New(), IncidentID: id, Status: StatusIdentified, Body: "b", CreatedAt: newest})

	_, u, err := NewService(st, nil, fixedClock()).PostUpdate(context.Background(), uuid.New(), id, nil, StatusMonitoring, "watching")
	if err != nil {
		t.Fatal(err)
	}
	if want := newest.Add(time.Microsecond); !u.CreatedAt.Equal(want) {
		t.Fatalf("created_at = %v, want %v", u.CreatedAt, want)
	}
	if len(st.statuses) != 1 || st.statuses[0] != StatusMonitoring {
		t.Fatalf("statuses %v, want [monitoring]", st.statuses)
	}
}

// TestEditUpdateOfAnUnknownUpdateIsNotFound: an update id the incident
// does not have is ErrNotFound and nothing is written.
func TestEditUpdateOfAnUnknownUpdateIsNotFound(t *testing.T) {
	st := newScripted()
	id, _ := withIncident(st)
	_, _, err := NewService(st, nil, fixedClock()).EditUpdate(context.Background(), uuid.New(), id, uuid.New(), nil, "reworded")
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
	if len(st.edited) != 0 {
		t.Fatalf("edited %v, want nothing", st.edited)
	}
}

// TestEditUpdateKeepsTimeAndStatus: an edit changes the body and records
// who and when, but not the update's time or status (plan R4).
func TestEditUpdateKeepsTimeAndStatus(t *testing.T) {
	st := newScripted()
	id, first := withIncident(st)
	by := uuid.New()
	after, before, err := NewService(st, nil, fixedClock()).EditUpdate(context.Background(), uuid.New(), id, first, &by, "reworded")
	if err != nil {
		t.Fatal(err)
	}
	if before.Body != "opened" || after.Body != "reworded" {
		t.Fatalf("bodies %q -> %q", before.Body, after.Body)
	}
	if !after.CreatedAt.Equal(before.CreatedAt) || after.Status != before.Status {
		t.Fatalf("edit moved time or status: %+v -> %+v", before, after)
	}
	if after.EditedAt == nil || !after.EditedAt.Equal(t0) || after.EditedBy == nil || *after.EditedBy != by {
		t.Fatalf("edited at %v by %v, want %v by %v", after.EditedAt, after.EditedBy, t0, by)
	}
}

// TestSuggestFromAnAlertWithoutAHostIsEmpty: an alert with no host (a
// cluster's) suggests nothing and asks no one for components.
func TestSuggestFromAnAlertWithoutAHostIsEmpty(t *testing.T) {
	st := newScripted()
	a := uuid.New()
	got, err := NewService(st, scriptedMembers{}).Suggest(context.Background(), uuid.New(), nil, nil, &a)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.PageIDs) != 0 || len(got.ComponentIDs) != 0 {
		t.Fatalf("suggestion %+v, want empty", got)
	}
	if st.calls["ComponentsForTargets"] != 0 {
		t.Fatal("components were read for an alert without a host")
	}
}

// TestPageIncidentsAsksForThePublicBounds: the public read asks the store
// for the page's limits and the past window ending now.
func TestPageIncidentsAsksForThePublicBounds(t *testing.T) {
	st := newScripted()
	since := t0.Add(-90 * 24 * time.Hour)
	if _, err := NewService(st, nil, fixedClock()).PageIncidents(context.Background(), uuid.New(), uuid.New(), since); err != nil {
		t.Fatal(err)
	}
	want := PageQuery{
		PastSince: t0.Add(-PastIncidentDays * 24 * time.Hour), TimelineSince: since,
		MaxOpen: MaxShownOpen, MaxPast: MaxShownPast, MaxTimeline: MaxTimelineIncidents, MaxUpdates: MaxShownUpdates,
	}
	if st.query != want {
		t.Fatalf("query %+v, want %+v", st.query, want)
	}
}

// failingReader is entropy that is never there.
type failingReader struct{}

func (failingReader) Read([]byte) (int, error) { return 0, errors.New("no entropy") }

// TestNewIDPanicsWithoutEntropy: an id cannot be drawn without entropy, and
// the service stops like uuid.Must rather than writing a zero id.
func TestNewIDPanicsWithoutEntropy(t *testing.T) {
	st := newScripted()
	defer func() {
		if recover() == nil {
			t.Fatal("Create did not panic")
		}
		if len(st.created) != 0 {
			t.Fatalf("created %v without an id", st.created)
		}
	}()
	_, _ = NewService(st, nil, WithRand(failingReader{})).Create(context.Background(), uuid.New(), nil,
		Input{Title: "t", Impact: ImpactOutage, Status: StatusInvestigating, Body: "b", PageIDs: onePage})
}
