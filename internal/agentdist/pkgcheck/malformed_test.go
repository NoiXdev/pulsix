package pkgcheck

import (
	"bytes"
	"compress/zlib"
	"crypto/sha1" //nolint:gosec // the format's checksum
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	pt "github.com/noixdev/pulsix/internal/agentdist/pkgcheck/pkgchecktest"
)

// xarBuilder writes a xar archive whose table of contents the test writes
// itself, for the shapes pkgchecktest.Build never produces. The heap
// starts with the TOC's SHA-1 checksum; data adds a file's bytes after it.
type xarBuilder struct {
	heap bytes.Buffer
}

func newXar() *xarBuilder {
	b := &xarBuilder{}
	b.heap.Write(make([]byte, sha1.Size))
	return b
}

func zlibbed(b []byte) []byte {
	var out bytes.Buffer
	w := zlib.NewWriter(&out)
	_, _ = w.Write(b)
	_ = w.Close()
	return out.Bytes()
}

func sha1Hex(b []byte) string {
	s := sha1.Sum(b) //nolint:gosec // the format's checksum
	return hex.EncodeToString(s[:])
}

// data stores b in the heap and returns its <data> element: encoding and
// size as given, the archived checksum SHA-1 over the stored bytes.
func (x *xarBuilder) data(stored []byte, encoding string, size int64) string {
	off := x.heap.Len()
	x.heap.Write(stored)
	return fmt.Sprintf(`<data><length>%d</length><encoding style="%s"/><offset>%d</offset><size>%d</size>`+
		`<archived-checksum style="sha1">%s</archived-checksum></data>`, len(stored), encoding, off, size, sha1Hex(stored))
}

// scriptsFile is the Scripts entry with the given <data> element, inside
// the component directory.
func scriptsFile(data string) string {
	return `<file><name>pulsix-agent-component.pkg</name><type>directory</type><file><name>Scripts</name><type>file</type>` +
		data + `</file></file>`
}

// build writes the archive: header, compressed TOC (checksum element,
// then extra), heap with the TOC's checksum in front.
func (x *xarBuilder) build(extra string) []byte {
	return x.buildChecksum(`<checksum style="sha1"><offset>0</offset><size>20</size></checksum>`, extra)
}

func (x *xarBuilder) buildChecksum(checksum, extra string) []byte {
	toc := []byte(`<?xml version="1.0" encoding="UTF-8"?><xar><toc>` + checksum + extra + `</toc></xar>`)
	ctoc := zlibbed(toc)
	heap := bytes.Clone(x.heap.Bytes())
	s := sha1.Sum(ctoc) //nolint:gosec // the format's checksum
	copy(heap, s[:])
	return append(xarHeader(len(ctoc), len(toc)), append(ctoc, heap...)...)
}

func xarHeader(clen, ulen int) []byte {
	hdr := make([]byte, headerSize)
	binary.BigEndian.PutUint32(hdr, xarMagic)
	binary.BigEndian.PutUint16(hdr[4:], headerSize)
	binary.BigEndian.PutUint16(hdr[6:], 1)
	binary.BigEndian.PutUint64(hdr[8:], uint64(clen))  //nolint:gosec // a test length
	binary.BigEndian.PutUint64(hdr[16:], uint64(ulen)) //nolint:gosec // a test length
	binary.BigEndian.PutUint32(hdr[24:], 1)
	return hdr
}

// cpioEntryBytes is one odc entry with the given mode.
func cpioEntryBytes(name string, mode int64, data string) []byte {
	return fmt.Appendf(nil, "070707%06o%06o%06o%06o%06o%06o%06o%011o%06o%011o%s\x00%s",
		0, 0, mode, 0, 0, 1, 0, 0, len(name)+1, len(data), name, data)
}

func cpioOf(entries ...[]byte) []byte {
	return append(bytes.Join(entries, nil), cpioEntryBytes("TRAILER!!!", 0, "")...)
}

// agentEntries are the two agents testAgents names, as regular files.
func agentEntries() [][]byte {
	return [][]byte{
		cpioEntryBytes("./pulsix-agent-darwin-amd64", 0o100755, "intel agent bytes"),
		cpioEntryBytes("./pulsix-agent-darwin-arm64", 0o100755, "arm agent bytes"),
	}
}

// TestVerifyRefusesMalformedArchives: every way the archive, its table
// of contents or its Scripts entry can be malformed is refused with what
// is wrong, not read past or panicked on.
func TestVerifyRefusesMalformedArchives(t *testing.T) {
	plain := func(stored []byte) []byte {
		x := newXar()
		return x.build(scriptsFile(x.data(stored, "application/octet-stream", int64(len(stored)))))
	}
	good := pt.Gzip(cpioOf(agentEntries()...))
	if _, err := Verify(plain(good), testAgents, Policy{Team: team}); err != nil {
		t.Fatalf("the well-formed archive the cases break: %v", err)
	}
	tocOf := func(toc string) []byte {
		c := zlibbed([]byte(toc))
		return append(append(xarHeader(len(c), len(toc)), c...), make([]byte, 20)...)
	}
	many := make([][]byte, 0, maxEntries+1)
	for i := range maxEntries + 1 {
		many = append(many, cpioEntryBytes(fmt.Sprintf("./file-%d", i), 0o100644, "x"))
	}
	truncatedGzip := pt.Gzip(cpioOf(agentEntries()...))
	truncatedGzip = truncatedGzip[:len(truncatedGzip)-12]
	badNameSize := cpioEntryBytes("./postinstall", 0o100755, "#!/bin/sh\n")
	copy(badNameSize[59:65], "99999x")
	noNUL := cpioEntryBytes("./postinstall", 0o100755, "#!/bin/sh\n")
	noNUL[76+len("./postinstall")] = 'X'

	for name, tc := range map[string]struct {
		pkg  []byte
		want string
	}{
		"a table of contents that is not zlib": {
			append(xarHeader(16, 16), bytes.Repeat([]byte{0xff}, 40)...), "unreadable table of contents",
		},
		"a table of contents of another length": {
			func() []byte {
				c := zlibbed([]byte("<xar/>"))
				return append(append(xarHeader(len(c), 99), c...), make([]byte, 20)...)
			}(), "unreadable table of contents",
		},
		"a table of contents that is not XML": {tocOf("<xar><toc>"), "unreadable table of contents: "},
		"a checksum outside the heap":         {newXar().buildChecksum(`<checksum style="sha1"><offset>4096</offset><size>20</size></checksum>`, ""), "a range outside the archive"},
		"an empty checksum":                   {newXar().buildChecksum(`<checksum style="sha1"><offset>0</offset><size>0</size></checksum>`, ""), "a range outside the archive"},
		"an unsupported checksum":             {newXar().buildChecksum(`<checksum style="md5"><offset>0</offset><size>16</size></checksum>`, ""), `unsupported checksum "md5"`},
		"a file stored outside the heap":      {newXar().build(scriptsFile(`<data><length>10</length><offset>4096</offset><size>10</size></data>`)), "a range outside the archive"},
		"a file with an unsupported checksum": {
			newXar().build(scriptsFile(`<data><length>10</length><offset>0</offset><size>10</size><archived-checksum style="crc32">0</archived-checksum></data>`)),
			`unsupported checksum "crc32"`,
		},
		"two components": {
			func() []byte {
				x := newXar()
				d := x.data(good, "application/octet-stream", int64(len(good)))
				return x.build(scriptsFile(d) + scriptsFile(d))
			}(), "appears twice",
		},
		"Scripts a directory": {
			newXar().build(`<file><name>pulsix-agent-component.pkg</name><type>directory</type><file><name>Scripts</name><type>directory</type></file></file>`),
			"is not a file",
		},
		"a size beyond the limit": {
			func() []byte {
				x := newXar()
				return x.build(scriptsFile(x.data(good, "application/octet-stream", maxScripts+1)))
			}(), "is too large",
		},
		"a negative size": {
			func() []byte {
				x := newXar()
				return x.build(scriptsFile(x.data(good, "application/octet-stream", -1)))
			}(), "is too large",
		},
		"a zlib encoding over bytes that are not": {
			func() []byte {
				x := newXar()
				return x.build(scriptsFile(x.data(good, "application/x-gzip", int64(len(good)))))
			}(), "Scripts: zlib",
		},
		"a zlib encoding of another size": {
			func() []byte {
				x := newXar()
				return x.build(scriptsFile(x.data(zlibbed(good), "application/x-gzip", int64(len(good))+1)))
			}(), "does not decode",
		},
		"an unsupported encoding": {
			func() []byte {
				x := newXar()
				return x.build(scriptsFile(x.data(good, "application/x-bzip2", int64(len(good)))))
			}(), `unsupported encoding "application/x-bzip2"`,
		},
		"scripts cut short":         {plain(truncatedGzip), "the scripts do not decompress"},
		"too many scripts":          {plain(pt.Gzip(cpioOf(many...))), "too many entries in the scripts"},
		"a malformed cpio entry":    {plain(pt.Gzip(cpioOf(badNameSize))), "a malformed entry in the scripts"},
		"a cpio name without a NUL": {plain(pt.Gzip(cpioOf(noNUL))), "a malformed name in the scripts"},
		"an agent that is a symlink": {
			plain(pt.Gzip(cpioOf(append(agentEntries(), cpioEntryBytes("./pulsix-agent-linux-amd64", 0o120777, "pulsix-agent-darwin-arm64"))...))),
			"pulsix-agent-linux-amd64 in the scripts is not a regular file",
		},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Verify(tc.pkg, testAgents, Policy{Team: team})
			if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Verify = %v, want ErrInvalid with %q", err, tc.want)
			}
		})
	}
}

// TestVerifySkipsWhatIsNotAnAgent: directories, links and files below the
// Scripts' top level ride along unread unless they are named as agents.
func TestVerifySkipsWhatIsNotAnAgent(t *testing.T) {
	x := newXar()
	stored := pt.Gzip(cpioOf(append(agentEntries(),
		cpioEntryBytes("./lib", 0o40755, ""),
		cpioEntryBytes("./lib/helper", 0o100644, "helper"),
		cpioEntryBytes("./current", 0o120777, "lib"))...))
	pkg := x.build(scriptsFile(x.data(stored, "application/octet-stream", int64(len(stored)))))
	if signed, err := Verify(pkg, testAgents, Policy{Team: team}); err != nil || signed {
		t.Fatalf("Verify = %v, %v; want an unsigned package that passes", signed, err)
	}
}

// TestVerifyRefusesAMalformedSignatureEntry: a signature entry whose
// bytes lie outside the heap, or whose certificate is not base64.
func TestVerifyRefusesAMalformedSignatureEntry(t *testing.T) {
	good := pt.Gzip(cpioOf(agentEntries()...))
	for name, tc := range map[string]struct {
		signature, want string
	}{
		"signature outside the heap": {
			`<signature style="RSA"><offset>4096</offset><size>256</size><KeyInfo><X509Data><X509Certificate>AAAA</X509Certificate></X509Data></KeyInfo></signature>`,
			"a range outside the archive",
		},
		"certificate not base64": {
			`<signature style="RSA"><offset>0</offset><size>20</size><KeyInfo><X509Data><X509Certificate>!!not base64!!</X509Certificate></X509Data></KeyInfo></signature>`,
			"unreadable signing certificate",
		},
	} {
		t.Run(name, func(t *testing.T) {
			x := newXar()
			pkg := x.build(tc.signature + scriptsFile(x.data(good, "application/octet-stream", int64(len(good)))))
			_, err := Verify(pkg, testAgents, Policy{Team: team})
			if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Verify = %v, want ErrInvalid with %q", err, tc.want)
			}
		})
	}
}

// TestVerifyValidNowReadsThePolicyClock: ValidNow judges the chain at the
// policy's clock when one is given.
func TestVerifyValidNowReadsThePolicyClock(t *testing.T) {
	from := time.Now().Add(-48 * time.Hour)
	expired := pt.NewChainValid(t, team, "", "", from, from.Add(24*time.Hour))
	pkg := pt.Build(expired.Spec(scripts()))
	tr := trustOf(t, expired)
	then := func() time.Time { return from.Add(time.Hour) }
	if signed, err := Verify(pkg, testAgents, Policy{Team: team, Trust: tr, ValidNow: true, Now: then}); err != nil || !signed {
		t.Fatalf("valid at the policy's clock = %v, %v", signed, err)
	}
	later := func() time.Time { return from.Add(25 * time.Hour) }
	if _, err := Verify(pkg, testAgents, Policy{Team: team, Trust: tr, ValidNow: true, Now: later}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expired at the policy's clock = %v, want ErrInvalid", err)
	}
}
