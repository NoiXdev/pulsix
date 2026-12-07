package repos_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/repos"
	"github.com/noixdev/pulsix/internal/varsource"
)

// TestVarSourcesStoreNamesTheFailingStep: each statement of replacing a
// repository's variable sources fails in turn (testdb.QueryFailer) and
// leaves the earlier record; the other reads and the unread mark surface a
// database failure; a stored record whose columns no longer decode fails
// its reads naming the column.
func TestVarSourcesStoreNamesTheFailingStep(t *testing.T) {
	failer := &testdb.QueryFailer{}
	d := testdb.OpenTraced(t, failer)
	q := gen.New(d.Pool())
	store := repos.NewSQLStore(d)
	org := seedOrg(t, q, "var-sources-steps")
	scoped := db.WithOrgScope(ctx, org)
	repoID := seedSourcesRepo(t, d, org, "infra")
	t0 := time.Date(2026, 11, 5, 9, 0, 0, 0, time.UTC)
	rec := repos.SourcesRecord{Commit: commitA, SyncedAt: t0, WorkerReads: true}
	if err := store.ReplaceVarSources(scoped, org, repoID, rec, []varsource.Playbook{playbookSource("deploy.yml", "app_version")}, nil); err != nil {
		t.Fatal(err)
	}
	next := rec
	next.Commit = commitB
	replace := func() error {
		return store.ReplaceVarSources(scoped, org, repoID, next, []varsource.Playbook{playbookSource("site.yml", "env")}, nil)
	}
	for _, c := range []struct{ query, want string }{
		{"UpsertRepoVarSources", "upsert repo variable sources: "},
		{"DeleteRepoPlaybookSources", "delete repo playbook sources: "},
		{"InsertRepoPlaybookSource", "insert repo playbook source \"site.yml\": "},
	} {
		t.Run(c.query, func(t *testing.T) {
			failer.Fail(c.query, 1)
			defer failer.Reset()
			if err := replace(); !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), c.want) {
				t.Fatalf("err = %v, want context.Canceled behind %q", err, c.want)
			}
		})
	}
	got, err := store.GetVarSources(scoped, org, repoID)
	if err != nil || got.Commit != commitA {
		t.Fatalf("record after the failures = %+v, %v; want commit A", got, err)
	}

	dead, cancel := context.WithCancel(scoped)
	cancel()
	for _, c := range []struct {
		name, want string
		call       func() error
	}{
		{"MarkVarSourcesUnread", "mark repo variable sources unread: ", func() error { return store.MarkVarSourcesUnread(dead, org, repoID, t0) }},
		{"ListPlaybookSources", "list repo playbook sources: ", func() error { _, err := store.ListPlaybookSources(dead, org, repoID); return err }},
		{"ReplaceVarSources", "begin replace variable sources: ", func() error {
			return store.ReplaceVarSources(dead, org, repoID, next, nil, nil)
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			if err := c.call(); !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), c.want) {
				t.Fatalf("err = %v, want context.Canceled behind %q", err, c.want)
			}
		})
	}

	for column, want := range map[string]string{
		"left_out":    "decode left-out playbooks: ",
		"notes":       "decode variable source notes: ",
		"vault_names": "decode vault names: ",
	} {
		t.Run("stored "+column, func(t *testing.T) {
			if _, err := d.Pool().Exec(ctx, `UPDATE repo_var_sources SET `+column+` = '"x"'::jsonb WHERE repo_id = $1`, repoID); err != nil {
				t.Fatal(err)
			}
			defer func() {
				if _, err := d.Pool().Exec(ctx, `UPDATE repo_var_sources SET left_out = '[]'::jsonb, notes = '[]'::jsonb, vault_names = NULL WHERE repo_id = $1`, repoID); err != nil {
					t.Fatal(err)
				}
			}()
			if _, err := store.GetVarSources(scoped, org, repoID); err == nil || !strings.HasPrefix(err.Error(), want) {
				t.Fatalf("GetVarSources = %v, want %q", err, want)
			}
			if _, _, err := store.GetPlaybookVarSource(scoped, org, repoID, "deploy.yml"); err == nil || !strings.HasPrefix(err.Error(), want) {
				t.Fatalf("GetPlaybookVarSource = %v, want %q", err, want)
			}
		})
	}
}
