package pkgcheck

import (
	"crypto/x509"
	"encoding/pem"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	pt "github.com/noixdev/pulsix/internal/agentdist/pkgcheck/pkgchecktest"
)

const team = "5V8ZCK434F"

var testAgents = map[string][]byte{
	"pulsix-agent-darwin-arm64": []byte("arm agent bytes"),
	"pulsix-agent-darwin-amd64": []byte("intel agent bytes"),
}

var (
	chainOnce sync.Once
	theChain  pt.Chain
)

// testChain is one synthetic Developer ID chain for the package's tests
// (RSA keys are slow to make).
func testChain(t *testing.T) pt.Chain {
	t.Helper()
	chainOnce.Do(func() { theChain = pt.NewChain(t, team, "", "") })
	return theChain
}

// trustOf trusts a synthetic chain's root and intermediate.
func trustOf(t *testing.T, c pt.Chain) *Trust {
	t.Helper()
	tr := &Trust{Roots: x509.NewCertPool(), Intermediates: x509.NewCertPool()}
	for pool, der := range map[*x509.CertPool][]byte{tr.Roots: c.Root, tr.Intermediates: c.Intermediate} {
		cert, err := x509.ParseCertificate(der)
		if err != nil {
			t.Fatal(err)
		}
		pool.AddCert(cert)
	}
	return tr
}

func scripts() []byte { return pt.Scripts("arm agent bytes", "intel agent bytes") }

func TestVerify(t *testing.T) {
	c := testChain(t)
	p := Policy{Team: team, RequireSigned: true, Trust: trustOf(t, c)}
	signed, err := Verify(pt.Build(c.Spec(scripts())), testAgents, p)
	if err != nil || !signed {
		t.Fatalf("signed package = %v, %v", signed, err)
	}
	unsigned := pt.Build(pt.Spec{Scripts: scripts()})
	if signed, err := Verify(unsigned, testAgents, Policy{Team: team}); err != nil || signed {
		t.Fatalf("unsigned package = %v, %v", signed, err)
	}
	if _, err := Verify(unsigned, testAgents, p); !errors.Is(err, ErrInvalid) {
		t.Fatalf("unsigned when required = %v", err)
	}
}

// TestVerifyFormats: xar's zlib encoding and SHA-256 checksums (signed
// over a SHA-256 DigestInfo) read too.
func TestVerifyFormats(t *testing.T) {
	c := testChain(t)
	for name, edit := range map[string]func(*pt.Spec){
		"zlib":        func(s *pt.Spec) { s.Zlib = true },
		"sha256":      func(s *pt.Spec) { s.SHA256 = true },
		"zlib sha256": func(s *pt.Spec) { s.Zlib, s.SHA256 = true, true },
	} {
		spec := c.Spec(scripts())
		edit(&spec)
		if signed, err := Verify(pt.Build(spec), testAgents, Policy{Team: team, Trust: trustOf(t, c)}); err != nil || !signed {
			t.Fatalf("%s = %v, %v", name, signed, err)
		}
	}
}

// TestVerifyRefusesSignatures: the RSA signature must verify over the TOC
// checksum with the leaf's key, and the leaf must chain through a trusted
// Developer ID intermediate to a trusted root (review finding 6).
func TestVerifyRefusesSignatures(t *testing.T) {
	c := testChain(t)
	trust := trustOf(t, c)
	other := pt.NewChain(t, team, "", "")
	app := pt.NewChain(t, team, "Developer ID Application: Example ("+team+")", "")
	foreign := pt.NewChain(t, "ABCDE12345", "", "")
	withSpec := func(edit func(*pt.Spec)) []byte {
		s := c.Spec(scripts())
		edit(&s)
		return pt.Build(s)
	}
	for name, tc := range map[string]struct {
		pkg   []byte
		trust *Trust
	}{
		"signature broken":       {withSpec(func(s *pt.Spec) { s.BreakSignature = true }), trust},
		"signed by another key":  {withSpec(func(s *pt.Spec) { s.Key = other.Key }), trust},
		"unsigned signature":     {withSpec(func(s *pt.Spec) { s.Key = nil }), trust},
		"self-signed leaf":       {withSpec(func(s *pt.Spec) { s.Cert = pt.Cert(t, "Developer ID Installer: Example ("+team+")", team) }), trust},
		"untrusted chain":        {pt.Build(other.Spec(scripts())), trust},
		"application leaf":       {pt.Build(app.Spec(scripts())), trustOf(t, app)},
		"other team":             {pt.Build(foreign.Spec(scripts())), trustOf(t, foreign)},
		"apple trust, test root": {pt.Build(c.Spec(scripts())), nil},
		"cms only":               {withSpec(func(s *pt.Spec) { s.SignatureStyle = "CMS" }), trust},
		"no certificate":         {withSpec(func(s *pt.Spec) { s.NoCerts = true }), trust},
		"garbage cert":           {withSpec(func(s *pt.Spec) { s.Cert = []byte("not der") }), trust},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Verify(tc.pkg, testAgents, Policy{Team: team, Trust: tc.trust}); !errors.Is(err, ErrInvalid) {
				t.Fatalf("Verify = %v, want ErrInvalid", err)
			}
		})
	}
}

// TestAppleTrust: the bundled certificates are Apple's: both Developer ID
// intermediates chain to Apple Root CA.
func TestAppleTrust(t *testing.T) {
	tr := AppleTrust()
	for _, name := range []string{"certs/developer-id-ca.pem", "certs/developer-id-ca-g2.pem"} {
		b, err := certFiles.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		block, _ := pem.Decode(b)
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(cert.Subject.CommonName, "Developer ID Certification Authority") {
			t.Fatalf("%s is %q", name, cert.Subject.CommonName)
		}
		if _, err := cert.Verify(x509.VerifyOptions{Roots: tr.Roots, CurrentTime: cert.NotBefore.Add(time.Hour), KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageAny}}); err != nil {
			t.Fatalf("%s does not chain to Apple Root CA: %v", name, err)
		}
	}
}

func TestVerifyRefuses(t *testing.T) {
	c := testChain(t)
	signed := func(sc []byte, edit ...func(*pt.Spec)) []byte {
		s := c.Spec(sc)
		for _, e := range edit {
			e(&s)
		}
		return pt.Build(s)
	}
	for name, pkg := range map[string][]byte{
		"not xar": []byte("PK\x03\x04 a zip"),
		"other agent bytes": signed(pt.Gzip(pt.CPIO([][2]string{
			{"./pulsix-agent-darwin-amd64", "intel agent bytes"}, {"./pulsix-agent-darwin-arm64", "something else"}}))),
		"missing agent": signed(pt.Gzip(pt.CPIO([][2]string{{"./pulsix-agent-darwin-arm64", "arm agent bytes"}}))),
		"extra agent": signed(pt.Gzip(pt.CPIO([][2]string{
			{"./pulsix-agent-darwin-amd64", "intel agent bytes"}, {"./pulsix-agent-darwin-arm64", "arm agent bytes"},
			{"./pulsix-agent-darwin-riscv", "?"}}))),
		"nested agent": signed(pt.Gzip(pt.CPIO([][2]string{
			{"./pulsix-agent-darwin-amd64", "intel agent bytes"}, {"./pulsix-agent-darwin-arm64", "arm agent bytes"},
			{"./x/pulsix-agent-darwin-arm64", "?"}}))),
		"toc checksum":     signed(scripts(), func(s *pt.Spec) { s.BreakTOCSum = true }),
		"file checksum":    signed(scripts(), func(s *pt.Spec) { s.BreakFileSum = true }),
		"no scripts":       signed(scripts(), func(s *pt.Spec) { s.ScriptsName = "Payload" }),
		"scripts not gzip": signed(pt.CPIO(nil)),
		"scripts not cpio": signed(pt.Gzip([]byte("070701 newc is not odc"))),
		"zlib broken sum":  signed(scripts(), func(s *pt.Spec) { s.Zlib, s.BreakFileSum = true, true }),
		"duplicate agent": signed(pt.Gzip(pt.CPIO([][2]string{
			{"./pulsix-agent-darwin-amd64", "intel agent bytes"}, {"./pulsix-agent-darwin-arm64", "arm agent bytes"},
			{"pulsix-agent-darwin-arm64", "arm agent bytes"}}))),
		"truncated":          signed(scripts())[:200],
		"bad header lengths": append([]byte("xar!\x00\x1c\x00\x01\xff\xff\xff\xff\xff\xff\xff\xff"), make([]byte, 20)...),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Verify(pkg, testAgents, Policy{Team: team, Trust: trustOf(t, c)}); !errors.Is(err, ErrInvalid) {
				t.Fatalf("Verify = %v, want ErrInvalid", err)
			}
		})
	}
}

// TestVerifyEveryFileChecksum: a damaged file anywhere in the package is
// refused, not only in the Scripts (re-review).
func TestVerifyEveryFileChecksum(t *testing.T) {
	c := testChain(t)
	s := c.Spec(scripts())
	s.BreakDistributionSum = true
	if _, err := Verify(pt.Build(s), testAgents, Policy{Team: team, Trust: trustOf(t, c)}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("Verify = %v, want ErrInvalid", err)
	}
}

// TestVerifyValidNow: a fresh release needs a certificate valid now; a
// backfill judges it as of its issue (re-review).
func TestVerifyValidNow(t *testing.T) {
	from := time.Now().Add(-48 * time.Hour)
	expired := pt.NewChainValid(t, team, "", "", from, from.Add(24*time.Hour))
	pkg := pt.Build(expired.Spec(scripts()))
	tr := trustOf(t, expired)
	if signed, err := Verify(pkg, testAgents, Policy{Team: team, Trust: tr}); err != nil || !signed {
		t.Fatalf("backfill = %v, %v", signed, err)
	}
	if _, err := Verify(pkg, testAgents, Policy{Team: team, Trust: tr, ValidNow: true}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("fresh release with an expired certificate = %v", err)
	}
	c := testChain(t)
	if _, err := Verify(pt.Build(c.Spec(scripts())), testAgents, Policy{Team: team, Trust: trustOf(t, c), ValidNow: true}); err != nil {
		t.Fatalf("fresh release = %v", err)
	}
}

// FuzzVerify: no input makes the check panic or hang (review finding 6).
func FuzzVerify(f *testing.F) {
	c := pt.NewChain(f, team, "", "")
	f.Add(pt.Build(c.Spec(scripts())))
	f.Add(pt.Build(pt.Spec{Scripts: scripts(), Zlib: true, SHA256: true}))
	f.Add(pt.Build(pt.Spec{Scripts: pt.Gzip(pt.CPIO([][2]string{{"./pulsix-agent-darwin-arm64", "a"}}))}))
	f.Add([]byte("xar!\x00\x1c\x00\x01"))
	tr := &Trust{Roots: x509.NewCertPool(), Intermediates: x509.NewCertPool()}
	f.Fuzz(func(t *testing.T, pkg []byte) {
		_, _ = Verify(pkg, testAgents, Policy{Team: team, Trust: tr})
	})
}

// TestVerifyRealPackage builds an unsigned package with Apple's own tools
// and checks it, so the parser follows what pkgbuild and productbuild
// really write (macOS only).
func TestVerifyRealPackage(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("needs pkgbuild and productbuild")
	}
	for _, tool := range []string{"pkgbuild", "productbuild"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("no %s", tool)
		}
	}
	dir := t.TempDir()
	root, scripts, comps := filepath.Join(dir, "root"), filepath.Join(dir, "scripts"), filepath.Join(dir, "comps")
	for _, d := range []string{filepath.Join(root, "Applications"), scripts, comps} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "Applications", "x.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	for name, b := range testAgents {
		if err := os.WriteFile(filepath.Join(scripts, name), b, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(scripts, "postinstall"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	dist := filepath.Join(dir, "distribution.xml")
	if err := os.WriteFile(dist, []byte(`<?xml version="1.0" encoding="utf-8"?>
<installer-gui-script minSpecVersion="2"><title>T</title>
<choices-outline><line choice="c"/></choices-outline><choice id="c" visible="false"><pkg-ref id="t"/></choice>
<pkg-ref id="t" version="1" onConclusion="none">pulsix-agent-component.pkg</pkg-ref></installer-gui-script>`), 0o644); err != nil {
		t.Fatal(err)
	}
	run := func(name string, args ...string) {
		t.Helper()
		if out, err := exec.Command(name, args...).CombinedOutput(); err != nil {
			t.Fatalf("%s: %v\n%s", name, err, out)
		}
	}
	run("pkgbuild", "--root", root, "--scripts", scripts, "--identifier", "t", "--version", "1", "--install-location", "/",
		filepath.Join(comps, "pulsix-agent-component.pkg"))
	pkgPath := filepath.Join(dir, "product.pkg")
	run("productbuild", "--distribution", dist, "--package-path", comps, pkgPath)
	pkg, err := os.ReadFile(pkgPath)
	if err != nil {
		t.Fatal(err)
	}
	if signed, err := Verify(pkg, testAgents, Policy{Team: team}); err != nil || signed {
		t.Fatalf("real package = %v, %v", signed, err)
	}
	other := map[string][]byte{"pulsix-agent-darwin-arm64": []byte("x"), "pulsix-agent-darwin-amd64": testAgents["pulsix-agent-darwin-amd64"]}
	if _, err := Verify(pkg, other, Policy{Team: team}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("real package, other agent = %v", err)
	}
}
