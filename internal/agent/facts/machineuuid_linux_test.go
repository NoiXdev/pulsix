//go:build linux

package facts

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// TestMachineUUIDOnLinux is a host-dependent smoke test of the real path
// (/sys/class/dmi/id/product_uuid): what it reads depends on the host.
// What it pins on every host is that a machine without the file, or an
// agent that may not read it (not root), reports none rather than an
// error.
func TestMachineUUIDOnLinux(t *testing.T) {
	if _, err := defaultMachineUUID().MachineUUID(context.Background()); err != nil {
		t.Fatalf("MachineUUID = %v; want no error for a missing or unreadable file", err)
	}
	if got := defaultMachineUUID().(sysMachineUUID).path; got != productUUIDPath {
		t.Errorf("default path = %q, want %q", got, productUUIDPath)
	}
	if got := defaultPVE().(dpkgPVE).path; got != dpkgStatusPath {
		t.Errorf("default dpkg path = %q, want %q", got, dpkgStatusPath)
	}
}

// TestMachineUUIDReadsTheFile pins the reader's three answers on a file it
// controls: the content unchanged, none for a missing file, and the error
// for anything else that keeps the file from being read (a directory).
func TestMachineUUIDReadsTheFile(t *testing.T) {
	dir := t.TempDir()
	present := filepath.Join(dir, "product_uuid")
	if err := os.WriteFile(present, []byte("4c4c4544-0042-3510-8051-b4c04f4e4b32\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name    string
		path    string
		want    string
		wantErr bool
	}{
		{name: "present", path: present, want: "4c4c4544-0042-3510-8051-b4c04f4e4b32\n"},
		{name: "missing", path: filepath.Join(dir, "absent")},
		{name: "a directory", path: dir, wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := sysMachineUUID{path: tc.path}.MachineUUID(context.Background())
			if (err != nil) != tc.wantErr || got != tc.want {
				t.Fatalf("MachineUUID = %q, %v; want %q, error %v", got, err, tc.want, tc.wantErr)
			}
		})
	}
}
