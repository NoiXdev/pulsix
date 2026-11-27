package facts_test

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"

	"github.com/shirou/gopsutil/v4/host"

	"github.com/noixdev/pulsix/internal/agent/facts"
)

type fixtureUUID struct {
	uuid string
	err  error
}

func (f fixtureUUID) MachineUUID(context.Context) (string, error) { return f.uuid, f.err }

type fixtureIfaces []net.Interface

func (f fixtureIfaces) Interfaces(context.Context) ([]net.Interface, error) { return f, nil }

type fixturePVE string

func (f fixturePVE) PVEVersion(context.Context) (string, error) { return string(f), nil }

func iface(name, mac string, flags net.Flags) net.Interface {
	hw, _ := net.ParseMAC(mac)
	return net.Interface{Name: name, HardwareAddr: hw, Flags: flags}
}

func TestMachineUUIDNormalised(t *testing.T) {
	got, err := (&facts.Collector{UUID: fixtureUUID{uuid: " 4C4C4544-0042-3510-8048-B4C04F4D4E32\n"}}).Collect(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got["machine_uuid"] != "4c4c4544-0042-3510-8048-b4c04f4d4e32" {
		t.Fatalf("machine_uuid = %q", got["machine_uuid"])
	}
}

func TestMachineUUIDPlaceholdersDropped(t *testing.T) {
	for _, u := range []string{
		"00000000-0000-0000-0000-000000000000", "FFFFFFFF-FFFF-FFFF-FFFF-FFFFFFFFFFFF",
		"03000200-0400-0500-0006-000700080009", "not-a-uuid", "",
	} {
		got, err := (&facts.Collector{UUID: fixtureUUID{uuid: u}}).Collect(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if v, ok := got["machine_uuid"]; ok {
			t.Errorf("%q reported as %q", u, v)
		}
	}
}

func TestMachineUUIDFaultIsAdvisory(t *testing.T) {
	got, err := (&facts.Collector{UUID: fixtureUUID{err: errors.New("wmi down")}, PVE: fixturePVE("8.2.4")}).Collect(context.Background())
	if err == nil || !strings.Contains(err.Error(), "machine uuid") {
		t.Fatalf("err = %v", err)
	}
	if got["pve_version"] != "8.2.4" {
		t.Fatalf("the other facts must still report: %v", got)
	}
}

func TestMACsFact(t *testing.T) {
	up := net.FlagUp
	got, err := (&facts.Collector{Ifaces: fixtureIfaces{
		iface("lo", "00:00:00:00:00:00", net.FlagLoopback|up),
		iface("eth1", "BC:24:11:AA:00:02", up),
		iface("eth0", "bc:24:11:aa:00:01", 0),
		iface("veth1234", "fe:00:00:00:00:01", up),
		iface("docker0", "02:42:00:00:00:01", up),
		iface("bond0", "bc:24:11:aa:00:01", up),
		{Name: "wg0", Flags: up},
	}}).Collect(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got["macs"] != "bc:24:11:aa:00:01,bc:24:11:aa:00:02" {
		t.Fatalf("macs = %q", got["macs"])
	}
}

func TestMACsFactCutAtWholeEntry(t *testing.T) {
	var ifs fixtureIfaces
	for i := 0; i < 40; i++ {
		ifs = append(ifs, iface("eth"+string(rune('a'+i%26))+string(rune('a'+i/26)), net.HardwareAddr{0x02, 0, 0, 0, 0, byte(i)}.String(), net.FlagUp))
	}
	got, err := (&facts.Collector{Ifaces: ifs}).Collect(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	v := got["macs"]
	if len(v) > facts.MaxValueLen || len(v)%18 != 17 {
		t.Fatalf("macs cut mid-entry: %d bytes", len(v))
	}
	if strings.Count(v, ",")+1 != 28 {
		t.Fatalf("want 28 whole entries, got %q", v)
	}
}

func TestPVEVersionFact(t *testing.T) {
	got, err := (&facts.Collector{PVE: fixturePVE("8.2.4")}).Collect(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got["pve_version"] != "8.2.4" {
		t.Fatalf("pve_version = %q", got["pve_version"])
	}
	got, _ = (&facts.Collector{PVE: fixturePVE("")}).Collect(context.Background())
	if _, ok := got["pve_version"]; ok {
		t.Fatal("no Proxmox VE: no pve_version")
	}
}

// TestContainerReportsNoMachineUUID (fix round 1, M8): a privileged
// container reads its node's product UUID, so a container reports none
// (it links by MAC); a VM and a bare-metal host do.
func TestContainerReportsNoMachineUUID(t *testing.T) {
	const u = "4c4c4544-0042-3510-8048-b4c04f4d4e32"
	for _, tc := range []struct {
		system, role string
		want         bool
	}{{"lxc", "guest", false}, {"docker", "guest", false}, {"kvm", "guest", true}, {"kvm", "host", true}, {"", "", true}} {
		got, _ := (&facts.Collector{
			Host: fixtureHost{info: &host.InfoStat{Hostname: "x", VirtualizationSystem: tc.system, VirtualizationRole: tc.role}},
			UUID: fixtureUUID{uuid: u},
		}).Collect(context.Background())
		if _, ok := got["machine_uuid"]; ok != tc.want {
			t.Errorf("%s/%s: machine_uuid reported = %v", tc.system, tc.role, ok)
		}
	}
}
