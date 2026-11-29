package shared_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/shared"
)

func TestSameRepoURL(t *testing.T) {
	cases := []struct {
		a, b string
		want bool
	}{
		{"https://git.example.com/acme/infra.git", "https://git.example.com/acme/infra.git", true},
		{"https://git.example.com/acme/infra.git", "https://Git.Example.com/acme/infra/", true},
		{"https://git.example.com/acme/infra.git", "git@git.example.com:acme/infra.git", true},
		{"https://git.example.com/acme/infra.git", "ssh://git@git.example.com/acme/infra", true},
		{"https://tok@git.example.com/acme/infra.git", "https://git.example.com/acme/infra.git", true},
		{"https://git.example.com/acme/infra.git", "https://git.example.com/acme/Infra.git", false},
		{"https://git.example.com/acme/infra.git", "https://git.example.com/other/infra.git", false},
		{"ssh://git@git.example.com:2222/acme/infra", "ssh://git@git.example.com/acme/infra", false},
		{"", "", false},
		{"not a url", "not a url", false},
	}
	for _, c := range cases {
		if got := shared.SameRepoURL(c.a, c.b); got != c.want {
			t.Errorf("SameRepoURL(%q, %q) = %v, want %v", c.a, c.b, got, c.want)
		}
	}
}

func TestProjectionUsageReasons(t *testing.T) {
	cases := []struct {
		name string
		u    shared.ProjectionUsage
		want []string
	}{
		{"unused", shared.ProjectionUsage{}, nil},
		{"configured only", shared.ProjectionUsage{Configured: true}, nil},
		{"playbook only", shared.ProjectionUsage{Playbook: true}, []string{shared.UsagePlaybook}},
		{"template implies playbook", shared.ProjectionUsage{Playbook: true, Template: true, Run: true}, []string{shared.UsageJobTemplate, shared.UsageRun}},
		{"everything", shared.ProjectionUsage{Playbook: true, Template: true, Schedule: true, Run: true, Trigger: true},
			[]string{shared.UsageJobTemplate, shared.UsageSchedule, shared.UsageRun, shared.UsageJobTrigger}},
		{"trigger only", shared.ProjectionUsage{Trigger: true}, []string{shared.UsageJobTrigger}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := c.u.Reasons(); !slices.Equal(got, c.want) {
				t.Fatalf("Reasons = %v, want %v", got, c.want)
			}
			if c.u.Used() != (len(c.want) > 0) {
				t.Fatalf("Used = %v with reasons %v", c.u.Used(), c.want)
			}
		})
	}
}

func TestUsageBlockersSkipTheTarget(t *testing.T) {
	a, b, c := uuid.New(), uuid.New(), uuid.New()
	usage := []shared.ProjectionUsage{
		{OrgID: a, Template: true, Playbook: true},
		{OrgID: b, Configured: true},
		{OrgID: c, Trigger: true},
	}
	got := shared.UsageBlockers(usage, a)
	if len(got) != 1 || got[0].OrgID != c {
		t.Fatalf("blockers for a = %+v, want c only", got)
	}
	if got := shared.UsageBlockers(usage, b); len(got) != 2 {
		t.Fatalf("blockers for b = %+v, want a and c", got)
	}
}

// fakeConversionStore is ConversionStore in memory: enough rows to drive
// Converter's decisions, recording the writes it is asked for.
type fakeConversionStore struct {
	repo      shared.OrgRepo
	repoErr   error
	others    []shared.OrgRepo
	orgs      []uuid.UUID
	def       shared.RepoDefinition
	templates []string
	usage     []shared.ProjectionUsage

	created   *shared.RepoDefinition
	linked    bool
	projected []uuid.UUID
	deleted   []uuid.UUID
	unlinked  uuid.UUID
	defGone   bool
	// locks records the lock calls in order, and "usage" where the usage
	// is read.
	locks []string
}

func (f *fakeConversionStore) InInstanceTx(ctx context.Context, fn func(context.Context) error) error {
	return fn(ctx)
}
func (f *fakeConversionStore) LockOrgRepo(context.Context, uuid.UUID, uuid.UUID) (shared.OrgRepo, error) {
	f.locks = append(f.locks, "repo")
	return f.repo, f.repoErr
}
func (f *fakeConversionStore) GetOrgRepo(context.Context, uuid.UUID, uuid.UUID) (shared.OrgRepo, error) {
	return f.repo, f.repoErr
}
func (f *fakeConversionStore) ListReposExcept(context.Context, uuid.UUID) ([]shared.OrgRepo, error) {
	return f.others, nil
}
func (f *fakeConversionStore) ListOrganizationIDs(context.Context) ([]uuid.UUID, error) {
	return f.orgs, nil
}
func (f *fakeConversionStore) CreateDefinition(_ context.Context, def shared.RepoDefinition) (shared.RepoDefinition, error) {
	f.created = &def
	return def, nil
}
func (f *fakeConversionStore) LinkProjection(context.Context, uuid.UUID, uuid.UUID, uuid.UUID) error {
	f.linked = true
	return nil
}
func (f *fakeConversionStore) ProjectIntoOrgs(_ context.Context, _ shared.RepoDefinition, orgs []uuid.UUID) error {
	f.projected = orgs
	return nil
}
func (f *fakeConversionStore) LockDefinition(context.Context, uuid.UUID) (shared.RepoDefinition, error) {
	f.locks = append(f.locks, "definition")
	return f.def, nil
}
func (f *fakeConversionStore) GetDefinition(context.Context, uuid.UUID) (shared.RepoDefinition, error) {
	return f.def, nil
}
func (f *fakeConversionStore) DefinitionTemplateNames(context.Context, uuid.UUID) ([]string, error) {
	return f.templates, nil
}
func (f *fakeConversionStore) LockProjections(context.Context, uuid.UUID) error {
	f.locks = append(f.locks, "projections")
	return nil
}
func (f *fakeConversionStore) ProjectionUsage(context.Context, uuid.UUID) ([]shared.ProjectionUsage, error) {
	f.locks = append(f.locks, "usage")
	return f.usage, nil
}
func (f *fakeConversionStore) DeleteProjection(_ context.Context, orgID, _ uuid.UUID) error {
	f.deleted = append(f.deleted, orgID)
	return nil
}
func (f *fakeConversionStore) UnlinkProjection(_ context.Context, orgID, _ uuid.UUID) (uuid.UUID, error) {
	f.unlinked = orgID
	return uuid.New(), nil
}
func (f *fakeConversionStore) DeleteDefinition(context.Context, uuid.UUID) error {
	f.defGone = true
	return nil
}

func TestConverterShareRefusals(t *testing.T) {
	org, defID := uuid.New(), uuid.New()
	base := shared.OrgRepo{ID: uuid.New(), OrgID: org, Name: "infra", URL: "https://git.example.com/infra.git", Branch: "main"}
	with := func(f func(*shared.OrgRepo)) shared.OrgRepo { r := base; f(&r); return r }
	cases := []struct {
		name string
		repo shared.OrgRepo
		want error
	}{
		{"already a projection", with(func(r *shared.OrgRepo) { r.SharedRepoID = &defID }), shared.ErrAlreadyShared},
		{"token in the URL", with(func(r *shared.OrgRepo) { r.URL = "https://tok@git.example.com/infra.git" }), shared.ErrInvalidInput},
		{"password in the URL", with(func(r *shared.OrgRepo) { r.URL = "ssh://git:pw@git.example.com/infra.git" }), shared.ErrInvalidInput},
		{"bad subpath", with(func(r *shared.OrgRepo) { r.Subpath = "../up" }), shared.ErrInvalidInput},
		{"subpath not canonical", with(func(r *shared.OrgRepo) { r.Subpath = "./a" }), shared.ErrInvalidInput},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := &fakeConversionStore{repo: c.repo, orgs: []uuid.UUID{org}}
			_, err := shared.NewConverter(f, nil).Share(ctx, org, c.repo.ID)
			if !errors.Is(err, c.want) {
				t.Fatalf("err = %v, want %v", err, c.want)
			}
			if f.created != nil || f.linked {
				t.Fatal("a refused share wrote something")
			}
			if _, err := shared.NewConverter(f, nil).PreviewShare(ctx, org, c.repo.ID); !errors.Is(err, c.want) {
				t.Fatalf("preview err = %v, want %v", err, c.want)
			}
		})
	}
}

func TestConverterShareProjectsIntoEveryOtherOrg(t *testing.T) {
	org, other1, other2, defID := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	repo := shared.OrgRepo{ID: uuid.New(), OrgID: org, Name: "infra", URL: "https://git.example.com/infra.git", Branch: "dev", Subpath: "ansible"}
	f := &fakeConversionStore{
		repo: repo, orgs: []uuid.UUID{other1, org, other2},
		others: []shared.OrgRepo{
			{OrgID: other1, Name: "copy", URL: "git@git.example.com:infra"},
			{OrgID: other1, Name: "copy2", URL: "https://git.example.com/infra"},
			{OrgID: other2, Name: "proj", URL: "https://git.example.com/infra.git", SharedRepoID: &defID},
		},
	}
	c := shared.NewConverter(f, func() uuid.UUID { return defID })
	p, err := c.PreviewShare(ctx, org, repo.ID)
	if err != nil {
		t.Fatal(err)
	}
	if p.Projections != 2 || !slices.Equal(p.SameURL, []uuid.UUID{other1}) || len(p.NameTakenBy) != 0 {
		t.Fatalf("preview = %+v, want 2 projections and other1 once as same URL (projections excluded)", p)
	}
	if len(f.locks) != 0 {
		t.Fatalf("preview took locks %v, want none", f.locks)
	}
	def, err := c.Share(ctx, org, repo.ID)
	if err != nil {
		t.Fatal(err)
	}
	if def.ID != defID || def.Name != "infra" || def.Branch != "dev" || def.Subpath != "ansible" || def.OriginOrgID == nil || *def.OriginOrgID != org {
		t.Fatalf("definition = %+v", def)
	}
	if !f.linked || !slices.Equal(f.projected, []uuid.UUID{other1, other2}) {
		t.Fatalf("linked=%v projected=%v, want the row linked and the two other orgs projected", f.linked, f.projected)
	}
}

func TestConverterShareRefusesANameTakenElsewhere(t *testing.T) {
	org, clash := uuid.New(), uuid.New()
	repo := shared.OrgRepo{ID: uuid.New(), OrgID: org, Name: "infra", URL: "https://git.example.com/infra.git", Branch: "main"}
	f := &fakeConversionStore{repo: repo, orgs: []uuid.UUID{org, clash}, others: []shared.OrgRepo{{OrgID: clash, Name: "infra", URL: "https://elsewhere/x.git"}}}
	_, err := shared.NewConverter(f, nil).Share(ctx, org, repo.ID)
	var coll *shared.NameCollisionError
	if !errors.As(err, &coll) || !slices.Equal(coll.Orgs, []uuid.UUID{clash}) {
		t.Fatalf("err = %v, want a collision naming clash", err)
	}
	if f.created != nil {
		t.Fatal("definition created despite the collision")
	}
}

func TestConverterUnshare(t *testing.T) {
	origin, idle, user := uuid.New(), uuid.New(), uuid.New()
	usage := []shared.ProjectionUsage{
		{OrgID: origin, Playbook: true, Template: true},
		{OrgID: idle, Configured: true},
		{OrgID: user, Playbook: true},
	}
	t.Run("refused while another org uses it", func(t *testing.T) {
		f := &fakeConversionStore{usage: usage}
		_, err := shared.NewConverter(f, nil).Unshare(ctx, uuid.New(), origin)
		var used *shared.UsedElsewhereError
		if !errors.As(err, &used) || len(used.Orgs) != 1 || used.Orgs[0].OrgID != user {
			t.Fatalf("err = %v, want user named", err)
		}
		if len(f.deleted) != 0 || f.defGone {
			t.Fatal("refused unshare wrote something")
		}
	})
	t.Run("refused by a template definition", func(t *testing.T) {
		f := &fakeConversionStore{usage: usage[:2], templates: []string{"site"}}
		if _, err := shared.NewConverter(f, nil).Unshare(ctx, uuid.New(), origin); !errors.Is(err, shared.ErrInUse) {
			t.Fatalf("err = %v, want ErrInUse", err)
		}
	})
	t.Run("target without projection", func(t *testing.T) {
		f := &fakeConversionStore{usage: usage[:2]}
		if _, err := shared.NewConverter(f, nil).Unshare(ctx, uuid.New(), uuid.New()); !errors.Is(err, shared.ErrNotFound) {
			t.Fatalf("err = %v, want ErrNotFound", err)
		}
	})
	t.Run("previews without a lock", func(t *testing.T) {
		f := &fakeConversionStore{usage: usage}
		if _, err := shared.NewConverter(f, nil).PreviewUnshare(ctx, uuid.New()); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(f.locks, []string{"usage"}) {
			t.Fatalf("calls = %v, want only the unlocked usage read", f.locks)
		}
	})
	t.Run("removes the others and unlinks the target", func(t *testing.T) {
		f := &fakeConversionStore{usage: usage[:2]}
		if _, err := shared.NewConverter(f, nil).Unshare(ctx, uuid.New(), origin); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(f.locks, []string{"definition", "projections", "usage"}) {
			t.Fatalf("calls = %v, want the locks taken before the usage is read", f.locks)
		}
		res, _ := shared.NewConverter(&fakeConversionStore{usage: usage[:2]}, nil).Unshare(ctx, uuid.New(), origin)
		if !slices.Equal(res.Removed, []uuid.UUID{idle}) {
			t.Fatalf("removed = %v, want idle", res.Removed)
		}
		if !slices.Equal(f.deleted, []uuid.UUID{idle}) || f.unlinked != origin || !f.defGone {
			t.Fatalf("deleted=%v unlinked=%v defGone=%v", f.deleted, f.unlinked, f.defGone)
		}
	})
}
