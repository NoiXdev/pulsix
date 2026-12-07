package repos_test

import (
	"context"
	"errors"
	"strconv"
	"testing"

	"github.com/noixdev/pulsix/internal/credentials"
	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/repos"
)

// TestServiceSurvivesADatabaseFailureAtEveryStep fails each statement of
// a repository's life in turn (testdb.QueryFailer.Sweep), on the real
// stores: one is created with a git credential and a vault identity, read,
// listed, updated with another identity, its host key unpinned, and
// deleted. Each run is a fresh organization. Every failed statement fails
// its call with the cause.
func TestServiceSurvivesADatabaseFailureAtEveryStep(t *testing.T) {
	failer := &testdb.QueryFailer{}
	d := testdb.OpenTraced(t, failer)
	svc := repos.NewService(repos.NewSQLStore(d), credentials.NewSQLStore(d), nil)
	n := 0
	steps := failer.Sweep(t, func() func() error {
		n++
		org := seedOrg(t, gen.New(d.Pool()), "repos-sweep-"+strconv.Itoa(n))
		gitKey := seedGitCredential(t, d, org, "git")
		prod, staging := seedVaultCredential(t, d, org, "prod"), seedVaultCredential(t, d, org, "staging")
		ctx := db.WithOrgScope(context.Background(), org)
		return func() error {
			r, err := svc.Create(ctx, org, repos.CreateInput{Name: "infra", URL: "git@git.example.test:infra.git", Branch: "main",
				CredentialID: &gitKey, VaultIdentities: []repos.VaultIdentity{{CredentialID: prod, Label: "prod"}}})
			if err != nil {
				return err
			}
			if _, err := svc.Get(ctx, org, r.ID); err != nil {
				return err
			}
			if _, err := svc.List(ctx, org); err != nil {
				return err
			}
			if _, err := svc.Update(ctx, org, r.ID, repos.UpdateInput{Name: "infra-2", URL: "git@git.example.test:infra.git", Branch: "main",
				CredentialID: &gitKey, VaultIdentities: []repos.VaultIdentity{{CredentialID: prod, Label: "prod"}, {CredentialID: staging, Label: "staging"}}}); err != nil {
				return err
			}
			if err := svc.ClearHostKey(ctx, org, r.ID); err != nil {
				return err
			}
			if _, _, err := svc.LastSynced(ctx, org, r); err != nil {
				return err
			}
			return svc.Delete(ctx, org, r.ID)
		}
	}, func(step int, err error) {
		if !errors.Is(err, context.Canceled) {
			t.Errorf("step %d failed (%.80s): %v does not carry the failure", step, failer.FailedSQL(), err)
		}
	})
	if steps < 15 {
		t.Fatalf("the clean run executed %d statements; the scenario broke", steps)
	}
}
