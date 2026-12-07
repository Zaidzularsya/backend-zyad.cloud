package domain

import (
	"errors"
	"fmt"
	"time"
)

// Media kinds (social_media_objects.kind).
const (
	MediaKindPhoto = "photo"
	MediaKindVideo = "video"
	// MediaKindDMPhoto is a private direct-message photo: processed like a
	// photo but never attached to a post and never given a public URL.
	MediaKindDMPhoto = "dm_photo"
)

// Video limits (Threads/TikTok-style short video).
const (
	MaxVideoBytes = 300 << 20
	// MinVideoDurationMS..MaxVideoDurationMS is the accepted source duration.
	MinVideoDurationMS = 1000
	MaxVideoDurationMS = 5 * 60 * 1000
	// MaxReelDurationMS: a vertical video up to this long also shows in Reels.
	MaxReelDurationMS = 3 * 60 * 1000
)

var (
	ErrMediaMixNotAllowed = errors.New("a post holds photos or one video, not both")
	ErrVideoTooLarge      = errors.New("video size out of range")
)

// UploadSpec maps a declared content type to the media kind and source file
// extension, and checks the declared size against that kind's limit. Video
// types are refused as unsupported while video is disabled.
func UploadSpec(contentType string, size int64, videoEnabled bool) (kind, ext string, err error) {
	switch contentType {
	case "video/mp4", "video/quicktime":
		if !videoEnabled {
			return "", "", ErrUnsupportedMediaType
		}
		if size < 1 || size > MaxVideoBytes {
			return "", "", ErrVideoTooLarge
		}
		if contentType == "video/mp4" {
			return MediaKindVideo, "mp4", nil
		}
		return MediaKindVideo, "mov", nil
	}
	ext, err = PhotoExtension(contentType, size)
	if err != nil {
		return "", "", err
	}
	return MediaKindPhoto, ext, nil
}

// VideoKeys builds the transcoded video and poster keys using the UTC
// year/month of at (the same month as the source key). They sit under the
// prefixes the media host serves anonymously (video/hls/* and poster/*); any
// other prefix is refused with 403.
func VideoKeys(mediaID string, at time.Time) (video, poster string) {
	u := at.UTC()
	ym := fmt.Sprintf("%04d/%02d", u.Year(), int(u.Month()))
	return fmt.Sprintf("video/hls/%s/%s.mp4", ym, mediaID), fmt.Sprintf("poster/%s/%s.jpg", ym, mediaID)
}

// CheckMediaMix enforces "1-4 photos or exactly 1 video" on the kinds of a
// post's media in order. The photo count limit is checked by NormalizePostBody.
func CheckMediaMix(kinds []string) error {
	for _, k := range kinds {
		if k == MediaKindVideo && len(kinds) > 1 {
			return ErrMediaMixNotAllowed
		}
	}
	return nil
}

// VideoDurationAllowed reports whether a source duration is within 1 s..5 min.
func VideoDurationAllowed(ms int) bool {
	return ms >= MinVideoDurationMS && ms <= MaxVideoDurationMS
}

// IsReel reports whether a processed video qualifies for Reels: vertical and
// at most 3 minutes.
func IsReel(width, height, durationMS int) bool {
	return height > width && durationMS > 0 && durationMS <= MaxReelDurationMS
}

// SniffVideo detects an ISO base media file (MP4/MOV): an "ftyp" box first.
func SniffVideo(head []byte) bool {
	return len(head) >= 8 && string(head[4:8]) == "ftyp"
}
