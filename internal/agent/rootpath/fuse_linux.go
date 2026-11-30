package rootpath

import (
	"fmt"
	"syscall"
)

// fuseSuperMagic is FUSE's file system type.
const fuseSuperMagic = 0x65735546

// onUserMountableFS reports whether p lies on a FUSE file system: its
// server, which a user may run, answers every lookup and reports owners
// and modes as it likes.
func onUserMountableFS(p string) (bool, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(p, &st); err != nil {
		return false, fmt.Errorf("check %s: %w", p, err)
	}
	return st.Type == fuseSuperMagic, nil
}
