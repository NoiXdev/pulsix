package maintenance

import (
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"log/slog"
	"time"

	"github.com/google/uuid"
)

// maxOccurrencesPerWindow bounds one window's occurrences in a range (an
// every-minute recurring window over six weeks would be 60 000).
const maxOccurrencesPerWindow = 500

// Store persists windows (org-scoped).
type Store interface {
	Create(ctx context.Context, w Window) (Window, error)
	Get(ctx context.Context, orgID, id uuid.UUID) (Window, error)
	List(ctx context.Context, orgID uuid.UUID) ([]Window, error)
	Update(ctx context.Context, w Window, revision int64) (Window, error)
	Delete(ctx context.Context, orgID, id uuid.UUID) error
	// PublicWindowsForPage lists the public maintenance windows linked to
	// a status page, with only their public words and their timetable
	// (plan 5A-3 R8); a one-off window that ended by now is left out (R15).
	PublicWindowsForPage(ctx context.Context, orgID, pageID uuid.UUID, now time.Time) ([]Window, error)
}

// GroupHosts resolves an inventory group (and its subgroups) into the
// managed hosts in it; the app wires the job scope resolver behind it.
type GroupHosts interface {
	HostsInGroup(ctx context.Context, orgID, groupID uuid.UUID) ([]uuid.UUID, error)
}

// Service manages windows and answers which hosts are in maintenance.
type Service struct {
	store  Store
	groups GroupHosts
	now    func() time.Time
	rand   io.Reader
	log    *slog.Logger
}

// NewService wires the service; nil now, rand and log take defaults.
func NewService(store Store, groups GroupHosts, now func() time.Time, entropy io.Reader, log *slog.Logger) *Service {
	if now == nil {
		now = time.Now
	}
	if entropy == nil {
		entropy = rand.Reader
	}
	if log == nil {
		log = slog.Default()
	}
	return &Service{store: store, groups: groups, now: now, rand: entropy, log: log}
}

func (s *Service) newID() uuid.UUID {
	id, err := uuid.NewV7FromReader(s.rand)
	if err != nil {
		panic(err) //nolint:forbidigo // entropy failure is unrecoverable, like uuid.Must
	}
	return id
}

// Create validates and stores a window.
func (s *Service) Create(ctx context.Context, orgID, actor uuid.UUID, in Input) (Window, error) {
	w, err := normalize(in, s.now())
	if err != nil {
		return Window{}, err
	}
	w.ID, w.OrgID, w.CreatedBy = s.newID(), orgID, &actor
	return s.store.Create(ctx, w)
}

// Update replaces a window when revision is still current. An input
// without a visibility keeps the stored announcement (plan 5A-3 R4); the
// revision check makes the read and the write one consistent step.
func (s *Service) Update(ctx context.Context, orgID, id uuid.UUID, revision int64, in Input) (Window, error) {
	w, err := normalize(in, s.now())
	if err != nil {
		return Window{}, err
	}
	if in.Visibility == "" {
		cur, err := s.store.Get(ctx, orgID, id)
		if err != nil {
			return Window{}, err
		}
		if cur.Visibility == VisibilityPublic && w.Reason != ReasonMaintenance {
			return Window{}, fmt.Errorf("%w: a public window must stay a maintenance window; make it internal first", ErrInvalidInput)
		}
		// The words are covered by the revision; the links are not, so the
		// store keeps them inside its own transaction (R16).
		w.Visibility, w.PublicTitle, w.PublicText, w.KeepPages = cur.Visibility, cur.PublicTitle, cur.PublicText, true
	}
	w.ID, w.OrgID = id, orgID
	return s.store.Update(ctx, w, revision)
}

func (s *Service) Get(ctx context.Context, orgID, id uuid.UUID) (Window, error) {
	return s.store.Get(ctx, orgID, id)
}

// List returns the organization's windows and which of them are active
// right now.
func (s *Service) List(ctx context.Context, orgID uuid.UUID) ([]Window, map[uuid.UUID]bool, error) {
	windows, err := s.store.List(ctx, orgID)
	if err != nil {
		return nil, nil, err
	}
	now := s.now()
	active := map[uuid.UUID]bool{}
	for _, w := range windows {
		if ok, err := ActiveAt(w, now); err == nil && ok {
			active[w.ID] = true
		}
	}
	return windows, active, nil
}

func (s *Service) Delete(ctx context.Context, orgID, id uuid.UUID) error {
	return s.store.Delete(ctx, orgID, id)
}

// HostsInMaintenance returns the subset of hostIDs that an active window
// with Reason == ReasonMaintenance covers at the instant at: an
// organization window covers every host, a group window the managed hosts
// of the group and its subgroups. This answers the schedules' maintenance
// guard (spec §6), whose contract is fail-closed: a stored window that no
// longer evaluates — a hand-edited row, or one that predates a validation
// change; Create/Update never accept an invalid cron or timezone — fails
// the whole call instead of being silently ignored, naming the window so
// the caller can log the detail. List's "active now" display and
// OccurrencesBetween's calendar stay best-effort and skip such a window
// instead, since neither is a safety guard.
//
// The reason filter is what keeps v0.4a's alert silencing out of this
// answer (v0.4a final review, Important): a silence window says "do not
// notify", a maintenance window says "work is happening here". Without
// the filter, silencing an alert also paused every scheduled Ansible run
// whose guard is skip or exclude_hosts — an operator muting a noisy disk
// alert would silently stop that host's patching, with the run log saying
// only "skipped_maintenance".
//
// Two consumers now read maintenance windows and they resolve a GROUP
// target differently, deliberately (backlog 4.30, settled here rather
// than left as a divergence nobody wrote down): this one covers only the
// MANAGED hosts of an inventory group, because a run that cannot touch an
// unmanaged host has no reason to be guarded on its account; alerts'
// suppression CTE (queries/alerts.sql, ListMaintenanceWindowsForHost)
// covers every member, because an unmanaged host still reports checks and
// still raises alerts. Each answer is right for its own question; neither
// should be changed to match the other.
func (s *Service) HostsInMaintenance(ctx context.Context, orgID uuid.UUID, hostIDs []uuid.UUID, at time.Time) (map[uuid.UUID]bool, error) {
	windows, err := s.store.List(ctx, orgID)
	if err != nil {
		return nil, err
	}
	covered := map[uuid.UUID]bool{}
	all := false
	for _, w := range windows {
		if reasonOrDefault(w.Reason) != ReasonMaintenance {
			// Skipped before ActiveAt, not after: a silence window is not
			// this guard's business at all, so a broken cron on one must
			// not fail a run that it could never have covered either way.
			//
			// Read through reasonOrDefault (store_sql.go) rather than
			// compared raw, so an unset Reason keeps meaning what
			// normalize and the column's own DEFAULT already make it mean
			// — maintenance. That is also the fail-closed direction for a
			// guard: the only reason that stops guarding a run is the one
			// explicitly named as not being about running anything.
			continue
		}
		active, err := ActiveAt(w, at)
		if err != nil {
			return nil, fmt.Errorf("evaluate maintenance window %s: %w", w.ID, err)
		}
		if !active {
			continue
		}
		switch w.TargetKind {
		case TargetOrg:
			all = true
		case TargetHost:
			covered[*w.TargetID] = true
		case TargetGroup:
			members, err := s.groups.HostsInGroup(ctx, orgID, *w.TargetID)
			if err != nil {
				return nil, fmt.Errorf("resolve maintenance group %s: %w", w.TargetID, err)
			}
			for _, h := range members {
				covered[h] = true
			}
		case TargetMonitoringGroup, TargetCluster:
			// Monitoring notions: they mute alerts, they guard no run
			// (backlog 3.133a for the cluster).
		}
	}
	out := map[uuid.UUID]bool{}
	for _, h := range hostIDs {
		if all || covered[h] {
			out[h] = true
		}
	}
	return out, nil
}

// OccurrencesBetween lists every window's stretches overlapping
// [from, to), ordered by start. The second result says that at least one
// window hit its per-window cap, so the caller can say so rather than
// present a partial answer as a complete one (final review, Important #3).
func (s *Service) OccurrencesBetween(ctx context.Context, orgID uuid.UUID, from, to time.Time) ([]Occurrence, bool, error) {
	windows, err := s.store.List(ctx, orgID)
	if err != nil {
		return nil, false, err
	}
	var out []Occurrence
	truncated := false
	for _, w := range windows {
		occ, capped, err := Occurrences(w, from, to, maxOccurrencesPerWindow)
		if err != nil {
			s.log.ErrorContext(ctx, "maintenance window does not evaluate; leaving it out of the calendar", "window", w.ID, "org", orgID, "err", err)
			continue
		}
		truncated = truncated || capped
		out = append(out, occ...)
	}
	sortOccurrences(out)
	return out, truncated, nil
}
