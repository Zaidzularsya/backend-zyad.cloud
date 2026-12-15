//go:build integration

package repository

import (
	"errors"
	"testing"
	"time"

	"zyad.cloud/internal/modules/social/domain"
)

func (f *postFixture) setPostModeration(postID, state string) {
	f.t.Helper()
	if _, err := f.db.Exec(f.ctx, `UPDATE social_posts SET moderation_state = $2 WHERE id = $1::uuid`, postID, state); err != nil {
		f.t.Fatalf("set post moderation: %v", err)
	}
}

func (f *postFixture) setCommentModeration(commentID, state string) {
	f.t.Helper()
	if _, err := f.db.Exec(f.ctx, `UPDATE social_comments SET moderation_state = $2 WHERE id = $1::uuid`, commentID, state); err != nil {
		f.t.Fatalf("set comment moderation: %v", err)
	}
}

// suspend writes an active suspension row; until may be nil (no end) or in the past (lapsed).
func (f *postFixture) suspend(user string, until *time.Time) {
	f.t.Helper()
	if _, err := f.db.Exec(f.ctx, `
		INSERT INTO social_user_states (user_id, state, reason, until) VALUES ($1::uuid, 'suspended', 'test', $2)
		ON CONFLICT (user_id) DO UPDATE SET state = 'suspended', until = EXCLUDED.until`, user, until); err != nil {
		f.t.Fatalf("suspend: %v", err)
	}
}

func (f *postFixture) unsuspend(user string) {
	f.t.Helper()
	if _, err := f.db.Exec(f.ctx, `UPDATE social_user_states SET state = 'active' WHERE user_id = $1::uuid`, user); err != nil {
		f.t.Fatalf("unsuspend: %v", err)
	}
}

func idsOf(views []domain.PostView) map[string]bool {
	out := map[string]bool{}
	for _, v := range views {
		out[v.ID] = true
	}
	return out
}

// allTabsHave reports presence of postID in the global, following and region feed of viewer.
func (f *postFixture) allTabsHave(viewer, postID string) (global, following, region bool) {
	f.t.Helper()
	for scope, dst := range map[domain.FeedScope]*bool{domain.ScopeGlobal: &global, domain.ScopeFollowing: &following, domain.ScopeRegion: &region} {
		views, err := f.repo.ListFeed(f.ctx, viewer, scope, nil, 50)
		if err != nil {
			f.t.Fatal(err)
		}
		*dst = idsOf(views)[postID]
	}
	return
}

func TestModerationVisibility(t *testing.T) {
	f := newPostFixture(t)
	ir := newInteractionRepo(f)
	sr := NewSaveRepository(f.db)
	author, viewer := f.user("active"), f.user("active")
	region, _ := f.twoRegions()
	f.setRegion(viewer, region)
	f.setRegion(author, region)
	if _, err := NewRelationRepository(f.db).Follow(f.ctx, viewer, author, time.Now()); err != nil {
		t.Fatal(err)
	}
	post := f.seed(author, time.Now().UTC())
	f.tagRegion(post, region)
	if _, err := ir.Like(f.ctx, post, viewer, time.Now()); err != nil {
		t.Fatal(err)
	}
	f.comment(ir, post, viewer, nil, "hello")
	if _, err := sr.Save(f.ctx, viewer, post, time.Now()); err != nil {
		t.Fatal(err)
	}
	if g, fo, r := f.allTabsHave(viewer, post); !g || !fo || !r {
		t.Fatalf("visible post tabs = %v %v %v; want all true", g, fo, r)
	}

	f.setPostModeration(post, "hidden_pending_review")

	if g, fo, r := f.allTabsHave(viewer, post); g || fo || r {
		t.Fatalf("hidden post tabs = %v %v %v; want all false", g, fo, r)
	}
	if _, err := f.repo.Get(f.ctx, post, viewer); !errors.Is(err, domain.ErrPostNotFound) {
		t.Fatalf("Get(viewer) = %v; want ErrPostNotFound", err)
	}
	if _, err := ir.Like(f.ctx, post, viewer, time.Now()); !errors.Is(err, domain.ErrPostNotFound) {
		t.Fatalf("Like = %v; want ErrPostNotFound", err)
	}
	if _, err := ir.CreateComment(f.ctx, domain.Comment{PostID: post, AuthorUserID: viewer, Body: "x", CreatedAt: time.Now()}); !errors.Is(err, domain.ErrPostNotFound) {
		t.Fatalf("CreateComment = %v; want ErrPostNotFound", err)
	}
	if _, err := ir.ListComments(f.ctx, post, viewer, nil, 10); !errors.Is(err, domain.ErrPostNotFound) {
		t.Fatalf("ListComments = %v; want ErrPostNotFound", err)
	}
	if _, err := sr.Save(f.ctx, viewer, post, time.Now()); !errors.Is(err, domain.ErrPostNotFound) {
		t.Fatalf("Save = %v; want ErrPostNotFound", err)
	}
	if got := f.savedIDs(viewer, nil, 10); len(got) != 0 {
		t.Fatalf("saved list = %v; want empty", got)
	}
	if ok, err := f.repo.IsVisible(f.ctx, post); err != nil || ok {
		t.Fatalf("IsVisible = %v, %v; want false", ok, err)
	}

	// The author still sees the post, flagged with its moderation state.
	got, err := f.repo.Get(f.ctx, post, author)
	if err != nil || got.ModerationState != "hidden_pending_review" {
		t.Fatalf("Get(author) = %+v, %v; want hidden_pending_review", got, err)
	}
	mine, err := f.repo.ListByAuthor(f.ctx, author, nil, 10)
	if err != nil || !idsOf(mine)[post] {
		t.Fatalf("ListByAuthor missing hidden post: %v %v", idsOf(mine), err)
	}

	// Removed: gone for everyone, the author included.
	f.setPostModeration(post, "removed")
	if _, err := f.repo.Get(f.ctx, post, author); !errors.Is(err, domain.ErrPostNotFound) {
		t.Fatalf("Get(author) removed = %v; want ErrPostNotFound", err)
	}
	mine, err = f.repo.ListByAuthor(f.ctx, author, nil, 10)
	if err != nil || idsOf(mine)[post] {
		t.Fatalf("ListByAuthor still lists removed post: %v %v", idsOf(mine), err)
	}
	if g, _, _ := f.allTabsHave(author, post); g {
		t.Fatal("author's own feed still lists the removed post")
	}

	// Restored: back everywhere.
	f.setPostModeration(post, "visible")
	if g, fo, r := f.allTabsHave(viewer, post); !g || !fo || !r {
		t.Fatalf("restored tabs = %v %v %v", g, fo, r)
	}
}

func TestRemovedCommentIsPlaceholder(t *testing.T) {
	f := newPostFixture(t)
	ir := newInteractionRepo(f)
	author, commenter, replier := f.user("active"), f.user("active"), f.user("active")
	post := f.seed(author, time.Now().UTC())
	top := f.comment(ir, post, commenter, nil, "bad words")
	f.comment(ir, post, replier, &top.ID, "reply")
	lone := f.comment(ir, post, commenter, nil, "alone")

	f.setCommentModeration(top.ID, "removed")
	f.setCommentModeration(lone.ID, "removed")

	page, err := ir.ListComments(f.ctx, post, replier, nil, 10)
	if err != nil {
		t.Fatal(err)
	}
	// Same rule as a deleted comment: shown only while it still has replies.
	if len(page) != 1 || page[0].ID != top.ID {
		t.Fatalf("comments = %+v; want only the removed parent with a reply", page)
	}
	c := page[0]
	if !c.Deleted || !c.RemovedByModerator || c.Body != "" || c.AuthorUserID != "" || c.Author.Name != "" || c.IsMine {
		t.Fatalf("removed placeholder = %+v", c)
	}
	if len(c.Replies) != 1 {
		t.Fatalf("replies = %d; want 1", len(c.Replies))
	}
}

func TestSuspendHidesContent(t *testing.T) {
	f := newPostFixture(t)
	ir := newInteractionRepo(f)
	pr := NewProfileRepository(f.db)
	a, viewer, other := f.user("active"), f.user("active"), f.user("active")
	region, _ := f.twoRegions()
	f.setRegion(viewer, region)
	if _, err := NewRelationRepository(f.db).Follow(f.ctx, viewer, a, time.Now()); err != nil {
		t.Fatal(err)
	}
	f.setUsername(a, "su"+f.user("active")[:8])
	postA := f.seed(a, time.Now().UTC())
	f.tagRegion(postA, region)
	postOther := f.seed(other, time.Now().UTC())
	cA := f.comment(ir, postOther, a, nil, "from a")
	f.comment(ir, postOther, a, &cA.ID, "a reply to self")
	cOther := f.comment(ir, postOther, other, nil, "from other")
	repA := f.comment(ir, postOther, a, &cOther.ID, "a reply")
	f.comment(ir, postOther, viewer, &cOther.ID, "viewer reply")
	if _, err := ir.Like(f.ctx, postA, viewer, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := NewSaveRepository(f.db).Save(f.ctx, viewer, postA, time.Now()); err != nil {
		t.Fatal(err)
	}

	f.suspend(a, nil)

	if g, fo, r := f.allTabsHave(viewer, postA); g || fo || r {
		t.Fatalf("suspended author's post tabs = %v %v %v; want all false", g, fo, r)
	}
	if _, err := f.repo.Get(f.ctx, postA, viewer); !errors.Is(err, domain.ErrPostNotFound) {
		t.Fatalf("Get = %v; want ErrPostNotFound", err)
	}
	if got := f.savedIDs(viewer, nil, 10); len(got) != 0 {
		t.Fatalf("saved list = %v; want empty", got)
	}
	if _, err := pr.GetProfile(f.ctx, a, viewer); !errors.Is(err, domain.ErrSocialUserNotFound) {
		t.Fatalf("GetProfile = %v; want ErrSocialUserNotFound", err)
	}
	if _, err := pr.ListUserPosts(f.ctx, a, viewer, nil, 10); !errors.Is(err, domain.ErrSocialUserNotFound) {
		t.Fatalf("ListUserPosts = %v; want ErrSocialUserNotFound", err)
	}

	// Comments of the suspended user vanish for everyone, counts included.
	page, err := ir.ListComments(f.ctx, postOther, viewer, nil, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(page) != 1 || page[0].ID != cOther.ID {
		t.Fatalf("comments = %+v; want only other's comment", page)
	}
	if len(page[0].Replies) != 1 || page[0].Replies[0].AuthorUserID != viewer {
		t.Fatalf("replies = %+v; want only viewer's reply", page[0].Replies)
	}
	if page[0].ReplyCount != 1 {
		t.Fatalf("reply_count = %d; want 1 (suspended reply excluded)", page[0].ReplyCount)
	}
	if _, err := ir.GetComment(f.ctx, cA.ID, viewer); !errors.Is(err, domain.ErrCommentNotFound) {
		t.Fatalf("GetComment(suspended) = %v; want ErrCommentNotFound", err)
	}
	if _, err := ir.GetComment(f.ctx, repA.ID, viewer); !errors.Is(err, domain.ErrCommentNotFound) {
		t.Fatalf("GetComment(suspended reply) = %v; want ErrCommentNotFound", err)
	}
	replies, err := ir.ListReplies(f.ctx, cOther.ID, viewer, nil, 10)
	if err != nil || len(replies) != 1 {
		t.Fatalf("ListReplies = %+v, %v; want 1", replies, err)
	}
	pv, err := f.repo.Get(f.ctx, postOther, viewer)
	if err != nil || pv.CommentCount != 2 {
		t.Fatalf("comment_count = %d, %v; want 2 (other + viewer reply)", pv.CommentCount, err)
	}

	// A lapsed suspension no longer hides anything; unsuspend restores too.
	past := time.Now().Add(-time.Hour)
	f.suspend(a, &past)
	if g, fo, r := f.allTabsHave(viewer, postA); !g || !fo || !r {
		t.Fatalf("lapsed suspension tabs = %v %v %v; want all true", g, fo, r)
	}
	f.suspend(a, nil)
	f.unsuspend(a)
	if _, err := pr.GetProfile(f.ctx, a, viewer); err != nil {
		t.Fatalf("GetProfile after unsuspend: %v", err)
	}
	if pv, err := f.repo.Get(f.ctx, postOther, viewer); err != nil || pv.CommentCount != 5 {
		t.Fatalf("comment_count after unsuspend = %d, %v; want 5", pv.CommentCount, err)
	}
}

func TestSuspendKeepsPagePosts(t *testing.T) {
	f := newPostFixture(t)
	viewer, staff := f.user("active"), f.user("active")
	org := f.pageOrg(f.regionCodes(1)...)
	pagePost := f.pagePost(org, staff, "official")
	personal := f.seed(staff, time.Now().UTC())

	f.suspend(staff, nil)

	if ok, err := f.repo.IsVisible(f.ctx, pagePost.ID); err != nil || !ok {
		t.Fatalf("page post IsVisible = %v, %v; want true", ok, err)
	}
	if ok, err := f.repo.IsVisible(f.ctx, personal); err != nil || ok {
		t.Fatalf("personal post IsVisible = %v, %v; want false", ok, err)
	}
	views, err := f.repo.ListFeed(f.ctx, viewer, domain.ScopeGlobal, nil, 50)
	if err != nil {
		t.Fatal(err)
	}
	if ids := idsOf(views); !ids[pagePost.ID] || ids[personal] {
		t.Fatalf("global feed = %v; want page post only", ids)
	}
	if _, err := f.repo.Get(f.ctx, pagePost.ID, viewer); err != nil {
		t.Fatalf("Get page post: %v", err)
	}
}

func TestUserStateIsSuspended(t *testing.T) {
	f := newPostFixture(t)
	r := NewUserStateRepository(f.db)
	u := f.user("active")
	now := time.Now().UTC()
	check := func(want bool, label string) {
		t.Helper()
		got, err := r.IsSuspended(f.ctx, u, now)
		if err != nil || got != want {
			t.Fatalf("%s: IsSuspended = %v, %v; want %v", label, got, err, want)
		}
	}
	check(false, "no row")
	f.suspend(u, nil)
	check(true, "open-ended")
	future := now.Add(time.Hour)
	f.suspend(u, &future)
	check(true, "until in the future")
	past := now.Add(-time.Hour)
	f.suspend(u, &past)
	check(false, "until in the past")
	f.suspend(u, nil)
	f.unsuspend(u)
	check(false, "active")
}
