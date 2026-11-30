package tenancy_test

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/tenancy"
)

// extrasFixture is an organization with an owner and a viewer member.
func extrasFixture(t *testing.T) (*tenancy.SQLStore, *gen.Queries, uuid.UUID, uuid.UUID) {
	t.Helper()
	d := testdb.Open(t)
	ctx := context.Background()
	q := gen.New(d.Pool())
	store := tenancy.NewSQLStore(d)
	org := tenancy.Org{ID: uuid.Must(uuid.NewV7()), Slug: "acme", Name: "Acme"}
	if err := store.CreateOrg(ctx, org); err != nil {
		t.Fatal(err)
	}
	owner := seedUser(t, q, "owner@example.test")
	viewer := seedUser(t, q, "viewer@example.test")
	if err := store.AddMembership(ctx, org.ID, owner, tenancy.RoleOwner); err != nil {
		t.Fatal(err)
	}
	if err := store.AddMembership(ctx, org.ID, viewer, tenancy.RoleViewer); err != nil {
		t.Fatal(err)
	}
	return store, q, org.ID, viewer
}

func TestSQLStoreExtraPermissions(t *testing.T) {
	store, _, org, viewer := extrasFixture(t)
	ctx := db.WithOrgScope(context.Background(), org)
	approve := []tenancy.Permission{tenancy.PermDevicesApprove}

	granted, revoked, err := store.ReplaceExtraPermissions(ctx, org, viewer, approve)
	if err != nil || !slices.Equal(granted, approve) || len(revoked) != 0 {
		t.Fatalf("grant: granted %v, revoked %v, err %v", granted, revoked, err)
	}
	granted, revoked, err = store.ReplaceExtraPermissions(ctx, org, viewer, approve)
	if err != nil || len(granted) != 0 || len(revoked) != 0 {
		t.Fatalf("grant again: granted %v, revoked %v, err %v; want no change", granted, revoked, err)
	}
	has, err := store.HasExtraPermission(ctx, org, viewer, tenancy.PermDevicesApprove)
	if err != nil || !has {
		t.Fatalf("HasExtraPermission = %v, %v; want true", has, err)
	}
	if has, _ := store.HasExtraPermission(ctx, org, viewer, tenancy.PermHostsWrite); has {
		t.Fatal("HasExtraPermission(hosts.write) = true without a row")
	}
	list, err := store.ListExtraPermissions(ctx, org, viewer)
	if err != nil || !slices.Equal(list, approve) {
		t.Fatalf("ListExtraPermissions = %v, %v", list, err)
	}
	members, err := store.ListMembers(ctx, org)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range members {
		want := []tenancy.Permission{}
		if m.UserID == viewer {
			want = approve
		}
		if !slices.Equal(m.ExtraPermissions, want) {
			t.Errorf("ListMembers: %s has %v, want %v", m.Email, m.ExtraPermissions, want)
		}
	}

	granted, revoked, err = store.ReplaceExtraPermissions(ctx, org, viewer, nil)
	if err != nil || len(granted) != 0 || !slices.Equal(revoked, approve) {
		t.Fatalf("revoke: granted %v, revoked %v, err %v", granted, revoked, err)
	}
	if has, _ := store.HasExtraPermission(ctx, org, viewer, tenancy.PermDevicesApprove); has {
		t.Fatal("HasExtraPermission after revoke = true")
	}
}

func TestSQLStoreExtraPermissionsNeedAMembership(t *testing.T) {
	store, q, org, _ := extrasFixture(t)
	stranger := seedUser(t, q, "stranger@example.test")
	ctx := db.WithOrgScope(context.Background(), org)
	_, _, err := store.ReplaceExtraPermissions(ctx, org, stranger, []tenancy.Permission{tenancy.PermDevicesApprove})
	if !errors.Is(err, tenancy.ErrNotFound) {
		t.Fatalf("extra for a non-member: %v, want ErrNotFound", err)
	}
}

// TestSQLStoreExtrasCascadeWithMembership: removing a member removes their
// extras, and rejoining does not revive them (spec security notes).
func TestSQLStoreExtrasCascadeWithMembership(t *testing.T) {
	store, _, org, viewer := extrasFixture(t)
	ctx := db.WithOrgScope(context.Background(), org)
	if _, _, err := store.ReplaceExtraPermissions(ctx, org, viewer, []tenancy.Permission{tenancy.PermDevicesApprove}); err != nil {
		t.Fatal(err)
	}
	if err := store.DeleteMembership(ctx, org, viewer); err != nil {
		t.Fatal(err)
	}
	if err := store.AddMembership(ctx, org, viewer, tenancy.RoleViewer); err != nil {
		t.Fatal(err)
	}
	if has, err := store.HasExtraPermission(ctx, org, viewer, tenancy.PermDevicesApprove); err != nil || has {
		t.Fatalf("extra after leaving and rejoining = %v, %v; want gone", has, err)
	}
}

// TestSQLStoreExtrasAreIsolatedPerOrgByRLS: inside another organization's
// scope a member's extras are invisible, whatever the query asks for.
func TestSQLStoreExtrasAreIsolatedPerOrgByRLS(t *testing.T) {
	store, _, org, viewer := extrasFixture(t)
	if _, _, err := store.ReplaceExtraPermissions(db.WithOrgScope(context.Background(), org), org, viewer, []tenancy.Permission{tenancy.PermDevicesApprove}); err != nil {
		t.Fatal(err)
	}
	other := db.WithOrgScope(context.Background(), uuid.Must(uuid.NewV7()))
	if has, err := store.HasExtraPermission(other, org, viewer, tenancy.PermDevicesApprove); err != nil || has {
		t.Fatalf("extra seen from another organization's scope = %v, %v", has, err)
	}
}

// TestSQLStoreUpdateExtraPermissions: the update hands decide the locked
// membership's role and the held set, writes its answer and echoes the
// stored set; decide's error writes nothing.
func TestSQLStoreUpdateExtraPermissions(t *testing.T) {
	store, q, org, viewer := extrasFixture(t)
	ctx := db.WithOrgScope(context.Background(), org)
	approve := []tenancy.Permission{tenancy.PermDevicesApprove}

	var sawRole tenancy.Role
	ch, err := store.UpdateExtraPermissions(ctx, org, viewer, func(role tenancy.Role, held []tenancy.Permission) ([]tenancy.Permission, error) {
		sawRole = role
		if len(held) != 0 {
			t.Errorf("held before any grant = %v", held)
		}
		return approve, nil
	})
	if err != nil || sawRole != tenancy.RoleViewer {
		t.Fatalf("grant: %v, role %q", err, sawRole)
	}
	if !slices.Equal(ch.Granted, approve) || len(ch.Revoked) != 0 || !slices.Equal(ch.Now, approve) {
		t.Fatalf("grant change = %+v", ch)
	}

	refused := errors.New("refused")
	if _, err := store.UpdateExtraPermissions(ctx, org, viewer, func(tenancy.Role, []tenancy.Permission) ([]tenancy.Permission, error) {
		return nil, refused
	}); !errors.Is(err, refused) {
		t.Fatalf("decide's error: %v", err)
	}
	if has, _ := store.HasExtraPermission(ctx, org, viewer, tenancy.PermDevicesApprove); !has {
		t.Fatal("a refused update changed the set")
	}

	stranger := seedUser(t, q, "stranger-update@example.test")
	if _, err := store.UpdateExtraPermissions(ctx, org, stranger, func(tenancy.Role, []tenancy.Permission) ([]tenancy.Permission, error) {
		t.Error("decide called for a non-member")
		return nil, nil
	}); !errors.Is(err, tenancy.ErrNotFound) {
		t.Fatalf("non-member: %v, want ErrNotFound", err)
	}
}

// TestSQLStoreUpdateExtraPermissionsLastWriterWins: a second update waits
// for the first one's lock on the membership, so it sees the first one's
// write as held and its own write is the one that stays (review finding 6).
func TestSQLStoreUpdateExtraPermissionsLastWriterWins(t *testing.T) {
	store, _, org, viewer := extrasFixture(t)
	ctx := db.WithOrgScope(context.Background(), org)
	approve := []tenancy.Permission{tenancy.PermDevicesApprove}

	firstIn, releaseFirst := make(chan struct{}), make(chan struct{})
	// Released on every way out, so a failing test never leaves the first
	// update parked on its connection.
	release := sync.OnceFunc(func() { close(releaseFirst) })
	defer release()
	firstDone := make(chan error, 1)
	go func() {
		_, err := store.UpdateExtraPermissions(ctx, org, viewer, func(tenancy.Role, []tenancy.Permission) ([]tenancy.Permission, error) {
			close(firstIn)
			<-releaseFirst
			return approve, nil
		})
		firstDone <- err
	}()
	<-firstIn

	type result struct {
		held []tenancy.Permission
		ch   tenancy.ExtraChange
		err  error
	}
	secondDone := make(chan result, 1)
	go func() {
		var r result
		r.ch, r.err = store.UpdateExtraPermissions(ctx, org, viewer, func(_ tenancy.Role, held []tenancy.Permission) ([]tenancy.Permission, error) {
			r.held = held
			return nil, nil
		})
		secondDone <- r
	}()
	select {
	case r := <-secondDone:
		t.Fatalf("the second update finished while the first held the membership: %+v", r)
	case <-time.After(300 * time.Millisecond):
	}
	release()
	if err := <-firstDone; err != nil {
		t.Fatal(err)
	}
	r := <-secondDone
	if r.err != nil {
		t.Fatal(r.err)
	}
	if !slices.Equal(r.held, approve) || !slices.Equal(r.ch.Revoked, approve) || len(r.ch.Now) != 0 {
		t.Fatalf("second update saw held %v, change %+v; want it to see and revoke the first one's grant", r.held, r.ch)
	}
	if has, _ := store.HasExtraPermission(ctx, org, viewer, tenancy.PermDevicesApprove); has {
		t.Fatal("the first writer's grant survived the later write")
	}
}

// TestSQLStoreRoleChangeDropsExtrasTheRoleHolds: the store drops, in the
// same transaction as the role change, every extra the new role holds, and
// keeps the rest, a demotion included (ruling R13). other starts as an
// admin with a planted extra, standing in for one above the old role's
// bar.
func TestSQLStoreRoleChangeDropsExtrasTheRoleHolds(t *testing.T) {
	store, q, org, viewer := extrasFixture(t)
	ctx := db.WithOrgScope(context.Background(), org)
	other := seedUser(t, q, "other-admin@example.test")
	if err := store.AddMembership(ctx, org, other, tenancy.RoleAdmin); err != nil {
		t.Fatal(err)
	}
	for _, u := range []uuid.UUID{viewer, other} {
		if _, _, err := store.ReplaceExtraPermissions(ctx, org, u, []tenancy.Permission{tenancy.PermDevicesApprove}); err != nil {
			t.Fatal(err)
		}
	}
	dropped, err := store.UpdateMembershipRole(ctx, org, viewer, tenancy.RoleOperator)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(dropped, []tenancy.Permission{tenancy.PermDevicesApprove}) {
		t.Fatalf("promotion reported dropped %v, want [devices.approve]", dropped)
	}
	if has, _ := store.HasExtraPermission(ctx, org, viewer, tenancy.PermDevicesApprove); has {
		t.Fatal("promotion to operator kept devices.approve")
	}
	dropped, err = store.UpdateMembershipRole(ctx, org, other, tenancy.RoleViewer)
	if err != nil {
		t.Fatal(err)
	}
	if len(dropped) != 0 {
		t.Fatalf("demotion reported dropped %v", dropped)
	}
	if has, _ := store.HasExtraPermission(ctx, org, other, tenancy.PermDevicesApprove); !has {
		t.Fatal("the demotion from admin to viewer dropped an extra the new role lacks")
	}
}
