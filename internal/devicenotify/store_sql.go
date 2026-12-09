package devicenotify

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/noixdev/pulsix/internal/alertroutes"
	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/requestnotify"
)

// SQLStore implements Store and NoticeStore on the shared *db.DB.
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
	row, err := q.GetDeviceNotifySettings(ctx, orgID)
	if errors.Is(err, pgx.ErrNoRows) {
		return Settings{}, nil
	}
	if err != nil {
		return Settings{}, fmt.Errorf("get device notification setting: %w", err)
	}
	out := Settings{}
	if row.RotationID.Valid {
		out.Rotation = &requestnotify.RotationRef{ID: uuid.UUID(row.RotationID.Bytes), Name: row.RotationName}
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
	chans, err := q.ListDeviceNotifyChannels(ctx, orgID)
	if err != nil {
		return Settings{}, fmt.Errorf("list device notification channels: %w", err)
	}
	for _, c := range chans {
		out.Channels = append(out.Channels, requestnotify.ChannelRef{ID: c.ID, Name: c.Name, Kind: c.Kind, Enabled: c.Enabled})
	}
	return out, nil
}

// PutSettings implements Store: the setting and its channels in one
// transaction.
func (s *SQLStore) PutSettings(ctx context.Context, orgID uuid.UUID, in Input) error {
	return s.d.WithOrg(ctx, orgID, func(tx pgx.Tx) error {
		q := gen.New(tx)
		before, err := readSettings(ctx, q, orgID)
		if err != nil {
			return err
		}
		p := gen.UpsertDeviceNotifySettingsParams{OrgID: orgID, RotationID: db.NullUUID(in.RotationID)}
		if w := in.Window; w != nil {
			secs := int32(w.Duration / time.Second) //nolint:gosec // Validate bounds it to the cron's own gap
			p.WindowCron, p.WindowDurationSeconds, p.WindowTimezone = &w.Cron, &secs, &w.Timezone
		}
		err = q.UpsertDeviceNotifySettings(ctx, p)
		if db.IsForeignKeyViolation(err) {
			return fmt.Errorf("%w: unknown rotation %s", ErrInvalidInput, in.RotationID)
		}
		if err != nil {
			return fmt.Errorf("store device notification setting: %w", err)
		}
		if err := q.DeleteDeviceNotifyChannels(ctx, orgID); err != nil {
			return fmt.Errorf("clear device notification channels: %w", err)
		}
		for _, ch := range in.Channels {
			err := q.InsertDeviceNotifyChannel(ctx, gen.InsertDeviceNotifyChannelParams{OrgID: orgID, ChannelID: ch})
			if db.IsForeignKeyViolation(err) {
				return fmt.Errorf("%w: unknown channel %s", ErrInvalidInput, ch)
			}
			if err != nil {
				return fmt.Errorf("store device notification channel: %w", err)
			}
		}
		// Devices that waited while nobody could be told are announced
		// once someone can (fix round 1, finding 7): only on the change
		// from reaching nobody to reaching someone, judged before and
		// after the write in this transaction, so saving a setting that
		// already reached someone re-announces nothing (fix round 2,
		// finding B).
		if before.ReachesAnyone() {
			return nil
		}
		after, err := readSettings(ctx, q, orgID)
		if err != nil {
			return err
		}
		if after.ReachesAnyone() {
			if err := q.ResetDevicesAnnounced(ctx, orgID); err != nil {
				return fmt.Errorf("count the waiting devices anew: %w", err)
			}
		}
		return nil
	})
}

// Candidates implements NoticeStore.
func (s *SQLStore) Candidates(ctx context.Context, limit int) ([]uuid.UUID, error) {
	ids, err := s.q.DeviceNotifyCandidates(ctx, int32(limit)) //nolint:gosec // a small constant
	if err != nil {
		return nil, fmt.Errorf("list device notification candidates: %w", err)
	}
	return ids, nil
}

// InOrgTx implements NoticeStore.
func (s *SQLStore) InOrgTx(ctx context.Context, orgID uuid.UUID, fn func(tx pgx.Tx) error) error {
	return s.d.WithOrg(ctx, orgID, fn)
}

// LockState implements NoticeStore.
func (s *SQLStore) LockState(ctx context.Context, tx pgx.Tx, orgID uuid.UUID) (State, bool, error) {
	q := gen.New(tx)
	if err := q.EnsureDeviceNotifyState(ctx, orgID); err != nil {
		return State{}, false, fmt.Errorf("create device notification state: %w", err)
	}
	r, err := q.LockDeviceNotifyState(ctx, orgID)
	if errors.Is(err, pgx.ErrNoRows) {
		return State{}, false, nil
	}
	if err != nil {
		return State{}, false, fmt.Errorf("lock device notification state: %w", err)
	}
	return State{Seq: int(r.Seq), FirstSeq: int(r.FirstSeq), Open: r.Open, AnnouncedAt: db.TimePtr(r.AnnouncedAt)}, true, nil
}

// Counts implements NoticeStore.
func (s *SQLStore) Counts(ctx context.Context, tx pgx.Tx, orgID uuid.UUID) (int, int, error) {
	r, err := gen.New(tx).CountDeviceNotifyWaiting(ctx, orgID)
	if err != nil {
		return 0, 0, fmt.Errorf("count waiting devices: %w", err)
	}
	return int(r.Waiting), int(r.Unannounced), nil
}

// MarkAnnounced implements NoticeStore.
func (s *SQLStore) MarkAnnounced(ctx context.Context, tx pgx.Tx, orgID uuid.UUID) error {
	if err := gen.New(tx).MarkDevicesAnnounced(ctx, orgID); err != nil {
		return fmt.Errorf("mark devices announced: %w", err)
	}
	return nil
}

// SaveState implements NoticeStore.
func (s *SQLStore) SaveState(ctx context.Context, tx pgx.Tx, orgID uuid.UUID, st State) error {
	err := gen.New(tx).UpdateDeviceNotifyState(ctx, gen.UpdateDeviceNotifyStateParams{
		OrgID: orgID, Seq: int32(st.Seq), FirstSeq: int32(st.FirstSeq), Open: st.Open, AnnouncedAt: db.NullTime(st.AnnouncedAt), //nolint:gosec // counts of messages
	})
	if err != nil {
		return fmt.Errorf("save device notification state: %w", err)
	}
	return nil
}

// SettingsIn implements NoticeStore.
func (s *SQLStore) SettingsIn(ctx context.Context, tx pgx.Tx, orgID uuid.UUID) (Settings, error) {
	return readSettings(ctx, gen.New(tx), orgID)
}

// OrgNames implements NoticeStore.
func (s *SQLStore) OrgNames(ctx context.Context, tx pgx.Tx, orgID uuid.UUID) (string, string, error) {
	r, err := gen.New(tx).DeviceNotifyOrgNames(ctx, orgID)
	if err != nil {
		return "", "", fmt.Errorf("read organization names: %w", err)
	}
	return r.Slug, r.Name, nil
}
