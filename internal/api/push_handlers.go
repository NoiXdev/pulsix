package api

import (
	"context"
	"encoding/base64"
	"errors"
	"log/slog"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/noixdev/pulsix/internal/auth"
	"github.com/noixdev/pulsix/internal/browserpush"
)

// PushBrowserDTO is one of the person's browsers with push turned on.
type PushBrowserDTO struct {
	ID              string     `json:"id" format:"uuid"`
	Browser         string     `json:"browser" doc:"The browser's name, empty when unknown"`
	System          string     `json:"system" doc:"The operating system's name, empty when unknown"`
	CreatedAt       time.Time  `json:"created_at"`
	LastDeliveredAt *time.Time `json:"last_delivered_at,omitempty"`
	ThisSession     bool       `json:"this_session" doc:"Turned on, or last confirmed, by the session making this request"`
	Unreachable     bool       `json:"unreachable" doc:"The latest attempt for this browser could not reach its push service"`
}

type pushStatusOutput struct {
	Body struct {
		Enabled     bool             `json:"enabled" doc:"False while browser notifications are turned off on this installation"`
		PublicKey   string           `json:"public_key,omitempty" doc:"The installation's push key (base64url), the browser's applicationServerKey"`
		Unreachable bool             `json:"unreachable" doc:"The latest attempt for one of the person's browsers could not reach its push service"`
		Browsers    []PushBrowserDTO `json:"browsers"`
	}
}

// RegisterPushBrowserBody is a browser's push subscription as
// PushSubscription.toJSON gives it.
type RegisterPushBrowserBody struct {
	Endpoint string `json:"endpoint" maxLength:"1024"`
	P256dh   string `json:"p256dh" maxLength:"200" doc:"keys.p256dh, base64url"`
	Auth     string `json:"auth" maxLength:"100" doc:"keys.auth, base64url"`
}

// ConfirmPushBrowserBody is the browser's current push subscription; the
// keys prove the caller holds it (fix round 1, F5).
type ConfirmPushBrowserBody struct {
	Endpoint string `json:"endpoint" maxLength:"1024"`
	P256dh   string `json:"p256dh" maxLength:"200" doc:"keys.p256dh, base64url"`
	Auth     string `json:"auth" maxLength:"100" doc:"keys.auth, base64url"`
}

type pushTestOutput struct {
	Body struct {
		Delivered   int  `json:"delivered"`
		Removed     int  `json:"removed" doc:"Browsers whose push service no longer knew them, now removed"`
		Failed      int  `json:"failed"`
		Unreachable bool `json:"unreachable" doc:"At least one push service could not be reached"`
	}
}

// PersonalPushDTO is one line of the person's own push log (backlog
// 4.44c R18): never an error text.
type PersonalPushDTO struct {
	ID         string     `json:"id" format:"uuid"`
	OrgName    string     `json:"org_name"`
	Event      string     `json:"event" enum:"run_request_waiting,device_waiting,alert_critical,alert_warning,alert_unknown,alert_resolved,run_failed"`
	Text       string     `json:"text" doc:"The notification's line as sent, or as it would be sent now; empty for a skipped push"`
	Browser    string     `json:"browser"`
	System     string     `json:"system"`
	Status     string     `json:"status" enum:"pending,sent,failed,skipped,cancelled"`
	CreatedAt  time.Time  `json:"created_at"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
}

type personalPushesOutput struct {
	Body struct {
		Pushes []PersonalPushDTO `json:"pushes" doc:"The newest first"`
	}
}

// errPushOff answers every push route but the status while push is off on
// the installation (plan R13).
var errPushOff = huma.Error404NotFound("browser notifications are turned off on this installation")

func mapPushErr(ctx context.Context, err error) error {
	switch {
	case errors.Is(err, browserpush.ErrInvalid), errors.Is(err, browserpush.ErrTooMany):
		return huma.Error422UnprocessableEntity(err.Error())
	case errors.Is(err, browserpush.ErrNotFound):
		return huma.Error404NotFound("not found")
	case errors.Is(err, browserpush.ErrKeysMismatch), errors.Is(err, browserpush.ErrConflict):
		return huma.Error409Conflict(err.Error())
	case errors.Is(err, browserpush.ErrRateLimited):
		return huma.Error429TooManyRequests(err.Error())
	}
	slog.ErrorContext(ctx, "browser push", "err", err)
	return huma.Error500InternalServerError("internal error")
}

// pushStatus is the person's push card.
func pushStatus(ctx context.Context, deps Deps, p auth.Principal) (*pushStatusOutput, error) {
	out := &pushStatusOutput{}
	out.Body.Browsers = []PushBrowserDTO{}
	if deps.Push == nil {
		return out, nil
	}
	st, err := deps.Push.Status(ctx, p.UserID)
	if err != nil {
		return nil, mapPushErr(ctx, err)
	}
	out.Body.Enabled, out.Body.Unreachable = true, st.Unreachable
	out.Body.PublicKey = base64.RawURLEncoding.EncodeToString(st.PublicKey)
	for _, b := range st.Browsers {
		out.Body.Browsers = append(out.Body.Browsers, PushBrowserDTO{ID: b.ID.String(), Browser: b.Browser, System: b.System,
			CreatedAt: b.CreatedAt, LastDeliveredAt: b.LastDeliveredAt, ThisSession: b.Session == p.SessionID, Unreachable: b.Unreachable})
	}
	return out, nil
}

// registerPushRoutes wires browser push for the person at the browser
// (backlog 4.44c): an interactive session, never a token, not audited,
// like the rest of the person's notification settings.
func registerPushRoutes(hapi huma.API, deps Deps) {
	huma.Get(hapi, "/api/v1/auth/me/push", func(ctx context.Context, _ *struct{}) (*pushStatusOutput, error) {
		p, err := requireInteractiveSession(ctx)
		if err != nil {
			return nil, err
		}
		return pushStatus(ctx, deps, p)
	}, func(o *huma.Operation) { o.OperationID = "getPushStatus" })

	huma.Post(hapi, "/api/v1/auth/me/push/browsers", func(ctx context.Context, in *struct {
		UserAgent string `header:"User-Agent"`
		Body      RegisterPushBrowserBody
	}) (*pushStatusOutput, error) {
		p, err := requireInteractiveSession(ctx)
		if err != nil {
			return nil, err
		}
		if deps.Push == nil {
			return nil, errPushOff
		}
		if err := deps.Push.Register(ctx, p.UserID, p.SessionID, in.Body.Endpoint, in.Body.P256dh, in.Body.Auth, in.UserAgent); err != nil {
			return nil, mapPushErr(ctx, err)
		}
		return pushStatus(ctx, deps, p)
	}, func(o *huma.Operation) { o.OperationID = "registerPushBrowser" })

	huma.Post(hapi, "/api/v1/auth/me/push/browsers/confirm", func(ctx context.Context, in *struct{ Body ConfirmPushBrowserBody }) (*pushStatusOutput, error) {
		p, err := requireInteractiveSession(ctx)
		if err != nil {
			return nil, err
		}
		if deps.Push == nil {
			return nil, errPushOff
		}
		if _, err := deps.Push.Confirm(ctx, p.UserID, p.SessionID, in.Body.Endpoint, in.Body.P256dh, in.Body.Auth); err != nil {
			return nil, mapPushErr(ctx, err)
		}
		return pushStatus(ctx, deps, p)
	}, func(o *huma.Operation) { o.OperationID = "confirmPushBrowser" })

	huma.Delete(hapi, "/api/v1/auth/me/push/browsers/{id}", func(ctx context.Context, in *struct {
		ID string `path:"id"`
	}) (*pushStatusOutput, error) {
		p, err := requireInteractiveSession(ctx)
		if err != nil {
			return nil, err
		}
		if deps.Push == nil {
			return nil, errPushOff
		}
		id, err := parseUUID(in.ID, "browser id")
		if err != nil {
			return nil, err
		}
		if err := deps.Push.Remove(ctx, p.UserID, id); err != nil {
			return nil, mapPushErr(ctx, err)
		}
		return pushStatus(ctx, deps, p)
	}, func(o *huma.Operation) { o.OperationID = "removePushBrowser" })

	huma.Post(hapi, "/api/v1/auth/me/push/test", func(ctx context.Context, _ *struct{}) (*pushTestOutput, error) {
		p, err := requireInteractiveSession(ctx)
		if err != nil {
			return nil, err
		}
		if deps.Push == nil {
			return nil, errPushOff
		}
		res, err := deps.Push.Test(ctx, p.UserID)
		if err != nil {
			return nil, mapPushErr(ctx, err)
		}
		out := &pushTestOutput{}
		out.Body.Delivered, out.Body.Removed, out.Body.Failed, out.Body.Unreachable = res.Delivered, res.Removed, res.Failed, res.Unreachable
		return out, nil
	}, func(o *huma.Operation) { o.OperationID = "testPush" })

	huma.Get(hapi, "/api/v1/auth/me/notification-pushes", func(ctx context.Context, _ *struct{}) (*personalPushesOutput, error) {
		p, err := requireInteractiveSession(ctx)
		if err != nil {
			return nil, err
		}
		if deps.Push == nil {
			return nil, errPushOff
		}
		pushes, err := deps.PersonalPushes.Recent(ctx, p.UserID)
		if err != nil {
			return nil, mapNotifyPrefsErr(ctx, err)
		}
		out := &personalPushesOutput{}
		out.Body.Pushes = make([]PersonalPushDTO, len(pushes))
		for i, x := range pushes {
			out.Body.Pushes[i] = PersonalPushDTO{ID: x.ID.String(), OrgName: x.OrgName, Event: string(x.Event), Text: x.Text,
				Browser: x.Browser, System: x.System, Status: x.Status, CreatedAt: x.CreatedAt, FinishedAt: x.FinishedAt}
		}
		return out, nil
	}, func(o *huma.Operation) { o.OperationID = "listNotificationPushes" })
}
