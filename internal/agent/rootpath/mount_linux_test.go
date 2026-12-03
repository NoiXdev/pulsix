package rootpath

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestUserMountOnLinux: a temporary directory is on no FUSE mount, and a
// path that names nothing cannot be checked and says which.
func TestUserMountOnLinux(t *testing.T) {
	dir := t.TempDir()
	if why, err := userMount(dir); err != nil || why != "" {
		t.Fatalf("userMount(%s) = %q, %v; want no refusal", dir, why, err)
	}
	missing := filepath.Join(dir, "missing")
	if _, err := userMount(missing); err == nil || !strings.HasPrefix(err.Error(), "check "+missing+": ") {
		t.Fatalf("userMount(missing) = %v", err)
	}
}
