package statussubs

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"log/slog"
	"runtime/debug"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/maintenance"
)

// The fan-out round (plan R10-R12).
const (
	// RoundInterval is the period between rounds.
	RoundInterval = 30 * time.Second
	// RoundLockKey is the round's pg_try_advisory_lock key. Arbitrary but
	// must never change; next to the custom domains' 8322.
	RoundLockKey = int64(8323)
	// LookBack is how far back the round looks for incident updates: an
	// update committed later than it was stamped is still seen.
	LookBack = time.Hour
	// roundBatch bounds the incident updates one round fans out.
	roundBatch = 1000
	// keepMails and keepEvents are how long finished mails and the
	// fan-out record are kept.
	keepMails  = 7 * 24 * time.Hour
	keepEvents = 24 * time.Hour
	// roundTimeout bounds one round.
	roundTimeout = 2 * time.Minute
)

// What a maintenance mail says (plan R10).
const (
	WhatAnnounced = "announced"
	WhatChanged   = "changed"
	WhatStarted   = "started"
)

// RoundStore is the round's database port; it reads across organizations.
type RoundStore interface {
	// SubscribedPages lists the published pages with the switch on.
	SubscribedPages(ctx context.Context) ([]SubscribedPage, error)
	// PendingIncidentEvents lists incident updates on those pages
	// stamped after since and not fanned out yet, oldest first.
	PendingIncidentEvents(ctx context.Context, since time.Time, limit int) ([]IncidentEvent, error)
	// FanOutIncidentUpdate records ev as fanned out and queues or joins
	// the mails (plan R11, R12); a recorded event queues nothing.
	FanOutIncidentUpdate(ctx context.Context, ev IncidentEvent, delay time.Duration) error
	// Announced reads what the round last saw of the page's announcements.
	Announced(ctx context.Context, orgID, pageID uuid.UUID) (map[uuid.UUID]AnnouncedRecord, error)
	// FanOutAnnouncement records rec for the page and, unless what is
	// empty, queues or joins the mails.
	FanOutAnnouncement(ctx context.Context, page PageKey, rec AnnouncedRecord, what string, delay time.Duration) error
	// Cleanup deletes pending subscribers expired by now, finished mails
	// finished before mailsBefore and fan-out records made before
	// eventsBefore.
	Cleanup(ctx context.Context, now, mailsBefore, eventsBefore time.Time) error
}

// PageKey names a page.
type PageKey struct{ OrgID, PageID uuid.UUID }

// SubscribedPage is a page the round serves and since when it could send
// (fix round 1, M2).
type SubscribedPage struct {
	PageKey
	Since time.Time
}

// IncidentEvent is an incident update to fan out on a page; At is when
// the database recorded it (fix round 2).
type IncidentEvent struct {
	PageKey
	IncidentID, UpdateID uuid.UUID
	At                   time.Time
}

// AnnouncedRecord is what the round saw of one announcement on a page.
type AnnouncedRecord struct {
	WindowID    uuid.UUID
	Fingerprint string
	StartedFor  *time.Time
}

// Announcements lists what a page announces, as its public page does;
// *maintenance.Service satisfies it. Called scoped to the organization.
type Announcements interface {
	Announcements(ctx context.Context, orgID, pageID uuid.UUID) ([]maintenance.Announcement, error)
}

// Locker is the advisory-lock port (schedule.AdvisoryLocker satisfies
// it); nil skips locking (tests).
type Locker interface {
	TryLock(ctx context.Context) (bool, error)
	Unlock(ctx context.Context)
}

// Round turns incident updates and announcements into mails and cleans up.
type Round struct {
	store  RoundStore
	ann    Announcements
	locker Locker
	now    func() time.Time
	log    *slog.Logger
}

// NewRound wires the round; nil now is time.Now, nil log the default.
func NewRound(store RoundStore, ann Announcements, locker Locker, now func() time.Time, log *slog.Logger) *Round {
	if now == nil {
		now = time.Now
	}
	if log == nil {
		log = slog.Default()
	}
	return &Round{store: store, ann: ann, locker: locker, now: now, log: log}
}

// Run runs a round every RoundInterval until ctx ends; a panicking round
// is logged and the next one runs.
func (r *Round) Run(ctx context.Context) {
	t := time.NewTicker(RoundInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			r.tickSafely(ctx)
		}
	}
}

func (r *Round) tickSafely(ctx context.Context) {
	defer func() {
		if v := recover(); v != nil {
			r.log.ErrorContext(ctx, "status subscription round panicked", "panic", v, "stack", string(debug.Stack()))
		}
	}()
	if err := r.Tick(ctx); err != nil && ctx.Err() == nil {
		r.log.ErrorContext(ctx, "status subscription round", "err", err)
	}
}

// Tick runs one round when this manager gets the lock.
func (r *Round) Tick(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, roundTimeout)
	defer cancel()
	if r.locker != nil {
		ok, err := r.locker.TryLock(ctx)
		if err != nil || !ok {
			return err
		}
		defer r.locker.Unlock(context.WithoutCancel(ctx))
	}
	now := r.now()
	events, err := r.store.PendingIncidentEvents(ctx, now.Add(-LookBack), roundBatch)
	if err != nil {
		return err
	}
	for _, ev := range events {
		if err := r.store.FanOutIncidentUpdate(ctx, ev, BurstWindow); err != nil {
			return err
		}
	}
	pages, err := r.store.SubscribedPages(ctx)
	if err != nil {
		return err
	}
	for _, p := range pages {
		if err := r.announce(ctx, p, now); err != nil {
			// One page's maintenance failing leaves the others to go on.
			r.log.ErrorContext(ctx, "status subscription announcements", "org", p.OrgID, "page", p.PageID, "err", err)
		}
	}
	return r.store.Cleanup(ctx, now, now.Add(-keepMails), now.Add(-keepEvents))
}

// announce compares the page's announcements with what the round saw.
func (r *Round) announce(ctx context.Context, p SubscribedPage, now time.Time) error {
	list, err := r.ann.Announcements(db.WithOrgScope(ctx, p.OrgID), p.OrgID, p.PageID)
	if err != nil {
		return err
	}
	seen, err := r.store.Announced(ctx, p.OrgID, p.PageID)
	if err != nil {
		return err
	}
	for _, a := range list {
		var prev *AnnouncedRecord
		if rec, ok := seen[a.WindowID]; ok {
			prev = &rec
		}
		rec, what, write := decide(a, prev, p.Since, now)
		if !write {
			continue
		}
		if err := r.store.FanOutAnnouncement(ctx, p.PageKey, rec, what, BurstWindow); err != nil {
			return err
		}
	}
	return nil
}

// fingerprint is what a "changed" mail compares: the public title, text
// and timetable.
func fingerprint(a maintenance.Announcement) string {
	sum := sha256.Sum256([]byte(a.Title + "\x00" + a.Text + "\x00" + a.Timetable))
	return hex.EncodeToString(sum[:])
}

// decide is the round's judgement of one announcement against what it saw
// before (plan R10): a new one is announced (or, for a one-off window,
// started when its stretch began within StartGrace), a one-off stretch that
// began within StartGrace and was not mailed is started, a new fingerprint
// is changed; a recurring window's next stretch is recorded silently.
// since is when the page could send: an announcement the page already
// showed then is recorded silently, and a stretch that started before is no
// news (fix round 1, M2). write says whether the record changes; what is ""
// when it changes silently.
func decide(a maintenance.Announcement, prev *AnnouncedRecord, since, now time.Time) (rec AnnouncedRecord, what string, write bool) {
	rec = AnnouncedRecord{WindowID: a.WindowID, Fingerprint: fingerprint(a)}
	// A recurring window's stretches are never mailed one by one: it is
	// announced once and mailed again only when it changes (fix round 1,
	// I1).
	fresh := a.Active && !a.Recurring && now.Sub(a.Start) <= StartGrace && !a.Start.Before(since)
	if a.Active {
		start := a.Start
		rec.StartedFor = &start
	} else if prev != nil {
		rec.StartedFor = prev.StartedFor
	}
	switch {
	case prev == nil:
		switch {
		case fresh:
			return rec, WhatStarted, true
		case shownBefore(a, since):
			return rec, "", true
		}
		return rec, WhatAnnounced, true
	case a.Active && (prev.StartedFor == nil || !prev.StartedFor.Equal(a.Start)):
		switch {
		case fresh:
			return rec, WhatStarted, true
		case prev.Fingerprint != rec.Fingerprint:
			return rec, WhatChanged, true
		}
		return rec, "", true
	case prev.Fingerprint != rec.Fingerprint:
		return rec, WhatChanged, true
	}
	return rec, "", false
}

// shownBefore reports whether the page already listed a when it became
// able to send: it was linked before since and its stretch was within the
// list's horizon then.
func shownBefore(a maintenance.Announcement, since time.Time) bool {
	return a.LinkedAt.Before(since) && !a.Start.Add(-maintenance.AnnounceAhead).After(since)
}
