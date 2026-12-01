package mcp_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/hosts"
	"github.com/noixdev/pulsix/internal/rollout"
	"github.com/noixdev/pulsix/internal/tenancy"
)

var deviceTools = []string{"list_waiting_devices", "approve_device", "reject_device"}

// waitingDevices enrols n devices through a link that needs approval.
func (f orgFixture) waitingDevices(t *testing.T, n int) []uuid.UUID {
	t.Helper()
	l, err := f.s.Rollout.CreateLink(f.scoped, f.org, rollout.LinkInput{Name: "staff", DisplayName: "X", ZoneID: f.zone,
		MaxDevices: 10, ExpiresAt: time.Now().Add(time.Hour), NeedsApproval: true})
	if err != nil {
		t.Fatal(err)
	}
	out := make([]uuid.UUID, n)
	for i := range out {
		if err := f.s.DB.WithWriteTx(f.scoped, f.org, func(ctx context.Context) error {
			d, err := f.s.Rollout.EnrolDevice(ctx, f.org, l.ID, "mac-"+string(rune('a'+i)))
			out[i] = d.HostID
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	return out
}

// member adds a member at role, with devices.approve as an extra when
// extra, and returns a personal assistant token of theirs granted at cap.
func (f orgFixture) member(t *testing.T, role, cap tenancy.Role, extra bool, areas ...tenancy.Area) (uuid.UUID, string) {
	t.Helper()
	user := f.s.SeedUser(uuid.NewString()+"@example.test", "correct horse battery")
	f.s.AddMember(f.org, user, role)
	if extra {
		if _, err := f.s.DB.Pool().Exec(context.Background(),
			`INSERT INTO org_member_permissions (org_id, user_id, permission) VALUES ($1, $2, 'devices.approve')`, f.org, user); err != nil {
			t.Fatal(err)
		}
	}
	id, tok := f.s.PersonalToken(t, user, map[uuid.UUID]tenancy.Role{f.org: cap}, areas...)
	return id, tok
}

// TestToolsForDevicesFollowExtras: the device tools are listed for a
// personal assistant token whose member holds devices.approve by role or
// extra, at the member's role, and with the area; the decisions never for
// an organization token.
func TestToolsForDevicesFollowExtras(t *testing.T) {
	f := newOrgFixture(t, tenancy.AreaInventoryRead)
	area := tenancy.AreaDevicesApprove
	_, viaExtra := f.member(t, tenancy.RoleViewer, tenancy.RoleViewer, true, area)
	_, viaRole := f.member(t, tenancy.RoleOperator, tenancy.RoleOperator, false, area)
	_, without := f.member(t, tenancy.RoleViewer, tenancy.RoleViewer, false, area)
	_, capped := f.member(t, tenancy.RoleOperator, tenancy.RoleViewer, true, area)
	_, noArea := f.member(t, tenancy.RoleViewer, tenancy.RoleViewer, true, tenancy.AreaInventoryRead)
	orgTok := f.s.AssistantTokenFor(t, f.org, f.owner, tenancy.RoleOperator, area)
	cases := []struct {
		name string
		tok  string
		want []string
	}{
		{"via extra", viaExtra, deviceTools},
		{"via role", viaRole, deviceTools},
		{"without devices.approve", without, nil},
		{"capped below the member's role", capped, nil},
		{"without the area", noArea, nil},
		{"organization token holding the area", orgTok, []string{"list_waiting_devices"}},
	}
	for _, tc := range cases {
		names := toolNames(t, mustConnect(t, f.s, tc.tok))
		for _, n := range deviceTools {
			if want := slices.Contains(tc.want, n); names[n] != want {
				t.Errorf("%s: %s listed = %v, want %v", tc.name, n, names[n], want)
			}
		}
	}
}

// TestAssistantApprovesAndRejectsDevices: a viewer's personal assistant
// token, holding devices.approve as an extra, lists the waiting devices,
// approves one (monitoring on) and rejects the other (host gone), each
// audited with the token as the actor.
func TestAssistantApprovesAndRejectsDevices(t *testing.T) {
	f := newOrgFixture(t, tenancy.AreaInventoryRead)
	devs := f.waitingDevices(t, 2)
	tokID, tok := f.member(t, tenancy.RoleViewer, tenancy.RoleViewer, true, tenancy.AreaDevicesApprove)
	cs := mustConnect(t, f.s, tok)

	text := callOK(t, cs, "list_waiting_devices", nil, nil)
	for _, d := range devs {
		if !strings.Contains(text, d.String()) {
			t.Fatalf("list_waiting_devices lacks %s:\n%s", d, text)
		}
	}
	callOK(t, cs, "approve_device", map[string]any{"host_id": devs[0].String()}, nil)
	h, err := f.s.Deps.Hosts.GetHost(f.scoped, f.org, devs[0])
	if err != nil || !h.Monitored {
		t.Fatalf("approved host = %+v, %v; want monitored", h, err)
	}
	callOK(t, cs, "reject_device", map[string]any{"host_id": devs[1].String()}, nil)
	if _, err := f.s.Deps.Hosts.GetHost(f.scoped, f.org, devs[1]); !errors.Is(err, hosts.ErrNotFound) {
		t.Fatalf("rejected host: err = %v, want not found", err)
	}
	if text, isErr := call(t, cs, "approve_device", map[string]any{"host_id": devs[0].String()}); !isErr || !strings.Contains(strings.ToLower(text), "not found") {
		t.Fatalf("approving again = %v %s, want not found", isErr, text)
	}
	for _, action := range []string{"POST approveDevice", "POST rejectDevice"} {
		var actor uuid.UUID
		var meta string
		if err := f.s.DB.Pool().QueryRow(context.Background(),
			`SELECT actor_token_id, coalesce(meta::text, '') FROM audit_events WHERE org_id = $1 AND action = $2`, f.org, action).Scan(&actor, &meta); err != nil {
			t.Fatalf("%s: %v", action, err)
		}
		if actor != tokID {
			t.Errorf("%s actor token = %s, want %s", action, actor, tokID)
		}
		if !strings.Contains(meta, "via_extra_permission") {
			t.Errorf("%s meta = %s, want via_extra_permission", action, meta)
		}
	}
}
