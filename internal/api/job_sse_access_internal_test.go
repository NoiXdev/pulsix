// The job event stream's access re-check and frame writer: every way the
// re-check can end a running stream, and a frame that cannot be encoded or
// written.
package api

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/auth"
	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/tenancy"
)

// accessTokenStore answers the token re-check; any other method panics
// through the nil embedded interface.
type accessTokenStore struct {
	auth.TokenStore
	usable bool
	err    error
}

func (s accessTokenStore) Usable(context.Context, uuid.UUID, time.Time) (bool, error) {
	return s.usable, s.err
}

func (s accessTokenStore) PersonalUsable(context.Context, uuid.UUID, time.Time) (bool, error) {
	return false, nil
}

// accessMembershipStore answers the membership re-check.
type accessMembershipStore struct {
	tenancy.Store
	role tenancy.Role
	err  error
}

func (s accessMembershipStore) GetMembership(context.Context, uuid.UUID, uuid.UUID) (tenancy.Role, error) {
	return s.role, s.err
}

// TestStreamAccessHeld: the re-check ends the stream (errStreamAccessEnded)
// when the request has no caller or its token is no longer usable, and
// fails closed with the check named when the token, the session or the
// membership cannot be read.
func TestStreamAccessHeld(t *testing.T) {
	boom := errors.New("boom")
	org, user, token := uuid.New(), uuid.New(), uuid.New()
	tokenCtx := auth.WithPrincipal(context.Background(), auth.Principal{UserID: user, TokenID: &token})
	ended, cancel := context.WithCancel(auth.WithPrincipal(context.Background(), auth.Principal{UserID: user, SessionID: uuid.New()}))
	cancel()
	sessions := auth.NewSessions(gen.New(testdb.Open(t).Pool()), time.Now)
	members := func(role tenancy.Role, err error) *tenancy.Service {
		return tenancy.NewService(accessMembershipStore{role: role, err: err}, nil, "", time.Now)
	}
	for _, tc := range []struct {
		name      string
		ctx       context.Context
		deps      Deps
		wantEnded bool
		wantErr   error
		wantMsg   string
	}{
		{name: "no caller", ctx: context.Background(), wantEnded: true, wantMsg: "access ended"},
		{name: "token check fails", ctx: tokenCtx, deps: Deps{Tokens: auth.NewTokens(accessTokenStore{err: boom}, time.Now)},
			wantErr: boom, wantMsg: "check token: boom"},
		{name: "token revoked", ctx: tokenCtx, deps: Deps{Tokens: auth.NewTokens(accessTokenStore{}, time.Now)},
			wantEnded: true, wantMsg: "access ended: token no longer usable"},
		{name: "membership check fails", ctx: tokenCtx,
			deps:    Deps{Tokens: auth.NewTokens(accessTokenStore{usable: true}, time.Now), Tenancy: members("", boom)},
			wantErr: boom, wantMsg: "check membership: boom"},
		{name: "still a member", ctx: tokenCtx,
			deps: Deps{Tokens: auth.NewTokens(accessTokenStore{usable: true}, time.Now), Tenancy: members(tenancy.RoleViewer, nil)}},
		{name: "session check fails", ctx: ended, deps: Deps{Sessions: sessions},
			wantErr: context.Canceled, wantMsg: "check session: "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := streamAccessHeld(tc.ctx, tc.deps, org)
			if tc.wantMsg == "" {
				if err != nil {
					t.Fatalf("err = %v, want access held", err)
				}
				return
			}
			if err == nil || !strings.HasPrefix(err.Error(), tc.wantMsg) {
				t.Fatalf("err = %v, want prefix %q", err, tc.wantMsg)
			}
			if errors.Is(err, errStreamAccessEnded) != tc.wantEnded {
				t.Errorf("err = %v, access ended %v, want %v", err, !tc.wantEnded, tc.wantEnded)
			}
			if tc.wantErr != nil && !errors.Is(err, tc.wantErr) {
				t.Errorf("err = %v, want %v wrapped", err, tc.wantErr)
			}
		})
	}
}

type brokenPipe struct{}

func (brokenPipe) Write([]byte) (int, error) { return 0, errors.New("broken pipe") }

// TestWriteSSEFrameFailures: a frame whose data does not encode is skipped
// rather than half written, and a write to a gone client is reported so
// the stream stops; both name the frame's event.
func TestWriteSSEFrameFailures(t *testing.T) {
	var sb strings.Builder
	if err := writeSSEFrame(&sb, "log", map[string]any{"bad": make(chan int)}); err == nil || !strings.HasPrefix(err.Error(), "encode log frame: ") {
		t.Fatalf("unencodable frame: %v", err)
	}
	if sb.Len() != 0 {
		t.Fatalf("an unencodable frame wrote %q", sb.String())
	}
	if err := writeSSEFrame(brokenPipe{}, "status", map[string]any{"status": "running"}); err == nil ||
		!strings.HasPrefix(err.Error(), "write status frame: broken pipe") {
		t.Fatalf("write to a gone client: %v", err)
	}
}
