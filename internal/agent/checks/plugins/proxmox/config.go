package proxmox

import (
	"bufio"
	"bytes"
	"strings"
	"time"
)

// guestConfig is what the plugin reads from a guest's configuration file
// (qm.conf(5), pct.conf(5)): only the main section, before the first
// snapshot section.
type guestConfig struct {
	onboot bool
	// uuid is a VM's SMBIOS UUID (smbios1: uuid=…), lowercased.
	uuid string
	// macs are a container's interface addresses (netN: …,hwaddr=…),
	// lowercased.
	macs []string
}

// configPath is the guest's configuration file in the cluster file
// system: the file the API itself reads, without a pvesh process per
// guest.
func configPath(node, typ, vmid string) string {
	dir := "qemu-server"
	if typ == "lxc" {
		dir = "lxc"
	}
	return "/etc/pve/nodes/" + node + "/" + dir + "/" + vmid + ".conf"
}

// parseGuestConfig reads onboot, smbios1 and the netN lines of a guest
// configuration.
func parseGuestConfig(b []byte, typ string) guestConfig {
	var c guestConfig
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if strings.HasPrefix(line, "[") {
			break // the first snapshot or pending section
		}
		key, val, ok := strings.Cut(line, ":")
		if !ok || strings.HasPrefix(line, "#") {
			continue
		}
		key, val = strings.TrimSpace(key), strings.TrimSpace(val)
		switch {
		case key == "onboot":
			c.onboot = val == "1"
		case key == "smbios1" && typ == "qemu":
			c.uuid = strings.ToLower(optionValue(val, "uuid"))
		case strings.HasPrefix(key, "net") && typ == "lxc":
			if mac := optionValue(val, "hwaddr"); mac != "" && len(c.macs) < maxMACs {
				c.macs = append(c.macs, strings.ToLower(mac))
			}
		}
	}
	return c
}

// optionValue returns key's value in a property string "a=1,b=2".
func optionValue(prop, key string) string {
	for _, part := range strings.Split(prop, ",") {
		k, v, ok := strings.Cut(part, "=")
		if ok && strings.TrimSpace(k) == key {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// cachedConfig is a guest configuration and when it was read.
type cachedConfig struct {
	cfg guestConfig
	at  time.Time
}

// guestConfigs returns each guest's configuration: from the cache while it
// is younger than refreshEvery, read again otherwise, and at once for a
// guest the cache does not know (a new or migrated guest). Guests no longer
// listed leave the cache. A file that cannot be read keeps the guest's
// last configuration, retried next round (fix round 1, B1: an empty UUID
// for one round would let a restored copy take the guest's host); a guest
// never read gives the zero configuration (not onboot, no identifiers).
func (p *plugin) guestConfigs(node string, guests []resource, now time.Time) map[string]guestConfig {
	next := make(map[string]cachedConfig, len(guests))
	out := make(map[string]guestConfig, len(guests))
	for _, g := range guests {
		id := g.Type + "/" + vmidString(g.VMID)
		if c, ok := p.configs[id]; ok && now.Sub(c.at) < refreshEvery {
			next[id], out[id] = c, c.cfg
			continue
		}
		b, err := p.src.ReadFile(configPath(node, g.Type, vmidString(g.VMID)))
		if err != nil {
			if c, ok := p.configs[id]; ok {
				next[id], out[id] = c, c.cfg
			}
			continue
		}
		c := cachedConfig{cfg: parseGuestConfig(b, g.Type), at: now}
		next[id], out[id] = c, c.cfg
	}
	p.configs = next
	return out
}
