package zfs

import (
	"errors"
	"fmt"
	"path"

	"github.com/noixdev/pulsix/internal/agent/rootpath"
)

// errNotFound is a ZFS program that is not installed.
var errNotFound = errors.New("not found")

// standardDirs are where the distributions' and a source build's ZFS
// programs live, tried in order before PATH; on a Mac after the agent's
// own helper directory (rootpath.DarwinHelperDir).
var standardDirs = []string{"/usr/sbin", "/sbin", "/usr/local/sbin"}

// locator finds a ZFS program. The agent runs it as root, so the standard
// locations — absolute paths only root can write — are tried before the
// agent's PATH, which is only the fallback.
type locator struct {
	goos     string                       // runtime.GOOS
	lookPath func(string) (string, error) // exec.LookPath
	// safe vets a found program before it is chosen (rootpath.Guard,
	// backlog 7.125): set when the agent runs as root, so a program a
	// user could replace is skipped. nil accepts every path.
	safe func(string) error
}

// find returns the program to run: the first standard location that holds
// an executable, else the one on PATH. lookPath checks an absolute
// candidate in place; whatever is found must be an absolute path and,
// with safe set, pass it. One that does not is passed over; when no other
// is found the error names the first one refused and why, and is not
// errNotFound, which the plugin reads as "no ZFS programs" and hides.
func (l locator) find(name string) (string, error) {
	dirs := standardDirs
	if l.goos == "darwin" {
		dirs = append([]string{rootpath.DarwinHelperDir}, standardDirs...)
	}
	candidates := make([]string, 0, len(dirs)+1)
	for _, dir := range dirs {
		candidates = append(candidates, path.Join(dir, name))
	}
	candidates = append(candidates, name)
	var refused error
	for _, c := range candidates {
		p, err := l.lookPath(c)
		if err != nil || !path.IsAbs(p) {
			continue
		}
		if l.safe != nil {
			if err := l.safe(p); err != nil {
				if refused == nil {
					refused = fmt.Errorf("%s at %s is not safe to run as root (%w); install it in a root-owned location", name, p, err)
				}
				continue
			}
		}
		return p, nil
	}
	if refused != nil {
		return "", refused
	}
	return "", fmt.Errorf("%s %w", name, errNotFound)
}
