package rootpath

import (
	"fmt"
	"syscall"
)

// fuseSuperMagic is FUSE's file system type.
const fuseSuperMagic = 0x65735546

// userMount refuses a FUSE file system: its server, which a user may
// run, answers every lookup and reports owners and modes as it likes.
// Linux keeps no "mounted by" for other file systems (see the package
// documentation).
func userMount(p string) (string, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(p, &st); err != nil {
		return "", fmt.Errorf("check %s: %w", p, err)
	}
	if st.Type == fuseSuperMagic {
		return "on a user-mountable file system", nil
	}
	return "", nil
}
