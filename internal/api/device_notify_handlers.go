package api

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/alertroutes"
	"github.com/noixdev/pulsix/internal/devicenotify"
	"github.com/noixdev/pulsix/internal/tenancy"
)

// DeviceNotifyBody replaces the organization's setting for devices that
// wait for approval (backlog 3.137b). No channel and no rotation turns it
// off.
type DeviceNotifyBody struct {
	Channels   []string             `json:"channels" maxItems:"20" doc:"The channels told when devices enrolled through a rollout link wait for approval"`
	RotationID string               `json:"rotation_id,omitempty" doc:"An on-call rotation whose current channel is told as well"`
	Window     *AlertRouteWindowDTO `json:"window,omitempty" doc:"A delivery window; absent means messages go out at any time"`
}

type deviceNotifyOutput struct {
	Body struct {
		Notifications runRequestNotifyDTO `json:"notifications"`
	}
}

// registerDeviceNotifyRoutes wires the setting: channels.read to see it,
// channels.write to change it, like the run request notifications.
func registerDeviceNotifyRoutes(hapi huma.API, deps Deps) {
	if deps.DeviceNotify == nil {
		return
	}
	huma.Get(hapi, "/api/v1/orgs/{org}/device-notifications", func(ctx context.Context, in *struct {
		Org string `path:"org"`
	}) (*deviceNotifyOutput, error) {
		scope, err := requireOrg(ctx, deps, in.Org, tenancy.PermChannelsRead)
		if err != nil {
			return nil, err
		}
		s, err := deps.DeviceNotify.Get(ctx, scope.OrgID)
		if err != nil {
			return nil, mapDeviceNotifyErr(ctx, err)
		}
		out := &deviceNotifyOutput{}
		out.Body.Notifications = runRequestNotifyOut(s).Body.Notifications
		return out, nil
	})

	huma.Put(hapi, "/api/v1/orgs/{org}/device-notifications", func(ctx context.Context, in *struct {
		Org  string `path:"org"`
		Body DeviceNotifyBody
	}) (*deviceNotifyOutput, error) {
		scope, err := requireOrg(ctx, deps, in.Org, tenancy.PermChannelsWrite)
		if err != nil {
			return nil, err
		}
		input := devicenotify.Input{Channels: make([]uuid.UUID, len(in.Body.Channels))}
		for i, raw := range in.Body.Channels {
			if input.Channels[i], err = parseUUID(raw, "channel id"); err != nil {
				return nil, err
			}
		}
		if in.Body.RotationID != "" {
			id, err := parseUUID(in.Body.RotationID, "rotation id")
			if err != nil {
				return nil, err
			}
			input.RotationID = &id
		}
		if w := in.Body.Window; w != nil {
			input.Window = &alertroutes.Window{Cron: w.Cron, Duration: time.Duration(w.DurationSeconds) * time.Second, Timezone: w.Timezone}
		}
		s, err := deps.DeviceNotify.Set(ctx, scope.OrgID, input)
		if err != nil {
			return nil, mapDeviceNotifyErr(ctx, err)
		}
		setAuditObject(ctx, "", "updated the notifications for devices waiting for approval")
		out := &deviceNotifyOutput{}
		out.Body.Notifications = runRequestNotifyOut(s).Body.Notifications
		return out, nil
	}, withAudit("updateDeviceNotifications", "channel"))
}

func mapDeviceNotifyErr(ctx context.Context, err error) error {
	if errors.Is(err, devicenotify.ErrInvalidInput) {
		return huma.Error400BadRequest(err.Error())
	}
	slog.ErrorContext(ctx, "device notification setting", "err", err)
	return huma.Error500InternalServerError("internal error")
}
