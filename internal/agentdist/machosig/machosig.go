// Package machosig proves that a signed macOS binary is a given unsigned
// build plus an embedded code signature, and nothing else.
//
// The release signs the darwin agents on a macOS runner and hands the
// signed files to the manager image build, which runs on Linux (backlog
// 3.48). Before the image embeds such a file, Verify checks it against
// the image's own unsigned build of the same source:
//
//   - the signed file is a thin 64-bit Mach-O with an LC_CODE_SIGNATURE,
//     its last load command, whose blob ends the file and __LINKEDIT,
//     and __LINKEDIT maps its file size rounded up to whole pages;
//   - with the signature removed (the LC_CODE_SIGNATURE command, the
//     signature blob, the alignment padding before it, and the __LINKEDIT
//     sizes that account for it) the file is byte for byte the unsigned
//     build with its own signature, if any, removed the same way (the Go
//     linker ad-hoc signs darwin/arm64 binaries);
//   - the signature index lists every slot once, no two slots share a
//     code directory, slot 0 holds one, and no entitlements are present;
//   - every code directory, slot 0 and the alternates alike, hashes
//     exactly those bytes page by page (SHA-256 or SHA-1, no 64-bit code
//     limit) and has the hardened runtime flag;
//   - unless ad-hoc signatures are allowed (tests only), every code
//     directory is neither ad-hoc nor linker-made and names the expected
//     team, and the signature carries a CMS signature blob.
//
// It does not verify the CMS signature or the certificate chain: that is
// what Gatekeeper and Apple's notary service do. What it proves is that
// the code directory a Developer ID signature covers describes exactly
// the bytes this build produced, so no other code can ride along.
package machosig

import (
	"bytes"
	"crypto/sha1" //nolint:gosec // SHA-1 code directories exist; they are checked, not trusted alone
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"hash"
)

// Sentinel errors, wrapped with detail.
var (
	ErrNotMachO       = errors.New("not a thin 64-bit Mach-O file")
	ErrNotSigned      = errors.New("no embedded code signature")
	ErrContentDiffers = errors.New("signed file is not the unsigned build plus a signature")
	ErrBadSignature   = errors.New("code signature does not cover the file")
	ErrPolicy         = errors.New("code signature does not meet the release policy")
)

// Options select the policy beyond the structural checks.
type Options struct {
	// TeamID, when not empty, must be the signature's team identifier.
	TeamID string
	// AllowAdhoc accepts ad-hoc signatures without a CMS blob or team.
	// Only test fixtures need it: a release signature never is ad-hoc.
	AllowAdhoc bool
}

const (
	machoMagic64      = 0xfeedfacf
	cpuTypeX86_64     = 0x01000007
	headerSize        = 32
	lcSegment64       = 0x19
	lcCodeSignature   = 0x1d
	codeSignatureSize = 16

	csMagicEmbeddedSignature = 0xfade0cc0
	csMagicCodeDirectory     = 0xfade0c02
	csMagicBlobWrapper       = 0xfade0b01

	csSlotCodeDirectory     = 0
	csSlotAlternateFirst    = 0x1000
	csSlotAlternateLast     = 0x1004
	csSlotSignature         = 0x10000
	csSlotEntitlements      = 5
	csSlotDEREntitlements   = 7
	csFlagAdhoc             = 0x2
	csFlagRuntime           = 0x10000
	csFlagLinkerSigned      = 0x20000
	csHashTypeSHA1          = 1
	csHashTypeSHA256        = 2
	cdVersionTeamID         = 0x20200
	cdVersionCodeLimit64    = 0x20300
	cdHeaderWithCodeLimit64 = 64
	cdHeaderFixed           = 44
	cdHeaderWithTeamOffset  = 52
	maxSignaturePaddingSize = 16
)

// layout is what Verify needs to know about one Mach-O file.
type layout struct {
	sizeOfCmds   uint32
	sigCmdOff    int // offset of the LC_CODE_SIGNATURE command, -1 if none
	sigOff       int // signature blob offset (dataoff)
	sigSize      int
	cpuType      uint32
	linkeditOff  int // offset of the __LINKEDIT segment command
	linkeditEnd  uint64
	linkeditVM   uint64 // vmsize
	linkeditFile uint64 // filesize
	contentLimit int    // end of the bytes the signature covers
}

func parse(b []byte) (layout, error) {
	l := layout{sigCmdOff: -1, linkeditOff: -1}
	if len(b) < headerSize || binary.LittleEndian.Uint32(b) != machoMagic64 {
		return l, ErrNotMachO
	}
	l.cpuType = binary.LittleEndian.Uint32(b[4:])
	ncmds := binary.LittleEndian.Uint32(b[16:])
	l.sizeOfCmds = binary.LittleEndian.Uint32(b[20:])
	end := headerSize + int(l.sizeOfCmds)
	if end > len(b) {
		return l, fmt.Errorf("%w: load commands run past the end", ErrNotMachO)
	}
	off := headerSize
	for i := uint32(0); i < ncmds; i++ {
		if off+8 > end {
			return l, fmt.Errorf("%w: load command %d out of bounds", ErrNotMachO, i)
		}
		cmd := binary.LittleEndian.Uint32(b[off:])
		size := int(binary.LittleEndian.Uint32(b[off+4:]))
		if size < 8 || off+size > end {
			return l, fmt.Errorf("%w: load command %d has a bad size", ErrNotMachO, i)
		}
		switch cmd {
		case lcSegment64:
			if size >= 72 && string(bytes.TrimRight(b[off+8:off+24], "\x00")) == "__LINKEDIT" {
				l.linkeditOff = off
				fileoff := binary.LittleEndian.Uint64(b[off+40:])
				filesize := binary.LittleEndian.Uint64(b[off+48:])
				l.linkeditEnd = fileoff + filesize
				l.linkeditVM = binary.LittleEndian.Uint64(b[off+32:])
				l.linkeditFile = filesize
			}
		case lcCodeSignature:
			if size != codeSignatureSize || l.sigCmdOff >= 0 {
				return l, fmt.Errorf("%w: malformed LC_CODE_SIGNATURE", ErrNotMachO)
			}
			l.sigCmdOff = off
			l.sigOff = int(binary.LittleEndian.Uint32(b[off+8:]))
			l.sigSize = int(binary.LittleEndian.Uint32(b[off+12:]))
		}
		off += size
	}
	if off != end {
		return l, fmt.Errorf("%w: load commands do not fill sizeofcmds", ErrNotMachO)
	}
	if l.linkeditOff < 0 {
		return l, fmt.Errorf("%w: no __LINKEDIT segment", ErrNotMachO)
	}
	l.contentLimit = len(b)
	if l.sigCmdOff >= 0 {
		// The signature must be the last load command and its blob the
		// last bytes of both __LINKEDIT and the file: anything after it
		// would be bytes nothing verifies.
		if l.sigCmdOff+codeSignatureSize != end {
			return l, fmt.Errorf("%w: LC_CODE_SIGNATURE is not the last load command", ErrNotMachO)
		}
		if l.sigOff < end || l.sigOff+l.sigSize != len(b) || uint64(len(b)) != l.linkeditEnd {
			return l, fmt.Errorf("%w: the signature blob does not end the file and __LINKEDIT", ErrNotMachO)
		}
		l.contentLimit = l.sigOff
	}
	return l, nil
}

// unsignedForm returns the bytes a signature covers with every trace of
// the signature itself removed: the LC_CODE_SIGNATURE command zeroed and
// subtracted from the header, and the __LINKEDIT sizes, which grow with
// the blob, zeroed. Two builds that differ only in their signature have
// the same unsigned form, up to zero padding before the blob.
func unsignedForm(b []byte, l layout) []byte {
	out := bytes.Clone(b[:l.contentLimit])
	if l.sigCmdOff >= 0 {
		le := binary.LittleEndian
		le.PutUint32(out[16:], le.Uint32(out[16:])-1)
		le.PutUint32(out[20:], le.Uint32(out[20:])-codeSignatureSize)
		clear(out[l.sigCmdOff : l.sigCmdOff+codeSignatureSize])
	}
	clear(out[l.linkeditOff+32 : l.linkeditOff+40]) // vmsize
	clear(out[l.linkeditOff+48 : l.linkeditOff+56]) // filesize
	return out
}

// Verify checks that signed is unsigned plus an embedded code signature,
// as the package comment describes.
func Verify(signed, unsigned []byte, opts Options) error {
	sl, err := parse(signed)
	if err != nil {
		return fmt.Errorf("signed file: %w", err)
	}
	if sl.sigCmdOff < 0 {
		return ErrNotSigned
	}
	if err := checkLinkeditVMSize(sl); err != nil {
		return fmt.Errorf("signed file: %w", err)
	}
	ul, err := parse(unsigned)
	if err != nil {
		return fmt.Errorf("unsigned build: %w", err)
	}
	sForm, uForm := unsignedForm(signed, sl), unsignedForm(unsigned, ul)
	if len(sForm) < len(uForm) || len(sForm)-len(uForm) >= maxSignaturePaddingSize {
		return fmt.Errorf("%w: %d signed bytes against %d unsigned", ErrContentDiffers, len(sForm), len(uForm))
	}
	if !bytes.Equal(sForm[:len(uForm)], uForm) {
		return fmt.Errorf("%w: first difference at byte %d", ErrContentDiffers, firstDifference(sForm, uForm))
	}
	if len(bytes.Trim(sForm[len(uForm):], "\x00")) != 0 {
		return fmt.Errorf("%w: non-zero padding before the signature", ErrContentDiffers)
	}
	return checkSignature(signed, sl, opts)
}

// checkLinkeditVMSize requires the signed file's __LINKEDIT to map
// exactly its file contents rounded up to whole pages: codesign sets it
// so, and a larger mapping would reserve memory nothing describes.
// codesign rounds to 16 KiB on both architectures (measured on arm64 and
// x86_64 builds); 4 KiB, the x86_64 page size, is accepted there too.
func checkLinkeditVMSize(l layout) error {
	roundUp := func(n, page uint64) uint64 { return (n + page - 1) / page * page }
	if l.linkeditVM == roundUp(l.linkeditFile, 16384) {
		return nil
	}
	if l.cpuType == cpuTypeX86_64 && l.linkeditVM == roundUp(l.linkeditFile, 4096) {
		return nil
	}
	return fmt.Errorf("%w: __LINKEDIT maps %d bytes for %d in the file", ErrNotMachO, l.linkeditVM, l.linkeditFile)
}

func firstDifference(a, b []byte) int {
	for i := range min(len(a), len(b)) {
		if a[i] != b[i] {
			return i
		}
	}
	return min(len(a), len(b))
}

// checkSignature parses the embedded signature super blob, checks every
// code directory against the file's pages and applies the policy.
//
// The index is validated completely before any page is hashed: every slot
// appears once, no two slots share a code directory, and no entitlements
// are present. With code directories limited to slot 0 and the five
// alternate slots, the hashing is at most one pass per distinct code
// directory, six in all, whatever the index claims.
func checkSignature(file []byte, l layout, opts Options) error {
	blob := file[l.sigOff : l.sigOff+l.sigSize]
	be := binary.BigEndian
	if len(blob) < 12 || be.Uint32(blob) != csMagicEmbeddedSignature {
		return fmt.Errorf("%w: no embedded signature super blob", ErrBadSignature)
	}
	count := int(be.Uint32(blob[8:]))
	if count > (len(blob)-12)/8 {
		return fmt.Errorf("%w: super blob index out of bounds", ErrBadSignature)
	}
	type entry struct {
		slot uint32
		sub  []byte
	}
	var directories []entry
	slots := make(map[uint32]bool, count)
	directoryOffsets := make(map[int]bool)
	hasPrimary, hasCMS := false, false
	for i := range count {
		slot := be.Uint32(blob[12+8*i:])
		off := int(be.Uint32(blob[16+8*i:]))
		if slots[slot] {
			return fmt.Errorf("%w: slot %#x listed twice", ErrBadSignature, slot)
		}
		slots[slot] = true
		if off < 12+8*count || off > len(blob)-8 {
			return fmt.Errorf("%w: blob %d out of bounds", ErrBadSignature, i)
		}
		size := int(be.Uint32(blob[off+4:]))
		if size < 8 || size > len(blob)-off {
			return fmt.Errorf("%w: blob %d has a bad length", ErrBadSignature, i)
		}
		sub := blob[off : off+size]
		switch {
		case slot == csSlotCodeDirectory || (slot >= csSlotAlternateFirst && slot <= csSlotAlternateLast):
			if directoryOffsets[off] {
				return fmt.Errorf("%w: two slots share one code directory", ErrBadSignature)
			}
			directoryOffsets[off] = true
			directories = append(directories, entry{slot, sub})
			hasPrimary = hasPrimary || slot == csSlotCodeDirectory
		case slot == csSlotEntitlements || slot == csSlotDEREntitlements:
			// A release signature carries none; entitlements would widen
			// what the hardened runtime allows.
			return fmt.Errorf("%w: the signature carries entitlements (slot %d)", ErrPolicy, slot)
		case slot == csSlotSignature:
			hasCMS = be.Uint32(sub) == csMagicBlobWrapper && size > 8
		}
	}
	if !hasPrimary {
		return fmt.Errorf("%w: no code directory in slot 0", ErrBadSignature)
	}
	// Every code directory meets the policy, the alternates included:
	// the system may pick any of them. Policy first, hashing last.
	cds := make([]codeDirectory, len(directories))
	for i, d := range directories {
		cd, err := parseCodeDirectory(d.sub)
		if err != nil {
			return fmt.Errorf("code directory in slot %#x: %w", d.slot, err)
		}
		if err := cd.checkPolicy(opts); err != nil {
			return fmt.Errorf("code directory in slot %#x: %w", d.slot, err)
		}
		cds[i] = cd
	}
	if !opts.AllowAdhoc && !hasCMS {
		return fmt.Errorf("%w: no CMS signature blob", ErrPolicy)
	}
	for i, cd := range cds {
		if err := cd.checkPages(file[:l.contentLimit]); err != nil {
			return fmt.Errorf("code directory in slot %#x: %w", directories[i].slot, err)
		}
	}
	return nil
}

type codeDirectory struct {
	flags     uint32
	hashSlots []byte
	hashSize  int
	hashType  uint8
	nCode     int
	codeLimit int
	pageSize  int // 0: the whole file is one page
	teamID    string
}

func parseCodeDirectory(b []byte) (codeDirectory, error) {
	be := binary.BigEndian
	var cd codeDirectory
	if len(b) < cdHeaderFixed || be.Uint32(b) != csMagicCodeDirectory {
		return cd, fmt.Errorf("%w: malformed code directory", ErrBadSignature)
	}
	version := be.Uint32(b[8:])
	cd.flags = be.Uint32(b[12:])
	hashOffset := int(be.Uint32(b[16:]))
	cd.nCode = int(be.Uint32(b[28:]))
	cd.codeLimit = int(be.Uint32(b[32:]))
	cd.hashSize = int(b[36])
	cd.hashType = b[37]
	if shift := b[39]; shift > 0 {
		if shift > 30 {
			return cd, fmt.Errorf("%w: page size 2^%d", ErrBadSignature, shift)
		}
		cd.pageSize = 1 << shift
	}
	if hashOffset < 0 || hashOffset+cd.nCode*cd.hashSize > len(b) {
		return cd, fmt.Errorf("%w: code hashes out of bounds", ErrBadSignature)
	}
	cd.hashSlots = b[hashOffset : hashOffset+cd.nCode*cd.hashSize]
	// A 64-bit code limit would override the 32-bit one this checks.
	if version >= cdVersionCodeLimit64 {
		if len(b) < cdHeaderWithCodeLimit64 || be.Uint64(b[56:]) != 0 {
			return cd, fmt.Errorf("%w: a 64-bit code limit", ErrBadSignature)
		}
	}
	if version >= cdVersionTeamID && len(b) >= cdHeaderWithTeamOffset {
		if teamOffset := int(be.Uint32(b[48:])); teamOffset > 0 && teamOffset < len(b) {
			cd.teamID = string(b[teamOffset : teamOffset+max(bytes.IndexByte(b[teamOffset:], 0), 0)])
		}
	}
	return cd, nil
}

func (cd codeDirectory) newHash() (hash.Hash, error) {
	switch {
	case cd.hashType == csHashTypeSHA256 && cd.hashSize == sha256.Size:
		return sha256.New(), nil
	case cd.hashType == csHashTypeSHA1 && cd.hashSize == sha1.Size:
		return sha1.New(), nil //nolint:gosec // see the import
	}
	return nil, fmt.Errorf("%w: hash type %d with size %d", ErrBadSignature, cd.hashType, cd.hashSize)
}

// checkPages requires the directory to cover exactly content, page by
// page, with matching hashes.
func (cd codeDirectory) checkPages(content []byte) error {
	if cd.codeLimit != len(content) {
		return fmt.Errorf("%w: code limit %d, the code ends at %d", ErrBadSignature, cd.codeLimit, len(content))
	}
	page := cd.pageSize
	if page == 0 {
		page = max(len(content), 1)
	}
	if want := (len(content) + page - 1) / page; cd.nCode != want {
		return fmt.Errorf("%w: %d page hashes for %d pages", ErrBadSignature, cd.nCode, want)
	}
	h, err := cd.newHash()
	if err != nil {
		return err
	}
	for i := range cd.nCode {
		h.Reset()
		h.Write(content[i*page : min((i+1)*page, len(content))])
		if !bytes.Equal(h.Sum(nil), cd.hashSlots[i*cd.hashSize:(i+1)*cd.hashSize]) {
			return fmt.Errorf("%w: page %d does not match its hash", ErrBadSignature, i)
		}
	}
	return nil
}

func (cd codeDirectory) checkPolicy(opts Options) error {
	if cd.flags&csFlagRuntime == 0 {
		return fmt.Errorf("%w: signed without the hardened runtime", ErrPolicy)
	}
	if !opts.AllowAdhoc && cd.flags&(csFlagAdhoc|csFlagLinkerSigned) != 0 {
		return fmt.Errorf("%w: an ad-hoc signature", ErrPolicy)
	}
	if opts.TeamID != "" && cd.teamID != opts.TeamID {
		return fmt.Errorf("%w: team %q, want %q", ErrPolicy, cd.teamID, opts.TeamID)
	}
	return nil
}
