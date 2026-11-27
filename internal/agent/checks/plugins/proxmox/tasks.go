package proxmox

// Backups from the node's task history (owner decision 9, fix round 1): a
// guest backed up only to a storage that needs a mount (NFS, CIFS), which
// the plugin never lists, still gets a backup age. The node's finished
// vzdump tasks are read without mounting anything — /nodes/{node}/tasks
// reads the task index under /var/log/pve — and a successful single-guest
// task (its id is the VMID, its status OK) counts at its end; a task that
// backed up several guests (no id) has its log read once, page by page,
// for "Finished Backup of VM <id>" lines, which count at the task's end.
// Every refresh lists the last taskLookBack again and skips what it read. The newest of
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
	// taskLookBack is how far back every later read starts (fix round 2,
	// N1): the list holds finished tasks only and filters by start time,
	// so a long job that ends after a task started later than it must
	// still be listed. A backup job running longer than this is missed.
	taskLookBack = 3 * 24 * time.Hour
	// maxTaskLogs bounds the task logs one refresh reads; the rest are read
	// on the next refreshes.
	maxTaskLogs = 50
	// taskListLimit bounds one read of the task list.
	taskListLimit = 1000
	// logPage is how many log lines one read asks for, and maxLogPages how
	// many pages one log may take (fix round 2, N6): a job of hundreds of
	// guests writes far more than one pvesh answer may hold.
	logPage     = 5000
	maxLogPages = 200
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
// the newest successful backup per guest and the tasks already read, by
// UPID with their start. Only the refresh goroutine touches it (one at a
// time, slowState.running).
type taskHistory struct {
	backups map[string]time.Time
	read    map[string]time.Time
	started bool
}

// refreshTasks reads the vzdump tasks finished in the window — 31 days the
// first time, taskLookBack after — and adds the backups of those not read
// before. A task read is remembered until it leaves the window; one whose
// log could not be read, or that waits for the log cap, is read again by
// a later refresh while it is in the window.
func (p *plugin) refreshTasks(ctx context.Context, node string, h *taskHistory, now time.Time) error {
	since := now.Add(-taskLookBack)
	if !h.started {
		h.backups, h.read, h.started = map[string]time.Time{}, map[string]time.Time{}, true
		since = now.Add(-taskWindow)
	}
	path := "/nodes/" + node + "/tasks"
	b, err := p.src.Get(ctx, path, "--typefilter", "vzdump", "--source", "archive",
		"--since", strconv.FormatInt(since.Unix(), 10), "--limit", strconv.Itoa(taskListLimit))
	if err != nil {
		return err
	}
	tasks, err := decode[[]task](b, path)
	if err != nil {
		return err
	}
	logs := 0
	var errs []error
	for _, t := range tasks {
		if t.Type != "vzdump" || t.UPID == "" || t.EndTime <= 0 {
			continue
		}
		if _, done := h.read[t.UPID]; done {
			continue
		}
		start := time.Unix(int64(t.StartTime), 0).UTC()
		end := time.Unix(int64(t.EndTime), 0).UTC()
		if id := t.ID; id != "" {
			h.read[t.UPID] = start
			if t.Status == "OK" {
				addNewest(h.backups, id, end)
			}
			continue
		}
		if logs >= maxTaskLogs {
			continue // a later refresh reads it
		}
		logs++
		ids, err := p.taskBackups(ctx, node, t.UPID)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		h.read[t.UPID] = start
		for _, id := range ids {
			addNewest(h.backups, id, end)
		}
	}
	for upid, start := range h.read {
		if start.Before(since) {
			delete(h.read, upid)
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("backup task logs: %w", errs[0])
	}
	return nil
}

// taskBackups returns the guests a backup task's log says it finished,
// reading the log a page at a time.
func (p *plugin) taskBackups(ctx context.Context, node, upid string) ([]string, error) {
	path := "/nodes/" + node + "/tasks/" + upid + "/log"
	var ids []string
	for page, start := 0, 0; page < maxLogPages; page++ {
		b, err := p.src.Get(ctx, path, "--start", strconv.Itoa(start), "--limit", strconv.Itoa(logPage))
		if err != nil {
			return nil, err
		}
		lines, err := decode[[]taskLogLine](b, "the log of "+upid)
		if err != nil {
			return nil, err
		}
		for _, l := range lines {
			if m := finishedBackup.FindStringSubmatch(l.T); m != nil {
				ids = append(ids, m[1])
			}
		}
		if len(lines) < logPage {
			return ids, nil
		}
		start += len(lines)
	}
	return nil, fmt.Errorf("the log of %s is longer than %d lines", upid, maxLogPages*logPage)
}

func addNewest(m map[string]time.Time, id string, t time.Time) {
	if t.After(m[id]) {
		m[id] = t
	}
}
