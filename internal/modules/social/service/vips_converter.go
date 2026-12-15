package service

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg" // registers the JPEG header decoder for image.DecodeConfig
	_ "image/png"  // registers the PNG header decoder for image.DecodeConfig
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

var (
	// ErrImageRejected: the image can never be processed (unreadable header,
	// too many pixels). The worker fails it without retrying.
	ErrImageRejected = errors.New("image rejected")
	// ErrConverterUnavailable: the converter binary is missing. Retryable: the
	// operator can install it without losing queued photos.
	ErrConverterUnavailable = errors.New("image converter unavailable")
)

const (
	// maxImagePixels guards against decompression bombs (spec §6.3).
	maxImagePixels  = 50_000_000
	vipsExecTimeout = 30 * time.Second
	maxToolOutput   = 300
)

// ConvertedImage is the converter output: paths inside outDir and the size of
// the large version.
type ConvertedImage struct {
	LargePath, ThumbPath string
	Width, Height        int
}

// ImageConverter turns a staged source photo into the 1080 and 320 WebP versions.
type ImageConverter interface {
	Convert(ctx context.Context, srcPath, outDir string) (ConvertedImage, error)
}

// VipsConverter shells out to libvips' vipsthumbnail. Autorotation from EXIF
// Orientation is libvips' default; strip removes EXIF (incl. GPS).
type VipsConverter struct {
	bin     string
	timeout time.Duration
}

func NewVipsConverter(bin string) *VipsConverter {
	if strings.TrimSpace(bin) == "" {
		bin = "vipsthumbnail"
	}
	return &VipsConverter{bin: bin, timeout: vipsExecTimeout}
}

func (c *VipsConverter) Convert(ctx context.Context, srcPath, outDir string) (ConvertedImage, error) {
	w, h, err := imageDimensions(srcPath)
	if err != nil {
		return ConvertedImage{}, err
	}
	if int64(w)*int64(h) > maxImagePixels {
		return ConvertedImage{}, fmt.Errorf("%w: %dx%d exceeds %d pixels", ErrImageRejected, w, h, maxImagePixels)
	}
	large := filepath.Join(outDir, "large.webp")
	thumb := filepath.Join(outDir, "thumb.webp")
	if err := c.run(ctx, srcPath, "1080x1080>", large); err != nil {
		return ConvertedImage{}, err
	}
	if err := c.run(ctx, srcPath, "320x320>", thumb); err != nil {
		return ConvertedImage{}, err
	}
	lw, lh, err := imageDimensions(large)
	if err != nil {
		// Our own output is unreadable: a converter fault, so retryable (%v, not %w).
		return ConvertedImage{}, fmt.Errorf("read converted size: %v", err)
	}
	return ConvertedImage{LargePath: large, ThumbPath: thumb, Width: lw, Height: lh}, nil
}

// run executes one vipsthumbnail call. Arguments are passed as argv (no
// shell); srcPath is a worker-owned temp file, never a user-supplied name.
func (c *VipsConverter) run(ctx context.Context, srcPath, size, outPath string) error {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, c.bin, "--size", size, "-o", outPath+"[Q=80,strip]", srcPath)
	out, err := cmd.CombinedOutput()
	if err == nil {
		return nil
	}
	if errors.Is(err, exec.ErrNotFound) || errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%w: %v", ErrConverterUnavailable, err)
	}
	msg := strings.TrimSpace(string(out))
	if len(msg) > maxToolOutput {
		msg = msg[:maxToolOutput]
	}
	if ctx.Err() != nil {
		return fmt.Errorf("vipsthumbnail %s timed out: %w", size, ctx.Err())
	}
	return fmt.Errorf("vipsthumbnail %s: %v: %s", size, err, msg)
}

// imageDimensions reads width/height from the file header only (no pixel
// decode): JPEG/PNG via image.DecodeConfig, WebP via its RIFF chunk header.
// Dimensions are before EXIF rotation; the pixel count is the same.
func imageDimensions(path string) (int, int, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, 0, fmt.Errorf("open image: %w", err)
	}
	defer f.Close()
	head := make([]byte, 30)
	n, _ := io.ReadFull(f, head)
	head = head[:n]
	if len(head) >= 12 && string(head[:4]) == "RIFF" && string(head[8:12]) == "WEBP" {
		return webpDimensions(head)
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return 0, 0, fmt.Errorf("rewind image: %w", err)
	}
	cfg, _, err := image.DecodeConfig(f)
	if err != nil {
		return 0, 0, fmt.Errorf("%w: unreadable header: %v", ErrImageRejected, err)
	}
	return cfg.Width, cfg.Height, nil
}

func webpDimensions(head []byte) (int, int, error) {
	short := func(need int) error {
		if len(head) < need {
			return fmt.Errorf("%w: short webp header", ErrImageRejected)
		}
		return nil
	}
	if err := short(16); err != nil {
		return 0, 0, err
	}
	le24 := func(b []byte) int { return int(b[0]) | int(b[1])<<8 | int(b[2])<<16 }
	switch string(head[12:16]) {
	case "VP8X":
		if err := short(30); err != nil {
			return 0, 0, err
		}
		return le24(head[24:27]) + 1, le24(head[27:30]) + 1, nil
	case "VP8L":
		if err := short(25); err != nil {
			return 0, 0, err
		}
		if head[20] != 0x2f {
			return 0, 0, fmt.Errorf("%w: bad VP8L signature", ErrImageRejected)
		}
		bits := binary.LittleEndian.Uint32(head[21:25])
		return int(bits&0x3fff) + 1, int((bits>>14)&0x3fff) + 1, nil
	case "VP8 ":
		if err := short(30); err != nil {
			return 0, 0, err
		}
		if !bytes.Equal(head[23:26], []byte{0x9d, 0x01, 0x2a}) {
			return 0, 0, fmt.Errorf("%w: bad VP8 start code", ErrImageRejected)
		}
		return int(binary.LittleEndian.Uint16(head[26:28]) & 0x3fff), int(binary.LittleEndian.Uint16(head[28:30]) & 0x3fff), nil
	}
	return 0, 0, fmt.Errorf("%w: unknown webp chunk", ErrImageRejected)
}
