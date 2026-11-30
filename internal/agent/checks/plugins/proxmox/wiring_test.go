package proxmox

import (
	"os"
	"testing"
)

// TestNewGuardsPveshAsRoot: New's pvesh is vetted exactly when the agent
// runs as root.
func TestNewGuardsPveshAsRoot(t *testing.T) {
	src, ok := New().(*plugin).src.(execSource)
	if !ok || src.pvesh != pveshPath || (src.safe != nil) != (os.Geteuid() == 0) {
		t.Fatalf("New: %+v as euid %d", src, os.Geteuid())
	}
}
