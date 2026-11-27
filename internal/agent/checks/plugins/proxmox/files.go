package proxmox

// The fast round's files (fix round 1, spike of 2026-11-27): every pvesh
// call costs about 1.3 CPU-seconds of Perl start-up, so the round reads
// what the cluster file system already keeps as plain files instead of
// asking the API for it —
//
//   - /etc/pve/.members: this node's name, and on a cluster its name,
//     quorum, size and each member's online state (pmxcfs's status
//     file, in place of /cluster/status);
//   - /etc/pve/ha/resources.cfg: the guests HA manages and the state it
//     is asked to keep (in place of /cluster/ha/status/current);
//   - /etc/pve/replication.cfg and /var/lib/pve-manager/
//     pve-replication-state.json: the replication jobs and their last run
//     (in place of /nodes/{node}/replication, which takes a cfs write
//     lock and fails under ProtectSystem=strict);
//   - /proc/loadavg.
//
// pmxcfs's .rrd (the guests' and storages' latest statistics) would save
// the one pvesh call left, /cluster/resources, but its line layout changed
// with Proxmox VE 9 and was not recorded; it is left for a recorded spike.

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strconv"
	"strings"
)

const (
	membersPath          = "/etc/pve/.members"
	haResourcesPath      = "/etc/pve/ha/resources.cfg"
	replicationPath      = "/etc/pve/replication.cfg"
	replicationStatePath = "/var/lib/pve-manager/pve-replication-state.json"
	loadavgPath          = "/proc/loadavg"
)

// membersFile is /etc/pve/.members.
type membersFile struct {
	NodeName string `json:"nodename"`
	Cluster  *struct {
		Name    string   `json:"name"`
		Nodes   flexNum  `json:"nodes"`
		Quorate flexBool `json:"quorate"`
	} `json:"cluster"`
	NodeList map[string]struct {
		ID     flexNum  `json:"id"`
		Online flexBool `json:"online"`
	} `json:"nodelist"`
}

// readMembers reads this node's name, the cluster (none on a standalone
// node) and the members, sorted by name. A standalone node is its own one
// online member.
func (p *plugin) readMembers(r *round) error {
	b, err := p.src.ReadFile(membersPath)
	if err != nil {
		return fmt.Errorf("read %s: %w", membersPath, err)
	}
	var m membersFile
	if err := json.Unmarshal(b, &m); err != nil {
		return fmt.Errorf("read %s: %w", membersPath, err)
	}
	if m.NodeName == "" {
		return fmt.Errorf("%s names no node", membersPath)
	}
	r.node = m.NodeName
	if m.Cluster == nil || m.Cluster.Name == "" {
		r.members = []statusEntry{{Type: "node", Name: m.NodeName, Local: true, Online: true}}
		return nil
	}
	r.cluster = &statusEntry{Type: "cluster", Name: m.Cluster.Name, Nodes: m.Cluster.Nodes, Quorate: m.Cluster.Quorate}
	for name, n := range m.NodeList {
		r.members = append(r.members, statusEntry{Type: "node", Name: name, Online: n.Online, Local: name == m.NodeName})
	}
	slices.SortFunc(r.members, func(a, b statusEntry) int { return strings.Compare(a.Name, b.Name) })
	return nil
}

// sectionConfig parses a Proxmox section config ("type: id" headers,
// indented "key value" properties) into its sections in file order.
type section struct {
	kind, id string
	props    map[string]string
}

func parseSections(b []byte) []section {
	var out []section
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		line := sc.Text()
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if line[0] != ' ' && line[0] != '\t' {
			kind, id, ok := strings.Cut(trimmed, ":")
			if ok {
				out = append(out, section{kind: strings.TrimSpace(kind), id: strings.TrimSpace(id), props: map[string]string{}})
			}
			continue
		}
		if len(out) == 0 {
			continue
		}
		key, val, _ := strings.Cut(trimmed, " ")
		out[len(out)-1].props[key] = strings.TrimSpace(val)
	}
	return out
}

// haConfig reads the HA resources: "<type>/<vmid>" to the requested state
// ("started" when the entry names none). A cluster without HA has no
// file.
func (p *plugin) haConfig() (map[string]string, error) {
	b, err := p.src.ReadFile(haResourcesPath)
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", haResourcesPath, err)
	}
	out := map[string]string{}
	for _, s := range parseSections(b) {
		key, ok := haKey(s.kind + ":" + s.id)
		if !ok {
			continue
		}
		state := s.props["state"]
		if state == "" {
			state = "started"
		}
		out[key] = state
	}
	return out, nil
}

// replicationState is one job's last run as pve-replication-state.json
// keeps it, by guest and job id.
type replicationState struct {
	LastSync  flexNum `json:"last_sync"`
	FailCount flexNum `json:"fail_count"`
	Error     string  `json:"error"`
}

// replicationJobs reads the replication jobs of the given guests and this
// node's record of their last runs. No file means no jobs.
func (p *plugin) replicationJobs(guests map[string]bool) ([]replicationJob, error) {
	b, err := p.src.ReadFile(replicationPath)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", replicationPath, err)
	}
	states := map[string]map[string]replicationState{}
	if sb, err := p.src.ReadFile(replicationStatePath); err == nil {
		if err := json.Unmarshal(sb, &states); err != nil {
			return nil, fmt.Errorf("read %s: %w", replicationStatePath, err)
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("read %s: %w", replicationStatePath, err)
	}
	var jobs []replicationJob
	for _, s := range parseSections(b) {
		guest, _, ok := strings.Cut(s.id, "-")
		if s.kind != "local" || !ok || !guests[guest] || s.props["disable"] == "1" {
			continue
		}
		vmid, err := strconv.Atoi(guest)
		if err != nil {
			continue
		}
		st := states[guest][s.id]
		jobs = append(jobs, replicationJob{ID: s.id, Guest: flexNum(vmid), Target: s.props["target"],
			LastSync: st.LastSync, FailCount: st.FailCount, Error: st.Error})
	}
	return jobs, nil
}

// load1 reads the one-minute load average.
func (p *plugin) load1() (float64, error) {
	b, err := p.src.ReadFile(loadavgPath)
	if err != nil {
		return 0, err
	}
	fields := strings.Fields(string(b))
	if len(fields) == 0 {
		return 0, fmt.Errorf("%s is empty", loadavgPath)
	}
	return strconv.ParseFloat(fields[0], 64)
}
