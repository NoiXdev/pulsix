package jobs_test

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/jobs"
)

// TestStoreSurvivesADatabaseFailureAtEveryStep fails each statement of
// the job store's idempotency, repository sync and summary methods in
// turn (testdb.QueryFailer.Sweep): a run group is reserved under a key and
// looked up, a sync is queued once and asked for again (the queued one is
// answered), its result is recorded with the git server's key, and the
// run groups are summarised. Each run is a fresh organization; every
// failed statement fails its call with the cause.
func TestStoreSurvivesADatabaseFailureAtEveryStep(t *testing.T) {
	failer := &testdb.QueryFailer{}
	d := testdb.OpenTraced(t, failer)
	st := jobs.NewSQLStore(d)
	n := 0
	steps := failer.Sweep(t, func() func() error {
		n++
		org := seedOrg(t, gen.New(d.Pool()), "jobs-store-sweep-"+strconv.Itoa(n))
		zone := seedZone(t, d, org)
		repo := uuid.Must(uuid.NewV7())
		if _, err := d.Pool().Exec(context.Background(),
			`INSERT INTO git_repos (id, org_id, name, url) VALUES ($1, $2, 'infra', 'https://git.example.com/acme/infra.git')`, repo, org); err != nil {
			t.Fatal(err)
		}
		scoped := db.WithOrgScope(context.Background(), org)
		payload, _ := json.Marshal(map[string]string{"repo_id": repo.String()})
		return func() error {
			group := uuid.Must(uuid.NewV7())
			got, reserved, err := st.ReserveRunGroup(scoped, org, "nightly", group)
			if err != nil {
				return err
			}
			if !reserved || got != group {
				return errors.New("a fresh key was not reserved")
			}
			if _, err := st.StartedRunGroup(scoped, org, "nightly"); err != nil {
				return err
			}
			first := newJob(org, zone, jobs.KindSyncRepo, jobs.StatusQueued)
			if _, existing, err := st.CreateSyncJobOnce(scoped, first, payload, repo); err != nil || existing {
				if err != nil {
					return err
				}
				return errors.New("the first sync found one queued")
			}
			again, existing, err := st.CreateSyncJobOnce(scoped, newJob(org, zone, jobs.KindSyncRepo, jobs.StatusQueued), payload, repo)
			if err != nil {
				return err
			}
			if !existing || again.ID != first.ID {
				return errors.New("the second sync did not answer the queued one")
			}
			if err := st.RecordSyncResult(scoped, org, repo, time.Now(), "", "SHA256:"+strconv.Itoa(n), "ssh-ed25519 AAAA"); err != nil {
				return err
			}
			_, err = st.GroupSummaries(scoped, org, []uuid.UUID{first.RunGroupID})
			return err
		}
	}, func(step int, err error) {
		if !errors.Is(err, context.Canceled) {
			t.Errorf("step %d failed (%.80s): %v does not carry the failure", step, failer.FailedSQL(), err)
		}
	})
	if steps < 12 {
		t.Fatalf("the clean run executed %d statements; the scenario broke", steps)
	}
}
