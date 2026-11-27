package facts

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

const dpkgStatusFixture = `Package: pve-firewall
Status: install ok installed
Version: 5.0.7

Package: pve-manager
Status: install ok installed
Priority: optional
Version: 8.2.4
Description: Proxmox Virtual Environment Management Tools

Package: pve-docs
Status: deinstall ok config-files
Version: 8.2.2
`

func TestPVEVersionFromDpkgStatus(t *testing.T) {
	if got := dpkgVersion([]byte(dpkgStatusFixture), "pve-manager"); got != "8.2.4" {
		t.Fatalf("pve-manager = %q", got)
	}
	if got := dpkgVersion([]byte(dpkgStatusFixture), "pve-docs"); got != "" {
		t.Fatalf("a removed package reports %q", got)
	}
	if got := dpkgVersion([]byte("Package: pve-manager\nStatus: install ok installed\nVersion: 7.4-3"), "pve-manager"); got != "7.4-3" {
		t.Fatalf("last stanza without a blank line = %q", got)
	}
}

func TestDpkgPVEReadsTheFile(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "status")
	if err := os.WriteFile(p, []byte(dpkgStatusFixture), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := (dpkgPVE{path: p}).PVEVersion(context.Background()); err != nil || got != "8.2.4" {
		t.Fatalf("got %q, %v", got, err)
	}
	if got, err := (dpkgPVE{path: filepath.Join(dir, "absent")}).PVEVersion(context.Background()); err != nil || got != "" {
		t.Fatalf("absent file: %q, %v", got, err)
	}
}
