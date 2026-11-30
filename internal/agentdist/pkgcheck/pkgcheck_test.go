package pkgcheck

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	pt "github.com/noixdev/pulsix/internal/agentdist/pkgcheck/pkgchecktest"
)

const team = "5V8ZCK434F"

var testAgents = map[string][]byte{
	"pulsix-agent-darwin-arm64": []byte("arm agent bytes"),
	"pulsix-agent-darwin-amd64": []byte("intel agent bytes"),
}

func TestVerify(t *testing.T) {
	installer := pt.Cert(t, "Developer ID Installer: Example ("+team+")", team)
	signed, err := Verify(pt.Build(pt.Spec{Scripts: pt.Scripts("arm agent bytes", "intel agent bytes"), Cert: installer}), testAgents, Policy{Team: team, RequireSigned: true})
	if err != nil || !signed {
		t.Fatalf("signed package = %v, %v", signed, err)
	}
	unsigned := pt.Build(pt.Spec{Scripts: pt.Scripts("arm agent bytes", "intel agent bytes")})
	if signed, err := Verify(unsigned, testAgents, Policy{Team: team}); err != nil || signed {
		t.Fatalf("unsigned package = %v, %v", signed, err)
	}
	if _, err := Verify(unsigned, testAgents, Policy{Team: team, RequireSigned: true}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("unsigned when required = %v", err)
	}
}

// TestVerifyFormats: xar's zlib encoding and SHA-256 checksums read too.
func TestVerifyFormats(t *testing.T) {
	installer := pt.Cert(t, "Developer ID Installer: Example ("+team+")", team)
	scripts := pt.Scripts("arm agent bytes", "intel agent bytes")
	for name, spec := range map[string]pt.Spec{
		"zlib":        {Scripts: scripts, Cert: installer, Zlib: true},
		"sha256":      {Scripts: scripts, Cert: installer, SHA256: true},
		"zlib sha256": {Scripts: scripts, Cert: installer, Zlib: true, SHA256: true},
	} {
		if signed, err := Verify(pt.Build(spec), testAgents, Policy{Team: team}); err != nil || !signed {
			t.Fatalf("%s = %v, %v", name, signed, err)
		}
	}
}

func TestVerifyRefuses(t *testing.T) {
	installer := pt.Cert(t, "Developer ID Installer: Example ("+team+")", team)
	for name, pkg := range map[string][]byte{
		"not xar": []byte("PK\x03\x04 a zip"),
		"other agent bytes": pt.Build(pt.Spec{Cert: installer, Scripts: pt.Gzip(pt.CPIO([][2]string{
			{"./pulsix-agent-darwin-amd64", "intel agent bytes"}, {"./pulsix-agent-darwin-arm64", "something else"}}))}),
		"missing agent": pt.Build(pt.Spec{Cert: installer, Scripts: pt.Gzip(pt.CPIO([][2]string{
			{"./pulsix-agent-darwin-arm64", "arm agent bytes"}}))}),
		"extra agent": pt.Build(pt.Spec{Cert: installer, Scripts: pt.Gzip(pt.CPIO([][2]string{
			{"./pulsix-agent-darwin-amd64", "intel agent bytes"}, {"./pulsix-agent-darwin-arm64", "arm agent bytes"},
			{"./pulsix-agent-darwin-riscv", "?"}}))}),
		"nested agent": pt.Build(pt.Spec{Cert: installer, Scripts: pt.Gzip(pt.CPIO([][2]string{
			{"./pulsix-agent-darwin-amd64", "intel agent bytes"}, {"./pulsix-agent-darwin-arm64", "arm agent bytes"},
			{"./x/pulsix-agent-darwin-arm64", "?"}}))}),
		"toc checksum":     pt.Build(pt.Spec{Cert: installer, Scripts: pt.Scripts("arm agent bytes", "intel agent bytes"), BreakTOCSum: true}),
		"file checksum":    pt.Build(pt.Spec{Cert: installer, Scripts: pt.Scripts("arm agent bytes", "intel agent bytes"), BreakFileSum: true}),
		"no scripts":       pt.Build(pt.Spec{Cert: installer, Scripts: pt.Scripts("arm agent bytes", "intel agent bytes"), ScriptsName: "Payload"}),
		"scripts not gzip": pt.Build(pt.Spec{Cert: installer, Scripts: pt.CPIO(nil)}),
		"scripts not cpio": pt.Build(pt.Spec{Cert: installer, Scripts: pt.Gzip([]byte("070701 newc is not odc"))}),
		"application cert": pt.Build(pt.Spec{Cert: pt.Cert(t, "Developer ID Application: Example ("+team+")", team), Scripts: pt.Scripts("arm agent bytes", "intel agent bytes")}),
		"other team":       pt.Build(pt.Spec{Cert: pt.Cert(t, "Developer ID Installer: Other (ABCDE12345)", "ABCDE12345"), Scripts: pt.Scripts("arm agent bytes", "intel agent bytes")}),
		"garbage cert":     pt.Build(pt.Spec{Cert: []byte("not der"), Scripts: pt.Scripts("arm agent bytes", "intel agent bytes")}),
		"cms only":         pt.Build(pt.Spec{Cert: installer, Scripts: pt.Scripts("arm agent bytes", "intel agent bytes"), SignatureStyle: "CMS"}),
		"no certificate":   pt.Build(pt.Spec{Cert: installer, Scripts: pt.Scripts("arm agent bytes", "intel agent bytes"), NoCerts: true}),
		"zlib broken sum":  pt.Build(pt.Spec{Cert: installer, Scripts: pt.Scripts("arm agent bytes", "intel agent bytes"), Zlib: true, BreakFileSum: true}),
		"duplicate agent": pt.Build(pt.Spec{Cert: installer, Scripts: pt.Gzip(pt.CPIO([][2]string{
			{"./pulsix-agent-darwin-amd64", "intel agent bytes"}, {"./pulsix-agent-darwin-arm64", "arm agent bytes"},
			{"pulsix-agent-darwin-arm64", "arm agent bytes"}}))}),
		"truncated":          pt.Build(pt.Spec{Cert: installer, Scripts: pt.Scripts("arm agent bytes", "intel agent bytes")})[:200],
		"bad header lengths": append([]byte("xar!\x00\x1c\x00\x01\xff\xff\xff\xff\xff\xff\xff\xff"), make([]byte, 20)...),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Verify(pkg, testAgents, Policy{Team: team}); !errors.Is(err, ErrInvalid) {
				t.Fatalf("Verify = %v, want ErrInvalid", err)
			}
		})
	}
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
