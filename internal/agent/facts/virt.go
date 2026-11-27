package facts

// The facts behind Proxmox VE monitoring (backlog 3.133): pve_version marks
// a Proxmox VE node (the host page offers to turn its check on),
// machine_uuid and macs let the manager link a guest a node reports to the
// guest's own Pulsix host — a VM by its SMBIOS UUID, a container by a MAC
// address.

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"sort"
	"strings"
)

// The fact keys of this file.
const (
	KeyPVEVersion  = "pve_version"
	KeyMachineUUID = "machine_uuid"
	KeyMACs        = "macs"
)

type (
	// MachineUUIDer reads the machine's SMBIOS product UUID as the
	// platform prints it; "" when there is none or it cannot be read.
	MachineUUIDer interface {
		MachineUUID(ctx context.Context) (string, error)
	}
	// InterfacesProvider lists the network interfaces (net.Interfaces).
	InterfacesProvider interface {
		Interfaces(ctx context.Context) ([]net.Interface, error)
	}
	// PVEVersioner reports the installed Proxmox VE manager version; ""
	// when Proxmox VE is not installed.
	PVEVersioner interface {
		PVEVersion(ctx context.Context) (string, error)
	}
)

type (
	stdlibInterfaces struct{}
	// dpkgPVE reads the pve-manager package's version from dpkg's status
	// file: no process start, and absent everywhere but Debian.
	dpkgPVE struct{ path string }
)

func (stdlibInterfaces) Interfaces(context.Context) ([]net.Interface, error) {
	return net.Interfaces()
}

// maxDpkgStatus bounds the status file read (a full Proxmox install's is a
// few MiB).
const maxDpkgStatus = 64 << 20

func (d dpkgPVE) PVEVersion(context.Context) (string, error) {
	b, err := readBounded(d.path, maxDpkgStatus)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrPermission) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("pve version: %w", err)
	}
	return dpkgVersion(b, "pve-manager"), nil
}

// readBounded reads at most limit bytes of path.
func readBounded(path string, limit int64) ([]byte, error) {
	f, err := os.Open(path) //nolint:gosec // fixed system paths
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	var buf bytes.Buffer
	if _, err := buf.ReadFrom(&limitedReader{f: f, n: limit}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

type limitedReader struct {
	f *os.File
	n int64
}

func (l *limitedReader) Read(p []byte) (int, error) {
	if l.n <= 0 {
		return 0, errors.New("file too large")
	}
	if int64(len(p)) > l.n {
		p = p[:l.n]
	}
	n, err := l.f.Read(p)
	l.n -= int64(n)
	return n, err
}

// dpkgVersion returns the Version of package pkg in a dpkg status file
// when its Status says it is installed, "" otherwise.
func dpkgVersion(status []byte, pkg string) string {
	sc := bufio.NewScanner(bytes.NewReader(status))
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	var name, version, state string
	flush := func() string {
		if name == pkg && strings.HasSuffix(state, " installed") {
			return version
		}
		return ""
	}
	for sc.Scan() {
		line := sc.Text()
		if line == "" {
			if v := flush(); v != "" {
				return v
			}
			name, version, state = "", "", ""
			continue
		}
		switch {
		case strings.HasPrefix(line, "Package: "):
			name = strings.TrimSpace(strings.TrimPrefix(line, "Package: "))
		case strings.HasPrefix(line, "Version: "):
			version = strings.TrimSpace(strings.TrimPrefix(line, "Version: "))
		case strings.HasPrefix(line, "Status: "):
			state = strings.TrimSpace(strings.TrimPrefix(line, "Status: "))
		}
	}
	return flush()
}

// placeholderUUIDs are product UUIDs firmware sets when it has none; a
// placeholder would link unrelated machines.
var placeholderUUIDs = map[string]bool{
	"00000000-0000-0000-0000-000000000000": true,
	"ffffffff-ffff-ffff-ffff-ffffffffffff": true,
	"03000200-0400-0500-0006-000700080009": true,
}

// NormalizeUUID lowercases and trims a product UUID and returns "" for
// anything that is not the 36-character textual form or is a placeholder.
func NormalizeUUID(s string) string {
	u := strings.ToLower(strings.TrimSpace(s))
	if len(u) != 36 || placeholderUUIDs[u] {
		return ""
	}
	for i, r := range u {
		switch i {
		case 8, 13, 18, 23:
			if r != '-' {
				return ""
			}
		default:
			if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
				return ""
			}
		}
	}
	return u
}

func (c *Collector) machineUUID(ctx context.Context) (string, error) {
	if c.UUID == nil {
		return "", nil
	}
	u, err := c.UUID.MachineUUID(ctx)
	if err != nil {
		return "", fmt.Errorf("machine uuid: %w", err)
	}
	return NormalizeUUID(u), nil
}

func (c *Collector) pveVersion(ctx context.Context) (string, error) {
	if c.PVE == nil {
		return "", nil
	}
	return c.PVE.PVEVersion(ctx)
}

// virtualIfacePrefixes are the host-side virtual interfaces whose
// addresses say nothing about the machine: container veths, bridges and
// overlay devices, and Proxmox's firewall bridges.
var virtualIfacePrefixes = []string{
	"veth", "docker", "br-", "virbr", "cni", "flannel", "cali", "vxlan", "tap", "fwbr", "fwpr", "fwln",
}

// macs returns the reportable hardware addresses, lowercased, sorted and
// de-duplicated, as many whole entries as fit MaxValueLen joined by commas.
func (c *Collector) macs(ctx context.Context) (string, error) {
	if c.Ifaces == nil {
		return "", nil
	}
	ifs, err := c.Ifaces.Interfaces(ctx)
	if err != nil {
		return "", fmt.Errorf("network interfaces: %w", err)
	}
	seen := map[string]bool{}
	var out []string
	for _, i := range ifs {
		if i.Flags&net.FlagLoopback != 0 || len(i.HardwareAddr) != 6 || virtualIface(i.Name) {
			continue
		}
		m := strings.ToLower(i.HardwareAddr.String())
		if m == "00:00:00:00:00:00" || seen[m] {
			continue
		}
		seen[m] = true
		out = append(out, m)
	}
	sort.Strings(out)
	var b strings.Builder
	for _, m := range out {
		if b.Len()+len(m)+1 > MaxValueLen {
			break
		}
		if b.Len() > 0 {
			b.WriteByte(',')
		}
		b.WriteString(m)
	}
	return b.String(), nil
}

func virtualIface(name string) bool {
	for _, p := range virtualIfacePrefixes {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

// containerSystems are the virtualization systems gopsutil names for a
// container: one shares its host's DMI, so its product UUID is the host's.
var containerSystems = map[string]bool{
	"lxc": true, "lxd": true, "docker": true, "podman": true, "openvz": true, "systemd-nspawn": true, "containerd": true,
}

// inContainer reports whether the host is a container guest.
func inContainer(system, role string) bool { return role == "guest" && containerSystems[system] }
