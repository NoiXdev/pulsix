package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/auth"
	"github.com/noixdev/pulsix/internal/rollout"
	"github.com/noixdev/pulsix/internal/tenancy"
)

// Rollout links (backlog 3.137b, plan docs/superpowers/plans/2026-11-30-
// rollout-links-3.137b.md): people with hosts.write manage the links on
// the Agents page; people with devices.approve (by role, which every
// hosts.write holder has, or as an extra) see the devices waiting for
// approval and, in a signed-in session, approve or reject them.

type rolloutStatusDTO struct {
	Available        bool   `json:"available" doc:"Whether rollout links work on this manager"`
	Reason           string `json:"reason,omitempty" enum:"no_public_url,not_https,no_agent_endpoint,no_installer" doc:"Why not: no public address, an address that is not https, the agent endpoint switched off, or no signed installer ships yet"`
	BaseURL          string `json:"base_url" doc:"The address rollout links are built with"`
	SeparateListener bool   `json:"separate_listener" doc:"Whether a port of their own serves the rollout pages; false means the web interface's port serves them"`
}

type rolloutTagDTO struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

type rolloutLinkDTO struct {
	ID              string          `json:"id"`
	Name            string          `json:"name"`
	DisplayName     string          `json:"display_name" doc:"What the rollout page and the device's confirmation show"`
	ZoneID          string          `json:"zone_id"`
	ZoneName        string          `json:"zone_name"`
	Tags            []rolloutTagDTO `json:"tags" doc:"Tags every device the link enrols gets"`
	NeedsApproval   bool            `json:"needs_approval"`
	AllowProbing    bool            `json:"allow_probing" doc:"Whether the device's user is asked to let it check other hosts on their network"`
	MaxDevices      int             `json:"max_devices"`
	DevicesEnrolled int             `json:"devices_enrolled" doc:"Devices enrolled through the link, rejected ones included"`
	Waiting         int             `json:"waiting" doc:"Devices waiting for approval"`
	State           string          `json:"state" enum:"active,expired,full,revoked"`
	URL             string          `json:"url" doc:"The link to hand out"`
	ExpiresAt       time.Time       `json:"expires_at"`
	RevokedAt       *time.Time      `json:"revoked_at,omitempty"`
	CreatedAt       time.Time       `json:"created_at"`
}

// RolloutLinkBody creates a rollout link.
type RolloutLinkBody struct {
	Name          string           `json:"name" minLength:"1" maxLength:"64" doc:"A name for the link; the default tag rollout=<name> uses it"`
	DisplayName   string           `json:"display_name" minLength:"1" maxLength:"100" doc:"The name the rollout page and the device's confirmation show, for example the customer's company"`
	ZoneID        string           `json:"zone_id" doc:"The zone the devices land in"`
	Tags          *[]rolloutTagDTO `json:"tags,omitempty" maxItems:"20" doc:"Tags for every enrolled device; omitted gives rollout=<name>, an empty list none"`
	NeedsApproval *bool            `json:"needs_approval,omitempty" doc:"Whether a device waits for approval before it is monitored; default true"`
	AllowProbing  bool             `json:"allow_probing,omitempty" doc:"Whether devices may check other hosts once their user agrees; default false"`
	MaxDevices    int              `json:"max_devices" minimum:"1" maximum:"10000" doc:"How many devices the link enrols at most"`
	ExpiresAt     time.Time        `json:"expires_at" doc:"When the link stops working; at most 365 days ahead"`
}

type waitingDeviceDTO struct {
	HostID     string    `json:"host_id"`
	Name       string    `json:"name"`
	OS         string    `json:"os" doc:"The system the device's agent reported; empty until it did"`
	OSVersion  string    `json:"os_version"`
	LinkID     string    `json:"link_id"`
	LinkName   string    `json:"link_name"`
	EnrolledAt time.Time `json:"enrolled_at"`
}

type rolloutStatusOutput struct {
	Body struct {
		Rollout rolloutStatusDTO `json:"rollout"`
	}
}

type rolloutLinksOutput struct {
	Body struct {
		Links []rolloutLinkDTO `json:"links"`
	}
}

type rolloutLinkOutput struct {
	Body struct {
		Link rolloutLinkDTO `json:"link"`
	}
}

type waitingDevicesOutput struct {
	Body struct {
		Devices []waitingDeviceDTO `json:"devices"`
	}
}

type waitingDeviceOutput struct {
	Body struct {
		Device waitingDeviceDTO `json:"device"`
	}
}

// registerRolloutRoutes wires the rollout routes; nothing when the manager
// has no rollout service.
func registerRolloutRoutes(hapi huma.API, deps Deps) {
	if deps.Rollout == nil {
		return
	}
	svc := deps.Rollout

	huma.Get(hapi, "/api/v1/orgs/{org}/rollout", func(ctx context.Context, in *struct {
		Org string `path:"org"`
	}) (*rolloutStatusOutput, error) {
		if _, err := requireOrg(ctx, deps, in.Org, tenancy.PermHostsRead); err != nil {
			return nil, err
		}
		st := svc.Status()
		out := &rolloutStatusOutput{}
		out.Body.Rollout = rolloutStatusDTO{Available: st.Available, Reason: st.Reason, BaseURL: st.BaseURL, SeparateListener: st.Separate}
		return out, nil
	})

	huma.Get(hapi, "/api/v1/orgs/{org}/rollout-links", func(ctx context.Context, in *struct {
		Org string `path:"org"`
	}) (*rolloutLinksOutput, error) {
		scope, err := requireOrg(ctx, deps, in.Org, tenancy.PermHostsWrite)
		if err != nil {
			return nil, err
		}
		links, err := svc.ListLinks(ctx, scope.OrgID)
		if err != nil {
			return nil, mapRolloutErr(ctx, err)
		}
		out := &rolloutLinksOutput{}
		out.Body.Links = make([]rolloutLinkDTO, len(links))
		for i, l := range links {
			out.Body.Links[i] = toRolloutLinkDTO(svc, l)
		}
		return out, nil
	})

	huma.Post(hapi, "/api/v1/orgs/{org}/rollout-links", func(ctx context.Context, in *struct {
		Org  string `path:"org"`
		Body RolloutLinkBody
	}) (*rolloutLinkOutput, error) {
		scope, err := requireOrg(ctx, deps, in.Org, tenancy.PermHostsWrite)
		if err != nil {
			return nil, err
		}
		zone, err := parseUUID(in.Body.ZoneID, "zone id")
		if err != nil {
			return nil, err
		}
		li := rollout.LinkInput{
			Name: in.Body.Name, DisplayName: in.Body.DisplayName, ZoneID: zone, NeedsApproval: true,
			AllowProbing: in.Body.AllowProbing, MaxDevices: in.Body.MaxDevices, ExpiresAt: in.Body.ExpiresAt, CreatedBy: &scope.UserID,
		}
		if in.Body.NeedsApproval != nil {
			li.NeedsApproval = *in.Body.NeedsApproval
		}
		if in.Body.Tags != nil {
			tags := make([]rollout.Tag, len(*in.Body.Tags))
			for i, t := range *in.Body.Tags {
				tags[i] = rollout.Tag{Key: t.Key, Value: t.Value}
			}
			li.Tags = &tags
		}
		l, err := svc.CreateLink(ctx, scope.OrgID, li)
		if err != nil {
			return nil, mapRolloutErr(ctx, err)
		}
		approval := "devices need approval"
		if !l.NeedsApproval {
			approval = "devices are monitored at once"
		}
		setAuditObject(ctx, l.ID.String(), fmt.Sprintf("created rollout link %s for up to %d devices (%s)", l.Name, l.MaxDevices, approval))
		setAuditMeta(ctx, "allow_probing", l.AllowProbing)
		setAuditMeta(ctx, "expires_at", l.ExpiresAt)
		out := &rolloutLinkOutput{}
		out.Body.Link = toRolloutLinkDTO(svc, l)
		return out, nil
	}, withAudit("createRolloutLink", "rollout_link"))

	huma.Post(hapi, "/api/v1/orgs/{org}/rollout-links/{id}/revoke", func(ctx context.Context, in *struct {
		Org string `path:"org"`
		ID  string `path:"id"`
	}) (*rolloutLinkOutput, error) {
		scope, err := requireOrg(ctx, deps, in.Org, tenancy.PermHostsWrite)
		if err != nil {
			return nil, err
		}
		id, err := parseUUID(in.ID, "rollout link id")
		if err != nil {
			return nil, err
		}
		l, changed, err := svc.RevokeLink(ctx, scope.OrgID, id, &scope.UserID)
		if err != nil {
			return nil, mapRolloutErr(ctx, err)
		}
		if changed {
			setAuditObject(ctx, l.ID.String(), "revoked rollout link "+l.Name)
		} else {
			skipAudit(ctx)
		}
		out := &rolloutLinkOutput{}
		out.Body.Link = toRolloutLinkDTO(svc, l)
		return out, nil
	}, withAudit("revokeRolloutLink", "rollout_link"))

	huma.Get(hapi, "/api/v1/orgs/{org}/rollout-devices", func(ctx context.Context, in *struct {
		Org string `path:"org"`
	}) (*waitingDevicesOutput, error) {
		scope, err := requireOrg(ctx, deps, in.Org, tenancy.PermDevicesApprove)
		if err != nil {
			return nil, err
		}
		list, err := svc.ListWaiting(ctx, scope.OrgID)
		if err != nil {
			return nil, mapRolloutErr(ctx, err)
		}
		out := &waitingDevicesOutput{}
		out.Body.Devices = make([]waitingDeviceDTO, len(list))
		for i, d := range list {
			out.Body.Devices[i] = toWaitingDeviceDTO(d)
		}
		return out, nil
	})

	decide := func(approve bool) func(ctx context.Context, in *struct {
		Org    string `path:"org"`
		HostID string `path:"hostId"`
	}) (*waitingDeviceOutput, error) {
		return func(ctx context.Context, in *struct {
			Org    string `path:"org"`
			HostID string `path:"hostId"`
		}) (*waitingDeviceOutput, error) {
			// A person decides who joins (owner decision 5, fix round 1
			// finding 5, widened by backlog 2.152): a signed-in session or
			// one of the member's personal tokens (an assistant one only
			// through an area that grants devices.approve), never an
			// organization token of either kind.
			if err := requirePersonCredential(ctx); err != nil {
				return nil, err
			}
			scope, err := requireOrg(ctx, deps, in.Org, tenancy.PermDevicesApprove)
			if err != nil {
				return nil, err
			}
			hostID, err := parseUUID(in.HostID, "host id")
			if err != nil {
				return nil, err
			}
			var d rollout.WaitingDevice
			verb := "approved"
			if approve {
				d, err = svc.Approve(ctx, scope.OrgID, hostID, &scope.UserID)
			} else {
				verb = "rejected"
				d, err = svc.Reject(ctx, scope.OrgID, hostID)
			}
			if err != nil {
				return nil, mapRolloutErr(ctx, err)
			}
			setAuditObject(ctx, hostID.String(), verb+" device "+d.Name+" of rollout link "+d.LinkName)
			if scope.ViaExtra {
				setAuditMeta(ctx, "via_extra_permission", string(tenancy.PermDevicesApprove))
			}
			out := &waitingDeviceOutput{}
			out.Body.Device = toWaitingDeviceDTO(d)
			return out, nil
		}
	}
	huma.Post(hapi, "/api/v1/orgs/{org}/rollout-devices/{hostId}/approve", decide(true), withAudit("approveDevice", "host"))
	huma.Post(hapi, "/api/v1/orgs/{org}/rollout-devices/{hostId}/reject", decide(false), withAudit("rejectDevice", "host"))
}

// requirePersonCredential lets a person's own credential through: a
// signed-in session, or a personal token, API or assistant (backlog 2.152),
// whose cap requireOrg still applies, with the extras only while it does
// not narrow the member's role, and an assistant token's areas on top. An
// organization token of either kind is refused whatever its role: it is
// not the member deciding (owner decision 5 of the rollout spec).
func requirePersonCredential(ctx context.Context) error {
	if _, err := requireMFAComplete(ctx); err != nil {
		return err
	}
	ts, hasToken := auth.TokenScopeFromContext(ctx)
	if !hasToken || (ts.Personal && (ts.Kind == auth.TokenKindAPI || ts.Kind == auth.TokenKindAssistant)) {
		return nil
	}
	return huma.Error403Forbidden("approving devices needs a person: a signed-in session or a personal token")
}

func toRolloutLinkDTO(svc *rollout.Service, l rollout.Link) rolloutLinkDTO {
	tags := make([]rolloutTagDTO, len(l.Tags))
	for i, t := range l.Tags {
		tags[i] = rolloutTagDTO{Key: t.Key, Value: t.Value}
	}
	return rolloutLinkDTO{
		ID: l.ID.String(), Name: l.Name, DisplayName: l.DisplayName, ZoneID: l.ZoneID.String(), ZoneName: l.ZoneName, Tags: tags,
		NeedsApproval: l.NeedsApproval, AllowProbing: l.AllowProbing, MaxDevices: l.MaxDevices, DevicesEnrolled: l.DevicesEnrolled,
		Waiting: l.Waiting, State: l.State(time.Now()), URL: svc.LinkURL(l.ID), ExpiresAt: l.ExpiresAt, RevokedAt: l.RevokedAt, CreatedAt: l.CreatedAt,
	}
}

func toWaitingDeviceDTO(d rollout.WaitingDevice) waitingDeviceDTO {
	link := ""
	if d.LinkID != uuid.Nil {
		link = d.LinkID.String()
	}
	return waitingDeviceDTO{HostID: d.HostID.String(), Name: d.Name, OS: d.OS, OSVersion: d.OSVersion, LinkID: link, LinkName: d.LinkName, EnrolledAt: d.EnrolledAt}
}

func mapRolloutErr(ctx context.Context, err error) error {
	switch {
	case errors.Is(err, rollout.ErrInvalidInput):
		return huma.Error422UnprocessableEntity(err.Error())
	case errors.Is(err, rollout.ErrUnavailable):
		return huma.Error409Conflict(err.Error())
	case errors.Is(err, rollout.ErrNotFound):
		return huma.Error404NotFound("not found")
	}
	slog.ErrorContext(ctx, "rollout", "err", err)
	return huma.Error500InternalServerError("internal error")
}
