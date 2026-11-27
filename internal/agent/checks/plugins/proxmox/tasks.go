package proxmox

// Backups from the node's task history (owner decision 9, fix round 1): a
// guest backed up only to a storage that needs a mount (NFS, CIFS), which
// the plugin never lists, still gets a backup age. The node's finished
// vzdump tasks are read without mounting anything — /nodes/{node}/tasks
// reads the task index under /var/log/pve — and a successful single-guest
// task (its id is the VMID, its status OK) counts at its end; a task that
// backed up several guests (no id) has its log read once for "Finished
// Backup of VM <id>" lines, which count at the task's end. The newest of
// this and the storage listings wins. Only this node's tasks are seen: a
// guest migrated here keeps the backups taken on its old node only through
// the storage listings.

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"time"
)

const (
	// taskWindow is how far back the first read of the history goes.
	taskWindow = 31 * 24 * time.Hour
	// maxTaskLogs bounds the task logs one refresh reads; the rest are read
	// on the next refreshes.
	maxTaskLogs = 50
	// taskListLimit bounds one read of the task list.
	taskListLimit = 1000
)

// task is one row of /nodes/{node}/tasks.
type task struct {
	UPID      string  `json:"upid"`
	Type      string  `json:"type"`
	ID        string  `json:"id"`
	Status    string  `json:"status"`
	StartTime flexNum `json:"starttime"`
	EndTime   flexNum `json:"endtime"`
}

// taskLogLine is one row of /nodes/{node}/tasks/{upid}/log.
type taskLogLine struct {
	N flexNum `json:"n"`
	T string  `json:"t"`
}

var finishedBackup = regexp.MustCompile(`Finished Backup of VM (\d+) `)

// taskHistory is what the refreshes learned from the task history so far:
// the newest successful backup per guest, the tasks already read and how
// far the list was read. Only the refresh goroutine touches it (one at a
// time, slowState.running).
type taskHistory struct {
	backups map[string]time.Time
	read    map[string]bool
	since   time.Time
}

// refreshTasks reads the vzdump tasks finished since the last read and
// adds their backups to h.backups.
func (p *plugin) refreshTasks(ctx context.Context, node string, h *taskHistory, now time.Time) error {
	if h.backups == nil {
		h.backups, h.read, h.since = map[string]time.Time{}, map[string]bool{}, now.Add(-taskWindow)
	}
	path := "/nodes/" + node + "/tasks"
	b, err := p.src.Get(ctx, path, "--typefilter", "vzdump", "--source", "archive",
		"--since", strconv.FormatInt(h.since.Unix(), 10), "--limit", strconv.Itoa(taskListLimit))
	if err != nil {
		return err
	}
	tasks, err := decode[[]task](b, path)
	if err != nil {
		return err
	}
	logs := 0
	var errs []error
	newest := h.since
	// pending is the start of the earliest task left for a later refresh
	// (its log not read yet); the next read must not start after it.
	var pending time.Time
	leave := func(t task) {
		if start := time.Unix(int64(t.StartTime), 0).UTC(); pending.IsZero() || start.Before(pending) {
			pending = start
		}
	}
	for _, t := range tasks {
		if t.Type != "vzdump" || t.UPID == "" || t.EndTime <= 0 || h.read[t.UPID] {
			continue
		}
		end := time.Unix(int64(t.EndTime), 0).UTC()
		if id := t.ID; id != "" {
			h.read[t.UPID] = true
			if t.Status == "OK" {
				addNewest(h.backups, id, end)
			}
		} else {
			if logs >= maxTaskLogs {
				leave(t) // the next refresh reads it
				continue
			}
			logs++
			ids, err := p.taskBackups(ctx, node, t.UPID)
			if err != nil {
				errs = append(errs, err)
				leave(t)
				continue
			}
			h.read[t.UPID] = true
			for _, id := range ids {
				addNewest(h.backups, id, end)
			}
		}
		if start := time.Unix(int64(t.StartTime), 0).UTC(); start.After(newest) {
			newest = start
		}
	}
	// The next read starts at the newest task read, which it sees again and
	// skips; the read set forgets what the window no longer reaches.
	h.since = newest
	if !pending.IsZero() && pending.Before(newest) {
		h.since = pending
	}
	for upid := range h.read {
		if len(h.read) <= 4*taskListLimit {
			break
		}
		delete(h.read, upid)
	}
	if len(errs) > 0 {
		return fmt.Errorf("backup task logs: %w", errs[0])
	}
	return nil
}

// taskBackups returns the guests a backup task's log says it finished.
func (p *plugin) taskBackups(ctx context.Context, node, upid string) ([]string, error) {
	path := "/nodes/" + node + "/tasks/" + upid + "/log"
	b, err := p.src.Get(ctx, path, "--limit", "100000")
	if err != nil {
		return nil, err
	}
	lines, err := decode[[]taskLogLine](b, "the log of "+upid)
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, l := range lines {
		if m := finishedBackup.FindStringSubmatch(l.T); m != nil {
			ids = append(ids, m[1])
		}
	}
	return ids, nil
}

func addNewest(m map[string]time.Time, id string, t time.Time) {
	if t.After(m[id]) {
		m[id] = t
	}
}
