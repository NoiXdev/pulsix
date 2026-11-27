package proxmox

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

// TestRecordedFixturesKeepTheirVersions (fix round 2, N7): the anonymiser
// rewrites addresses only; no version string in the recorded set reads as
// an RFC 5737 address, and the only addresses left are the storage
// servers' in /storage.
func TestRecordedFixturesKeepTheirVersions(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("testdata", "standalone", "*"))
	if err != nil {
		t.Fatal(err)
	}
	addr := regexp.MustCompile(`192\.0\.2\.\d+`)
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if n := len(addr.FindAll(b, -1)); n > 0 && filepath.Base(f) != "storage.json" {
			t.Errorf("%s holds %d rewritten addresses; a version may have been taken for one", f, n)
		}
	}
	b, _ := os.ReadFile(filepath.Join("testdata", "standalone", "qemu-103.conf"))
	if !regexp.MustCompile(`creation-qemu=10\.1\.2,`).Match(b) {
		t.Fatal("qemu-103.conf lost its QEMU version")
	}
}
