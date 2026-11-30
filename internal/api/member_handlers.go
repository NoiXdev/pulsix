package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/audit"
	"github.com/noixdev/pulsix/internal/auth"
	"github.com/noixdev/pulsix/internal/tenancy"
)

type memberDTO struct {
	UserID      string     `json:"user_id"`
	Email       string     `json:"email"`
	DisplayName string     `json:"display_name"`
	Role        string     `json:"role"`
	DisabledAt  *time.Time `json:"disabled_at,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
	// ExtraPermissions are the member's permissions on top of Role
	// (backlog 3.137a); empty when there are none.
	ExtraPermissions []extraPermission `json:"extra_permissions" nullable:"false"`
}

type memberListInput struct {
	Org string `path:"org"`
}

type memberListOutput struct {
	Body struct {
		Members []memberDTO `json:"members"`
	}
}

type inviteCreateInput struct {
	Org  string `path:"org"`
	Body struct {
		Email string `json:"email" format:"email" minLength:"3"`
		// owner is deliberately excluded from the enum: tenancy.Service.Invite
		// rejects it outright (only ChangeRole, by an existing owner, can
		// create a second owner), so rejecting it here at the schema layer
		// gives a clean 422 instead of routing through the service only to
		// be mapped to a 403.
		Role string `json:"role" enum:"admin,operator,viewer"`
	}
}

type inviteCreateOutput struct {
	Body struct {
		Email     string    `json:"email"`
		Role      string    `json:"role"`
		ExpiresAt time.Time `json:"expires_at"`
		// MailSent reports whether the invitation e-mail went out.
		MailSent bool `json:"mail_sent"`
		// AcceptURL is the acceptance link, present only when it was not
		// mailed because the instance has no outgoing mail configured: the
		// administrator hands it to the invitee themselves. It is the same
		// single-use credential the e-mail would have carried.
		AcceptURL string `json:"accept_url,omitempty"`
	}
}

type inviteAcceptInput struct {
	Body struct {
		Token string `json:"token" minLength:"1"`
		// DisplayName and Password are needed only when accepting creates
		// the account (or gives an existing, password-less one its first
		// password). A signed-in account accepting an invitation for its
		// own address sends neither. tenancy.Service.AcceptInvite enforces
		// both, including the password floor (auth.MinPasswordLength), once
		// it knows which case it is in (backlog 7.10).
		DisplayName string `json:"display_name,omitempty" required:"false"`
		Password    string `json:"password,omitempty" required:"false"`
	}
}

type inviteAcceptOutput struct {
	// SetCookie is a pointer, not a bare http.Cookie like every other
	// cookie-setting output in this package (loginOutput, logoutOutput,
	// setupCompleteOutput): this route sets a cookie only when accepting
	// the invite just created the account (see the handler below), and huma
	// skips a header field entirely when it is a nil pointer (writeHeader's
	// reflect.Indirect check) — a bare zero-value http.Cookie would instead
	// still serialize to an empty but present Set-Cookie header, which is
	// not "no cookie".
	SetCookie *http.Cookie `header:"Set-Cookie"`
	Body      struct {
		UserID string `json:"user_id"`
		OrgID  string `json:"org_id"`
		// SignedIn reports whether accepting opened a session: true when it
		// created the account (which must now enrol a second factor), false
		// when the address already had an account of its own, whose holder
		// signs in with their own credentials.
		SignedIn bool `json:"signed_in"`
	}
}

type memberRoleInput struct {
	Org    string `path:"org"`
	UserID string `path:"userId"`
	Body   struct {
		Role string `json:"role" enum:"owner,admin,operator,viewer"`
	}
}

type memberRemoveInput struct {
	Org    string `path:"org"`
	UserID string `path:"userId"`
}

type adminDeactivateInput struct {
	UserID string `path:"userId"`
}

// registerMemberRoutes wires org-scoped member and invite management:
// listing members, inviting, changing a member's role and removing a
// member. All four go through requireOrg and so are mounted on the
// bearer-enabled *huma.Group in api.go, alongside the org-scoped
// organization and token routes.
//
// The three that change who belongs to the organization also require an
// interactive session (requireInteractiveSession), the rule token creation
// already follows (backlog 7.31). A membership is a credential as much as
// a token is: a bearer token that could invite an address of its holder's
// minted an admin membership its own revocation never touched. Listing
// stays open to a token with members.manage.
func registerMemberRoutes(hapi huma.API, deps Deps) {
	huma.Get(hapi, "/api/v1/orgs/{org}/members", func(ctx context.Context, in *memberListInput) (*memberListOutput, error) {
		scope, err := requireOrg(ctx, deps, in.Org, tenancy.PermMembersManage)
		if err != nil {
			return nil, err
		}
		members, err := deps.Tenancy.ListMembers(ctx, scope.OrgID)
		if err != nil {
			return nil, mapTenancyErr(ctx, err)
		}
		out := &memberListOutput{}
		out.Body.Members = make([]memberDTO, len(members))
		for i, m := range members {
			out.Body.Members[i] = memberDTO{
				UserID: m.UserID.String(), Email: m.Email, DisplayName: m.DisplayName,
				Role: string(m.Role), DisabledAt: m.DisabledAt, CreatedAt: m.CreatedAt,
				ExtraPermissions: toExtraPermissions(m.ExtraPermissions),
			}
		}
		return out, nil
	})

	huma.Post(hapi, "/api/v1/orgs/{org}/invites", func(ctx context.Context, in *inviteCreateInput) (*inviteCreateOutput, error) {
		if _, err := requireInteractiveSession(ctx); err != nil {
			return nil, err
		}
		scope, err := requireOrg(ctx, deps, in.Org, tenancy.PermMembersManage)
		if err != nil {
			return nil, err
		}
		inv, err := deps.Tenancy.Invite(ctx, scope.OrgID, scope.UserID, in.Body.Email, tenancy.Role(in.Body.Role))
		if err != nil {
			return nil, mapTenancyErr(ctx, err)
		}
		setAuditObject(ctx, inv.ID.String(), "invited "+inv.Email+" as "+string(inv.Role))
		out := &inviteCreateOutput{}
		out.Body.Email, out.Body.Role, out.Body.ExpiresAt = inv.Email, string(inv.Role), inv.ExpiresAt
		out.Body.MailSent, out.Body.AcceptURL = inv.Mailed, inv.AcceptURL
		return out, nil
	}, func(o *huma.Operation) { o.DefaultStatus = http.StatusCreated }, withAudit("createInvite", "invite"))

	huma.Patch(hapi, "/api/v1/orgs/{org}/members/{userId}", func(ctx context.Context, in *memberRoleInput) (*okOutput, error) {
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
		dropped, err := deps.Tenancy.ChangeRole(ctx, scope.OrgID, scope.Role, scope.UserID, target, tenancy.Role(in.Body.Role))
		if err != nil {
			return nil, mapTenancyErr(ctx, err)
		}
		summary := "changed member role to " + in.Body.Role
		if len(dropped) > 0 {
			// The new role holds these extras, so they were dropped (R13).
			summary += "; dropped extra permissions " + strings.Join(permNames(dropped), ", ") + " (included in the role)"
			setAuditMeta(ctx, "dropped_extra_permissions", permNames(dropped))
		}
		setAuditObject(ctx, target.String(), summary)
		return &okOutput{}, nil
	}, withAudit("changeMemberRole", "member"))

	huma.Delete(hapi, "/api/v1/orgs/{org}/members/{userId}", func(ctx context.Context, in *memberRemoveInput) (*okOutput, error) {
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
		if err := deps.Tenancy.RemoveMember(ctx, scope.OrgID, scope.Role, scope.UserID, target); err != nil {
			return nil, mapTenancyErr(ctx, err)
		}
		setAuditObject(ctx, target.String(), "removed member")
		return &okOutput{}, nil
	}, withAudit("removeMember", "member"))

	registerMemberExtrasRoute(hapi, deps)
}

// registerInviteAcceptRoute wires POST /invites/accept: the one route in
// this file that takes no org in its path and needs no principal at all —
// it is how an invitee (who may not have an account yet) redeems the
// invitation link they were e-mailed. It is registered on the root API in
// api.go, not the bearer-enabled group: an invite token is not a bearer
// credential, and this route must stay reachable with no Authorization
// header and no session cookie.
//
// It mutates membership state (AddMembership, possibly CreateUser too) and
// is audited like every other membership route — Task 11 fix round 1,
// Finding 3: the original report never mentioned this route at all, and
// unlike the instance-admin deactivate route (Finding 1) it has a real
// organization available (AcceptInvite already returns it), so nothing
// blocks recording it here the same way.
//
// An invitation for an address that already has an account with its own
// password can only be accepted from that account's own interactive,
// MFA-complete session (inviteAcceptor); anonymously it answers 409
// (tenancy.ErrSignInRequired) and the SPA asks the invitee to sign in and
// open the link again. A session that must change its password first is
// told so instead (acceptInviteErr). Before backlog 7.10 the token alone
// added the membership, so whoever first redeemed an address's invitation
// — on an instance without outgoing mail the inviting administrator holds
// the link — decided that address's later memberships too.
//
// Whether acceptance also opens a session depends on which of
// tenancy.Service.AcceptInvite's two cases just happened, per the fix that
// replaced this route's original behaviour of never opening one at all
// (task-15b-report.md's "Product bug #2", reported but deliberately left
// unfixed by that round): the invite token is a single-use credential for
// a *new* account, so when accepting it just gave the address its first
// password, the response opens a session — not MFA-complete, exactly like
// Login treats an account with no second factor enrolled yet (see
// auth.Service.Login): it can reach only the enrolment routes until it
// enrols one — and the SPA continues straight to second-factor enrolment. When the address already belonged to an account with its own
// password, accepting only adds the membership; that account's holder
// still has to sign in with their own credentials and second factor, so an
// intercepted invitation for an existing address gains its holder nothing.
// This keeps tenancy from depending on auth: the decision (newAccount) is
// tenancy's to report, but only this handler — which already has both
// deps.Tenancy and deps.Sessions — ever calls Sessions.Create.
func registerInviteAcceptRoute(hapi huma.API, deps Deps) {
	huma.Post(hapi, "/api/v1/invites/accept", func(ctx context.Context, in *inviteAcceptInput) (*inviteAcceptOutput, error) {
		uid, orgID, newAccount, err := deps.Tenancy.AcceptInvite(ctx, inviteAcceptor(ctx), in.Body.Token, in.Body.DisplayName, in.Body.Password)
		if err != nil {
			return nil, acceptInviteErr(ctx, err)
		}
		// This route never calls requireOrg (there is no principal to
		// authorize in the first place — it's how an invitee proves
		// identity), so it fills the carrier itself, like org creation
		// does; see setAuditScopeAs's own doc comment for why it names
		// ActorKindUser explicitly instead of deriving it from ctx.
		setAuditScopeAs(ctx, &orgID, uid, audit.ActorKindUser)
		setAuditObject(ctx, uid.String(), "accepted invite and joined the organization")
		out := &inviteAcceptOutput{}
		out.Body.UserID, out.Body.OrgID = uid.String(), orgID.String()
		if newAccount {
			// Not MFA-complete: the new account has no second factor yet,
			// so this session can reach only the enrolment routes until it
			// enrols one (requireEnrolmentSession), exactly like a password
			// login to a factor-less account. With the second factor
			// optional (PULSIX_MFA_OPTIONAL) it is complete and
			// password-only, as that login is — but only for an account
			// that has no factor (passwordIsTheFactor): an existing account
			// that had no password yet may well have a passkey, and must
			// verify it.
			passwordOnly, err := passwordIsTheFactor(ctx, deps, uid)
			if err != nil {
				return nil, mapAuthErr(ctx, err)
			}
			var (
				sid    uuid.UUID
				cookie string
			)
			if passwordOnly {
				sid, cookie, err = deps.Sessions.CreatePasswordOnly(ctx, uid)
			} else {
				sid, cookie, err = deps.Sessions.Create(ctx, uid, false)
			}
			if err != nil {
				return nil, mapAuthErr(ctx, fmt.Errorf("open session for accepted invite: %w", err))
			}
			if passwordOnly {
				recordSignInWithoutSecondFactor(ctx, deps, uid, sid)
			}
			c := sessionCookie(cookie, deps.Secure)
			out.SetCookie = &c
			out.Body.SignedIn = true
		}
		return out, nil
		// Backlog 1.20: accept mutates membership state (and can create the
		// account itself) on the strength of the invite token alone, so it
		// is rate limited per client address like the other public auth
		// endpoints.
	}, withAuthRateLimit(deps), withAudit("acceptInvite", "member"))
}

// inviteAcceptor is the account on whose behalf an invitation is being
// accepted: the caller's own user when it holds an MFA-complete browser
// session, uuid.Nil otherwise. A bearer token never counts — joining an
// organization is an account-level act, like the credential routes that
// requireInteractiveSession guards — and a half-signed-in session (second
// factor still due) does not either, nor does a session whose account must
// change its password first (refuseUntilPasswordChanged), nor does a
// locked one (refuseWhileLocked).
func inviteAcceptor(ctx context.Context) uuid.UUID {
	p, ok := auth.FromContext(ctx)
	if !ok || !p.MFAComplete || p.TokenID != nil || refuseWhileLocked(p) != nil || refuseUntilPasswordChanged(p) != nil {
		return uuid.Nil
	}
	return p.UserID
}

// acceptInviteErr maps an AcceptInvite failure. A tenancy.ErrSignInRequired
// for a caller that is signed in — an MFA-complete cookie session whose
// account must change its password first, which inviteAcceptor does not
// count — answers what every other route tells that session: 403
// password_change_required, which sends the SPA to the change page. The 409
// would ask it to sign in, which it already is (backlog 7.82).
//
// That session also gets the 403 when the invitation is addressed to another
// existing account, and in the race where the address's account appeared
// after the first check and the invitation was already used up: both fail
// closed, because no membership is added and the session has to change its
// password before it can do anything else anyway.
func acceptInviteErr(ctx context.Context, err error) error {
	if errors.Is(err, tenancy.ErrSignInRequired) {
		if p, ok := auth.FromContext(ctx); ok && p.MFAComplete {
			if refusal := refuseWhileLocked(p); refusal != nil {
				return refusal
			}
			if refusal := refuseUntilPasswordChanged(p); refusal != nil {
				return refusal
			}
		}
	}
	return mapTenancyErr(ctx, err)
}

// registerAdminRoutes wires deactivating a user, the first instance-level
// (not org-scoped) account action; the others are in registerAdminUserRoutes
// (admin_user_handlers.go) and share its gate. It is registered on the root
// API, not the bearer-enabled group — see requireInstanceAdmin's doc
// comment for why a bearer token must never reach it.
//
// Like the other account actions (backlog 7.74) it needs a fresh second
// factor, refuses the admin's own account (409 not_on_own_account) and
// tells the person by mail, reporting how that went (notice). Deactivation
// itself stays tenancy's; the notice is accounts', sent only once
// deactivation succeeded and only when the account was in use right before
// (otherwise skipped).
//
// Audited with no organization (Task 11 fix round 1, Finding 1): the
// original report left this route unwired entirely, reasoning there was no
// org to scope the event to. audit_events.org_id is nullable precisely for
// this case, and the carrier can now express it (see auditCarrier's own
// doc comment) — disabling an account is exactly the kind of high-value
// forensic action Finding 1 says must not go unrecorded.
func registerAdminRoutes(hapi huma.API, deps Deps) {
	huma.Post(hapi, "/api/v1/admin/users/{userId}/deactivate", func(ctx context.Context, in *adminDeactivateInput) (*noticeOutput, error) {
		p, target, err := adminAction(ctx, deps, in.UserID)
		if err != nil {
			return nil, err
		}
		wasActive, err := deps.Tenancy.DeactivateUser(ctx, p.InstanceAdmin, p.UserID, target)
		if err != nil {
			return nil, mapTenancyErr(ctx, err)
		}
		// No requireOrg here — there is no organization to resolve one
		// from — so the carrier's scope is filled in directly, with a nil
		// org and the administrator (not the deactivated user) as the
		// actor; target is the object being acted on.
		auditAdminAction(ctx, p.UserID, target, "deactivated user account")
		out := &noticeOutput{}
		out.Body.Notice = string(deps.Accounts.NotifyDeactivated(ctx, target, wasActive))
		return out, nil
	}, withAudit("deactivateUser", "user"))
}
