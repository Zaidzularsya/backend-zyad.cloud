package app

import (
	"testing"

	"zyad.cloud/internal/config"
	"zyad.cloud/internal/platform/storage"
)

func TestBuildSocialFeedRespectsFlag(t *testing.T) {
	// Flag off: no handler and no S3 provider, even with empty SOCIAL_STORAGE_*.
	h, err := buildSocialFeed(nil, nil, config.SocialFeedConfig{})
	if err != nil || h != nil {
		t.Fatalf("flag off: handler=%v err=%v", h, err)
	}

	on := config.SocialFeedConfig{
		Enabled:      true,
		Storage:      storage.S3Config{Endpoint: "https://s3.example.test", Bucket: "b", AccessKey: "a", SecretKey: "k"},
		MediaBaseURL: "https://media.example.test/v/dev", LinkSecret: "s",
		UserQuotaBytes: 1 << 30, TotalCapBytes: 5 << 30,
	}
	h, err = buildSocialFeed(nil, nil, on)
	if err != nil || h == nil {
		t.Fatalf("flag on: handler=%v err=%v", h, err)
	}

	broken := on
	broken.Storage.Bucket = ""
	if _, err := buildSocialFeed(nil, nil, broken); err == nil {
		t.Fatal("flag on with incomplete storage must fail")
	}
}
