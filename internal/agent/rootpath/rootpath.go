//go:build !windows

// Package rootpath tells whether a binary sits where only root can change
// it (backlog 3.137c, re-review): the file and every directory from it up
// to / are real (no symbolic link), owned by root, and not writable by
// group or others. It is the Go form of root_only_path in
// deploy/agent/macos/pkg/pathcheck.sh and deploy/install.sh. A darwin
// agent reports the result for its own executable, so Macs still running
// from /usr/local/bin (which an admin user can own) are found.
package rootpath

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// ErrNotRootOnly: someone besides root could replace the binary.
var ErrNotRootOnly = errors.New("not a root-only path")

// Check reports whether the binary at path passes; the error names the
// first component that does not.
func Check(path string) error { return check(path, 0, false) }

// check is Check admitting uid besides root (tests), and a directory as
// the leaf when dir is set.
func check(path string, uid int, dir bool) error {
	if !filepath.IsAbs(path) {
		return fmt.Errorf("%w: %s is not absolute", ErrNotRootOnly, path)
	}
	p := filepath.Clean(path)
	leaf := true
	for {
		fi, err := os.Lstat(p)
		if err != nil {
			return fmt.Errorf("%w: %v", ErrNotRootOnly, err)
		}
		mode := fi.Mode()
		switch {
		case mode&os.ModeSymlink != 0:
			return fmt.Errorf("%w: %s is a symbolic link", ErrNotRootOnly, p)
		case leaf && !dir && !mode.IsRegular():
			return fmt.Errorf("%w: %s is not a regular file", ErrNotRootOnly, p)
		case (!leaf || dir) && !mode.IsDir():
			return fmt.Errorf("%w: %s is not a directory", ErrNotRootOnly, p)
		}
		st, ok := fi.Sys().(*syscall.Stat_t)
		if !ok {
			return fmt.Errorf("%w: cannot read the owner of %s", ErrNotRootOnly, p)
		}
		if st.Uid != 0 && int(st.Uid) != uid {
			return fmt.Errorf("%w: %s belongs to uid %d, not root", ErrNotRootOnly, p, st.Uid)
		}
		if mode.Perm()&0o022 != 0 {
			return fmt.Errorf("%w: %s can be written by its group or others (mode %o)", ErrNotRootOnly, p, mode.Perm())
		}
		if p == "/" {
			return nil
		}
		p, leaf = filepath.Dir(p), false
	}
}
