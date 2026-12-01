package statuspages

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"strings"
	"testing"
)

func testImage(w, h int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.Set(x, y, color.NRGBA{R: uint8(x), G: uint8(y), B: 0x80, A: 0xff})
		}
	}
	return img
}

func encodePNG(t *testing.T, img image.Image) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// pngChunk frames one PNG chunk.
func pngChunk(kind string, data []byte) []byte {
	var b bytes.Buffer
	_ = binary.Write(&b, binary.BigEndian, uint32(len(data)))
	b.WriteString(kind)
	b.Write(data)
	_ = binary.Write(&b, binary.BigEndian, crc32.ChecksumIEEE(append([]byte(kind), data...)))
	return b.Bytes()
}

// withTextChunk inserts a tEXt chunk with text right after IHDR.
func withTextChunk(raw []byte, text string) []byte {
	const ihdrEnd = 8 + 4 + 4 + 13 + 4
	out := append([]byte{}, raw[:ihdrEnd]...)
	out = append(out, pngChunk("tEXt", []byte("Comment\x00"+text))...)
	return append(out, raw[ihdrEnd:]...)
}

// bombHeader is a valid PNG signature and IHDR claiming w × h pixels,
// followed by nothing a decoder could fill them with.
func bombHeader(w, h uint32) []byte {
	ihdr := make([]byte, 13)
	binary.BigEndian.PutUint32(ihdr[0:], w)
	binary.BigEndian.PutUint32(ihdr[4:], h)
	ihdr[8], ihdr[9] = 8, 6 // 8-bit RGBA
	out := []byte("\x89PNG\r\n\x1a\n")
	out = append(out, pngChunk("IHDR", ihdr)...)
	out = append(out, pngChunk("IDAT", []byte{0x78, 0x9c, 0x03, 0x00, 0x00, 0x00, 0x00, 0x01})...)
	return append(out, pngChunk("IEND", nil)...)
}

// TestProcessLogo pins plan R2: only PNG and JPEG, bounded in bytes and
// pixels before decoding, always re-encoded to PNG.
func TestProcessLogo(t *testing.T) {
	t.Run("png is re-encoded without foreign chunks", func(t *testing.T) {
		raw := withTextChunk(encodePNG(t, testImage(40, 20)), "<script>alert(1)</script>")
		logo, err := ProcessLogo(raw)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(logo.PNG, []byte("script")) || bytes.Contains(logo.PNG, []byte("tEXt")) {
			t.Fatal("the stored logo kept the text chunk")
		}
		if logo.Width != 40 || logo.Height != 20 {
			t.Fatalf("size %dx%d", logo.Width, logo.Height)
		}
		sum := sha256.Sum256(logo.PNG)
		if logo.SHA256 != hex.EncodeToString(sum[:]) {
			t.Fatal("hash is not the PNG's")
		}
		img, err := png.Decode(bytes.NewReader(logo.PNG))
		if err != nil || img.Bounds().Dx() != 40 {
			t.Fatalf("stored bytes are no PNG: %v", err)
		}
	})
	t.Run("jpeg becomes png", func(t *testing.T) {
		var b bytes.Buffer
		if err := jpeg.Encode(&b, testImage(64, 64), nil); err != nil {
			t.Fatal(err)
		}
		logo, err := ProcessLogo(b.Bytes())
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.HasPrefix(logo.PNG, []byte("\x89PNG\r\n\x1a\n")) {
			t.Fatal("not a PNG")
		}
		if _, err := png.Decode(bytes.NewReader(logo.PNG)); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("1024 square is the largest", func(t *testing.T) {
		if _, err := ProcessLogo(encodePNG(t, image.NewGray(image.Rect(0, 0, 1024, 1024)))); err != nil {
			t.Fatal(err)
		}
	})
	var gifRaw bytes.Buffer
	if err := gif.Encode(&gifRaw, testImage(8, 8), nil); err != nil {
		t.Fatal(err)
	}
	for name, raw := range map[string][]byte{
		"empty":          nil,
		"gif":            gifRaw.Bytes(),
		"svg":            []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`),
		"webp":           append([]byte("RIFF\x00\x00\x00\x00WEBPVP8 "), make([]byte, 32)...),
		"wide":           encodePNG(t, image.NewGray(image.Rect(0, 0, 1025, 1))),
		"tall":           encodePNG(t, image.NewGray(image.Rect(0, 0, 1, 1025))),
		"over 256 KiB":   append(encodePNG(t, testImage(4, 4)), make([]byte, MaxLogoInput)...),
		"truncated png":  encodePNG(t, testImage(40, 20))[:60],
		"png signature":  []byte("\x89PNG\r\n\x1a\n"),
		"jpeg signature": []byte("\xff\xd8\xff"),
	} {
		if _, err := ProcessLogo(raw); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("%s: %v, want a refusal", name, err)
		}
	}
}

// TestProcessLogoRefusesABombBeforeDecoding: a header claiming 50 000 ×
// 50 000 pixels is refused from the header alone; decoding it would ask
// for 10 GB (plan R2).
func TestProcessLogoRefusesABombBeforeDecoding(t *testing.T) {
	_, err := ProcessLogo(bombHeader(50000, 50000))
	if !errors.Is(err, ErrInvalidInput) || !strings.Contains(err.Error(), "1024") {
		t.Fatalf("got %v", err)
	}
}

// TestProcessLogoRefusesALargePNG: an image within the pixel bound whose
// PNG would exceed MaxLogoPNG is refused (plan R2).
func TestProcessLogoRefusesALargePNG(t *testing.T) {
	img := testImage(200, 200)
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := processLogo(b.Bytes(), 1000); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("got %v", err)
	}
}
