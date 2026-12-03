package shared_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/shared"
)

// The not-found, name-taken and database-failure answers of SQLStore that
// the service maps to 404, 409 and 500 — each checked against the real
// schema, so a changed constraint name or a swallowed error shows up here.

func TestSQLStoreUpdatesOfAnUnknownDefinitionAreNotFound(t *testing.T) {
	d := testdb.Open(t)
	store := shared.NewSQLStore(d)
	repoDef := seedSharedRepoDef(t, d, "infra-for-unknown-updates")
	unknown := uuid.Must(uuid.NewV7())

	tests := []struct {
		name string
		call func() error
	}{
		{"repository", func() error {
			_, err := store.UpdateAndPropagate(ctx, shared.RepoDefinition{ID: unknown, Name: "x", URL: "https://git.example.com/x.git", Branch: "main"})
			return err
		}},
		{"template", func() error {
			_, err := store.UpdateTemplateAndPropagate(ctx, shared.TemplateDefinition{ID: unknown, Name: "x", SharedRepoID: repoDef.ID, PlaybookPath: "site.yml"})
			return err
		}},
		{"check definition", func() error {
			_, err := store.UpdateCheckDefinitionAndPropagate(ctx, shared.CheckDefinition{ID: unknown, Key: "x", Plugin: "cpu", Interval: time.Minute})
			return err
		}},
		{"delete repository", func() error { return store.DeleteWithProjections(ctx, unknown) }},
		{"delete template", func() error { return store.DeleteTemplateWithProjections(ctx, unknown) }},
		{"delete check definition", func() error { return store.DeleteCheckDefinitionWithProjections(ctx, unknown) }},
		{"get template", func() error { _, err := store.GetTemplateDefinition(ctx, unknown); return err }},
		{"get check definition", func() error { _, err := store.GetCheckDefinition(ctx, unknown); return err }},
		{"get repository", func() error { _, err := store.GetDefinition(ctx, unknown); return err }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := tt.call(); !errors.Is(err, shared.ErrNotFound) {
				t.Fatalf("error = %v, want ErrNotFound", err)
			}
		})
	}
}

func TestSQLStoreRenamingOntoAnotherDefinitionIsNameTaken(t *testing.T) {
	d := testdb.Open(t)
	store := shared.NewSQLStore(d)

	repoA := seedSharedRepoDef(t, d, "rename-repo-a")
	repoB := seedSharedRepoDef(t, d, "rename-repo-b")
	if _, err := store.UpdateAndPropagate(ctx, shared.RepoDefinition{ID: repoB.ID, Name: repoA.Name, URL: repoB.URL, Branch: "main"}); !errors.Is(err, shared.ErrNameTaken) {
		t.Fatalf("UpdateAndPropagate() error = %v, want ErrNameTaken", err)
	}
	if got, err := store.GetDefinition(ctx, repoB.ID); err != nil || got.Name != "rename-repo-b" {
		t.Fatalf("GetDefinition() = %+v, %v; want the old name kept", got, err)
	}

	tplA, err := store.CreateTemplateWithProjections(ctx, shared.TemplateDefinition{ID: uuid.Must(uuid.NewV7()), Name: "rename-tpl-a", SharedRepoID: repoA.ID, PlaybookPath: "site.yml"})
	if err != nil {
		t.Fatal(err)
	}
	tplB, err := store.CreateTemplateWithProjections(ctx, shared.TemplateDefinition{ID: uuid.Must(uuid.NewV7()), Name: "rename-tpl-b", SharedRepoID: repoA.ID, PlaybookPath: "site.yml"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.UpdateTemplateAndPropagate(ctx, shared.TemplateDefinition{ID: tplB.ID, Name: tplA.Name, SharedRepoID: repoA.ID, PlaybookPath: "site.yml"}); !errors.Is(err, shared.ErrNameTaken) {
		t.Fatalf("UpdateTemplateAndPropagate() error = %v, want ErrNameTaken", err)
	}

	chkA, err := store.CreateCheckDefinitionWithProjections(ctx, shared.CheckDefinition{ID: uuid.Must(uuid.NewV7()), Key: "rename-chk-a", Plugin: "cpu", Interval: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	chkB, err := store.CreateCheckDefinitionWithProjections(ctx, shared.CheckDefinition{ID: uuid.Must(uuid.NewV7()), Key: "rename-chk-b", Plugin: "cpu", Interval: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.UpdateCheckDefinitionAndPropagate(ctx, shared.CheckDefinition{ID: chkB.ID, Key: chkA.Key, Plugin: "cpu", Interval: time.Minute}); !errors.Is(err, shared.ErrNameTaken) {
		t.Fatalf("UpdateCheckDefinitionAndPropagate() error = %v, want ErrNameTaken", err)
	}
	if got, err := store.GetCheckDefinition(ctx, chkB.ID); err != nil || got.Key != "rename-chk-b" {
		t.Fatalf("GetCheckDefinition() = %+v, %v; want the old key kept", got, err)
	}
}

func TestSQLStoreUpdateTemplateToAnUnknownRepositoryDefinitionIsNotFound(t *testing.T) {
	d := testdb.Open(t)
	store := shared.NewSQLStore(d)
	repoDef := seedSharedRepoDef(t, d, "infra-for-fk")
	tpl, err := store.CreateTemplateWithProjections(ctx, shared.TemplateDefinition{ID: uuid.Must(uuid.NewV7()), Name: "fk-tpl", SharedRepoID: repoDef.ID, PlaybookPath: "site.yml"})
	if err != nil {
		t.Fatal(err)
	}

	_, err = store.UpdateTemplateAndPropagate(ctx, shared.TemplateDefinition{ID: tpl.ID, Name: "fk-tpl", SharedRepoID: uuid.Must(uuid.NewV7()), PlaybookPath: "site.yml"})
	if !errors.Is(err, shared.ErrNotFound) {
		t.Fatalf("UpdateTemplateAndPropagate() error = %v, want ErrNotFound for the missing repository definition", err)
	}
	if got, err := store.GetTemplateDefinition(ctx, tpl.ID); err != nil || got.SharedRepoID != repoDef.ID {
		t.Fatalf("GetTemplateDefinition() = %+v, %v; want the old repository definition kept", got, err)
	}
}

func TestSQLStoreRefusesValuesThatCannotBeEncoded(t *testing.T) {
	d := testdb.Open(t)
	store := shared.NewSQLStore(d)
	repoDef := seedSharedRepoDef(t, d, "infra-for-encoding")
	unencodable := map[string]any{"bad": make(chan int)}

	_, err := store.CreateCheckDefinitionWithProjections(ctx, shared.CheckDefinition{ID: uuid.Must(uuid.NewV7()), Key: "enc-chk", Plugin: "cpu", Params: unencodable, Interval: time.Minute})
	if err == nil {
		t.Fatal("CreateCheckDefinitionWithProjections() error = nil, want an encoding error")
	}
	if defs, err := store.ListCheckDefinitions(ctx); err != nil || len(defs) != 0 {
		t.Fatalf("ListCheckDefinitions() = %d definitions, %v; want none written", len(defs), err)
	}

	_, err = store.CreateTemplateWithProjections(ctx, shared.TemplateDefinition{ID: uuid.Must(uuid.NewV7()), Name: "enc-tpl", SharedRepoID: repoDef.ID, PlaybookPath: "site.yml", ExtraVars: unencodable})
	if err == nil {
		t.Fatal("CreateTemplateWithProjections() error = nil, want an encoding error")
	}
	if defs, err := store.ListTemplateDefinitions(ctx); err != nil || len(defs) != 0 {
		t.Fatalf("ListTemplateDefinitions() = %d definitions, %v; want none written", len(defs), err)
	}
}

// TestSQLStoreSurfacesDatabaseFailures runs every single-statement read and
// write with a context that has already ended: the store must hand the
// failure back (wrapped, so errors.Is still finds it) rather than an empty
// success the service would turn into a 200.
func TestSQLStoreSurfacesDatabaseFailures(t *testing.T) {
	d := testdb.Open(t)
	store := shared.NewSQLStore(d)
	dead, cancel := context.WithCancel(ctx)
	cancel()
	id, org := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	def := shared.RepoDefinition{ID: id, Name: "x", URL: "https://git.example.com/x.git", Branch: "main"}

	tests := []struct {
		name string
		want string // the store's own wrap prefix; "" where it returns the driver's error as is
		call func() error
	}{
		{"ListDefinitions", "list shared repos: ", func() error { _, err := store.ListDefinitions(dead); return err }},
		{"GetDefinition", "get shared repo: ", func() error { _, err := store.GetDefinition(dead, id); return err }},
		{"ExistingNames", "list existing repo names: ", func() error { _, err := store.ExistingNames(dead, id); return err }},
		{"ProjectInto", "insert projected repo: ", func() error { return store.ProjectInto(dead, def, org) }},
		{"ListTemplateDefinitions", "list shared templates: ", func() error { _, err := store.ListTemplateDefinitions(dead); return err }},
		{"GetTemplateDefinition", "get shared template: ", func() error { _, err := store.GetTemplateDefinition(dead, id); return err }},
		{"ExistingTemplateNames", "list existing template names: ", func() error { _, err := store.ExistingTemplateNames(dead, id); return err }},
		{"ResolveTemplatePlaybooksForNewPath", "resolve template playbooks for new path: ", func() error { return store.ResolveTemplatePlaybooksForNewPath(dead, org, id, id, "site.yml") }},
		{"ListCheckDefinitions", "list shared check definitions: ", func() error { _, err := store.ListCheckDefinitions(dead); return err }},
		{"GetCheckDefinition", "get shared check definition: ", func() error { _, err := store.GetCheckDefinition(dead, id); return err }},
		{"ExistingCheckDefinitionNames", "list existing check definition keys: ", func() error { _, err := store.ExistingCheckDefinitionNames(dead, id); return err }},
		{"LockOrgRepo", "lock repository: ", func() error { _, err := store.LockOrgRepo(dead, org, id); return err }},
		{"GetOrgRepo", "get repository: ", func() error { _, err := store.GetOrgRepo(dead, org, id); return err }},
		{"ListReposExcept", "list repositories: ", func() error { _, err := store.ListReposExcept(dead, id); return err }},
		{"ListOrganizationIDs", "list organizations: ", func() error { _, err := store.ListOrganizationIDs(dead); return err }},
		{"CreateDefinition", "create shared repo: ", func() error { _, err := store.CreateDefinition(dead, def); return err }},
		{"LinkProjection", "link repository to definition: ", func() error { return store.LinkProjection(dead, org, id, id) }},
		{"ProjectIntoOrgs", "insert projected repos: ", func() error { return store.ProjectIntoOrgs(dead, def, []uuid.UUID{org}) }},
		{"LockDefinition", "lock shared repo: ", func() error { _, err := store.LockDefinition(dead, id); return err }},
		{"DefinitionTemplateNames", "list template definitions: ", func() error { _, err := store.DefinitionTemplateNames(dead, id); return err }},
		{"LockProjections", "lock projections: ", func() error { return store.LockProjections(dead, id) }},
		{"ProjectionUsage", "read projection usage: ", func() error { _, err := store.ProjectionUsage(dead, id); return err }},
		{"DeleteProjection", "delete projected repo: ", func() error { return store.DeleteProjection(dead, org, id) }},
		{"UnlinkProjection", "unlink projection: ", func() error { _, err := store.UnlinkProjection(dead, org, id); return err }},
		{"DeleteDefinition", "delete shared repo: ", func() error { return store.DeleteDefinition(dead, id) }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.call()
			if !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), tt.want) {
				t.Fatalf("error = %v, want one wrapping context.Canceled behind %q", err, tt.want)
			}
		})
	}
}

// The conversion store's own not-found, already-shared and name-taken
// answers, the ones Converter.Share and Unshare turn into 404 and 409.
func TestSQLStoreConversionRefusals(t *testing.T) {
	d := testdb.Open(t)
	q := gen.New(d.Pool())
	store := shared.NewSQLStore(d)
	orgA := seedOrg(t, q, "conv-refusal-a")
	orgB := seedOrg(t, q, "conv-refusal-b")
	repoID, _ := seedOwnRepo(t, d, orgA, "site", "https://git.example.com/site.git")

	if _, err := store.GetOrgRepo(ctx, orgA, uuid.Must(uuid.NewV7())); !errors.Is(err, shared.ErrNotFound) {
		t.Fatalf("GetOrgRepo(unknown) error = %v, want ErrNotFound", err)
	}
	got, err := store.GetOrgRepo(ctx, orgA, repoID)
	if err != nil || got.Name != "site" || got.SharedRepoID != nil {
		t.Fatalf("GetOrgRepo() = %+v, %v; want the unshared repository", got, err)
	}

	def, err := store.CreateDefinition(ctx, shared.RepoDefinition{ID: uuid.Must(uuid.NewV7()), Name: "site", URL: "https://git.example.com/site.git", Branch: "main", OriginOrgID: &orgA})
	if err != nil {
		t.Fatalf("CreateDefinition() error = %v", err)
	}
	if _, err := store.CreateDefinition(ctx, shared.RepoDefinition{ID: uuid.Must(uuid.NewV7()), Name: "site", URL: "https://git.example.com/other.git", Branch: "main"}); !errors.Is(err, shared.ErrNameTaken) {
		t.Fatalf("CreateDefinition(duplicate name) error = %v, want ErrNameTaken", err)
	}

	if err := store.LinkProjection(ctx, orgA, repoID, def.ID); err != nil {
		t.Fatalf("LinkProjection() error = %v", err)
	}
	if err := store.LinkProjection(ctx, orgA, repoID, def.ID); !errors.Is(err, shared.ErrAlreadyShared) {
		t.Fatalf("LinkProjection(again) error = %v, want ErrAlreadyShared", err)
	}

	seedOtherRepo(t, d, orgB, "site")
	if err := store.ProjectIntoOrgs(ctx, def, []uuid.UUID{orgB}); !errors.Is(err, shared.ErrNameTaken) {
		t.Fatalf("ProjectIntoOrgs(colliding name) error = %v, want ErrNameTaken", err)
	}
	if err := store.ProjectIntoOrgs(ctx, def, nil); err != nil {
		t.Fatalf("ProjectIntoOrgs(no organizations) error = %v, want nil", err)
	}

	if _, err := store.UnlinkProjection(ctx, orgB, def.ID); !errors.Is(err, shared.ErrNotFound) {
		t.Fatalf("UnlinkProjection(no projection) error = %v, want ErrNotFound", err)
	}
	unlinked, err := store.UnlinkProjection(ctx, orgA, def.ID)
	if err != nil || unlinked != repoID {
		t.Fatalf("UnlinkProjection() = %v, %v; want %v", unlinked, err, repoID)
	}
	if err := store.DeleteDefinition(ctx, def.ID); err != nil {
		t.Fatalf("DeleteDefinition() error = %v", err)
	}
	if err := store.DeleteDefinition(ctx, def.ID); !errors.Is(err, shared.ErrNotFound) {
		t.Fatalf("DeleteDefinition(again) error = %v, want ErrNotFound", err)
	}
}
