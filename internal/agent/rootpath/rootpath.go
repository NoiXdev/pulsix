// Package rootpath decides whether a helper program may run as root
// (backlog 7.125), and whether the agent's own binary sits where only root
// can change it (the agent_binary_root_only fact, backlog 3.137c; the
// shell twin is root_only_path in deploy/install.sh and the macOS
// package's pathcheck.sh, which refuses links outright because a shell
// cannot judge them safely). The agent runs as root on Linux and macOS and starts
// helpers (smartctl, zpool, pvesh, launchctl, a script check's interpreter
// and whatever a script finds on its PATH). A helper is safe to run only
// when nobody but root can change it: the file itself, every directory a
// name on its way is looked up in, and every link and link target on the
// way. Otherwise a user who can write such a place (Homebrew's prefix on a
// Mac is owned by the user who installed it) can put a program there that
// root then runs.
//
// The rule looks at ownership, not at the operating system: owned by uid
// 0, and writable by neither group nor others, whatever the group is. A
// directory a group may write (macOS's root:admin 775 /Applications) is
// refused, because every process of an admin user may write it without a
// password. Only owner and mode bits are read; access control lists are
// not seen. A directory or file on a file system a user mounted is
// refused whatever it reports, since its server or image makes its owners
// up: on Linux any FUSE mount, on macOS any mount whose owner (statfs's
// f_owner, "mounted by") is not root. Windows is out of scope: its rights are access lists, and
// ForProcess never returns a guard there.
package rootpath

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
)

// DarwinHelperDir is the directory on a Mac where helpers a root agent
// runs (smartctl, the ZFS programs) may be put when the system has none
// in a root-only place (a Homebrew prefix belongs to its user). The
// agent's installer makes it root:wheel 0755; the helpers' locators try
// it first, and what is found there passes Check like any other
// candidate.
const DarwinHelperDir = "/Library/PulsixAgent/bin"

// ErrUnsafe is what an UnsafeError matches (errors.Is).
var ErrUnsafe = errors.New("not root-only")

// UnsafeError is a refusal: Path, the file or directory that fails the
// rule, Reason, why ("owned by uid 501, not by root"), and Role, the part
// it plays for the path checked.
type UnsafeError struct {
	Path   string
	Reason string
	Role   Role
}

func (e *UnsafeError) Error() string { return e.Path + " is " + e.Reason }

// Is makes an UnsafeError match ErrUnsafe.
func (*UnsafeError) Is(target error) bool { return target == ErrUnsafe }

// Guard checks a helper's absolute path before it runs: nil when only
// root can change what the path names, an error otherwise (an
// UnsafeError, or why the path could not be checked). Callers treat a nil
// Guard as "no check".
type Guard func(path string) error

// ForProcess is the guard this process runs its helpers with: Check when
// it runs as root (effective uid 0), nil otherwise, so an agent that is
// not root keeps running helpers as it always did. On Windows the
// effective uid is -1, so it is nil there.
func ForProcess() Guard {
	if os.Geteuid() == 0 {
		return Check
	}
	return nil
}

// Check checks path, an absolute path to a regular file or a directory,
// against the rule on the real file system. A path that names nothing is
// an error wrapping fs.ErrNotExist, not an UnsafeError; a device, fifo or
// socket is an UnsafeError.
func Check(path string) error { return check(osFS{}, path) }

// Inspect walks path on the real file system as Check does and says what
// it names once every place on the way passed: a regular file and a
// directory passed themselves too, while for Missing and Other only the
// directories on the way were judged (the script checker's rules, which
// let an argument that names no file through).
func Inspect(path string) (Kind, error) { return inspect(osFS{}, path) }

// check is Check on fsys.
func check(fsys fileSystem, path string) error {
	kind, err := inspect(fsys, path)
	switch {
	case err != nil:
		return err
	case kind == Missing:
		return fmt.Errorf("%s: %w", path, fs.ErrNotExist)
	case kind == Other:
		return &UnsafeError{Path: path, Reason: "not a regular file or a directory", Role: RoleFile}
	}
	return nil
}
