// The status a route answers for a service failure: a recognized refusal
// is a 4xx carrying its reason, anything else a generic 500 whose detail
// stays in the server log.
package api

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/accounts"
	"github.com/noixdev/pulsix/internal/auth"
	"github.com/noixdev/pulsix/internal/checks"
	"github.com/noixdev/pulsix/internal/jobs"
	"github.com/noixdev/pulsix/internal/probes"
)

// captureDefaultLog routes slog's default logger into a buffer for the
// test.
func captureDefaultLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return &buf
}

// assertStatus checks err is a huma status error of want whose message
// contains msg.
func assertStatus(t *testing.T, err error, want int, msg string) {
	t.Helper()
	var se huma.StatusError
	if !errors.As(err, &se) || se.GetStatus() != want || !strings.Contains(err.Error(), msg) {
		t.Fatalf("err = %v, want status %d containing %q", err, want, msg)
	}
}

func TestErrorMappings(t *testing.T) {
	ctx := context.Background()
	secret := errors.New("pq: connection to 10.0.0.5 refused")
	for _, tc := range []struct {
		name    string
		err     error
		want    int
		msg     string
		wantLog string
	}{
		{"org settings: invalid input", mapOrgSettingsErr(ctx, fmt.Errorf("set: %w", jobs.ErrInvalidInput)), 400, jobs.ErrInvalidInput.Error(), ""},
		{"org settings: anything else", mapOrgSettingsErr(ctx, secret), 500, "internal error", "unmapped org settings error"},
		{"reset: invalid token", mapResetErr(ctx, accounts.ErrInvalidResetToken), 400, invalidOrExpiredLink, ""},
		{"reset: password too short", mapResetErr(ctx, auth.ErrPasswordTooShort), 422, passwordTooShort, ""},
		{"reset: invalid input", mapResetErr(ctx, fmt.Errorf("%w: password has a NUL byte", auth.ErrInvalidInput)), 422, "NUL byte", ""},
		{"reset: anything else", mapResetErr(ctx, secret), 500, "internal error", "unmapped reset error"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assertStatus(t, tc.err, tc.want, tc.msg)
			if strings.Contains(tc.err.Error(), "10.0.0.5") {
				t.Errorf("err %q carries the internal detail", tc.err)
			}
		})
	}
}

// TestUnmappedErrorsAreLogged: the generic 500 keeps its detail in the
// server log.
func TestUnmappedErrorsAreLogged(t *testing.T) {
	logs := captureDefaultLog(t)
	ctx := context.Background()
	secret := errors.New("pq: connection to 10.0.0.5 refused")
	_ = mapOrgSettingsErr(ctx, secret)
	_ = mapResetErr(ctx, secret)
	for _, want := range []string{"unmapped org settings error", "unmapped reset error", "10.0.0.5"} {
		if !strings.Contains(logs.String(), want) {
			t.Errorf("log %q lacks %q", logs.String(), want)
		}
	}
}

// fakeVantages fails both reads with err.
type fakeVantages struct{ err error }

func (f fakeVantages) HostVantages(context.Context, uuid.UUID, uuid.UUID, []checks.Resolved) (map[string]probes.CheckVantages, error) {
	return nil, f.err
}

func (f fakeVantages) Series(context.Context, uuid.UUID, uuid.UUID, string, string, string, string, time.Time, time.Time, int) (checks.Series, error) {
	return checks.Series{}, f.err
}

// TestVantageReadFailures: an unknown vantage is the caller's 400; a read
// that fails otherwise is a logged 500, and one the caller abandoned is
// not logged.
func TestVantageReadFailures(t *testing.T) {
	logs := captureDefaultLog(t)
	ctx := context.Background()
	org, host := uuid.New(), uuid.New()
	boom := errors.New("pq: relation missing")
	now := time.Now()

	_, err := vantageSeries(ctx, Deps{Vantages: fakeVantages{fmt.Errorf("%w: vantage nowhere", probes.ErrInvalidInput)}}, org, host, "k", "nowhere", "", "m", now.Add(-time.Hour), now, 10)
	assertStatus(t, err, 400, "vantage nowhere")

	_, err = vantageSeries(ctx, Deps{Vantages: fakeVantages{boom}}, org, host, "k", "manager", "", "m", now.Add(-time.Hour), now, 10)
	assertStatus(t, err, 500, "internal error")
	_, err = hostVantages(ctx, Deps{Vantages: fakeVantages{boom}}, org, host, nil)
	assertStatus(t, err, 500, "internal error")
	for _, want := range []string{"host metrics: vantage series", "host checks: vantages", "relation missing"} {
		if !strings.Contains(logs.String(), want) {
			t.Errorf("log %q lacks %q", logs.String(), want)
		}
	}

	logs.Reset()
	ended, cancel := context.WithCancel(ctx)
	cancel()
	_, err = hostVantages(ended, Deps{Vantages: fakeVantages{context.Canceled}}, org, host, nil)
	assertStatus(t, err, 500, "internal error")
	_, err = vantageSeries(ended, Deps{Vantages: fakeVantages{context.Canceled}}, org, host, "k", "manager", "", "m", now.Add(-time.Hour), now, 10)
	assertStatus(t, err, 500, "internal error")
	for _, unwanted := range []string{"host metrics: vantage series", "host checks: vantages"} {
		if strings.Contains(logs.String(), unwanted) {
			t.Errorf("an abandoned read was logged: %q", logs.String())
		}
	}
}
