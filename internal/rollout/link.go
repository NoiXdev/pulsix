package rollout

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/hosts"
)

// Bounds of a link's settings (plan R10).
const (
	MaxNameLen        = 64
	MaxDisplayNameLen = 100
	MaxDevices        = 10000
	MaxTags           = 20
	MaxLifetime       = 365 * 24 * time.Hour
	// DefaultTagKey is the key of the tag a link gives its devices when
	// none is set: rollout=<link name>.
	DefaultTagKey = "rollout"
)

// Tag is one tag a link gives every device it enrols.
type Tag struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// Link is a rollout link as the Agents page lists it.
type Link struct {
	ID              uuid.UUID
	OrgID           uuid.UUID
	Name            string
	DisplayName     string
	ZoneID          uuid.UUID
	ZoneName        string
	Tags            []Tag
	NeedsApproval   bool
	AllowProbing    bool
	MaxDevices      int
	DevicesEnrolled int
	// Waiting is how many of its devices wait for approval.
	Waiting   int
	ExpiresAt time.Time
	RevokedAt *time.Time
	CreatedBy *uuid.UUID
	CreatedAt time.Time
}

// State is a link's state at now: active, expired, full or revoked.
func (l Link) State(now time.Time) string {
	switch {
	case l.RevokedAt != nil:
		return "revoked"
	case !now.Before(l.ExpiresAt):
		return "expired"
	case l.DevicesEnrolled >= l.MaxDevices:
		return "full"
	}
	return "active"
}

// LinkInput is what a person submits for a new link. Tags nil gives the
// default tag rollout=<name>; an empty list gives none.
type LinkInput struct {
	Name          string
	DisplayName   string
	ZoneID        uuid.UUID
	Tags          *[]Tag
	NeedsApproval bool
	AllowProbing  bool
	MaxDevices    int
	ExpiresAt     time.Time
	CreatedBy     *uuid.UUID
}

// CreateLink validates and stores a new link. Rollout must be available
// (ErrUnavailable); an unknown zone is ErrInvalidInput.
func (s *Service) CreateLink(ctx context.Context, orgID uuid.UUID, in LinkInput) (Link, error) {
	if st := s.Status(); !st.Available {
		return Link{}, fmt.Errorf("%w: %s", ErrUnavailable, reasonText[st.Reason])
	}
	l, err := s.validate(in)
	if err != nil {
		return Link{}, err
	}
	id, err := uuid.NewV7FromReader(s.rand)
	if err != nil {
		return Link{}, fmt.Errorf("link id: %w", err)
	}
	l.ID, l.OrgID = id, orgID
	return s.store.CreateLink(ctx, l)
}

// validate checks a link's settings and fills the defaults.
func (s *Service) validate(in LinkInput) (Link, error) {
	name, display := strings.TrimSpace(in.Name), strings.TrimSpace(in.DisplayName)
	var problems []string
	if err := checkText("name", name, MaxNameLen); err != "" {
		problems = append(problems, err)
	}
	if err := checkText("display_name", display, MaxDisplayNameLen); err != "" {
		problems = append(problems, err)
	}
	if in.ZoneID == uuid.Nil {
		problems = append(problems, "zone is required")
	}
	if in.MaxDevices < 1 || in.MaxDevices > MaxDevices {
		problems = append(problems, fmt.Sprintf("max_devices must be between 1 and %d", MaxDevices))
	}
	now := s.now()
	if !in.ExpiresAt.After(now) {
		problems = append(problems, "expires_at must be in the future")
	} else if in.ExpiresAt.Sub(now) > MaxLifetime {
		problems = append(problems, "expires_at must be at most 365 days ahead")
	}
	tags := []Tag{{Key: DefaultTagKey, Value: name}}
	if in.Tags != nil {
		tags = append([]Tag{}, *in.Tags...)
	}
	if len(tags) > MaxTags {
		problems = append(problems, fmt.Sprintf("at most %d tags", MaxTags))
	} else if err := hosts.ValidateTags(hostTags(tags)); err != nil {
		problems = append(problems, strings.TrimPrefix(err.Error(), hosts.ErrInvalidInput.Error()+": "))
	}
	if len(problems) > 0 {
		return Link{}, fmt.Errorf("%w: %s", ErrInvalidInput, strings.Join(problems, "; "))
	}
	return Link{
		Name: name, DisplayName: display, ZoneID: in.ZoneID, Tags: tags, NeedsApproval: in.NeedsApproval,
		AllowProbing: in.AllowProbing, MaxDevices: in.MaxDevices, ExpiresAt: in.ExpiresAt, CreatedBy: in.CreatedBy,
	}, nil
}

// checkText reports a problem with a name field: empty, too long, or
// carrying a control character, a format character (Unicode Cf: the bidi
// overrides and isolates, zero-width joiners, direction marks) or a
// private-use one. The display name is what the device's confirmation
// shows beside the manager's host, so nothing may reorder or hide that
// text (fix round 1, finding 10).
func checkText(field, v string, limit int) string {
	if v == "" {
		return field + " is required"
	}
	if utf8.RuneCountInString(v) > limit {
		return fmt.Sprintf("%s must be at most %d characters", field, limit)
	}
	if strings.IndexFunc(v, unicode.IsControl) >= 0 {
		return field + " must not contain control characters"
	}
	if strings.IndexFunc(v, func(r rune) bool { return unicode.In(r, unicode.Cf, unicode.Co) }) >= 0 {
		return field + " must not contain invisible formatting or direction characters"
	}
	return ""
}

// hostTags converts a link's tags for the hosts service.
func hostTags(tags []Tag) []hosts.Tag {
	out := make([]hosts.Tag, len(tags))
	for i, t := range tags {
		out[i] = hosts.Tag{Key: t.Key, Value: t.Value, Source: hosts.TagSourceManual}
	}
	return out
}

// ListLinks is the organization's links, newest first.
func (s *Service) ListLinks(ctx context.Context, orgID uuid.UUID) ([]Link, error) {
	return s.store.ListLinks(ctx, orgID)
}

// GetLink is one link.
func (s *Service) GetLink(ctx context.Context, orgID, id uuid.UUID) (Link, error) {
	return s.store.GetLink(ctx, orgID, id)
}

// RevokeLink ends a link at once: its page and its pairing codes stop
// working, and its enrolment tokens still unused are deleted. Revoking a
// revoked link changes nothing and answers it as it is. changed reports
// whether this call revoked it.
func (s *Service) RevokeLink(ctx context.Context, orgID, id uuid.UUID, by *uuid.UUID) (l Link, changed bool, err error) {
	err = s.store.InTx(ctx, orgID, func(ctx context.Context) error {
		changed, err = s.store.RevokeLink(ctx, orgID, id, by)
		if err != nil || !changed {
			return err
		}
		return s.store.DeleteLinkLeftovers(ctx, orgID, id)
	})
	if err != nil {
		return Link{}, false, err
	}
	l, err = s.store.GetLink(ctx, orgID, id)
	if errors.Is(err, ErrNotFound) && !changed {
		return Link{}, false, ErrNotFound
	}
	return l, changed, err
}

// Store persists links, pairing codes and devices. Methods named for a
// public path (OpenLink, PreviewPairing) run without an organization
// scope: the link id or the code is the lookup key.
type Store interface {
	// InTx runs fn in one write transaction scoped to orgID; the stores
	// fn reaches through its context join it.
	InTx(ctx context.Context, orgID uuid.UUID, fn func(ctx context.Context) error) error

	CreateLink(ctx context.Context, l Link) (Link, error)
	ListLinks(ctx context.Context, orgID uuid.UUID) ([]Link, error)
	// GetLink is ErrNotFound for an unknown link or one of another
	// organization.
	GetLink(ctx context.Context, orgID, id uuid.UUID) (Link, error)
	// RevokeLink sets revoked_at; changed is false when it was set
	// already, ErrNotFound when the link does not exist.
	RevokeLink(ctx context.Context, orgID, id uuid.UUID, by *uuid.UUID) (changed bool, err error)
	// DeleteLinkLeftovers deletes the link's unused enrolment tokens and
	// all its pairing codes.
	DeleteLinkLeftovers(ctx context.Context, orgID, id uuid.UUID) error
	// OpenLink is the link if it is open at now (the manager's time,
	// backlog 2.165), org-unscoped; ErrNotFound otherwise.
	OpenLink(ctx context.Context, id uuid.UUID, now time.Time) (OpenLink, error)

	// CreatePairing stores a code's hash for the link and clears the
	// link's codes stale for a day.
	CreatePairing(ctx context.Context, orgID, linkID, id uuid.UUID, hash []byte, expiresAt time.Time) error
	// PreviewPairing is an unused code of a link, both unexpired and the
	// link open at now, org-unscoped; ErrNotFound otherwise.
	PreviewPairing(ctx context.Context, hash []byte, now time.Time) (Pairing, error)
	// ConsumePairing uses the code in orgID if it is still unused,
	// unexpired and its link open at now; ErrNotFound otherwise.
	ConsumePairing(ctx context.Context, orgID uuid.UUID, hash []byte, now time.Time) (Pairing, error)

	// LockLink reads the link for update with the database's judgement of
	// whether it is open at now.
	LockLink(ctx context.Context, orgID, id uuid.UUID, now time.Time) (l Link, open bool, err error)
	// ConsumeSlot takes one device slot; false when the link is revoked,
	// expired at now or full.
	ConsumeSlot(ctx context.Context, orgID, id uuid.UUID, now time.Time) (bool, error)
	// HostNamesWithPrefix lists the host names equal to name or starting
	// with name-.
	HostNamesWithPrefix(ctx context.Context, orgID uuid.UUID, name string) ([]string, error)
	InsertDevice(ctx context.Context, orgID, hostID, linkID uuid.UUID, approved bool) error

	ListWaiting(ctx context.Context, orgID uuid.UUID) ([]WaitingDevice, error)
	// LockWaiting reads a waiting device for update; ErrNotFound when the
	// host is not a waiting device.
	LockWaiting(ctx context.Context, orgID, hostID uuid.UUID) (WaitingDevice, error)
	Approve(ctx context.Context, orgID, hostID uuid.UUID, by *uuid.UUID) error
}

// OpenLink is what the public page reads of an open link.
type OpenLink struct {
	ID           uuid.UUID
	OrgID        uuid.UUID
	DisplayName  string
	AllowProbing bool
}

// Pairing is a pairing code's link, as a preview or an exchange reads it.
type Pairing struct {
	OrgID        uuid.UUID
	LinkID       uuid.UUID
	ZoneID       uuid.UUID
	DisplayName  string
	AllowProbing bool
	ExpiresAt    time.Time
}
