package domain

import (
	"errors"
	"testing"
	"time"
)

func TestUploadSpec(t *testing.T) {
	tests := []struct {
		ct    string
		size  int64
		video bool
		kind  string
		ext   string
		err   error
	}{
		{"image/jpeg", 1, false, MediaKindPhoto, "jpg", nil},
		{"image/png", MaxPhotoBytes + 1, true, "", "", ErrMediaTooLarge},
		{"video/mp4", 50 << 20, true, MediaKindVideo, "mp4", nil},
		{"video/quicktime", MaxVideoBytes, true, MediaKindVideo, "mov", nil},
		{"video/mp4", MaxVideoBytes + 1, true, "", "", ErrVideoTooLarge},
		{"video/mp4", 0, true, "", "", ErrVideoTooLarge},
		{"video/mp4", 1 << 20, false, "", "", ErrUnsupportedMediaType},
		{"video/webm", 1 << 20, true, "", "", ErrUnsupportedMediaType},
	}
	for _, tc := range tests {
		kind, ext, err := UploadSpec(tc.ct, tc.size, tc.video)
		if !errors.Is(err, tc.err) || kind != tc.kind || ext != tc.ext {
			t.Errorf("%s/%d/%v: got (%q,%q,%v) want (%q,%q,%v)", tc.ct, tc.size, tc.video, kind, ext, err, tc.kind, tc.ext, tc.err)
		}
	}
}

func TestVideoKeys(t *testing.T) {
	video, poster := VideoKeys("3fab", time.Date(2026, 12, 1, 3, 0, 0, 0, time.FixedZone("WIB", 7*3600)))
	// Inside the prefixes the media host serves anonymously: video/hls/* and poster/*.
	if video != "video/hls/2026/11/3fab.mp4" || poster != "poster/2026/11/3fab.jpg" {
		t.Fatalf("%s %s", video, poster)
	}
}

func TestCheckMediaMix(t *testing.T) {
	ok := [][]string{nil, {MediaKindPhoto}, {MediaKindPhoto, MediaKindPhoto, MediaKindPhoto, MediaKindPhoto}, {MediaKindVideo}}
	for _, kinds := range ok {
		if err := CheckMediaMix(kinds); err != nil {
			t.Errorf("%v: %v", kinds, err)
		}
	}
	bad := [][]string{{MediaKindVideo, MediaKindPhoto}, {MediaKindPhoto, MediaKindVideo}, {MediaKindVideo, MediaKindVideo}}
	for _, kinds := range bad {
		if err := CheckMediaMix(kinds); !errors.Is(err, ErrMediaMixNotAllowed) {
			t.Errorf("%v: err = %v, want ErrMediaMixNotAllowed", kinds, err)
		}
	}
}

func TestVideoDurationAllowed(t *testing.T) {
	for ms, want := range map[int]bool{0: false, 999: false, 1000: true, 300000: true, 300001: false} {
		if got := VideoDurationAllowed(ms); got != want {
			t.Errorf("%d: got %v want %v", ms, got, want)
		}
	}
}

func TestIsReel(t *testing.T) {
	cases := []struct {
		w, h, ms int
		want     bool
	}{
		{720, 1280, 20000, true},
		{720, 1280, 180000, true},
		{720, 1280, 180001, false},
		{1280, 720, 20000, false},
		{720, 720, 20000, false},
	}
	for _, c := range cases {
		if got := IsReel(c.w, c.h, c.ms); got != c.want {
			t.Errorf("%+v: got %v", c, got)
		}
	}
}

func TestSniffVideo(t *testing.T) {
	if !SniffVideo([]byte("\x00\x00\x00\x20ftypisom")) || !SniffVideo([]byte("\x00\x00\x00\x14ftypqt  ")) {
		t.Fatal("mp4/mov not detected")
	}
	if SniffVideo([]byte("\xFF\xD8\xFF\xE0xxxxxxxx")) || SniffVideo([]byte("ftyp")) {
		t.Fatal("non-video detected")
	}
}
