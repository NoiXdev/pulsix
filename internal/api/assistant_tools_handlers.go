// The assistant tool catalogue (backlog 2.153): GET
// /orgs/{org}/assistant/tools, what the Developer area's MCP tab shows.
package api

import (
	"context"
	"log/slog"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/noixdev/pulsix/internal/mcp"
	"github.com/noixdev/pulsix/internal/tenancy"
)

type assistantToolInputDTO struct {
	Name        string `json:"name" doc:"The field's name in the tool's arguments"`
	Type        string `json:"type" doc:"The field's type in a word (string, integer, boolean, object, array of string, …)"`
	Description string `json:"description" doc:"What the field means, as the assistant reads it (English)"`
	Required    bool   `json:"required" doc:"Whether the tool needs the field"`
}

type assistantToolDTO struct {
	Name             string                  `json:"name" doc:"The tool's name, as an assistant calls it"`
	Title            string                  `json:"title" doc:"The tool's title (English)"`
	Description      string                  `json:"description" doc:"What the tool does, as the assistant reads it (English)"`
	ReadOnly         bool                    `json:"read_only" doc:"The tool only reads"`
	Destructive      bool                    `json:"destructive" doc:"The tool makes a change that cannot be undone"`
	Area             string                  `json:"area" doc:"The assistant token area that unlocks the tool"`
	Permissions      []string                `json:"permissions" nullable:"false" doc:"The permissions the area grants; the token's role must hold all of them"`
	MinimumRole      string                  `json:"minimum_role" doc:"The lowest role that holds every permission of the area"`
	ExtraPermissions []string                `json:"extra_permissions" nullable:"false" doc:"Permissions of the area a member below the minimum role may hold as an extra permission instead"`
	PersonalOnly     bool                    `json:"personal_only" doc:"Only a personal assistant token is offered the tool"`
	Available        bool                    `json:"available" doc:"The caller's role, with the extra permissions this credential carries, covers the tool's area"`
	Inputs           []assistantToolInputDTO `json:"inputs" nullable:"false" doc:"The tool's input fields, in order"`
}

type assistantToolsOutput struct {
	Body struct {
		AssistantEnabled     bool               `json:"assistant_enabled" doc:"Whether assistant access is on in this organization"`
		Role                 string             `json:"role" doc:"The caller's effective role in this organization"`
		EndpointPath         string             `json:"endpoint_path" doc:"The assistant endpoint's path for an organization assistant token"`
		PersonalEndpointPath string             `json:"personal_endpoint_path" doc:"The assistant endpoint's path for a personal assistant token in this organization"`
		Tools                []assistantToolDTO `json:"tools" nullable:"false" doc:"Every assistant tool, generated from the endpoint's own tool list"`
	}
}

// registerAssistantToolRoutes wires the catalogue. Every member reads it
// (org.settings.read, the bar of the assistant switch): it names what an
// assistant could do, not anything stored in the organization.
func registerAssistantToolRoutes(hapi huma.API, deps Deps) {
	huma.Get(hapi, "/api/v1/orgs/{org}/assistant/tools", func(ctx context.Context, in *struct {
		Org string `path:"org"`
	}) (*assistantToolsOutput, error) {
		scope, err := requireOrg(ctx, deps, in.Org, tenancy.PermOrgSettingsRead)
		if err != nil {
			return nil, err
		}
		on, err := deps.Assistant.Enabled(ctx, scope.OrgID)
		if err != nil {
			slog.ErrorContext(ctx, "read assistant switch", "err", err)
			return nil, huma.Error500InternalServerError("internal error")
		}
		var extras []tenancy.Permission
		for _, p := range callerExtras(ctx, deps, in.Org, scope.Role) {
			extras = append(extras, tenancy.Permission(p))
		}
		tools, err := mcp.Catalogue(ctx, scope.Role, extras)
		if err != nil {
			slog.ErrorContext(ctx, "assistant tool catalogue", "err", err)
			return nil, huma.Error500InternalServerError("internal error")
		}
		out := &assistantToolsOutput{}
		out.Body.AssistantEnabled = on
		out.Body.Role = string(scope.Role)
		out.Body.EndpointPath = "/api/mcp"
		out.Body.PersonalEndpointPath = strings.Replace(mcp.OrgPathPattern, "{org}", scope.Org.Slug, 1)
		out.Body.Tools = make([]assistantToolDTO, len(tools))
		for i, tl := range tools {
			out.Body.Tools[i] = toAssistantToolDTO(tl)
		}
		return out, nil
	})
}

func toAssistantToolDTO(tl mcp.CatalogueTool) assistantToolDTO {
	inputs := make([]assistantToolInputDTO, len(tl.Inputs))
	for i, in := range tl.Inputs {
		inputs[i] = assistantToolInputDTO(in)
	}
	return assistantToolDTO{
		Name: tl.Name, Title: tl.Title, Description: tl.Description,
		ReadOnly: tl.ReadOnly, Destructive: tl.Destructive,
		Area: string(tl.Area), Permissions: permNames(tl.Permissions), MinimumRole: string(tl.MinimumRole),
		ExtraPermissions: permNames(tl.ExtraPermissions), PersonalOnly: tl.PersonalOnly, Available: tl.Available,
		Inputs: inputs,
	}
}
