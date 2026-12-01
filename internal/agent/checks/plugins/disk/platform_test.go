package disk

import (
	"context"
	"reflect"
	"testing"

	"github.com/shirou/gopsutil/v4/disk"
)

func TestDiscoveredMountDarwin(t *testing.T) {
	tests := []struct {
		mount, fstype string
		want          bool
	}{
		{"/", "apfs", true},
		{"/System/Volumes/Data", "apfs", true},
		{"/Volumes/Backup", "apfs", true},
		{"/System/Volumes/VM", "apfs", false},
		{"/System/Volumes/Preboot", "apfs", false},
		{"/System/Volumes/Update/mnt1", "apfs", false},
		{"/dev", "devfs", false},
		{"/Volumes/Auto", "autofs", false},
		{"/Volumes/Null", "nullfs", false},
		{"/private/var/vm", "apfs", false},
	}
	for _, tt := range tests {
		t.Run(tt.mount, func(t *testing.T) {
			got := discoveredMount("darwin", disk.PartitionStat{Mountpoint: tt.mount, Fstype: tt.fstype}, nil)
			if got != tt.want {
				t.Errorf("discoveredMount(darwin, %s %s) = %v, want %v", tt.mount, tt.fstype, got, tt.want)
			}
		})
	}
}

func fakeDriveKind(m string) string {
	switch m {
	case "C:":
		return "fixed"
	case "D:":
		return "cdrom"
	case "Z:":
		return "remote"
	}
	return "other"
}

func TestDiscoveredMountWindows(t *testing.T) {
	for m, want := range map[string]bool{"C:": true, "D:": false, "Z:": false} {
		if got := discoveredMount("windows", disk.PartitionStat{Mountpoint: m, Fstype: "NTFS"}, fakeDriveKind); got != want {
			t.Errorf("discoveredMount(windows, %s) = %v, want %v", m, got, want)
		}
	}
	if discoveredMount("windows", disk.PartitionStat{Mountpoint: "C:"}, nil) {
		t.Error("a nil DriveKind must keep nothing")
	}
}

func windowsDisk(usage fixtureUsage) diskPlugin {
	return diskPlugin{
		GOOS:      "windows",
		DriveKind: fakeDriveKind,
		Partitions: fixturePartitions{parts: []disk.PartitionStat{
			{Mountpoint: "C:", Fstype: "NTFS"}, {Mountpoint: "D:", Fstype: "CDFS"}, {Mountpoint: "Z:", Fstype: "NTFS"},
		}},
		Usage: usage,
	}
}

func TestDiskOnWindowsOmitsInodes(t *testing.T) {
	p := windowsDisk(fixtureUsage{byMount: map[string]diskUsageResult{
		"C:": {stat: &disk.UsageStat{UsedPercent: 40, Free: 100, InodesUsedPercent: 0}},
	}})
	obs, err := p.Collect(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(obs) != 2 || obs[0].Item != "C:" || obs[0].Metric != "disk.used_pct" || obs[1].Metric != "disk.free_bytes" {
		t.Fatalf("obs = %+v, want exactly used_pct and free_bytes for C:", obs)
	}
}

func TestDiskOnWindowsUnreadableDriveOmitsInodesError(t *testing.T) {
	p := windowsDisk(fixtureUsage{byMount: map[string]diskUsageResult{}})
	obs, err := p.Collect(context.Background(), nil)
	if err == nil {
		t.Fatal("want the read error")
	}
	if got := metricItems(obs, "disk.inodes_used_pct"); len(got) != 0 {
		t.Errorf("inodes observations = %v, want none", got)
	}
	if len(obs) != 2 {
		t.Errorf("obs = %+v, want error observations for used_pct and free_bytes only", obs)
	}
}

func TestDiskExplicitMountsBypassTheWindowsFilter(t *testing.T) {
	p := windowsDisk(fixtureUsage{byMount: map[string]diskUsageResult{
		"D:": {stat: &disk.UsageStat{UsedPercent: 100, Free: 0}},
	}})
	obs, err := p.Collect(context.Background(), map[string]any{"mounts": []string{"D:"}})
	if err != nil {
		t.Fatal(err)
	}
	if got := metricItems(obs, "disk.used_pct"); !reflect.DeepEqual(got, []string{"D:"}) {
		t.Fatalf("used_pct items = %v, want [D:]", got)
	}
}

func TestReportsInodes(t *testing.T) {
	if reportsInodes("windows") || !reportsInodes("linux") || !reportsInodes("darwin") {
		t.Error("only windows lacks inodes")
	}
}

type mountRow struct {
	fstype, mount string
	want          bool
}

func checkLinuxMounts(t *testing.T, rows []mountRow) {
	t.Helper()
	for _, r := range rows {
		t.Run(r.fstype+" "+r.mount, func(t *testing.T) {
			got := discoveredMount("linux", disk.PartitionStat{Mountpoint: r.mount, Fstype: r.fstype}, nil)
			if got != r.want {
				t.Errorf("discoveredMount(linux, %s %s) = %v, want %v", r.fstype, r.mount, got, r.want)
			}
		})
	}
}

// A subset of a real Docker host's /proc/1/mountinfo.
func TestDiscoveredMountLinuxDockerHost(t *testing.T) {
	checkLinuxMounts(t, []mountRow{
		{"ext4", "/", true},
		{"ext4", "/var/lib/docker", true},
		{"proc", "/proc", false},
		{"sysfs", "/sys", false},
		{"cgroup2", "/sys/fs/cgroup", false},
		{"nsfs", "/run/docker/netns/12411d201ab8", false},
		{"nsfs", "/run/netns/services", false},
		{"debugfs", "/sys/kernel/debug", false},
		{"tracefs", "/sys/kernel/tracing", false},
		{"securityfs", "/sys/kernel/security", false},
		{"pstore", "/sys/fs/pstore", false},
		{"bpf", "/sys/fs/bpf", false},
		{"mqueue", "/dev/mqueue", false},
		{"devpts", "/dev/pts", false},
		{"configfs", "/sys/kernel/config", false},
		{"binfmt_misc", "/proc/sys/fs/binfmt_misc", false},
		{"fusectl", "/sys/fs/fuse/connections", false},
		{"rpc_pipefs", "/var/lib/nfs/rpc_pipefs", false},
		{"erofs", "/some/image", false},
		{"overlay", "/var/lib/docker/overlay2/abc/merged", false},
	})
}

func TestDiscoveredMountLinuxProxmoxHost(t *testing.T) {
	checkLinuxMounts(t, []mountRow{
		{"zfs", "/", true},
		{"zfs", "/rpool/data", true},
		{"zfs", "/rpool/data/subvol-100-disk-0", true},
		{"ext4", "/boot/efi", true},
		{"fuse.lxcfs", "/var/lib/lxcfs", false},
		{"nfs4", "/mnt/pve/nas", true},
		{"cifs", "/mnt/pve/share", true},
		{"autofs", "/proc/sys/fs/binfmt_misc", false},
		{"efivarfs", "/sys/firmware/efi/efivars", false},
		{"hugetlbfs", "/dev/hugepages", false},
		{"ramfs", "/run/credentials/x", false},
		{"selinuxfs", "/sys/fs/selinux", false},
		{"nfsd", "/proc/fs/nfsd", false},
		{"cgroup", "/sys/fs/cgroup/systemd", false},
	})
}

func TestDiscoveredMountLinuxRuntimePaths(t *testing.T) {
	checkLinuxMounts(t, []mountRow{
		{"ext4", "/run/docker", false},
		{"ext4", "/run/docker/", false},
		{"ext4", "/run/docker/x", false},
		{"ext4", "/run/dockerfoo", true},
		{"ext4", "/run/containerd/io.containerd/x", false},
		{"ext4", "/var/lib/containerd/snap", false},
		{"ext4", "/var/lib/containerd-data", true},
		{"ext4", "/var/lib/kubelet/pods/uid/volumes/x", false},
		{"ext4", "/var/lib/kubelet", true},
		{"ext4", "/run/netns", false},
		{"ext4", "/run/netns2", true},
		{"ext4", "/var/lib/docker/volumes", true},
	})
}

// The Linux additions must not leak into the other platforms' rules.
func TestLinuxPseudoFilesystemsDoNotChangeDarwin(t *testing.T) {
	for _, fs := range []string{"proc", "nsfs", "zfs", "nfs"} {
		if discoveredMount("darwin", disk.PartitionStat{Mountpoint: "/Volumes/X", Fstype: fs}, nil) != (!pseudoFilesystems[fs] && !darwinPseudoFilesystems[fs]) {
			t.Errorf("darwin result for %s changed by the Linux deny-list", fs)
		}
	}
}
