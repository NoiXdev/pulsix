// Package checks implements the manager-side model of the monitoring check
// pipeline (v0.3b-1, spec docs/superpowers/specs/2026-09-27-v0.3b-checks-
// design.md): what is measured, and where. This task adds monitoring
// groups — a named, saved host-tag selector with a priority, used both to
// bind check definitions to a set of hosts and to break ties when more
// than one group's definitions apply to the same host (the resolver,
// "Resolution": higher priority wins, an older group breaks a tie). Check
// definitions, the resolver and sample storage are later tasks that extend
// the Service, Store and Option this file establishes, in the same
// package.
package checks

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/checkplugins"
)

// Sentinel errors mapped to HTTP status by the transport layer, the same
// shape every other domain service in this codebase uses.
var (
	// ErrInvalidInput means the caller-supplied value itself is malformed
	// — an empty or over-long name, an out-of-range priority, or a
	// selector internal/hosts/selector cannot parse — never a store
	// failure.
	ErrInvalidInput = errors.New("invalid input")
	// ErrNotFound means no genuine row exists for the given (org, id) pair
	// — a group that does not exist, or belongs to a different
	// organization; the two read the same, so a group in another org
	// stays invisible rather than merely forbidden.
	ErrNotFound = errors.New("not found")
	// ErrNameTaken means a group name already exists within the
	// organization (the unique (org_id, name) constraint).
	ErrNameTaken = errors.New("name already in use")
	// ErrKeyTaken means a check definition's key already exists at the
	// same (org, binding_kind, group, host) scope — the unique
	// (org_id, binding_kind, group_id, host_id, key) NULLS NOT DISTINCT
	// constraint definitions.go's Store extension enforces.
	ErrKeyTaken = errors.New("key already in use at this scope")
	// ErrForbidden means the request is well-formed but refused because of
	// who the resource belongs to, not because of anything the request
	// could change — spec v0.2f decision 6's own case: deleting a projected
	// check definition from inside an organization. repos.ErrForbidden's
	// own doc comment, unchanged reasoning: no edit to the request would
	// ever make it succeed, which is what sets this apart from
	// ErrInvalidInput.
	ErrForbidden = errors.New("forbidden")
	// ErrConflict means a monitoring group cannot be deleted because check
	// definitions name it as a vantage point; the error is a
	// *GroupInUseError carrying their keys.
	ErrConflict = errors.New("monitoring group in use")
)

// GroupInUseError is DeleteGroup's refusal of a group check definitions
// name in vantage_groups (backlog 3.13a): Keys are their check keys,
// sorted and de-duplicated. It matches ErrConflict.
type GroupInUseError struct{ Keys []string }

func (e *GroupInUseError) Error() string {
	return ErrConflict.Error() + ": the checks " + strings.Join(e.Keys, ", ") + " probe from it"
}

// Unwrap makes errors.Is(err, ErrConflict) hold.
func (e *GroupInUseError) Unwrap() error { return ErrConflict }

// maxGroupNameRunes bounds a group's name, the same shape maintenance
// windows use for theirs.
const maxGroupNameRunes = 100

// Group is a named, saved host-tag selector with a priority. ParentID and
// Mode place it in its organization's tree (backlog 4.1a): a group with a
// parent has a Mode, a top-level group has neither.
type Group struct {
	ID, OrgID            uuid.UUID
	Name, Selector       string
	Priority             int
	ParentID             *uuid.UUID
	Mode                 MembershipMode
	CreatedAt, UpdatedAt time.Time
}

// Parent is the group's parent id, uuid.Nil at the top level.
func (g Group) Parent() uuid.UUID {
	if g.ParentID == nil {
		return uuid.Nil
	}
	return *g.ParentID
}

// MembershipMode is how a child group's own selector and added hosts relate
// to its parent's (backlog 4.1a).
type MembershipMode string

const (
	// ModeNone is a top-level group's: it has no parent.
	ModeNone MembershipMode = ""
	// ModeWithinParent filters the child's selector and added hosts to its
	// parent's direct members (the default for a group with a parent).
	ModeWithinParent MembershipMode = "within_parent"
	// ModeIndependent lets the child's selector and added hosts decide on
	// their own.
	ModeIndependent MembershipMode = "independent"
)

// GroupInput is the caller-supplied shape for creating or replacing a
// group. ParentID nil makes it top level; Mode is only valid with a parent
// and defaults to ModeWithinParent there. On an update, KeepParent and
// KeepMode keep the stored parent and mode instead (a request that left
// them out, pre-review ruling 2); a kept mode is cleared at the top level.
// A create ignores both.
type GroupInput struct {
	Name       string
	Selector   string
	Priority   int
	ParentID   *uuid.UUID
	Mode       MembershipMode
	KeepParent bool
	KeepMode   bool
}

// HostMatcher resolves a selector expression to the ids of the hosts in
// orgID it currently matches. internal/hosts satisfies it — Service.
// QueryHosts adapted to take the raw selector text instead of a parsed
// selector.Selector — so this package depends on the port only, never on
// the hosts service surface, and stays drivable from a fake in tests.
// Both the monitoring-group editor's live preview (Service.Preview below)
// and the resolver's expansion of a group into hosts share the one
// implementation wired behind this port.
type HostMatcher interface {
	MatchingHosts(ctx context.Context, orgID uuid.UUID, selector string) ([]uuid.UUID, error)
}

// HostRoster tells the resolver (resolver.go) which hosts in an
// organization are currently monitored — the only hosts any binding ever
// resolves to a non-empty set for ("Resolution": "Only hosts with
// monitored = true resolve to a non-empty set"). internal/hosts
// (hosts.Service.ListHosts filtered to Monitored = true) satisfies it.
//
// This is a second narrow port, deliberately not folded into HostMatcher
// or Store: HostMatcher answers "which hosts does this selector match"
// (a per-group question, used by Preview too); Store persists this
// package's own rows and every method on it must be satisfiable by
// SQLStore, which nothing here requires touching. Like HostMatcher, this
// package keeps no Go-level dependency on the hosts service surface, and
// production wiring is deferred to whichever task wires HostMatcher's own
// adapter — a Service built without WithHostRoster refuses to resolve,
// the same fail-closed posture Preview takes without WithMatcher.
type HostRoster interface {
	// MonitoredHosts returns the ids of every host in orgID with
	// monitored = true. Order is not significant — the resolver treats
	// the result as a set and sorts whatever it derives from it before
	// that ordering matters (ResolvedSet.Checks, ResolveOrg's version).
	MonitoredHosts(ctx context.Context, orgID uuid.UUID) ([]uuid.UUID, error)
}

// Store persists monitoring groups (org-scoped).
type Store interface {
	Create(ctx context.Context, g Group) (Group, error)
	List(ctx context.Context, orgID uuid.UUID) ([]Group, error)
	// Update replaces every mutable column (Name, Selector, Priority) of
	// the group identified by (g.OrgID, g.ID); ErrNotFound if no such row
	// exists.
	Update(ctx context.Context, g Group) (Group, error)
	// Delete removes the group identified by (orgID, id); ErrNotFound if
	// no such row exists.
	Delete(ctx context.Context, orgID, id uuid.UUID) error

	// Manual entries (backlog 4.1, group_members.go). ListGroupMembers
	// returns every entry of orgID's groups. SetGroupMember adds or
	// replaces the one entry of (m.GroupID, m.HostID) and reports whether
	// it wrote anything (false when the host already had m.Mode); a group
	// or host that is not m.OrgID's is ErrNotFound. DeleteGroupMember
	// removes it; ErrNotFound if there is none.
	ListGroupMembers(ctx context.Context, orgID uuid.UUID) ([]GroupMember, error)
	SetGroupMember(ctx context.Context, m GroupMember) (GroupMember, bool, error)
	DeleteGroupMember(ctx context.Context, orgID, groupID, hostID uuid.UUID) error

	// Definitions (Task 2, definitions.go): check_definitions rows, the
	// same (org, id) scoping discipline as the group methods above.
	CreateDefinition(ctx context.Context, d Definition) (Definition, error)
	// GetDefinition looks up the definition identified by (orgID, id);
	// ErrNotFound if no such row exists. UpdateDefinition needs it to see
	// a seeded row's current key and plugin before deciding whether the
	// caller's input may replace them.
	GetDefinition(ctx context.Context, orgID, id uuid.UUID) (Definition, error)
	ListDefinitions(ctx context.Context, orgID uuid.UUID) ([]Definition, error)
	// UpdateDefinition replaces every mutable column of the definition
	// identified by (d.OrgID, d.ID); ErrNotFound if no such row exists.
	UpdateDefinition(ctx context.Context, d Definition) (Definition, error)
	// DeleteDefinition removes the definition identified by (orgID, id);
	// ErrNotFound if no such row exists.
	DeleteDefinition(ctx context.Context, orgID, id uuid.UUID) error

	// RecordObservations (Task 4, samples.go) writes obs — already
	// validated by the service (plausibility window, well-shaped
	// value/label/err) — in one transaction: check_samples rows inserted,
	// check_current rows upserted, both committing together. It applies
	// the two rejection rules that need the database, each counted rather
	// than failing the rest of the batch: an Observation whose HostID
	// does not belong to orgID (UnknownHost), and one for a tuple new to
	// a host that already holds MaxTuplesPerHost tuples (OverCap). Only
	// Accepted, UnknownHost and OverCap are set, and they sum to len(obs).
	RecordObservations(ctx context.Context, orgID uuid.UUID, obs []Observation) (Ingest, error)
	// CurrentForHost returns hostID's latest known value per (check_key,
	// item, metric). Ingest never deletes a row (Current's own doc
	// comment), so an item that stopped being reported is still listed,
	// however stale its At, until a forget or the expiry removes it.
	CurrentForHost(ctx context.Context, orgID, hostID uuid.UUID) ([]Current, error)
	// SeriesForHost returns metric's samples for hostID's (checkKey, item)
	// in [from, to), downsampled server-side into at most buckets points.
	SeriesForHost(ctx context.Context, orgID, hostID uuid.UUID, checkKey, item, metric string, from, to time.Time, buckets int) (Series, error)
	// ItemsOverlayForHost and ItemsAggregateForHost (backlog 3.164,
	// item_series.go) read one metric across every named item of a check,
	// on SeriesForHost's grid.
	ItemsOverlayForHost(ctx context.Context, orgID, hostID uuid.UUID, q ItemsQuery) (ItemsOverlay, error)
	ItemsAggregateForHost(ctx context.Context, orgID, hostID uuid.UUID, q ItemsQuery) (ItemsAggregate, error)

	// ForgetItem (backlog 3.12b, forget.go) forgets ref in one transaction
	// of its own: it takes the host's evaluation lock, asks steps.Proceed
	// (when set), deletes the item's current values, rule states and
	// state-change history for every metric, marks the host for
	// re-evaluation and runs steps.Within on the same transaction. It
	// reports false — with nothing changed — when Proceed declined or no
	// current row was deleted.
	ForgetItem(ctx context.Context, ref ItemRef, steps ForgetSteps) (bool, error)
	// ItemsOfCheck lists the items one check key of a host has current
	// values for (backlog 3.133).
	ItemsOfCheck(ctx context.Context, orgID, hostID uuid.UUID, checkKey string) ([]string, error)
	// ExpiredItems lists up to limit items, across every organization,
	// whose newest reading is older than cutoff while their host has a
	// reading newer than that item's newest plus period — oldest first.
	ExpiredItems(ctx context.Context, cutoff time.Time, period time.Duration, limit int) ([]ItemRef, error)
	// ForgetMetric (backlog 3.88, forget_metric.go) is ForgetItem for one
	// metric of the item: the same lock order, the metric's current
	// value, rule state and state-change history deleted, the item's
	// discovery row kept. It reports false — with nothing changed — when
	// Proceed declined or no current row was deleted.
	ForgetMetric(ctx context.Context, ref MetricRef, steps MetricForgetSteps) (bool, error)
	// ExpiredMetrics lists up to limit metrics, across every
	// organization, whose reading is older than their own item's newest
	// by more than period — oldest first.
	ExpiredMetrics(ctx context.Context, period time.Duration, limit int) ([]MetricRef, error)
}

// Service manages monitoring groups. Later tasks (check definitions, the
// resolver, sample storage) extend it in the same package. It carries no
// clock: nothing here validates against "now" (unlike, say, maintenance's
// cron windows), so CreatedAt/UpdatedAt are left for the store to stamp —
// SQLStore relies on the columns' own DEFAULT now() and reports back
// whatever the database actually wrote, the same way maintenance.Window
// and agents.Token do.
type Service struct {
	store      Store
	matcher    HostMatcher
	hostRoster HostRoster
	// localChecks is what hosts' agents reported about the checks defined
	// in their agent.yaml (localchecks.go); nil resolves none.
	localChecks LocalCheckSource
	alerts      AlertCloser
	rand        io.Reader
	now         func() time.Time
	// offsets is what ingest learned about each host's clock, kept in
	// this process for the host page to read back (skew.go).
	offsets *clockOffsets
	// probeWrites is the operator's PULSIX_PROBE_WRITE_METHODS: whether a
	// definition may make the manager send a state-changing request
	// (RefuseWrites). Off unless WithProbeWrites turns it on.
	probeWrites bool
	// resolveCache is the heartbeat resolve's cache of organizations'
	// inputs (resolve_cache.go, backlog 3.19); nil without
	// WithResolveCache.
	resolveCache *resolveCache
}

// WithProbeWrites sets whether definitions may send state-changing
// requests (an http check's POST, PUT, PATCH, DELETE or body), the
// manager's PULSIX_PROBE_WRITE_METHODS. Without it they are refused.
func WithProbeWrites(allowed bool) Option { return func(s *Service) { s.probeWrites = allowed } }

// Option configures a Service.
type Option func(*Service)

// WithMatcher wires the host-selector port Preview and the resolver
// (resolver.go) need; a Service built without it refuses Preview or a
// resolve that actually needs to expand a group rather than reaching into
// a nil interface.
func WithMatcher(m HostMatcher) Option { return func(s *Service) { s.matcher = m } }

// WithHostRoster wires the monitored-hosts port the resolver needs; a
// Service built without it refuses ResolveHost/ResolveOrg outright (see
// HostRoster's own doc comment).
func WithHostRoster(r HostRoster) Option { return func(s *Service) { s.hostRoster = r } }

// WithRand injects the entropy source for ids.
func WithRand(r io.Reader) Option { return func(s *Service) { s.rand = r } }

// WithClock injects the clock RecordObservations (samples.go) checks the
// plausibility window against; time.Now is the default. Tests pin the
// window's exact boundaries against a fixed clock.
func WithClock(now func() time.Time) Option { return func(s *Service) { s.now = now } }

// NewService wires the store; Preview needs WithMatcher.
func NewService(store Store, opts ...Option) *Service {
	s := &Service{store: store, rand: rand.Reader, now: time.Now, offsets: newClockOffsets()}
	for _, o := range opts {
		o(s)
	}
	return s
}

func (s *Service) newID() uuid.UUID {
	id, err := uuid.NewV7FromReader(s.rand)
	if err != nil {
		panic(err) //nolint:forbidigo // entropy failure is unrecoverable, like uuid.Must
	}
	return id
}

// normalize validates in into a group's mutable fields (Name, Selector,
// Priority); id, org and the timestamps are the caller's. The selector is
// validated by parsing it — an unparseable expression is ErrInvalidInput
// with the parser's own message, never stored (the parsed value itself is
// discarded; only the source text is kept, so a group's selector reads
// back exactly as it was typed). An empty selector is a group of manually
// added hosts only (backlog 4.1) and matches no host.
func normalize(in GroupInput) (Group, error) {
	var g Group
	name := strings.TrimSpace(in.Name)
	if name == "" || utf8.RuneCountInString(name) > maxGroupNameRunes {
		return g, fmt.Errorf("%w: name must be 1-%d characters", ErrInvalidInput, maxGroupNameRunes)
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return g, fmt.Errorf("%w: name must not contain control characters", ErrInvalidInput)
		}
	}
	if in.Priority < math.MinInt32 || in.Priority > math.MaxInt32 {
		return g, fmt.Errorf("%w: priority must fit in a 32-bit integer", ErrInvalidInput)
	}
	sel := strings.TrimSpace(in.Selector)
	if err := validateSelector(sel); err != nil {
		return g, err
	}
	g.Name, g.Selector, g.Priority = name, sel, in.Priority
	return g, nil
}

// CreateGroup validates in and stores a new monitoring group. A parent
// must be a group of the organization; the new group may not make the
// tree deeper than MaxGroupDepth (backlog 4.1a).
func (s *Service) CreateGroup(ctx context.Context, orgID uuid.UUID, in GroupInput) (Group, error) {
	return s.writeGroup(ctx, orgID, uuid.Nil, in)
}

// UpdateGroup validates in and replaces the group identified by
// (orgID, id), its place in the tree included: a cycle or a depth over
// MaxGroupDepth is ErrInvalidInput.
func (s *Service) UpdateGroup(ctx context.Context, orgID, id uuid.UUID, in GroupInput) (Group, error) {
	return s.writeGroup(ctx, orgID, id, in)
}

// writeGroup is CreateGroup (id uuid.Nil) and UpdateGroup. The place is
// checked against the organization's groups for a readable refusal;
// migration 00168's tree guard checks it again under a per-organization
// lock in the writing transaction, which is what holds against a race.
func (s *Service) writeGroup(ctx context.Context, orgID, id uuid.UUID, in GroupInput) (Group, error) {
	g, err := normalize(in)
	if err != nil {
		return Group{}, err
	}
	groups, err := s.store.List(ctx, orgID)
	if err != nil {
		return Group{}, err
	}
	if id != uuid.Nil && (in.KeepParent || in.KeepMode) {
		i := slices.IndexFunc(groups, func(x Group) bool { return x.ID == id })
		if i < 0 {
			return Group{}, ErrNotFound
		}
		if in.KeepParent {
			in.ParentID = groups[i].ParentID
		}
		if in.KeepMode {
			in.Mode = groups[i].Mode
			if in.ParentID == nil {
				in.Mode = ModeNone
			}
		}
	}
	if g.Mode, err = normalizePlace(groups, id, in.ParentID, in.Mode); err != nil {
		return Group{}, err
	}
	g.OrgID = orgID
	if in.ParentID != nil {
		parent := *in.ParentID
		g.ParentID = &parent
	}
	if id == uuid.Nil {
		g.ID = s.newID()
		return s.store.Create(ctx, g)
	}
	g.ID = id
	return s.store.Update(ctx, g)
}

// DeleteGroup removes the group identified by (orgID, id).
//
// A group some check definition of the organization names in
// vantage_groups is refused with a *GroupInUseError (ErrConflict).
func (s *Service) DeleteGroup(ctx context.Context, orgID, id uuid.UUID) error {
	keys, err := s.vantageKeys(ctx, orgID, id)
	if err != nil {
		return err
	}
	if len(keys) > 0 {
		return &GroupInUseError{Keys: keys}
	}
	return s.store.Delete(ctx, orgID, id)
}

// vantageKeys returns the sorted, de-duplicated keys of the organization's
// definitions that name group id as a vantage point.
func (s *Service) vantageKeys(ctx context.Context, orgID, id uuid.UUID) ([]string, error) {
	defs, err := s.store.ListDefinitions(ctx, orgID)
	if err != nil {
		return nil, fmt.Errorf("list definitions to check vantage groups: %w", err)
	}
	var keys []string
	for _, d := range defs {
		if slices.Contains(checkplugins.VantageOf(d.Params).Groups, id) {
			keys = append(keys, d.Key)
		}
	}
	slices.Sort(keys)
	return slices.Compact(keys), nil
}

// refuseUnknownVantageGroups refuses params naming a vantage group that is
// not a monitoring group of the organization.
func (s *Service) refuseUnknownVantageGroups(ctx context.Context, orgID uuid.UUID, params map[string]any) error {
	want := checkplugins.VantageOf(params).Groups
	if len(want) == 0 {
		return nil
	}
	groups, err := s.store.List(ctx, orgID)
	if err != nil {
		return fmt.Errorf("list groups to check vantage groups: %w", err)
	}
	for _, id := range want {
		if !slices.ContainsFunc(groups, func(g Group) bool { return g.ID == id }) {
			return fmt.Errorf("%w: vantage_groups names an unknown monitoring group", ErrInvalidInput)
		}
	}
	return nil
}

// ListGroups returns orgID's monitoring groups.
func (s *Service) ListGroups(ctx context.Context, orgID uuid.UUID) ([]Group, error) {
	return s.store.List(ctx, orgID)
}

// GetGroup returns the single group identified by (orgID, id), or
// ErrNotFound when the organization has no such group — including when it
// belongs to another organization, which reads exactly the same (see
// ErrNotFound's own doc comment).
//
// It is a filter over List rather than a Store method of its own: an
// organization's monitoring groups are a short, already-org-scoped list
// (they exist to be enumerated in a selector editor), the resolver loads
// all of them for every single resolve anyway, and adding a
// GetMonitoringGroup query would mean a second SQL path that could answer
// differently from the one every other read here already goes through.
func (s *Service) GetGroup(ctx context.Context, orgID, id uuid.UUID) (Group, error) {
	groups, err := s.store.List(ctx, orgID)
	if err != nil {
		return Group{}, err
	}
	for _, g := range groups {
		if g.ID == id {
			return g, nil
		}
	}
	return Group{}, ErrNotFound
}

// GroupsForHost returns the monitoring groups in orgID hostID is in now
// (selector matches + added − excluded, backlog 4.1), built from the exact same
// loadResolveBundle/groupHosts membership the resolver (resolver.go) uses
// to expand a group into the hosts its own definitions reach — never a
// second selector evaluation written beside it, so a host can never
// receive a group's rules (internal/rules' precedence resolver, wired
// through this method) without also receiving that group's checks.
// Requires WithMatcher if orgID has any monitoring groups, exactly like
// ResolveHost; an organization with none needs no matcher, also like
// ResolveHost. Order is not significant — same contract as ListGroups.
//
// With WithResolveCache the bundle is the cached one (backlog 4.13): the
// organization's token is read on every call and the selectors expanded
// only when it moved or the inputs aged out. Alert routing and alert
// muting ask this per alert, and the token covers everything a selector
// reads (host tags, hosts, the groups themselves, their manual entries).
// Membership is the selector's matches plus the added hosts minus the
// excluded ones (backlog 4.1, expandGroups), unmonitored hosts included.
//
// A host in a child group is in every ancestor too (backlog 4.1a), so the
// answer holds every ancestor of each group in it.
func (s *Service) GroupsForHost(ctx context.Context, orgID, hostID uuid.UUID) ([]Group, error) {
	bundle, err := s.bundle(ctx, orgID)
	if err != nil {
		return nil, err
	}
	var out []Group
	for _, g := range bundle.groups {
		if _, matched := bundle.groupHosts[g.ID][hostID]; matched {
			out = append(out, g)
		}
	}
	return out, nil
}

// bundle is orgID's resolve bundle: the cached one with WithResolveCache,
// a fresh load otherwise.
func (s *Service) bundle(ctx context.Context, orgID uuid.UUID) (*resolveBundle, error) {
	if s.resolveCache != nil {
		in, err := s.cachedResolveInputs(ctx, orgID)
		if err != nil {
			return nil, err
		}
		return in.bundle, nil
	}
	return s.loadResolveBundle(ctx, orgID)
}

// GroupCount is a group's member count with its descendants' members
// (Members) and without them (Direct).
type GroupCount struct{ Members, Direct int }

// GroupCounts counts every group's members (backlog 4.1a, plan R17), from
// the same bundle GroupsForHost reads.
func (s *Service) GroupCounts(ctx context.Context, orgID uuid.UUID) (map[uuid.UUID]GroupCount, error) {
	b, err := s.bundle(ctx, orgID)
	if err != nil {
		return nil, err
	}
	out := make(map[uuid.UUID]GroupCount, len(b.groups))
	for _, g := range b.groups {
		out[g.ID] = GroupCount{Members: len(b.membership.members[g.ID]), Direct: len(b.membership.direct[g.ID])}
	}
	return out, nil
}

// Preview resolves sel against orgID's current hosts without saving
// anything: the group editor's live match count, and the same computation
// the resolver later uses to expand a group into hosts, so the two
// answers to "what does this selector mean" can never disagree. An
// unparseable selector is ErrInvalidInput, exactly like Create/UpdateGroup
// give for the same input. An empty selector matches no host (a group of
// added hosts only); PreviewGroup applies a saved group's entries.
func (s *Service) Preview(ctx context.Context, orgID uuid.UUID, sel string) ([]uuid.UUID, error) {
	sel = strings.TrimSpace(sel)
	if err := validateSelector(sel); err != nil {
		return nil, err
	}
	if sel != "" && s.matcher == nil {
		return nil, errors.New("checks: preview: service was built without WithMatcher")
	}
	return s.selectorMatches(ctx, orgID, sel)
}

// ExpandStored resolves a stored group's selector against orgID's current
// hosts: Preview without its write-time checks. The matcher parses with
// selector.ParseStored, so a group saved before the host. prefix was
// reserved (backlog 3.59) expands exactly as the resolver expands it,
// instead of failing whoever reads it. Every reader of a stored selector
// (affected hosts, probe vantage groups) uses this; Preview is for text a
// person is typing. A selector that does not parse at all is still
// ErrInvalidInput.
//
// It answers for the selector alone, never a group's manual entries
// (backlog 4.1): what a group's hosts are is GroupMembers'.
func (s *Service) ExpandStored(ctx context.Context, orgID uuid.UUID, sel string) ([]uuid.UUID, error) {
	return s.selectorMatches(ctx, orgID, sel)
}
