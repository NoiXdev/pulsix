package jobs

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/hosts"
)

func TestDecodeCursorRefusesMalformedCursors(t *testing.T) {
	at := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	id := uuid.Must(uuid.NewV7())
	enc := func(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }
	for name, cursor := range map[string]string{
		"not base64":      "!!",
		"no separator":    enc(at.Format(time.RFC3339Nano)),
		"not a timestamp": enc("yesterday|" + id.String()),
		"not an id":       enc(at.Format(time.RFC3339Nano) + "|job-7"),
	} {
		if _, _, err := DecodeCursor(cursor); !errors.Is(err, ErrInvalidCursor) {
			t.Errorf("%s: DecodeCursor = %v, want ErrInvalidCursor", name, err)
		}
	}
	gotAt, gotID, err := DecodeCursor(enc(at.Format(time.RFC3339Nano) + "|" + id.String()))
	if err != nil || !gotAt.Equal(at) || gotID != id {
		t.Fatalf("DecodeCursor = %v, %v, %v", gotAt, gotID, err)
	}
}

// TestFailedHostIDsIgnoresWhatIsNotAHostList: a retry targets only the
// job's own hosts named as strings in a list; any other shape a worker
// reports is skipped, never widening the retry.
func TestFailedHostIDsIgnoresWhatIsNotAHostList(t *testing.T) {
	a, b, stranger := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	stats := map[string]any{
		StatsFailedHosts:      "not a list",
		StatsUnreachableHosts: []any{42, b.String(), "web1", stranger.String(), b.String(), a.String()},
	}
	if got := failedHostIDs(stats, []uuid.UUID{a, b}); !slices.Equal(got, []uuid.UUID{b, a}) {
		t.Fatalf("failedHostIDs = %v, want [%s %s]", got, b, a)
	}
}

// TestEnqueueHostJobSealFailureCreatesNothing: a kind payload that cannot
// be sealed fails the enqueue before any job row exists.
func TestEnqueueHostJobSealFailureCreatesNothing(t *testing.T) {
	org, zone, host := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	hs := guardHosts{byID: map[uuid.UUID]hosts.Host{host: {ID: host, OrgID: org, ZoneID: zone, Managed: true}}}
	store := newRotationOnlyStore()
	svc := NewService(store, noQueue{}, fakeTemplates{}, nil, hs, oneZone{zone}, &failingNthBox{n: 1}, time.Now, rand.Reader)
	_, err := svc.EnqueueHostJob(db.WithOrgScope(context.Background(), org), org, KindConnectionTest, []uuid.UUID{host},
		json.RawMessage(`{"note":"x"}`), TriggerManual, nil)
	if err == nil || !strings.Contains(err.Error(), "seal job payload: sealer down") {
		t.Fatalf("EnqueueHostJob = %v, want the seal failure", err)
	}
	if len(store.jobs) != 0 {
		t.Fatalf("jobs created = %d, want none", len(store.jobs))
	}
}

// TestDefaultZoneWithoutASourceIsErrNoZone: a service built without a
// zone source cannot place an organization-level job.
func TestDefaultZoneWithoutASourceIsErrNoZone(t *testing.T) {
	svc := &Service{store: newRotationOnlyStore(), queue: noQueue{}, box: fakeBox{}, now: time.Now, rand: rand.Reader}
	if _, err := svc.defaultZone(context.Background(), uuid.Must(uuid.NewV7())); !errors.Is(err, ErrNoZone) {
		t.Fatalf("defaultZone = %v, want ErrNoZone", err)
	}
}
