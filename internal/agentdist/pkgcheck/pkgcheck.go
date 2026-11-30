// Package pkgcheck checks the macOS package before the manager image
// embeds it (backlog 3.137c, plan
// docs/superpowers/plans/2026-11-30-agent-pairing-3.137c.md, R14). The
// package is built, signed and notarized on the release's macOS runner and
// cannot be rebuilt byte for byte, so the image takes that very file; this
// proves the strongest things feasible without Apple's tools:
//
//   - the file is a xar archive whose table of contents matches its
//     recorded checksum;
//   - the component's Scripts archive holds exactly the darwin agents the
//     image itself embeds, byte for byte, and no other agent binary;
//   - the table of contents carries an RSA signature that verifies, with
//     the leaf certificate's key, over the TOC's checksum (PKCS #1 v1.5
//     over its DigestInfo, as xar and productbuild sign);
//   - the leaf is a "Developer ID Installer" certificate of the given team
//     that chains through one of Apple's Developer ID Certification
//     Authorities (G1, G2) to Apple Root CA, all bundled in certs/ and
//     pinned: the chain the package carries is not trusted on its own.
//
// Not verified here (review finding 6, accepted): the CMS signature next
// to the RSA one (the same key over the same checksum; a CMS parser is
// not in the standard library), revocation, the stapled ticket and the
// app's bytes. Installer, Gatekeeper and the notary service check those.
// The chain is checked as of the leaf's issue, since a package is checked
// for what was signed, not for when the release is backfilled.
package pkgcheck

import (
	"bytes"
	"compress/gzip"
	"compress/zlib"
	"crypto"
	"crypto/rsa"
	"crypto/sha1" //nolint:gosec // xar names SHA-1 checksums; they are compared, not trusted for security
	"crypto/sha256"
	"crypto/x509"
	"embed"
	"encoding/asn1"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"hash"
	"io"
	"path"
	"strconv"
	"strings"
	"time"
)

// Limits against a hostile file.
const (
	maxTOC     = 4 << 20
	maxScripts = 512 << 20
	maxEntries = 64
)

// ScriptsPath is where the agents ride in the package (pkgbuild's layout
// inside productbuild's product archive).
const ScriptsPath = "pulsix-agent-component.pkg/Scripts"

// agentPrefix names an agent binary.
const agentPrefix = "pulsix-agent-"

// Policy is what a package must satisfy.
type Policy struct {
	// Team is the Apple team the Installer certificate must name.
	Team string
	// RequireSigned refuses an unsigned package.
	RequireSigned bool
	// Trust is what the signature must chain to; nil is AppleTrust.
	Trust *Trust
	// ValidNow requires the signing certificate and its chain to be
	// valid now (a fresh release); otherwise they are judged as of the
	// leaf's issue (a backfill of an older release).
	ValidNow bool
	// Now is the clock ValidNow reads; nil is time.Now.
	Now func() time.Time
}

// Trust is a root pool and the only intermediates a chain may use.
type Trust struct {
	Roots, Intermediates *x509.CertPool
}

//go:embed certs/*.pem
var certFiles embed.FS

// AppleTrust is Apple Root CA and the Developer ID Certification
// Authorities (G1, G2), as bundled in certs/: public certificates, checked
// against the copy macOS ships when they were added.
func AppleTrust() *Trust {
	pool := func(names ...string) *x509.CertPool {
		p := x509.NewCertPool()
		for _, n := range names {
			b, err := certFiles.ReadFile("certs/" + n)
			if err != nil || !p.AppendCertsFromPEM(b) {
				panic("pkgcheck: bundled certificate " + n + " is unusable")
			}
		}
		return p
	}
	return &Trust{Roots: pool("apple-root-ca.pem"), Intermediates: pool("developer-id-ca.pem", "developer-id-ca-g2.pem")}
}

// ErrInvalid marks a package that fails the check.
var ErrInvalid = errors.New("not the package of these agents")

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, args...))
}

// Verify checks pkg against the agents (file name → bytes) and reports
// whether it is signed. An unsigned package passes unless the policy
// requires a signature.
func Verify(pkg []byte, agents map[string][]byte, p Policy) (signed bool, err error) {
	a, err := openXar(pkg)
	if err != nil {
		return false, err
	}
	if err := a.checkAllFiles(a.toc.Files, ""); err != nil {
		return false, err
	}
	raw, err := a.file(ScriptsPath)
	if err != nil {
		return false, err
	}
	files, err := scriptFiles(raw)
	if err != nil {
		return false, err
	}
	for name, want := range agents {
		got, ok := files[name]
		if !ok {
			return false, invalid("the package carries no %s", name)
		}
		if !bytes.Equal(got, want) {
			return false, invalid("the package's %s is not the one built here", name)
		}
	}
	for name := range files {
		if _, ok := agents[name]; !ok && strings.HasPrefix(name, agentPrefix) {
			return false, invalid("the package carries an unexpected %s", name)
		}
	}
	trust := p.Trust
	if trust == nil {
		trust = AppleTrust()
	}
	at := time.Time{}
	if p.ValidNow {
		at = time.Now()
		if p.Now != nil {
			at = p.Now()
		}
	}
	signed, err = a.checkSignature(p.Team, trust, at)
	if err != nil {
		return false, err
	}
	if !signed && p.RequireSigned {
		return false, invalid("the package is not signed")
	}
	return signed, nil
}

// xar is an opened archive: its table of contents and heap.
type xar struct {
	toc  tocDoc
	heap []byte
	// tocSum is the TOC's checksum the signature covers, sumAlg its hash.
	tocSum []byte
	sumAlg crypto.Hash
}

type tocDoc struct {
	Checksum struct {
		Style  string `xml:"style,attr"`
		Offset int64  `xml:"offset"`
		Size   int64  `xml:"size"`
	} `xml:"toc>checksum"`
	Signature *struct {
		Style  string   `xml:"style,attr"`
		Offset int64    `xml:"offset"`
		Size   int64    `xml:"size"`
		Certs  []string `xml:"KeyInfo>X509Data>X509Certificate"`
	} `xml:"toc>signature"`
	Files []xfile `xml:"toc>file"`
}

type xfile struct {
	Name  string  `xml:"name"`
	Type  string  `xml:"type"`
	Data  *xdata  `xml:"data"`
	Files []xfile `xml:"file"`
}

type xdata struct {
	Length   int64 `xml:"length"`
	Offset   int64 `xml:"offset"`
	Size     int64 `xml:"size"`
	Encoding struct {
		Style string `xml:"style,attr"`
	} `xml:"encoding"`
	Archived struct {
		Style string `xml:"style,attr"`
		Value string `xml:",chardata"`
	} `xml:"archived-checksum"`
}

// The xar header (big-endian): magic, header size, version, the
// compressed and uncompressed TOC lengths, the checksum algorithm.
const (
	xarMagic   = 0x78617221 // "xar!"
	headerSize = 28
)

func openXar(b []byte) (*xar, error) {
	if len(b) < headerSize || binary.BigEndian.Uint32(b) != xarMagic {
		return nil, invalid("not a xar archive")
	}
	hs := int64(binary.BigEndian.Uint16(b[4:]))
	clen := binary.BigEndian.Uint64(b[8:])
	ulen := binary.BigEndian.Uint64(b[16:])
	if hs < headerSize || hs > int64(len(b)) || clen > uint64(len(b))-uint64(hs) || ulen > maxTOC {
		return nil, invalid("malformed xar header")
	}
	compressed := b[hs : hs+int64(clen)]
	zr, err := zlib.NewReader(bytes.NewReader(compressed))
	if err != nil {
		return nil, invalid("unreadable table of contents")
	}
	tocXML, err := io.ReadAll(io.LimitReader(zr, maxTOC+1))
	if err != nil || uint64(len(tocXML)) != ulen {
		return nil, invalid("unreadable table of contents")
	}
	a := &xar{heap: b[hs+int64(clen):]}
	if err := xml.Unmarshal(tocXML, &a.toc); err != nil {
		return nil, invalid("unreadable table of contents: %v", err)
	}
	// The TOC's own checksum, which the signature covers.
	sum, err := a.slice(a.toc.Checksum.Offset, a.toc.Checksum.Size)
	if err != nil {
		return nil, err
	}
	h, err := hasher(a.toc.Checksum.Style)
	if err != nil {
		return nil, err
	}
	h.Write(compressed)
	if !bytes.Equal(h.Sum(nil), sum) {
		return nil, invalid("the table of contents does not match its checksum")
	}
	a.tocSum = sum
	a.sumAlg = crypto.SHA1
	if strings.EqualFold(a.toc.Checksum.Style, "sha256") {
		a.sumAlg = crypto.SHA256
	}
	return a, nil
}

func hasher(style string) (hash.Hash, error) {
	switch strings.ToLower(style) {
	case "sha1":
		return sha1.New(), nil //nolint:gosec // see the import
	case "sha256":
		return sha256.New(), nil
	}
	return nil, invalid("unsupported checksum %q", style)
}

// slice is a range of the heap.
func (a *xar) slice(off, size int64) ([]byte, error) {
	if off < 0 || size <= 0 || off > int64(len(a.heap)) || size > int64(len(a.heap))-off {
		return nil, invalid("a range outside the archive")
	}
	return a.heap[off : off+size], nil
}

// checkAllFiles checks every file's stored bytes against its archived
// checksum, so a package damaged anywhere is refused (re-review).
func (a *xar) checkAllFiles(files []xfile, dir string) error {
	for _, f := range files {
		p := dir + f.Name
		if f.Data != nil {
			if _, err := a.stored(p, f.Data); err != nil {
				return err
			}
		}
		if err := a.checkAllFiles(f.Files, p+"/"); err != nil {
			return err
		}
	}
	return nil
}

// stored is a file's stored bytes, checked against its archived checksum.
func (a *xar) stored(p string, d *xdata) ([]byte, error) {
	stored, err := a.slice(d.Offset, d.Length)
	if err != nil {
		return nil, err
	}
	h, err := hasher(d.Archived.Style)
	if err != nil {
		return nil, err
	}
	h.Write(stored)
	if want, err := hex.DecodeString(strings.TrimSpace(d.Archived.Value)); err != nil || !bytes.Equal(h.Sum(nil), want) {
		return nil, invalid("%s does not match its checksum", p)
	}
	return stored, nil
}

// file is one file's decoded contents by its path.
func (a *xar) file(p string) ([]byte, error) {
	files := a.toc.Files
	var f *xfile
	for _, part := range strings.Split(p, "/") {
		f = nil
		for i := range files {
			if files[i].Name == part {
				if f != nil {
					return nil, invalid("%s appears twice", p)
				}
				f = &files[i]
			}
		}
		if f == nil {
			return nil, invalid("the package has no %s", p)
		}
		files = f.Files
	}
	if f.Type != "file" || f.Data == nil {
		return nil, invalid("%s is not a file", p)
	}
	d := f.Data
	stored, err := a.stored(p, d)
	if err != nil {
		return nil, err
	}
	if d.Size < 0 || d.Size > maxScripts {
		return nil, invalid("%s is too large", p)
	}
	switch d.Encoding.Style {
	case "application/octet-stream", "":
		return stored, nil
	case "application/x-gzip":
		// xar's "gzip" is a zlib stream.
		zr, err := zlib.NewReader(bytes.NewReader(stored))
		if err != nil {
			return nil, invalid("%s: %v", p, err)
		}
		out, err := io.ReadAll(io.LimitReader(zr, d.Size+1))
		if err != nil || int64(len(out)) != d.Size {
			return nil, invalid("%s does not decode", p)
		}
		return out, nil
	}
	return nil, invalid("%s has the unsupported encoding %q", p, d.Encoding.Style)
}

// scriptFiles reads the Scripts archive: a gzip-compressed cpio in the
// portable ("odc", 070707) format, as pkgbuild writes it.
func scriptFiles(raw []byte) (map[string][]byte, error) {
	gz, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return nil, invalid("the scripts are not gzip-compressed")
	}
	cpio, err := io.ReadAll(io.LimitReader(gz, maxScripts+1))
	if err != nil || len(cpio) > maxScripts {
		return nil, invalid("the scripts do not decompress")
	}
	files := map[string][]byte{}
	for n := 0; ; n++ {
		if n > maxEntries {
			return nil, invalid("too many entries in the scripts")
		}
		name, mode, data, rest, err := cpioEntry(cpio)
		if err != nil {
			return nil, err
		}
		if name == "TRAILER!!!" {
			return files, nil
		}
		cpio = rest
		const typeMask, regular = 0o170000, 0o100000
		clean := path.Clean(strings.TrimPrefix(name, "./"))
		if mode&typeMask != regular {
			if strings.HasPrefix(path.Base(clean), agentPrefix) {
				return nil, invalid("%s in the scripts is not a regular file", clean)
			}
			continue
		}
		if strings.Contains(clean, "/") {
			if strings.HasPrefix(path.Base(clean), agentPrefix) {
				return nil, invalid("an agent binary below the scripts' top level: %s", clean)
			}
			continue
		}
		if _, dup := files[clean]; dup {
			return nil, invalid("%s appears twice in the scripts", clean)
		}
		files[clean] = data
	}
}

// cpioEntry reads one odc header and its name and data.
func cpioEntry(b []byte) (name string, mode int64, data, rest []byte, err error) {
	const hdr = 76
	if len(b) < hdr || string(b[:6]) != "070707" {
		return "", 0, nil, nil, invalid("the scripts are not a portable cpio archive")
	}
	field := func(off, n int) (int64, error) {
		return strconv.ParseInt(string(b[off:off+n]), 8, 64)
	}
	mode, err1 := field(18, 6)
	namesize, err2 := field(59, 6)
	filesize, err3 := field(65, 11)
	if err1 != nil || err2 != nil || err3 != nil || namesize < 1 || filesize < 0 ||
		namesize > int64(len(b)-hdr) || filesize > int64(len(b)-hdr)-namesize {
		return "", 0, nil, nil, invalid("a malformed entry in the scripts")
	}
	nameBytes := b[hdr : hdr+namesize]
	if nameBytes[len(nameBytes)-1] != 0 {
		return "", 0, nil, nil, invalid("a malformed name in the scripts")
	}
	start := hdr + namesize
	return string(nameBytes[:len(nameBytes)-1]), mode, b[start : start+filesize], b[start+filesize:], nil
}

// verifyAt is when the chain is judged: at, or the leaf's issue when at
// is zero.
func verifyAt(leaf *x509.Certificate, at time.Time) time.Time {
	if at.IsZero() {
		return leaf.NotBefore.Add(time.Minute)
	}
	return at
}

// appleArc is Apple's OID arc; Developer ID certificates mark some of
// their own extensions critical, which Go does not know.
var appleArc = asn1.ObjectIdentifier{1, 2, 840, 113635}

// checkSignature reports whether the TOC is signed and, if so, that the
// RSA signature verifies over the TOC checksum with the leaf's key, and
// that the leaf is a Developer ID Installer certificate of team chaining
// to trust.
func (a *xar) checkSignature(team string, trust *Trust, at time.Time) (bool, error) {
	s := a.toc.Signature
	if s == nil {
		return false, nil
	}
	if s.Style != "RSA" {
		return false, invalid("unsupported signature %q", s.Style)
	}
	sig, err := a.slice(s.Offset, s.Size)
	if err != nil {
		return false, err
	}
	if len(s.Certs) == 0 {
		return false, invalid("the signature carries no certificate")
	}
	der, err := base64.StdEncoding.DecodeString(strings.Join(strings.Fields(s.Certs[0]), ""))
	if err != nil {
		return false, invalid("unreadable signing certificate")
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		return false, invalid("unreadable signing certificate: %v", err)
	}
	if !strings.HasPrefix(leaf.Subject.CommonName, "Developer ID Installer:") {
		return false, invalid("signed with %q, not a Developer ID Installer certificate", leaf.Subject.CommonName)
	}
	if len(leaf.Subject.OrganizationalUnit) != 1 || leaf.Subject.OrganizationalUnit[0] != team {
		return false, invalid("signed by team %v, not %s", leaf.Subject.OrganizationalUnit, team)
	}
	pub, ok := leaf.PublicKey.(*rsa.PublicKey)
	if !ok {
		return false, invalid("the signing certificate has no RSA key")
	}
	if err := rsa.VerifyPKCS1v15(pub, a.sumAlg, a.tocSum, sig); err != nil {
		return false, invalid("the signature does not verify over the table of contents")
	}
	// Only Apple's own critical extensions are let through; anything
	// else still fails the chain check.
	var unknown []asn1.ObjectIdentifier
	for _, oid := range leaf.UnhandledCriticalExtensions {
		if len(oid) <= len(appleArc) || !oid[:len(appleArc)].Equal(appleArc) {
			unknown = append(unknown, oid)
		}
	}
	leaf.UnhandledCriticalExtensions = unknown
	if _, err := leaf.Verify(x509.VerifyOptions{
		Roots: trust.Roots, Intermediates: trust.Intermediates,
		CurrentTime: verifyAt(leaf, at), KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageAny},
	}); err != nil {
		return false, invalid("the signing certificate does not chain to a Developer ID authority: %v", err)
	}
	return true, nil
}
