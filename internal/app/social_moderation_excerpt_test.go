package app

import "testing"

func TestModerationExcerptFallback(t *testing.T) {
	if got := moderationExcerpt("   "); got != "(tanpa teks)" {
		t.Fatalf("empty excerpt = %q", got)
	}
	if got := moderationExcerpt(" halo "); got != "halo" {
		t.Fatalf("excerpt = %q", got)
	}
}
