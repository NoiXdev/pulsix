package secrets

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// TestManagerKnowsThePlaceholder: internal/virt leaves items holding the
// placeholder alone (re-review R2-1), so its copy must equal Redacted.
func TestManagerKnowsThePlaceholder(t *testing.T) {
	_, here, _, _ := runtime.Caller(0)
	b, err := os.ReadFile(filepath.Join(filepath.Dir(here), "..", "..", "virt", "forget.go"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `const redactedMarker = "`+Redacted+`"`) {
		t.Fatalf("internal/virt's redactedMarker is not %q", Redacted)
	}
}
