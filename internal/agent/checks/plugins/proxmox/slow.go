package proxmox

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
)

// refreshEvery is how long the slow tier's answers (storage configuration,
// subscription, pending updates, backups) and the guest configurations are
// reused (spec: backup listings about every 15 minutes).
const refreshEvery = 15 * time.Minute

// slowTier is the cached part of a node's state.
type slowTier struct {
	at time.Time
	// subscription is the status word; "" unknown.
	subscription string
	subErr       error
	// updates is the number of pending package updates; -1 unknown.
	updates    int
	updatesErr error
	// backups is the newest backup per VMID over the storages listed, and
	// perStorage the last successful listing of each, kept while a listing
	// fails.
	backups    map[string]time.Time
	perStorage map[string]map[string]time.Time
	backupErrs []error
	// version is the pve-manager version from /nodes/{node}/status.
	version    string
	versionErr error
	// ceph is the Ceph health when cephSeen (Ceph set up and installed
	// on this node).
	ceph     string
	cephErr  error
	cephSeen bool
}

// slowBudget bounds one refresh of the slow tier, all its calls together:
// a dead backup server costs one refresh its listings, never a round.
const slowBudget = 3 * time.Minute

// slowState is the slow tier's shared state: the last finished refresh and
// whether one runs. The refresh runs on its own goroutine, outside the
// round (fix round 1, M4), so a dead backup server or a long task history
// never delays the node's metrics; the round reads the last finished one.
type slowState struct {
	mu      sync.Mutex
	last    slowTier
	started time.Time
	running bool
	wg      sync.WaitGroup // tests wait for a refresh
	// tasks is the backup task history read so far (tasks.go), touched only
	// by the running refresh.
	tasks taskHistory
}

// slowSnapshot is the last finished refresh; before the first one every
// value is unknown (fix round 1, M1).
func (p *plugin) slowSnapshot() slowTier {
	p.slowState.mu.Lock()
	defer p.slowState.mu.Unlock()
	if p.slowState.last.at.IsZero() {
		return slowTier{updates: -1}
	}
	return p.slowState.last
}

// maybeRefreshSlow starts a refresh in the background when one is due
// (none yet, or refreshEvery since the last start) and none is running.
func (p *plugin) maybeRefreshSlow(node string, storages []resource, now time.Time) {
	st := &p.slowState
	st.mu.Lock()
	if st.running || (!st.started.IsZero() && now.Sub(st.started) < refreshEvery) {
		st.mu.Unlock()
		return
	}
	st.running, st.started = true, now
	prev := st.last
	st.wg.Add(1)
	st.mu.Unlock()
	go func() {
		defer st.wg.Done()
		ctx, cancel := context.WithTimeout(context.Background(), slowBudget)
		defer cancel()
		next := p.refreshSlow(ctx, node, storages, prev, now)
		if err := p.refreshTasks(ctx, node, &st.tasks, now); err != nil {
			next.backupErrs = append(next.backupErrs, err)
		}
		mergeNewest(next.backups, st.tasks.backups)
		st.mu.Lock()
		st.last, st.running = next, false
		st.mu.Unlock()
	}()
}

// refreshSlow reads the slow tier once: the node's version, Ceph health,
// subscription, pending updates, the storage configuration, the backup listings of the storages that need
// no mount and the node's backup task history. A failed listing keeps its
// previous result.
func (p *plugin) refreshSlow(ctx context.Context, node string, storages []resource, prev slowTier, now time.Time) slowTier {
	s := slowTier{at: now, updates: -1, perStorage: map[string]map[string]time.Time{}}
	if b, err := p.src.Get(ctx, "/nodes/"+node+"/status"); err != nil {
		s.versionErr = err
	} else if v, err := decode[nodeStatus](b, "/nodes/"+node+"/status"); err != nil {
		s.versionErr = err
	} else {
		s.version = managerVersion(v.PVEVersion)
	}
	if p.cephHere() {
		b, err := p.src.Get(ctx, "/cluster/ceph/status")
		var cs cephStatus
		if err == nil {
			cs, err = decode[cephStatus](b, "/cluster/ceph/status")
		}
		switch {
		case err != nil && cephNotHere(err):
			// Ceph is set up in the cluster but not on this node.
		case err != nil:
			s.cephSeen, s.cephErr = true, err
		default:
			s.cephSeen, s.ceph = true, cs.Health.Status
		}
	}
	if b, err := p.src.Get(ctx, "/nodes/"+node+"/subscription"); err != nil {
		s.subErr = err
	} else if v, err := decode[subscription](b, "subscription"); err != nil {
		s.subErr = err
	} else {
		s.subscription = v.Status
	}
	if b, err := p.src.Get(ctx, "/nodes/"+node+"/apt/update"); err != nil {
		s.updatesErr = err
	} else if v, err := decode[[]map[string]any](b, "apt/update"); err != nil {
		s.updatesErr = err
	} else {
		s.updates = len(v)
	}
	var cfg map[string]storageConfig
	if b, err := p.src.Get(ctx, "/storage"); err != nil {
		s.backupErrs = append(s.backupErrs, err)
	} else if v, err := decode[[]storageConfig](b, "storage"); err != nil {
		s.backupErrs = append(s.backupErrs, err)
	} else {
		cfg = make(map[string]storageConfig, len(v))
		for _, c := range v {
			cfg[c.Storage] = c
		}
	}
	for _, st := range backupStorages(storages, cfg) {
		got, err := p.listBackups(ctx, node, st)
		if err != nil {
			s.backupErrs = append(s.backupErrs, err)
			if old, ok := prev.perStorage[st]; ok {
				s.perStorage[st] = old
			}
			continue
		}
		s.perStorage[st] = got
	}
	s.backups = map[string]time.Time{}
	for _, m := range s.perStorage {
		mergeNewest(s.backups, m)
	}
	return s
}

// mergeNewest keeps, per guest, the newest backup of dst and src.
func mergeNewest(dst, src map[string]time.Time) {
	for id, t := range src {
		if t.After(dst[id]) {
			dst[id] = t
		}
	}
}

// backupStorages are the storages whose backups the plugin lists: those
// on this node that hold backups, are available, and need no mount — a
// Proxmox Backup Server, or a directory that is neither shared nor a
// mount point (spec: the agent's sandbox must never activate a storage).
// Without the storage configuration only Proxmox Backup Servers qualify.
func backupStorages(storages []resource, cfg map[string]storageConfig) []string {
	var out []string
	for _, r := range storages {
		if r.Status != "available" || !slices.Contains(strings.Split(r.Content, ","), "backup") {
			continue
		}
		c, known := cfg[r.Storage]
		if known && bool(c.Disable) {
			continue
		}
		switch r.PluginType {
		case "pbs":
			out = append(out, r.Storage)
		case "dir":
			if known && !bool(r.Shared) && !bool(c.Shared) && c.IsMountpoint == "" {
				out = append(out, r.Storage)
			}
		}
	}
	slices.Sort(out)
	return out
}

func (p *plugin) listBackups(ctx context.Context, node, storage string) (map[string]time.Time, error) {
	b, err := p.src.Get(ctx, "/nodes/"+node+"/storage/"+storage+"/content", "--content", "backup")
	if err != nil {
		return nil, err
	}
	entries, err := decode[[]backupEntry](b, "backups of "+storage)
	if err != nil {
		return nil, err
	}
	out := map[string]time.Time{}
	for _, e := range entries {
		if e.VMID <= 0 || e.CTime <= 0 {
			continue
		}
		id, t := vmidString(e.VMID), time.Unix(int64(e.CTime), 0).UTC()
		if t.After(out[id]) {
			out[id] = t
		}
	}
	return out, nil
}

// backupErr joins the listing failures of the last refresh, if any.
func (s slowTier) backupErr() error {
	if len(s.backupErrs) == 0 {
		return nil
	}
	return fmt.Errorf("backup listing: %w", errors.Join(s.backupErrs...))
}
