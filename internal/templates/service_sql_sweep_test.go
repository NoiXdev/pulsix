package templates_test

import (
	"context"
	"errors"
	"strconv"
	"testing"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/assistantchange"
	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/inventory/schema"
	"github.com/noixdev/pulsix/internal/templates"
)

// TestServiceSurvivesADatabaseFailureAtEveryStep fails each statement of
// a template's life in turn (testdb.QueryFailer.Sweep), on the real store:
// two templates are created, one with a vault credential and the other as
// its follow-up; the first is read, listed, updated by an assistant, given
// variables, and deleted after the second. Each run is a fresh
// organization. Every failed statement fails its call with the cause.
func TestServiceSurvivesADatabaseFailureAtEveryStep(t *testing.T) {
	failer := &testdb.QueryFailer{}
	d := testdb.OpenTraced(t, failer)
	svc := followUpService(t, d)
	assistant := assistantchange.Actor{UserID: uuid.Must(uuid.NewV7()), Assistant: true}
	sc := &schema.Schema{Fields: []schema.Field{{Name: "release", Type: schema.TypeString}}}
	n := 0
	steps := failer.Sweep(t, func() func() error {
		n++
		org := seedTemplatesOrg(t, gen.New(d.Pool()), "tmpl-sweep-"+strconv.Itoa(n))
		playbook := seedEditorPlaybook(t, d, org)
		cred := seedTemplateVaultCredential(t, d, org, "prod vault")
		ctx := db.WithOrgScope(context.Background(), org)
		return func() error {
			next, err := svc.Create(ctx, org, templates.CreateInput{Name: "next", PlaybookID: playbook})
			if err != nil {
				return err
			}
			first, err := svc.Create(ctx, org, templates.CreateInput{Name: "deploy", PlaybookID: playbook,
				VaultCredentials: []templates.VaultCredential{{CredentialID: cred, Label: "prod"}}, FollowUps: []uuid.UUID{next.ID}})
			if err != nil {
				return err
			}
			if _, err := svc.Get(ctx, org, first.ID); err != nil {
				return err
			}
			if _, err := svc.List(ctx, org); err != nil {
				return err
			}
			if _, _, err := svc.ListReviewed(ctx, org); err != nil {
				return err
			}
			if _, err := svc.IDsReaching(ctx, org, []uuid.UUID{next.ID}); err != nil {
				return err
			}
			follow := []uuid.UUID{}
			if first, err = svc.Update(ctx, org, first.ID, templates.UpdateInput{Name: "deploy-2", PlaybookID: playbook,
				VaultCredentials: []templates.VaultCredential{{CredentialID: cred, Label: "prod"}}, FollowUps: &follow, Actor: assistant}); err != nil {
				return err
			}
			if first, err = svc.UpdateVariables(ctx, org, first.ID, templates.VariablesInput{Schema: sc, ExtraVars: map[string]any{"release": "v1"}, Actor: assistant}); err != nil {
				return err
			}
			if _, err := svc.Variables(ctx, org, first.ID); err != nil {
				return err
			}
			if err := svc.Delete(ctx, org, next.ID); err != nil {
				return err
			}
			return svc.Delete(ctx, org, first.ID)
		}
	}, func(step int, err error) {
		if !errors.Is(err, context.Canceled) {
			t.Errorf("step %d failed (%.80s): %v does not carry the failure", step, failer.FailedSQL(), err)
		}
	})
	if steps < 30 {
		t.Fatalf("the clean run executed %d statements; the scenario broke", steps)
	}
}
