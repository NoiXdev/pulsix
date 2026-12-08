package pkgchecktest_test

import (
	"crypto/x509"
	"errors"
	"testing"

	"github.com/noixdev/pulsix/internal/agentdist/pkgcheck"
	pt "github.com/noixdev/pulsix/internal/agentdist/pkgcheck/pkgchecktest"
)

// TestBuildIsReadable: what the builder writes is a package pkgcheck
// reads, so the tests built on it test the check, not the builder.
func TestBuildIsReadable(t *testing.T) {
	agents := map[string][]byte{"pulsix-agent-darwin-arm64": []byte("a"), "pulsix-agent-darwin-amd64": []byte("b")}
	c := pt.NewChain(t, "TEAM123456", "", "")
	trust := &pkgcheck.Trust{Roots: x509.NewCertPool(), Intermediates: x509.NewCertPool()}
	root, _ := x509.ParseCertificate(c.Root)
	inter, _ := x509.ParseCertificate(c.Intermediate)
	trust.Roots.AddCert(root)
	trust.Intermediates.AddCert(inter)
	signed := c.Spec(pt.Scripts("a", "b"))
	signed.Zlib, signed.SHA256 = true, true
	for _, spec := range []pt.Spec{{Scripts: pt.Scripts("a", "b")}, signed} {
		if _, err := pkgcheck.Verify(pt.Build(spec), agents, pkgcheck.Policy{Team: "TEAM123456", Trust: trust}); err != nil {
			t.Fatalf("Verify = %v", err)
		}
	}
}

// TestBuildBreaksWhatItIsAskedTo: each Break option and a self-signed Cert
// give a package pkgcheck refuses, so a test that sets one tests the check
// it names.
func TestBuildBreaksWhatItIsAskedTo(t *testing.T) {
	agents := map[string][]byte{"pulsix-agent-darwin-arm64": []byte("a"), "pulsix-agent-darwin-amd64": []byte("b")}
	c := pt.NewChain(t, "TEAM123456", "", "")
	trust := &pkgcheck.Trust{Roots: x509.NewCertPool(), Intermediates: x509.NewCertPool()}
	root, _ := x509.ParseCertificate(c.Root)
	inter, _ := x509.ParseCertificate(c.Intermediate)
	trust.Roots.AddCert(root)
	trust.Intermediates.AddCert(inter)
	for name, edit := range map[string]func(*pt.Spec){
		"toc checksum":          func(s *pt.Spec) { s.BreakTOCSum = true },
		"scripts checksum":      func(s *pt.Spec) { s.BreakFileSum = true },
		"distribution checksum": func(s *pt.Spec) { s.BreakDistributionSum = true },
		"signature":             func(s *pt.Spec) { s.BreakSignature = true },
		"self-signed leaf": func(s *pt.Spec) {
			s.Cert = pt.Cert(t, "Developer ID Installer: Example (TEAM123456)", "TEAM123456")
		},
	} {
		t.Run(name, func(t *testing.T) {
			spec := c.Spec(pt.Scripts("a", "b"))
			edit(&spec)
			if _, err := pkgcheck.Verify(pt.Build(spec), agents, pkgcheck.Policy{Team: "TEAM123456", Trust: trust}); !errors.Is(err, pkgcheck.ErrInvalid) {
				t.Fatalf("Verify = %v, want ErrInvalid", err)
			}
		})
	}
}
