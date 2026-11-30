package pkgchecktest_test

import (
	"testing"

	"github.com/noixdev/pulsix/internal/agentdist/pkgcheck"
	pt "github.com/noixdev/pulsix/internal/agentdist/pkgcheck/pkgchecktest"
)

// TestBuildIsReadable: what the builder writes is a package pkgcheck
// reads, so the tests built on it test the check, not the builder.
func TestBuildIsReadable(t *testing.T) {
	agents := map[string][]byte{"pulsix-agent-darwin-arm64": []byte("a"), "pulsix-agent-darwin-amd64": []byte("b")}
	cert := pt.Cert(t, "Developer ID Installer: T (TEAM123456)", "TEAM123456")
	for _, spec := range []pt.Spec{
		{Scripts: pt.Scripts("a", "b")},
		{Scripts: pt.Scripts("a", "b"), Cert: cert, Zlib: true, SHA256: true},
	} {
		if _, err := pkgcheck.Verify(pt.Build(spec), agents, pkgcheck.Policy{Team: "TEAM123456"}); err != nil {
			t.Fatalf("Verify(%+v) = %v", spec, err)
		}
	}
}
