package zfs

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/noixdev/pulsix/internal/agent/rootpath"
)

// asRootLocator finds exactly the names in found and, as a root agent
// does, vets each with a guard that refuses everything under /usr/local.
func asRootLocator(found map[string]string) locator {
	return locator{
		lookPath: func(name string) (string, error) {
			if p, ok := found[name]; ok {
				return p, nil
			}
			return "", errors.New("not found")
		},
		safe: func(p string) error {
			if strings.HasPrefix(p, "/usr/local/") {
				return &rootpath.UnsafeError{Path: "/usr/local/sbin", Reason: "owned by uid 501, not by root"}
			}
			return nil
		},
	}
}

// TestFindAsRootSkipsToASafeProgram: an unsafe standard location is
// passed over for a later safe one, PATH included.
func TestFindAsRootSkipsToASafeProgram(t *testing.T) {
	l := asRootLocator(map[string]string{"/usr/local/sbin/zpool": "/usr/local/sbin/zpool", "zpool": "/usr/bin/zpool"})
	if got, err := l.find("zpool"); err != nil || got != "/usr/bin/zpool" {
		t.Fatalf("find = %q, %v; want /usr/bin/zpool", got, err)
	}
}

// TestFindAsRootRefusesAnUnsafeProgram: when the only program found is
// unsafe, the error names it and is not errNotFound, which the plugin
// would read as "no ZFS here" and hide.
func TestFindAsRootRefusesAnUnsafeProgram(t *testing.T) {
	l := asRootLocator(map[string]string{"/usr/local/sbin/zpool": "/usr/local/sbin/zpool"})
	_, err := l.find("zpool")
	const want = "zpool at /usr/local/sbin/zpool is not safe to run as root (/usr/local/sbin is owned by uid 501, not by root); install it in a root-owned location"
	if err == nil || errors.Is(err, errNotFound) || err.Error() != want || !errors.Is(err, rootpath.ErrUnsafe) {
		t.Fatalf("find = %v; want %q", err, want)
	}
	// Nothing found at all is still errNotFound.
	if _, err := asRootLocator(nil).find("zpool"); !errors.Is(err, errNotFound) {
		t.Fatalf("nothing found: %v", err)
	}
}

// TestLocatorDarwinHelperDir: on a Mac the agent's helper directory is
// tried first; elsewhere it is not asked.
func TestLocatorDarwinHelperDir(t *testing.T) {
	for goos, first := range map[string]string{"darwin": "/Library/PulsixAgent/bin/zpool", "linux": "/usr/sbin/zpool"} {
		var asked []string
		l := locator{goos: goos, lookPath: func(name string) (string, error) {
			asked = append(asked, name)
			return "", errors.New("not found")
		}}
		_, _ = l.find("zpool")
		if len(asked) == 0 || asked[0] != first {
			t.Errorf("%s: asked %q, want %s first", goos, asked, first)
		}
		if goos == "linux" && slices.Contains(asked, "/Library/PulsixAgent/bin/zpool") {
			t.Errorf("linux asked the Mac helper directory: %q", asked)
		}
	}
}
