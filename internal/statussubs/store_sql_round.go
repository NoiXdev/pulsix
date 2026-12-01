package statussubs

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
)

// SubscribedPages implements RoundStore.
func (s *SQLStore) SubscribedPages(ctx context.Context) ([]SubscribedPage, error) {
	rows, err := s.q.ListSubscribedStatusPages(ctx)
	if err != nil {
		return nil, fmt.Errorf("list subscribed status pages: %w", err)
	}
	out := make([]SubscribedPage, len(rows))
	for i, r := range rows {
		out[i] = SubscribedPage{PageKey: PageKey{OrgID: r.OrgID, PageID: r.ID}, Since: r.Since}
	}
	return out, nil
}

// PendingIncidentEvents implements RoundStore.
func (s *SQLStore) PendingIncidentEvents(ctx context.Context, since time.Time, limit int) ([]IncidentEvent, error) {
	rows, err := s.q.PendingIncidentEvents(ctx, gen.PendingIncidentEventsParams{Since: since, MaxRows: int32(limit)}) //nolint:gosec // roundBatch
	if err != nil {
		return nil, fmt.Errorf("list incident updates to fan out: %w", err)
	}
	out := make([]IncidentEvent, len(rows))
	for i, r := range rows {
		out[i] = IncidentEvent{PageKey: PageKey{OrgID: r.OrgID, PageID: r.PageID}, IncidentID: r.IncidentID, UpdateID: r.UpdateID, At: r.RecordedAt}
	}
	return out, nil
}

// FanOutIncidentUpdate implements RoundStore.
func (s *SQLStore) FanOutIncidentUpdate(ctx context.Context, ev IncidentEvent, delay time.Duration) error {
	if err := s.q.FanOutIncidentUpdate(ctx, gen.FanOutIncidentUpdateParams{
		IncidentID: ev.IncidentID, UpdateID: ev.UpdateID, Delay: interval(delay), OrgID: ev.OrgID, PageID: ev.PageID, EventAt: stamp(ev.At),
	}); err != nil {
		return fmt.Errorf("fan out incident update: %w", err)
	}
	return nil
}

// Announced implements RoundStore.
func (s *SQLStore) Announced(ctx context.Context, orgID, pageID uuid.UUID) (map[uuid.UUID]AnnouncedRecord, error) {
	rows, err := s.q.ListStatusPageAnnounced(ctx, gen.ListStatusPageAnnouncedParams{OrgID: orgID, PageID: pageID})
	if err != nil {
		return nil, fmt.Errorf("list announced maintenance: %w", err)
	}
	out := make(map[uuid.UUID]AnnouncedRecord, len(rows))
	for _, r := range rows {
		out[r.WindowID] = AnnouncedRecord{WindowID: r.WindowID, Fingerprint: r.Fingerprint, StartedFor: db.TimePtr(r.StartedFor)}
	}
	return out, nil
}

// FanOutAnnouncement implements RoundStore.
func (s *SQLStore) FanOutAnnouncement(ctx context.Context, page PageKey, rec AnnouncedRecord, what string, delay time.Duration) error {
	if err := s.q.FanOutAnnouncement(ctx, gen.FanOutAnnouncementParams{
		WindowID: rec.WindowID, What: what, Delay: interval(delay), OrgID: page.OrgID, PageID: page.PageID,
		Fingerprint: rec.Fingerprint, StartedFor: db.NullTime(rec.StartedFor),
	}); err != nil {
		return fmt.Errorf("fan out announcement: %w", err)
	}
	return nil
}

// Cleanup implements RoundStore.
func (s *SQLStore) Cleanup(ctx context.Context, now, mailsBefore, eventsBefore time.Time) error {
	if _, err := s.q.DeleteExpiredStatusSubscribers(ctx, stamp(now)); err != nil {
		return fmt.Errorf("delete expired subscribers: %w", err)
	}
	if _, err := s.q.PruneStatusPageMails(ctx, stamp(mailsBefore)); err != nil {
		return fmt.Errorf("prune subscription mails: %w", err)
	}
	if _, err := s.q.PruneStatusPageMailEvents(ctx, eventsBefore); err != nil {
		return fmt.Errorf("prune subscription events: %w", err)
	}
	return nil
}

// Claim implements DispatchStore: lease is a length; when it starts and
// ends is the database's to judge.
func (s *SQLStore) Claim(ctx context.Context, lease time.Duration, limit int) ([]ClaimedMail, error) {
	rows, err := s.q.ClaimStatusPageMails(ctx, gen.ClaimStatusPageMailsParams{Lease: interval(lease), Lim: int32(limit)}) //nolint:gosec // dispatchBatch
	if err != nil {
		return nil, fmt.Errorf("claim subscription mails: %w", err)
	}
	out := make([]ClaimedMail, len(rows))
	for i, r := range rows {
		out[i] = ClaimedMail{ID: r.ID, OrgID: r.OrgID, SubscriberID: r.SubscriberID, Kind: r.Kind, RefID: db.UUIDOrNil(r.RefID),
			What: r.What, UpdateIDs: r.UpdateIds, Attempts: int(r.Attempts)}
	}
	return out, nil
}

// MailContext implements DispatchStore.
func (s *SQLStore) MailContext(ctx context.Context, orgID, subscriberID uuid.UUID) (MailContext, error) {
	r, err := s.q.StatusPageMailContext(ctx, gen.StatusPageMailContextParams{OrgID: orgID, SubscriberID: subscriberID})
	if err != nil {
		return MailContext{}, fmt.Errorf("read subscription mail context: %w", notFound(err))
	}
	return MailContext{Email: r.Email, Nonce: r.Nonce, UnsubscribeHash: r.UnsubscribeHash, ConfirmedAt: db.TimePtr(r.ConfirmedAt), PageID: r.PageID, PageName: r.PageName,
		Slug: r.Slug, Language: r.Language, Timezone: r.Timezone, Published: r.Published, Enabled: r.SubscriptionsEnabled}, nil
}

// Rekey implements DispatchStore.
func (s *SQLStore) Rekey(ctx context.Context, orgID, subscriberID uuid.UUID, hash []byte) error {
	if err := s.q.RekeyStatusSubscriber(ctx, gen.RekeyStatusSubscriberParams{Hash: hash, OrgID: orgID, ID: subscriberID}); err != nil {
		return fmt.Errorf("rekey subscriber: %w", err)
	}
	return nil
}

// Incident implements DispatchStore.
func (s *SQLStore) Incident(ctx context.Context, orgID, incidentID, pageID uuid.UUID) (IncidentRow, error) {
	r, err := s.q.StatusMailIncident(ctx, gen.StatusMailIncidentParams{PageID: pageID, OrgID: orgID, ID: incidentID})
	if err != nil {
		return IncidentRow{}, fmt.Errorf("read incident: %w", notFound(err))
	}
	return IncidentRow{Title: r.Title, Status: r.Status, Impact: r.Impact, OnPage: r.OnPage}, nil
}

// IncidentUpdates implements DispatchStore.
func (s *SQLStore) IncidentUpdates(ctx context.Context, orgID, incidentID uuid.UUID, ids []uuid.UUID, limit int) ([]mailUpdate, error) {
	rows, err := s.q.StatusMailIncidentUpdates(ctx, gen.StatusMailIncidentUpdatesParams{OrgID: orgID, IncidentID: incidentID, Ids: ids, MaxRows: int32(limit)}) //nolint:gosec // maxMailUpdates
	if err != nil {
		return nil, fmt.Errorf("read incident updates: %w", err)
	}
	out := make([]mailUpdate, len(rows))
	for i, r := range rows {
		out[i] = mailUpdate{Status: r.Status, Body: r.Body, At: r.CreatedAt}
	}
	return out, nil
}

// Complete implements DispatchStore.
func (s *SQLStore) Complete(ctx context.Context, m ClaimedMail) error {
	if _, err := s.q.CompleteStatusPageMail(ctx, gen.CompleteStatusPageMailParams{ID: m.ID, Attempts: int32(m.Attempts)}); err != nil { //nolint:gosec // attempts < 20
		return fmt.Errorf("record a subscription mail sent: %w", err)
	}
	return nil
}

// Retry implements DispatchStore: in is added to the database's clock.
func (s *SQLStore) Retry(ctx context.Context, m ClaimedMail, in time.Duration, errText string) error {
	if _, err := s.q.RetryStatusPageMail(ctx, gen.RetryStatusPageMailParams{
		RetryIn: pgtype.Interval{Microseconds: in.Microseconds(), Valid: true}, LastError: errText, ID: m.ID, Attempts: int32(m.Attempts), //nolint:gosec // attempts < 20
	}); err != nil {
		return fmt.Errorf("reschedule a subscription mail: %w", err)
	}
	return nil
}

// End implements DispatchStore.
func (s *SQLStore) End(ctx context.Context, m ClaimedMail, status, errText string) error {
	if _, err := s.q.EndStatusPageMail(ctx, gen.EndStatusPageMailParams{Status: status, LastError: errText, ID: m.ID, Attempts: int32(m.Attempts)}); err != nil { //nolint:gosec // attempts < 20
		return fmt.Errorf("end a subscription mail: %w", err)
	}
	return nil
}

// FailStuck implements DispatchStore.
func (s *SQLStore) FailStuck(ctx context.Context) (int64, error) {
	n, err := s.q.FailStuckStatusPageMails(ctx, "gave up: the mail was claimed repeatedly without ever recording an outcome")
	if err != nil {
		return 0, fmt.Errorf("fail stuck subscription mails: %w", err)
	}
	return n, nil
}
