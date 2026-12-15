//go:build integration

package repository

import (
	"testing"
	"time"
)

func TestNotifyRepository_Lookups(t *testing.T) {
	f := newPostFixture(t)
	owner, actor, other := f.user("active"), f.user("active"), f.user("active")
	post := f.seed(owner, time.Now())
	ir, rr, nr := newInteractionRepo(f), NewRelationRepository(f.db), NewNotifyRepository(f.db)
	cm := f.comment(ir, post, actor, nil, "hello")

	if got, err := nr.PostOwner(f.ctx, post); err != nil || got != owner {
		t.Fatalf("PostOwner = %q %v, want %q", got, err, owner)
	}
	if got, err := nr.PostOwner(f.ctx, "99999999-9999-4999-8999-999999999999"); err != nil || got != "" {
		t.Fatalf("unknown post owner = %q %v", got, err)
	}
	org := f.pageOrg(f.regionCodes(1)...)
	pagePost := f.pagePost(org, f.user("active"), "page post")
	if got, err := nr.PostOwner(f.ctx, pagePost.ID); err != nil || got != "" {
		t.Fatalf("page post owner = %q %v, want empty", got, err)
	}
	if got, err := nr.CommentAuthor(f.ctx, cm.ID); err != nil || got != actor {
		t.Fatalf("CommentAuthor = %q %v", got, err)
	}

	if blocked, err := nr.HasBlockOrMute(f.ctx, owner, actor); err != nil || blocked {
		t.Fatalf("clean pair = %v %v", blocked, err)
	}
	now := time.Now().UTC()
	if err := rr.Mute(f.ctx, owner, actor, now); err != nil {
		t.Fatal(err)
	}
	if blocked, err := nr.HasBlockOrMute(f.ctx, owner, actor); err != nil || !blocked {
		t.Fatalf("owner muted actor = %v %v", blocked, err)
	}
	// Mute is one-way: muting does not silence the muter towards the muted user.
	if blocked, err := nr.HasBlockOrMute(f.ctx, actor, owner); err != nil || blocked {
		t.Fatalf("actor->owner after owner muted = %v %v", blocked, err)
	}
	if err := rr.Block(f.ctx, other, owner, now); err != nil {
		t.Fatal(err)
	}
	for _, pair := range [][2]string{{owner, other}, {other, owner}} {
		if blocked, err := nr.HasBlockOrMute(f.ctx, pair[0], pair[1]); err != nil || !blocked {
			t.Fatalf("block pair %v = %v %v", pair, blocked, err)
		}
	}
}
