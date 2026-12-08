package jobs

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/noixdev/pulsix/internal/credentials"
)

// TestIsStoreFailure: a database failure a later claim may not meet again
// (a timeout, a lost or refused connection, a failover, a deadlock) is a
// store failure, wrapped or not; a payload that cannot be built, a missing
// row and a permanent database refusal are not.
func TestIsStoreFailure(t *testing.T) {
	wrap := func(err error) error { return fmt.Errorf("render snapshot: %w", fmt.Errorf("read hosts: %w", err)) }
	for name, tc := range map[string]struct {
		err  error
		want bool
	}{
		"a statement timeout":           {wrap(context.DeadlineExceeded), true},
		"a cancelled statement":         {wrap(context.Canceled), true},
		"a closed connection":           {wrap(pgconn.ErrConnClosed), true},
		"a refused connection":          {wrap(&pgconn.ConnectError{}), true},
		"a network error":               {wrap(&net.OpError{Op: "read", Err: errors.New("connection reset by peer")}), true},
		"a connection cut mid-message":  {wrap(driverError{io.ErrUnexpectedEOF}), true},
		"a connection closed by server": {wrap(driverError{io.EOF}), true},
		"a truncated JSON document":     {wrap(io.ErrUnexpectedEOF), false},
		"an empty JSON document":        {wrap(io.EOF), false},
		"a server shutting down":        {wrap(&pgconn.PgError{Code: "57P01"}), true},
		"a broken connection":           {wrap(&pgconn.PgError{Code: "08006"}), true},
		"a deadlock":                    {wrap(&pgconn.PgError{Code: "40P01"}), true},
		"a serialization failure":       {wrap(&pgconn.PgError{Code: "40001"}), true},
		"too many connections":          {wrap(&pgconn.PgError{Code: "53300"}), true},
		"an I/O error":                  {wrap(&pgconn.PgError{Code: "58030"}), true},
		"a constraint":                  {wrap(&pgconn.PgError{Code: "23505"}), false},
		"a permission":                  {wrap(&pgconn.PgError{Code: "42501"}), false},
		"a short code":                  {wrap(&pgconn.PgError{Code: "5"}), false},
		"no row":                        {wrap(pgx.ErrNoRows), false},
		"a deleted credential":          {wrap(credentials.ErrNotFound), false},
		"an invalid dry run":            {invalidDryRun("tags and diff only apply to a dry run"), false},
		"a changed host key":            {fmt.Errorf("%w: job x", ErrHostKeyChanged), false},
		"a plain error":                 {errors.New("renderer down"), false},
		"no error":                      {nil, false},
	} {
		t.Run(name, func(t *testing.T) {
			if got := isStoreFailure(tc.err); got != tc.want {
				t.Fatalf("isStoreFailure(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}

// driverError is an error the database driver wraps a connection's read
// failure in (pgconn's own error types carry SafeToRetry).
type driverError struct{ err error }

func (e driverError) Error() string     { return "failed to receive message: " + e.err.Error() }
func (e driverError) Unwrap() error     { return e.err }
func (e driverError) SafeToRetry() bool { return false }

// TestRunOverridesThatDoNotDecodeAreNoStoreFailure: a stored override
// payload cut short ends the JSON decoder with an end of input, which is an
// unbuildable payload, not a database failure: the job fails at once
// instead of being requeued until its attempts run out.
func TestRunOverridesThatDoNotDecodeAreNoStoreFailure(t *testing.T) {
	q := newTestQueue(fakeRenderer{}, fakeCreds{}, fakeTemplates{}, fakeBastions{})
	for _, plain := range []string{`{"limit": "web`, `   `} {
		job := Job{ID: uuid.Must(uuid.NewV7()), OrgID: uuid.Must(uuid.NewV7()), Kind: KindRun}
		job.Payload = sealedPayload(t, q, job, plain)
		_, err := q.runOverrides(job)
		if !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
			t.Fatalf("runOverrides(%q) = %v, want an end of input", plain, err)
		}
		if isStoreFailure(err) {
			t.Fatalf("runOverrides(%q) = %v counts as a database failure", plain, err)
		}
	}
}

// TestClaimedTimes: the give-up message reads right at a limit of one.
func TestClaimedTimes(t *testing.T) {
	if got := claimedTimes(1); got != "once" {
		t.Fatalf("claimedTimes(1) = %q", got)
	}
	if got := claimedTimes(3); got != "3 times" {
		t.Fatalf("claimedTimes(3) = %q", got)
	}
}

// TestSetMaxAttempts: a limit below one keeps the default.
func TestSetMaxAttempts(t *testing.T) {
	q := &SQLQueue{}
	if got := q.attemptLimit(); got != DefaultMaxAttempts {
		t.Fatalf("an unset limit = %d, want %d", got, DefaultMaxAttempts)
	}
	q.SetMaxAttempts(5)
	if got := q.attemptLimit(); got != 5 {
		t.Fatalf("limit = %d, want 5", got)
	}
	q.SetMaxAttempts(0)
	if got := q.attemptLimit(); got != DefaultMaxAttempts {
		t.Fatalf("a zero limit = %d, want %d", got, DefaultMaxAttempts)
	}
}
