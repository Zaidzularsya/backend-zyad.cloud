//go:build integration

package repository

import (
	"testing"

	"zyad.cloud/internal/modules/social/domain"
	"zyad.cloud/internal/platform/database/testutil"
)

func (f *postFixture) setName(user, name string) {
	f.t.Helper()
	if _, err := f.db.Exec(f.ctx, `UPDATE users SET name = $2 WHERE id = $1::uuid`, user, name); err != nil {
		f.t.Fatalf("set name: %v", err)
	}
}

func searchIDs(t *testing.T, f *postFixture, viewer, q string) map[string]domain.UserSummary {
	t.Helper()
	got, err := NewProfileRepository(f.db).SearchUsers(f.ctx, viewer, q, 20)
	if err != nil {
		t.Fatalf("SearchUsers(%q): %v", q, err)
	}
	out := map[string]domain.UserSummary{}
	for _, u := range got {
		out[u.ID] = u
	}
	return out
}

func TestSearchUsers_ExcludesBlockedAndSuspendedAndSelf(t *testing.T) {
	f := newPostFixture(t)
	tag := "Zq" + testutil.UniqueCode("s")
	viewer, plain, blockedByMe, blocksMe, suspended, inactive := f.user("active"), f.user("active"), f.user("active"), f.user("active"), f.user("active"), f.user("suspended")
	for i, u := range []string{viewer, plain, blockedByMe, blocksMe, suspended, inactive} {
		f.setName(u, tag+" Person"+string(rune('A'+i)))
	}
	f.block(viewer, blockedByMe)
	f.block(blocksMe, viewer)
	if _, err := f.db.Exec(f.ctx, `INSERT INTO social_user_states (user_id, state, reason) VALUES ($1::uuid, 'suspended', 'test')`, suspended); err != nil {
		t.Fatalf("suspend: %v", err)
	}
	f.followEach(viewer, plain)

	got := searchIDs(t, f, viewer, tag)
	if len(got) != 1 || got[plain].ID != plain || !got[plain].FollowedByMe {
		t.Fatalf("results = %v, want only %s followed", got, plain)
	}
}

func TestSearchUsers_DoesNotMatchEmail(t *testing.T) {
	f := newPostFixture(t)
	viewer, target := f.user("active"), f.user("active")
	tag := "emailonly" + testutil.UniqueCode("e")
	f.setName(target, "Budi Santoso")
	if _, err := f.db.Exec(f.ctx, `UPDATE users SET email = $2 WHERE id = $1::uuid`, target, tag+"@x.test"); err != nil {
		t.Fatal(err)
	}
	if got := searchIDs(t, f, viewer, tag); len(got) != 0 {
		t.Fatalf("email matched: %v", got)
	}
	if got := searchIDs(t, f, viewer, "Santo"); got[target].ID != target {
		t.Fatalf("word-prefix of name not matched: %v", got)
	}
}

func TestSearchUsers_PrefixWordUsernameAndWildcardEscape(t *testing.T) {
	f := newPostFixture(t)
	viewer, byName, byWord, byUsername, noMatch := f.user("active"), f.user("active"), f.user("active"), f.user("active"), f.user("active")
	tag := "Kx" + testutil.UniqueCode("w")
	f.setName(byName, tag+" Alpha")
	f.setName(byWord, "Joko "+tag+"beta")
	f.setName(byUsername, "Someone Else")
	f.setUsername(byUsername, tag+"_user")
	f.setName(noMatch, "In"+tag+"side") // substring only: no match
	got := searchIDs(t, f, viewer, tag)
	if len(got) != 3 || got[byName].ID == "" || got[byWord].ID == "" || got[byUsername].ID == "" || got[noMatch].ID != "" {
		t.Fatalf("results = %v", got)
	}
	// % and _ are literals, not wildcards.
	for _, q := range []string{"%%", "__", "%" + tag[1:], tag[:2] + "_" + tag[3:]} {
		if got := searchIDs(t, f, viewer, q); len(got) != 0 {
			t.Fatalf("q=%q matched via wildcard: %v", q, got)
		}
	}
}

func (f *postFixture) followEach(follower, followee string) {
	f.t.Helper()
	if _, err := f.db.Exec(f.ctx, `INSERT INTO social_follows (follower_user_id, followee_user_id) VALUES ($1::uuid, $2::uuid)`, follower, followee); err != nil {
		f.t.Fatalf("insert follow: %v", err)
	}
}
