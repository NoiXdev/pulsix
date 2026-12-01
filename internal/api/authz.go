package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/auth"
	"github.com/noixdev/pulsix/internal/tenancy"
)

// Scope is the authorized (org, user, effective role) for one org-scoped
// request, resolved by requireOrg. Org carries the already-resolved
// organization row itself, not just its id, so a handler that needs the
// org's other fields (e.g. GET /orgs/{org} returning its name) never has to
// resolve the same slug a second time (adjacent fix, Task 10 fix round 1).
type Scope struct {
	OrgID  uuid.UUID
	UserID uuid.UUID
	Role   tenancy.Role
	Org    tenancy.Org
	// TokenID, TokenKind and Areas describe the bearer token, if the
	// request carried one (spec 2026-11-16 assistant access): Areas is nil
	// for a session and for an api token, so a handler that checks
	// scope.Role again after requireOrg can also consult the areas.
	TokenID   *uuid.UUID
	TokenKind auth.TokenKind
	Areas     []tenancy.Area
	// ViaExtra reports that the member's extra permission (backlog
	// 3.137a), not the role, opened the route. Role stays the effective
	// role either way, so a handler must never re-check scope.Role against
	// the permission requireOrg was asked for, nor against any grantable
	// one (tenancy.Grantable): it would refuse exactly the members the
	// extra is for. Ask requireOrg again instead; within one request the
	// extra's lookup is cached.
	//
	// That cache lives as long as the request. A long-lived request that
	// re-checks access periodically (a stream) must bypass it, asking
	// tenancy.Service.HasExtraPermission itself, or a revoked extra keeps
	// it open. Nor may such a re-check copy streamAccessHeld's
	// tenancy.Allows(role, …) pattern (job_sse.go) for a grantable
	// permission: that pattern sees the role only and would drop the
	// members whom an extra let in.
	ViaExtra bool
}

// requireOrg resolves the org named by orgSlug and checks that the calling
// principal may perform perm against it. It is the single authorization
// gate every org-scoped route (organizations, members, invites, tokens)
// goes through, and it fails closed at every step, in this order:
//
//  0. The request did not pass through orgScopeMiddleware, so its database
//     scope is not bound to this organization → 500 (a wiring bug, never
//     served as an unscoped request).
//  1. No principal at all → 401.
//  2. A session principal that has not completed its second factor → 403
//     (the same rule requireMFAComplete applies everywhere else; a bearer
//     token principal is always MFA-complete by construction, see
//     auth.Tokens.Resolve, so this only ever rejects a pending session),
//     and a cookie session whose account must change its password → 403
//     password_change_required (refuseUntilPasswordChanged).
//  3. The org does not exist → 404.
//  4. The principal is not a member of the org → 403. This is deliberately
//     distinguished from step 3's 404 (an unknown slug and "you're a member
//     of an org that exists but not this one" read differently), following
//     the brief's own step order — an org slug is not treated as a secret
//     an outsider must be kept from confirming exists.
//  5. A bearer token is present (auth.TokenScopeFromContext) and its scope
//     names a *different* org than the one being accessed → 403. A token
//     can never be used to reach an org it wasn't minted for, regardless of
//     the caller's membership elsewhere. A personal token (backlog 3.100)
//     names no organization: its grant for this one is looked up here, and
//     without a live grant it is refused with the same 403; with the
//     organization's personal-token switch off, with a 403 saying so.
//  6. The effective role is the *lower* of the caller's membership role and
//     the token's own role (tenancy.Lower) — or, for a personal token, the
//     grant's cap — so a token can only ever narrow what its owner could
//     otherwise do, never widen it (tokenRole, token_role.go). For a cookie
//     session (no TokenScope), the effective role is just the membership
//     role.
//  7. tenancy.Allows(effective role, perm) — false → 403, unless the
//     member holds perm as an extra permission and the credential carries
//     extras (extraAllows, backlog 3.137a; extrasApply says which do).
func requireOrg(ctx context.Context, deps Deps, orgSlug string, perm tenancy.Permission) (Scope, error) {
	// The organization was already resolved, and the request's database
	// scope bound to it, by orgScopeMiddleware; requireOrg authorizes
	// against that same resolution rather than looking the slug up a second
	// time, and refuses to run at all on a request that never passed through
	// it (see orgRouteFromContext).
	route, err := orgRouteFromContext(ctx, orgSlug)
	if err != nil {
		return Scope{}, err
	}
	p, ok := auth.FromContext(ctx)
	if !ok {
		return Scope{}, huma.Error401Unauthorized("login required")
	}
	if err := refuseWhileLocked(p); err != nil {
		return Scope{}, err
	}
	if !p.MFAComplete {
		return Scope{}, huma.Error403Forbidden("second factor required")
	}
	if err := refuseUntilPasswordChanged(p); err != nil {
		return Scope{}, err
	}
	if route.err != nil {
		return Scope{}, mapTenancyErr(ctx, route.err)
	}
	org := route.org
	role, err := deps.Tenancy.MembershipOf(ctx, org.ID, p.UserID)
	if err != nil {
		return Scope{}, mapTenancyErr(ctx, err)
	}
	member := role
	var areas []tenancy.Area
	var kind auth.TokenKind
	ts, hasToken := auth.TokenScopeFromContext(ctx)
	if hasToken {
		if p.TokenID == nil {
			// A token scope without its token id is a wiring bug.
			slog.ErrorContext(ctx, "token scope without a token id")
			return Scope{}, huma.Error500InternalServerError("internal error")
		}
		role, err = tokenRole(ctx, deps, ts, *p.TokenID, org.ID, role)
		if detail, refused := isTokenRefusal(err); refused {
			return Scope{}, huma.Error403Forbidden(detail)
		}
		if err != nil {
			slog.ErrorContext(ctx, "authorize token", "err", err)
			return Scope{}, huma.Error500InternalServerError("internal error")
		}
		kind = ts.Kind
	}
	viaExtra := false
	if !tenancy.Allows(role, perm) {
		allowed, err := extraAllows(ctx, deps, route, extrasApply(p.TokenID, ts, hasToken, member, role), org.ID, p.UserID, perm)
		if err != nil {
			slog.ErrorContext(ctx, "authorize extra permission", "err", err)
			return Scope{}, huma.Error500InternalServerError("internal error")
		}
		if !allowed {
			return Scope{}, huma.Error403Forbidden("insufficient role")
		}
		viaExtra = true
	}
	if hasToken && ts.Kind == auth.TokenKindAssistant {
		// 8. An assistant token (spec 2026-11-16 assistant access) only
		//    reaches what one of its areas grants — after the role check, so
		//    an area never widens the role. bearerAuthMiddleware already
		//    refused it outside the assistant endpoint; this is the second
		//    line should a route ever accept a bearer outside that group.
		if !auth.ViaAssistantEndpoint(ctx) {
			return Scope{}, huma.Error403Forbidden(assistantOnlyAtEndpoint)
		}
		// The switch is read on every request, so turning it off ends a
		// session the endpoint already started.
		on, err := deps.Assistant.Enabled(ctx, org.ID)
		if err != nil {
			slog.ErrorContext(ctx, "read assistant switch", "err", err)
			return Scope{}, huma.Error500InternalServerError("internal error")
		}
		if !on {
			return Scope{}, huma.Error403Forbidden(assistantSwitchedOff)
		}
		areas = make([]tenancy.Area, len(ts.Areas))
		for i, a := range ts.Areas {
			areas[i] = tenancy.Area(a)
		}
		if !tenancy.AreasAllow(areas, perm) {
			return Scope{}, huma.Error403Forbidden("the token's areas do not include " + string(perm))
		}
	}
	if hasToken && ts.Personal {
		// After every check passed: the grant's last use (bookkeeping,
		// throttled in the store).
		deps.PersonalTokens.TouchGrant(ctx, *p.TokenID, org.ID)
	}
	// Fills in the request's audit carrier, if it has one (only operations
	// registered with withAudit do — see audit_middleware.go). Every
	// org-scoped mutating handler calls requireOrg to authorize itself in
	// the first place, so wiring this in here, rather than asking each
	// handler to call setAuditScope separately, is what makes the org and
	// actor on a recorded event impossible to get wrong or forget: there is
	// no separate step to skip.
	setAuditScope(ctx, &org.ID, p.UserID)
	return Scope{OrgID: org.ID, UserID: p.UserID, Role: role, Org: org, TokenID: p.TokenID, TokenKind: kind, Areas: areas, ViaExtra: viaExtra}, nil
}

// extraAllows reports whether the caller's extra permissions open perm
// where the effective role refused it (backlog 3.137a, spec 2026-11-28
// agent rollout link, goal 1). Only a permission on the allow-list is
// looked up, so every other refusal costs no query, and an extra opens
// exactly the permission it names. carries is extrasApply's answer for the
// request's credential. The answer is cached on the request's route, so
// requireOrgAny or a second check in the same request asks the store once.
func extraAllows(ctx context.Context, deps Deps, route *orgRoute, carries bool, orgID, userID uuid.UUID, perm tenancy.Permission) (bool, error) {
	if !carries || !tenancy.Grantable(perm) {
		return false, nil
	}
	if has, ok := route.cachedExtra(userID, perm); ok {
		return has, nil
	}
	has, err := deps.Tenancy.HasExtraPermission(ctx, orgID, userID, perm)
	if err != nil {
		return false, err
	}
	route.cacheExtra(userID, perm, has)
	return has, nil
}

// extrasApply reports whether the request's credential carries the
// member's extra permissions (owner decision 5 of the rollout spec, widened
// by backlog 2.152): a signed-in session does, and so does a personal
// token, API or assistant, but only while its grant does not cap it below
// the member's own role (member; effective is the role after the cap): a
// cap keeps narrowing, so a token capped at viewer for an operator member
// carries no extras (ruling R12). A personal assistant token still reaches
// a permission only through one of its areas (requireOrg's step 8). An
// organization token of either kind never carries extras: it has no member
// to act as; neither does a personal token of a kind this release does not
// know. A session is a principal with neither a token scope nor a token
// id: a token id without a scope is a wiring bug and carries nothing
// (review finding 5).
func extrasApply(tokenID *uuid.UUID, ts auth.TokenScope, hasToken bool, member, effective tenancy.Role) bool {
	if !hasToken {
		return tokenID == nil
	}
	personalKind := ts.Kind == auth.TokenKindAPI || ts.Kind == auth.TokenKindAssistant
	return ts.Personal && personalKind && tenancy.Lower(member, effective) == member
}

// requireOrgAny is requireOrg for a route that any one of perms opens: the
// first that passes wins. Every refusal but a missing permission (403)
// answers at once; when none passes, the last refusal answers.
func requireOrgAny(ctx context.Context, deps Deps, orgSlug string, perms ...tenancy.Permission) (Scope, error) {
	var last error
	for _, perm := range perms {
		scope, err := requireOrg(ctx, deps, orgSlug, perm)
		if err == nil {
			return scope, nil
		}
		var se huma.StatusError
		if !errors.As(err, &se) || se.GetStatus() != http.StatusForbidden {
			return Scope{}, err
		}
		last = err
	}
	if last == nil {
		return Scope{}, huma.Error500InternalServerError("internal error")
	}
	return Scope{}, last
}

// assistantOnlyAtEndpoint is the refusal an assistant token gets anywhere
// but the assistant endpoint.
const assistantOnlyAtEndpoint = "assistant tokens work only at the assistant endpoint"

// assistantSwitchedOff is the refusal while the organization's assistant
// access switch is off.
const assistantSwitchedOff = "assistant access is turned off for this organization"

// requireInstanceAdmin gates instance-level routes that are not scoped to
// any organization (/admin/users…, /admin/backups…, the shared resources).
// It builds on requireInteractiveSession, not the bare requireSession the
// brief for this task sketched: deactivating a user revokes their sessions
// and tokens outright (tenancy.Service.DeactivateUser), which is exactly
// the kind of account-security-impacting action requireInteractiveSession
// already exists to gate everywhere else — a half-authenticated session
// must not reach it, and neither should a bearer token, however privileged
// its owner, since there is no per-org scope here for a token to be
// narrowed against.
func requireInstanceAdmin(ctx context.Context) (auth.Principal, error) {
	p, err := requireInteractiveSession(ctx)
	if err != nil {
		return p, err
	}
	if !p.InstanceAdmin {
		return p, huma.Error403Forbidden("instance admin required")
	}
	return p, nil
}

// mapTenancyErr converts tenancy.Service sentinels to HTTP errors, the same
// shape mapAuthErr and mapTokenErr give their own packages' sentinels:
// anything not recognized is logged server-side and replaced with a generic
// 500 rather than ever reaching the client.
func mapTenancyErr(ctx context.Context, err error) error {
	switch {
	case errors.Is(err, tenancy.ErrNotFound):
		return huma.Error404NotFound("not found")
	case errors.Is(err, tenancy.ErrNotMember):
		return huma.Error403Forbidden("not a member of this organization")
	case errors.Is(err, tenancy.ErrForbidden):
		return huma.Error403Forbidden(err.Error())
	case errors.Is(err, tenancy.ErrLastOwner):
		return huma.Error409Conflict(err.Error())
	case errors.Is(err, tenancy.ErrLastInstanceAdmin):
		// A code, not prose: the SPA matches on it (backlog 7.74).
		return huma.Error409Conflict(lastInstanceAdmin)
	case errors.Is(err, tenancy.ErrSlugTaken):
		return huma.Error409Conflict(err.Error())
	case errors.Is(err, tenancy.ErrSignInRequired):
		return huma.Error409Conflict(err.Error())
	case errors.Is(err, tenancy.ErrNotOnOwnAccount):
		return huma.Error409Conflict(notOnOwnAccount)
	case errors.Is(err, tenancy.ErrExtraInRole):
		return huma.Error422UnprocessableEntity(err.Error())
	case errors.Is(err, tenancy.ErrInvalidInput):
		return huma.Error400BadRequest(err.Error())
	case errors.Is(err, tenancy.ErrInviteDelivery):
		// The SMTP server's own answer can name internal hosts and
		// credentials, and the caller is an organization administrator,
		// not necessarily the instance administrator who owns those
		// settings: it is logged, and the client gets a specific but
		// generic explanation. The invitation itself was not kept.
		slog.ErrorContext(ctx, "invitation e-mail could not be delivered", "err", err)
		return huma.Error502BadGateway("the invitation e-mail could not be delivered, so no invitation was created; check the instance's outgoing mail settings and try again")
	default:
		slog.ErrorContext(ctx, "unmapped tenancy error", "err", err)
		return huma.Error500InternalServerError("internal error")
	}
}
