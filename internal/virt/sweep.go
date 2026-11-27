package virt

// The sweep (fix round 1, M7): a node stays in its cluster only while its
// host runs the proxmox check that reported it, and while it keeps
// reporting. Every SweepInterval one manager (advisory lock SweepLockKey)
// removes the nodes whose host no longer resolves a proxmox check under the
// node's check key — the check was unbound, disabled, or the host was
// unmonitored — and the nodes that have not reported for the stale period
// (the item expiry, PULSIX_ITEM_EXPIRY: an agent that is gone while its
// host is kept). Removing a node removes its guests and storages; a cluster
// left without nodes goes too. Then every organization with guests or
// remembered links is relinked once, which also ends the hold of a host
// whose guest is gone for good. Deleting a host removes its node at once
// (foreign keys).

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"time"

	"github.com/google/uuid"
)

const (
	// SweepInterval is the period between sweeps.
	SweepInterval = 10 * time.Minute
	// SweepLockKey is the sweep's pg_try_advisory_lock key; it must never
	// change.
	SweepLockKey = int64(8319)
	// sweepTimeout bounds one sweep.
	sweepTimeout = 5 * time.Minute
)

// SweepNode is what the sweep reads of a node.
type SweepNode struct {
	OrgID, HostID uuid.UUID
	CheckKey      string
	ReportedAt    time.Time
}

// Sweep removes the nodes that no longer belong and relinks. staleAfter
// <= 0 keeps silent nodes. It returns how many nodes it removed.
func (s *Service) Sweep(ctx context.Context, staleAfter time.Duration) (int, error) {
	nodes, err := s.store.SweepNodes(ctx)
	if err != nil {
		return 0, fmt.Errorf("sweep: %w", err)
	}
	now := s.now()
	removed := 0
	var errs []error
	for _, n := range nodes {
		gone := staleAfter > 0 && now.Sub(n.ReportedAt) > staleAfter
		if !gone && s.plugin != nil {
			runs, err := s.plugin.HostRunsCheck(ctx, n.OrgID, n.HostID, KindProxmox, n.CheckKey)
			if err != nil {
				errs = append(errs, fmt.Errorf("resolve host %s: %w", n.HostID, err))
				continue
			}
			gone = !runs
		}
		if !gone {
			continue
		}
		ok, err := s.store.DeleteNode(ctx, n.OrgID, n.HostID, s.now())
		if err != nil {
			errs = append(errs, fmt.Errorf("remove node %s: %w", n.HostID, err))
			continue
		}
		if ok {
			removed++
			s.forget("g:" + n.HostID.String())
		}
	}
	orgs, err := s.store.OrgsWithLinks(ctx)
	if err != nil {
		return removed, errors.Join(append(errs, fmt.Errorf("sweep: %w", err))...)
	}
	for _, org := range orgs {
		if err := s.Relink(ctx, org, "", ""); err != nil {
			errs = append(errs, fmt.Errorf("relink %s: %w", org, err))
		}
	}
	return removed, errors.Join(errs...)
}

// SweepLocker is the advisory-lock port (schedule.AdvisoryLocker).
type SweepLocker interface {
	TryLock(ctx context.Context) (bool, error)
	Unlock(ctx context.Context)
}

// SweepLoop runs Sweep every SweepInterval on one manager.
type SweepLoop struct {
	svc        *Service
	locker     SweepLocker
	staleAfter time.Duration
	interval   time.Duration
	log        *slog.Logger
}

// NewSweepLoop wires the loop; interval <= 0 keeps SweepInterval.
func NewSweepLoop(svc *Service, locker SweepLocker, staleAfter, interval time.Duration, log *slog.Logger) *SweepLoop {
	if interval <= 0 {
		interval = SweepInterval
	}
	if log == nil {
		log = slog.Default()
	}
	return &SweepLoop{svc: svc, locker: locker, staleAfter: staleAfter, interval: interval, log: log}
}

// Run sweeps every interval until ctx is done.
func (l *SweepLoop) Run(ctx context.Context) {
	t := time.NewTicker(l.interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			l.Round(ctx)
		}
	}
}

// Round runs one sweep under the lock; a failure is logged, a panic
// recovered.
func (l *SweepLoop) Round(ctx context.Context) {
	defer func() {
		if r := recover(); r != nil {
			l.log.ErrorContext(ctx, "virtualization sweep panicked", "panic", r, "stack", string(debug.Stack()))
		}
	}()
	if l.locker != nil {
		locked, err := l.locker.TryLock(ctx)
		if err != nil {
			l.log.ErrorContext(ctx, "virtualization sweep: acquire lock", "err", err)
			return
		}
		if !locked {
			return
		}
		defer l.locker.Unlock(ctx)
	}
	rctx, cancel := context.WithTimeout(ctx, sweepTimeout)
	defer cancel()
	removed, err := l.svc.Sweep(rctx, l.staleAfter)
	if err != nil {
		l.log.ErrorContext(ctx, "virtualization sweep failed", "removed", removed, "err", err)
		return
	}
	if removed > 0 {
		l.log.InfoContext(ctx, "virtualization sweep", "removed", removed)
	}
}
