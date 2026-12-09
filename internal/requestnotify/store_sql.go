package requestnotify

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/noixdev/pulsix/internal/alertroutes"
	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/runrequests"
)

// SQLStore implements Store, and the notifier's claims, with sqlc
// queries on the shared *db.DB, so its statements run in the caller's
// organization scope or, without one, across every organization.
type SQLStore struct {
	d *db.DB
	q *gen.Queries
}

// NewSQLStore builds the store on d.
func NewSQLStore(d *db.DB) *SQLStore { return &SQLStore{d: d, q: gen.New(d)} }

// GetSettings implements Store.
func (s *SQLStore) GetSettings(ctx context.Context, orgID uuid.UUID) (Settings, error) {
	return readSettings(ctx, s.q, orgID)
}

func readSettings(ctx context.Context, q *gen.Queries, orgID uuid.UUID) (Settings, error) {
	row, err := q.GetRunRequestNotifySettings(ctx, orgID)
	if errors.Is(err, pgx.ErrNoRows) {
		return Settings{}, nil
	}
	if err != nil {
		return Settings{}, fmt.Errorf("get run request notification setting: %w", err)
	}
	out := Settings{}
	if row.RotationID.Valid {
		out.Rotation = &RotationRef{ID: uuid.UUID(row.RotationID.Bytes), Name: row.RotationName}
	}
	if row.WindowCron != nil {
		w := alertroutes.Window{Cron: *row.WindowCron}
		if row.WindowDurationSeconds != nil {
			w.Duration = time.Duration(*row.WindowDurationSeconds) * time.Second
		}
		if row.WindowTimezone != nil {
			w.Timezone = *row.WindowTimezone
		}
		out.Window = &w
	}
	chans, err := q.ListRunRequestNotifyChannels(ctx, orgID)
	if err != nil {
		return Settings{}, fmt.Errorf("list run request notification channels: %w", err)
	}
	for _, c := range chans {
		out.Channels = append(out.Channels, ChannelRef{ID: c.ID, Name: c.Name, Kind: c.Kind, Enabled: c.Enabled})
	}
	return out, nil
}

// PutSettings implements Store: the setting and its channel list are
// replaced in one transaction.
func (s *SQLStore) PutSettings(ctx context.Context, orgID uuid.UUID, in Input) error {
	return s.d.WithOrg(ctx, orgID, func(tx pgx.Tx) error {
		q := gen.New(tx)
		p := gen.UpsertRunRequestNotifySettingsParams{OrgID: orgID, RotationID: db.NullUUID(in.RotationID)}
		if w := in.Window; w != nil {
			secs := int32(w.Duration / time.Second) //nolint:gosec // Validate bounds it to the cron's own gap
			p.WindowCron, p.WindowDurationSeconds, p.WindowTimezone = &w.Cron, &secs, &w.Timezone
		}
		err := q.UpsertRunRequestNotifySettings(ctx, p)
		if db.IsForeignKeyViolation(err) {
			return fmt.Errorf("%w: unknown rotation %s", ErrInvalidInput, in.RotationID)
		}
		if err != nil {
			return fmt.Errorf("store run request notification setting: %w", err)
		}
		if err := q.DeleteRunRequestNotifyChannels(ctx, orgID); err != nil {
			return fmt.Errorf("clear run request notification channels: %w", err)
		}
		for _, ch := range in.Channels {
			err := q.InsertRunRequestNotifyChannel(ctx, gen.InsertRunRequestNotifyChannelParams{OrgID: orgID, ChannelID: ch})
			if db.IsForeignKeyViolation(err) {
				return fmt.Errorf("%w: unknown channel %s", ErrInvalidInput, ch)
			}
			if err != nil {
				return fmt.Errorf("store run request notification channel: %w", err)
			}
		}
		return nil
	})
}

// interval is d as a Postgres interval.
func interval(d time.Duration) pgtype.Interval {
	return pgtype.Interval{Microseconds: d.Microseconds(), Valid: true}
}

// ClaimToAnnounce implements NoticeStore.
func (s *SQLStore) ClaimToAnnounce(ctx context.Context, now time.Time, limit int) ([]Ref, error) {
	rows, err := s.q.ClaimRunRequestsToAnnounce(ctx, gen.ClaimRunRequestsToAnnounceParams{Now: now, Lim: int32(limit)}) //nolint:gosec // a small constant
	if err != nil {
		return nil, fmt.Errorf("claim run requests to announce: %w", err)
	}
	out := make([]Ref, len(rows))
	for i, r := range rows {
		out[i] = Ref{OrgID: r.OrgID, ID: r.ID}
	}
	return out, nil
}

// ClaimToClose implements NoticeStore.
func (s *SQLStore) ClaimToClose(ctx context.Context, now time.Time, settle time.Duration, limit int) ([]Ref, error) {
	rows, err := s.q.ClaimRunRequestsToClose(ctx, gen.ClaimRunRequestsToCloseParams{Now: now, Settle: interval(settle), Lim: int32(limit)}) //nolint:gosec // a small constant
	if err != nil {
		return nil, fmt.Errorf("claim run requests to close: %w", err)
	}
	out := make([]Ref, len(rows))
	for i, r := range rows {
		out[i] = Ref{OrgID: r.OrgID, ID: r.ID, Status: runrequests.Status(r.Status)}
	}
	return out, nil
}

// ClaimClose implements NoticeStore.
func (s *SQLStore) ClaimClose(ctx context.Context, orgID, id uuid.UUID, now time.Time) (claimed, announced bool, status runrequests.Status, err error) {
	row, err := s.q.ClaimRunRequestClose(db.WithOrgScope(ctx, orgID), gen.ClaimRunRequestCloseParams{OrgID: orgID, ID: id, Now: now})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, false, "", nil
	}
	if err != nil {
		return false, false, "", fmt.Errorf("claim run request close: %w", err)
	}
	return true, row.Announced, runrequests.Status(row.Status), nil
}

// Settings implements NoticeStore.
func (s *SQLStore) Settings(ctx context.Context, orgID uuid.UUID) (Settings, error) {
	return readSettings(db.WithOrgScope(ctx, orgID), s.q, orgID)
}

// Names implements NoticeStore.
func (s *SQLStore) Names(ctx context.Context, orgID uuid.UUID, template, requestedBy, decidedBy *uuid.UUID) (Names, error) {
	row, err := s.q.RunRequestNoticeNames(ctx, gen.RunRequestNoticeNamesParams{
		OrgID: orgID, TemplateID: db.NullUUID(template), RequestedBy: db.NullUUID(requestedBy), DecidedBy: db.NullUUID(decidedBy),
	})
	if err != nil {
		return Names{}, fmt.Errorf("read run request notice names: %w", err)
	}
	return Names{OrgSlug: row.OrgSlug, OrgName: row.OrgName, Template: row.TemplateName, RequestedBy: row.RequestedByName, DecidedBy: row.DecidedByName}, nil
}

// InOrgTx implements NoticeStore.
func (s *SQLStore) InOrgTx(ctx context.Context, orgID uuid.UUID, fn func(tx pgx.Tx) error) error {
	return s.d.WithOrg(ctx, orgID, fn)
}

// LockStatus implements NoticeStore.
func (s *SQLStore) LockStatus(ctx context.Context, tx pgx.Tx, orgID, id uuid.UUID, now time.Time) (string, bool, error) {
	row, err := gen.New(tx).LockRunRequestForNotice(ctx, gen.LockRunRequestForNoticeParams{OrgID: orgID, ID: id, Now: now})
	if err != nil {
		return "", false, fmt.Errorf("lock run request for notice: %w", err)
	}
	return row.Status, row.Open, nil
}

// SettingsIn implements NoticeStore.
func (s *SQLStore) SettingsIn(ctx context.Context, tx pgx.Tx, orgID uuid.UUID) (Settings, error) {
	return readSettings(ctx, gen.New(tx), orgID)
}
