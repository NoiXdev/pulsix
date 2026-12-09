package jobs

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/db/testdb"
)

// TestClaimJobUsesTheClaimIndexUnderAGenericPlan: the claim's inner scan
// still reads jobs_claim_idx (migration 00018) now that it also filters on
// the requeue backoff (backlog 2.164, plan R6): not_before is a filter on
// the queued rows the index yields in created_at order, so no new index is
// needed. Measured on the exact generated statement under a generic plan,
// over 20 000 queued jobs in four zones of which some wait out a backoff.
func TestClaimJobUsesTheClaimIndexUnderAGenericPlan(t *testing.T) {
	if testing.Short() {
		t.Skip("seeds 20 000 jobs")
	}
	ctx := context.Background()
	app := testdb.Open(t)
	owner, err := db.Open(ctx, testdb.URL(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(owner.Close)
	org := uuid.Must(uuid.NewV7())
	if _, err := gen.New(owner.Pool()).CreateOrganization(ctx, gen.CreateOrganizationParams{ID: org, Slug: "claimplan", Name: "claimplan"}); err != nil {
		t.Fatal(err)
	}
	zones := make([]uuid.UUID, 4)
	for i := range zones {
		zones[i] = uuid.Must(uuid.NewV7())
		if _, err := owner.Pool().Exec(ctx, `INSERT INTO zones (id, org_id, slug, name) VALUES ($1, $2, $3, $3)`, zones[i], org, fmt.Sprintf("z%d", i)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := owner.Pool().Exec(ctx, `
INSERT INTO jobs (id, org_id, zone_id, kind, run_group_id, created_at, not_before)
SELECT gen_random_uuid(), $1, ($2::uuid[])[1 + g % 4], 'adhoc', gen_random_uuid(), now() - make_interval(secs => g),
       CASE WHEN g % 50 = 0 THEN now() + interval '1 minute' END
FROM generate_series(1, 20000) AS g`, org, zones); err != nil {
		t.Fatal(err)
	}
	if _, err := owner.Pool().Exec(ctx, `ANALYZE jobs`); err != nil {
		t.Fatal(err)
	}
	// gen.ClaimJobParams order: worker, the manager's now, cancel stops
	// play, org, zones, check mode, pinned commit.
	args := fmt.Sprintf(`NULL, '%s', NULL, '%s', '{%s}', false, false`, time.Now().UTC().Format(time.RFC3339Nano), org, zones[0])
	plan, _ := explainGeneric(t, app, org, generatedQuery(t, "claimJob"), args, false)
	if !planUsesIndex(plan, "jobs_claim_idx") {
		pretty, _ := json.MarshalIndent(plan, "", " ")
		t.Fatalf("the claim's generic plan does not use jobs_claim_idx:\n%s", pretty)
	}
}
