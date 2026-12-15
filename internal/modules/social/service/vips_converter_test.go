//go:build vips

package service

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"zyad.cloud/internal/modules/social/domain"
)

// Run on a machine with libvips-tools (and exiftool):
//
//	go test -tags vips ./internal/modules/social/service/ -run Vips
func vipsBinary(t *testing.T) string {
	t.Helper()
	bin := os.Getenv("SOCIAL_VIPS_BIN")
	if bin == "" {
		bin = "vipsthumbnail"
	}
	path, err := exec.LookPath(bin)
	if err != nil {
		t.Skipf("%s not installed: %v", bin, err)
	}
	return path
}

func assertWebP(t *testing.T, path string) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if ct, ok := domain.SniffImage(b); !ok || ct != "image/webp" {
		t.Fatalf("%s is not WebP (%q)", path, ct)
	}
}

func TestVipsConvertsRotatesAndStripsJPEG(t *testing.T) {
	c := NewVipsConverter(vipsBinary(t))
	out := t.TempDir()
	res, err := c.Convert(t.Context(), filepath.Join("testdata", "landscape_orient6_gps.jpg"), out)
	if err != nil {
		t.Fatal(err)
	}
	// 4000x3000 with Orientation 6 is a 3000x4000 portrait; fit into 1080x1080.
	if res.Width != 810 || res.Height != 1080 {
		t.Fatalf("large = %dx%d, want 810x1080", res.Width, res.Height)
	}
	assertWebP(t, res.LargePath)
	assertWebP(t, res.ThumbPath)
	tw, th, err := imageDimensions(res.ThumbPath)
	if err != nil || tw > 320 || th > 320 {
		t.Fatalf("thumb = %dx%d, %v", tw, th, err)
	}
	if exiftool, err := exec.LookPath("exiftool"); err == nil {
		for _, p := range []string{res.LargePath, res.ThumbPath} {
			got, err := exec.Command(exiftool, "-s3", "-GPSLatitude", p).Output()
			if err != nil {
				t.Fatal(err)
			}
			if strings.TrimSpace(string(got)) != "" {
				t.Fatalf("%s still carries GPS: %q", p, got)
			}
		}
	} else {
		t.Log("exiftool not installed; GPS strip not checked")
	}
}

func TestVipsDoesNotEnlargeSmallPNG(t *testing.T) {
	c := NewVipsConverter(vipsBinary(t))
	res, err := c.Convert(t.Context(), filepath.Join("testdata", "small_200x100.png"), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if res.Width != 200 || res.Height != 100 {
		t.Fatalf("large = %dx%d, want 200x100", res.Width, res.Height)
	}
	tw, th, err := imageDimensions(res.ThumbPath)
	if err != nil || tw != 200 || th != 100 {
		t.Fatalf("thumb = %dx%d, %v; want 200x100", tw, th, err)
	}
	assertWebP(t, res.LargePath)
}

func TestVipsRejectsDecompressionBomb(t *testing.T) {
	c := NewVipsConverter(vipsBinary(t))
	src := writeTemp(t, pngHeader(8000, 7000)) // 56 MP
	if _, err := c.Convert(t.Context(), src, t.TempDir()); err == nil {
		t.Fatal("56 MP image converted, want error")
	}
}
