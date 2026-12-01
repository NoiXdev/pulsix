package api

import (
	"context"
	"fmt"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/statuspages"
	"github.com/noixdev/pulsix/internal/tenancy"
)

// A page's components, the host and group cards and the state preview
// (plan 5A-1 R13); the pages themselves are in status_page_handlers.go.

type statusTargetDTO struct {
	Kind      string `json:"kind" enum:"host,group,check"`
	HostID    string `json:"host_id,omitempty" doc:"Set for host and check"`
	HostName  string `json:"host_name,omitempty" doc:"The host's name, for the admin GUI only"`
	GroupID   string `json:"group_id,omitempty" doc:"Set for group: a monitoring group"`
	GroupName string `json:"group_name,omitempty"`
	CheckKey  string `json:"check_key,omitempty" doc:"Set for check"`
	Item      string `json:"item,omitempty" doc:"For check: one item of the check; empty means every item"`
}

type statusComponentDTO struct {
	ID          string          `json:"id"`
	PageID      string          `json:"page_id"`
	SectionID   string          `json:"section_id,omitempty" doc:"Absent for a component listed without a section"`
	DisplayName string          `json:"display_name" doc:"What the public page shows"`
	Description string          `json:"description"`
	Position    int             `json:"position"`
	Target      statusTargetDTO `json:"target"`
}

// StatusTargetBody is what a component shows.
type StatusTargetBody struct {
	Kind     string `json:"kind" doc:"host (a server), group (a monitoring group; only its servers count) or check (one check on one server)"`
	HostID   string `json:"host_id,omitempty"`
	GroupID  string `json:"group_id,omitempty"`
	CheckKey string `json:"check_key,omitempty"`
	Item     string `json:"item,omitempty"`
}

// StatusComponentBody creates or replaces a component.
type StatusComponentBody struct {
	DisplayName string           `json:"display_name" doc:"1 to 100 characters; what the public page shows instead of any host or check name"`
	Description string           `json:"description,omitempty" doc:"At most 200 characters"`
	SectionID   string           `json:"section_id,omitempty" doc:"A section of the same page; empty lists the component without a section"`
	Target      StatusTargetBody `json:"target"`
}

type statusPlacementDTO struct {
	Component    statusComponentDTO `json:"component"`
	PageName     string             `json:"page_name"`
	SectionTitle string             `json:"section_title,omitempty"`
}

type statusComponentsOutput struct {
	Body struct {
		Components []statusComponentDTO `json:"components"`
	}
}

type statusComponentOutput struct {
	Body struct {
		Component statusComponentDTO `json:"component"`
	}
}

type statusPlacementsOutput struct {
	Body struct {
		Components []statusPlacementDTO `json:"components"`
	}
}

type statusComponentStateDTO struct {
	ID    string `json:"id"`
	State string `json:"state" enum:"operational,degraded,outage,no_data,maintenance"`
}

type statusPreviewOutput struct {
	Body struct {
		Overall    string                    `json:"overall" enum:"operational,degraded,outage,no_data,maintenance" doc:"The page's banner"`
		Components []statusComponentStateDTO `json:"components"`
	}
}

type statusComponentPath struct {
	Org         string `path:"org"`
	ID          string `path:"id"`
	ComponentID string `path:"componentId"`
}

func registerStatusComponentRoutes(hapi huma.API, deps Deps, svc *statuspages.Service) {
	huma.Get(hapi, "/api/v1/orgs/{org}/status-pages/{id}/components", func(ctx context.Context, in *statusPagePath) (*statusComponentsOutput, error) {
		scope, id, err := statusPageScope(ctx, deps, in.Org, in.ID, tenancy.PermStatusPagesRead)
		if err != nil {
			return nil, err
		}
		list, err := svc.ListComponents(ctx, scope.OrgID, id)
		if err != nil {
			return nil, mapStatusPagesErr(ctx, err)
		}
		return statusComponentsOut(list), nil
	})

	huma.Post(hapi, "/api/v1/orgs/{org}/status-pages/{id}/components", func(ctx context.Context, in *struct {
		Org  string `path:"org"`
		ID   string `path:"id"`
		Body StatusComponentBody
	}) (*statusComponentOutput, error) {
		scope, id, err := statusPageScope(ctx, deps, in.Org, in.ID, tenancy.PermStatusPagesWrite)
		if err != nil {
			return nil, err
		}
		ci, err := toComponentInput(in.Body)
		if err != nil {
			return nil, err
		}
		c, err := svc.CreateComponent(ctx, scope.OrgID, id, ci)
		if err != nil {
			return nil, mapStatusPagesErr(ctx, err)
		}
		setAuditObject(ctx, c.ID.String(), fmt.Sprintf("added %s to a status page as %q", auditTarget(c), c.DisplayName))
		setAuditMeta(ctx, "status_page_id", id.String())
		out := &statusComponentOutput{}
		out.Body.Component = toStatusComponentDTO(c)
		return out, nil
	}, func(o *huma.Operation) { o.DefaultStatus = http.StatusCreated }, withAudit("createStatusComponent", "status_component"))

	huma.Put(hapi, "/api/v1/orgs/{org}/status-pages/{id}/components/order", func(ctx context.Context, in *struct {
		Org  string `path:"org"`
		ID   string `path:"id"`
		Body StatusOrderBody
	}) (*statusComponentsOutput, error) {
		scope, id, err := statusPageScope(ctx, deps, in.Org, in.ID, tenancy.PermStatusPagesWrite)
		if err != nil {
			return nil, err
		}
		ids, err := parseUUIDs(in.Body.IDs, "component id")
		if err != nil {
			return nil, err
		}
		list, err := svc.ReorderComponents(ctx, scope.OrgID, id, ids)
		if err != nil {
			return nil, mapStatusPagesErr(ctx, err)
		}
		setAuditObject(ctx, id.String(), "reordered the components of a status page")
		return statusComponentsOut(list), nil
	}, withAudit("reorderStatusComponents", "status_page"))

	huma.Put(hapi, "/api/v1/orgs/{org}/status-pages/{id}/components/{componentId}", func(ctx context.Context, in *struct {
		Org         string `path:"org"`
		ID          string `path:"id"`
		ComponentID string `path:"componentId"`
		Body        StatusComponentBody
	}) (*statusComponentOutput, error) {
		scope, id, err := statusPageScope(ctx, deps, in.Org, in.ID, tenancy.PermStatusPagesWrite)
		if err != nil {
			return nil, err
		}
		cid, err := parseUUID(in.ComponentID, "component id")
		if err != nil {
			return nil, err
		}
		ci, err := toComponentInput(in.Body)
		if err != nil {
			return nil, err
		}
		c, err := svc.UpdateComponent(ctx, scope.OrgID, id, cid, ci)
		if err != nil {
			return nil, mapStatusPagesErr(ctx, err)
		}
		setAuditObject(ctx, c.ID.String(), fmt.Sprintf("changed status component %q (%s)", c.DisplayName, auditTarget(c)))
		out := &statusComponentOutput{}
		out.Body.Component = toStatusComponentDTO(c)
		return out, nil
	}, withAudit("updateStatusComponent", "status_component"))

	huma.Delete(hapi, "/api/v1/orgs/{org}/status-pages/{id}/components/{componentId}", func(ctx context.Context, in *statusComponentPath) (*okOutput, error) {
		scope, id, err := statusPageScope(ctx, deps, in.Org, in.ID, tenancy.PermStatusPagesWrite)
		if err != nil {
			return nil, err
		}
		cid, err := parseUUID(in.ComponentID, "component id")
		if err != nil {
			return nil, err
		}
		c, err := svc.DeleteComponent(ctx, scope.OrgID, id, cid)
		if err != nil {
			return nil, mapStatusPagesErr(ctx, err)
		}
		setAuditObject(ctx, cid.String(), fmt.Sprintf("removed status component %q (%s)", c.DisplayName, auditTarget(c)))
		return &okOutput{}, nil
	}, withAudit("deleteStatusComponent", "status_component"))

	huma.Get(hapi, "/api/v1/orgs/{org}/status-pages/{id}/preview", func(ctx context.Context, in *statusPagePath) (*statusPreviewOutput, error) {
		scope, id, err := statusPageScope(ctx, deps, in.Org, in.ID, tenancy.PermStatusPagesRead)
		if err != nil {
			return nil, err
		}
		cs, err := svc.ListComponents(ctx, scope.OrgID, id)
		if err != nil {
			return nil, mapStatusPagesErr(ctx, err)
		}
		pv, err := svc.Preview(ctx, scope.OrgID, id)
		if err != nil {
			return nil, mapStatusPagesErr(ctx, err)
		}
		out := &statusPreviewOutput{}
		out.Body.Overall = string(pv.Overall)
		out.Body.Components = make([]statusComponentStateDTO, 0, len(cs))
		for _, c := range cs {
			if s, ok := pv.Components[c.ID]; ok {
				out.Body.Components = append(out.Body.Components, statusComponentStateDTO{ID: c.ID.String(), State: string(s)})
			}
		}
		return out, nil
	})

	huma.Get(hapi, "/api/v1/orgs/{org}/status-components", func(ctx context.Context, in *struct {
		Org     string `path:"org"`
		HostID  string `query:"host_id" doc:"The components on this host: the host itself and its checks"`
		GroupID string `query:"group_id" doc:"The components on this monitoring group"`
	}) (*statusPlacementsOutput, error) {
		scope, err := requireOrg(ctx, deps, in.Org, tenancy.PermStatusPagesRead)
		if err != nil {
			return nil, err
		}
		if (in.HostID == "") == (in.GroupID == "") {
			return nil, huma.Error422UnprocessableEntity("give exactly one of host_id and group_id")
		}
		var list []statuspages.Placement
		if in.HostID != "" {
			id, perr := parseUUID(in.HostID, "host id")
			if perr != nil {
				return nil, perr
			}
			list, err = svc.ComponentsForHost(ctx, scope.OrgID, id)
		} else {
			id, perr := parseUUID(in.GroupID, "group id")
			if perr != nil {
				return nil, perr
			}
			list, err = svc.ComponentsForGroup(ctx, scope.OrgID, id)
		}
		if err != nil {
			return nil, mapStatusPagesErr(ctx, err)
		}
		out := &statusPlacementsOutput{}
		out.Body.Components = make([]statusPlacementDTO, len(list))
		for i, p := range list {
			out.Body.Components[i] = statusPlacementDTO{Component: toStatusComponentDTO(p.Component), PageName: p.PageName, SectionTitle: p.SectionTitle}
		}
		return out, nil
	})
}

// toComponentInput parses a component body's ids; the service checks the
// rest.
func toComponentInput(b StatusComponentBody) (statuspages.ComponentInput, error) {
	section, err := parseOptionalUUID(&b.SectionID, "section id")
	if err != nil {
		return statuspages.ComponentInput{}, err
	}
	t := statuspages.Target{Kind: statuspages.TargetKind(b.Target.Kind), CheckKey: b.Target.CheckKey, Item: b.Target.Item}
	if b.Target.HostID != "" {
		if t.HostID, err = parseUUID(b.Target.HostID, "host id"); err != nil {
			return statuspages.ComponentInput{}, err
		}
	}
	if b.Target.GroupID != "" {
		if t.GroupID, err = parseUUID(b.Target.GroupID, "group id"); err != nil {
			return statuspages.ComponentInput{}, err
		}
	}
	return statuspages.ComponentInput{SectionID: section, DisplayName: b.DisplayName, Description: b.Description, Target: t}, nil
}

func toStatusComponentDTO(c statuspages.Component) statusComponentDTO {
	t := statusTargetDTO{Kind: string(c.Target.Kind), HostName: c.HostName, GroupName: c.GroupName, CheckKey: c.Target.CheckKey, Item: c.Target.Item}
	if c.Target.HostID != uuid.Nil {
		t.HostID = c.Target.HostID.String()
	}
	if c.Target.GroupID != uuid.Nil {
		t.GroupID = c.Target.GroupID.String()
	}
	d := statusComponentDTO{
		ID: c.ID.String(), PageID: c.PageID.String(), DisplayName: c.DisplayName, Description: c.Description,
		Position: c.Position, Target: t,
	}
	if c.SectionID != nil {
		d.SectionID = c.SectionID.String()
	}
	return d
}

func statusComponentsOut(list []statuspages.Component) *statusComponentsOutput {
	out := &statusComponentsOutput{}
	out.Body.Components = make([]statusComponentDTO, len(list))
	for i, c := range list {
		out.Body.Components[i] = toStatusComponentDTO(c)
	}
	return out
}

// auditTarget names a component's target in an audit summary.
func auditTarget(c statuspages.Component) string {
	switch c.Target.Kind {
	case statuspages.TargetHost:
		return "host " + c.HostName
	case statuspages.TargetGroup:
		return "monitoring group " + c.GroupName
	}
	if c.Target.Item != "" {
		return fmt.Sprintf("check %s (%s) on host %s", c.Target.CheckKey, c.Target.Item, c.HostName)
	}
	return fmt.Sprintf("check %s on host %s", c.Target.CheckKey, c.HostName)
}
