package personalnotify

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/notifyprefs"
)

// PushEntry is one line of the person's push log (4.44c R18): when, what,
// to which browser and whether it went; never an error text.
type PushEntry struct {
	ID              uuid.UUID
	OrgName         string
	Event           notifyprefs.Event
	Text            string
	Browser, System string
	Status          string
	CreatedAt       time.Time
	FinishedAt      *time.Time
}

// PushLogStore is the push log's storage (SQLStore), keyed by the person.
type PushLogStore interface {
	Memberships(ctx context.Context, user uuid.UUID) ([]notifyprefs.Membership, error)
	ListPushes(ctx context.Context, user uuid.UUID, allowed []orgEvent, limit int) ([]loggedPush, error)
	MailLanguage(ctx context.Context, user uuid.UUID) (string, error)
}

// loggedPush is a stored push with what renders its line when it was not
// sent yet.
type loggedPush struct {
	entry   PushEntry
	content mailContent
}

// PushLog reads a person's own push log.
type PushLog struct{ store PushLogStore }

// NewPushLog wires the log.
func NewPushLog(store PushLogStore) *PushLog { return &PushLog{store: store} }

// Recent is user's newest pushes, newest first, only about what the
// person's current role or extras allow in each organization (as the mail
// log, 4.44b fix round 1, F1). A push not sent yet shows the line it would
// be sent with now; a skipped push shows none.
func (l *PushLog) Recent(ctx context.Context, user uuid.UUID) ([]PushEntry, error) {
	ms, err := l.store.Memberships(ctx, user)
	if err != nil {
		return nil, fmt.Errorf("read memberships: %w", err)
	}
	var allowed []orgEvent
	for _, m := range ms {
		for _, e := range allowedEvents(m) {
			allowed = append(allowed, orgEvent{m.OrgID, e})
		}
	}
	if len(allowed) == 0 {
		return []PushEntry{}, nil
	}
	rows, err := l.store.ListPushes(ctx, user, allowed, MailLogLimit)
	if err != nil {
		return nil, fmt.Errorf("read the push log: %w", err)
	}
	lang := ""
	out := make([]PushEntry, len(rows))
	for i, r := range rows {
		out[i] = r.entry
		switch {
		case out[i].Status == mailSkipped:
			out[i].Text = ""
			continue
		case out[i].Text != "":
			continue
		}
		if lang == "" {
			if lang, err = l.store.MailLanguage(ctx, user); err != nil {
				return nil, fmt.Errorf("read the person's language: %w", err)
			}
		}
		out[i].Text = renderPush(lang, r.content, r.entry.OrgName, "", "").Body
	}
	return out, nil
}

// ListPushes implements PushLogStore.
func (s *SQLStore) ListPushes(ctx context.Context, user uuid.UUID, allowed []orgEvent, limit int) ([]loggedPush, error) {
	orgs, events := make([]uuid.UUID, len(allowed)), make([]string, len(allowed))
	for i, a := range allowed {
		orgs[i], events[i] = a.org, string(a.event)
	}
	rows, err := s.q.ListPersonalPushes(ctx, gen.ListPersonalPushesParams{
		UserID: user, OrgIds: orgs, Events: events, Lim: int32(limit), //nolint:gosec // MailLogLimit
	})
	if err != nil {
		return nil, fmt.Errorf("list personal pushes: %w", err)
	}
	out := make([]loggedPush, len(rows))
	for i, r := range rows {
		p := loggedPush{
			entry: PushEntry{ID: r.ID, OrgName: r.OrgName, Event: notifyprefs.Event(r.Event), Text: r.PushText, Browser: r.Browser, System: r.System,
				Status: r.Status, CreatedAt: r.CreatedAt, FinishedAt: db.TimePtr(r.FinishedAt)},
			content: mailContent{Event: notifyprefs.Event(r.Event), Summary: r.Summary, Count: int(r.Count)},
		}
		if err := decodeSubject(r.Subject, &p.content.Subject); err != nil {
			return nil, err
		}
		out[i] = p
	}
	return out, nil
}
