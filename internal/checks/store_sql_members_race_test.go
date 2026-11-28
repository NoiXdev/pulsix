package checks_test

import (
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/checks"
	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/db/testdb"
)

// setResult is one SetGroupMember call's answer.
type setResult struct {
	m       checks.GroupMember
	changed bool
	err     error
}

// raceSetGroupMember (backlog 4.1 fix round 2) holds a first write of the
// entry open in its own transaction, starts SetGroupMember for want while
// that write is uncommitted (so the second statement blocks on the row),
// then commits the first and returns the second call's answer.
func raceSetGroupMember(t *testing.T, d *db.DB, st *checks.SQLStore, first, want checks.GroupMember) setResult {
	t.Helper()
	tx, err := d.Pool().Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op once committed
	row, err := gen.New(tx).UpsertMonitoringGroupHost(ctx, gen.UpsertMonitoringGroupHostParams{
		OrgID: first.OrgID, GroupID: first.GroupID, HostID: first.HostID, Mode: string(first.Mode),
	})
	if err != nil || row.Mode != string(first.Mode) {
		t.Fatalf("first write = %+v, %v, want it to write %s", row, err, first.Mode)
	}
	done := make(chan setResult, 1)
	go func() {
		m, changed, err := st.SetGroupMember(db.WithOrgScope(ctx, want.OrgID), want)
		done <- setResult{m, changed, err}
	}()
	// Let the second statement reach the row lock the first one holds.
	select {
	case r := <-done:
		t.Fatalf("the second write did not wait for the first: %+v", r)
	case <-time.After(300 * time.Millisecond):
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case r := <-done:
		return r
	case <-time.After(10 * time.Second):
		t.Fatal("the second write never finished")
		return setResult{}
	}
}

// TestSQLStoreSetGroupMemberConcurrentSameMode: two first-time writes of
// the same mode at once (a double-click) both succeed; the one that waited
// wrote nothing and reports the stored mode.
func TestSQLStoreSetGroupMemberConcurrentSameMode(t *testing.T) {
	d := testdb.Open(t)
	org := seedOrg(t, d, "members-race-same")
	st := checks.NewSQLStore(d)
	host := seedHost(t, d, org, "members-race-same-h")
	g, err := st.Create(db.WithOrgScope(ctx, org), checks.Group{ID: uuid.Must(uuid.NewV7()), OrgID: org, Name: "db", Selector: "role=db"})
	if err != nil {
		t.Fatal(err)
	}
	m := checks.GroupMember{OrgID: org, GroupID: g.ID, HostID: host, Mode: checks.MemberAdded}
	r := raceSetGroupMember(t, d, st, m, m)
	if r.err != nil || r.changed || r.m.Mode != checks.MemberAdded || r.m.HostID != host {
		t.Fatalf("second write = %+v, want the stored added entry, unchanged, no error", r)
	}
}

// TestSQLStoreSetGroupMemberConcurrentFlip: while another transaction flips
// an added host to excluded, a write of excluded waits, writes nothing and
// reports the mode now stored — never the one it started out seeing.
func TestSQLStoreSetGroupMemberConcurrentFlip(t *testing.T) {
	d := testdb.Open(t)
	org := seedOrg(t, d, "members-race-flip")
	scoped := db.WithOrgScope(ctx, org)
	st := checks.NewSQLStore(d)
	host := seedHost(t, d, org, "members-race-flip-h")
	g, err := st.Create(scoped, checks.Group{ID: uuid.Must(uuid.NewV7()), OrgID: org, Name: "db", Selector: "role=db"})
	if err != nil {
		t.Fatal(err)
	}
	added := checks.GroupMember{OrgID: org, GroupID: g.ID, HostID: host, Mode: checks.MemberAdded}
	if _, _, err := st.SetGroupMember(scoped, added); err != nil {
		t.Fatal(err)
	}
	excluded := added
	excluded.Mode = checks.MemberExcluded
	r := raceSetGroupMember(t, d, st, excluded, excluded)
	if r.err != nil || r.changed || r.m.Mode != checks.MemberExcluded {
		t.Fatalf("second write = %+v, want the stored excluded entry, unchanged, no error", r)
	}
	list, err := st.ListGroupMembers(scoped, org)
	if err != nil || len(list) != 1 || list[0].Mode != checks.MemberExcluded {
		t.Fatalf("stored = %+v, %v", list, err)
	}
}

// TestSQLStoreSetGroupMemberConcurrentPair: two SetGroupMember calls of the
// same new mode released together, over several hosts: both succeed,
// exactly one reports the change, and both report the stored mode.
func TestSQLStoreSetGroupMemberConcurrentPair(t *testing.T) {
	d := testdb.Open(t)
	org := seedOrg(t, d, "members-race-pair")
	scoped := db.WithOrgScope(ctx, org)
	st := checks.NewSQLStore(d)
	g, err := st.Create(scoped, checks.Group{ID: uuid.Must(uuid.NewV7()), OrgID: org, Name: "db", Selector: ""})
	if err != nil {
		t.Fatal(err)
	}
	for i := range 10 {
		host := seedHost(t, d, org, "members-race-pair-"+string(rune('a'+i)))
		m := checks.GroupMember{OrgID: org, GroupID: g.ID, HostID: host, Mode: checks.MemberExcluded}
		start := make(chan struct{})
		results := make(chan setResult, 2)
		for range 2 {
			go func() {
				<-start
				got, changed, err := st.SetGroupMember(scoped, m)
				results <- setResult{got, changed, err}
			}()
		}
		close(start)
		changes := 0
		for range 2 {
			r := <-results
			if r.err != nil || r.m.Mode != checks.MemberExcluded || r.m.HostID != host {
				t.Fatalf("host %d: %+v", i, r)
			}
			if r.changed {
				changes++
			}
		}
		if changes != 1 {
			t.Fatalf("host %d: %d calls report a change, want exactly 1", i, changes)
		}
	}
}
