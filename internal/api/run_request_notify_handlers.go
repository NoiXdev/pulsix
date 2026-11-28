package api

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/alertroutes"
	"github.com/noixdev/pulsix/internal/requestnotify"
	"github.com/noixdev/pulsix/internal/tenancy"
)

// runRequestNotifyChannelDTO is a channel the setting names.
type runRequestNotifyChannelDTO struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Kind    string `json:"kind" enum:"email,webhook"`
	Enabled bool   `json:"enabled" doc:"A disabled channel is skipped"`
}

// runRequestNotifyRotationDTO is the on-call rotation the setting names.
type runRequestNotifyRotationDTO struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type runRequestNotifyDTO struct {
	Channels []runRequestNotifyChannelDTO `json:"channels"`
	Rotation *runRequestNotifyRotationDTO `json:"rotation,omitempty" doc:"An on-call rotation whose channel on call when a message goes out is told as well"`
	Window   *AlertRouteWindowDTO         `json:"window,omitempty" doc:"When messages may go out, as an alert route's delivery window; one created while it is shut waits for its next opening. Absent means at any time"`
}

// RunRequestNotifyBody replaces the organization's run request
// notification setting. No channel and no rotation turns it off.
type RunRequestNotifyBody struct {
	Channels   []string             `json:"channels" maxItems:"20" doc:"The channels a run request that waits for approval is announced on"`
	RotationID string               `json:"rotation_id,omitempty" doc:"An on-call rotation whose current channel is told as well"`
	Window     *AlertRouteWindowDTO `json:"window,omitempty" doc:"A delivery window; absent means messages go out at any time"`
}

type runRequestNotifyOutput struct {
	Body struct {
		Notifications runRequestNotifyDTO `json:"notifications"`
	}
}

// registerRunRequestNotifyRoutes wires the run request notification
// setting (backlog 2.117): channels.read to see it, channels.write to
// change it, like the weekly digest.
func registerRunRequestNotifyRoutes(hapi huma.API, deps Deps) {
	huma.Get(hapi, "/api/v1/orgs/{org}/run-request-notifications", func(ctx context.Context, in *struct {
		Org string `path:"org"`
	}) (*runRequestNotifyOutput, error) {
		scope, err := requireOrg(ctx, deps, in.Org, tenancy.PermChannelsRead)
		if err != nil {
			return nil, err
		}
		s, err := deps.RunRequestNotify.Get(ctx, scope.OrgID)
		if err != nil {
			return nil, mapRunRequestNotifyErr(ctx, err)
		}
		return runRequestNotifyOut(s), nil
	})

	huma.Put(hapi, "/api/v1/orgs/{org}/run-request-notifications", func(ctx context.Context, in *struct {
		Org  string `path:"org"`
		Body RunRequestNotifyBody
	}) (*runRequestNotifyOutput, error) {
		scope, err := requireOrg(ctx, deps, in.Org, tenancy.PermChannelsWrite)
		if err != nil {
			return nil, err
		}
		input := requestnotify.Input{Channels: make([]uuid.UUID, len(in.Body.Channels))}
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
		s, err := deps.RunRequestNotify.Set(ctx, scope.OrgID, input)
		if err != nil {
			return nil, mapRunRequestNotifyErr(ctx, err)
		}
		setAuditObject(ctx, "", "updated the run request notifications")
		return runRequestNotifyOut(s), nil
	}, withAudit("updateRunRequestNotifications", "channel"))
}

func runRequestNotifyOut(s requestnotify.Settings) *runRequestNotifyOutput {
	out := &runRequestNotifyOutput{}
	dto := runRequestNotifyDTO{Channels: make([]runRequestNotifyChannelDTO, len(s.Channels))}
	for i, c := range s.Channels {
		dto.Channels[i] = runRequestNotifyChannelDTO{ID: c.ID.String(), Name: c.Name, Kind: c.Kind, Enabled: c.Enabled}
	}
	if s.Rotation != nil {
		dto.Rotation = &runRequestNotifyRotationDTO{ID: s.Rotation.ID.String(), Name: s.Rotation.Name}
	}
	if w := s.Window; w != nil {
		dto.Window = &AlertRouteWindowDTO{Cron: w.Cron, DurationSeconds: int64(w.Duration / time.Second), Timezone: w.Timezone}
	}
	out.Body.Notifications = dto
	return out
}

func mapRunRequestNotifyErr(ctx context.Context, err error) error {
	if errors.Is(err, requestnotify.ErrInvalidInput) {
		return huma.Error400BadRequest(err.Error())
	}
	slog.ErrorContext(ctx, "unmapped run request notification error", "err", err)
	return huma.Error500InternalServerError("internal error")
}
