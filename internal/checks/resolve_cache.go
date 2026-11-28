package checks

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/google/uuid"
)

// ResolveGenerations reads an organization's resolve generation (backlog
// 3.19): a token the database replaces, in the writing transaction, on
// every write to what the resolve reads — check definitions (shared
// definitions' projections included), monitoring groups, host tags and
// hosts (existence, monitored flag); migration 00143's triggers.
// *SQLStore is the production implementation.
type ResolveGenerations interface {
	ResolveGeneration(ctx context.Context, orgID uuid.UUID) (uuid.UUID, error)
}

// DefaultResolveCacheMaxAge is the oldest inputs ResolveHostCached answers
// from although their token did not move: the net under a write the
// triggers might one day miss, at about the agents' default configuration
// interval, and one reload per organization and minute.
const DefaultResolveCacheMaxAge = time.Minute

// WithResolveCache turns on ResolveHostCached's cache: inputs are kept per
// organization under the token gens read before they were loaded, and
// reused while the token is unchanged and they are younger than maxAge.
// Without it ResolveHostCached is ResolveHost.
func WithResolveCache(gens ResolveGenerations, maxAge time.Duration) Option {
	return func(s *Service) {
		s.resolveCache = &resolveCache{gens: gens, maxAge: maxAge, entries: map[uuid.UUID]*cachedInputs{}}
	}
}

// resolveCache is one manager process's cache of organizations' resolve
// inputs. It holds inputs, never answers and nothing about what was pushed
// to whom: every heartbeat still resolves its host from the inputs and is
// compared against what its agent reports, so convergence stays as
// self-healing as without it.
type resolveCache struct {
	gens   ResolveGenerations
	maxAge time.Duration

	mu      sync.Mutex
	entries map[uuid.UUID]*cachedInputs
}

// cachedInputs is one organization's resolve inputs, read-only once
// stored: the token read before they were loaded, when they were loaded,
// the monitored hosts and the bundle (definitions, groups, each group's
// expansion).
type cachedInputs struct {
	generation uuid.UUID
	loadedAt   time.Time
	monitored  map[uuid.UUID]struct{}
	bundle     *resolveBundle
}

// current reports whether in may answer at now under token gen.
func (c *resolveCache) current(in *cachedInputs, gen uuid.UUID, now time.Time) bool {
	return in.generation == gen && !now.Before(in.loadedAt) && now.Sub(in.loadedAt) < c.maxAge
}

func (c *resolveCache) get(orgID uuid.UUID) *cachedInputs {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.entries[orgID]
}

// put stores in for orgID and drops the entries that have aged out, so the
// map holds at most the organizations whose agents heartbeat here.
func (c *resolveCache) put(orgID uuid.UUID, in *cachedInputs, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for id, e := range c.entries {
		if now.Sub(e.loadedAt) >= c.maxAge || now.Before(e.loadedAt) {
			delete(c.entries, id)
		}
	}
	c.entries[orgID] = in
}

// ResolveHostCached is ResolveHost for the agent heartbeat's comparison
// (backlog 3.19), answering from the organization's cached inputs while
// they are current. It reads the organization's resolve generation on
// every call — one primary-key read — and resolves from the cached inputs
// when they were loaded under that same token and are younger than the
// cache's max age; otherwise it loads them again, under the token it just
// read. Reading the token first is what makes a write during the load
// harmless: it replaces the token after the read, so the next call sees a
// different one and loads again.
//
// A token unchanged since the inputs were loaded means no write to any of
// them committed since, so the answer is the one ResolveHost would give at
// this instant — including for a configuration the agent was pushed after
// a write, which a time-based cache could answer with the configuration
// before it. Local stays empty, as with ResolveHost. Without
// WithResolveCache this is ResolveHost.
func (s *Service) ResolveHostCached(ctx context.Context, orgID, hostID uuid.UUID) (ResolvedSet, error) {
	if s.resolveCache == nil {
		return s.ResolveHost(ctx, orgID, hostID)
	}
	in, err := s.cachedResolveInputs(ctx, orgID)
	if err != nil {
		return ResolvedSet{}, err
	}
	var resolved []Resolved
	if _, ok := in.monitored[hostID]; ok {
		resolved = in.bundle.resolve(hostID)
	}
	return toResolvedSet(hostID, resolved, nil)
}

// ResolveForEvaluation is the rule evaluation's resolve (backlog 3.32):
// hostID's set with its local checks, as ResolveHostWithLocal answers, and
// the monitoring groups it is in (selector matches + added − excluded,
// backlog 4.1), as GroupsForHost
// answers — both from one and the same set of the organization's inputs,
// so a host can never be judged by a group's rules without that group's
// checks. With WithResolveCache the inputs are ResolveHostCached's: the
// token is read on every call and the inputs are loaded only when it moved
// or they aged out, so a tick over many hosts of one organization loads
// them at most once, and a write committed between two of its hosts
// reaches the second. Without the cache they are loaded once per call.
func (s *Service) ResolveForEvaluation(ctx context.Context, orgID, hostID uuid.UUID) (ResolvedSet, []Group, error) {
	var in *cachedInputs
	var err error
	if s.resolveCache != nil {
		in, err = s.cachedResolveInputs(ctx, orgID)
	} else {
		in, err = s.loadResolveInputs(ctx, orgID)
	}
	if err != nil {
		return ResolvedSet{}, nil, err
	}
	var groups []Group
	for _, g := range in.bundle.groups {
		if _, matched := in.bundle.groupHosts[g.ID][hostID]; matched {
			groups = append(groups, g)
		}
	}
	if _, ok := in.monitored[hostID]; !ok {
		rs, err := toResolvedSet(hostID, nil, nil)
		return rs, groups, err
	}
	local, err := s.localForHost(ctx, orgID, hostID)
	if err != nil {
		return ResolvedSet{}, nil, err
	}
	rs, err := toResolvedSet(hostID, in.bundle.resolve(hostID), local)
	return rs, groups, err
}

// cachedResolveInputs returns orgID's current inputs, loading them when
// the cached ones are not.
func (s *Service) cachedResolveInputs(ctx context.Context, orgID uuid.UUID) (*cachedInputs, error) {
	c := s.resolveCache
	gen, err := c.gens.ResolveGeneration(ctx, orgID)
	if err != nil {
		return nil, fmt.Errorf("resolve: read generation: %w", err)
	}
	now := s.now()
	if in := c.get(orgID); in != nil && c.current(in, gen, now) {
		return in, nil
	}
	in, err := s.loadResolveInputs(ctx, orgID)
	if err != nil {
		return nil, err
	}
	in.generation, in.loadedAt = gen, now
	c.put(orgID, in, now)
	return in, nil
}

// loadResolveInputs loads orgID's monitored hosts and resolve bundle, with
// no token and no load time: the cache stamps those on what it keeps.
func (s *Service) loadResolveInputs(ctx context.Context, orgID uuid.UUID) (*cachedInputs, error) {
	if s.hostRoster == nil {
		return nil, fmt.Errorf("checks: resolve: service was built without WithHostRoster")
	}
	monitoredIDs, err := s.hostRoster.MonitoredHosts(ctx, orgID)
	if err != nil {
		return nil, fmt.Errorf("resolve: monitored hosts: %w", err)
	}
	bundle, err := s.loadResolveBundle(ctx, orgID)
	if err != nil {
		return nil, err
	}
	monitored := make(map[uuid.UUID]struct{}, len(monitoredIDs))
	for _, id := range monitoredIDs {
		monitored[id] = struct{}{}
	}
	return &cachedInputs{monitored: monitored, bundle: bundle}, nil
}
