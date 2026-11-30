package app

import (
	"context"
	"testing"

	"zyad.cloud/internal/config"
	"zyad.cloud/internal/platform/storage"
)

func TestBuildSocialFeedRespectsFlag(t *testing.T) {
	// Flag off: no handler and no S3 provider, even with empty SOCIAL_STORAGE_*.
	h, ih, eh, err := buildSocialFeed(nil, nil, config.SocialFeedConfig{})
	if err != nil || h != nil || ih != nil || eh != nil {
		t.Fatalf("flag off: handler=%v interactions=%v events=%v err=%v", h, ih, eh, err)
	}

	on := config.SocialFeedConfig{
		Enabled:      true,
		Storage:      storage.S3Config{Endpoint: "https://s3.example.test", Bucket: "b", AccessKey: "a", SecretKey: "k"},
		MediaBaseURL: "https://media.example.test/v/dev", LinkSecret: "s",
		UserQuotaBytes: 1 << 30, TotalCapBytes: 5 << 30,
	}
	h, ih, eh, err = buildSocialFeed(nil, nil, on)
	if err != nil || h == nil || ih == nil || eh == nil {
		t.Fatalf("flag on: handler=%v interactions=%v events=%v err=%v", h, ih, eh, err)
	}

	broken := on
	broken.Storage.Bucket = ""
	if _, _, _, err := buildSocialFeed(nil, nil, broken); err == nil {
		t.Fatal("flag on with incomplete storage must fail")
	}
}

func TestSocialFeedStorageSignsContentLength(t *testing.T) {
	provider, err := newSocialFeedStorage(storage.S3Config{Endpoint: "https://s3.example.test", Bucket: "b", AccessKey: "a", SecretKey: "k"})
	if err != nil {
		t.Fatal(err)
	}
	res, err := provider.PresignPut(context.Background(), "upload/2026/11/x.png", "image/png", 99)
	if err != nil {
		t.Fatal(err)
	}
	if res.Headers["Content-Length"] != "99" {
		t.Fatalf("social storage must sign Content-Length: %v", res.Headers)
	}
}
