package app

import (
	"reflect"
	"testing"

	"zyad.cloud/internal/config"
)

func TestBuildMessagingFeedDisabledHasBusButNoRoutes(t *testing.T) {
	mod, err := buildMessaging(nil, nil, config.SocialFeedConfig{}, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if mod.Handlers.DM != nil || mod.Handlers.WS != nil {
		t.Fatal("DM and WS handlers must be nil when the feed is disabled (routes absent)")
	}
	if mod.Inbox != nil {
		t.Fatal("inbox must not be built when the feed is disabled")
	}
	if mod.Bus == nil {
		t.Fatal("bus must always be built for later consumers")
	}
}

func TestWSOriginPatterns(t *testing.T) {
	cases := []struct {
		frontend, primary string
		want              []string
	}{
		{"https://zyad.example", "zyad.example", []string{"zyad.example"}},
		{"https://App.Example:8443/", "example.org", []string{"app.example:8443", "example.org"}},
		{"", "example.org", []string{"example.org"}},
		{"http://localhost:3001", "", []string{"localhost:3001"}},
	}
	for _, tc := range cases {
		if got := wsOriginPatterns(tc.frontend, tc.primary); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("wsOriginPatterns(%q, %q) = %v, want %v", tc.frontend, tc.primary, got, tc.want)
		}
	}
}
