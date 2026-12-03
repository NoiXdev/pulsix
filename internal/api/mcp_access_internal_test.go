package api

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/auth"
	"github.com/noixdev/pulsix/internal/tenancy"
)

// extrasStore answers the membership and extra-permission reads of the
// assistant endpoint's access port.
type extrasStore struct {
	tenancy.Store
	role     tenancy.Role
	err      error
	extraErr error
	extras   []tenancy.Permission
}

func (s extrasStore) GetMembership(context.Context, uuid.UUID, uuid.UUID) (tenancy.Role, error) {
	return s.role, s.err
}

func (s extrasStore) HasExtraPermission(_ context.Context, _, _ uuid.UUID, perm tenancy.Permission) (bool, error) {
	return slices.Contains(s.extras, perm), s.extraErr
}

func accessWith(s extrasStore) mcpAccess {
	return mcpAccess{Deps{Tenancy: tenancy.NewService(s, nil, "", time.Now)}}
}

// TestMCPAccessEffectiveRoleFailures: a principal without a token cannot
// carry a token scope, and a membership that cannot be read fails closed
// with the read named.
func TestMCPAccessEffectiveRoleFailures(t *testing.T) {
	boom := errors.New("boom")
	org := uuid.New()
	if _, err := accessWith(extrasStore{}).EffectiveRole(context.Background(), auth.Principal{UserID: uuid.New()}, auth.TokenScope{}, org); err == nil ||
		err.Error() != "token scope without a token id" {
		t.Fatalf("no token id: %v", err)
	}
	tok := uuid.New()
	_, err := accessWith(extrasStore{err: boom}).EffectiveRole(context.Background(), auth.Principal{UserID: uuid.New(), TokenID: &tok}, auth.TokenScope{OrgID: org}, org)
	if !errors.Is(err, boom) || !strings.HasPrefix(err.Error(), "membership: ") {
		t.Fatalf("membership read fails: %v", err)
	}
}

// TestMCPAccessExtras: a personal token at the member's role carries the
// member's extra permissions beyond that role; an organization token
// carries none; a read that fails names what it read.
func TestMCPAccessExtras(t *testing.T) {
	boom := errors.New("boom")
	org, tok := uuid.New(), uuid.New()
	p := auth.Principal{UserID: uuid.New(), TokenID: &tok}
	personal := auth.TokenScope{Kind: auth.TokenKindAPI, Personal: true}
	grantable := tenancy.GrantableExtras()
	if len(grantable) == 0 {
		t.Fatal("no grantable extras to test with")
	}
	held := grantable[0]
	for _, tc := range []struct {
		name    string
		store   extrasStore
		ts      auth.TokenScope
		want    []tenancy.Permission
		wantErr error
		wantMsg string
	}{
		{name: "personal token carries the extras", store: extrasStore{role: tenancy.RoleViewer, extras: []tenancy.Permission{held}}, ts: personal,
			want: []tenancy.Permission{held}},
		{name: "organization token carries none", store: extrasStore{role: tenancy.RoleViewer, extras: []tenancy.Permission{held}},
			ts: auth.TokenScope{Kind: auth.TokenKindAPI, OrgID: org}},
		{name: "membership read fails", store: extrasStore{err: boom}, ts: personal, wantErr: boom, wantMsg: "membership: "},
		{name: "extra permission read fails", store: extrasStore{role: tenancy.RoleViewer, extraErr: boom}, ts: personal,
			wantErr: boom, wantMsg: "extra permission: "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := accessWith(tc.store).Extras(context.Background(), p, tc.ts, org, tenancy.RoleViewer)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) || !strings.HasPrefix(err.Error(), tc.wantMsg) || got != nil {
					t.Fatalf("Extras = %v, %v; want %v with prefix %q", got, err, tc.wantErr, tc.wantMsg)
				}
				return
			}
			if err != nil || !slices.Equal(got, tc.want) {
				t.Fatalf("Extras = %v, %v; want %v", got, err, tc.want)
			}
		})
	}
}
