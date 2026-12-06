package config

import (
	"strings"
	"testing"
)

func TestSocialFeedConfigValidate(t *testing.T) {
	if err := (SocialFeedConfig{}).Validate(); err != nil {
		t.Fatalf("flag off harus nil, got %v", err)
	}
	full := SocialFeedConfig{Enabled: true, MediaBaseURL: "https://m.example.test/v/dev", LinkSecret: "s"}
	full.Storage.Endpoint, full.Storage.Bucket, full.Storage.AccessKey, full.Storage.SecretKey = "e", "b", "a", "k"
	if err := full.Validate(); err != nil {
		t.Fatalf("lengkap harus nil, got %v", err)
	}
	noSecret := full
	noSecret.LinkSecret = ""
	err := noSecret.Validate()
	if err == nil || !strings.Contains(err.Error(), "SOCIAL_MEDIA_LINK_SECRET") {
		t.Fatalf("err = %v, want mention SOCIAL_MEDIA_LINK_SECRET", err)
	}
}

func TestLoadSocialFeedDefaults(t *testing.T) {
	for _, k := range []string{"SOCIAL_FEED_ENABLED", "SOCIAL_STORAGE_REGION", "SOCIAL_MEDIA_USER_QUOTA_BYTES", "SOCIAL_MEDIA_TOTAL_CAP_BYTES", "SOCIAL_VIPS_BIN"} {
		t.Setenv(k, "")
	}
	f := LoadSocial("http://f", "jwt").Feed
	if f.Enabled || f.Storage.Region != "us-east-1" || !f.Storage.UsePathStyle || f.Storage.PresignExpiry.Minutes() != 15 ||
		f.UserQuotaBytes != 1073741824 || f.TotalCapBytes != 42949672960 || f.VipsBin != "vipsthumbnail" {
		t.Fatalf("Feed = %+v", f)
	}
}

func TestSocialFeedConfigValidateMediaBaseURL(t *testing.T) {
	base := SocialFeedConfig{Enabled: true, LinkSecret: "s"}
	base.Storage.Endpoint, base.Storage.Bucket, base.Storage.AccessKey, base.Storage.SecretKey = "e", "b", "a", "k"
	for _, bad := range []string{"media.example.test/v/dev", "http://m.example.test/v/dev", "https://m.example.test", "https://m.example.test/", "https:///v/dev"} {
		c := base
		c.MediaBaseURL = bad
		err := c.Validate()
		if err == nil || !strings.Contains(err.Error(), "SOCIAL_MEDIA_BASE_URL") {
			t.Fatalf("MediaBaseURL %q: err = %v, want SOCIAL_MEDIA_BASE_URL error", bad, err)
		}
	}
	ok := base
	ok.MediaBaseURL = "https://m.example.test/v/dev/"
	if err := ok.Validate(); err != nil {
		t.Fatalf("valid base URL rejected: %v", err)
	}
}

func TestSocialConfigValidateAppLinks(t *testing.T) {
	cases := []struct {
		name, android, ios string
		wantErr            string
	}{
		{"empty ok", "", "", ""},
		{"play store ok", "https://play.google.com/store/apps/details?id=x", "https://apps.apple.com/app/id1", ""},
		{"http android rejected", "http://x", "", "SOCIAL_APP_ANDROID_URL"},
		{"relative ios rejected", "", "/app", "SOCIAL_APP_IOS_URL"},
		{"javascript rejected", "javascript:alert(1)", "", "SOCIAL_APP_ANDROID_URL"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := (SocialConfig{AppAndroidURL: c.android, AppIOSURL: c.ios}).Validate()
			if c.wantErr == "" {
				if err != nil {
					t.Fatalf("err = %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), c.wantErr) {
				t.Fatalf("err = %v, want %s", err, c.wantErr)
			}
		})
	}
}

func TestLoadSocialAppLinks(t *testing.T) {
	t.Setenv("SOCIAL_APP_ANDROID_URL", " https://play.google.com/store/apps/details?id=x ")
	t.Setenv("SOCIAL_APP_IOS_URL", "")
	s := LoadSocial("http://f", "jwt")
	if s.AppAndroidURL != "https://play.google.com/store/apps/details?id=x" || s.AppIOSURL != "" {
		t.Fatalf("social = %+v", s)
	}
}

func TestLoadSocialVideoConfig(t *testing.T) {
	for _, k := range []string{"SOCIAL_VIDEO_ENABLED", "SOCIAL_FFMPEG_BIN", "SOCIAL_FFPROBE_BIN"} {
		t.Setenv(k, "")
	}
	f := LoadSocial("http://f", "jwt").Feed
	if f.VideoEnabled || f.FfmpegBin != "ffmpeg" || f.FfprobeBin != "ffprobe" {
		t.Fatalf("defaults: enabled=%v ffmpeg=%q ffprobe=%q", f.VideoEnabled, f.FfmpegBin, f.FfprobeBin)
	}
	t.Setenv("SOCIAL_VIDEO_ENABLED", "true")
	t.Setenv("SOCIAL_FFMPEG_BIN", "/opt/ff/ffmpeg")
	t.Setenv("SOCIAL_FFPROBE_BIN", "/opt/ff/ffprobe")
	f = LoadSocial("http://f", "jwt").Feed
	if !f.VideoEnabled || f.FfmpegBin != "/opt/ff/ffmpeg" || f.FfprobeBin != "/opt/ff/ffprobe" {
		t.Fatalf("set: %+v", f)
	}
}
