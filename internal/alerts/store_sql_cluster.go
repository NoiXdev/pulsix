// The cluster pass's reads and writes (backlog 3.133a; the decisions are
// cluster.go's). Everything here runs on the evaluator's own per-host
// transaction, like store_sql_execute.go.
package alerts

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/rules"
)

// ClusterStore is the cluster pass's port. It is not part of Store: a
// store without it (every test fake that predates backlog 3.133a) simply
// runs no cluster pass, and Service.Apply finds it by assertion.
type ClusterStore interface {
	// NodeContext returns hostID as a cluster node; the zero NodeContext
	// when it is none.
	NodeContext(ctx context.Context, tx pgx.Tx, orgID, hostID uuid.UUID) (NodeContext, error)
	// LoadClusterPass takes the cluster's pass lock (held until tx ends)
	// and reads what ReconcileCluster decides from: the cluster's nodes,
	// its open merged alerts, and every node's state of the subjects named
	// by keys (subjectKey) and by the open alerts.
	LoadClusterPass(ctx context.Context, tx pgx.Tx, orgID, clusterID uuid.UUID, keys []string) (ClusterInput, error)
	// MarkUnreported writes the verdict's unreported marks.
	MarkUnreported(ctx context.Context, tx pgx.Tx, orgID uuid.UUID, marks []UnreportedMark) error
	// Reporters is every node's current state of a merged alert's item and
	// metric, read on the pool for the alert detail (R8).
	Reporters(ctx context.Context, orgID uuid.UUID, a Alert) ([]Reporter, error)
	// OpenHostlessAlerts is the organization's open cluster alerts without
	// a host, each with the target its windows resolve to (the guest's
	// current node or the standalone node as its host), for the list's
	// muted filter.
	OpenHostlessAlerts(ctx context.Context, orgID uuid.UUID) ([]ResolvedAlert, error)
}

var _ ClusterStore = (*SQLStore)(nil)

// NodeContext implements ClusterStore.
func (s *SQLStore) NodeContext(ctx context.Context, tx pgx.Tx, orgID, hostID uuid.UUID) (NodeContext, error) {
	q := gen.New(tx)
	row, err := q.GetAlertNodeContext(ctx, gen.GetAlertNodeContextParams{OrgID: orgID, HostID: hostID})
	if errors.Is(err, pgx.ErrNoRows) {
		return NodeContext{}, nil
	}
	if err != nil {
		return NodeContext{}, fmt.Errorf("node context: %w", err)
	}
	storages, err := q.ListAlertNodeStorages(ctx, gen.ListAlertNodeStoragesParams{OrgID: orgID, HostID: hostID})
	if err != nil {
		return NodeContext{}, fmt.Errorf("node storages: %w", err)
	}
	n := NodeContext{ClusterID: row.ClusterID, CheckKey: row.CheckKey, Storages: make(map[string]bool, len(storages))}
	for _, st := range storages {
		n.Storages[st.Name] = st.Shared
	}
	return n, nil
}

// LoadClusterPass implements ClusterStore.
func (s *SQLStore) LoadClusterPass(ctx context.Context, tx pgx.Tx, orgID, clusterID uuid.UUID, keys []string) (ClusterInput, error) {
	q := gen.New(tx)
	if err := q.LockClusterAlerts(ctx, clusterID); err != nil {
		return ClusterInput{}, fmt.Errorf("lock cluster %s: %w", clusterID, err)
	}
	in := ClusterInput{ClusterID: clusterID, NodeHosts: map[string]uuid.UUID{}}
	nodes, err := q.ListClusterNodeHosts(ctx, gen.ListClusterNodeHostsParams{OrgID: orgID, ClusterID: clusterID})
	if err != nil {
		return ClusterInput{}, fmt.Errorf("cluster nodes: %w", err)
	}
	for _, n := range nodes {
		in.NodeHosts[n.Name] = n.HostID
	}
	open, err := q.ListOpenClusterAlerts(ctx, gen.ListOpenClusterAlertsParams{OrgID: orgID, ClusterID: clusterID})
	if err != nil {
		return ClusterInput{}, fmt.Errorf("open cluster alerts: %w", err)
	}
	seen := make(map[string]bool, len(keys)+len(open))
	all := make([]string, 0, len(keys)+len(open))
	add := func(k string) {
		if !seen[k] {
			seen[k] = true
			all = append(all, k)
		}
	}
	for _, k := range keys {
		add(k)
	}
	for _, r := range open {
		a := toAlert(r)
		in.Open = append(in.Open, a)
		add(subjectKey(a.Subject.Item, a.Subject.Metric))
	}
	if len(all) == 0 {
		return in, nil
	}
	in.Reporters, err = s.reporters(ctx, q, orgID, clusterID, all)
	return in, err
}

func (s *SQLStore) reporters(ctx context.Context, q *gen.Queries, orgID, clusterID uuid.UUID, keys []string) ([]Reporter, error) {
	items := make([]string, 0, len(keys))
	seen := make(map[string]bool, len(keys))
	for _, k := range keys {
		item, _, _ := strings.Cut(k, "\x1f")
		if !seen[item] {
			seen[item] = true
			items = append(items, item)
		}
	}
	rows, err := q.ListClusterReporterStates(ctx, gen.ListClusterReporterStatesParams{OrgID: orgID, ClusterID: clusterID, Items: items, Keys: keys})
	if err != nil {
		return nil, fmt.Errorf("cluster reporter states: %w", err)
	}
	out := make([]Reporter, len(rows))
	for i, r := range rows {
		ts := rules.TupleState{EvaluatedAt: r.EvaluatedAt, UnmeasuredAt: db.TimePtr(r.UnmeasuredAt)}
		out[i] = Reporter{
			HostID: r.HostID, Node: r.Node, Item: r.Item, Metric: r.Metric,
			State: rules.State(r.State), Since: r.Since, Flapping: r.Flapping,
			Value: r.LastValue, Label: r.LastLabel, Unmeasured: ts.UnmeasuredSinceJudged(), Shared: r.Shared,
		}
	}
	return out, nil
}

// MarkUnreported implements ClusterStore.
func (s *SQLStore) MarkUnreported(ctx context.Context, tx pgx.Tx, orgID uuid.UUID, marks []UnreportedMark) error {
	q := gen.New(tx)
	for _, m := range marks {
		if _, err := q.SetAlertUnreported(ctx, gen.SetAlertUnreportedParams{
			OrgID: orgID, ID: m.AlertID, Since: db.NullTime(m.Since),
		}); err != nil {
			return fmt.Errorf("mark alert %s unreported: %w", m.AlertID, err)
		}
	}
	return nil
}

// Reporters implements ClusterStore.
func (s *SQLStore) Reporters(ctx context.Context, orgID uuid.UUID, a Alert) ([]Reporter, error) {
	if !a.Subject.Merged() {
		return nil, nil
	}
	reps, err := s.reporters(ctx, gen.New(s.d), orgID, a.Subject.ClusterID, []string{subjectKey(a.Subject.Item, a.Subject.Metric)})
	if err != nil {
		return nil, err
	}
	// A storage's reporters are only the nodes that share it.
	out := reps[:0]
	for _, r := range reps {
		if strings.HasPrefix(r.Item, "storage/") && !r.Shared {
			continue
		}
		out = append(out, r)
	}
	return out, nil
}

// openMerged is ActionOpen for a merged subject (InsertMergedAlert), with
// its opened event.
func (s *SQLStore) openMerged(ctx context.Context, q *gen.Queries, orgID uuid.UUID, a Action) error {
	id, err := q.InsertMergedAlert(ctx, gen.InsertMergedAlertParams{
		OrgID: orgID, HostID: db.NullUUIDUnlessNil(a.Subject.HostID), ClusterID: a.Subject.ClusterID,
		CheckKey: a.Subject.CheckKey, Item: a.Subject.Item, Metric: a.Subject.Metric,
		OpenedAt: a.At, Severity: string(a.Severity), Detail: nullDetail(a.Detail), WasFlapping: a.Flapping,
	})
	if err != nil {
		return fmt.Errorf("insert merged alert: %w", err)
	}
	return q.InsertAlertEvent(ctx, gen.InsertAlertEventParams{
		OrgID: orgID, AlertID: id, At: a.At, Kind: eventOpened, Detail: nullDetail(a.Detail),
	})
}

// ResolvedAlert is a host-less alert with the target its windows resolve
// to: the same windows as Subject.MuteTarget's, by a key many alerts share.
type ResolvedAlert struct {
	Alert
	Target MuteTarget
}

// OpenHostlessAlerts implements ClusterStore.
func (s *SQLStore) OpenHostlessAlerts(ctx context.Context, orgID uuid.UUID) ([]ResolvedAlert, error) {
	rows, err := gen.New(s.d).ListOpenHostlessAlerts(ctx, orgID)
	if err != nil {
		return nil, fmt.Errorf("open hostless alerts: %w", err)
	}
	out := make([]ResolvedAlert, len(rows))
	for i, r := range rows {
		a := toAlert(gen.Alert{
			ID: r.ID, OrgID: r.OrgID, HostID: r.HostID, Scope: r.Scope, CheckKey: r.CheckKey, Item: r.Item, Metric: r.Metric,
			OpenedAt: r.OpenedAt, Severity: r.Severity, PeakSeverity: r.PeakSeverity, ClosedAt: r.ClosedAt, ClosedReason: r.ClosedReason,
			AcknowledgedAt: r.AcknowledgedAt, AcknowledgedBy: r.AcknowledgedBy, AcknowledgedSeverity: r.AcknowledgedSeverity,
			AckNote: r.AckNote, SnoozedUntil: r.SnoozedUntil, SnoozeUntilChange: r.SnoozeUntilChange, WasFlapping: r.WasFlapping,
			SeverityChangedAt: r.SeverityChangedAt, Detail: r.Detail, ContinuesAlertID: r.ContinuesAlertID,
			ClusterID: r.ClusterID, UnreportedSince: r.UnreportedSince,
		})
		out[i] = ResolvedAlert{Alert: a, Target: MuteTarget{HostID: r.MuteHostID, ClusterID: a.Subject.ClusterID}}
	}
	return out, nil
}
