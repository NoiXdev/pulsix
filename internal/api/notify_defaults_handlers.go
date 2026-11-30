// The personal notification defaults (backlog 4.44d): the organization's
// defaults under /orgs/{org}/settings/notification-defaults and the
// installation's under /admin/settings/notification-defaults. Both are
// defaults only; every person may override every cell on their own page.
package api

import (
	"context"
	"fmt"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/notifyprefs"
	"github.com/noixdev/pulsix/internal/tenancy"
)

// NotifyDefaultsDTO is a defaults matrix: the delivery kinds, every event,
// and a cell per event and available kind with the value stored at this
// layer and what a member who set nothing gets.
type NotifyDefaultsDTO struct {
	Kinds  []NotifyKindDTO `json:"kinds"`
	Events []string        `json:"events" doc:"Every event, in display order"`
	Cells  []NotifyCellDTO `json:"cells"`
}

type notifyDefaultsOutput struct {
	Body NotifyDefaultsDTO
}

// SetNotifyDefaultBody writes one default cell. The installation takes on
// or off; an organization also inherit (the installation's value).
type SetNotifyDefaultBody struct {
	Event string `json:"event" enum:"run_request_waiting,device_waiting,alert_critical,alert_warning,alert_unknown,alert_resolved,run_failed"`
	Kind  string `json:"kind" enum:"in_app,email,push"`
	Value string `json:"value" enum:"on,off,inherit"`
}

func toNotifyDefaults(v notifyprefs.DefaultsView) *notifyDefaultsOutput {
	scope := toNotifyScope(notifyprefs.ScopeView{Events: v.Events, Cells: v.Cells})
	out := &notifyDefaultsOutput{Body: NotifyDefaultsDTO{Events: scope.Events, Cells: scope.Cells, Kinds: make([]NotifyKindDTO, len(v.Kinds))}}
	for i, k := range v.Kinds {
		out.Body.Kinds[i] = NotifyKindDTO{Kind: string(k.Kind), Available: k.Available, Ready: k.Ready}
	}
	return out
}

// putNotifyDefault writes one cell of org (uuid.Nil: the installation),
// records it for the audit (nothing when it changed nothing) and answers
// the whole matrix again.
func putNotifyDefault(ctx context.Context, deps Deps, org uuid.UUID, b SetNotifyDefaultBody) (*notifyDefaultsOutput, error) {
	c := notifyprefs.Cell{Event: notifyprefs.Event(b.Event), Kind: notifyprefs.Kind(b.Kind)}
	changed, err := deps.NotifyPrefs.PutDefault(ctx, org, c, notifyprefs.Value(b.Value))
	if err != nil {
		return nil, mapNotifyPrefsErr(ctx, err)
	}
	if changed {
		setAuditObject(ctx, b.Event+"/"+b.Kind, fmt.Sprintf("set the notification default for %s (%s) to %s", b.Event, b.Kind, b.Value))
	} else {
		skipAudit(ctx)
	}
	v, err := deps.NotifyPrefs.Defaults(ctx, org)
	if err != nil {
		return nil, mapNotifyPrefsErr(ctx, err)
	}
	return toNotifyDefaults(v), nil
}

// registerOrgNotifyDefaultsRoutes wires the organization's defaults: every
// member reads them (org.settings.read; members see them as the source on
// their own page anyway), an admin changes them (org.manage). Each change
// is audited (plan R1, R7).
func registerOrgNotifyDefaultsRoutes(hapi huma.API, deps Deps) {
	if deps.NotifyPrefs == nil {
		return
	}
	huma.Get(hapi, "/api/v1/orgs/{org}/settings/notification-defaults", func(ctx context.Context, in *struct {
		Org string `path:"org"`
	}) (*notifyDefaultsOutput, error) {
		scope, err := requireOrg(ctx, deps, in.Org, tenancy.PermOrgSettingsRead)
		if err != nil {
			return nil, err
		}
		v, err := deps.NotifyPrefs.Defaults(ctx, scope.OrgID)
		if err != nil {
			return nil, mapNotifyPrefsErr(ctx, err)
		}
		return toNotifyDefaults(v), nil
	}, func(o *huma.Operation) { o.OperationID = "getOrgNotificationDefaults" })

	huma.Put(hapi, "/api/v1/orgs/{org}/settings/notification-defaults", func(ctx context.Context, in *struct {
		Org  string `path:"org"`
		Body SetNotifyDefaultBody
	}) (*notifyDefaultsOutput, error) {
		scope, err := requireOrg(ctx, deps, in.Org, tenancy.PermOrgManage)
		if err != nil {
			return nil, err
		}
		return putNotifyDefault(ctx, deps, scope.OrgID, in.Body)
	}, withAudit("updateNotificationDefault", "notification_default"))
}

// registerInstallationNotifyDefaultsRoutes wires the installation's
// defaults: instance administrators, interactive session only, like the
// language and mail settings (plan R2).
func registerInstallationNotifyDefaultsRoutes(hapi huma.API, deps Deps) {
	if deps.NotifyPrefs == nil {
		return
	}
	huma.Get(hapi, "/api/v1/admin/settings/notification-defaults", func(ctx context.Context, _ *struct{}) (*notifyDefaultsOutput, error) {
		if _, err := requireInstanceAdmin(ctx); err != nil {
			return nil, err
		}
		v, err := deps.NotifyPrefs.Defaults(ctx, uuid.Nil)
		if err != nil {
			return nil, mapNotifyPrefsErr(ctx, err)
		}
		return toNotifyDefaults(v), nil
	}, func(o *huma.Operation) { o.OperationID = "getInstallationNotificationDefaults" })

	huma.Put(hapi, "/api/v1/admin/settings/notification-defaults", func(ctx context.Context, in *struct {
		Body SetNotifyDefaultBody
	}) (*notifyDefaultsOutput, error) {
		p, err := requireInstanceAdmin(ctx)
		if err != nil {
			return nil, err
		}
		setAuditScope(ctx, nil, p.UserID)
		return putNotifyDefault(ctx, deps, uuid.Nil, in.Body)
	}, withAudit("updateInstallationNotificationDefault", "notification_default"))
}
