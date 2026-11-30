package machosig

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

// The fixtures are real Mach-O files and real signatures. hello-<arch> is
// `int main(void){return 0;}` built with
//
//	cc -Os -arch <arm64|x86_64> -mmacosx-version-min=11.0 -o hello m.c && strip hello
//
// which leaves arm64 linker-signed (ad-hoc, like a Go darwin/arm64 build)
// and amd64 unsigned (like a Go darwin/amd64 build). The .signed copies
// went through `codesign --force --options runtime --sign -`, the
// .signed-noruntime copies through `codesign --force --sign -`: the same
// rewrite a Developer ID signature does, with an ad-hoc identity.
// TestVerifyRealCodesignOnGoBuilds repeats this on Go builds on a Mac.

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

var arches = []string{"arm64", "amd64"}

func TestVerifyAcceptsAdhocSignaturesOfTheSameBuild(t *testing.T) {
	for _, arch := range arches {
		t.Run(arch, func(t *testing.T) {
			err := Verify(fixture(t, "hello-"+arch+".signed"), fixture(t, "hello-"+arch), Options{AllowAdhoc: true})
			if err != nil {
				t.Fatalf("Verify: %v", err)
			}
		})
	}
}

func TestVerifyRefusesAdhocUnderTheReleasePolicy(t *testing.T) {
	for _, arch := range arches {
		err := Verify(fixture(t, "hello-"+arch+".signed"), fixture(t, "hello-"+arch), Options{})
		if !errors.Is(err, ErrPolicy) {
			t.Errorf("%s: got %v, want ErrPolicy", arch, err)
		}
	}
}

func TestVerifyRefusesASignatureWithoutHardenedRuntime(t *testing.T) {
	for _, arch := range arches {
		err := Verify(fixture(t, "hello-"+arch+".signed-noruntime"), fixture(t, "hello-"+arch), Options{AllowAdhoc: true})
		if !errors.Is(err, ErrPolicy) {
			t.Errorf("%s: got %v, want ErrPolicy", arch, err)
		}
	}
}

func TestVerifyRefusesAnUnsignedFile(t *testing.T) {
	// amd64 carries no signature at all; the arm64 linker signature is
	// ad-hoc without the runtime flag.
	if err := Verify(fixture(t, "hello-amd64"), fixture(t, "hello-amd64"), Options{AllowAdhoc: true}); !errors.Is(err, ErrNotSigned) {
		t.Errorf("amd64: got %v, want ErrNotSigned", err)
	}
	if err := Verify(fixture(t, "hello-arm64"), fixture(t, "hello-arm64"), Options{AllowAdhoc: true}); !errors.Is(err, ErrPolicy) {
		t.Errorf("arm64: got %v, want ErrPolicy", err)
	}
}

func TestVerifyRefusesOtherCode(t *testing.T) {
	for _, arch := range arches {
		t.Run(arch, func(t *testing.T) {
			signed, unsigned := fixture(t, "hello-"+arch+".signed"), fixture(t, "hello-"+arch)
			// A byte in the code, in either file.
			at := len(unsigned) / 2
			if l, err := parse(unsigned); err == nil && l.sigCmdOff >= 0 {
				at = l.sigOff / 2
			}
			s := bytes.Clone(signed)
			s[at] ^= 0xff
			if err := Verify(s, unsigned, Options{AllowAdhoc: true}); !errors.Is(err, ErrContentDiffers) {
				t.Errorf("changed signed file: got %v, want ErrContentDiffers", err)
			}
			u := bytes.Clone(unsigned)
			u[at] ^= 0xff
			if err := Verify(signed, u, Options{AllowAdhoc: true}); !errors.Is(err, ErrContentDiffers) {
				t.Errorf("changed build: got %v, want ErrContentDiffers", err)
			}
		})
	}
	// The other architecture's build.
	if err := Verify(fixture(t, "hello-arm64.signed"), fixture(t, "hello-amd64"), Options{AllowAdhoc: true}); !errors.Is(err, ErrContentDiffers) {
		t.Errorf("other arch: got %v, want ErrContentDiffers", err)
	}
}

func TestVerifyRefusesAStaleCodeDirectory(t *testing.T) {
	// The same change in both files: the code still matches the build,
	// but no longer what the signature hashed.
	signed, unsigned := fixture(t, "hello-amd64.signed"), fixture(t, "hello-amd64")
	s, u := bytes.Clone(signed), bytes.Clone(unsigned)
	s[len(u)/2] ^= 0xff
	u[len(u)/2] ^= 0xff
	if err := Verify(s, u, Options{AllowAdhoc: true}); !errors.Is(err, ErrBadSignature) {
		t.Errorf("got %v, want ErrBadSignature", err)
	}
}

func TestVerifyRefusesBytesAfterTheSignature(t *testing.T) {
	signed := append(fixture(t, "hello-arm64.signed"), "extra code"...)
	if err := Verify(signed, fixture(t, "hello-arm64"), Options{AllowAdhoc: true}); !errors.Is(err, ErrNotMachO) {
		t.Errorf("got %v, want ErrNotMachO", err)
	}
}

func TestVerifyRefusesBytesAfterTheSignatureInsideLinkedit(t *testing.T) {
	// Grown __LINKEDIT that still ends the file: the blob no longer does.
	signed := append(fixture(t, "hello-arm64.signed"), "extra code"...)
	l, err := parse(fixture(t, "hello-arm64.signed"))
	if err != nil {
		t.Fatal(err)
	}
	le := binary.LittleEndian
	le.PutUint64(signed[l.linkeditOff+48:], le.Uint64(signed[l.linkeditOff+48:])+10)
	if err := Verify(signed, fixture(t, "hello-arm64"), Options{AllowAdhoc: true}); !errors.Is(err, ErrNotMachO) {
		t.Errorf("got %v, want ErrNotMachO", err)
	}
}

func TestVerifyPaddingBeforeTheSignature(t *testing.T) {
	base, unsigned := fixture(t, "hello-amd64.signed"), fixture(t, "hello-amd64")
	zeros := resignPadded(t, base, make([]byte, 8), csFlagRuntime, "TEAM123456", []byte("cms"))
	if err := Verify(zeros, unsigned, Options{TeamID: "TEAM123456"}); err != nil {
		t.Errorf("zero padding: %v", err)
	}
	junk := resignPadded(t, base, []byte("8 bytes!"), csFlagRuntime, "TEAM123456", []byte("cms"))
	if err := Verify(junk, unsigned, Options{TeamID: "TEAM123456"}); !errors.Is(err, ErrContentDiffers) {
		t.Errorf("junk padding: got %v, want ErrContentDiffers", err)
	}
	long := resignPadded(t, base, make([]byte, 32), csFlagRuntime, "TEAM123456", []byte("cms"))
	if err := Verify(long, unsigned, Options{TeamID: "TEAM123456"}); !errors.Is(err, ErrContentDiffers) {
		t.Errorf("padding beyond alignment: got %v, want ErrContentDiffers", err)
	}
}

func TestVerifyRefusesGarbage(t *testing.T) {
	for name, b := range map[string][]byte{
		"empty":      nil,
		"text":       []byte("#!/bin/sh\necho hi\n"),
		"header":     fixture(t, "hello-arm64.signed")[:headerSize],
		"truncated":  fixture(t, "hello-arm64.signed")[:1000],
		"big endian": append([]byte{0xfe, 0xed, 0xfa, 0xcf}, make([]byte, 64)...),
	} {
		if err := Verify(b, fixture(t, "hello-arm64"), Options{AllowAdhoc: true}); !errors.Is(err, ErrNotMachO) {
			t.Errorf("%s: got %v, want ErrNotMachO", name, err)
		}
	}
	if err := Verify(fixture(t, "hello-arm64.signed"), []byte("nope"), Options{AllowAdhoc: true}); !errors.Is(err, ErrNotMachO) {
		t.Errorf("garbage build: got %v, want ErrNotMachO", err)
	}
}

// resign replaces the signature blob of a signed fixture with one built
// here: a SHA-256 code directory over the file's code with the given
// flags and team, and, when cms is not nil, a CMS blob wrapper holding
// it. It stands in for a Developer ID signature, whose structure is the
// same; its CMS content is never verified by this package.
func resign(t *testing.T, signed []byte, flags uint32, team string, cms []byte) []byte {
	t.Helper()
	return resignPadded(t, signed, nil, flags, team, cms)
}

// resignPadded is resign with pad inserted between the code and the
// signature blob, where codesign aligns the blob with zeros.
func resignPadded(t *testing.T, signed, pad []byte, flags uint32, team string, cms []byte) []byte {
	t.Helper()
	return craft(t, signed, sigSpec{pad: pad, cds: []cdSpec{{slot: csSlotCodeDirectory, flags: flags, team: team}}, cms: cms})
}

// cdSpec describes one code directory craft writes.
type cdSpec struct {
	slot        uint32
	flags       uint32
	team        string
	codeLimit64 uint64
}

// sigEntry is a blob at a slot; aliasOf >= 0 makes it an index entry
// pointing at the blob of an earlier entry instead.
type sigEntry struct {
	slot    uint32
	blob    []byte
	aliasOf int
}

// sigSpec describes a whole crafted signature.
type sigSpec struct {
	pad   []byte
	cds   []cdSpec
	extra []sigEntry // after the code directories, before the CMS blob
	cms   []byte     // nil: none
	// vmsize, when set, computes __LINKEDIT's vmsize from its filesize;
	// otherwise it is rounded up to 16 KiB as codesign does.
	vmsize func(filesize uint64) uint64
}

// craft replaces the signature of a signed fixture with one built from
// spec, keeping the code and fixing up the header the way codesign does.
func craft(t *testing.T, signed []byte, spec sigSpec) []byte {
	t.Helper()
	l, err := parse(signed)
	if err != nil {
		t.Fatal(err)
	}
	vmsize := spec.vmsize
	if vmsize == nil {
		vmsize = func(n uint64) uint64 { return (n + 16383) &^ 16383 }
	}
	// The blob's size does not depend on the hash values, so the header
	// (LC_CODE_SIGNATURE size, __LINKEDIT sizes, all inside the hashed
	// code) is fixed first and the hashes are taken over the result.
	code := append(bytes.Clone(signed[:l.sigOff]), spec.pad...)
	blob := signatureBlob(code, spec)
	le := binary.LittleEndian
	le.PutUint32(code[l.sigCmdOff+8:], uint32(len(code)))
	le.PutUint32(code[l.sigCmdOff+12:], uint32(len(blob)))
	fileoff := le.Uint64(code[l.linkeditOff+40:])
	end := uint64(len(code)+len(blob)) - fileoff
	le.PutUint64(code[l.linkeditOff+48:], end)
	le.PutUint64(code[l.linkeditOff+32:], vmsize(end))
	return append(code, signatureBlob(code, spec)...)
}

func codeDirectoryBlob(code []byte, spec cdSpec) []byte {
	const pageShift = 12
	page := 1 << pageShift
	nCode := (len(code) + page - 1) / page

	ident := []byte("dev.noix.test\x00")
	teamBytes := append([]byte(spec.team), 0)
	const cdHeader = 88 // version 0x20400 layout
	identOff := cdHeader
	teamOff := identOff + len(ident)
	hashOff := teamOff + len(teamBytes)
	cd := make([]byte, hashOff+nCode*sha256.Size)
	be := binary.BigEndian
	be.PutUint32(cd[0:], csMagicCodeDirectory)
	be.PutUint32(cd[4:], uint32(len(cd)))
	be.PutUint32(cd[8:], 0x20400)
	be.PutUint32(cd[12:], spec.flags)
	be.PutUint32(cd[16:], uint32(hashOff))
	be.PutUint32(cd[20:], uint32(identOff))
	be.PutUint32(cd[28:], uint32(nCode))
	be.PutUint32(cd[32:], uint32(len(code)))
	cd[36], cd[37], cd[39] = sha256.Size, csHashTypeSHA256, pageShift
	if spec.team != "" {
		be.PutUint32(cd[48:], uint32(teamOff))
	}
	be.PutUint64(cd[56:], spec.codeLimit64)
	copy(cd[identOff:], ident)
	copy(cd[teamOff:], teamBytes)
	for i := range nCode {
		sum := sha256.Sum256(code[i*page : min((i+1)*page, len(code))])
		copy(cd[hashOff+i*sha256.Size:], sum[:])
	}
	return cd
}

func signatureBlob(code []byte, spec sigSpec) []byte {
	be := binary.BigEndian
	var entries []sigEntry
	for _, c := range spec.cds {
		entries = append(entries, sigEntry{slot: c.slot, blob: codeDirectoryBlob(code, c), aliasOf: -1})
	}
	entries = append(entries, spec.extra...)
	if spec.cms != nil {
		w := make([]byte, 8+len(spec.cms))
		be.PutUint32(w[0:], csMagicBlobWrapper)
		be.PutUint32(w[4:], uint32(len(w)))
		copy(w[8:], spec.cms)
		entries = append(entries, sigEntry{slot: csSlotSignature, blob: w, aliasOf: -1})
	}
	sb := make([]byte, 12+8*len(entries))
	be.PutUint32(sb[0:], csMagicEmbeddedSignature)
	be.PutUint32(sb[8:], uint32(len(entries)))
	offsets := make([]int, len(entries))
	for i, e := range entries {
		be.PutUint32(sb[12+8*i:], e.slot)
		if e.aliasOf >= 0 {
			offsets[i] = offsets[e.aliasOf]
		} else {
			offsets[i] = len(sb)
			sb = append(sb, e.blob...)
		}
		be.PutUint32(sb[16+8*i:], uint32(offsets[i]))
	}
	be.PutUint32(sb[4:], uint32(len(sb)))
	return sb
}

// entitlementsBlob is a blob with the given magic and a property list.
func entitlementsBlob(magic uint32) []byte {
	body := []byte("<plist><dict><key>com.apple.security.get-task-allow</key><true/></dict></plist>")
	b := make([]byte, 8+len(body))
	binary.BigEndian.PutUint32(b[0:], magic)
	binary.BigEndian.PutUint32(b[4:], uint32(len(b)))
	copy(b[8:], body)
	return b
}

func TestVerifySignatureIndexRules(t *testing.T) {
	base, unsigned := fixture(t, "hello-arm64.signed"), fixture(t, "hello-arm64")
	opts := Options{TeamID: "TEAM123456"}
	devID := cdSpec{slot: csSlotCodeDirectory, flags: csFlagRuntime, team: "TEAM123456"}
	adhoc := cdSpec{slot: csSlotCodeDirectory, flags: csFlagRuntime | csFlagAdhoc}
	alt := func(c cdSpec) cdSpec { c.slot = csSlotAlternateFirst; return c }
	cms := []byte("cms")
	for name, tc := range map[string]struct {
		spec sigSpec
		want error
	}{
		"developer ID with an alternate": {sigSpec{cds: []cdSpec{devID, alt(devID)}, cms: cms}, nil},
		"duplicate slot 0, ad-hoc first then developer ID": {
			sigSpec{cds: []cdSpec{adhoc, devID}, cms: cms}, ErrBadSignature,
		},
		"duplicate slot 0, both developer ID": {sigSpec{cds: []cdSpec{devID, devID}, cms: cms}, ErrBadSignature},
		"duplicate CMS slot": {
			sigSpec{cds: []cdSpec{devID}, extra: []sigEntry{{slot: csSlotSignature, blob: []byte{0xfa, 0xde, 0x0b, 0x01, 0, 0, 0, 9, 'x'}, aliasOf: -1}}, cms: cms},
			ErrBadSignature,
		},
		"two slots share one code directory": {
			sigSpec{cds: []cdSpec{devID}, extra: []sigEntry{{slot: csSlotAlternateFirst, aliasOf: 0}}, cms: cms},
			ErrBadSignature,
		},
		"alternate is ad-hoc":       {sigSpec{cds: []cdSpec{devID, alt(adhoc)}, cms: cms}, ErrPolicy},
		"alternate has other team":  {sigSpec{cds: []cdSpec{devID, alt(cdSpec{flags: csFlagRuntime, team: "OTHERTEAM1"})}, cms: cms}, ErrPolicy},
		"alternate without runtime": {sigSpec{cds: []cdSpec{devID, alt(cdSpec{team: "TEAM123456"})}, cms: cms}, ErrPolicy},
		"alternate linker-signed": {
			sigSpec{cds: []cdSpec{devID, alt(cdSpec{flags: csFlagRuntime | csFlagLinkerSigned, team: "TEAM123456"})}, cms: cms},
			ErrPolicy,
		},
		"only an alternate": {sigSpec{cds: []cdSpec{alt(devID)}, cms: cms}, ErrBadSignature},
		"entitlements": {
			sigSpec{cds: []cdSpec{devID}, extra: []sigEntry{{slot: 5, blob: entitlementsBlob(0xfade7171), aliasOf: -1}}, cms: cms},
			ErrPolicy,
		},
		"DER entitlements": {
			sigSpec{cds: []cdSpec{devID}, extra: []sigEntry{{slot: 7, blob: entitlementsBlob(0xfade7172), aliasOf: -1}}, cms: cms},
			ErrPolicy,
		},
		"codeLimit64 set": {
			sigSpec{cds: []cdSpec{{slot: csSlotCodeDirectory, flags: csFlagRuntime, team: "TEAM123456", codeLimit64: 1 << 32}}, cms: cms},
			ErrBadSignature,
		},
		"vmsize equals filesize": {
			sigSpec{cds: []cdSpec{devID}, cms: cms, vmsize: func(n uint64) uint64 { return n }},
			ErrNotMachO,
		},
		"vmsize rounded to 4 KiB on arm64": {
			sigSpec{cds: []cdSpec{devID}, cms: cms, vmsize: func(n uint64) uint64 { return (n + 4095) &^ 4095 }},
			ErrNotMachO,
		},
		"vmsize a page too large": {
			sigSpec{cds: []cdSpec{devID}, cms: cms, vmsize: func(n uint64) uint64 { return (n+16383)&^16383 + 16384 }},
			ErrNotMachO,
		},
	} {
		t.Run(name, func(t *testing.T) {
			err := Verify(craft(t, base, tc.spec), unsigned, opts)
			if tc.want == nil {
				if err != nil {
					t.Fatalf("Verify: %v", err)
				}
				return
			}
			if !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
		})
	}
}

func TestVerifyLinkeditVMSizeOnIntel(t *testing.T) {
	// x86_64 pages are 4 KiB; codesign rounds to 16 KiB. Both are accepted.
	base, unsigned := fixture(t, "hello-amd64.signed"), fixture(t, "hello-amd64")
	devID := []cdSpec{{slot: csSlotCodeDirectory, flags: csFlagRuntime, team: "TEAM123456"}}
	for name, round := range map[string]uint64{"4 KiB": 4096, "16 KiB": 16384} {
		signed := craft(t, base, sigSpec{cds: devID, cms: []byte("cms"), vmsize: func(n uint64) uint64 { return (n + round - 1) / round * round }})
		if err := Verify(signed, unsigned, Options{TeamID: "TEAM123456"}); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	odd := craft(t, base, sigSpec{cds: devID, cms: []byte("cms"), vmsize: func(n uint64) uint64 { return n + 1 }})
	if err := Verify(odd, unsigned, Options{TeamID: "TEAM123456"}); !errors.Is(err, ErrNotMachO) {
		t.Errorf("unrounded: got %v, want ErrNotMachO", err)
	}
}

// TestVerifyHashesEachCodeDirectoryOnce bounds the work: an index of
// many entries pointing at one code directory is refused, not hashed
// over and over.
func TestVerifyHashesEachCodeDirectoryOnce(t *testing.T) {
	base, unsigned := fixture(t, "hello-arm64.signed"), fixture(t, "hello-arm64")
	devID := cdSpec{slot: csSlotCodeDirectory, flags: csFlagRuntime, team: "TEAM123456"}
	var extra []sigEntry
	for i := range 5000 {
		extra = append(extra, sigEntry{slot: csSlotAlternateFirst + uint32(i%5), aliasOf: 0})
	}
	signed := craft(t, base, sigSpec{cds: []cdSpec{devID}, extra: extra, cms: []byte("cms")})
	if err := Verify(signed, unsigned, Options{TeamID: "TEAM123456"}); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("got %v, want ErrBadSignature", err)
	}
}

func TestVerifyAcceptsADeveloperIDShapedSignature(t *testing.T) {
	for _, arch := range arches {
		signed := resign(t, fixture(t, "hello-"+arch+".signed"), csFlagRuntime, "TEAM123456", []byte("cms"))
		if err := Verify(signed, fixture(t, "hello-"+arch), Options{TeamID: "TEAM123456"}); err != nil {
			t.Errorf("%s: %v", arch, err)
		}
	}
}

func TestVerifyReleasePolicy(t *testing.T) {
	base := fixture(t, "hello-arm64.signed")
	unsigned := fixture(t, "hello-arm64")
	for name, tc := range map[string]struct {
		signed []byte
		opts   Options
	}{
		"other team":     {resign(t, base, csFlagRuntime, "OTHERTEAM1", []byte("cms")), Options{TeamID: "TEAM123456"}},
		"no team":        {resign(t, base, csFlagRuntime, "", []byte("cms")), Options{TeamID: "TEAM123456"}},
		"no CMS":         {resign(t, base, csFlagRuntime, "TEAM123456", nil), Options{TeamID: "TEAM123456"}},
		"empty CMS":      {resign(t, base, csFlagRuntime, "TEAM123456", []byte{}), Options{TeamID: "TEAM123456"}},
		"linker-signed":  {resign(t, base, csFlagRuntime|csFlagLinkerSigned, "TEAM123456", []byte("cms")), Options{TeamID: "TEAM123456"}},
		"no runtime":     {resign(t, base, 0, "TEAM123456", []byte("cms")), Options{TeamID: "TEAM123456"}},
		"adhoc and team": {resign(t, base, csFlagRuntime|csFlagAdhoc, "TEAM123456", []byte("cms")), Options{TeamID: "TEAM123456"}},
	} {
		if err := Verify(tc.signed, unsigned, tc.opts); !errors.Is(err, ErrPolicy) {
			t.Errorf("%s: got %v, want ErrPolicy", name, err)
		}
	}
}

func TestVerifyChecksEveryPageHash(t *testing.T) {
	signed := resign(t, fixture(t, "hello-arm64.signed"), csFlagRuntime, "TEAM123456", []byte("cms"))
	l, err := parse(signed)
	if err != nil {
		t.Fatal(err)
	}
	// The last byte of the last page hash.
	cdOff := l.sigOff + int(binary.BigEndian.Uint32(signed[l.sigOff+16:]))
	cdLen := int(binary.BigEndian.Uint32(signed[cdOff+4:]))
	signed[cdOff+cdLen-1] ^= 0xff
	if err := Verify(signed, fixture(t, "hello-arm64"), Options{TeamID: "TEAM123456"}); !errors.Is(err, ErrBadSignature) {
		t.Errorf("got %v, want ErrBadSignature", err)
	}
}

// TestVerifyRealCodesignOnGoBuilds signs real Go builds of both darwin
// architectures with the real codesign (ad-hoc, hardened runtime) and
// verifies them against the unsigned builds: the layout the Go linker
// writes, which the C fixtures only resemble. It runs on a Mac (the
// agent-macos CI job) and skips elsewhere.
func TestVerifyRealCodesignOnGoBuilds(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("codesign exists only on macOS")
	}
	if _, err := exec.LookPath("codesign"); err != nil {
		t.Skip("no codesign")
	}
	dir := t.TempDir()
	src := filepath.Join(dir, "src")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"go.mod":  "module hello\n\ngo 1.21\n",
		"main.go": "package main\n\nimport \"fmt\"\n\nfunc main() { fmt.Println(\"hello\") }\n",
	} {
		if err := os.WriteFile(filepath.Join(src, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, arch := range arches {
		t.Run(arch, func(t *testing.T) {
			unsignedPath := filepath.Join(dir, "hello-"+arch)
			build := exec.Command("go", "build", "-trimpath", "-ldflags=-s -w", "-o", unsignedPath, ".")
			build.Dir = src
			build.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS=darwin", "GOARCH="+arch, "GOFLAGS=-buildvcs=false")
			if out, err := build.CombinedOutput(); err != nil {
				t.Fatalf("go build: %v\n%s", err, out)
			}
			unsigned, err := os.ReadFile(unsignedPath)
			if err != nil {
				t.Fatal(err)
			}
			signedPath := unsignedPath + ".signed"
			if err := os.WriteFile(signedPath, unsigned, 0o755); err != nil {
				t.Fatal(err)
			}
			sign := exec.Command("codesign", "--force", "--options", "runtime", "--sign", "-", signedPath)
			if out, err := sign.CombinedOutput(); err != nil {
				t.Fatalf("codesign: %v\n%s", err, out)
			}
			signed, err := os.ReadFile(signedPath)
			if err != nil {
				t.Fatal(err)
			}
			if bytes.Equal(signed, unsigned) {
				t.Fatal("codesign changed nothing")
			}
			if err := Verify(signed, unsigned, Options{AllowAdhoc: true}); err != nil {
				t.Fatalf("Verify: %v", err)
			}
		})
	}
}
