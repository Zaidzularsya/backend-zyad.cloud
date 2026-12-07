package app

import (
	"testing"

	"zyad.cloud/internal/config"
)

func TestBuildMessagingFeedDisabledHasBusButNoRoutes(t *testing.T) {
	mod, err := buildMessaging(nil, nil, config.SocialFeedConfig{}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if mod.Handlers.DM != nil {
		t.Fatal("DM handler must be nil when the feed is disabled (routes absent)")
	}
	if mod.Bus == nil {
		t.Fatal("bus must always be built for later consumers")
	}
}
