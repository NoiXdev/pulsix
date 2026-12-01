package api

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/auth"
	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/personaltokens"
	"github.com/noixdev/pulsix/internal/tenancy"
)

// TestExtrasApply pins owner decision 5 of the rollout spec as widened by
// backlog 2.152: a member's extra permissions ride on their signed-in
// session and their personal tokens, API or assistant, never on an
// organization token of either kind; and a personal token's cap keeps
// narrowing (ruling R12): capped below the member's own role, it carries no
// extras.
func TestExtrasApply(t *testing.T) {
	api, personal := auth.TokenScope{Kind: auth.TokenKindAPI}, auth.TokenScope{Kind: auth.TokenKindAPI, Personal: true}
	tokenID := uuid.Must(uuid.NewV7())
	cases := []struct {
		name      string
		tokenID   *uuid.UUID
		ts        auth.TokenScope
		hasToken  bool
		member    tenancy.Role
		effective tenancy.Role
		want      bool
	}{
		{"session", nil, auth.TokenScope{}, false, tenancy.RoleViewer, tenancy.RoleViewer, true},
		{"organization api token", &tokenID, api, true, tenancy.RoleViewer, tenancy.RoleViewer, false},
		{"organization assistant token", &tokenID, auth.TokenScope{Kind: auth.TokenKindAssistant}, true, tenancy.RoleViewer, tenancy.RoleViewer, false},
		{"personal api token at the member's role", &tokenID, personal, true, tenancy.RoleViewer, tenancy.RoleViewer, true},
		{"personal api token capped above the role", &tokenID, personal, true, tenancy.RoleOperator, tenancy.RoleOperator, true},
		{"personal api token capped below the role", &tokenID, personal, true, tenancy.RoleOperator, tenancy.RoleViewer, false},
		{"personal api token of an owner capped at admin", &tokenID, personal, true, tenancy.RoleOwner, tenancy.RoleAdmin, false},
		{"personal api token with an unknown cap", &tokenID, personal, true, tenancy.RoleViewer, tenancy.Role("bogus"), false},
		{"personal assistant token", &tokenID, auth.TokenScope{Kind: auth.TokenKindAssistant, Personal: true}, true, tenancy.RoleViewer, tenancy.RoleViewer, true},
		{"personal assistant token capped below the role", &tokenID, auth.TokenScope{Kind: auth.TokenKindAssistant, Personal: true}, true, tenancy.RoleOperator, tenancy.RoleViewer, false},
		{"personal token of unknown kind", &tokenID, auth.TokenScope{Kind: "future", Personal: true}, true, tenancy.RoleViewer, tenancy.RoleViewer, false},
		// A principal with a token id but no token scope is a wiring bug:
		// it never counts as a session (review finding 5).
		{"token id without a token scope", &tokenID, auth.TokenScope{}, false, tenancy.RoleViewer, tenancy.RoleViewer, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := extrasApply(c.tokenID, c.ts, c.hasToken, c.member, c.effective); got != c.want {
				t.Fatalf("extrasApply = %v, want %v", got, c.want)
			}
		})
	}
}

// extrasWorld is an organization with a viewer who holds devices.approve as
// an extra, a viewer who does not, and the services requireOrg consults,
// all on the test database.
type extrasWorld struct {
	deps   Deps
	tokens *auth.Tokens
	pts    *personaltokens.SQLStore
	org    tenancy.Org
	// other is a second organization where holder is a viewer without
	// the extra.
	other  tenancy.Org
	holder uuid.UUID
	plain  uuid.UUID
	// operator holds devices.approve by role and as a stored extra (planted
	// past R13, standing in for an extra above operator), so a personal
	// token capped below operator shows whether the cap narrows.
	operator uuid.UUID
}

func newExtrasWorld(t *testing.T) extrasWorld {
	t.Helper()
	d := testdb.Open(t)
	ctx := context.Background()
	q := gen.New(d.Pool())
	user := func(email string) uuid.UUID {
		id := uuid.Must(uuid.NewV7())
		if _, err := q.CreateUser(ctx, gen.CreateUserParams{ID: id, Email: email, DisplayName: email}); err != nil {
			t.Fatal(err)
		}
		return id
	}
	ten := tenancy.NewService(tenancy.NewSQLStore(d), nil, "http://localhost", time.Now)
	owner := user("owner@example.test")
	org, err := ten.CreateOrg(ctx, owner, "acme", "Acme")
	if err != nil {
		t.Fatal(err)
	}
	w := extrasWorld{org: org, holder: user("holder@example.test"), plain: user("plain@example.test")}
	st := tenancy.NewSQLStore(d)
	for _, u := range []uuid.UUID{w.holder, w.plain} {
		if err := st.AddMembership(ctx, org.ID, u, tenancy.RoleViewer); err != nil {
			t.Fatal(err)
		}
	}
	w.operator = user("operator@example.test")
	if err := st.AddMembership(ctx, org.ID, w.operator, tenancy.RoleOperator); err != nil {
		t.Fatal(err)
	}
	if _, err := ten.SetExtraPermissions(db.WithOrgScope(ctx, org.ID), org.ID, tenancy.RoleOwner, w.holder, []tenancy.Permission{tenancy.PermDevicesApprove}); err != nil {
		t.Fatal(err)
	}
	// Planted through the store: since R13 the service refuses an extra the
	// role holds. The row stands in for a future extra above operator.
	if _, _, err := st.ReplaceExtraPermissions(db.WithOrgScope(ctx, org.ID), org.ID, w.operator, []tenancy.Permission{tenancy.PermDevicesApprove}); err != nil {
		t.Fatal(err)
	}
	if w.other, err = ten.CreateOrg(ctx, owner, "globex", "Globex"); err != nil {
		t.Fatal(err)
	}
	if err := st.AddMembership(ctx, w.other.ID, w.holder, tenancy.RoleViewer); err != nil {
		t.Fatal(err)
	}
	w.tokens = auth.NewTokens(auth.NewSQLTokenStore(d), time.Now)
	w.pts = personaltokens.NewSQLStore(d)
	w.deps = Deps{Tenancy: ten, Tokens: w.tokens, PersonalTokens: personaltokens.NewService(w.pts, ten, time.Now), Assistant: assistantOn{}}
	return w
}

// orgToken mints an organization token of user, capped at admin so the
// cap never decides; areas make it an assistant token.
func (w extrasWorld) orgToken(t *testing.T, user uuid.UUID, areas ...string) string {
	t.Helper()
	tok := auth.NewToken{Name: "ci", Role: string(tenancy.RoleAdmin), Kind: auth.TokenKindAPI}
	if len(areas) > 0 {
		tok.Kind, tok.Areas = auth.TokenKindAssistant, areas
	}
	plain, _, err := w.tokens.CreateWith(context.Background(), user, w.org.ID, tok)
	if err != nil {
		t.Fatal(err)
	}
	return plain
}

// personalToken mints a personal token of user granted for the
// organization at viewer; areas make it an assistant token.
func (w extrasWorld) personalToken(t *testing.T, user uuid.UUID, areas ...string) string {
	t.Helper()
	return w.personalTokenAt(t, user, tenancy.RoleViewer, areas...)
}

// personalTokenAt is personalToken with the grant's cap.
func (w extrasWorld) personalTokenAt(t *testing.T, user uuid.UUID, limit tenancy.Role, areas ...string) string {
	t.Helper()
	plain, hash, err := auth.MintPersonalSecret()
	if err != nil {
		t.Fatal(err)
	}
	tok := auth.PersonalToken{ID: uuid.Must(uuid.NewV7()), UserID: user, Name: "laptop", Kind: auth.TokenKindAPI, CreatedAt: time.Now()}
	if len(areas) > 0 {
		tok.Kind, tok.Areas = auth.TokenKindAssistant, areas
	}
	ctx := context.Background()
	if _, err := w.pts.InsertToken(ctx, tok, hash); err != nil {
		t.Fatal(err)
	}
	if err := w.pts.InsertGrant(ctx, tok.ID, user, w.org.ID, limit); err != nil {
		t.Fatal(err)
	}
	return plain
}

// personalTokenBoth mints a personal API token of user granted at viewer
// for both organizations.
func (w extrasWorld) personalTokenBoth(t *testing.T, user uuid.UUID) string {
	t.Helper()
	plain, hash, err := auth.MintPersonalSecret()
	if err != nil {
		t.Fatal(err)
	}
	tok := auth.PersonalToken{ID: uuid.Must(uuid.NewV7()), UserID: user, Name: "laptop", Kind: auth.TokenKindAPI, CreatedAt: time.Now()}
	ctx := context.Background()
	if _, err := w.pts.InsertToken(ctx, tok, hash); err != nil {
		t.Fatal(err)
	}
	for _, org := range []uuid.UUID{w.org.ID, w.other.ID} {
		if err := w.pts.InsertGrant(ctx, tok.ID, user, org, tenancy.RoleViewer); err != nil {
			t.Fatal(err)
		}
	}
	return plain
}

// ctxFor is the context requireOrg sees for a request of user with the
// given bearer credential (none: a signed-in session), resolved by the real
// bearer middleware and bound to the organization like orgScopeMiddleware.
func (w extrasWorld) ctxFor(t *testing.T, user uuid.UUID, bearer string) context.Context {
	t.Helper()
	return w.ctxIn(t, w.org, user, bearer)
}

// ctxIn is ctxFor for a request about org.
func (w extrasWorld) ctxIn(t *testing.T, org tenancy.Org, user uuid.UUID, bearer string) context.Context {
	t.Helper()
	ctx := auth.WithPrincipal(context.Background(), auth.Principal{UserID: user, MFAComplete: true})
	if bearer != "" {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.Header.Set("Authorization", "Bearer "+bearer)
		rec := httptest.NewRecorder()
		var got context.Context
		auth.BearerMiddleware(w.tokens)(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { got = r.Context() })).ServeHTTP(rec, req)
		if got == nil {
			t.Fatalf("bearer credential refused: %d %s", rec.Code, rec.Body)
		}
		ctx = got
	}
	// Every request is marked as the assistant endpoint's, and the switch
	// is on (extrasWorld.deps): an assistant token then gets past the
	// endpoint and switch checks, so its refusal comes from the
	// role-or-extra step itself (review finding 2). The mark means nothing
	// to any other credential.
	ctx = auth.WithAssistantEndpoint(db.WithOrgScope(ctx, org.ID))
	return context.WithValue(ctx, orgRouteKey{}, &orgRoute{slug: org.Slug, org: org})
}

// assistantOn is the organization's assistant switch, always on.
type assistantOn struct{ AssistantSettings }

func (assistantOn) Enabled(context.Context, uuid.UUID) (bool, error) { return true, nil }

// TestRequireOrgExtras: requireOrg honours role or extra, for the member's
// session and personal tokens only, and an extra opens exactly its own
// permission (spec 2026-11-28 agent rollout link, goal 1, owner decision 5;
// backlog 2.152 for personal assistant tokens, whose areas still decide).
func TestRequireOrgExtras(t *testing.T) {
	w := newExtrasWorld(t)
	const noArea = "the token's areas do not include devices.approve"
	cases := []struct {
		name   string
		user   uuid.UUID
		bearer func(t *testing.T) string
		perm   tenancy.Permission
		want   bool
		// detail is the refusal's own text; empty means the role-or-extra
		// step's "insufficient role".
		detail string
	}{
		{"session with the extra", w.holder, nil, tenancy.PermDevicesApprove, true, ""},
		{"session without the extra", w.plain, nil, tenancy.PermDevicesApprove, false, ""},
		{"extra does not open hosts.write", w.holder, nil, tenancy.PermHostsWrite, false, ""},
		{"extra does not open agents.write", w.holder, nil, tenancy.PermAgentsWrite, false, ""},
		{"role still opens hosts.read", w.holder, nil, tenancy.PermHostsRead, true, ""},
		{"org token", w.holder, func(t *testing.T) string { return w.orgToken(t, w.holder) }, tenancy.PermDevicesApprove, false, ""},
		{"assistant org token", w.holder, func(t *testing.T) string { return w.orgToken(t, w.holder, "inventory.read") }, tenancy.PermDevicesApprove, false, ""},
		{"personal token", w.holder, func(t *testing.T) string { return w.personalToken(t, w.holder) }, tenancy.PermDevicesApprove, true, ""},
		{"personal token without the extra", w.plain, func(t *testing.T) string { return w.personalToken(t, w.plain) }, tenancy.PermDevicesApprove, false, ""},
		{"operator's personal token capped at operator", w.operator, func(t *testing.T) string { return w.personalTokenAt(t, w.operator, tenancy.RoleOperator) }, tenancy.PermDevicesApprove, true, ""},
		{"operator's personal token capped below the role", w.operator, func(t *testing.T) string { return w.personalToken(t, w.operator) }, tenancy.PermDevicesApprove, false, ""},
		{"assistant org token with the devices area", w.holder, func(t *testing.T) string { return w.orgToken(t, w.holder, "devices.approve") }, tenancy.PermDevicesApprove, false, ""},
		{"personal assistant token without the area", w.holder, func(t *testing.T) string { return w.personalToken(t, w.holder, "inventory.read") }, tenancy.PermDevicesApprove, false, noArea},
		{"personal assistant token with the area", w.holder, func(t *testing.T) string { return w.personalToken(t, w.holder, "devices.approve") }, tenancy.PermDevicesApprove, true, ""},
		{"personal assistant token with the area, member without the extra", w.plain, func(t *testing.T) string { return w.personalToken(t, w.plain, "devices.approve") }, tenancy.PermDevicesApprove, false, ""},
		{"personal assistant token capped below the role", w.operator, func(t *testing.T) string { return w.personalToken(t, w.operator, "devices.approve") }, tenancy.PermDevicesApprove, false, ""},
		{"personal assistant token at the operator's role", w.operator, func(t *testing.T) string {
			return w.personalTokenAt(t, w.operator, tenancy.RoleOperator, "devices.approve")
		}, tenancy.PermDevicesApprove, true, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			bearer := ""
			if c.bearer != nil {
				bearer = c.bearer(t)
			}
			_, err := requireOrg(w.ctxFor(t, c.user, bearer), w.deps, w.org.Slug, c.perm)
			if c.want {
				if err != nil {
					t.Fatalf("requireOrg(%s) = %v, want allowed", c.perm, err)
				}
				return
			}
			// The refusal must be the role-or-extra step's own: a credential
			// that wrongly carried the extra would pass it and be refused
			// later (an assistant token by its areas), with another detail.
			detail := c.detail
			if detail == "" {
				detail = "insufficient role"
			}
			var se *huma.ErrorModel
			if !errors.As(err, &se) || se.Status != http.StatusForbidden || se.Detail != detail {
				t.Fatalf("requireOrg(%s) = %v, want 403 %s", c.perm, err, detail)
			}
		})
	}
}

// TestRequireOrgExtrasStayInTheirOrganization: holder's extra in one
// organization opens nothing in another where they are a viewer without it,
// neither for their session nor for a personal token granted for both
// (review finding 3).
func TestRequireOrgExtrasStayInTheirOrganization(t *testing.T) {
	w := newExtrasWorld(t)
	tok := w.personalTokenBoth(t, w.holder)
	for _, bearer := range []string{"", tok} {
		name := "session"
		if bearer != "" {
			name = "personal token"
		}
		t.Run(name, func(t *testing.T) {
			if _, err := requireOrg(w.ctxIn(t, w.org, w.holder, bearer), w.deps, w.org.Slug, tenancy.PermDevicesApprove); err != nil {
				t.Fatalf("in the organization of the extra: %v, want allowed", err)
			}
			_, err := requireOrg(w.ctxIn(t, w.other, w.holder, bearer), w.deps, w.other.Slug, tenancy.PermDevicesApprove)
			var se *huma.ErrorModel
			if !errors.As(err, &se) || se.Status != http.StatusForbidden {
				t.Fatalf("in the other organization: %v, want 403", err)
			}
		})
	}
}

// TestRequireOrgScopeSaysWhenAnExtraOpened: Scope.ViaExtra tells a handler
// that an extra, not the role, opened the route (review finding 7).
func TestRequireOrgScopeSaysWhenAnExtraOpened(t *testing.T) {
	w := newExtrasWorld(t)
	cases := []struct {
		name string
		user uuid.UUID
		perm tenancy.Permission
		want bool
	}{
		{"extra", w.holder, tenancy.PermDevicesApprove, true},
		{"role", w.holder, tenancy.PermHostsRead, false},
		{"role holds the grantable permission", w.operator, tenancy.PermDevicesApprove, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			scope, err := requireOrg(w.ctxFor(t, c.user, ""), w.deps, w.org.Slug, c.perm)
			if err != nil {
				t.Fatal(err)
			}
			if scope.ViaExtra != c.want {
				t.Fatalf("ViaExtra = %v, want %v", scope.ViaExtra, c.want)
			}
		})
	}
}

// TestRequireOrgCachesTheExtraPerRequest: a second check in the same
// request answers from the request's cache; the next request asks again.
func TestRequireOrgCachesTheExtraPerRequest(t *testing.T) {
	w := newExtrasWorld(t)
	ctx := w.ctxFor(t, w.holder, "")
	if _, err := requireOrg(ctx, w.deps, w.org.Slug, tenancy.PermDevicesApprove); err != nil {
		t.Fatal(err)
	}
	// Revoked behind the request's back: only a cached answer still opens.
	if _, err := w.deps.Tenancy.SetExtraPermissions(db.WithOrgScope(context.Background(), w.org.ID), w.org.ID, tenancy.RoleOwner, w.holder, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := requireOrg(ctx, w.deps, w.org.Slug, tenancy.PermDevicesApprove); err != nil {
		t.Fatalf("second check in the same request: %v, want the cached answer", err)
	}
	if _, err := requireOrg(w.ctxFor(t, w.holder, ""), w.deps, w.org.Slug, tenancy.PermDevicesApprove); err == nil {
		t.Fatal("a new request used another request's cached extra")
	}
}
