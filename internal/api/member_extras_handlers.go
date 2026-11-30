package api

import (
	"context"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/tenancy"
)

// extraPermission is the name of a permission a member can hold on top of
// their role (backlog 3.137a). Its schema's enum is tenancy's allow-list,
// so the API rejects any other name with a 422 and the generated client
// types it as a union.
type extraPermission string

// Schema implements huma.SchemaProvider.
func (extraPermission) Schema(huma.Registry) *huma.Schema {
	grantable := tenancy.GrantableExtras()
	enum := make([]any, len(grantable))
	for i, p := range grantable {
		enum[i] = string(p)
	}
	return &huma.Schema{
		Type:        huma.TypeString,
		Enum:        enum,
		Description: "A permission held on top of the member's role.",
	}
}

func toExtraPermissions(perms []tenancy.Permission) []extraPermission {
	out := make([]extraPermission, len(perms))
	for i, p := range perms {
		out[i] = extraPermission(p)
	}
	return out
}

type memberExtrasInput struct {
	Org    string `path:"org"`
	UserID string `path:"userId"`
	Body   struct {
		// ExtraPermissions is the member's whole new set; an empty list
		// removes every extra. Duplicates collapse.
		ExtraPermissions []extraPermission `json:"extra_permissions" maxItems:"32" nullable:"false"`
	}
}

type memberExtrasOutput struct {
	Body struct {
		ExtraPermissions []extraPermission `json:"extra_permissions" nullable:"false"`
	}
}

// registerMemberExtrasRoute wires PUT …/members/{userId}/extra-permissions:
// it replaces a member's extra permissions. Like a role change it needs
// members.manage and an interactive session, since an extra is as much a
// credential as a role. The event names what was granted and revoked; a
// request that changes nothing records none.
func registerMemberExtrasRoute(hapi huma.API, deps Deps) {
	huma.Put(hapi, "/api/v1/orgs/{org}/members/{userId}/extra-permissions", func(ctx context.Context, in *memberExtrasInput) (*memberExtrasOutput, error) {
		if _, err := requireInteractiveSession(ctx); err != nil {
			return nil, err
		}
		scope, err := requireOrg(ctx, deps, in.Org, tenancy.PermMembersManage)
		if err != nil {
			return nil, err
		}
		target, err := uuid.Parse(in.UserID)
		if err != nil {
			return nil, huma.Error400BadRequest("invalid user id")
		}
		perms := make([]tenancy.Permission, len(in.Body.ExtraPermissions))
		for i, p := range in.Body.ExtraPermissions {
			perms[i] = tenancy.Permission(p)
		}
		ch, err := deps.Tenancy.SetExtraPermissions(ctx, scope.OrgID, scope.Role, target, perms)
		if err != nil {
			return nil, mapTenancyErr(ctx, err)
		}
		if len(ch.Granted) == 0 && len(ch.Revoked) == 0 {
			skipAudit(ctx)
		} else {
			setAuditObject(ctx, target.String(), extrasSummary(ch))
			setAuditMeta(ctx, "granted", permNames(ch.Granted))
			setAuditMeta(ctx, "revoked", permNames(ch.Revoked))
		}
		out := &memberExtrasOutput{}
		out.Body.ExtraPermissions = toExtraPermissions(ch.Now)
		return out, nil
	}, withAudit("setMemberExtraPermissions", "member"))
}

// extrasSummary is the audit summary of a change: "granted a, b; revoked c".
func extrasSummary(ch tenancy.ExtraChange) string {
	var parts []string
	if len(ch.Granted) > 0 {
		parts = append(parts, "granted "+strings.Join(permNames(ch.Granted), ", "))
	}
	if len(ch.Revoked) > 0 {
		parts = append(parts, "revoked "+strings.Join(permNames(ch.Revoked), ", "))
	}
	return strings.Join(parts, "; ")
}

func permNames(perms []tenancy.Permission) []string {
	out := make([]string, len(perms))
	for i, p := range perms {
		out[i] = string(p)
	}
	return out
}
