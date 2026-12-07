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

// TestSQLStoreMultiStepWritesNameTheFailingStep: every statement of the
// definitions' create, update-and-propagate and delete transactions is
// made to fail in turn (testdb.QueryFailer). The write hands the failure
// back behind the step's own wrap text, and the transaction rolls back:
// the definitions and their projections are as they were.
func TestSQLStoreMultiStepWritesNameTheFailingStep(t *testing.T) {
	failer := &testdb.QueryFailer{}
	d := testdb.OpenTraced(t, failer)
	q := gen.New(d.Pool())
	store := shared.NewSQLStore(d)
	seedOrg(t, q, "shared-steps-a")

	repo, err := store.CreateWithProjections(ctx, shared.RepoDefinition{ID: uuid.Must(uuid.NewV7()), Name: "infra", URL: "https://git.example.com/infra.git", Branch: "main"})
	if err != nil {
		t.Fatal(err)
	}
	spare, err := store.CreateWithProjections(ctx, shared.RepoDefinition{ID: uuid.Must(uuid.NewV7()), Name: "spare", URL: "https://git.example.com/spare.git", Branch: "main"})
	if err != nil {
		t.Fatal(err)
	}
	tpl, err := store.CreateTemplateWithProjections(ctx, shared.TemplateDefinition{ID: uuid.Must(uuid.NewV7()), Name: "deploy", SharedRepoID: repo.ID, PlaybookPath: "site.yml"})
	if err != nil {
		t.Fatal(err)
	}
	chk, err := store.CreateCheckDefinitionWithProjections(ctx, shared.CheckDefinition{ID: uuid.Must(uuid.NewV7()), Key: "steps-cpu", Plugin: "cpu", Interval: time.Minute})
	if err != nil {
		t.Fatal(err)
	}

	newRepo := func() error {
		_, err := store.CreateWithProjections(ctx, shared.RepoDefinition{ID: uuid.Must(uuid.NewV7()), Name: "new", URL: "https://git.example.com/new.git", Branch: "main"})
		return err
	}
	updRepo := func() error {
		r := repo
		r.Name, r.URL = "infra-renamed", "https://git.example.com/moved.git"
		_, err := store.UpdateAndPropagate(ctx, r)
		return err
	}
	delSpare := func() error { return store.DeleteWithProjections(ctx, spare.ID) }
	newTpl := func() error {
		_, err := store.CreateTemplateWithProjections(ctx, shared.TemplateDefinition{ID: uuid.Must(uuid.NewV7()), Name: "new-tpl", SharedRepoID: repo.ID, PlaybookPath: "site.yml"})
		return err
	}
	updTpl := func() error {
		x := tpl
		x.Name = "deploy-renamed"
		_, err := store.UpdateTemplateAndPropagate(ctx, x)
		return err
	}
	delTpl := func() error { return store.DeleteTemplateWithProjections(ctx, tpl.ID) }
	newChk := func() error {
		_, err := store.CreateCheckDefinitionWithProjections(ctx, shared.CheckDefinition{ID: uuid.Must(uuid.NewV7()), Key: "steps-new", Plugin: "cpu", Interval: time.Minute})
		return err
	}
	updChk := func() error {
		x := chk
		x.Interval = 2 * time.Minute
		_, err := store.UpdateCheckDefinitionAndPropagate(ctx, x)
		return err
	}
	delChk := func() error { return store.DeleteCheckDefinitionWithProjections(ctx, chk.ID) }

	cases := []struct {
		query, want string
		call        func() error
	}{
		{"CreateSharedRepo", "create shared repo: ", newRepo},
		{"ListOrganizationIDs", "list organizations: ", newRepo},
		{"InsertProjectedRepos", "insert projected repos: ", newRepo},
		{"GetSharedRepo", "get shared repo: ", updRepo},
		{"UpdateSharedRepo", "update shared repo: ", updRepo},
		{"ListProjectedRepos", "list projected repos: ", updRepo},
		{"UpdateProjectedRepo", "propagate to organization ", updRepo},
		{"SharedRepoHasTemplate", "check shared job template dependants: ", delSpare},
		{"ListProjectedReposForUpdate", "list projected repos: ", delSpare},
		{"GitRepoHasJobTrigger", "check job triggers in organization ", delSpare},
		{"GitRepoHasPlaybook", "check playbooks in organization ", delSpare},
		{"DeleteProjectedRepo", "delete projected repo in organization ", delSpare},
		{"DeleteSharedRepo", "delete shared repo: ", delSpare},
		{"CreateSharedTemplate", "create shared template: ", newTpl},
		{"ListOrganizationIDs", "list organizations: ", newTpl},
		{"InsertProjectedTemplates", "insert projected templates: ", newTpl},
		{"UpdateSharedTemplate", "update shared template: ", updTpl},
		{"ListProjectedTemplates", "list projected templates: ", updTpl},
		{"UpdateProjectedTemplate", "propagate to organization ", updTpl},
		{"ListProjectedTemplatesForUpdate", "list projected templates: ", delTpl},
		{"JobTemplateHasSchedule", "check schedules in organization ", delTpl},
		{"JobTemplateHasTrigger", "check job triggers in organization ", delTpl},
		{"JobTemplateIsFollowUp", "check follow-ups in organization ", delTpl},
		{"DeleteProjectedTemplate", "delete projected template in organization ", delTpl},
		{"DeleteSharedTemplate", "delete shared template: ", delTpl},
		{"CreateSharedCheckDefinition", "create shared check definition: ", newChk},
		{"ListOrganizationIDs", "list organizations: ", newChk},
		{"InsertProjectedCheckDefinitions", "insert projected check definitions: ", newChk},
		{"UpdateSharedCheckDefinition", "update shared check definition: ", updChk},
		{"ListProjectedCheckDefinitions", "list projected check definitions: ", updChk},
		{"UpdateProjectedCheckDefinition", "propagate to organization ", updChk},
		{"ListProjectedCheckDefinitionsForUpdate", "list projected check definitions: ", delChk},
		{"DeleteProjectedCheckDefinition", "delete projected check definition in organization ", delChk},
		{"DeleteSharedCheckDefinition", "delete shared check definition: ", delChk},
	}
	for _, c := range cases {
		t.Run(c.query, func(t *testing.T) {
			failer.Fail(c.query, 1)
			defer failer.Reset()
			err := c.call()
			if !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), c.want) {
				t.Fatalf("err = %v, want context.Canceled behind %q", err, c.want)
			}
		})
	}

	// Every write above rolled back.
	repos, err := store.ListDefinitions(ctx)
	if err != nil || len(repos) != 2 {
		t.Fatalf("repository definitions = %+v, %v; want infra and spare", repos, err)
	}
	for _, r := range repos {
		if r.ID == repo.ID && (r.Name != "infra" || r.URL != repo.URL) {
			t.Fatalf("infra changed to %+v", r)
		}
	}
	if n := countProjections(t, d, spare.ID); n != 1 {
		t.Fatalf("spare has %d projections, want 1", n)
	}
	tpls, err := store.ListTemplateDefinitions(ctx)
	if err != nil || len(tpls) != 1 || tpls[0].Name != "deploy" {
		t.Fatalf("template definitions = %+v, %v", tpls, err)
	}
	chks, err := store.ListCheckDefinitions(ctx)
	if err != nil || len(chks) != 1 || chks[0].Interval != time.Minute {
		t.Fatalf("check definitions = %+v, %v", chks, err)
	}
}
