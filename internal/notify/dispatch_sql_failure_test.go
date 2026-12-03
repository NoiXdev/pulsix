package notify_test

import (
	"context"
	"errors"
	"strings"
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
		want string // the store's own wrap prefix; "" where it returns the driver's error as is
		call func() error
	}{
		{"Claim", "claim notification deliveries: ", func() error { _, err := st.Claim(dead, time.Minute, 10); return err }},
		{"Complete", "complete notification delivery: ", func() error { return st.Complete(dead, c, time.Now()) }},
		{"Retry", "retry notification delivery: ", func() error { return st.Retry(dead, c, time.Minute, "500", nil) }},
		{"Fail", "fail notification delivery: ", func() error { return st.Fail(dead, c, "500", nil) }},
		{"FailStuck", "fail stuck notification deliveries: ", func() error { _, err := st.FailStuck(dead); return err }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.call()
			if !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), tt.want) {
				t.Fatalf("error = %v, want one wrapping context.Canceled behind %q", err, tt.want)
			}
		})
	}
}
