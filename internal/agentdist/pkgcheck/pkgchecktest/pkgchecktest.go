// Package pkgchecktest builds synthetic macOS product archives for the
// tests of pkgcheck and the commands that use it: a xar shaped like
// productbuild's, with the component's Scripts as a gzip-compressed
// portable cpio and, optionally, an RSA signature entry naming a
// certificate.
package pkgchecktest

import (
	"bytes"
	"compress/gzip"
	"compress/zlib"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1" //nolint:gosec // the format's checksum
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"math/big"
	"strings"
	"testing"
	"time"
)

const xarMagic = 0x78617221

// cpioODC writes a portable cpio archive of regular files (and the
// directory "." first, as pkgbuild does).
func CPIO(files [][2]string) []byte {
	var b bytes.Buffer
	entry := func(name string, mode int64, data string) {
		fmt.Fprintf(&b, "070707%06o%06o%06o%06o%06o%06o%06o%011o%06o%011o", 0, 0, mode, 0, 0, 1, 0, 0, len(name)+1, len(data))
		b.WriteString(name)
		b.WriteByte(0)
		b.WriteString(data)
	}
	entry(".", 0o40755, "")
	for _, f := range files {
		entry(f[0], 0o100755, f[1])
	}
	entry("TRAILER!!!", 0, "")
	return b.Bytes()
}

func Gzip(b []byte) []byte {
	var out bytes.Buffer
	w := gzip.NewWriter(&out)
	_, _ = w.Write(b)
	_ = w.Close()
	return out.Bytes()
}

func zlibbed(b []byte) []byte {
	var out bytes.Buffer
	w := zlib.NewWriter(&out)
	_, _ = w.Write(b)
	_ = w.Close()
	return out.Bytes()
}

// Spec shapes a synthetic package.
type Spec struct {
	// Scripts is the Scripts entry's stored bytes.
	Scripts []byte
	// Cert is the signing leaf's DER, nil for an unsigned package.
	Cert []byte
	// BreakTOCSum and BreakFileSum corrupt the recorded checksums.
	BreakTOCSum, BreakFileSum bool
	// ScriptsName renames the Scripts entry ("" is Scripts).
	ScriptsName string
	// Zlib stores the Scripts entry with xar's "application/x-gzip"
	// encoding (a zlib stream), as pkgbuild does for small files.
	Zlib bool
	// SHA256 records every checksum as SHA-256 instead of SHA-1.
	SHA256 bool
	// SignatureStyle replaces "RSA"; NoCerts leaves the KeyInfo empty.
	SignatureStyle string
	NoCerts        bool
	// Key signs the TOC checksum the way productbuild does (RSA,
	// PKCS #1 v1.5 over the checksum's DigestInfo); nil leaves the
	// signature zero. BreakSignature flips one of its bytes.
	Key            *rsa.PrivateKey
	BreakSignature bool
	// Chain follows Cert in the KeyInfo (DER), as productbuild includes
	// the intermediate and the root.
	Chain [][]byte
	// BreakDistributionSum corrupts the checksum of the Distribution
	// file, which is not the Scripts.
	BreakDistributionSum bool
}

func sum(b []byte, sha256sum bool) []byte {
	if sha256sum {
		s := sha256.Sum256(b)
		return s[:]
	}
	s := sha1.Sum(b) //nolint:gosec // the format's checksum
	return s[:]
}

// Build writes a product archive shaped like productbuild's: the TOC
// checksum first in the heap, then the signature, then the Scripts.
func Build(s Spec) []byte {
	if s.ScriptsName == "" {
		s.ScriptsName = "Scripts"
	}
	if s.SignatureStyle == "" {
		s.SignatureStyle = "RSA"
	}
	style, sumLen := "sha1", 20
	if s.SHA256 {
		style, sumLen = "sha256", 32
	}
	sigLen := 256
	if s.Key != nil {
		sigLen = s.Key.Size()
	}
	var heap bytes.Buffer
	heap.Write(make([]byte, sumLen)) // the TOC checksum, filled in below
	sig := ""
	if s.Cert != nil {
		certs := ""
		if !s.NoCerts {
			certs = "<X509Certificate>" + base64.StdEncoding.EncodeToString(s.Cert) + "</X509Certificate>"
			for _, c := range s.Chain {
				certs += "<X509Certificate>" + base64.StdEncoding.EncodeToString(c) + "</X509Certificate>"
			}
		}
		sig = fmt.Sprintf(`<signature style="%s"><offset>%d</offset><size>%d</size><KeyInfo xmlns="http://www.w3.org/2000/09/xmldsig#"><X509Data>%s</X509Data></KeyInfo></signature>`,
			s.SignatureStyle, heap.Len(), sigLen, certs)
		heap.Write(make([]byte, sigLen))
	}
	stored, encoding := s.Scripts, "application/octet-stream"
	if s.Zlib {
		stored, encoding = zlibbed(s.Scripts), "application/x-gzip"
	}
	dist := []byte(`<installer-gui-script minSpecVersion="2"/>`)
	distOff := heap.Len()
	heap.Write(dist)
	distSum := hex.EncodeToString(sum(dist, s.SHA256))
	if s.BreakDistributionSum {
		distSum = strings.Repeat("0", len(distSum))
	}
	off := heap.Len()
	heap.Write(stored)
	fileSum := hex.EncodeToString(sum(stored, s.SHA256))
	if s.BreakFileSum {
		fileSum = strings.Repeat("0", len(fileSum))
	}
	toc := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?><xar><toc><checksum style="%s"><offset>0</offset><size>%d</size></checksum>%s`+
		`<file id="1"><data><length>%d</length><encoding style="application/octet-stream"/><offset>%d</offset><size>%d</size>`+
		`<archived-checksum style="%s">%s</archived-checksum></data><name>Distribution</name><type>file</type></file>`+
		`<file id="2"><name>pulsix-agent-component.pkg</name><type>directory</type>`+
		`<file id="3"><data><length>%d</length><encoding style="%s"/><offset>%d</offset><size>%d</size>`+
		`<archived-checksum style="%s">%s</archived-checksum></data><type>file</type><name>%s</name><name>%s</name></file></file></toc></xar>`,
		style, sumLen, sig, len(dist), distOff, len(dist), style, distSum, len(stored), encoding, off, len(s.Scripts), style, fileSum, s.ScriptsName, s.ScriptsName)
	ctoc := zlibbed([]byte(toc))
	h := heap.Bytes()
	tocSum := sum(ctoc, s.SHA256)
	copy(h, tocSum)
	if s.Cert != nil && s.Key != nil {
		alg := crypto.SHA1
		if s.SHA256 {
			alg = crypto.SHA256
		}
		signature, err := rsa.SignPKCS1v15(rand.Reader, s.Key, alg, tocSum)
		if err != nil {
			panic(err)
		}
		if s.BreakSignature {
			signature[len(signature)-1] ^= 0xff
		}
		copy(h[sumLen:], signature)
	}
	if s.BreakTOCSum {
		h[0] ^= 0xff
	}
	hdr := make([]byte, 28)
	binary.BigEndian.PutUint32(hdr, xarMagic)
	binary.BigEndian.PutUint16(hdr[4:], 28)
	binary.BigEndian.PutUint16(hdr[6:], 1)
	binary.BigEndian.PutUint64(hdr[8:], uint64(len(ctoc)))
	binary.BigEndian.PutUint64(hdr[16:], uint64(len(toc)))
	binary.BigEndian.PutUint32(hdr[24:], 1)
	return append(append(hdr, ctoc...), h...)
}

// Scripts is a Scripts entry holding a postinstall and the two agents
// with the given bytes.
func Scripts(arm, intel string) []byte {
	return Gzip(CPIO([][2]string{
		{"./postinstall", "#!/bin/sh\n"},
		{"./pulsix-agent-darwin-amd64", intel},
		{"./pulsix-agent-darwin-arm64", arm},
	}))
}

// Cert is a self-signed certificate with the given common name and
// organizational unit (a team ID on Apple's certificates).
func Cert(t testing.TB, cn, ou string) []byte {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: cn, OrganizationalUnit: []string{ou}},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return der
}

// Chain is a synthetic Developer ID chain: a root, a "Developer ID
// Certification Authority" intermediate and a "Developer ID Installer"
// leaf of team, with the leaf's RSA key. The leaf carries Apple's critical
// Developer ID Installer extension, as real ones do.
type Chain struct {
	Root, Intermediate, Leaf []byte
	Key                      *rsa.PrivateKey
}

// NewChain builds a Chain; leafCN and intermediateCN default to the
// Developer ID names.
func NewChain(t testing.TB, team, leafCN, intermediateCN string) Chain {
	t.Helper()
	from := time.Now().Add(-time.Hour)
	return NewChainValid(t, team, leafCN, intermediateCN, from, from.Add(24*time.Hour))
}

// NewChainValid is NewChain with every certificate valid from notBefore to
// notAfter.
func NewChainValid(t testing.TB, team, leafCN, intermediateCN string, notBefore, notAfter time.Time) Chain {
	t.Helper()
	if leafCN == "" {
		leafCN = "Developer ID Installer: Example (" + team + ")"
	}
	if intermediateCN == "" {
		intermediateCN = "Developer ID Certification Authority"
	}
	newKey := func() *rsa.PrivateKey {
		k, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			t.Fatal(err)
		}
		return k
	}
	rootKey, interKey, leafKey := newKey(), newKey(), newKey()
	root := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Test Root CA"},
		NotBefore: notBefore, NotAfter: notAfter, IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageCertSign}
	inter := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: intermediateCN},
		NotBefore: notBefore, NotAfter: notAfter, IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageCertSign}
	leaf := &x509.Certificate{SerialNumber: big.NewInt(3), Subject: pkix.Name{CommonName: leafCN, OrganizationalUnit: []string{team}},
		NotBefore: notBefore, NotAfter: notAfter, KeyUsage: x509.KeyUsageDigitalSignature,
		ExtraExtensions: []pkix.Extension{{Id: []int{1, 2, 840, 113635, 100, 6, 1, 14}, Critical: true, Value: []byte{5, 0}}}}
	sign := func(tmpl, parent *x509.Certificate, pub *rsa.PublicKey, key *rsa.PrivateKey) []byte {
		der, err := x509.CreateCertificate(rand.Reader, tmpl, parent, pub, key)
		if err != nil {
			t.Fatal(err)
		}
		return der
	}
	return Chain{
		Root:         sign(root, root, &rootKey.PublicKey, rootKey),
		Intermediate: sign(inter, root, &interKey.PublicKey, rootKey),
		Leaf:         sign(leaf, inter, &leafKey.PublicKey, interKey),
		Key:          leafKey,
	}
}

// Spec is an RSA-signed package of scripts by this chain, with the chain
// in its KeyInfo.
func (c Chain) Spec(scripts []byte) Spec {
	return Spec{Scripts: scripts, Cert: c.Leaf, Key: c.Key, Chain: [][]byte{c.Intermediate, c.Root}}
}
