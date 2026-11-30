package rootpath

import (
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"
)

// maxLinks bounds the links one walk follows, as Linux's MAXSYMLINKS
// does: a longer chain, or a loop, cannot be checked.
const maxLinks = 40

var (
	errTooManyLinks = errors.New("too many links on the way, or a loop")
	errNotAbsolute  = errors.New("not an absolute path")
)

// Kind is what a path names once every place on its way passed.
type Kind int

const (
	// File: a regular file, which passed too.
	File Kind = iota
	// Dir: a directory, which passed as the directory the path names.
	Dir
	// Missing: nothing. A name on the way or the last one does not exist,
	// a name on the way is no directory, a link leads nowhere (an empty
	// target too), or the last name is too long for any file system. The
	// directory it is missing in passed, so nobody but root can put
	// anything there.
	Missing
	// Other: a device, a fifo or a socket.
	Other
)

// Role is the part a refused place plays for the path.
type Role int

const (
	// RoleWay: a directory a name on the way is looked up in.
	RoleWay Role = iota
	// RoleHolder: the directory the path's last name is looked up in: the
	// one holding the file, or the link the path ends in.
	RoleHolder
	// RoleNamed: the directory the path names.
	RoleNamed
	// RoleFile: the regular file the path names.
	RoleFile
)

// entry is what the walk reads of a name without following it.
type entry struct {
	uid  uint32
	mode fs.FileMode
}

// fileSystem is what the walk reads, per platform (osFS) or faked in tests.
type fileSystem interface {
	// lstat reads p without following it; a name that names nothing
	// (missing, below a non-directory, a last name too long for any file
	// system) is an error wrapping fs.ErrNotExist.
	lstat(p string) (entry, error)
	readlink(p string) (string, error)
	// mount says why the file system p (a directory or a regular file)
	// lies on cannot vouch for its owners, "" when it can: a mount a user
	// made, whose server or image reports owners as it likes.
	mount(p string) (string, error)
}

// inspect resolves path itself, one name at a time from the root,
// following links with its own loop, and judges every directory a name
// is looked up in (the path's own directories, the one holding each link,
// every one a link's target passes through) and what the path names in
// the end: a regular file, or a directory as the one it names. With all
// of them root-only, nobody but root can change what the path names
// between the check and its use. A ".." climbs from where the walk is, so
// after a link from where the link led, as the kernel does. A directory
// is judged before a name is looked up in it, so the directory a name is
// missing in has passed when Missing is returned.
func inspect(fsys fileSystem, path string) (Kind, error) {
	if !strings.HasPrefix(path, "/") {
		return 0, fmt.Errorf("%s: %w", path, errNotAbsolute)
	}
	w := walker{fs: fsys, passed: map[string]bool{}}
	queue := names(path)
	var stack []string // the names from the root to the current directory
	hops := 0
	for len(queue) > 0 {
		name := queue[0]
		queue = queue[1:]
		if name == ".." {
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
			continue
		}
		last := len(queue) == 0
		role := RoleWay
		if last {
			role = RoleHolder
		}
		if err := w.judgeDir(join(stack), role); err != nil {
			return 0, err
		}
		p := join(append(slices.Clip(stack), name))
		e, err := fsys.lstat(p)
		if errors.Is(err, fs.ErrNotExist) {
			return Missing, nil
		}
		if err != nil {
			return 0, err
		}
		switch m := e.mode; {
		case m&fs.ModeSymlink != 0:
			if hops++; hops > maxLinks {
				return 0, fmt.Errorf("%s: %w", path, errTooManyLinks)
			}
			target, err := fsys.readlink(p)
			if err != nil {
				return 0, err
			}
			if target == "" {
				return Missing, nil
			}
			if strings.HasPrefix(target, "/") {
				stack = nil
			}
			queue = append(names(target), queue...)
		case m.IsDir():
			stack = append(stack, name)
		case !last:
			return Missing, nil // below a file or device: the kernel answers ENOTDIR
		case m.IsRegular():
			return File, w.judge(p, e, RoleFile)
		default:
			return Other, nil
		}
	}
	return Dir, w.judgeDir(join(stack), RoleNamed)
}

// names splits a path into its names, dropping empty ones and ".".
func names(p string) []string {
	var out []string
	for _, n := range strings.Split(p, "/") {
		if n != "" && n != "." {
			out = append(out, n)
		}
	}
	return out
}

func join(stack []string) string { return "/" + strings.Join(stack, "/") }

// walker remembers the directories that passed during one walk, so one
// met again (the root after an absolute link) is read once. The rule does
// not depend on a directory's role, so a pass holds for every role; a
// directory is refused at its first judgement, with that role.
type walker struct {
	fs     fileSystem
	passed map[string]bool
}

func (w *walker) judgeDir(dir string, role Role) error {
	if w.passed[dir] {
		return nil
	}
	e, err := w.fs.lstat(dir)
	if err != nil {
		return err
	}
	if err := w.judge(dir, e, role); err != nil {
		return err
	}
	w.passed[dir] = true
	return nil
}

// judge applies the rule to p, read as e.
func (w *walker) judge(p string, e entry, role Role) error {
	mount, err := w.fs.mount(p)
	if err != nil {
		return err
	}
	switch {
	case mount != "":
		return &UnsafeError{Path: p, Reason: mount, Role: role}
	case e.uid != 0:
		return &UnsafeError{Path: p, Reason: fmt.Sprintf("owned by uid %d, not by root", e.uid), Role: role}
	case e.mode.Perm()&0o022 != 0:
		return &UnsafeError{Path: p, Reason: "writable by group or others", Role: role}
	}
	return nil
}
