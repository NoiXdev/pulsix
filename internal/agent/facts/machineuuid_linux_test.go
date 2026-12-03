package facts

import (
	"context"
	"os"
	"testing"
)

// TestMachineUUIDOnLinux: the DMI product UUID as the file holds it when
// this process may read it, and none, without an error, when it may not
// or the machine has none.
func TestMachineUUIDOnLinux(t *testing.T) {
	got, err := defaultMachineUUID().MachineUUID(context.Background())
	if err != nil {
		t.Fatalf("MachineUUID = %v", err)
	}
	want, readErr := os.ReadFile(productUUIDPath)
	if readErr != nil {
		want = nil
	}
	if got != string(want) {
		t.Fatalf("MachineUUID = %q; want %q", got, want)
	}
}
