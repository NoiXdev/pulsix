// Resolution turns the bindings definitions.go and groups.go persist into
// what actually runs on one host (v0.3b-1 spec, "Resolution"): start from
// the organization's definitions, overlay every matching monitoring
// group's, then overlay the host's own — narrower scope wins per key,
// among groups the higher priority wins, and a version over the result is
// what tells an agent its configuration changed ("Configuration
// delivery"). This is the one place in the milestone where a silent
// mistake is invisible until a check runs at the wrong interval on the
// wrong host, which is why every precedence and tie-break rule below is
// pinned by a table-driven test in resolver_test.go rather than trusted
// to read correctly.
package checks

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strconv"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/checkplugins"
	"github.com/noixdev/pulsix/internal/grouptree"
)

// Resolved is one check as it applies to a specific host, after
// precedence: the winning definition's shape plus where it came from.
type Resolved struct {
	Key, Plugin string
	Params      map[string]any
	Interval    time.Duration
	// Source is the scope the winning definition was bound at, or
	// BindingLocal for a check defined in the host's agent.yaml.
	Source BindingKind
	// SourceID is the group or host the winning definition belongs to;
	// nil when Source is BindingOrg (an organization-bound definition
	// belongs to no single group or host) or BindingLocal (no definition).
	SourceID *uuid.UUID
}

// ResolvedSet is one host's complete, resolved configuration: what an
// agent should be running, and the version it reports back to prove it is,
// plus the synthetic checks the manager probes the host with.
type ResolvedSet struct {
	HostID uuid.UUID
	// Checks are the host-local checks, the ones pushed to the host's
	// agent. Sorted by Key — both because that is a stable, readable order
	// and because Version is computed over exactly this order.
	Checks []Resolved
	// Synthetic are the checks the manager probes the host with (backlog
	// 3.13, IsSynthetic), sorted by Key. They never go to the agent, which
	// does not know their plugins, and Version does not cover them, so
	// adding one does not re-push the agent's set.
	Synthetic []Resolved
	// Local are the checks defined in the host's agent.yaml (backlog
	// 3.5a), as its agent last reported them, sorted by Key, each with
	// Source BindingLocal and no SourceID. The agent runs them without the
	// manager, so Version does not cover them either; a key also in Checks
	// or Synthetic is left out, since the manager's check wins.
	//
	// Only ResolveHostWithLocal fills it, for the callers that judge or
	// show a host's tuples. ResolveHost, ResolveHosts and ResolveOrg feed
	// the push, the heartbeat comparison and the probes, which never use
	// it, so they leave it empty rather than read the agents' reports.
	Local []Resolved
	// Version is the hex SHA-256 of Checks' canonical encoding (see
	// canonicalEncoding) — the configuration version an agent reports in
	// its heartbeat and the manager compares against to decide whether to
	// push.
	Version string
}

// All returns every resolved check of the host, host-local, synthetic and
// defined on the host: what the rule evaluation and the host page judge,
// since every kind of result lands in the same tuples. Checks first, then
// Synthetic, then Local; a key is in at most one of them, since Checks and
// Synthetic come out of one merge keyed by Key and Local leaves out the
// keys of both.
func (rs ResolvedSet) All() []Resolved {
	out := make([]Resolved, 0, len(rs.Checks)+len(rs.Synthetic)+len(rs.Local))
	out = append(out, rs.Checks...)
	out = append(out, rs.Synthetic...)
	return append(out, rs.Local...)
}

// resolveBundle is every input the resolver needs for one organization,
// loaded once and shared across every host ResolveOrg computes a set for
// (and used, as a bundle of one host's worth of relevance, by ResolveHost
// too) — so a single ResolveOrg call expands each group's selector
// exactly once rather than once per host.
type resolveBundle struct {
	// orgDefs is keyed by Key; the (org_id, binding_kind, group_id,
	// host_id, key) NULLS NOT DISTINCT constraint guarantees at most one
	// row per key at the organization scope, so this map can never
	// silently drop a collision the database would have refused to store.
	orgDefs map[string]Definition
	// groupDefs[groupID][key] — same uniqueness guarantee, scoped to one
	// group.
	groupDefs map[uuid.UUID]map[string]Definition
	// hostDefs[hostID][key] — same uniqueness guarantee, scoped to one
	// host.
	hostDefs map[uuid.UUID]map[string]Definition
	// groups is every monitoring group in the organization, carrying the
	// Priority/CreatedAt/ID the among-groups tie-break needs.
	groups []Group
	// groupHosts[groupID] is the set of host ids in that group now — its
	// selector's matches plus its added hosts minus its excluded hosts
	// (backlog 4.1, expandGroups) — computed once per group per bundle so that
	// resolving many hosts in one ResolveOrg call sees one consistent
	// answer to "does this group match this host" for all of them.
	groupHosts map[uuid.UUID]map[uuid.UUID]struct{}
	// membership is the tree's whole answer (backlog 4.1a): groupHosts is
	// its members; direct and via serve the counts and the members list.
	membership treeMembership
	// tree is the groups' tree, for the precedence among nested groups.
	tree grouptree.Tree
}

// loadResolveBundle fetches every definition and group for orgID and
// expands each group into the set of host ids in it now (expandGroups).
// The matcher is asked only for a non-empty selector — a Service built
// without WithMatcher can still resolve an organization that has no group,
// or only groups of added hosts.
func (s *Service) loadResolveBundle(ctx context.Context, orgID uuid.UUID) (*resolveBundle, error) {
	defs, err := s.store.ListDefinitions(ctx, orgID)
	if err != nil {
		return nil, fmt.Errorf("resolve: list definitions: %w", err)
	}
	groups, err := s.store.List(ctx, orgID)
	if err != nil {
		return nil, fmt.Errorf("resolve: list groups: %w", err)
	}

	b := &resolveBundle{
		orgDefs:   map[string]Definition{},
		groupDefs: map[uuid.UUID]map[string]Definition{},
		hostDefs:  map[uuid.UUID]map[string]Definition{},
		groups:    groups,
	}
	for _, d := range defs {
		switch d.BindingKind {
		case BindingOrg:
			b.orgDefs[d.Key] = d
		case BindingGroup:
			if d.GroupID == nil {
				continue // unreachable given normalizeDefinition, guarded rather than trusted
			}
			m := b.groupDefs[*d.GroupID]
			if m == nil {
				m = map[string]Definition{}
				b.groupDefs[*d.GroupID] = m
			}
			m[d.Key] = d
		case BindingHost:
			if d.HostID == nil {
				continue
			}
			m := b.hostDefs[*d.HostID]
			if m == nil {
				m = map[string]Definition{}
				b.hostDefs[*d.HostID] = m
			}
			m[d.Key] = d
		}
	}

	if b.membership, err = s.expandGroups(ctx, orgID, groups); err != nil {
		return nil, fmt.Errorf("resolve: %w", err)
	}
	b.groupHosts, b.tree = b.membership.members, treeOf(groups)
	return b, nil
}

// keyDecision is one key's outcome for one host: the winning definition,
// and — when a group's won — the ancestors' definitions it overrode and
// the tied definitions with different values (backlog 4.1b).
type keyDecision struct {
	winner              Definition
	overrides, conflict []Definition
}

// definitionValue is what two definitions are compared by for a conflict
// (plan R9): plugin, canonical params, interval and enabled.
func definitionValue(d Definition) string {
	params, err := canonicalParams(d.Params)
	if err != nil {
		params = []byte(fmt.Sprint(d.Params))
	}
	return d.Plugin + "\x00" + string(params) + "\x00" + strconv.FormatInt(int64(d.Interval/time.Second), 10) + "\x00" + strconv.FormatBool(d.Enabled)
}

// decideKeys is the merge, with no Enabled filter applied: hostID's
// decision per key — organization first, then the groups hostID is in,
// decided by grouptree.Decide per key (descendants override ancestors,
// then priority, age and id; a disabled definition competes as a value,
// plan R10), then the host's own — each later layer overriding on Key. A
// key whose winner is disabled is included; resolve and EffectiveHost
// build on this one reduction, so the effective view can never name a
// different winner than the one an agent runs.
func (b *resolveBundle) decideKeys(hostID uuid.UUID) map[string]keyDecision {
	out := make(map[string]keyDecision, len(b.orgDefs))
	for k, d := range b.orgDefs {
		out[k] = keyDecision{winner: d}
	}

	type entry struct {
		cands []grouptree.Candidate
		defs  []Definition
	}
	byKey := map[string]*entry{}
	for _, g := range b.groups {
		if _, matched := b.groupHosts[g.ID][hostID]; !matched {
			continue
		}
		for k, d := range b.groupDefs[g.ID] {
			e := byKey[k]
			if e == nil {
				e = &entry{}
				byKey[k] = e
			}
			e.cands = append(e.cands, grouptree.Candidate{Group: g.ID, Priority: g.Priority, CreatedAt: g.CreatedAt, Value: definitionValue(d)})
			e.defs = append(e.defs, d)
		}
	}
	for k, e := range byKey {
		dec := b.tree.Decide(e.cands)
		kd := keyDecision{winner: e.defs[dec.Winner]}
		for _, i := range dec.Overridden {
			kd.overrides = append(kd.overrides, e.defs[i])
		}
		for _, i := range dec.Conflict {
			kd.conflict = append(kd.conflict, e.defs[i])
		}
		out[k] = kd
	}

	for k, d := range b.hostDefs[hostID] {
		out[k] = keyDecision{winner: d}
	}
	return out
}

// winningDefinitions is decideKeys' winners alone.
func (b *resolveBundle) winningDefinitions(hostID uuid.UUID) map[string]Definition {
	decided := b.decideKeys(hostID)
	out := make(map[string]Definition, len(decided))
	for k, d := range decided {
		out[k] = d.winner
	}
	return out
}

// resolve computes hostID's Resolved list (unsorted) from bundle b: the
// same winningDefinitions merge, with a definition whose final, winning
// layer has Enabled = false dropping the key entirely rather than
// appearing disabled — that richer "still visible, disabled, with its
// source" view is Service.EffectiveHost, built on the same merge.
func (b *resolveBundle) resolve(hostID uuid.UUID) []Resolved {
	winners := b.winningDefinitions(hostID)
	out := make([]Resolved, 0, len(winners))
	for k, d := range winners {
		if !d.Enabled {
			continue
		}
		r := Resolved{Key: k, Plugin: d.Plugin, Params: d.Params, Interval: d.Interval, Source: d.BindingKind}
		switch d.BindingKind {
		case BindingGroup:
			r.SourceID = d.GroupID
		case BindingHost:
			r.SourceID = d.HostID
		case BindingOrg:
			// SourceID stays nil.
		}
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

// canonicalParams renders params the way Version's encoding requires:
// checkplugins.CanonicalParams, which the agent's local checks use too —
// "{}" for nil or empty, sorted-key JSON otherwise. The version is a hash
// over this encoding, so it must never change (TestVersionCanonicalEncoding).
func canonicalParams(params map[string]any) ([]byte, error) {
	return checkplugins.CanonicalParams(params)
}

// canonicalEncoding renders checks (already sorted by Key) into the exact
// byte sequence Version is hashed over: each check as
// "key\x00plugin\x00interval_seconds\x00canonical-json(params)\x00",
// concatenated in order. Pinned byte-for-byte by
// TestVersionCanonicalEncoding, not merely by "the hash changes" — the
// version is a hash over this encoding, so the encoding's stability is the
// whole contract.
func canonicalEncoding(checks []Resolved) ([]byte, error) {
	var buf bytes.Buffer
	for _, c := range checks {
		paramsJSON, err := canonicalParams(c.Params)
		if err != nil {
			return nil, fmt.Errorf("encode params for key %q: %w", c.Key, err)
		}
		buf.WriteString(c.Key)
		buf.WriteByte(0)
		buf.WriteString(c.Plugin)
		buf.WriteByte(0)
		buf.WriteString(strconv.FormatInt(int64(c.Interval/time.Second), 10))
		buf.WriteByte(0)
		buf.Write(paramsJSON)
		buf.WriteByte(0)
	}
	return buf.Bytes(), nil
}

// version hashes checks's canonical encoding into the hex SHA-256 that is
// ResolvedSet.Version.
func version(checks []Resolved) (string, error) {
	enc, err := canonicalEncoding(checks)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(enc)
	return hex.EncodeToString(sum[:]), nil
}

// toResolvedSet splits resolved into the host-local Checks and the
// Synthetic ones (IsSynthetic), sorts both by Key (resolve already sorts,
// but a ResolvedSet is never handed out unsorted even if a future caller
// of resolve forgets to), computes Version over Checks alone and adds the
// host's local checks as Local (resolveLocal). All three are
// normalised to a non-nil, empty slice when there is nothing to report —
// an unmonitored host and a monitored host with zero surviving checks must
// serialise identically ("[]", never the bare "null" a nil slice would
// produce once Task 6 puts this on the wire) even though they reach here
// by different paths.
func toResolvedSet(hostID uuid.UUID, resolved []Resolved, local []LocalCheck) (ResolvedSet, error) {
	checks, synthetic := []Resolved{}, []Resolved{}
	for _, r := range resolved {
		if IsSynthetic(r.Plugin) {
			synthetic = append(synthetic, r)
		} else {
			checks = append(checks, r)
		}
	}
	sort.Slice(checks, func(i, j int) bool { return checks[i].Key < checks[j].Key })
	sort.Slice(synthetic, func(i, j int) bool { return synthetic[i].Key < synthetic[j].Key })
	v, err := version(checks)
	if err != nil {
		return ResolvedSet{}, fmt.Errorf("resolve: compute version: %w", err)
	}
	return ResolvedSet{HostID: hostID, Checks: checks, Synthetic: synthetic, Local: resolveLocal(local, checks, synthetic), Version: v}, nil
}

// ResolveHost computes hostID's resolved set: organization, then every
// matching group, then the host's own, per "Resolution". A host that is
// not monitored (or does not exist in orgID at all — the two read the
// same, the same "invisible rather than forbidden" contract ErrNotFound
// gives every other lookup in this codebase) resolves to an empty set,
// never an error.
//
// Local stays empty: this is the push's and the heartbeat comparison's
// resolve. ResolveHostWithLocal is the same set with Local filled.
func (s *Service) ResolveHost(ctx context.Context, orgID, hostID uuid.UUID) (ResolvedSet, error) {
	return s.resolveHost(ctx, orgID, hostID, false)
}

// ResolveHostWithLocal is ResolveHost with Local filled from the host's
// agent's last report (backlog 3.5a): the resolve of the callers that judge
// or show the host's tuples — the host page and the effective-rules view
// (the rule evaluation resolves through ResolveForEvaluation since backlog
// 3.32, cached under the resolve generation). An unmonitored host still resolves to an empty
// set, local checks included: its agent may still run them, but their
// values are stored, not judged.
func (s *Service) ResolveHostWithLocal(ctx context.Context, orgID, hostID uuid.UUID) (ResolvedSet, error) {
	return s.resolveHost(ctx, orgID, hostID, true)
}

// resolveHost is ResolveHost and ResolveHostWithLocal; withLocal says
// whether the local checks are read.
func (s *Service) resolveHost(ctx context.Context, orgID, hostID uuid.UUID, withLocal bool) (ResolvedSet, error) {
	if s.hostRoster == nil {
		return ResolvedSet{}, fmt.Errorf("checks: resolve: service was built without WithHostRoster")
	}
	monitoredIDs, err := s.hostRoster.MonitoredHosts(ctx, orgID)
	if err != nil {
		return ResolvedSet{}, fmt.Errorf("resolve: monitored hosts: %w", err)
	}
	if !containsID(monitoredIDs, hostID) {
		return toResolvedSet(hostID, nil, nil)
	}

	bundle, err := s.loadResolveBundle(ctx, orgID)
	if err != nil {
		return ResolvedSet{}, err
	}
	var local []LocalCheck
	if withLocal {
		if local, err = s.localForHost(ctx, orgID, hostID); err != nil {
			return ResolvedSet{}, err
		}
	}
	return toResolvedSet(hostID, bundle.resolve(hostID), local)
}

// ResolveHosts computes the resolved set of each host in hostIDs, sharing
// one loadResolveBundle across all of them — so a write that reaches many
// hosts at once (a monitoring group's selector change reaching everything
// the old and the new text match) expands each group's selector once for
// the whole batch rather than once per host.
//
// It answers exactly what ResolveHost answers for each id, by the same
// path: the same precedence merge, the same monitored gate (a host that
// is not monitored, or does not exist in orgID at all, gets an empty set
// rather than being dropped from the map — the caller asked about it, and
// "nothing runs here" is a real answer), and the same Version. An id
// listed twice produces one entry. An empty list reads nothing at all.
//
// The batch is atomic: a host whose set cannot be serialised into a
// version fails the whole call rather than being skipped. That is
// deliberate — every fault reachable here is a shared one (the roster or
// the store), so a partial answer would report a per-host problem that
// does not exist. Callers that collect per-host faults of their own are
// therefore collecting against a case this layer never hands them.
func (s *Service) ResolveHosts(ctx context.Context, orgID uuid.UUID, hostIDs []uuid.UUID) (map[uuid.UUID]ResolvedSet, error) {
	if len(hostIDs) == 0 {
		return map[uuid.UUID]ResolvedSet{}, nil
	}
	if s.hostRoster == nil {
		return nil, fmt.Errorf("checks: resolve: service was built without WithHostRoster")
	}
	monitoredIDs, err := s.hostRoster.MonitoredHosts(ctx, orgID)
	if err != nil {
		return nil, fmt.Errorf("resolve: monitored hosts: %w", err)
	}
	monitored := make(map[uuid.UUID]struct{}, len(monitoredIDs))
	for _, id := range monitoredIDs {
		monitored[id] = struct{}{}
	}

	bundle, err := s.loadResolveBundle(ctx, orgID)
	if err != nil {
		return nil, err
	}

	out := make(map[uuid.UUID]ResolvedSet, len(hostIDs))
	for _, id := range hostIDs {
		if _, done := out[id]; done {
			continue
		}
		var checks []Resolved
		if _, ok := monitored[id]; ok {
			checks = bundle.resolve(id)
		}
		rs, err := toResolvedSet(id, checks, nil)
		if err != nil {
			return nil, err
		}
		out[id] = rs
	}
	return out, nil
}

// ResolveOrg computes every monitored host's resolved set for orgID in one
// pass, sharing one loadResolveBundle (so each group's selector is
// expanded exactly once) across every host. The returned map has an entry
// for exactly the hosts HostRoster.MonitoredHosts reports monitored;
// nothing else is ever considered, per ResolveHost's own contract, and
// ResolveOrg's Version for each host is computed by the exact same
// resolve/toResolvedSet path ResolveHost uses, so the two can never
// disagree about the same host.
func (s *Service) ResolveOrg(ctx context.Context, orgID uuid.UUID) (map[uuid.UUID]ResolvedSet, error) {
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
	out := make(map[uuid.UUID]ResolvedSet, len(monitoredIDs))
	for _, id := range monitoredIDs {
		rs, err := toResolvedSet(id, bundle.resolve(id), nil)
		if err != nil {
			return nil, err
		}
		out[id] = rs
	}
	return out, nil
}

// EffectiveHost returns hostID's winning Definition per key after
// precedence — organization, then every matching group, then the host's
// own — sorted by Key, exactly like ResolveHost's own merge except that a
// key whose winner is disabled (Enabled = false) is included rather than
// dropped: the effective-checks view ("Resolution": a disabled check "is
// still reported by the effective view with its source, so the GUI can
// show where it was turned off") needs the winning Definition itself —
// BindingKind, GroupID/HostID, Enabled — to render that, which Resolved
// cannot carry (it has no Enabled field, verbatim from this package's own
// brief). Built on the exact same resolveBundle.winningDefinitions
// ResolveHost uses, so the effective view can never name a different
// winner than the one an agent actually runs — there is exactly one
// implementation of precedence in this package, not two that could drift.
//
// EffectiveHost does not apply ResolveHost's "only a monitored host
// resolves to a non-empty set" gate: an unmonitored host's bindings still
// resolve to a definite winner per key, and a caller building a page for
// a specific host already knows whether that host is monitored from
// elsewhere. Requires WithMatcher if orgID has any monitoring groups,
// exactly like ResolveHost.
func (s *Service) EffectiveHost(ctx context.Context, orgID, hostID uuid.UUID) ([]Definition, error) {
	detail, err := s.EffectiveHostDetail(ctx, orgID, hostID)
	if err != nil {
		return nil, err
	}
	out := make([]Definition, len(detail))
	for i, d := range detail {
		out[i] = d.Definition
	}
	return out, nil
}

// EffectiveDefinition is one key's winner with where it came from (backlog
// 4.1b): the ancestors' definitions a group winner overrode, and the
// definitions of groups tied with it on priority holding a different value
// — winner first — when the older group won only by the fallback.
type EffectiveDefinition struct {
	Definition
	Overrides []Definition
	Conflict  []Definition
}

// EffectiveHostDetail is EffectiveHost with each winner's overrides and
// conflict, sorted by Key.
func (s *Service) EffectiveHostDetail(ctx context.Context, orgID, hostID uuid.UUID) ([]EffectiveDefinition, error) {
	bundle, err := s.loadResolveBundle(ctx, orgID)
	if err != nil {
		return nil, err
	}
	decided := bundle.decideKeys(hostID)
	out := make([]EffectiveDefinition, 0, len(decided))
	for _, d := range decided {
		out = append(out, EffectiveDefinition{Definition: d.winner, Overrides: d.overrides, Conflict: d.conflict})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out, nil
}

func containsID(ids []uuid.UUID, id uuid.UUID) bool {
	for _, existing := range ids {
		if existing == id {
			return true
		}
	}
	return false
}
