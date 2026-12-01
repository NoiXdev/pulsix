package statuspages

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"io"
)

// Logo bounds (spec "5C-1"; plan R2).
const (
	// MaxLogoInput is the largest file a person may upload.
	MaxLogoInput = 256 << 10
	// MaxLogoSide is the largest width and height in pixels.
	MaxLogoSide = 1024
	// MaxLogoPNG is the largest re-encoded PNG kept.
	MaxLogoPNG = 2 << 20
)

// Logo is a page's logo as stored and served: always a PNG this package
// encoded itself.
type Logo struct {
	PNG           []byte
	SHA256        string
	Width, Height int
}

// ShortHash is the part of the hash the public URL carries (plan R4).
func ShortHash(sha string) string {
	if len(sha) < 16 {
		return sha
	}
	return sha[:16]
}

var (
	pngMagic  = []byte("\x89PNG\r\n\x1a\n")
	jpegMagic = []byte("\xff\xd8\xff")
)

// ProcessLogo checks an uploaded image and re-encodes it as PNG (plan R2):
// at most MaxLogoInput bytes, PNG or JPEG by its magic bytes, at most
// MaxLogoSide pixels a side read from the header before anything is
// decoded (a small file claiming a huge canvas is refused without
// allocating it), and a PNG of at most MaxLogoPNG bytes. Nothing of the
// upload but its pixels reaches the result.
func ProcessLogo(raw []byte) (Logo, error) { return processLogo(raw, MaxLogoPNG) }

func processLogo(raw []byte, maxPNG int) (Logo, error) {
	if len(raw) == 0 {
		return Logo{}, invalid("the logo is empty")
	}
	if len(raw) > MaxLogoInput {
		return Logo{}, invalid(fmt.Sprintf("the logo must be at most %d KB", MaxLogoInput>>10))
	}
	var (
		config func(io.Reader) (image.Config, error)
		decode func(io.Reader) (image.Image, error)
	)
	// The decoders are called directly, never through image.Decode, so a
	// format some other package registers is never accepted.
	switch {
	case bytes.HasPrefix(raw, pngMagic):
		config, decode = png.DecodeConfig, png.Decode
	case bytes.HasPrefix(raw, jpegMagic):
		config, decode = jpeg.DecodeConfig, jpeg.Decode
	default:
		return Logo{}, invalid("the logo must be a PNG or JPEG image")
	}
	cfg, err := config(bytes.NewReader(raw))
	if err != nil {
		return Logo{}, invalid("the logo is not a readable image")
	}
	if cfg.Width < 1 || cfg.Height < 1 || cfg.Width > MaxLogoSide || cfg.Height > MaxLogoSide {
		return Logo{}, invalid(fmt.Sprintf("the logo must be at most %d × %d pixels", MaxLogoSide, MaxLogoSide))
	}
	img, err := decode(bytes.NewReader(raw))
	if err != nil {
		return Logo{}, invalid("the logo is not a readable image")
	}
	var out bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestCompression}
	if err := enc.Encode(&out, img); err != nil {
		return Logo{}, fmt.Errorf("encode logo: %w", err)
	}
	if out.Len() > maxPNG {
		return Logo{}, invalid("the logo is too detailed to keep; use a smaller or simpler image")
	}
	sum := sha256.Sum256(out.Bytes())
	b := img.Bounds()
	return Logo{PNG: out.Bytes(), SHA256: hex.EncodeToString(sum[:]), Width: b.Dx(), Height: b.Dy()}, nil
}
