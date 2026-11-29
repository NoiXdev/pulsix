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

// TestExtrasApply pins owner decision 5 of the rollout spec: a member's
// extra permissions ride on their signed-in session and their personal API
// tokens, never on an organization token or any assistant token.
func TestExtrasApply(t *testing.T) {
	cases := []struct {
		name     string
		ts       auth.TokenScope
		hasToken bool
		want     bool
	}{
		{"session", auth.TokenScope{}, false, true},
		{"organization api token", auth.TokenScope{Kind: auth.TokenKindAPI}, true, false},
		{"organization assistant token", auth.TokenScope{Kind: auth.TokenKindAssistant}, true, false},
		{"personal api token", auth.TokenScope{Kind: auth.TokenKindAPI, Personal: true}, true, true},
		{"personal assistant token", auth.TokenScope{Kind: auth.TokenKindAssistant, Personal: true}, true, false},
		{"personal token of unknown kind", auth.TokenScope{Kind: "future", Personal: true}, true, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := extrasApply(c.ts, c.hasToken); got != c.want {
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
	holder uuid.UUID
	plain  uuid.UUID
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
	if _, err := ten.SetExtraPermissions(db.WithOrgScope(ctx, org.ID), org.ID, tenancy.RoleOwner, w.holder, []tenancy.Permission{tenancy.PermDevicesApprove}); err != nil {
		t.Fatal(err)
	}
	w.tokens = auth.NewTokens(auth.NewSQLTokenStore(d), time.Now)
	w.pts = personaltokens.NewSQLStore(d)
	w.deps = Deps{Tenancy: ten, Tokens: w.tokens, PersonalTokens: personaltokens.NewService(w.pts, ten, time.Now)}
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
	if err := w.pts.InsertGrant(ctx, tok.ID, user, w.org.ID, tenancy.RoleViewer); err != nil {
		t.Fatal(err)
	}
	return plain
}

// ctxFor is the context requireOrg sees for a request of user with the
// given bearer credential (none: a signed-in session), resolved by the real
// bearer middleware and bound to the organization like orgScopeMiddleware.
func (w extrasWorld) ctxFor(t *testing.T, user uuid.UUID, bearer string) context.Context {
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
	ctx = db.WithOrgScope(ctx, w.org.ID)
	return context.WithValue(ctx, orgRouteKey{}, &orgRoute{slug: w.org.Slug, org: w.org})
}

// TestRequireOrgExtras: requireOrg honours role or extra, for the member's
// session and personal API tokens only, and an extra opens exactly its own
// permission (spec 2026-11-28 agent rollout link, goal 1, owner decision 5).
func TestRequireOrgExtras(t *testing.T) {
	w := newExtrasWorld(t)
	cases := []struct {
		name   string
		user   uuid.UUID
		bearer func(t *testing.T) string
		perm   tenancy.Permission
		want   bool
	}{
		{"session with the extra", w.holder, nil, tenancy.PermDevicesApprove, true},
		{"session without the extra", w.plain, nil, tenancy.PermDevicesApprove, false},
		{"extra does not open hosts.write", w.holder, nil, tenancy.PermHostsWrite, false},
		{"extra does not open agents.write", w.holder, nil, tenancy.PermAgentsWrite, false},
		{"role still opens hosts.read", w.holder, nil, tenancy.PermHostsRead, true},
		{"org token", w.holder, func(t *testing.T) string { return w.orgToken(t, w.holder) }, tenancy.PermDevicesApprove, false},
		{"assistant org token", w.holder, func(t *testing.T) string { return w.orgToken(t, w.holder, "inventory.read") }, tenancy.PermDevicesApprove, false},
		{"personal token", w.holder, func(t *testing.T) string { return w.personalToken(t, w.holder) }, tenancy.PermDevicesApprove, true},
		{"personal token without the extra", w.plain, func(t *testing.T) string { return w.personalToken(t, w.plain) }, tenancy.PermDevicesApprove, false},
		{"personal assistant token", w.holder, func(t *testing.T) string { return w.personalToken(t, w.holder, "inventory.read") }, tenancy.PermDevicesApprove, false},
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
			var se huma.StatusError
			if !errors.As(err, &se) || se.GetStatus() != http.StatusForbidden {
				t.Fatalf("requireOrg(%s) = %v, want 403", c.perm, err)
			}
		})
	}
}
