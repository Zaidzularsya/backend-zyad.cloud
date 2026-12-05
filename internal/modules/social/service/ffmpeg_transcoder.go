package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"zyad.cloud/internal/modules/social/domain"
)

// ErrVideoRejected: the video can never be processed (no video stream,
// duration out of range, unreadable). The worker fails it without retrying.
var ErrVideoRejected = errors.New("video rejected")

const (
	// videoMaxSide is the longest side of the output (720p class).
	videoMaxSide = 1280
	// maxSourceSide guards against absurd frame sizes (8K is 7680).
	maxSourceSide      = 8192
	ffprobeTimeout     = 30 * time.Second
	ffmpegTimeout      = 12 * time.Minute
	posterSeekSeconds  = "0.5"
	videoBitrate       = "2500k"
	videoBufferSize    = "5000k"
	audioBitrate       = "128k"
	maxVideoFPS        = "30"
	transcodeThreads   = "2"
	videoOutputName    = "video.mp4"
	posterOutputName   = "poster.jpg"
	maxVideoDurationSc = "300"
)

// TranscodedVideo is the transcoder output: paths inside outDir and the
// displayed size and duration of the MP4.
type TranscodedVideo struct {
	VideoPath, PosterPath string
	Width, Height         int
	DurationMS            int
}

// VideoTranscoder turns a staged source video into a streamable MP4 and a poster.
type VideoTranscoder interface {
	Transcode(ctx context.Context, srcPath, outDir string) (TranscodedVideo, error)
}

// FfmpegTranscoder shells out to ffprobe/ffmpeg: H.264 High + AAC, longest side
// 1280, ~2.5 Mbps, at most 30 fps, +faststart, metadata (incl. GPS) stripped,
// and a JPEG poster at 0.5 s. ffmpeg autorotates, so the output carries no
// rotation and its size is the displayed size.
type FfmpegTranscoder struct {
	ffmpeg, ffprobe string
}

func NewFfmpegTranscoder(ffmpeg, ffprobe string) *FfmpegTranscoder {
	if strings.TrimSpace(ffmpeg) == "" {
		ffmpeg = "ffmpeg"
	}
	if strings.TrimSpace(ffprobe) == "" {
		ffprobe = "ffprobe"
	}
	return &FfmpegTranscoder{ffmpeg: ffmpeg, ffprobe: ffprobe}
}

func (c *FfmpegTranscoder) Transcode(ctx context.Context, srcPath, outDir string) (TranscodedVideo, error) {
	src, err := c.probe(ctx, srcPath)
	if err != nil {
		return TranscodedVideo{}, err
	}
	if err := checkSourceProbe(src); err != nil {
		return TranscodedVideo{}, err
	}
	video := filepath.Join(outDir, videoOutputName)
	poster := filepath.Join(outDir, posterOutputName)
	if err := c.run(ctx, ffmpegTimeout, c.ffmpeg, transcodeArgs(srcPath, video)...); err != nil {
		return TranscodedVideo{}, err
	}
	if err := c.run(ctx, ffprobeTimeout, c.ffmpeg, posterArgs(video, poster)...); err != nil {
		return TranscodedVideo{}, err
	}
	out, err := c.probe(ctx, video)
	if err != nil || !out.HasVideo || out.Width == 0 || out.Height == 0 {
		// Our own output is unreadable: a transcoder fault, so retryable (%v, not %w).
		return TranscodedVideo{}, fmt.Errorf("read transcoded video: %v", err)
	}
	if out.DurationMS == 0 {
		out.DurationMS = src.DurationMS
	}
	return TranscodedVideo{VideoPath: video, PosterPath: poster, Width: out.Width, Height: out.Height, DurationMS: out.DurationMS}, nil
}

// checkSourceProbe applies the domain limits to the probed source.
func checkSourceProbe(p videoProbe) error {
	if !p.HasVideo || p.Width <= 0 || p.Height <= 0 {
		return fmt.Errorf("%w: no video stream", ErrVideoRejected)
	}
	if p.Width > maxSourceSide || p.Height > maxSourceSide {
		return fmt.Errorf("%w: %dx%d frame too large", ErrVideoRejected, p.Width, p.Height)
	}
	if !domain.VideoDurationAllowed(p.DurationMS) {
		return fmt.Errorf("%w: duration %d ms outside 1 s..5 min", ErrVideoRejected, p.DurationMS)
	}
	return nil
}

// transcodeArgs builds the ffmpeg argv (no shell). The scale keeps the aspect
// ratio, caps the longest side at 1280 and keeps both sides even (yuv420p).
func transcodeArgs(src, out string) []string {
	scale := fmt.Sprintf("scale=w='if(gte(iw,ih),trunc(min(%[1]d,iw)/2)*2,-2)':h='if(gte(iw,ih),-2,trunc(min(%[1]d,ih)/2)*2)'", videoMaxSide)
	return []string{
		"-nostdin", "-hide_banner", "-loglevel", "error", "-y",
		"-i", src,
		"-map", "0:v:0", "-map", "0:a:0?",
		"-vf", scale, "-fpsmax", maxVideoFPS,
		"-c:v", "libx264", "-preset", "veryfast", "-profile:v", "high", "-pix_fmt", "yuv420p",
		"-b:v", videoBitrate, "-maxrate", videoBitrate, "-bufsize", videoBufferSize,
		"-c:a", "aac", "-b:a", audioBitrate, "-ac", "2",
		"-t", maxVideoDurationSc, "-map_metadata", "-1", "-movflags", "+faststart",
		"-threads", transcodeThreads,
		out,
	}
}

func posterArgs(video, poster string) []string {
	return []string{"-nostdin", "-hide_banner", "-loglevel", "error", "-y",
		"-ss", posterSeekSeconds, "-i", video, "-frames:v", "1", "-q:v", "3", poster}
}

type videoProbe struct {
	Width, Height int
	DurationMS    int
	HasVideo      bool
}

type probeOutput struct {
	Streams []struct {
		CodecType string `json:"codec_type"`
		Width     int    `json:"width"`
		Height    int    `json:"height"`
		Tags      struct {
			Rotate string `json:"rotate"`
		} `json:"tags"`
		SideDataList []struct {
			Rotation float64 `json:"rotation"`
		} `json:"side_data_list"`
	} `json:"streams"`
	Format struct {
		Duration string `json:"duration"`
	} `json:"format"`
}

// parseProbe reads ffprobe JSON: the first video stream's displayed size (a
// ±90/270° rotation swaps width and height) and the container duration.
func parseProbe(raw []byte) (videoProbe, error) {
	var out probeOutput
	if err := json.Unmarshal(raw, &out); err != nil {
		return videoProbe{}, fmt.Errorf("parse ffprobe output: %w", err)
	}
	var p videoProbe
	if d, err := strconv.ParseFloat(out.Format.Duration, 64); err == nil && d > 0 {
		p.DurationMS = int(math.Round(d * 1000))
	}
	for _, s := range out.Streams {
		if s.CodecType != "video" {
			continue
		}
		p.HasVideo, p.Width, p.Height = true, s.Width, s.Height
		rotation := 0.0
		if len(s.SideDataList) > 0 {
			rotation = s.SideDataList[0].Rotation
		} else if r, err := strconv.ParseFloat(s.Tags.Rotate, 64); err == nil {
			rotation = r
		}
		if r := int(math.Abs(math.Round(rotation))) % 180; r == 90 {
			p.Width, p.Height = p.Height, p.Width
		}
		break
	}
	return p, nil
}

func (c *FfmpegTranscoder) probe(ctx context.Context, path string) (videoProbe, error) {
	ctx, cancel := context.WithTimeout(ctx, ffprobeTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, c.ffprobe, "-v", "error", "-print_format", "json",
		"-show_entries", "stream=codec_type,width,height:stream_tags=rotate:stream_side_data=rotation:format=duration", path)
	out, err := cmd.Output()
	if err != nil {
		if errors.Is(err, exec.ErrNotFound) || errors.Is(err, fs.ErrNotExist) {
			return videoProbe{}, fmt.Errorf("%w: %v", ErrConverterUnavailable, err)
		}
		if ctx.Err() != nil {
			return videoProbe{}, fmt.Errorf("ffprobe timed out: %w", ctx.Err())
		}
		// ffprobe exits non-zero on a file it cannot parse: not a video.
		return videoProbe{}, fmt.Errorf("%w: ffprobe: %v", ErrVideoRejected, err)
	}
	p, err := parseProbe(out)
	if err != nil {
		return videoProbe{}, fmt.Errorf("%w: %v", ErrVideoRejected, err)
	}
	return p, nil
}

// run executes one ffmpeg call with its own timeout. Paths are worker-owned
// temp files, never user-supplied names.
func (c *FfmpegTranscoder) run(ctx context.Context, timeout time.Duration, bin string, args ...string) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, bin, args...).CombinedOutput()
	if err == nil {
		return nil
	}
	if errors.Is(err, exec.ErrNotFound) || errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%w: %v", ErrConverterUnavailable, err)
	}
	if ctx.Err() != nil {
		return fmt.Errorf("ffmpeg timed out: %w", ctx.Err())
	}
	msg := strings.TrimSpace(string(out))
	if len(msg) > maxToolOutput {
		msg = msg[:maxToolOutput]
	}
	return fmt.Errorf("ffmpeg: %v: %s", err, msg)
}
