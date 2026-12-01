package disk

import (
	"path"
	"strings"

	"github.com/shirou/gopsutil/v4/disk"
)

// darwinPseudoFilesystems are skipped on macOS on top of the Linux ones.
var darwinPseudoFilesystems = map[string]bool{
	"devfs":  true,
	"autofs": true,
	"nullfs": true,
}

// linuxPseudoFilesystems are kernel or runtime filesystems with no capacity
// worth watching. They are a separate set from pseudoFilesystems because
// darwin reuses that one. ZFS, NFS and CIFS are deliberately absent.
var linuxPseudoFilesystems = map[string]bool{
	"proc": true, "sysfs": true, "nsfs": true, "cgroup": true, "cgroup2": true,
	"devpts": true, "mqueue": true, "debugfs": true, "tracefs": true,
	"securityfs": true, "pstore": true, "bpf": true, "configfs": true,
	"fusectl": true, "binfmt_misc": true, "hugetlbfs": true, "rpc_pipefs": true,
	"autofs": true, "efivarfs": true, "ramfs": true, "selinuxfs": true,
	"nfsd": true, "erofs": true, "fuse.lxcfs": true,
}

// linuxRuntimePaths are container runtime state directories; the directory
// itself and everything below it is skipped (whole path components only).
var linuxRuntimePaths = []string{
	"/run/docker", "/run/containerd", "/var/lib/containerd",
	"/var/lib/kubelet/pods", "/run/netns",
}

func underRuntimePath(mountpoint string) bool {
	mp := path.Clean(mountpoint)
	for _, p := range linuxRuntimePaths {
		if mp == p || strings.HasPrefix(mp, p+"/") {
			return true
		}
	}
	return false
}

// darwinDataVolume is the one APFS system volume that holds user data; the
// other volumes under /System/Volumes share one container with "/".
const darwinDataVolume = "/System/Volumes/Data"

// discoveredMount reports whether a partition belongs to the default mount
// set on goos. driveKind classifies a Windows drive; it is unused elsewhere.
func discoveredMount(goos string, p disk.PartitionStat, driveKind func(string) string) bool {
	if p.Mountpoint == "" {
		return false
	}
	switch goos {
	case "windows":
		return driveKind != nil && driveKind(p.Mountpoint) == "fixed"
	case "darwin":
		if pseudoFilesystems[p.Fstype] || darwinPseudoFilesystems[p.Fstype] {
			return false
		}
		mp := p.Mountpoint
		switch {
		case mp == "/" || mp == darwinDataVolume:
			return true
		case strings.HasPrefix(mp, "/System/Volumes/"):
			return false
		default:
			return strings.HasPrefix(mp, "/Volumes/")
		}
	default:
		return !pseudoFilesystems[p.Fstype] && !linuxPseudoFilesystems[p.Fstype] &&
			!underRuntimePath(p.Mountpoint)
	}
}

// reportsInodes reports whether goos has an inode count to report.
func reportsInodes(goos string) bool { return goos != "windows" }
