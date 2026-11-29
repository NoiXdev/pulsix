package repos_test

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/repos"
)

// raceShare (backlog 2.149 fix round 1) makes repoID shared in a
// transaction it holds open — what shared.Converter.Share does to the row —
// starts write while that is uncommitted (so write has already read the
// row as the organization's own and then waits on its lock), commits, and
// returns write's answer.
func raceShare(t *testing.T, d *db.DB, orgID, repoID uuid.UUID, write func() error) error {
	t.Helper()
	tx, err := d.Pool().Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op once committed
	defID := uuid.Must(uuid.NewV7())
	if _, err := tx.Exec(ctx, `SELECT 1 FROM git_repos WHERE org_id = $1 AND id = $2 FOR UPDATE`, orgID, repoID); err != nil {
		t.Fatal(err)
	}
	mustExec(t, tx, `INSERT INTO shared_repos (id, name, url, branch, subpath, origin_org_id) VALUES ($1, 'infra', 'https://git.example.com/infra.git', 'main', '', $2)`, defID, orgID)
	mustExec(t, tx, `UPDATE git_repos SET shared_repo_id = $1 WHERE org_id = $2 AND id = $3`, defID, orgID, repoID)
	done := make(chan error, 1)
	go func() { done <- write() }()
	// The write must be blocked on the row lock before the conversion
	// commits, or the test would pass without the race.
	testdb.WaitForLockWaiter(t, "git_repos", 10*time.Second)
	select {
	case err := <-done:
		t.Fatalf("the write did not wait for the conversion: %v", err)
	default:
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		return err
	case <-time.After(10 * time.Second):
		t.Fatal("the write never finished")
		return nil
	}
}

func mustExec(t *testing.T, tx pgx.Tx, sql string, args ...any) {
	t.Helper()
	if _, err := tx.Exec(ctx, sql, args...); err != nil {
		t.Fatal(err)
	}
}

func seedOwnRepo(t *testing.T, d *db.DB, slug string) (orgID, repoID uuid.UUID) {
	t.Helper()
	orgID = seedOrg(t, gen.New(d.Pool()), slug)
	repoID = uuid.Must(uuid.NewV7())
	if _, err := d.Exec(db.WithOrgScope(ctx, orgID),
		`INSERT INTO git_repos (id, org_id, name, url, branch, subpath) VALUES ($1, $2, 'infra', 'https://git.example.com/infra.git', 'main', '')`,
		repoID, orgID); err != nil {
		t.Fatal(err)
	}
	return orgID, repoID
}

// A delete that read the row before "Make shared" committed must not
// remove the organization's projection: it is refused like a delete of an
// already shared repository.
func TestDeleteLosingTheRaceToMakeSharedIsRefused(t *testing.T) {
	d := testdb.Open(t)
	orgID, repoID := seedOwnRepo(t, d, "race-delete")
	svc := repos.NewService(repos.NewSQLStore(d), nil, nil)
	err := raceShare(t, d, orgID, repoID, func() error { return svc.Delete(ctx, orgID, repoID) })
	if !errors.Is(err, repos.ErrForbidden) {
		t.Fatalf("delete err = %v, want ErrForbidden", err)
	}
	var shared *uuid.UUID
	if err := d.Pool().QueryRow(ctx, `SELECT shared_repo_id FROM git_repos WHERE id = $1`, repoID).Scan(&shared); err != nil || shared == nil {
		t.Fatalf("projection after the refused delete: %v, %v", shared, err)
	}
}

// An edit that read the row before "Make shared" committed must not change
// the projection's shared fields: it is refused like an edit of an already
// shared repository.
func TestUpdateLosingTheRaceToMakeSharedIsRefused(t *testing.T) {
	d := testdb.Open(t)
	orgID, repoID := seedOwnRepo(t, d, "race-update")
	svc := repos.NewService(repos.NewSQLStore(d), nil, nil)
	err := raceShare(t, d, orgID, repoID, func() error {
		_, err := svc.Update(ctx, orgID, repoID, repos.UpdateInput{Name: "renamed", URL: "https://git.example.com/other.git", Branch: "main"})
		return err
	})
	if !errors.Is(err, repos.ErrInvalidInput) {
		t.Fatalf("update err = %v, want ErrInvalidInput (the shared-field refusal)", err)
	}
	var name, url string
	if err := d.Pool().QueryRow(ctx, `SELECT name, url FROM git_repos WHERE id = $1`, repoID).Scan(&name, &url); err != nil {
		t.Fatal(err)
	}
	if name != "infra" || url != "https://git.example.com/infra.git" {
		t.Fatalf("projection changed by the refused edit: %s %s", name, url)
	}
}
