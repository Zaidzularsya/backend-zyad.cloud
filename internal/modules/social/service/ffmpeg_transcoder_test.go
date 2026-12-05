package service

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestParseProbe(t *testing.T) {
	tests := []struct {
		name string
		json string
		want videoProbe
		err  bool
	}{
		{"landscape with audio", `{"streams":[{"codec_type":"video","width":1920,"height":1080},{"codec_type":"audio"}],"format":{"duration":"12.345"}}`,
			videoProbe{Width: 1920, Height: 1080, DurationMS: 12345, HasVideo: true}, false},
		{"phone portrait via rotation side data", `{"streams":[{"codec_type":"video","width":1920,"height":1080,"side_data_list":[{"rotation":-90}]}],"format":{"duration":"3.0"}}`,
			videoProbe{Width: 1080, Height: 1920, DurationMS: 3000, HasVideo: true}, false},
		{"legacy rotate tag", `{"streams":[{"codec_type":"video","width":640,"height":360,"tags":{"rotate":"270"}}],"format":{"duration":"1"}}`,
			videoProbe{Width: 360, Height: 640, DurationMS: 1000, HasVideo: true}, false},
		{"audio only", `{"streams":[{"codec_type":"audio"}],"format":{"duration":"5"}}`, videoProbe{DurationMS: 5000}, false},
		{"missing duration", `{"streams":[{"codec_type":"video","width":2,"height":2}],"format":{}}`, videoProbe{Width: 2, Height: 2, HasVideo: true}, false},
		{"garbage", `not json`, videoProbe{}, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseProbe([]byte(tc.json))
			if (err != nil) != tc.err || got != tc.want {
				t.Fatalf("got (%+v, %v), want (%+v, err=%v)", got, err, tc.want, tc.err)
			}
		})
	}
}

func TestTranscodeArgs(t *testing.T) {
	args := transcodeArgs("/w/source", "/w/out/video.mp4")
	joined := strings.Join(args, " ")
	for _, want := range []string{
		"-i /w/source", "-c:v libx264", "-pix_fmt yuv420p", "-b:v 2500k", "-maxrate 2500k",
		"-c:a aac", "-movflags +faststart", "-map 0:v:0", "-map 0:a:0?", "-fpsmax 30", "-map_metadata -1",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("args missing %q: %s", want, joined)
		}
	}
	if args[len(args)-1] != "/w/out/video.mp4" {
		t.Errorf("output must be last: %v", args)
	}
	i := slices.Index(args, "-vf")
	if i < 0 || !strings.Contains(args[i+1], "1280") {
		t.Fatalf("scale filter missing: %v", args)
	}
}

func TestCheckSourceProbe(t *testing.T) {
	if err := checkSourceProbe(videoProbe{Width: 1080, Height: 1920, DurationMS: 20000, HasVideo: true}); err != nil {
		t.Fatal(err)
	}
	for _, p := range []videoProbe{
		{DurationMS: 20000},
		{Width: 1080, Height: 1920, DurationMS: 999, HasVideo: true},
		{Width: 1080, Height: 1920, DurationMS: 300001, HasVideo: true},
		{Width: 9000, Height: 1920, DurationMS: 20000, HasVideo: true},
	} {
		if err := checkSourceProbe(p); !errors.Is(err, ErrVideoRejected) {
			t.Errorf("%+v: err = %v, want ErrVideoRejected", p, err)
		}
	}
}

func TestFfmpegTranscoderMissingBinaryIsRetryable(t *testing.T) {
	c := NewFfmpegTranscoder("/nonexistent/ffmpeg", "/nonexistent/ffprobe")
	_, err := c.Transcode(context.Background(), "/nonexistent/src", t.TempDir())
	if !errors.Is(err, ErrConverterUnavailable) {
		t.Fatalf("err = %v, want ErrConverterUnavailable", err)
	}
}

// TestFfmpegTranscoderRealVideo runs the real binaries; skipped where ffmpeg
// is not installed (CI). It builds a vertical clip with lavfi.
func TestFfmpegTranscoderRealVideo(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	dir := t.TempDir()
	src := filepath.Join(dir, "source")
	gen := exec.Command("ffmpeg", "-nostdin", "-loglevel", "error", "-f", "lavfi", "-i", "testsrc=size=1080x1920:rate=30:duration=2",
		"-f", "lavfi", "-i", "sine=frequency=440:duration=2", "-c:v", "libx264", "-c:a", "aac", "-f", "mp4", src)
	if out, err := gen.CombinedOutput(); err != nil {
		t.Fatalf("make fixture: %v %s", err, out)
	}
	out := filepath.Join(dir, "out")
	if err := os.Mkdir(out, 0o700); err != nil {
		t.Fatal(err)
	}
	res, err := NewFfmpegTranscoder("", "").Transcode(context.Background(), src, out)
	if err != nil {
		t.Fatal(err)
	}
	if res.Width != 720 || res.Height != 1280 {
		t.Fatalf("size = %dx%d, want 720x1280", res.Width, res.Height)
	}
	if res.DurationMS < 1900 || res.DurationMS > 2100 {
		t.Fatalf("duration = %d", res.DurationMS)
	}
	for _, p := range []string{res.VideoPath, res.PosterPath} {
		if st, err := os.Stat(p); err != nil || st.Size() == 0 {
			t.Fatalf("%s: %v", p, err)
		}
	}

	short := filepath.Join(dir, "short")
	gen = exec.Command("ffmpeg", "-nostdin", "-loglevel", "error", "-f", "lavfi", "-i", "testsrc=size=320x240:rate=30:duration=0.5",
		"-c:v", "libx264", "-f", "mp4", short)
	if out, err := gen.CombinedOutput(); err != nil {
		t.Fatalf("make short fixture: %v %s", err, out)
	}
	out2 := filepath.Join(dir, "out2")
	if err := os.Mkdir(out2, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := NewFfmpegTranscoder("", "").Transcode(context.Background(), short, out2); !errors.Is(err, ErrVideoRejected) {
		t.Fatalf("0.5 s video: err = %v, want ErrVideoRejected", err)
	}
}
