// Package rootpath decides whether a helper program may run as root
// (backlog 7.125). The agent runs as root on Linux and macOS and starts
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
// not seen. A directory or file on a FUSE file system (Linux) is refused
// whatever it reports, since its server, which a user may run, makes its
// owners up. Windows is out of scope: its rights are access lists, and
// ForProcess never returns a guard there.
package rootpath

import (
	"errors"
	"os"
)

// ErrUnsafe is what an UnsafeError matches (errors.Is).
var ErrUnsafe = errors.New("not root-only")

// UnsafeError is a refusal: Path, the file or directory that fails the
// rule, and Reason, why ("is owned by uid 501, not by root").
type UnsafeError struct {
	Path   string
	Reason string
}

func (e *UnsafeError) Error() string { return e.Path + " " + e.Reason }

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
// an error wrapping fs.ErrNotExist, not an UnsafeError.
func Check(path string) error { return check(osFS{}, path) }
