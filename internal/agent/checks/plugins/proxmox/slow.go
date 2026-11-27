package proxmox

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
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
}

// refreshSlow re-reads the slow tier when it is due.
func (p *plugin) refreshSlow(ctx context.Context, node string, storages []resource, now time.Time) {
	if !p.slow.at.IsZero() && now.Sub(p.slow.at) < refreshEvery {
		return
	}
	prev := p.slow.perStorage
	s := slowTier{at: now, updates: -1, perStorage: map[string]map[string]time.Time{}}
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
			if old, ok := prev[st]; ok {
				s.perStorage[st] = old
			}
			continue
		}
		s.perStorage[st] = got
	}
	s.backups = map[string]time.Time{}
	for _, m := range s.perStorage {
		for id, t := range m {
			if t.After(s.backups[id]) {
				s.backups[id] = t
			}
		}
	}
	p.slow = s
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
