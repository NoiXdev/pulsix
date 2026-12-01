package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/noixdev/pulsix/internal/statussubs"
	"github.com/noixdev/pulsix/internal/tenancy"
)

// A status page's visitor e-mail subscriptions (backlog 5.8; plan
// docs/superpowers/plans/2026-12-01-status-pages-5C-3-subscriptions.md
// R9, R14): the switch and privacy link with the counts for every reader,
// the addresses for operators and above only. Addresses never reach an
// audit entry: the audit records counts and that a subscriber was removed.

type statusSubscriptionsOutput struct {
	Body struct {
		Enabled           bool   `json:"enabled" doc:"Whether visitors can subscribe by e-mail"`
		PrivacyURL        string `json:"privacy_url" doc:"The privacy link shown under the form; empty for none"`
		Available         bool   `json:"available" doc:"Whether this installation can send the mails; subscriptions can only be turned on when it can"`
		UnavailableReason string `json:"unavailable_reason,omitempty" enum:"mail_not_configured,no_address" doc:"Why not: no outbound mail settings, or no public address for status pages"`
		Confirmed         int    `json:"confirmed" doc:"Confirmed subscribers"`
		Pending           int    `json:"pending" doc:"Addresses waiting for their confirmation (deleted after 48 hours)"`
	}
}

// StatusSubscriptionsBody sets a page's subscriptions.
type StatusSubscriptionsBody struct {
	Enabled    bool   `json:"enabled"`
	PrivacyURL string `json:"privacy_url,omitempty" maxLength:"600" doc:"An https or http address; empty for none"`
}

type statusSubscriberDTO struct {
	ID          string     `json:"id" format:"uuid"`
	Email       string     `json:"email"`
	State       string     `json:"state" enum:"pending,confirmed"`
	CreatedAt   time.Time  `json:"created_at"`
	ConfirmedAt *time.Time `json:"confirmed_at,omitempty"`
}

type statusSubscribersOutput struct {
	Body struct {
		Subscribers []statusSubscriberDTO `json:"subscribers" doc:"The newest 1 000 subscribers, newest first"`
	}
}

type statusSubscriberPath struct {
	Org          string `path:"org"`
	ID           string `path:"id"`
	SubscriberID string `path:"subscriber"`
}

func statusSubscriptionsOut(st statussubs.Settings) *statusSubscriptionsOutput {
	out := &statusSubscriptionsOutput{}
	out.Body.Enabled, out.Body.PrivacyURL, out.Body.Available = st.Enabled, st.PrivacyURL, st.Available
	out.Body.UnavailableReason, out.Body.Confirmed, out.Body.Pending = st.Reason, st.Confirmed, st.Pending
	return out
}

func mapStatusSubsErr(ctx context.Context, err error) error {
	var u *statussubs.UnavailableError
	switch {
	case errors.As(err, &u):
		reason := "this installation has no outbound mail settings"
		if u.Reason == statussubs.ReasonNoAddress {
			reason = "status pages have no public address"
		}
		return huma.Error422UnprocessableEntity("subscriptions cannot be turned on: " + reason)
	case errors.Is(err, statussubs.ErrInvalidInput):
		return huma.Error422UnprocessableEntity(err.Error())
	case errors.Is(err, statussubs.ErrNotFound):
		return huma.Error404NotFound("not found")
	}
	slog.ErrorContext(ctx, "status page subscriptions", "err", err)
	return huma.Error500InternalServerError("internal error")
}

func registerStatusSubscriptionRoutes(hapi huma.API, deps Deps) {
	subs := deps.StatusSubscriptions
	if subs == nil {
		return
	}

	huma.Get(hapi, "/api/v1/orgs/{org}/status-pages/{id}/subscriptions", func(ctx context.Context, in *statusPagePath) (*statusSubscriptionsOutput, error) {
		scope, id, err := statusPageScope(ctx, deps, in.Org, in.ID, tenancy.PermStatusPagesRead)
		if err != nil {
			return nil, err
		}
		_, st, err := subs.Settings(ctx, scope.OrgID, id)
		if err != nil {
			return nil, mapStatusSubsErr(ctx, err)
		}
		return statusSubscriptionsOut(st), nil
	})

	huma.Put(hapi, "/api/v1/orgs/{org}/status-pages/{id}/subscriptions", func(ctx context.Context, in *struct {
		Org  string `path:"org"`
		ID   string `path:"id"`
		Body StatusSubscriptionsBody
	}) (*statusSubscriptionsOutput, error) {
		scope, id, err := statusPageScope(ctx, deps, in.Org, in.ID, tenancy.PermStatusPagesWrite)
		if err != nil {
			return nil, err
		}
		p, before, after, err := subs.SetSettings(ctx, scope.OrgID, id, in.Body.Enabled, in.Body.PrivacyURL)
		if err != nil {
			return nil, mapStatusSubsErr(ctx, err)
		}
		state := "off"
		if after.Enabled {
			state = "on"
		}
		link := "without a privacy link"
		if after.PrivacyURL != "" {
			link = "with a privacy link"
		}
		summary := fmt.Sprintf("turned visitor e-mail subscriptions of status page %q %s, %s", p.Name, state, link)
		if before.Enabled == after.Enabled {
			summary = fmt.Sprintf("kept visitor e-mail subscriptions of status page %q %s, %s", p.Name, state, link)
		}
		setAuditObject(ctx, id.String(), summary)
		setAuditMeta(ctx, "enabled", after.Enabled)
		return statusSubscriptionsOut(after), nil
	}, withAudit("updateStatusPageSubscriptions", "status_page"))

	huma.Get(hapi, "/api/v1/orgs/{org}/status-pages/{id}/subscribers", func(ctx context.Context, in *statusPagePath) (*statusSubscribersOutput, error) {
		scope, id, err := statusPageScope(ctx, deps, in.Org, in.ID, tenancy.PermStatusPagesWrite)
		if err != nil {
			return nil, err
		}
		_, list, err := subs.Subscribers(ctx, scope.OrgID, id)
		if err != nil {
			return nil, mapStatusSubsErr(ctx, err)
		}
		out := &statusSubscribersOutput{}
		out.Body.Subscribers = make([]statusSubscriberDTO, len(list))
		for i, s := range list {
			out.Body.Subscribers[i] = statusSubscriberDTO{ID: s.ID.String(), Email: s.Email, State: s.State(), CreatedAt: s.CreatedAt, ConfirmedAt: s.ConfirmedAt}
		}
		return out, nil
	})

	huma.Delete(hapi, "/api/v1/orgs/{org}/status-pages/{id}/subscribers/{subscriber}", func(ctx context.Context, in *statusSubscriberPath) (*statusSubscriptionsOutput, error) {
		scope, id, err := statusPageScope(ctx, deps, in.Org, in.ID, tenancy.PermStatusPagesWrite)
		if err != nil {
			return nil, err
		}
		sid, err := parseUUID(in.SubscriberID, "subscriber id")
		if err != nil {
			return nil, err
		}
		p, st, err := subs.Remove(ctx, scope.OrgID, id, sid)
		if err != nil {
			return nil, mapStatusSubsErr(ctx, err)
		}
		// Never the address: that a subscriber was removed, and the counts.
		setAuditObject(ctx, id.String(), fmt.Sprintf("removed a subscriber of status page %q", p.Name))
		setAuditMeta(ctx, "confirmed", st.Confirmed)
		setAuditMeta(ctx, "pending", st.Pending)
		return statusSubscriptionsOut(st), nil
	}, withAudit("removeStatusPageSubscriber", "status_page"))
}
