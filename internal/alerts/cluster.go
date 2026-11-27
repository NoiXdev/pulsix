// The cluster pass (backlog 3.133a, spec docs/superpowers/specs/
// 2026-11-27-proxmox-check-design.md "Cluster alerts", plan
// docs/superpowers/plans/2026-11-27-proxmox-alerts-3.133a.md R2-R8): rules
// judge every node's own pve.* tuples, and what concerns the cluster as a
// whole — quorum, HA, Ceph, replication, a shared storage's usage, its
// guests, and which members are online — is merged here into one alert per
// cluster subject, however many nodes report it. Everything in this file is
// pure; store_sql_cluster.go reads and writes, Service.Apply composes them.
package alerts

import (
	"cmp"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/rules"
)

const (
	// MergedCheckKey is the check key of every merged subject: the
	// plugin's own key, since nodes may run the check under different
	// instance keys.
	MergedCheckKey = "proxmox"
	// unreportedGrace is how long a merged subject may go without any
	// node reporting it before its alert closes stale (R6): long enough
	// for a migrating guest's report to move from its old node to its new
	// one, short enough that a deleted guest's alert ends.
	unreportedGrace = 10 * time.Minute

	pvePrefix = "pve."
)

// NodeContext is the evaluated host as a virtualization node: its cluster
// (uuid.Nil when it is no node, or not yet), the check key its inventory
// arrives under, and the storages its inventory lists with whether each
// is shared.
type NodeContext struct {
	ClusterID uuid.UUID
	CheckKey  string
	Storages  map[string]bool
}

// IsNode reports whether the host is a known cluster node.
func (n NodeContext) IsNode() bool { return n.ClusterID != uuid.Nil }

// tupleHome is where a host's tuple is judged into an alert.
type tupleHome int

const (
	// homeHost: the host's own Reconcile, as before backlog 3.133a.
	homeHost tupleHome = iota
	// homeCluster: the cluster pass.
	homeCluster
	// homeWait: neither yet — the inventory that says where it belongs has
	// not arrived (R3).
	homeWait
)

// clusterItem reports whether item is one of the items that always belong
// to the cluster (R2): everything but the node's own item and storages.
func clusterItem(item string) bool {
	if item == "cluster" {
		return true
	}
	for _, p := range []string{"member/", "replication/", "qemu/", "lxc/"} {
		if strings.HasPrefix(item, p) {
			return true
		}
	}
	return false
}

// classify decides a host tuple's home (R2, R3). Only pve.* metrics — the
// catalogue gives the prefix to the proxmox plugin alone — can leave the
// host. A storage's "not active" is the node's; its usage is the
// cluster's when the node's inventory marks it shared.
func classify(t rules.Tuple, n NodeContext) tupleHome {
	if !strings.HasPrefix(t.Metric, pvePrefix) {
		return homeHost
	}
	storage, isStorage := strings.CutPrefix(t.Item, "storage/")
	switch {
	case isStorage && t.Metric == "pve.active":
		return homeHost
	case !isStorage && !clusterItem(t.Item):
		return homeHost
	case !n.IsNode() || t.CheckKey != n.CheckKey:
		return homeWait
	case !isStorage:
		return homeCluster
	}
	shared, known := n.Storages[storage]
	switch {
	case !known:
		return homeWait
	case shared:
		return homeCluster
	default:
		return homeHost
	}
}

// subjectKey is how a merged subject's reporters are looked up: item and
// metric joined by U+001F (ListClusterReporterStates' keys).
func subjectKey(item, metric string) string { return item + "\x1f" + metric }

// splitMerged hands the host's own Reconcile only its own tuples (R4):
// every other tuple joins Unmeasured for that call, so a host alert left
// on one (an operator's rule from before 3.133a, a storage that became
// shared) closes stale. keys are the merged subjects this evaluation finds
// bad, which the cluster pass looks at next to the open ones (R7).
func splitMerged(in rules.AlertInput, n NodeContext) (rules.AlertInput, []string) {
	own := in
	own.States = make([]rules.TupleState, 0, len(in.States))
	own.Unmeasured = slices.Clone(in.Unmeasured)
	var keys []string
	for _, ts := range in.States {
		switch classify(ts.Tuple, n) {
		case homeHost:
			own.States = append(own.States, ts)
			continue
		case homeCluster:
			if ts.State == rules.StateWarn || ts.State == rules.StateCrit {
				keys = append(keys, subjectKey(ts.Tuple.Item, ts.Tuple.Metric))
			}
		}
		own.Unmeasured = append(own.Unmeasured, ts.Tuple)
	}
	return own, keys
}

// Reporter is one node's current state of a merged subject's item and
// metric: a check_states row of a node of the cluster.
type Reporter struct {
	HostID       uuid.UUID
	Node         string
	Item, Metric string
	State        rules.State
	Since        time.Time
	Flapping     bool
	Value        *float64
	Label        *string
	// Unmeasured: the node's check stopped measuring the tuple since its
	// last judgement; it is no reporter any more.
	Unmeasured bool
	// Shared is the reporting node's view of a storage item's storage.
	Shared bool
}

// ClusterInput is everything one cluster pass decides from.
type ClusterInput struct {
	ClusterID uuid.UUID
	At        time.Time
	// NodeHosts maps the cluster's node names to their hosts: a member's
	// alert belongs to its node's host.
	NodeHosts map[string]uuid.UUID
	Reporters []Reporter
	// Open is every open merged alert of the cluster.
	Open []Alert
}

// UnreportedMark sets (Since non-nil) or clears an alert's
// unreported_since.
type UnreportedMark struct {
	AlertID uuid.UUID
	Since   *time.Time
}

// ClusterVerdict is what one cluster pass decided.
type ClusterVerdict struct {
	Actions    []Action
	Unreported []UnreportedMark
}

// mergedSubject is r's subject, false when r's tuple is not merged (a
// local storage, a storage's "not active").
func mergedSubject(clusterID uuid.UUID, r Reporter, nodes map[string]uuid.UUID) (Subject, bool) {
	sub := Subject{ClusterID: clusterID, Scope: ScopeTuple, CheckKey: MergedCheckKey, Item: r.Item, Metric: r.Metric}
	if !strings.HasPrefix(r.Metric, pvePrefix) {
		return Subject{}, false
	}
	if member, ok := strings.CutPrefix(r.Item, "member/"); ok {
		sub.HostID = nodes[member] // uuid.Nil: a member without a Pulsix node is the cluster's
		return sub, true
	}
	if _, ok := strings.CutPrefix(r.Item, "storage/"); ok {
		return sub, r.Shared && r.Metric != "pve.active"
	}
	return sub, clusterItem(r.Item)
}

// ReconcileCluster is the merged verdict (R5, R6): per subject, any
// reporter at warn or crit opens or moves the alert to the worst; none and
// at least one ok closes it (or latches the flap); only unknown reporters
// change nothing — a dead node's own host alert carries that. A subject
// with an open alert and no reporter at all is marked unreported and
// closes stale after unreportedGrace. Pure; the order of the result
// follows the sorted subjects.
func ReconcileCluster(in ClusterInput) ClusterVerdict {
	bySubject := map[Subject][]Reporter{}
	for _, r := range in.Reporters {
		if r.Unmeasured {
			continue
		}
		sub, ok := mergedSubject(in.ClusterID, r, in.NodeHosts)
		if !ok {
			continue
		}
		bySubject[sub] = append(bySubject[sub], r)
	}
	open := make(map[Subject]Alert, len(in.Open))
	for _, a := range in.Open {
		open[a.Subject] = a
	}

	subjects := make([]Subject, 0, len(bySubject)+len(open))
	for s := range bySubject {
		subjects = append(subjects, s)
	}
	for s := range open {
		if _, ok := bySubject[s]; !ok {
			subjects = append(subjects, s)
		}
	}
	slices.SortFunc(subjects, compareSubjects)

	var v ClusterVerdict
	for _, sub := range subjects {
		reps, reported := bySubject[sub]
		existing, found := open[sub]
		if !reported {
			v.unreported(in.At, existing)
			continue
		}
		if found && existing.UnreportedSince != nil {
			v.Unreported = append(v.Unreported, UnreportedMark{AlertID: existing.ID})
		}
		v.Actions = append(v.Actions, mergedActions(in.At, sub, reps, existing, found)...)
	}
	return v
}

// unreported is R6 for an open alert nobody reports.
func (v *ClusterVerdict) unreported(at time.Time, a Alert) {
	switch {
	case a.UnreportedSince == nil:
		since := at
		v.Unreported = append(v.Unreported, UnreportedMark{AlertID: a.ID, Since: &since})
	case !at.Before(a.UnreportedSince.Add(unreportedGrace)):
		v.Actions = append(v.Actions, Action{Kind: ActionClose, AlertID: a.ID, At: at, Reason: Stale})
	}
}

// mergedActions decides one reported subject.
func mergedActions(at time.Time, sub Subject, reps []Reporter, existing Alert, found bool) []Action {
	worst, since, anyOK, flapping := rules.State(""), time.Time{}, false, false
	for _, r := range reps {
		switch r.State {
		case rules.StateWarn, rules.StateCrit:
			switch {
			case worst == "" || rules.StateRank(r.State) > rules.StateRank(worst):
				worst, since = r.State, r.Since
			case r.State == worst && r.Since.Before(since):
				since = r.Since
			}
		case rules.StateOK:
			anyOK = true
		}
		flapping = flapping || r.Flapping
	}
	switch {
	case worst != "" && !found:
		return []Action{{Kind: ActionOpen, Subject: sub, At: since, Severity: worst, Detail: reporterDetail(reps), Flapping: flapping}}
	case worst != "":
		ts := rules.TupleState{State: worst, Flapping: flapping}
		out := advance(at, ts, existing)
		for i := range out {
			if out[i].Kind == ActionSeverity {
				out[i].Detail = reporterDetail(reps)
			}
		}
		return out
	case anyOK && found:
		return closeOrFlap(at, rules.TupleState{State: rules.StateOK, Flapping: flapping}, existing)
	}
	return nil
}

// reporterDetail is "which nodes reported what" (R8): every reporter,
// worst first, then by node name, with its value or label, cut to
// MaxDetailBytes.
func reporterDetail(reps []Reporter) string {
	sorted := slices.Clone(reps)
	slices.SortStableFunc(sorted, func(a, b Reporter) int {
		if c := cmp.Compare(rules.StateRank(b.State), rules.StateRank(a.State)); c != 0 {
			return c
		}
		return cmp.Compare(a.Node, b.Node)
	})
	parts := make([]string, 0, len(sorted))
	for _, r := range sorted {
		p := r.Node + ": " + string(r.State)
		switch {
		case r.State == rules.StateUnknown:
		case r.Label != nil:
			p += " (" + *r.Label + ")"
		case r.Value != nil:
			p += " (" + strconv.FormatFloat(math.Round(*r.Value*100)/100, 'f', -1, 64) + ")"
		}
		parts = append(parts, p)
	}
	return cutDetail(strings.Join(parts, " · "))
}

// compareSubjects orders subjects deterministically.
func compareSubjects(a, b Subject) int {
	return cmp.Or(
		strings.Compare(a.HostID.String(), b.HostID.String()),
		strings.Compare(a.Item, b.Item),
		strings.Compare(a.Metric, b.Metric),
	)
}
