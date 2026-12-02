package repository

import "testing"

func TestBlockedPairSQL(t *testing.T) {
	got := blockedPairSQL("$1::uuid", "p.author_user_id")
	want := "NOT EXISTS (SELECT 1 FROM social_blocks b WHERE " +
		"(b.blocker_user_id = $1::uuid AND b.blocked_user_id = p.author_user_id) OR " +
		"(b.blocker_user_id = p.author_user_id AND b.blocked_user_id = $1::uuid))"
	if got != want {
		t.Fatalf("blockedPairSQL =\n%s\nwant\n%s", got, want)
	}
}

func TestMutedSQL(t *testing.T) {
	got := mutedSQL("$1::uuid", "p.author_user_id")
	want := "NOT EXISTS (SELECT 1 FROM social_mutes m WHERE m.muter_user_id = $1::uuid AND m.muted_user_id = p.author_user_id)"
	if got != want {
		t.Fatalf("mutedSQL =\n%s\nwant\n%s", got, want)
	}
}
