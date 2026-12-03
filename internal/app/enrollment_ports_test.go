package app

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/agents"
	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/enrolltoken"
	"github.com/noixdev/pulsix/internal/jobs"
)

// TestJobEnrollmentTokensThroughTheRegistry: the queue's port mints one
// agent token per target through the real registry, carrying the host and
// name across, and revoking the job's tokens removes the unused ones. A
// registry failure is handed back as it is.
func TestJobEnrollmentTokensThroughTheRegistry(t *testing.T) {
	bg := context.Background()
	d := testdb.Open(t)
	q := gen.New(d.Pool())
	org, err := q.CreateOrganization(bg, gen.CreateOrganizationParams{ID: uuid.Must(uuid.NewV7()), Slug: "app-job-tokens", Name: "Job tokens"})
	if err != nil {
		t.Fatal(err)
	}
	zone, err := q.CreateZone(bg, gen.CreateZoneParams{ID: uuid.Must(uuid.NewV7()), OrgID: org.ID, Slug: "z", Name: "z"})
	if err != nil {
		t.Fatal(err)
	}
	host, err := q.CreateHost(bg, gen.CreateHostParams{ID: uuid.Must(uuid.NewV7()), OrgID: org.ID, ZoneID: zone.ID, Name: "web-1", Facts: []byte(`{}`)})
	if err != nil {
		t.Fatal(err)
	}
	jobID := uuid.Must(uuid.NewV7())
	if _, err := d.Pool().Exec(bg, `INSERT INTO jobs (id, org_id, zone_id, kind, run_group_id) VALUES ($1, $2, $3, 'run', $1)`, jobID, org.ID, zone.ID); err != nil {
		t.Fatal(err)
	}
	ctx := db.WithOrgScope(bg, org.ID)
	port := NewJobEnrollmentTokens(agents.NewService(agents.NewSQLStore(d), agents.WithCA(rolloutPin{})))

	got, err := port.MintJobTokens(ctx, org.ID, zone.ID, jobID, []jobs.EnrollTarget{{HostID: host.ID, Name: "web-1"}}, time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].HostID != host.ID || got[0].Name != "web-1" {
		t.Fatalf("minted = %+v, want one token for web-1", got)
	}
	if _, err := enrolltoken.ParseAgent(got[0].Token); err != nil {
		t.Fatalf("minted token is not an agent token: %v", err)
	}

	n, err := port.RevokeJobTokens(ctx, org.ID, jobID)
	if err != nil || n != 1 {
		t.Fatalf("revoke = %d, %v; want the one unused token", n, err)
	}

	done, cancel := context.WithCancel(ctx)
	cancel()
	_, err = port.MintJobTokens(done, org.ID, zone.ID, jobID, []jobs.EnrollTarget{{HostID: host.ID, Name: "web-1"}}, time.Now().Add(time.Hour))
	if !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), "hosts with an agent: ") {
		t.Fatalf("mint on an ended context = %v, want the registry's error", err)
	}
}
