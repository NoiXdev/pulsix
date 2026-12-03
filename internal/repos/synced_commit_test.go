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
	"github.com/noixdev/pulsix/internal/jobs"
	"github.com/noixdev/pulsix/internal/repos"
	"github.com/noixdev/pulsix/internal/varsource"
)

// TestSyncedCommitSaysWhetherARunMayPinIt (spec 2026-11-25 A, D3): the
// commit of the repository's last successful sync, and why a run cannot
// be pinned to it: never synced, synced by a worker that reports no
// commit, synced before the sync recorded what it fetched, or the URL,
// branch or subpath changed after the sync.
func TestSyncedCommitSaysWhetherARunMayPinIt(t *testing.T) {
	d := testdb.Open(t)
	svc := repos.NewService(repos.NewSQLStore(d), nil, nil)
	org := seedOrg(t, gen.New(d.Pool()), "synced-commit-org")
	scoped := db.WithOrgScope(ctx, org)
	repoID := seedSourcesRepo(t, d, org, "infra")
	repo, err := svc.Get(scoped, org, repoID)
	if err != nil {
		t.Fatal(err)
	}
	ref := jobs.SyncedRef(repo.URL, repo.Branch, repo.Subpath)
	at := time.Date(2026, 11, 25, 9, 0, 0, 0, time.UTC)
	report := func(commit string, failed bool) []byte {
		return encodeReport(t, varsource.Report{Commit: commit, Failed: failed, Playbooks: []varsource.Playbook{playbookSource("site.yml")}, Notes: []varsource.Note{}})
	}
	record := func(raw []byte, syncedRef string) {
		t.Helper()
		at = at.Add(time.Minute)
		if _, err := svc.RecordVarSources(scoped, org, repoID, at, raw, nil, syncedRef, time.Time{}); err != nil {
			t.Fatal(err)
		}
	}
	expect := func(step string, want repos.SyncedCommit) {
		t.Helper()
		current, err := svc.Get(scoped, org, repoID)
		if err != nil {
			t.Fatal(err)
		}
		got, err := svc.SyncedCommit(scoped, org, current)
		if err != nil {
			t.Fatalf("%s: %v", step, err)
		}
		if got != want {
			t.Fatalf("%s: SyncedCommit = %+v, want %+v", step, got, want)
		}
	}
	setBranch := func(branch string) {
		t.Helper()
		if _, err := d.Exec(scoped, `UPDATE git_repos SET branch = $2 WHERE id = $1`, repoID, branch); err != nil {
			t.Fatal(err)
		}
	}

	expect("never synced", repos.SyncedCommit{Stale: repos.CommitNeverSynced})

	record(report(commitA, false), "")
	expect("synced before the record said what it fetched", repos.SyncedCommit{Commit: commitA, Stale: repos.CommitSyncUnrecorded})

	record(report(commitA, false), ref)
	expect("synced", repos.SyncedCommit{Commit: commitA})

	setBranch("dev")
	expect("branch changed after the sync", repos.SyncedCommit{Commit: commitA, Stale: repos.CommitRepoChanged})
	setBranch(repo.Branch)

	// A read that kept the previous commit keeps what that commit was
	// fetched from: a failed read, and one without a commit.
	other := jobs.SyncedRef(repo.URL, "dev", repo.Subpath)
	record(report(commitB, true), other)
	expect("after a failed read", repos.SyncedCommit{Commit: commitA})
	record(report("", false), other)
	expect("after a read without a commit", repos.SyncedCommit{Commit: commitA})

	record(report(commitB, false), ref)
	expect("synced again", repos.SyncedCommit{Commit: commitB})

	// A worker that reads no sources reports no commit: the record's is an
	// older sync's.
	record(nil, ref)
	expect("synced by an older worker", repos.SyncedCommit{Commit: commitB, Stale: repos.CommitNotReported})
}

// TestLastSyncedReadsTheRecordedCommit: LastSynced finds nothing before a
// sync recorded a commit, then the commit with the time of the sync that
// fetched it and SyncedCommit's verdict; a failing read names the read.
func TestLastSyncedReadsTheRecordedCommit(t *testing.T) {
	d := testdb.Open(t)
	svc := repos.NewService(repos.NewSQLStore(d), nil, nil)
	org := seedOrg(t, gen.New(d.Pool()), "last-synced-org")
	scoped := db.WithOrgScope(ctx, org)
	repoID := seedSourcesRepo(t, d, org, "infra")
	repo, err := svc.Get(scoped, org, repoID)
	if err != nil {
		t.Fatal(err)
	}
	ref := jobs.SyncedRef(repo.URL, repo.Branch, repo.Subpath)
	report := func(commit string) []byte {
		return encodeReport(t, varsource.Report{Commit: commit, Playbooks: []varsource.Playbook{playbookSource("site.yml")}, Notes: []varsource.Note{}})
	}
	claimed := time.Date(2026, 11, 25, 8, 30, 0, 0, time.UTC)

	if _, found, err := svc.LastSynced(scoped, org, repo); err != nil || found {
		t.Fatalf("never synced: found = %v, %v; want nothing", found, err)
	}
	if _, err := svc.RecordVarSources(scoped, org, repoID, claimed.Add(time.Minute), report(""), nil, ref, claimed); err != nil {
		t.Fatal(err)
	}
	if _, found, err := svc.LastSynced(scoped, org, repo); err != nil || found {
		t.Fatalf("a sync without a commit: found = %v, %v; want nothing", found, err)
	}
	if got, err := svc.SyncedCommit(scoped, org, repo); err != nil || got != (repos.SyncedCommit{Stale: repos.CommitNeverSynced}) {
		t.Fatalf("SyncedCommit after a sync without a commit = %+v, %v", got, err)
	}

	if _, err := svc.RecordVarSources(scoped, org, repoID, claimed.Add(2*time.Minute), report(commitA), nil, ref, claimed.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	last, found, err := svc.LastSynced(scoped, org, repo)
	if err != nil || !found || last.Commit != commitA || last.Stale != "" || !last.At.Equal(claimed.Add(time.Minute)) {
		t.Fatalf("LastSynced = %+v, %v, %v; want %s claimed at %v and pinnable", last, found, err, commitA, claimed.Add(time.Minute))
	}
	changed := repo
	changed.Branch = "dev"
	if last, _, err := svc.LastSynced(scoped, org, changed); err != nil || last.Stale != repos.CommitRepoChanged {
		t.Fatalf("LastSynced for a changed branch = %+v, %v; want %q", last, err, repos.CommitRepoChanged)
	}

	dead, cancel := context.WithCancel(scoped)
	cancel()
	if _, _, err := svc.LastSynced(dead, org, repo); !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), "get the repository's last sync: ") {
		t.Fatalf("LastSynced on an ended context = %v", err)
	}
	if _, err := svc.SyncedCommit(dead, org, repo); !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), "get the repository's last sync: ") {
		t.Fatalf("SyncedCommit on an ended context = %v", err)
	}
}
