package zfs

import (
	"os"
	"runtime"
	"testing"
)

// TestHostLocatorGuardsAsRoot: the locator New uses vets the ZFS
// programs exactly when the agent runs as root.
func TestHostLocatorGuardsAsRoot(t *testing.T) {
	l := hostLocator()
	if (l.safe != nil) != (os.Geteuid() == 0) || l.goos != runtime.GOOS {
		t.Fatalf("hostLocator: guard %v, goos %q as euid %d", l.safe != nil, l.goos, os.Geteuid())
	}
}
