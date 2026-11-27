package proxmox

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/noixdev/pulsix/internal/agent/checks"
)

// fixtureNow is the fixtures' "now" (2026-11-27 10:00 UTC, the time the
// HA status fixture names).
var fixtureNow = time.Unix(1795773600, 0).UTC()

// fixtureSource answers from a testdata directory, file for file
// (testdata/README.md), and counts the calls.
type fixtureSource struct {
	dir   string
	node  bool
	mu    sync.Mutex
	calls map[string]int
	fail  map[string]error // by API path or file path
	reads map[string]int
}

func newFixture(t *testing.T, dir string) *fixtureSource {
	t.Helper()
	return &fixtureSource{dir: filepath.Join("testdata", dir), node: true, calls: map[string]int{}, fail: map[string]error{}, reads: map[string]int{}}
}

func (f *fixtureSource) Node() bool { return f.node }

func (f *fixtureSource) Get(_ context.Context, path string, args ...string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	key := strings.TrimSpace(path + " " + strings.Join(args, " "))
	f.calls[key]++
	if err := f.fail[path]; err != nil {
		return nil, err
	}
	parts := strings.Split(strings.Trim(path, "/"), "/")
	var name string
	switch {
	case path == "/cluster/status":
		name = "cluster_status.json"
	case path == "/cluster/resources":
		name = "cluster_resources.json"
	case path == "/cluster/ha/status/current":
		name = "ha_status.json"
	case path == "/cluster/ceph/status":
		name = "ceph_status.json"
	case path == "/storage":
		name = "storage.json"
	case len(parts) == 3 && parts[0] == "nodes" && parts[2] == "tasks":
		if !strings.HasPrefix(strings.Join(args, " "), "--typefilter vzdump --source archive --since ") {
			return nil, fmt.Errorf("unexpected task args %v", args)
		}
		name = "tasks.json"
	case len(parts) == 5 && parts[0] == "nodes" && parts[2] == "tasks" && parts[4] == "log":
		name = "tasklog_" + strings.ReplaceAll(parts[3], ":", "_") + ".json"
	case len(parts) == 3 && parts[0] == "nodes":
		name = map[string]string{"status": "node_status.json", "replication": "replication.json", "subscription": "subscription.json"}[parts[2]]
	case len(parts) == 4 && parts[0] == "nodes" && parts[2] == "apt":
		name = "apt_update.json"
	case len(parts) == 5 && parts[0] == "nodes" && parts[2] == "storage" && parts[4] == "content":
		if strings.Join(args, " ") != "--content backup" {
			return nil, fmt.Errorf("unexpected content args %v", args)
		}
		name = "content_" + parts[3] + ".json"
	}
	if name == "" {
		return nil, fmt.Errorf("fixture: no answer for %s", path)
	}
	return os.ReadFile(filepath.Join(f.dir, name))
}

func (f *fixtureSource) ReadFile(path string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads[path]++
	if err := f.fail[path]; err != nil {
		return nil, err
	}
	name := filepath.Base(path)
	switch name {
	case ".members":
		name = "members.json"
	case "resources.cfg":
		name = "ha_resources.cfg"
	}
	switch {
	case strings.Contains(path, "/qemu-server/"):
		name = "qemu-" + name
	case strings.Contains(path, "/lxc/"):
		name = "lxc-" + name
	}
	b, err := os.ReadFile(filepath.Join(f.dir, name))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fs.ErrNotExist
	}
	return b, err
}

// total is how many pvesh calls the source answered.
func (f *fixtureSource) total() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		n += c
	}
	return n
}

func (f *fixtureSource) count(key string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[key]
}

func newTestPlugin(src Source, now *time.Time) *plugin {
	return &plugin{src: src, now: func() time.Time { return *now }}
}

// settled collects once, waits for the slow tier's background refresh the
// round started, and collects again: what a node reports from its second
// round on.
func settled(t *testing.T, p *plugin, params map[string]any) ([]checks.Observation, *checks.Inventory, error) {
	t.Helper()
	_, _, _ = p.CollectInventory(context.Background(), params)
	p.slowState.wg.Wait()
	return p.CollectInventory(context.Background(), params)
}

// byKey indexes observations by "<item> <metric>".
func byKey(obs []checks.Observation) map[string]checks.Observation {
	out := map[string]checks.Observation{}
	for _, o := range obs {
		out[o.Item+" "+o.Metric] = o
	}
	return out
}

func wantValue(t *testing.T, got map[string]checks.Observation, key string, want float64) {
	t.Helper()
	o, ok := got[key]
	if !ok || o.Value == nil {
		t.Errorf("%s: no value (%+v)", key, o)
		return
	}
	if d := *o.Value - want; d > 1e-6 || d < -1e-6 {
		t.Errorf("%s = %v, want %v", key, *o.Value, want)
	}
}

func wantLabel(t *testing.T, got map[string]checks.Observation, key, want string) {
	t.Helper()
	o, ok := got[key]
	if !ok || o.Label == nil || *o.Label != want {
		t.Errorf("%s: label %+v, want %q", key, o, want)
	}
}

func wantAbsent(t *testing.T, got map[string]checks.Observation, key string) {
	t.Helper()
	if o, ok := got[key]; ok {
		t.Errorf("%s reported: %+v", key, o)
	}
}
