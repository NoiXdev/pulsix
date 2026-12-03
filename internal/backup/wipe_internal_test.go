package backup

import (
	"context"
	"net/url"
	"strings"
	"testing"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/testdb"
)

// TestWipeIsAllOrNothing: a drop that cannot run (a table another
// session holds a lock on, with the restoring role's lock_timeout short)
// fails the wipe, naming the statement, and what the role dropped before it
// comes back.
func TestWipeIsAllOrNothing(t *testing.T) {
	ctx := context.Background()
	ownerURL, err := url.Parse(testdb.FreshDatabase(t))
	if err != nil {
		t.Fatal(err)
	}
	// pgx hands an unknown URL parameter to the server as a setting.
	q := ownerURL.Query()
	q.Set("lock_timeout", "200")
	ownerURL.RawQuery = q.Encode()
	owner, err := db.Open(ctx, ownerURL.String())
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close()
	if _, err := owner.Pool().Exec(ctx, `CREATE VIEW owner_view AS SELECT 1 AS one; CREATE TABLE held (id int)`); err != nil {
		t.Fatal(err)
	}

	holder, err := owner.Pool().Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = holder.Rollback(ctx) }()
	if _, err := holder.Exec(ctx, `LOCK TABLE held IN ACCESS SHARE MODE`); err != nil {
		t.Fatal(err)
	}

	err = wipe(ctx, owner.Pool())
	if err == nil || !strings.HasPrefix(err.Error(), "wipe: DROP TABLE IF EXISTS public.held CASCADE: ") || !strings.Contains(err.Error(), "lock timeout") {
		t.Fatalf("wipe = %v; want the blocked drop named", err)
	}
	var views int
	if err := owner.Pool().QueryRow(ctx, `SELECT count(*) FROM pg_views WHERE schemaname = 'public' AND viewname = 'owner_view'`).Scan(&views); err != nil {
		t.Fatal(err)
	}
	if views != 1 {
		t.Fatal("the view dropped before the failure stayed dropped")
	}
}
