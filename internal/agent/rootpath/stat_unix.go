//go:build !windows

package rootpath

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
	"syscall"
)

// nameMax is the longest name a Unix file system takes (NAME_MAX).
const nameMax = 255

// osFS reads the real file system: lstat, readlink, owner and mode bits.
type osFS struct{}

func (osFS) lstat(p string) (entry, error) {
	fi, err := os.Lstat(p)
	if err != nil {
		return entry{}, lookupError(p, err)
	}
	uid, ok := ownerOf(fi)
	if !ok {
		return entry{}, fmt.Errorf("check %s: no owner in its status", p)
	}
	return entry{uid: uid, mode: fi.Mode()}, nil
}

// lookupError is what a failed lstat of p means: a missing name, a name
// on the way that is no directory, and a last name too long for any file
// system name nothing (fs.ErrNotExist); anything else, a path too long as
// a whole included, could not be checked.
func lookupError(p string, err error) error {
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return err
	case errors.Is(err, syscall.ENOTDIR),
		errors.Is(err, syscall.ENAMETOOLONG) && len(p)-strings.LastIndexByte(p, '/')-1 > nameMax:
		return fmt.Errorf("%w: %w", fs.ErrNotExist, err)
	}
	return err
}

func (osFS) readlink(p string) (string, error) { return os.Readlink(p) }

func (osFS) mount(p string) (string, error) { return userMount(p) }

// ownerOf is the owner's uid in fi's status.
func ownerOf(fi fs.FileInfo) (uint32, bool) {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return st.Uid, true
}
