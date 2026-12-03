package facts

import (
	"context"
	"testing"
)

// TestMachineUUIDOnLinux is a host-dependent smoke test: the reader takes
// a fixed path (/sys/class/dmi/id/product_uuid) and has no seam, so what it
// reads depends on the host. What it pins on every host is that a machine
// without the file, or an agent that may not read it (not root), reports
// none rather than an error. The value itself is the file's content
// unchanged; there is no parsing to test.
func TestMachineUUIDOnLinux(t *testing.T) {
	if _, err := defaultMachineUUID().MachineUUID(context.Background()); err != nil {
		t.Fatalf("MachineUUID = %v; want no error for a missing or unreadable file", err)
	}
}
