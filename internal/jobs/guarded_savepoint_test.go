package jobs

import (
	"context"
	"strings"
	"testing"
)

// TestGuardedSavepointNamesAPortThatSwallowedAFailedStatement (review M2):
// a port that answers success over a transaction it left aborted is the
// bug to chase in that port, so the error names the port and says so
// instead of only the guard's failed release; the transaction is
// recovered for the transition.
func TestGuardedSavepointNamesAPortThatSwallowedAFailedStatement(t *testing.T) {
	w := newGroupWorld(t, "guarded-savepoint-swallow")
	err := w.d.WithWriteTx(context.Background(), w.org, func(ctx context.Context) error {
		got := w.q.guardedSavepoint(ctx, "probe", "the probe port", func() error {
			_, _ = w.d.Exec(ctx, `SELECT 1/0`)
			return nil
		})
		if got == nil || !strings.Contains(got.Error(), "the probe port answered success over a swallowed failed statement") {
			t.Errorf("guardedSavepoint = %v, want it to name the port that swallowed a failed statement", got)
		}
		_, err := w.d.Exec(ctx, `SELECT 1`)
		return err
	})
	if err != nil {
		t.Fatalf("the transaction after the recovery = %v, want it usable", err)
	}
}
