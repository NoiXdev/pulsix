package alertroutes

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/rules"
)

// failOnCall is a gen.DBTX whose failAt-th statement (1-based) fails with
// err; the ones before it succeed and change nothing.
type failOnCall struct {
	failAt, calls int
	err           error
}

func (f *failOnCall) next() error {
	f.calls++
	if f.calls == f.failAt {
		return f.err
	}
	return nil
}

func (f *failOnCall) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, f.next()
}

func (f *failOnCall) Query(context.Context, string, ...any) (pgx.Rows, error) {
	if err := f.next(); err != nil {
		return nil, err
	}
	return nil, errors.New("failOnCall: no rows to give")
}

func (f *failOnCall) QueryRow(context.Context, string, ...any) pgx.Row {
	panic("failOnCall: QueryRow is not expected")
}

// TestReplaceSelectionsNamesTheFailingStep: each of the eight statements
// that replace a route's selections reports its own step, and a foreign
// key refused on the channels is the caller's unknown channel.
func TestReplaceSelectionsNamesTheFailingStep(t *testing.T) {
	boom := errors.New("connection reset")
	in := Input{Severities: []rules.State{rules.StateCrit}, Channels: []uuid.UUID{uuid.New()}, Breakthrough: []rules.State{rules.StateCrit}}
	tests := []struct {
		failAt  int
		err     error
		wantMsg string
	}{
		{1, boom, "delete route severities: "},
		{2, boom, "insert route severities: "},
		{3, boom, "delete route events: "},
		{4, boom, "insert route events: "},
		{5, boom, "delete route channels: "},
		{6, boom, "insert route channels: "},
		{6, &pgconn.PgError{Code: "23503"}, "invalid input: a channel does not belong to this organization"},
		{7, boom, "delete route breakthrough severities: "},
		{8, boom, "insert route breakthrough severities: "},
	}
	for _, tc := range tests {
		t.Run(tc.wantMsg, func(t *testing.T) {
			f := &failOnCall{failAt: tc.failAt, err: tc.err}
			err := (&Store{}).replaceSelections(context.Background(), gen.New(f), uuid.New(), uuid.New(), in)
			if err == nil || !strings.HasPrefix(err.Error(), tc.wantMsg) {
				t.Fatalf("replaceSelections = %v; want %q…", err, tc.wantMsg)
			}
			if tc.err == boom && !errors.Is(err, boom) {
				t.Fatalf("the driver's error is lost: %v", err)
			}
			if f.calls != tc.failAt {
				t.Fatalf("%d statements ran; want it to stop at %d", f.calls, tc.failAt)
			}
		})
	}
	f := &failOnCall{}
	if err := (&Store{}).replaceSelections(context.Background(), gen.New(f), uuid.New(), uuid.New(), in); err != nil || f.calls != 8 {
		t.Fatalf("replaceSelections = %v after %d statements; want nil after 8", err, f.calls)
	}
}

func TestSelectionsByRouteReportsTheRead(t *testing.T) {
	boom := errors.New("connection reset")
	_, err := (&Store{}).selectionsByRoute(context.Background(), gen.New(&failOnCall{failAt: 1, err: boom}), uuid.New())
	if !errors.Is(err, boom) || !strings.HasPrefix(err.Error(), "list route selections: ") {
		t.Fatalf("selectionsByRoute = %v", err)
	}
}
