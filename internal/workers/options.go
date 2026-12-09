package workers

import (
	"io"
	"time"

	"github.com/noixdev/pulsix/internal/clock"
)

// Option configures a Service.
type Option func(*Service)

// WithSigner wires the CA for enrollment and renewal.
func WithSigner(s Signer) Option { return func(svc *Service) { svc.signer = s } }

// WithZones wires the zone lookup enrollment creation validates against.
func WithZones(z ZoneLister) Option { return func(svc *Service) { svc.zones = z } }

// WithClock injects the clock (tests).
// A nil clock, or one that returns the zero time, panics (clock.Checked).
func WithClock(now func() time.Time) Option {
	now = clock.Checked("workers", now)
	return func(svc *Service) { svc.now = now }
}

// WithRand injects the entropy source for ids and enrollment secrets.
func WithRand(r io.Reader) Option { return func(svc *Service) { svc.rand = r } }
