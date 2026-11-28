// The cluster half of Service (backlog 3.133a): the cluster pass Apply
// runs after a node's own lifecycle, and the muted filter's answer for
// cluster alerts without a host.
package alerts

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/noixdev/pulsix/internal/maintenance"
)

// applyCluster is the cluster pass for the evaluated node's cluster: load
// under the cluster's lock, ReconcileCluster, execute, mark.
func (s *Service) applyCluster(ctx context.Context, tx pgx.Tx, cs ClusterStore, orgID, clusterID uuid.UUID, keys []string, at time.Time) error {
	cin, err := cs.LoadClusterPass(ctx, tx, orgID, clusterID, keys)
	if err != nil {
		return fmt.Errorf("apply: cluster pass: %w", err)
	}
	cin.At = at
	v := ReconcileCluster(cin)
	if len(v.Actions) > 0 {
		if err := s.store.Execute(ctx, tx, orgID, v.Actions); err != nil {
			return fmt.Errorf("apply: execute cluster actions: %w", err)
		}
	}
	if err := cs.MarkUnreported(ctx, tx, orgID, v.Unreported); err != nil {
		return fmt.Errorf("apply: %w", err)
	}
	return nil
}

// mutedHostlessAlertIDs is mutedHostIDs for the open cluster alerts without
// a host (backlog 3.133a): their windows depend on the alert (its cluster,
// its guest's node), so each is decided by its resolved target — one
// lookup per distinct node and cluster, not per alert (fix round 1, M7) —
// and the answer is cached under the alert's own target too, so the rows'
// labels reuse it. None for a host filter (a host-less alert never matches
// it), for closed alerts, or on a store without the cluster port.
func (s *Service) mutedHostlessAlertIDs(ctx context.Context, orgID uuid.UUID, f Filter, now time.Time, cache map[MuteTarget][]maintenance.Occurrence) ([]uuid.UUID, error) {
	muted := []uuid.UUID{}
	cs, ok := s.store.(ClusterStore)
	if !ok || f.HostID != nil || (f.Open != nil && !*f.Open) {
		return muted, nil
	}
	open, err := cs.OpenHostlessAlerts(ctx, orgID)
	if err != nil {
		return nil, err
	}
	for _, a := range open {
		windows, ok := cache[a.Target]
		if !ok {
			if windows, err = s.store.WindowsFor(ctx, orgID, a.Target, now); err != nil {
				return nil, fmt.Errorf("windows for %+v: %w", a.Target, err)
			}
			cache[a.Target] = windows
		}
		cache[a.Subject.MuteTarget()] = windows
		if Mute(Alert{}, windows, now).Muted {
			muted = append(muted, a.ID)
		}
	}
	return muted, nil
}
