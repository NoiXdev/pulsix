package browserpush

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/outbound"
	"github.com/noixdev/pulsix/internal/webpush"
)

// Pusher sends one message (webpush.Client).
type Pusher interface {
	Send(ctx context.Context, s webpush.Subscription, m webpush.Message) error
}

// Outcomes records what a send did (SQLStore).
type Outcomes interface {
	// Delivered stamps the browser's last delivery and the push services
	// reachable.
	Delivered(ctx context.Context, id uuid.UUID) error
	// Gone forgets the browser and what is queued for it.
	Gone(ctx context.Context, id uuid.UUID) error
	// Unreached stamps the push services unreachable.
	Unreached(ctx context.Context) error
}

// Sender sends to a person's browser and records the outcome (plan R9,
// R12): a delivery stamps the browser and the push services reachable, a
// browser the push service no longer knows is forgotten, a request that
// did not reach the push service stamps them unreachable. The personal
// push dispatcher and the test both send through it.
type Sender struct {
	push Pusher
	out  Outcomes
	log  *slog.Logger
}

// NewSender wires the sender; nil log takes the default.
func NewSender(push Pusher, out Outcomes, log *slog.Logger) *Sender {
	if log == nil {
		log = slog.Default()
	}
	return &Sender{push: push, out: out, log: log}
}

// Send sends m to browser id at sub. The error wraps webpush's outcome
// sentinels; a destination the outbound policy refuses, or a redirect, is
// webpush.ErrRejected (not the push services' reachability). Recording
// the outcome is best effort: its failure is logged, not returned.
func (s *Sender) Send(ctx context.Context, id uuid.UUID, sub webpush.Subscription, m webpush.Message) error {
	err := s.push.Send(ctx, sub, m)
	if errors.Is(err, outbound.ErrBlocked) || errors.Is(err, outbound.ErrRedirect) {
		err = fmt.Errorf("%w: %w", webpush.ErrRejected, err)
	}
	var rec error
	switch {
	case err == nil:
		rec = s.out.Delivered(context.WithoutCancel(ctx), id)
	case errors.Is(err, webpush.ErrRejected):
	case errors.Is(err, webpush.ErrGone):
		rec = s.out.Gone(context.WithoutCancel(ctx), id)
	case errors.Is(err, webpush.ErrUnreachable) && ctx.Err() == nil:
		rec = s.out.Unreached(context.WithoutCancel(ctx))
	}
	if rec != nil {
		s.log.ErrorContext(ctx, "browser push: record the outcome", "browser", id, "err", rec)
	}
	return err
}
