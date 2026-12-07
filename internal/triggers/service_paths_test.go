package triggers_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/repos"
	"github.com/noixdev/pulsix/internal/templates"
	"github.com/noixdev/pulsix/internal/triggers"
)

var errDown = errors.New("store down")

// failingStore is the in-memory store with the methods named in fail
// answering errDown.
type failingStore struct {
	*fakeStore
	fail string
}

func (f *failingStore) Create(ctx context.Context, t triggers.Trigger, sealed []byte) (triggers.Trigger, error) {
	if f.fail == "Create" {
		return triggers.Trigger{}, errDown
	}
	return f.fakeStore.Create(ctx, t, sealed)
}

func (f *failingStore) Get(ctx context.Context, orgID, id uuid.UUID) (triggers.Trigger, error) {
	if f.fail == "Get" {
		return triggers.Trigger{}, errDown
	}
	return f.fakeStore.Get(ctx, orgID, id)
}

func (f *failingStore) List(ctx context.Context, orgID uuid.UUID, lf triggers.ListFilter) ([]triggers.Trigger, error) {
	if f.fail == "List" {
		return nil, errDown
	}
	return f.fakeStore.List(ctx, orgID, lf)
}

func (f *failingStore) Update(ctx context.Context, t triggers.Trigger, revision int64) (triggers.Trigger, error) {
	if f.fail == "Update" {
		return triggers.Trigger{}, errDown
	}
	return f.fakeStore.Update(ctx, t, revision)
}

func (f *failingStore) SetSecret(ctx context.Context, orgID, id uuid.UUID, sealed []byte) (triggers.Trigger, error) {
	if f.fail == "SetSecret" {
		return triggers.Trigger{}, errDown
	}
	return f.fakeStore.SetSecret(ctx, orgID, id, sealed)
}

func (f *failingStore) SetSecretAt(ctx context.Context, orgID, id uuid.UUID, revision int64, sealed []byte) (triggers.Trigger, error) {
	if f.fail == "SetSecretAt" {
		return triggers.Trigger{}, errDown
	}
	return f.fakeStore.SetSecretAt(ctx, orgID, id, revision, sealed)
}

func (f *failingStore) Delete(ctx context.Context, orgID, id uuid.UUID) error {
	if f.fail == "Delete" {
		return errDown
	}
	return f.fakeStore.Delete(ctx, orgID, id)
}

// failableReviews records the reviews the service closes and fails when err is
// set.
type failableReviews struct {
	enabled, deleted []uuid.UUID
	err              error
}

func (r *failableReviews) TriggerEnabled(_ context.Context, _, id, _ uuid.UUID) error {
	r.enabled = append(r.enabled, id)
	return r.err
}

func (r *failableReviews) TriggerDeleted(_ context.Context, _, id, _ uuid.UUID) error {
	r.deleted = append(r.deleted, id)
	return r.err
}

type emptyRand struct{}

func (emptyRand) Read([]byte) (int, error) { return 0, errors.New("no entropy") }

type refusingBox struct{ fakeBox }

func (refusingBox) SealAAD([]byte, []byte) ([]byte, error) { return nil, errors.New("box locked") }

// erringTemplates and erringRepos fail every read with errDown.
type erringTemplates struct{ fakeTemplates }

func (erringTemplates) Get(context.Context, uuid.UUID, uuid.UUID) (templates.Template, error) {
	return templates.Template{}, errDown
}

type erringRepos struct{}

func (erringRepos) Get(context.Context, uuid.UUID, uuid.UUID) (repos.Repo, error) {
	return repos.Repo{}, errDown
}

// serviceWith is the world's service with deps changed by edit.
func (w *world) serviceWith(edit func(*triggers.Deps)) *triggers.Service {
	d := triggers.Deps{
		Store: w.store, Templates: w.tmpls, Repos: w.repos, Secrets: w.secrets(), Scope: w.scope,
		Box: fakeBox{}, PublicURL: "https://pulsix.example.test/",
		Now: func() time.Time { return time.Date(2026, 9, 18, 10, 0, 0, 0, time.UTC) },
	}
	edit(&d)
	return triggers.NewService(d)
}

// TestReviewPassThroughs: the review steps an approval takes reach the
// trigger: listed by its template, read under lock, the reason cleared at
// the revision the approver saw (refused at another), enabled again.
func TestReviewPassThroughs(t *testing.T) {
	w := newWorld(t)
	c, err := w.svc.Create(ctx, w.org, w.actor, w.templateInput())
	if err != nil {
		t.Fatal(err)
	}
	disabled, ok, err := w.svc.DisableForReview(ctx, w.org, c.Trigger.ID)
	if err != nil || !ok || disabled.DisabledReason != triggers.DisabledForReview {
		t.Fatalf("disable for review = %+v, %v, %v", disabled, ok, err)
	}
	listed, err := w.svc.ListForReview(ctx, w.org, []uuid.UUID{w.template}, nil)
	if err != nil || len(listed) != 1 || listed[0].ID != c.Trigger.ID {
		t.Fatalf("listed for review = %+v, %v", listed, err)
	}
	if none, err := w.svc.ListForReview(ctx, w.org, []uuid.UUID{uuid.New()}, &w.repo); err != nil || len(none) != 0 {
		t.Fatalf("listed for another template = %+v, %v", none, err)
	}
	locked, err := w.svc.LockForReview(ctx, w.org, c.Trigger.ID)
	if err != nil || locked.Revision != disabled.Revision {
		t.Fatalf("locked = %+v, %v", locked, err)
	}
	if _, err := w.svc.AcceptReviewAt(ctx, w.org, c.Trigger.ID, disabled.Revision-1); !errors.Is(err, triggers.ErrRevisionMismatch) {
		t.Fatalf("accept at a stale revision = %v", err)
	}
	accepted, err := w.svc.AcceptReviewAt(ctx, w.org, c.Trigger.ID, disabled.Revision)
	if err != nil || accepted.DisabledReason != "" || accepted.Enabled {
		t.Fatalf("accepted = %+v, %v (reason gone, still disabled)", accepted, err)
	}
	enabled, err := w.svc.EnableAt(ctx, w.org, c.Trigger.ID, accepted.Revision)
	if err != nil || !enabled.Enabled {
		t.Fatalf("enabled = %+v, %v", enabled, err)
	}
}

// TestSecretsNeedEntropyAndTheBox: no secret is drawn without entropy and
// none is stored unsealed; each failure is named and nothing is written.
func TestSecretsNeedEntropyAndTheBox(t *testing.T) {
	w := newWorld(t)
	c, err := w.svc.Create(ctx, w.org, w.actor, w.templateInput())
	if err != nil {
		t.Fatal(err)
	}
	before := string(w.store.secrets[c.Trigger.ID])
	for name, svc := range map[string]*triggers.Service{
		"draw trigger secret: ": w.serviceWith(func(d *triggers.Deps) { d.Rand = emptyRand{} }),
		"seal trigger secret: ": w.serviceWith(func(d *triggers.Deps) { d.Box = refusingBox{} }),
	} {
		in := w.templateInput()
		in.Name = "another"
		calls := map[string]func() error{
			"create": func() error { _, err := svc.CreateAs(ctx, w.org, uuid.New(), w.actor, in); return err },
			"rotate": func() error { _, err := svc.RotateSecret(ctx, w.org, c.Trigger.ID); return err },
			"rotate at": func() error {
				_, err := svc.RotateSecretAt(ctx, w.org, c.Trigger.ID, c.Trigger.Revision)
				return err
			},
		}
		for op, call := range calls {
			if err := call(); err == nil || !strings.HasPrefix(err.Error(), name) {
				t.Errorf("%s with %q failing = %v", op, name, err)
			}
		}
	}
	if got := string(w.store.secrets[c.Trigger.ID]); got != before {
		t.Fatal("a failed rotation replaced the secret")
	}
	if len(w.store.byID) != 1 {
		t.Fatalf("%d triggers stored, want the one", len(w.store.byID))
	}
}

// TestCreateWithoutEntropyPanics: an id cannot be drawn without entropy;
// the service stops like uuid.Must instead of storing a zero id.
func TestCreateWithoutEntropyPanics(t *testing.T) {
	w := newWorld(t)
	svc := w.serviceWith(func(d *triggers.Deps) { d.Rand = emptyRand{} })
	defer func() {
		if recover() == nil {
			t.Fatal("Create did not panic")
		}
		if len(w.store.byID) != 0 {
			t.Fatal("a trigger was stored")
		}
	}()
	_, _ = svc.Create(ctx, w.org, w.actor, w.templateInput())
}

// TestServiceHandsStoreFailuresBack: a failing store call ends the
// operation with that error; the service adds no context of its own (the
// SQL store names the step).
func TestServiceHandsStoreFailuresBack(t *testing.T) {
	w := newWorld(t)
	c, err := w.svc.Create(ctx, w.org, w.actor, w.templateInput())
	if err != nil {
		t.Fatal(err)
	}
	id, rev := c.Trigger.ID, c.Trigger.Revision
	cases := []struct {
		fail string
		call func(*triggers.Service) error
	}{
		{"Create", func(s *triggers.Service) error {
			in := w.templateInput()
			in.Name = "another"
			_, err := s.Create(ctx, w.org, w.actor, in)
			return err
		}},
		{"SetSecret", func(s *triggers.Service) error { _, err := s.RotateSecret(ctx, w.org, id); return err }},
		{"SetSecretAt", func(s *triggers.Service) error { _, err := s.RotateSecretAt(ctx, w.org, id, rev); return err }},
		{"Get", func(s *triggers.Service) error { _, err := s.Validate(ctx, w.org, id, w.templateInput()); return err }},
		{"List", func(s *triggers.Service) error { _, err := s.Validate(ctx, w.org, id, w.templateInput()); return err }},
		{"Get", func(s *triggers.Service) error { _, err := s.Deliveries(ctx, w.org, id, 10); return err }},
	}
	for _, c := range cases {
		fs := &failingStore{fakeStore: w.store, fail: c.fail}
		if err := c.call(w.serviceWith(func(d *triggers.Deps) { d.Store = fs })); !errors.Is(err, errDown) {
			t.Errorf("%s failing: err = %v, want the store's error", c.fail, err)
		}
	}
}

// TestUpdateAndDeleteWithReviews: a person's enable of a trigger disabled
// for review closes the review in the same transaction, and a failure of
// either step fails the update; a delete closes the review the same way.
func TestUpdateAndDeleteWithReviews(t *testing.T) {
	w := newWorld(t)
	c, err := w.svc.Create(ctx, w.org, w.actor, w.templateInput())
	if err != nil {
		t.Fatal(err)
	}
	disabled, _, err := w.svc.DisableForReview(ctx, w.org, c.Trigger.ID)
	if err != nil {
		t.Fatal(err)
	}
	in := w.templateInput() // enabled

	rv := &failableReviews{err: errDown}
	fs := &failingStore{fakeStore: w.store}
	svc := w.serviceWith(func(d *triggers.Deps) { d.Store = fs })
	svc.SetReviews(rv)

	_, err = svc.UpdateBy(ctx, w.org, c.Trigger.ID, w.actor, disabled.Revision, in)
	if !errors.Is(err, errDown) || !strings.HasPrefix(err.Error(), "close the trigger's review: ") {
		t.Fatalf("review failing: err = %v", err)
	}
	if len(rv.enabled) != 1 {
		t.Fatalf("reviews closed %v, want one attempt", rv.enabled)
	}

	fs.fail = "Update"
	if _, err := svc.UpdateBy(ctx, w.org, c.Trigger.ID, w.actor, disabled.Revision, in); !errors.Is(err, errDown) {
		t.Fatalf("update failing: err = %v", err)
	}
	if len(rv.enabled) != 1 {
		t.Fatal("a review was closed for an update that failed")
	}

	bad := in
	bad.Name = ""
	fs.fail = ""
	if _, err := svc.UpdateBy(ctx, w.org, c.Trigger.ID, w.actor, disabled.Revision, bad); !errors.Is(err, triggers.ErrInvalidInput) {
		t.Fatalf("update without a name: err = %v", err)
	}

	fs.fail = "Delete"
	if err := svc.DeleteBy(ctx, w.org, c.Trigger.ID, w.actor); !errors.Is(err, errDown) || len(rv.deleted) != 0 {
		t.Fatalf("delete failing: err = %v, reviews closed %v", err, rv.deleted)
	}
	fs.fail = ""
	rv.err = nil
	if err := svc.DeleteBy(ctx, w.org, c.Trigger.ID, w.actor); err != nil || len(rv.deleted) != 1 || rv.deleted[0] != c.Trigger.ID {
		t.Fatalf("delete: err = %v, reviews closed %v", err, rv.deleted)
	}
	if _, err := w.svc.Get(ctx, w.org, c.Trigger.ID); !errors.Is(err, triggers.ErrNotFound) {
		t.Fatalf("trigger after the delete: %v", err)
	}
}

// TestBuildRefusesTargetsItCannotCheck: a template or repository read that
// fails ends the build with that error; a repo_sync trigger naming a
// template and a kind that is neither are invalid input.
func TestBuildRefusesTargetsItCannotCheck(t *testing.T) {
	w := newWorld(t)
	tmplDown := w.serviceWith(func(d *triggers.Deps) { d.Templates = erringTemplates{w.tmpls} })
	if _, err := tmplDown.Create(ctx, w.org, w.actor, w.templateInput()); !errors.Is(err, errDown) {
		t.Fatalf("template read failing: %v", err)
	}
	repoIn := triggers.Input{Kind: triggers.KindRepoSync, RepoID: &w.repo, Name: "sync", Preset: triggers.PresetGitHub}
	repoDown := w.serviceWith(func(d *triggers.Deps) { d.Repos = erringRepos{} })
	if _, err := repoDown.Create(ctx, w.org, w.actor, repoIn); !errors.Is(err, errDown) {
		t.Fatalf("repository read failing: %v", err)
	}
	both := repoIn
	both.TemplateID = &w.template
	if _, err := w.svc.Create(ctx, w.org, w.actor, both); !errors.Is(err, triggers.ErrInvalidInput) || !strings.Contains(err.Error(), "no template") {
		t.Fatalf("repo_sync with a template: %v", err)
	}
	odd := repoIn
	odd.Kind = "cron"
	if _, err := w.svc.Create(ctx, w.org, w.actor, odd); !errors.Is(err, triggers.ErrInvalidInput) || !strings.Contains(err.Error(), "kind must be") {
		t.Fatalf("unknown kind: %v", err)
	}
	if len(w.store.byID) != 0 {
		t.Fatalf("%d triggers stored", len(w.store.byID))
	}
}
