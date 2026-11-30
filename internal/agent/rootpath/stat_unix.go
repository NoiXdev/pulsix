//go:build !windows

package rootpath

import (
	"fmt"
	"io/fs"
	"os"
	"syscall"
)

// osFS reads the real file system: lstat, readlink, owner and mode bits.
type osFS struct{}

func (osFS) lstat(p string) (entry, error) {
	fi, err := os.Lstat(p)
	if err != nil {
		return entry{}, err
	}
	uid, ok := ownerOf(fi)
	if !ok {
		return entry{}, fmt.Errorf("check %s: no owner in its status", p)
	}
	return entry{uid: uid, mode: fi.Mode()}, nil
}

func (osFS) readlink(p string) (string, error) { return os.Readlink(p) }

func (osFS) userMounted(p string) (bool, error) { return onUserMountableFS(p) }

// ownerOf is the owner's uid in fi's status.
func ownerOf(fi fs.FileInfo) (uint32, bool) {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return st.Uid, true
}
