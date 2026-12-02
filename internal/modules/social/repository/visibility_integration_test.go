//go:build integration

package repository

import (
	"errors"
	"testing"
	"time"

	"zyad.cloud/internal/modules/social/domain"
)

func (f *postFixture) block(blocker, blocked string) {
	f.t.Helper()
	if _, err := f.db.Exec(f.ctx, `INSERT INTO social_blocks (blocker_user_id, blocked_user_id) VALUES ($1::uuid, $2::uuid)`, blocker, blocked); err != nil {
		f.t.Fatalf("insert block: %v", err)
	}
}

func (f *postFixture) feedHas(viewer, postID string) bool {
	f.t.Helper()
	items, err := f.repo.ListFeed(f.ctx, viewer, domain.ScopeGlobal, nil, 50)
	if err != nil {
		f.t.Fatal(err)
	}
	for _, it := range items {
		if it.ID == postID {
			return true
		}
	}
	return false
}

// A block in either direction hides A's post from B on every viewer-aware
// path; a third user C is unaffected.
func TestBlockHidesPostBothDirections(t *testing.T) {
	for _, dir := range []string{"viewer blocks author", "author blocks viewer"} {
		t.Run(dir, func(t *testing.T) {
			f := newPostFixture(t)
			r := newInteractionRepo(f)
			a, b, c := f.user("active"), f.user("active"), f.user("active")
			post := f.seed(a, time.Now())
			if !f.feedHas(b, post) {
				t.Fatal("before block B must see A's post")
			}
			if dir == "viewer blocks author" {
				f.block(b, a)
			} else {
				f.block(a, b)
			}

			if f.feedHas(b, post) {
				t.Fatal("ListFeed(B) still contains A's post")
			}
			if _, err := f.repo.Get(f.ctx, post, b); !errors.Is(err, domain.ErrPostNotFound) {
				t.Fatalf("Get(B) err = %v; want ErrPostNotFound", err)
			}
			if _, err := r.Like(f.ctx, post, b, time.Now()); !errors.Is(err, domain.ErrPostNotFound) {
				t.Fatalf("Like(B) err = %v; want ErrPostNotFound", err)
			}
			if _, err := r.Unlike(f.ctx, post, b); !errors.Is(err, domain.ErrPostNotFound) {
				t.Fatalf("Unlike(B) err = %v; want ErrPostNotFound", err)
			}
			if _, err := r.CreateComment(f.ctx, domain.Comment{PostID: post, AuthorUserID: b, Body: "x", CreatedAt: time.Now()}); !errors.Is(err, domain.ErrPostNotFound) {
				t.Fatalf("CreateComment(B) err = %v; want ErrPostNotFound", err)
			}
			if _, err := r.ListComments(f.ctx, post, b, nil, 10); !errors.Is(err, domain.ErrPostNotFound) {
				t.Fatalf("ListComments(B) err = %v; want ErrPostNotFound", err)
			}

			// Third user still sees and can interact; the author still sees own post.
			if !f.feedHas(c, post) {
				t.Fatal("ListFeed(C) must contain A's post")
			}
			if _, err := f.repo.Get(f.ctx, post, c); err != nil {
				t.Fatalf("Get(C): %v", err)
			}
			if n, err := r.Like(f.ctx, post, c, time.Now()); err != nil || n != 1 {
				t.Fatalf("Like(C) = %d, %v", n, err)
			}
			cm := f.comment(r, post, c, nil, "c")
			if _, err := r.ListComments(f.ctx, post, c, nil, 10); err != nil {
				t.Fatalf("ListComments(C): %v", err)
			}
			if _, err := r.GetComment(f.ctx, cm.ID, b); !errors.Is(err, domain.ErrCommentNotFound) {
				t.Fatalf("GetComment(B) on hidden post err = %v; want ErrCommentNotFound", err)
			}
			if _, err := r.ListReplies(f.ctx, cm.ID, b, nil, 10); !errors.Is(err, domain.ErrCommentNotFound) {
				t.Fatalf("ListReplies(B) on hidden post err = %v; want ErrCommentNotFound", err)
			}
			if _, err := f.repo.Get(f.ctx, post, a); err != nil {
				t.Fatalf("Get(A own): %v", err)
			}
		})
	}
}

// Comments/replies written by a two-way blocked user are hidden from the
// viewer; counters stay global.
func TestCommentsHideBlockedAuthors(t *testing.T) {
	f := newPostFixture(t)
	r := newInteractionRepo(f)
	a, b, c := f.user("active"), f.user("active"), f.user("active")
	post := f.seed(f.user("active"), time.Now())

	parent := f.comment(r, post, c, nil, "parent")
	reply := f.comment(r, post, b, &parent.ID, "from B")
	bTop := f.comment(r, post, b, nil, "B top")
	f.block(a, b)

	page, err := r.ListComments(f.ctx, post, a, nil, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(page) != 1 || page[0].ID != parent.ID {
		t.Fatalf("ListComments(A) = %+v; want only C's parent", page)
	}
	if page[0].ReplyCount != 1 || len(page[0].Replies) != 0 {
		t.Fatalf("parent reply_count = %d replies = %+v; want 1 / none", page[0].ReplyCount, page[0].Replies)
	}
	replies, err := r.ListReplies(f.ctx, parent.ID, a, nil, 10)
	if err != nil || len(replies) != 0 {
		t.Fatalf("ListReplies(A) = %+v, %v; want empty", replies, err)
	}
	if _, err := r.GetComment(f.ctx, reply.ID, a); !errors.Is(err, domain.ErrCommentNotFound) {
		t.Fatalf("GetComment(A, B's reply) err = %v; want ErrCommentNotFound", err)
	}
	if _, err := r.ListReplies(f.ctx, bTop.ID, a, nil, 10); !errors.Is(err, domain.ErrCommentNotFound) {
		t.Fatalf("ListReplies(A) under B's comment err = %v; want ErrCommentNotFound", err)
	}
	if _, err := r.CreateComment(f.ctx, domain.Comment{PostID: post, AuthorUserID: a, ParentCommentID: &bTop.ID, Body: "x", CreatedAt: time.Now()}); !errors.Is(err, domain.ErrCommentParentInvalid) {
		t.Fatalf("A replying to B's comment err = %v; want ErrCommentParentInvalid", err)
	}
	if _, cnt := f.counts(post); cnt != 3 {
		t.Fatalf("comment_count = %d; want 3 (global)", cnt)
	}

	// C (not blocked) sees everything, including B's reply among the first two.
	page, err = r.ListComments(f.ctx, post, c, nil, 10)
	if err != nil || len(page) != 2 || len(page[0].Replies) != 1 || page[0].Replies[0].ID != reply.ID {
		t.Fatalf("ListComments(C) = %+v, %v", page, err)
	}
}

// The embedded first-two replies are chosen after the block filter, so a
// blocked author's early replies do not starve the preview.
func TestCommentPreviewRepliesSkipBlockedBeforeLimit(t *testing.T) {
	f := newPostFixture(t)
	r := newInteractionRepo(f)
	a, b, c := f.user("active"), f.user("active"), f.user("active")
	post := f.seed(f.user("active"), time.Now())
	parent := f.comment(r, post, c, nil, "parent")
	base := time.Now().UTC()
	for i, who := range []string{b, b, c, c} {
		if _, err := r.CreateComment(f.ctx, domain.Comment{PostID: post, AuthorUserID: who, ParentCommentID: &parent.ID,
			Body: "r", CreatedAt: base.Add(time.Duration(i) * time.Second)}); err != nil {
			t.Fatal(err)
		}
	}
	f.block(b, a)
	page, err := r.ListComments(f.ctx, post, a, nil, 10)
	if err != nil || len(page) != 1 || len(page[0].Replies) != 2 {
		t.Fatalf("ListComments(A) = %+v, %v; want parent with 2 replies from C", page, err)
	}
	for _, rep := range page[0].Replies {
		if rep.AuthorUserID != c {
			t.Fatalf("preview reply author = %s; want C", rep.AuthorUserID)
		}
	}
}

func TestSavedByMe(t *testing.T) {
	f := newPostFixture(t)
	a, v := f.user("active"), f.user("active")
	post := f.seed(a, time.Now())
	got, err := f.repo.Get(f.ctx, post, v)
	if err != nil || got.SavedByMe {
		t.Fatalf("default SavedByMe = %v, %v; want false", got.SavedByMe, err)
	}
	if _, err := f.db.Exec(f.ctx, `INSERT INTO social_saves (user_id, post_id) VALUES ($1::uuid, $2::uuid)`, v, post); err != nil {
		t.Fatal(err)
	}
	if got, err = f.repo.Get(f.ctx, post, v); err != nil || !got.SavedByMe {
		t.Fatalf("after save SavedByMe = %v, %v; want true", got.SavedByMe, err)
	}
	items, err := f.repo.ListFeed(f.ctx, v, domain.ScopeGlobal, nil, 50)
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range items {
		if it.ID == post && !it.SavedByMe {
			t.Fatal("ListFeed SavedByMe = false; want true")
		}
	}
	if got, _ = f.repo.Get(f.ctx, post, a); got.SavedByMe {
		t.Fatal("SavedByMe must be per viewer")
	}
}
