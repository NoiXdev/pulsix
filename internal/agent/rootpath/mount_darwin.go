package rootpath

import (
	"fmt"
	"syscall"
)

// userMount refuses a file system a user mounted: statfs's f_owner is the
// user who mounted it. A user may mount a disk image, a network share, a
// macFUSE or FSKit file system on a directory they own, and its server
// or image reports owners as it likes (root for every file). The system
// volumes, devfs and what launchd mounts belong to root.
func userMount(p string) (string, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(p, &st); err != nil {
		return "", fmt.Errorf("check %s: %w", p, err)
	}
	return mountReason(st.Owner), nil
}

// mountReason is the refusal for a file system mounted by owner.
func mountReason(owner uint32) string {
	if owner == 0 {
		return ""
	}
	return fmt.Sprintf("on a file system mounted by uid %d", owner)
}
