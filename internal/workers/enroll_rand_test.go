package workers_test

import (
	"bytes"
	"io"
	"strings"
	"testing"

	"github.com/noixdev/pulsix/internal/hosts"
	"github.com/noixdev/pulsix/internal/workers"
)

// TestCreateEnrollmentDrawsItsSecretFromTheInjectedEntropy: the secret
// comes from WithRand's reader, so a reader that runs dry refuses the
// enrollment instead of issuing a weak token, and nothing is stored.
func TestCreateEnrollmentDrawsItsSecretFromTheInjectedEntropy(t *testing.T) {
	w := newEnrollWorld(t)
	for name, tc := range map[string]struct {
		rnd  io.Reader
		want string
	}{
		"no entropy at all":       {bytes.NewReader(nil), "draw enrollment secret"},
		"entropy for secret only": {bytes.NewReader(bytes.Repeat([]byte{1}, 32)), "EOF"},
	} {
		t.Run(name, func(t *testing.T) {
			svc := workers.NewService(w.store, workers.WithSigner(w.ca),
				workers.WithZones(fakeZones{zones: []hosts.Zone{{ID: w.zone, OrgID: w.org, Slug: "default"}}}),
				workers.WithRand(tc.rnd))
			_, token, err := svc.CreateEnrollment(ctx, w.org, &w.actor, w.zone, "fra-9")
			if err == nil || !strings.Contains(err.Error(), tc.want) || token != "" {
				t.Fatalf("CreateEnrollment() = token %q, %v; want no token and an error containing %q", token, err, tc.want)
			}
			if list, err := w.store.ListEnrollments(ctx, w.org, w.now); err != nil || len(list) != 0 {
				t.Fatalf("enrollments = %+v, %v; want none stored", list, err)
			}
		})
	}
}
