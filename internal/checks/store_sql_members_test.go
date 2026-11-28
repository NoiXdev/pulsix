package checks_test

import (
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/checks"
	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/db/testdb"
)

// TestSQLStoreGroupMembersRoundTrip (backlog 4.1): a host is added, then
// excluded (the same row, never both), listed, removed, and a second
// removal is ErrNotFound.
func TestSQLStoreGroupMembersRoundTrip(t *testing.T) {
	d := testdb.Open(t)
	org := seedOrg(t, d, "members-roundtrip")
	scoped := db.WithOrgScope(ctx, org)
	st := checks.NewSQLStore(d)
	host := seedHost(t, d, org, "members-roundtrip-h")
	g, err := st.Create(scoped, checks.Group{ID: uuid.Must(uuid.NewV7()), OrgID: org, Name: "db", Selector: "role=db"})
	if err != nil {
		t.Fatal(err)
	}

	added, changed, err := st.SetGroupMember(scoped, checks.GroupMember{OrgID: org, GroupID: g.ID, HostID: host, Mode: checks.MemberAdded})
	if err != nil {
		t.Fatal(err)
	}
	if !changed || added.Mode != checks.MemberAdded || added.UpdatedAt.IsZero() {
		t.Fatalf("added = %+v, changed %v", added, changed)
	}
	// Backdate the entry, so the comparisons below do not depend on two
	// statements' now() differing.
	if _, err := d.Pool().Exec(ctx, `UPDATE monitoring_group_hosts SET updated_at = updated_at - interval '1 hour' WHERE group_id = $1`, g.ID); err != nil {
		t.Fatal(err)
	}
	backdated, err := st.ListGroupMembers(scoped, org)
	if err != nil || len(backdated) != 1 {
		t.Fatalf("list = %+v, %v", backdated, err)
	}

	// The same mode again changes nothing, its time included.
	same, changed, err := st.SetGroupMember(scoped, checks.GroupMember{OrgID: org, GroupID: g.ID, HostID: host, Mode: checks.MemberAdded})
	if err != nil {
		t.Fatal(err)
	}
	if changed || same.Mode != checks.MemberAdded || !same.UpdatedAt.Equal(backdated[0].UpdatedAt) {
		t.Fatalf("same mode = %+v, changed %v, want unchanged at %v", same, changed, backdated[0].UpdatedAt)
	}

	// A new mode replaces the old one and records when.
	flipped, changed, err := st.SetGroupMember(scoped, checks.GroupMember{OrgID: org, GroupID: g.ID, HostID: host, Mode: checks.MemberExcluded})
	if err != nil {
		t.Fatal(err)
	}
	if !changed || flipped.Mode != checks.MemberExcluded || !flipped.UpdatedAt.After(backdated[0].UpdatedAt) {
		t.Fatalf("flipped = %+v, changed %v, want a later time than %v", flipped, changed, backdated[0].UpdatedAt)
	}
	list, err := st.ListGroupMembers(scoped, org)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].GroupID != g.ID || list[0].HostID != host || list[0].Mode != checks.MemberExcluded {
		t.Fatalf("list = %+v, want the one host excluded", list)
	}

	if err := st.DeleteGroupMember(scoped, org, g.ID, host); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteGroupMember(scoped, org, g.ID, host); !errors.Is(err, checks.ErrNotFound) {
		t.Fatalf("second delete = %v, want ErrNotFound", err)
	}
	if list, err := st.ListGroupMembers(scoped, org); err != nil || len(list) != 0 {
		t.Fatalf("list after delete = %+v, %v", list, err)
	}
}

// TestSQLStoreGroupMembersCrossOrg: the composite foreign keys refuse a
// host or a group of another organization, which reads ErrNotFound, and
// another organization never sees the rows.
func TestSQLStoreGroupMembersCrossOrg(t *testing.T) {
	d := testdb.Open(t)
	org := seedOrg(t, d, "members-cross-a")
	other := seedOrg(t, d, "members-cross-b")
	scoped := db.WithOrgScope(ctx, org)
	st := checks.NewSQLStore(d)
	host := seedHost(t, d, org, "members-cross-h")
	foreignHost := seedHost(t, d, other, "members-cross-fh")
	g, err := st.Create(scoped, checks.Group{ID: uuid.Must(uuid.NewV7()), OrgID: org, Name: "db", Selector: "role=db"})
	if err != nil {
		t.Fatal(err)
	}
	foreignGroup, err := st.Create(db.WithOrgScope(ctx, other), checks.Group{ID: uuid.Must(uuid.NewV7()), OrgID: other, Name: "db", Selector: "role=db"})
	if err != nil {
		t.Fatal(err)
	}

	cases := map[string]checks.GroupMember{
		"foreign host":  {OrgID: org, GroupID: g.ID, HostID: foreignHost, Mode: checks.MemberAdded},
		"foreign group": {OrgID: org, GroupID: foreignGroup.ID, HostID: host, Mode: checks.MemberAdded},
		"missing host":  {OrgID: org, GroupID: g.ID, HostID: uuid.Must(uuid.NewV7()), Mode: checks.MemberAdded},
	}
	for name, m := range cases {
		if _, _, err := st.SetGroupMember(scoped, m); !errors.Is(err, checks.ErrNotFound) {
			t.Fatalf("%s: err = %v, want ErrNotFound", name, err)
		}
	}
	if _, _, err := st.SetGroupMember(scoped, checks.GroupMember{OrgID: org, GroupID: g.ID, HostID: host, Mode: checks.MemberAdded}); err != nil {
		t.Fatal(err)
	}
	if list, err := st.ListGroupMembers(db.WithOrgScope(ctx, other), other); err != nil || len(list) != 0 {
		t.Fatalf("other organization's list = %+v, %v", list, err)
	}
	if err := st.DeleteGroupMember(db.WithOrgScope(ctx, other), other, g.ID, host); !errors.Is(err, checks.ErrNotFound) {
		t.Fatalf("delete from another organization = %v, want ErrNotFound", err)
	}
}

// TestSQLStoreGroupMembersCascade: deleting the host or the group deletes
// its rows.
func TestSQLStoreGroupMembersCascade(t *testing.T) {
	d := testdb.Open(t)
	org := seedOrg(t, d, "members-cascade")
	scoped := db.WithOrgScope(ctx, org)
	st := checks.NewSQLStore(d)
	h1 := seedHost(t, d, org, "members-cascade-1")
	h2 := seedHost(t, d, org, "members-cascade-2")
	g1, err := st.Create(scoped, checks.Group{ID: uuid.Must(uuid.NewV7()), OrgID: org, Name: "one", Selector: ""})
	if err != nil {
		t.Fatal(err)
	}
	g2, err := st.Create(scoped, checks.Group{ID: uuid.Must(uuid.NewV7()), OrgID: org, Name: "two", Selector: "role=x"})
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range []checks.GroupMember{
		{OrgID: org, GroupID: g1.ID, HostID: h1, Mode: checks.MemberAdded},
		{OrgID: org, GroupID: g1.ID, HostID: h2, Mode: checks.MemberExcluded},
		{OrgID: org, GroupID: g2.ID, HostID: h2, Mode: checks.MemberAdded},
	} {
		if _, _, err := st.SetGroupMember(scoped, m); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := gen.New(d.Pool()).DeleteHost(ctx, gen.DeleteHostParams{ID: h1, OrgID: org}); err != nil {
		t.Fatal(err)
	}
	if err := st.Delete(scoped, org, g2.ID); err != nil {
		t.Fatal(err)
	}
	list, err := st.ListGroupMembers(scoped, org)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].GroupID != g1.ID || list[0].HostID != h2 {
		t.Fatalf("list = %+v, want only g1's exclusion of h2", list)
	}
}
