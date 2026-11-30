package service

import (
	"bytes"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"os"
	"path/filepath"
	"testing"
)

// pngHeader writes a PNG signature and a valid IHDR chunk only: enough for a
// header-only dimension read, without allocating the pixels.
func pngHeader(w, h uint32) []byte {
	var b bytes.Buffer
	b.WriteString("\x89PNG\r\n\x1a\n")
	ihdr := make([]byte, 13)
	binary.BigEndian.PutUint32(ihdr[0:], w)
	binary.BigEndian.PutUint32(ihdr[4:], h)
	ihdr[8], ihdr[9] = 8, 2 // 8-bit RGB
	_ = binary.Write(&b, binary.BigEndian, uint32(len(ihdr)))
	chunk := append([]byte("IHDR"), ihdr...)
	b.Write(chunk)
	_ = binary.Write(&b, binary.BigEndian, crc32.ChecksumIEEE(chunk))
	return b.Bytes()
}

func webpVP8X(w, h int) []byte {
	b := []byte("RIFF\x00\x00\x00\x00WEBPVP8X\x0a\x00\x00\x00\x00\x00\x00\x00")
	put24 := func(v int) { b = append(b, byte(v), byte(v>>8), byte(v>>16)) }
	put24(w - 1)
	put24(h - 1)
	return b
}

func webpVP8L(w, h int) []byte {
	b := []byte("RIFF\x00\x00\x00\x00WEBPVP8L\x05\x00\x00\x00\x2f")
	bits := uint32(w-1) | uint32(h-1)<<14
	return binary.LittleEndian.AppendUint32(b, bits)
}

func webpVP8(w, h int) []byte {
	b := []byte("RIFF\x00\x00\x00\x00WEBPVP8 \x0a\x00\x00\x00")
	b = append(b, 0x10, 0x02, 0x00, 0x9d, 0x01, 0x2a) // frame tag + start code
	b = binary.LittleEndian.AppendUint16(b, uint16(w))
	return binary.LittleEndian.AppendUint16(b, uint16(h))
}

func writeTemp(t *testing.T, b []byte) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "img")
	if err := os.WriteFile(p, b, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestImageDimensions(t *testing.T) {
	cases := map[string]struct {
		path string
		w, h int
	}{
		"jpeg":  {filepath.Join("testdata", "landscape_orient6_gps.jpg"), 4000, 3000},
		"png":   {filepath.Join("testdata", "small_200x100.png"), 200, 100},
		"vp8x":  {writeTemp(t, webpVP8X(1920, 1080)), 1920, 1080},
		"vp8l":  {writeTemp(t, webpVP8L(300, 200)), 300, 200},
		"vp8":   {writeTemp(t, webpVP8(640, 480)), 640, 480},
		"png56": {writeTemp(t, pngHeader(8000, 7000)), 8000, 7000},
	}
	for name, c := range cases {
		w, h, err := imageDimensions(c.path)
		if err != nil || w != c.w || h != c.h {
			t.Fatalf("%s: = %dx%d, %v; want %dx%d", name, w, h, err, c.w, c.h)
		}
	}
}

func TestImageDimensionsRejectsUnknown(t *testing.T) {
	if _, _, err := imageDimensions(filepath.Join("testdata", "fake.jpg")); !errors.Is(err, ErrImageRejected) {
		t.Fatalf("err = %v, want ErrImageRejected", err)
	}
}

func TestVipsConverterRejectsOverPixelLimitBeforeExec(t *testing.T) {
	// The binary does not exist: rejection must happen on the header alone.
	c := NewVipsConverter(filepath.Join(t.TempDir(), "no-vipsthumbnail"))
	_, err := c.Convert(t.Context(), writeTemp(t, pngHeader(8000, 7000)), t.TempDir())
	if !errors.Is(err, ErrImageRejected) {
		t.Fatalf("err = %v, want ErrImageRejected", err)
	}
}

func TestVipsConverterMissingBinaryIsUnavailable(t *testing.T) {
	c := NewVipsConverter(filepath.Join(t.TempDir(), "no-vipsthumbnail"))
	_, err := c.Convert(t.Context(), filepath.Join("testdata", "small_200x100.png"), t.TempDir())
	if !errors.Is(err, ErrConverterUnavailable) {
		t.Fatalf("err = %v, want ErrConverterUnavailable", err)
	}
}
