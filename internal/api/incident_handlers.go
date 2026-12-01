package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/incidents"
	"github.com/noixdev/pulsix/internal/safemd"
	"github.com/noixdev/pulsix/internal/tenancy"
)

// Incidents on status pages (backlog 5.6; spec 2026-12-01 status pages,
// "5B: incidents"; plan docs/superpowers/plans/2026-12-01-status-pages-
// 5B-incidents.md R15-R17). Every member reads (statuspages.read),
// operators write (statuspages.write); the alert an incident was started
// from is shown only to members who can read alerts (checks.read).
// internal/incidents validates every field, so its messages are the ones
// a person sees. Markdown is rendered by internal/safemd, the renderer the
// public page uses (R15).

type incidentPageDTO struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type incidentComponentDTO struct {
	ID     string `json:"id"`
	PageID string `json:"page_id"`
	Name   string `json:"name" doc:"The component's display name"`
}

type incidentUpdateDTO struct {
	ID        string     `json:"id"`
	Status    string     `json:"status" enum:"investigating,identified,monitoring,resolved"`
	Body      string     `json:"body" doc:"Markdown, as written"`
	BodyHTML  string     `json:"body_html" doc:"The body as the status page renders it"`
	CreatedAt time.Time  `json:"created_at"`
	EditedAt  *time.Time `json:"edited_at,omitempty"`
	First     bool       `json:"first" doc:"The update the incident was opened with; it cannot be deleted"`
}

type incidentDTO struct {
	ID         string                 `json:"id"`
	Title      string                 `json:"title"`
	Status     string                 `json:"status" enum:"investigating,identified,monitoring,resolved"`
	Impact     string                 `json:"impact" enum:"degraded,outage"`
	AlertID    string                 `json:"alert_id,omitempty" doc:"The alert it was started from; only for members who can read alerts"`
	CreatedAt  time.Time              `json:"created_at"`
	UpdatedAt  time.Time              `json:"updated_at"`
	ResolvedAt *time.Time             `json:"resolved_at,omitempty"`
	Pages      []incidentPageDTO      `json:"pages" doc:"The status pages it is published on; empty when its pages were deleted"`
	Components []incidentComponentDTO `json:"components"`
	Updates    []incidentUpdateDTO    `json:"updates,omitempty" doc:"Newest first; on the incident's own read only"`
}

// IncidentSettingsBody sets an incident's title, impact, pages and
// components.
type IncidentSettingsBody struct {
	Title        string   `json:"title" doc:"1 to 100 characters, shown on the status pages"`
	Impact       string   `json:"impact" enum:"degraded,outage" doc:"What the incident does, as you state it; an open incident raises the page's banner to at least this"`
	PageIDs      []string `json:"page_ids" maxItems:"50" doc:"The status pages it is published on (at least one)"`
	ComponentIDs []string `json:"component_ids,omitempty" maxItems:"100" doc:"The affected components; each must be on one of the pages"`
}

// IncidentCreateBody opens an incident with its first update.
type IncidentCreateBody struct {
	IncidentSettingsBody
	Status  string `json:"status" enum:"investigating,identified,monitoring,resolved"`
	Body    string `json:"body" doc:"The first update, Markdown, 1 to 5000 characters"`
	AlertID string `json:"alert_id,omitempty" doc:"The alert it is started from; needs the permission to read alerts"`
}

// IncidentUpdateBody posts an update.
type IncidentUpdateBody struct {
	Status string `json:"status" enum:"investigating,identified,monitoring,resolved" doc:"The incident takes this status"`
	Body   string `json:"body" doc:"Markdown, 1 to 5000 characters"`
}

// IncidentEditBody corrects an update's text.
type IncidentEditBody struct {
	Body string `json:"body" doc:"Markdown, 1 to 5000 characters; the update keeps its time and status"`
}

// IncidentPreviewBody is Markdown to render.
type IncidentPreviewBody struct {
	// The same bound as an update (incidents.MaxBodyLen), so the
	// preview refuses what saving would (fix round 1, finding 10).
	Body string `json:"body" maxLength:"5000"`
}

type incidentOutput struct {
	Body struct {
		Incident incidentDTO `json:"incident"`
	}
}

type incidentListOutput struct {
	Body struct {
		Incidents []incidentDTO `json:"incidents"`
	}
}

type incidentPath struct {
	Org string `path:"org"`
	ID  string `path:"id"`
}

type incidentUpdatePath struct {
	Org      string `path:"org"`
	ID       string `path:"id"`
	UpdateID string `path:"updateId"`
}

// registerIncidentRoutes wires the incident routes; nothing when the
// manager has no incidents service.
func registerIncidentRoutes(hapi huma.API, deps Deps) {
	if deps.Incidents == nil {
		return
	}
	svc := deps.Incidents

	huma.Get(hapi, "/api/v1/orgs/{org}/incidents", func(ctx context.Context, in *struct {
		Org    string `path:"org"`
		PageID string `query:"page_id" doc:"Only incidents published on this status page"`
		Status string `query:"status" enum:"open,investigating,identified,monitoring,resolved" doc:"open is every status but resolved"`
	}) (*incidentListOutput, error) {
		scope, err := requireOrg(ctx, deps, in.Org, tenancy.PermStatusPagesRead)
		if err != nil {
			return nil, err
		}
		f := incidents.Filter{Status: in.Status}
		if in.PageID != "" {
			id, err := parseUUID(in.PageID, "page_id")
			if err != nil {
				return nil, err
			}
			f.PageID = &id
		}
		list, err := svc.List(ctx, scope.OrgID, f)
		if err != nil {
			return nil, mapIncidentsErr(ctx, err)
		}
		alerts := mayReadAlerts(ctx, deps, in.Org)
		out := &incidentListOutput{}
		out.Body.Incidents = make([]incidentDTO, len(list))
		for i, inc := range list {
			out.Body.Incidents[i] = toIncidentDTO(inc, alerts)
		}
		return out, nil
	})

	huma.Post(hapi, "/api/v1/orgs/{org}/incidents", func(ctx context.Context, in *struct {
		Org  string `path:"org"`
		Body IncidentCreateBody
	}) (*incidentOutput, error) {
		scope, err := requireOrg(ctx, deps, in.Org, tenancy.PermStatusPagesWrite)
		if err != nil {
			return nil, err
		}
		b := in.Body
		pages, comps, err := incidentLinks(b.IncidentSettingsBody)
		if err != nil {
			return nil, err
		}
		input := incidents.Input{
			Title: b.Title, Impact: incidents.Impact(b.Impact), Status: incidents.Status(b.Status), Body: b.Body,
			PageIDs: pages, ComponentIDs: comps,
		}
		if b.AlertID != "" {
			// Linking an alert reads it: the caller must be able to (R7).
			if _, err := requireOrg(ctx, deps, in.Org, tenancy.PermChecksRead); err != nil {
				return nil, err
			}
			id, err := parseUUID(b.AlertID, "alert_id")
			if err != nil {
				return nil, err
			}
			input.AlertID = &id
		}
		inc, err := svc.Create(ctx, scope.OrgID, actorID(scope), input)
		if err != nil {
			return nil, mapIncidentsErr(ctx, err)
		}
		setAuditObject(ctx, inc.ID.String(), fmt.Sprintf("opened incident %q (%s, %s) on %d status pages", inc.Title, inc.Status, inc.Impact, len(inc.Pages)))
		auditIncidentMeta(ctx, inc)
		return incidentOut(inc, true), nil
	}, func(o *huma.Operation) { o.DefaultStatus = http.StatusCreated }, withAudit("createIncident", "incident"))

	// Registered before the {id} routes; chi prefers the static segments
	// either way.
	huma.Post(hapi, "/api/v1/orgs/{org}/incidents/preview", func(ctx context.Context, in *struct {
		Org  string `path:"org"`
		Body IncidentPreviewBody
	}) (*struct {
		Body struct {
			HTML string `json:"html" doc:"The Markdown as the status page renders it"`
		}
	}, error) {
		if _, err := requireOrg(ctx, deps, in.Org, tenancy.PermStatusPagesWrite); err != nil {
			return nil, err
		}
		out := &struct {
			Body struct {
				HTML string `json:"html" doc:"The Markdown as the status page renders it"`
			}
		}{}
		out.Body.HTML = safemd.Render(in.Body.Body)
		return out, nil
	})

	huma.Get(hapi, "/api/v1/orgs/{org}/incidents/suggest", func(ctx context.Context, in *struct {
		Org     string `path:"org"`
		HostID  string `query:"host_id"`
		GroupID string `query:"group_id" doc:"A monitoring group"`
		AlertID string `query:"alert_id"`
	}) (*struct {
		Body struct {
			PageIDs      []string `json:"page_ids"`
			ComponentIDs []string `json:"component_ids"`
		}
	}, error) {
		scope, err := requireOrg(ctx, deps, in.Org, tenancy.PermStatusPagesWrite)
		if err != nil {
			return nil, err
		}
		var host, group, alert *uuid.UUID
		for _, p := range []struct {
			raw, field string
			into       **uuid.UUID
		}{{in.HostID, "host_id", &host}, {in.GroupID, "group_id", &group}, {in.AlertID, "alert_id", &alert}} {
			if p.raw == "" {
				continue
			}
			id, err := parseUUID(p.raw, p.field)
			if err != nil {
				return nil, err
			}
			*p.into = &id
		}
		if alert != nil {
			if _, err := requireOrg(ctx, deps, in.Org, tenancy.PermChecksRead); err != nil {
				return nil, err
			}
		}
		s, err := svc.Suggest(ctx, scope.OrgID, host, group, alert)
		if err != nil {
			return nil, mapIncidentsErr(ctx, err)
		}
		out := &struct {
			Body struct {
				PageIDs      []string `json:"page_ids"`
				ComponentIDs []string `json:"component_ids"`
			}
		}{}
		out.Body.PageIDs, out.Body.ComponentIDs = uuidStrings(s.PageIDs), uuidStrings(s.ComponentIDs)
		return out, nil
	})

	huma.Get(hapi, "/api/v1/orgs/{org}/incidents/{id}", func(ctx context.Context, in *incidentPath) (*incidentOutput, error) {
		scope, id, err := incidentScope(ctx, deps, in.Org, in.ID, tenancy.PermStatusPagesRead)
		if err != nil {
			return nil, err
		}
		inc, err := svc.Get(ctx, scope.OrgID, id)
		if err != nil {
			return nil, mapIncidentsErr(ctx, err)
		}
		return incidentOut(inc, mayReadAlerts(ctx, deps, in.Org)), nil
	})

	huma.Put(hapi, "/api/v1/orgs/{org}/incidents/{id}", func(ctx context.Context, in *struct {
		Org  string `path:"org"`
		ID   string `path:"id"`
		Body IncidentSettingsBody
	}) (*incidentOutput, error) {
		scope, id, err := incidentScope(ctx, deps, in.Org, in.ID, tenancy.PermStatusPagesWrite)
		if err != nil {
			return nil, err
		}
		pages, comps, err := incidentLinks(in.Body)
		if err != nil {
			return nil, err
		}
		after, before, err := svc.Update(ctx, scope.OrgID, id, incidents.Settings{
			Title: in.Body.Title, Impact: incidents.Impact(in.Body.Impact), PageIDs: pages, ComponentIDs: comps,
		})
		if err != nil {
			return nil, mapIncidentsErr(ctx, err)
		}
		summary := fmt.Sprintf("changed incident %q (%s) on %d status pages", after.Title, after.Impact, len(after.Pages))
		if before.Title != after.Title {
			summary += fmt.Sprintf("; it was titled %q", before.Title)
		}
		setAuditObject(ctx, id.String(), summary)
		auditIncidentMeta(ctx, after)
		return incidentOut(after, mayReadAlerts(ctx, deps, in.Org)), nil
	}, withAudit("updateIncident", "incident"))

	huma.Delete(hapi, "/api/v1/orgs/{org}/incidents/{id}", func(ctx context.Context, in *incidentPath) (*okOutput, error) {
		scope, id, err := incidentScope(ctx, deps, in.Org, in.ID, tenancy.PermStatusPagesWrite)
		if err != nil {
			return nil, err
		}
		inc, err := svc.Delete(ctx, scope.OrgID, id)
		if err != nil {
			return nil, mapIncidentsErr(ctx, err)
		}
		setAuditObject(ctx, id.String(), fmt.Sprintf("deleted incident %q with its %d updates", inc.Title, len(inc.Updates)))
		return &okOutput{}, nil
	}, withAudit("deleteIncident", "incident"))

	registerIncidentUpdateRoutes(hapi, deps, svc)
}

func registerIncidentUpdateRoutes(hapi huma.API, deps Deps, svc *incidents.Service) {
	huma.Post(hapi, "/api/v1/orgs/{org}/incidents/{id}/updates", func(ctx context.Context, in *struct {
		Org  string `path:"org"`
		ID   string `path:"id"`
		Body IncidentUpdateBody
	}) (*incidentOutput, error) {
		scope, id, err := incidentScope(ctx, deps, in.Org, in.ID, tenancy.PermStatusPagesWrite)
		if err != nil {
			return nil, err
		}
		inc, u, err := svc.PostUpdate(ctx, scope.OrgID, id, actorID(scope), incidents.Status(in.Body.Status), in.Body.Body)
		if err != nil {
			return nil, mapIncidentsErr(ctx, err)
		}
		setAuditObject(ctx, u.ID.String(), fmt.Sprintf("posted a %s update to incident %q", u.Status, inc.Title))
		setAuditMeta(ctx, "incident_id", id.String())
		setAuditMeta(ctx, "status", string(inc.Status))
		return incidentOut(inc, mayReadAlerts(ctx, deps, in.Org)), nil
	}, func(o *huma.Operation) { o.DefaultStatus = http.StatusCreated }, withAudit("postIncidentUpdate", "incident_update"))

	huma.Put(hapi, "/api/v1/orgs/{org}/incidents/{id}/updates/{updateId}", func(ctx context.Context, in *struct {
		Org      string `path:"org"`
		ID       string `path:"id"`
		UpdateID string `path:"updateId"`
		Body     IncidentEditBody
	}) (*incidentOutput, error) {
		scope, id, err := incidentScope(ctx, deps, in.Org, in.ID, tenancy.PermStatusPagesWrite)
		if err != nil {
			return nil, err
		}
		uid, err := parseUUID(in.UpdateID, "update id")
		if err != nil {
			return nil, err
		}
		_, before, err := svc.EditUpdate(ctx, scope.OrgID, id, uid, actorID(scope), in.Body.Body)
		if err != nil {
			return nil, mapIncidentsErr(ctx, err)
		}
		inc, err := svc.Get(ctx, scope.OrgID, id)
		if err != nil {
			return nil, mapIncidentsErr(ctx, err)
		}
		setAuditObject(ctx, uid.String(), fmt.Sprintf("edited an update of incident %q", inc.Title))
		setAuditMeta(ctx, "incident_id", id.String())
		// The text a status page showed until now (fix round 1, finding 3).
		setAuditMeta(ctx, "previous_body", before.Body)
		return incidentOut(inc, mayReadAlerts(ctx, deps, in.Org)), nil
	}, withAudit("editIncidentUpdate", "incident_update"))

	huma.Delete(hapi, "/api/v1/orgs/{org}/incidents/{id}/updates/{updateId}", func(ctx context.Context, in *incidentUpdatePath) (*incidentOutput, error) {
		scope, id, err := incidentScope(ctx, deps, in.Org, in.ID, tenancy.PermStatusPagesWrite)
		if err != nil {
			return nil, err
		}
		uid, err := parseUUID(in.UpdateID, "update id")
		if err != nil {
			return nil, err
		}
		gone, err := svc.DeleteUpdate(ctx, scope.OrgID, id, uid)
		if err != nil {
			return nil, mapIncidentsErr(ctx, err)
		}
		inc, err := svc.Get(ctx, scope.OrgID, id)
		if err != nil {
			return nil, mapIncidentsErr(ctx, err)
		}
		setAuditObject(ctx, uid.String(), fmt.Sprintf("deleted a %s update of incident %q; it is now %s", gone.Status, inc.Title, inc.Status))
		setAuditMeta(ctx, "incident_id", id.String())
		setAuditMeta(ctx, "previous_body", gone.Body)
		setAuditMeta(ctx, "status", string(inc.Status))
		return incidentOut(inc, mayReadAlerts(ctx, deps, in.Org)), nil
	}, withAudit("deleteIncidentUpdate", "incident_update"))
}

// incidentScope authorizes the caller and parses the incident id.
func incidentScope(ctx context.Context, deps Deps, org, rawID string, perm tenancy.Permission) (Scope, uuid.UUID, error) {
	scope, err := requireOrg(ctx, deps, org, perm)
	if err != nil {
		return Scope{}, uuid.Nil, err
	}
	id, err := parseUUID(rawID, "incident id")
	if err != nil {
		return Scope{}, uuid.Nil, err
	}
	return scope, id, nil
}

// mayReadAlerts reports whether the caller may read alerts (checks.read),
// so the alert link is shown (plan 5B R7). Any refusal hides it.
func mayReadAlerts(ctx context.Context, deps Deps, org string) bool {
	_, err := requireOrg(ctx, deps, org, tenancy.PermChecksRead)
	return err == nil
}

// actorID is the member who acts, nil for a token without a user.
func actorID(scope Scope) *uuid.UUID {
	if scope.UserID == uuid.Nil {
		return nil
	}
	id := scope.UserID
	return &id
}

func incidentLinks(b IncidentSettingsBody) (pages, comps []uuid.UUID, err error) {
	if pages, err = parseUUIDs(b.PageIDs, "page id"); err != nil {
		return nil, nil, err
	}
	if comps, err = parseUUIDs(b.ComponentIDs, "component id"); err != nil {
		return nil, nil, err
	}
	return pages, comps, nil
}

// auditIncidentMeta names the incident's pages, status and alert (R17).
func auditIncidentMeta(ctx context.Context, inc incidents.Incident) {
	pages := make([]string, len(inc.Pages))
	for i, p := range inc.Pages {
		pages[i] = p.ID.String()
	}
	setAuditMeta(ctx, "pages", pages)
	setAuditMeta(ctx, "status", string(inc.Status))
	if inc.AlertID != nil {
		setAuditMeta(ctx, "alert_id", inc.AlertID.String())
	}
}

func uuidStrings(ids []uuid.UUID) []string {
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = id.String()
	}
	return out
}

func toIncidentDTO(inc incidents.Incident, alerts bool) incidentDTO {
	d := incidentDTO{
		ID: inc.ID.String(), Title: inc.Title, Status: string(inc.Status), Impact: string(inc.Impact),
		CreatedAt: inc.CreatedAt, UpdatedAt: inc.UpdatedAt, ResolvedAt: inc.ResolvedAt,
		Pages: make([]incidentPageDTO, len(inc.Pages)), Components: make([]incidentComponentDTO, len(inc.Components)),
	}
	if alerts && inc.AlertID != nil {
		d.AlertID = inc.AlertID.String()
	}
	for i, p := range inc.Pages {
		d.Pages[i] = incidentPageDTO{ID: p.ID.String(), Name: p.Name}
	}
	for i, c := range inc.Components {
		d.Components[i] = incidentComponentDTO{ID: c.ID.String(), PageID: c.PageID.String(), Name: c.Name}
	}
	for i := len(inc.Updates) - 1; i >= 0; i-- {
		u := inc.Updates[i]
		d.Updates = append(d.Updates, incidentUpdateDTO{
			ID: u.ID.String(), Status: string(u.Status), Body: u.Body, BodyHTML: safemd.Render(u.Body),
			CreatedAt: u.CreatedAt, EditedAt: u.EditedAt, First: i == 0,
		})
	}
	return d
}

func incidentOut(inc incidents.Incident, alerts bool) *incidentOutput {
	out := &incidentOutput{}
	out.Body.Incident = toIncidentDTO(inc, alerts)
	return out
}

func mapIncidentsErr(ctx context.Context, err error) error {
	switch {
	case errors.Is(err, incidents.ErrInvalidInput):
		return huma.Error422UnprocessableEntity(err.Error())
	case errors.Is(err, incidents.ErrNotFound):
		return huma.Error404NotFound("not found")
	}
	slog.ErrorContext(ctx, "incidents", "err", err)
	return huma.Error500InternalServerError("internal error")
}
