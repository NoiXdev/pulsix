package notify_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/notify"
)

// TestDeliverySQLStoreSurfacesDatabaseFailures: every queue write hands a
// database failure back to the dispatcher (which retries the row later)
// instead of reporting an outcome it never recorded.
func TestDeliverySQLStoreSurfacesDatabaseFailures(t *testing.T) {
	st := notify.NewDeliverySQLStore(testdb.Open(t))
	dead, cancel := context.WithCancel(context.Background())
	cancel()
	c := claimed(1, true, `{}`)

	tests := []struct {
		name string
		call func() error
	}{
		{"Claim", func() error { _, err := st.Claim(dead, time.Minute, 10); return err }},
		{"Complete", func() error { return st.Complete(dead, c, time.Now()) }},
		{"Retry", func() error { return st.Retry(dead, c, time.Minute, "500", nil) }},
		{"Fail", func() error { return st.Fail(dead, c, "500", nil) }},
		{"FailStuck", func() error { _, err := st.FailStuck(dead); return err }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := tt.call(); !errors.Is(err, context.Canceled) {
				t.Fatalf("error = %v, want one wrapping context.Canceled", err)
			}
		})
	}
}
