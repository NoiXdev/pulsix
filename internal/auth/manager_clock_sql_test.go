// A WebAuthn ceremony's expiry, a pending TOTP enrolment's start and an API
// token's last use are written from the manager's clock, so whatever
// compares them uses that clock too, never the database's now() (backlog
// 2.163). These tests skew the manager's clock against the real database.
package auth_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/auth"
	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/db/testdb"
)

func TestCeremonyExpiryFollowsTheManagerClock(t *testing.T) {
	d := testdb.Open(t)
	ctx := context.Background()
	store := auth.NewSQLPasskeyStore(gen.New(d.Pool()))
	put := func(t *testing.T, begun time.Time) uuid.UUID {
		t.Helper()
		id := uuid.Must(uuid.NewV7())
		if err := store.PutCeremony(ctx, id, "login", nil, []byte(`{}`), begun.Add(auth.CeremonyTTL)); err != nil {
			t.Fatal(err)
		}
		return id
	}

	// A manager ten minutes behind the database: its ceremony expired on
	// the database's clock before it was begun, and is live on its own.
	behind := time.Now().Add(-10 * time.Minute)
	if _, _, _, err := store.TakeCeremony(ctx, put(t, behind), behind.Add(time.Minute)); err != nil {
		t.Fatalf("TakeCeremony a minute after begin, manager behind: %v", err)
	}

	// A manager ten minutes ahead: past the ceremony's lifetime on its own
	// clock it is gone, although the database's clock has not reached it.
	ahead := time.Now().Add(10 * time.Minute)
	if _, _, _, err := store.TakeCeremony(ctx, put(t, ahead), ahead.Add(auth.CeremonyTTL)); !errors.Is(err, auth.ErrNotFound) {
		t.Fatalf("TakeCeremony a lifetime after begin, manager ahead: %v, want ErrNotFound", err)
	}
}

func TestPendingEnrolmentIsStampedByTheManagerClock(t *testing.T) {
	d := testdb.Open(t)
	ctx := context.Background()
	q := gen.New(d.Pool())
	store := auth.NewSQLTOTPStore(d)
	uid := newClockUser(t, q)
	pendingSince := func(t *testing.T) time.Time {
		t.Helper()
		var at time.Time
		if err := d.Pool().QueryRow(ctx, `SELECT pending_created_at FROM totp_secrets WHERE user_id = $1`, uid).Scan(&at); err != nil {
			t.Fatal(err)
		}
		return at
	}
	// The first enrolment inserts the row, a second one updates it; both
	// stamp the manager's time, here two hours behind the database's.
	for _, at := range []time.Time{time.Now().Add(-2 * time.Hour), time.Now().Add(-time.Hour)} {
		at = at.Truncate(time.Microsecond)
		if err := store.UpsertTOTPSecret(ctx, uid, []byte("sealed"), at); err != nil {
			t.Fatal(err)
		}
		if got := pendingSince(t); !got.Equal(at) {
			t.Fatalf("pending_created_at = %v, want the manager's %v", got, at)
		}
	}
}

func TestTouchLastUsedThrottlesOnTheWrittenTime(t *testing.T) {
	d := testdb.Open(t)
	ctx := context.Background()
	q := gen.New(d.Pool())
	uid := seedUser(t, q, "skewed-touch@example.test")
	org := seedOrg(t, q, "skewed-touch-org")
	store := auth.NewSQLTokenStore(d)
	tok := auth.Token{ID: uuid.Must(uuid.NewV7()), UserID: uid, OrgID: org, Name: "ci", Role: "viewer"}
	hash := hashOf("skewed-touch")
	if err := store.Insert(ctx, tok, hash); err != nil {
		t.Fatal(err)
	}
	lastUsed := func(t *testing.T) time.Time {
		t.Helper()
		got, _, err := store.GetByHash(ctx, hash, time.Now())
		if err != nil || got.LastUsedAt == nil {
			t.Fatalf("GetByHash = %+v, %v", got, err)
		}
		return *got.LastUsedAt
	}

	// A manager ten minutes ahead of the database: two minutes after its
	// first touch on its own clock, the throttle's minute has passed.
	first := time.Now().Add(10 * time.Minute).Truncate(time.Microsecond)
	if err := store.TouchLastUsed(ctx, tok.ID, first); err != nil {
		t.Fatal(err)
	}
	if err := store.TouchLastUsed(ctx, tok.ID, first.Add(30*time.Second)); err != nil {
		t.Fatal(err)
	}
	if got := lastUsed(t); !got.Equal(first) {
		t.Fatalf("last_used_at after a touch inside the minute = %v, want %v", got, first)
	}
	second := first.Add(2 * time.Minute)
	if err := store.TouchLastUsed(ctx, tok.ID, second); err != nil {
		t.Fatal(err)
	}
	if got := lastUsed(t); !got.Equal(second) {
		t.Fatalf("last_used_at after a touch past the minute = %v, want %v", got, second)
	}
}
