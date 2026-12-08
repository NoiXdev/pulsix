package machosig

import (
	"bytes"
	"crypto/sha1" //nolint:gosec // the fixture writes a SHA-1 code directory, which the package accepts
	"encoding/binary"
	"errors"
	"testing"
)

// loadCommand is one load command of a fixture, by offset, type and size.
type loadCommand struct {
	off, cmd, size int
}

func loadCommands(t *testing.T, b []byte) []loadCommand {
	t.Helper()
	le := binary.LittleEndian
	var out []loadCommand
	off := headerSize
	for range le.Uint32(b[16:]) {
		c := loadCommand{off: off, cmd: int(le.Uint32(b[off:])), size: int(le.Uint32(b[off+4:]))}
		out = append(out, c)
		off += c.size
	}
	return out
}

// findCommand is the offset of the first load command of type cmd.
func findCommand(t *testing.T, b []byte, cmd int) int {
	t.Helper()
	for _, c := range loadCommands(t, b) {
		if c.cmd == cmd {
			return c.off
		}
	}
	t.Fatalf("no load command %#x in the fixture", cmd)
	return 0
}

// TestVerifyRefusesMalformedLoadCommands breaks the signed file's header
// and load commands one way at a time; each is refused as not a Mach-O
// file before any byte is compared.
func TestVerifyRefusesMalformedLoadCommands(t *testing.T) {
	const lcDataInCode = 0x29
	le := binary.LittleEndian
	unsigned := fixture(t, "hello-arm64")
	for name, tc := range map[string]struct {
		mutate func(b []byte)
		want   string
	}{
		"one command more than the commands' size holds": {
			func(b []byte) { le.PutUint32(b[16:], le.Uint32(b[16:])+1) }, "load command 15 out of bounds",
		},
		"one command fewer than the commands' size holds": {
			func(b []byte) { le.PutUint32(b[16:], le.Uint32(b[16:])-1) }, "load commands do not fill sizeofcmds",
		},
		"a command shorter than its own header": {
			func(b []byte) { le.PutUint32(b[headerSize+4:], 4) }, "load command 0 has a bad size",
		},
		"a command running past the commands": {
			func(b []byte) { le.PutUint32(b[headerSize+4:], 1<<20) }, "load command 0 has a bad size",
		},
		"a code signature command of the wrong size": {
			func(b []byte) { le.PutUint32(b[headerSize:], lcCodeSignature) }, "malformed LC_CODE_SIGNATURE",
		},
		"two code signature commands": {
			func(b []byte) { le.PutUint32(b[findCommand(t, b, lcDataInCode):], lcCodeSignature) }, "malformed LC_CODE_SIGNATURE",
		},
		"the code signature command before the last": {
			func(b []byte) {
				data, sig := findCommand(t, b, lcDataInCode), findCommand(t, b, lcCodeSignature)
				le.PutUint32(b[data:], lcCodeSignature)
				le.PutUint32(b[sig:], lcDataInCode)
			},
			"LC_CODE_SIGNATURE is not the last load command",
		},
		"no __LINKEDIT segment": {
			func(b []byte) {
				for _, c := range loadCommands(t, b) {
					if c.cmd == lcSegment64 && string(bytes.TrimRight(b[c.off+8:c.off+24], "\x00")) == "__LINKEDIT" {
						copy(b[c.off+8:], "__LINKEDIX")
					}
				}
			},
			"no __LINKEDIT segment",
		},
	} {
		t.Run(name, func(t *testing.T) {
			signed := bytes.Clone(fixture(t, "hello-arm64.signed"))
			tc.mutate(signed)
			err := Verify(signed, unsigned, Options{AllowAdhoc: true})
			if !errors.Is(err, ErrNotMachO) || !bytes.Contains([]byte(err.Error()), []byte(tc.want)) {
				t.Fatalf("got %v, want ErrNotMachO with %q", err, tc.want)
			}
		})
	}
}

// TestVerifyRefusesAMalformedSignatureBlob breaks the signature blob of
// a developer-ID shaped signature one field at a time. The code itself
// is untouched, so each failure is the signature's.
func TestVerifyRefusesAMalformedSignatureBlob(t *testing.T) {
	be := binary.BigEndian
	unsigned := fixture(t, "hello-arm64")
	base := resign(t, fixture(t, "hello-arm64.signed"), csFlagRuntime, "TEAM123456", []byte("cms"))
	l, err := parse(base)
	if err != nil {
		t.Fatal(err)
	}
	sig := l.sigOff
	// The code directory is the first blob the index lists.
	cd := func(b []byte) int { return sig + int(be.Uint32(b[sig+16:])) }
	for name, tc := range map[string]struct {
		mutate func(b []byte)
		want   string
	}{
		"another magic":                  {func(b []byte) { b[sig] ^= 0xff }, "no embedded signature super blob"},
		"more index entries than fit":    {func(b []byte) { be.PutUint32(b[sig+8:], 1<<20) }, "super blob index out of bounds"},
		"a blob offset inside the index": {func(b []byte) { be.PutUint32(b[sig+16:], 4) }, "blob 0 out of bounds"},
		"a blob offset past the end":     {func(b []byte) { be.PutUint32(b[sig+16:], 1<<24) }, "blob 0 out of bounds"},
		"a blob shorter than its header": {func(b []byte) { be.PutUint32(b[cd(b)+4:], 4) }, "blob 0 has a bad length"},
		"a blob longer than the rest":    {func(b []byte) { be.PutUint32(b[cd(b)+4:], 1<<24) }, "blob 0 has a bad length"},
		"a code directory of another magic": {
			func(b []byte) { b[cd(b)+3] ^= 0xff }, "malformed code directory",
		},
		"a page size of 2^31": {func(b []byte) { b[cd(b)+39] = 31 }, "page size 2^31"},
		"more page hashes than the directory holds": {
			func(b []byte) { be.PutUint32(b[cd(b)+28:], 1<<20) }, "code hashes out of bounds",
		},
		"a code limit short of the code": {
			func(b []byte) { be.PutUint32(b[cd(b)+32:], be.Uint32(b[cd(b)+32:])-1) }, "code limit",
		},
		"one page hash missing": {
			func(b []byte) { be.PutUint32(b[cd(b)+28:], be.Uint32(b[cd(b)+28:])-1) }, "page hashes for",
		},
		"the whole file as one page": {func(b []byte) { b[cd(b)+39] = 0 }, "page hashes for 1 pages"},
		"an unknown hash type":       {func(b []byte) { b[cd(b)+37] = 9 }, "hash type 9 with size 32"},
		"a SHA-1 type with SHA-256 sized hashes": {
			func(b []byte) { b[cd(b)+37] = csHashTypeSHA1 }, "hash type 1 with size 32",
		},
	} {
		t.Run(name, func(t *testing.T) {
			signed := bytes.Clone(base)
			tc.mutate(signed)
			err := Verify(signed, unsigned, Options{TeamID: "TEAM123456"})
			if !errors.Is(err, ErrBadSignature) || !bytes.Contains([]byte(err.Error()), []byte(tc.want)) {
				t.Fatalf("got %v, want ErrBadSignature with %q", err, tc.want)
			}
		})
	}
	if err := Verify(base, unsigned, Options{TeamID: "TEAM123456"}); err != nil {
		t.Fatalf("the unbroken signature: %v", err)
	}
}

// TestVerifyAcceptsASHA1CodeDirectory: older signatures hash with SHA-1;
// the pages are checked the same way, and a changed hash is still caught.
func TestVerifyAcceptsASHA1CodeDirectory(t *testing.T) {
	base, unsigned := fixture(t, "hello-arm64.signed"), fixture(t, "hello-arm64")
	signed := craft(t, base, sigSpec{cds: []cdSpec{{slot: csSlotCodeDirectory, flags: csFlagRuntime, team: "TEAM123456"}}, cms: []byte("cms")})
	l, err := parse(signed)
	if err != nil {
		t.Fatal(err)
	}
	// Rewrite the code directory's hashes as SHA-1 in place: the slots
	// are SHA-256 sized, so the directory keeps its size and offsets.
	be := binary.BigEndian
	cd := l.sigOff + int(be.Uint32(signed[l.sigOff+16:]))
	hashOff, nCode := int(be.Uint32(signed[cd+16:])), int(be.Uint32(signed[cd+28:]))
	page := 1 << signed[cd+39]
	code := signed[:l.sigOff]
	signed[cd+36], signed[cd+37] = sha1.Size, csHashTypeSHA1
	for i := range nCode {
		sum := sha1.Sum(code[i*page : min((i+1)*page, len(code))]) //nolint:gosec // see the import
		copy(signed[cd+hashOff+i*sha1.Size:], sum[:])
	}
	if err := Verify(signed, unsigned, Options{TeamID: "TEAM123456"}); err != nil {
		t.Fatalf("Verify: %v", err)
	}
	signed[cd+hashOff] ^= 0xff
	if err := Verify(signed, unsigned, Options{TeamID: "TEAM123456"}); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("a changed SHA-1 page hash: got %v, want ErrBadSignature", err)
	}
}

func TestFirstDifference(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		want int
	}{
		{"abc", "abd", 2},
		{"abc", "abc", 3},
		{"ab", "abc", 2},
		{"", "x", 0},
	} {
		if got := firstDifference([]byte(tc.a), []byte(tc.b)); got != tc.want {
			t.Errorf("firstDifference(%q, %q) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}
}
