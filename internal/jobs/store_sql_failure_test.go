package jobs_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/jobs"
)

// TestSQLStoreLookupFailuresAreWrapped: a database failure of the job
// lookups comes back wrapped with what the store did, the driver's error
// still reachable; an unknown job stays ErrNotFound.
func TestSQLStoreLookupFailuresAreWrapped(t *testing.T) {
	failer := &testdb.QueryFailer{}
	d := testdb.OpenTraced(t, failer)
	st := jobs.NewSQLStore(d)
	org := seedOrg(t, gen.New(d.Pool()), "jobs-store-wrap")
	zone := seedZone(t, d, org)
	repo := uuid.Must(uuid.NewV7())
	if _, err := d.Pool().Exec(context.Background(),
		`INSERT INTO git_repos (id, org_id, name, url) VALUES ($1, $2, 'infra', 'https://git.example.com/acme/infra.git')`, repo, org); err != nil {
		t.Fatal(err)
	}
	scoped := db.WithOrgScope(context.Background(), org)
	payload, _ := json.Marshal(map[string]string{"repo_id": repo.String()})
	if _, _, err := st.CreateSyncJobOnce(scoped, newJob(org, zone, jobs.KindSyncRepo, jobs.StatusQueued), payload, repo); err != nil {
		t.Fatal(err)
	}

	if _, err := st.GetJob(scoped, org, uuid.New()); !errors.Is(err, jobs.ErrNotFound) {
		t.Fatalf("GetJob of an unknown job = %v, want ErrNotFound", err)
	}
	tests := []struct {
		name, query, want string
		call              func() error
	}{
		{"GetJob", "GetJob", "get job: ", func() error { _, err := st.GetJob(scoped, org, uuid.New()); return err }},
		{"CreateSyncJobOnce lookup", "GetJob", "read the repository's queued sync job: ", func() error {
			_, _, err := st.CreateSyncJobOnce(scoped, newJob(org, zone, jobs.KindSyncRepo, jobs.StatusQueued), payload, repo)
			return err
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			failer.Fail(tt.query, 1)
			defer failer.Reset()
			err := tt.call()
			if !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), tt.want) {
				t.Fatalf("error = %v, want one wrapping context.Canceled behind %q", err, tt.want)
			}
		})
	}
}
