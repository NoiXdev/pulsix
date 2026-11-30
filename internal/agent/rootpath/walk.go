package rootpath

import (
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"
)

// maxLinks bounds the links one check follows, as Linux's MAXSYMLINKS
// does: a longer chain, or a loop, cannot be checked.
const maxLinks = 40

var (
	errTooManyLinks = errors.New("too many links on the way, or a loop")
	errNotDir       = errors.New("not a directory")
	errNotAbsolute  = errors.New("not an absolute path")
	errEmptyLink    = errors.New("a link with an empty target")
)

// entry is what check reads of a name without following it.
type entry struct {
	uid  uint32
	mode fs.FileMode
}

// fileSystem is what check reads, per platform (osFS) or faked in tests.
type fileSystem interface {
	lstat(p string) (entry, error)
	readlink(p string) (string, error)
	// userMounted reports whether p, a directory or regular file, lies on
	// a file system a user may mount (FUSE).
	userMounted(p string) (bool, error)
}

// check resolves path itself, one name at a time from the root,
// following links with its own loop, and judges every directory a name
// is looked up in (the path's own directories, the one holding each link,
// every one a link's target passes through) and what the path names in
// the end. With all of them root-only, nobody but root can change what
// the path names between the check and the run. A ".." climbs from where
// the walk is, so after a link from where the link led, as the kernel
// does.
func check(fsys fileSystem, path string) error {
	if !strings.HasPrefix(path, "/") {
		return fmt.Errorf("%s: %w", path, errNotAbsolute)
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
		if err := w.judge(join(stack), entry{}, false); err != nil {
			return err
		}
		p := join(append(slices.Clip(stack), name))
		e, err := fsys.lstat(p)
		if err != nil {
			return err
		}
		switch m := e.mode; {
		case m&fs.ModeSymlink != 0:
			if hops++; hops > maxLinks {
				return fmt.Errorf("%s: %w", path, errTooManyLinks)
			}
			target, err := fsys.readlink(p)
			if err != nil {
				return err
			}
			if target == "" {
				return fmt.Errorf("%s: %w", p, errEmptyLink)
			}
			if strings.HasPrefix(target, "/") {
				stack = nil
			}
			queue = append(names(target), queue...)
		case m.IsDir():
			stack = append(stack, name)
		case m.IsRegular():
			if len(queue) > 0 {
				return fmt.Errorf("%s: %w", p, errNotDir)
			}
			return w.judge(p, e, true)
		default:
			return &UnsafeError{Path: p, Reason: "is not a regular file or a directory"}
		}
	}
	return w.judge(join(stack), entry{}, false)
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

// walker remembers the directories that passed during one check, so one
// met again (the root after an absolute link) is read once.
type walker struct {
	fs     fileSystem
	passed map[string]bool
}

// judge applies the rule to p. A file comes with the entry its lookup
// read (known); a directory is read here, once per check.
func (w *walker) judge(p string, e entry, known bool) error {
	if !known {
		if w.passed[p] {
			return nil
		}
		var err error
		if e, err = w.fs.lstat(p); err != nil {
			return err
		}
	}
	mounted, err := w.fs.userMounted(p)
	if err != nil {
		return err
	}
	switch {
	case mounted:
		return &UnsafeError{Path: p, Reason: "is on a user-mountable file system"}
	case e.uid != 0:
		return &UnsafeError{Path: p, Reason: fmt.Sprintf("is owned by uid %d, not by root", e.uid)}
	case e.mode.Perm()&0o022 != 0:
		return &UnsafeError{Path: p, Reason: "is writable by group or others"}
	}
	if !known {
		w.passed[p] = true
	}
	return nil
}
