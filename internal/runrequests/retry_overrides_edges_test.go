package runrequests_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/jobs"
	"github.com/noixdev/pulsix/internal/runrequests"
)

// refusingRetryValidator refuses the extra vars a retry repeats.
type refusingRetryValidator struct{ *fakeValidator }

func (refusingRetryValidator) RetryRunOverrides(context.Context, uuid.UUID, uuid.UUID, *runrequests.Overrides) (*jobs.RunOverrides, error) {
	return nil, fmt.Errorf("%w: extra var version: the template made it secret", runrequests.ErrInvalidInput)
}

// TestRetryOverridesRefusalsAndUnretryableJobs: a job the retry route will
// refuse anyway repeats nothing, and a request's extra vars that are no
// longer allowed refuse the retry naming the variable, never the value,
// and without the kept-values remedy.
func TestRetryOverridesRefusalsAndUnretryableJobs(t *testing.T) {
	ctx := context.Background()
	w := newWiring()
	w.val.err = runrequests.ErrInvalidInput
	if ov, err := w.svc.RetryOverrides(ctx, w.org, uuid.Must(uuid.NewV7())); ov != nil || err != nil {
		t.Fatalf("an unretryable job = %+v, %v; want nothing repeated and the retry's own refusal left to the route", ov, err)
	}

	w.val.err = nil
	g := uuid.Must(uuid.NewV7())
	w.val.group = g
	w.store.rows[g] = runrequests.Request{ID: g, OrgID: w.org, Kind: runrequests.KindRun, Status: runrequests.StatusApproved, RunGroupID: &g,
		Overrides: &runrequests.Overrides{ExtraVars: map[string]any{"version": "1.2-secret"}}}
	svc := runrequests.NewService(w.store, w.pics, w.enq, refusingRetryValidator{w.val}, w.syncs, w.auto,
		func() time.Time { return w.now }, func() uuid.UUID { return uuid.Must(uuid.NewV7()) })
	_, err := svc.RetryOverrides(ctx, w.org, uuid.Must(uuid.NewV7()))
	var refusal *runrequests.RetryVarsError
	if !errors.As(err, &refusal) || refusal.Kept || !errors.Is(err, runrequests.ErrInvalidInput) ||
		err.Error() != "the extra variables of the run this retries are no longer allowed: extra var version: the template made it secret" ||
		strings.Contains(err.Error(), "1.2-secret") {
		t.Fatalf("refusal = %v", err)
	}
}
