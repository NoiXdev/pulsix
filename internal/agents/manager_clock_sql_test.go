package agents_test

import (
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/noixdev/pulsix/internal/agents"
	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/hosts"
)

// TestClaimFollowsTheManagerClock: an enrolment token's expiry is written
// from the manager's clock, so the claim's single-use guard judges it on
// that clock too, never the database's now() (backlog 2.165). A manager
// whose clock is behind the database's claims a token its own clock still
// calls live; one ahead refuses a token its own clock calls expired.
func TestClaimFollowsTheManagerClock(t *testing.T) {
	for _, tc := range []struct {
		name  string
		skew  time.Duration
		after time.Duration // the claim's time after the token's creation
		want  error
	}{
		{"manager behind, live on its clock", -2 * time.Hour, 59 * time.Minute, nil},
		{"manager ahead, expired on its clock", 2 * time.Hour, time.Hour, agents.ErrTokenInvalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, store, d, org, zone := newAgentWorld(t, "agent-claim-clock")
			now := time.Now().Add(tc.skew)
			svc := agents.NewService(store, agents.WithCA(pinnedCA{}), agents.WithClock(func() time.Time { return now }),
				agents.WithProvisioner(hostServiceProvisioner{svc: hosts.NewService(hosts.NewSQLStore(d), time.Now)}))
			tok, err := svc.CreateToken(db.WithOrgScope(ctx, org), org, agents.TokenInput{ZoneID: zone, NameHint: "web-1", MaxUses: 1, ExpiresAt: now.Add(time.Hour)})
			if err != nil {
				t.Fatal(err)
			}
			now = now.Add(tc.after)
			if _, err := svc.ClaimToken(ctx, org, tok, "web-1"); !errors.Is(err, tc.want) {
				t.Fatalf("claim = %v, want %v", err, tc.want)
			}
		})
	}
}

// TestClaimJudgesExpiryAfterTheLockWait: a claim that waited for the
// token's row lock is judged at the time it holds the lock, not the time
// it arrived, so a lock wait cannot carry it past the token's expiry
// (backlog 2.165 fix round 1). The test holds the row lock itself, moves
// the manager's clock to the expiry while the claim waits, then lets go.
func TestClaimJudgesExpiryAfterTheLockWait(t *testing.T) {
	_, store, d, org, zone := newAgentWorld(t, "agent-claim-lockwait")
	var mu sync.Mutex
	now := time.Now()
	clock := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	svc := agents.NewService(store, agents.WithCA(pinnedCA{}), agents.WithClock(clock),
		agents.WithProvisioner(hostServiceProvisioner{svc: hosts.NewService(hosts.NewSQLStore(d), time.Now)}))
	expires := now.Add(time.Hour)
	tok, err := svc.CreateToken(db.WithOrgScope(ctx, org), org, agents.TokenInput{ZoneID: zone, NameHint: "web-1", MaxUses: 1, ExpiresAt: expires})
	if err != nil {
		t.Fatal(err)
	}

	// The login role sees the other sessions' wait events, which the app
	// role cannot, and holds the lock.
	admin, err := pgx.Connect(ctx, testdb.URL(t))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = admin.Close(ctx) }()
	holder, err := pgx.Connect(ctx, testdb.URL(t))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = holder.Close(ctx) }()
	tx, err := holder.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `SELECT 1 FROM agent_enrollments WHERE id = $1 FOR UPDATE`, tok.ID); err != nil {
		t.Fatal(err)
	}
	claimed := make(chan error, 1)
	go func() { _, err := svc.ClaimToken(ctx, org, tok, "web-1"); claimed <- err }()
	waitForLockWait(t, admin)
	mu.Lock()
	now = expires
	mu.Unlock()
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-claimed; !errors.Is(err, agents.ErrTokenInvalid) {
		t.Fatalf("claim after the lock wait, at the expiry = %v, want ErrTokenInvalid", err)
	}
}

// waitForLockWait returns once a session of the test database waits for a
// lock.
func waitForLockWait(t *testing.T, admin *pgx.Conn) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for {
		var waiting int
		if err := admin.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting > 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("nothing waited for the lock")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
