package app

import (
	"context"
	"testing"

	"zyad.cloud/internal/config"
	"zyad.cloud/internal/platform/storage"
)

func TestBuildSocialFeedRespectsFlag(t *testing.T) {
	// Flag off: no handler and no S3 provider, even with empty SOCIAL_STORAGE_*.
	h, ih, eh, rh, ph, sh, _, err := buildSocialFeed(nil, nil, config.SocialFeedConfig{}, nil, nil)
	if err != nil || h != nil || ih != nil || eh != nil || rh != nil || ph != nil || sh != nil {
		t.Fatalf("flag off: handler=%v interactions=%v events=%v relations=%v err=%v", h, ih, eh, rh, err)
	}

	on := config.SocialFeedConfig{
		Enabled:      true,
		Storage:      storage.S3Config{Endpoint: "https://s3.example.test", Bucket: "b", AccessKey: "a", SecretKey: "k"},
		MediaBaseURL: "https://media.example.test/v/dev", LinkSecret: "s",
		UserQuotaBytes: 1 << 30, TotalCapBytes: 5 << 30,
	}
	h, ih, eh, rh, ph, sh, _, err = buildSocialFeed(nil, nil, on, nil, nil)
	if err != nil || h == nil || ih == nil || eh == nil || rh == nil || ph == nil || sh == nil {
		t.Fatalf("flag on: handler=%v interactions=%v events=%v relations=%v err=%v", h, ih, eh, rh, err)
	}

	broken := on
	broken.Storage.Bucket = ""
	if _, _, _, _, _, _, _, err := buildSocialFeed(nil, nil, broken, nil, nil); err == nil {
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

func TestNewSocialFeedWorkerRespectsFlag(t *testing.T) {
	w, err := NewSocialFeedWorker(nil, config.SocialFeedConfig{}, nil)
	if err != nil || w != nil {
		t.Fatalf("flag off: worker=%v err=%v", w, err)
	}

	on := config.SocialFeedConfig{
		Enabled:      true,
		Storage:      storage.S3Config{Endpoint: "https://s3.example.test", Bucket: "b", AccessKey: "a", SecretKey: "k"},
		MediaBaseURL: "https://media.example.test/v/dev", LinkSecret: "s", VipsBin: "vipsthumbnail",
	}
	w, err = NewSocialFeedWorker(nil, on, nil)
	if err != nil || w == nil || w.Processor == nil || w.Janitor == nil {
		t.Fatalf("flag on: worker=%+v err=%v", w, err)
	}

	broken := on
	broken.LinkSecret = ""
	if _, err := NewSocialFeedWorker(nil, broken, nil); err == nil {
		t.Fatal("flag on with invalid config must fail")
	}
}

func TestNewSocialPartitionMaintainerAlwaysBuilds(t *testing.T) {
	if NewSocialPartitionMaintainer(nil) == nil {
		t.Fatal("partition maintainer must not depend on the feed flag")
	}
}
