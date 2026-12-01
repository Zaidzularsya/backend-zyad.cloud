//go:build integration

package repository

import (
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"zyad.cloud/internal/modules/social/domain"
)

func newInteractionRepo(f *postFixture) *InteractionRepository { return NewInteractionRepository(f.db) }

func (f *postFixture) counts(postID string) (likes, comments int) {
	f.t.Helper()
	if err := f.db.QueryRow(f.ctx, `SELECT like_count, comment_count FROM social_posts WHERE id = $1::uuid`, postID).Scan(&likes, &comments); err != nil {
		f.t.Fatal(err)
	}
	return
}

func (f *postFixture) comment(r *InteractionRepository, postID, author string, parent *string, body string) domain.Comment {
	f.t.Helper()
	c, err := r.CreateComment(f.ctx, domain.Comment{PostID: postID, AuthorUserID: author, ParentCommentID: parent, Body: body, CreatedAt: time.Now().UTC()})
	if err != nil {
		f.t.Fatalf("CreateComment: %v", err)
	}
	return c
}

func TestLikeConcurrentCount(t *testing.T) {
	f := newPostFixture(t)
	r := newInteractionRepo(f)
	author := f.user("active")
	post := f.seed(author, time.Now())

	users := make([]string, 50)
	for i := range users {
		users[i] = f.user("active")
	}
	var wg sync.WaitGroup
	errs := make(chan error, len(users))
	for _, u := range users {
		wg.Add(1)
		go func(u string) {
			defer wg.Done()
			_, err := r.Like(f.ctx, post, u, time.Now())
			errs <- err
		}(u)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("Like: %v", err)
		}
	}
	if likes, _ := f.counts(post); likes != 50 {
		t.Fatalf("like_count = %d, want 50", likes)
	}
	n, err := r.Like(f.ctx, post, users[0], time.Now())
	if err != nil || n != 50 {
		t.Fatalf("repeat Like = %d, %v; want 50", n, err)
	}
	for _, u := range users[:10] {
		if _, err := r.Unlike(f.ctx, post, u); err != nil {
			t.Fatal(err)
		}
	}
	n, err = r.Unlike(f.ctx, post, users[0]) // already unliked: no further decrement
	if err != nil || n != 40 {
		t.Fatalf("repeat Unlike = %d, %v; want 40", n, err)
	}
	var rows int
	_ = f.db.QueryRow(f.ctx, `SELECT count(*) FROM social_post_likes WHERE post_id = $1::uuid`, post).Scan(&rows)
	if likes, _ := f.counts(post); likes != 40 || rows != 40 {
		t.Fatalf("like_count = %d rows = %d, want 40/40", likes, rows)
	}
}

func TestLikeInvisiblePost(t *testing.T) {
	f := newPostFixture(t)
	r := newInteractionRepo(f)
	author := f.user("active")
	viewer := f.user("active")
	m := f.upload(author)
	processing, err := f.repo.Create(f.ctx, CreatePostInput{AuthorID: author, Body: "p", MediaIDs: []string{m}, Now: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	deleted := f.seed(author, time.Now())
	if err := f.repo.SoftDelete(f.ctx, deleted, author, time.Now()); err != nil {
		t.Fatal(err)
	}
	suspended := f.seed(f.user("suspended"), time.Now())
	for name, id := range map[string]string{"processing": processing.ID, "deleted": deleted, "suspended": suspended} {
		if _, err := r.Like(f.ctx, id, viewer, time.Now()); !errors.Is(err, domain.ErrPostNotFound) {
			t.Fatalf("Like %s err = %v", name, err)
		}
		if _, err := r.Unlike(f.ctx, id, viewer); !errors.Is(err, domain.ErrPostNotFound) {
			t.Fatalf("Unlike %s err = %v", name, err)
		}
		if _, err := r.CreateComment(f.ctx, domain.Comment{PostID: id, AuthorUserID: viewer, Body: "x", CreatedAt: time.Now()}); !errors.Is(err, domain.ErrPostNotFound) {
			t.Fatalf("CreateComment %s err = %v", name, err)
		}
		if _, err := r.ListComments(f.ctx, id, viewer, nil, 10); !errors.Is(err, domain.ErrPostNotFound) {
			t.Fatalf("ListComments %s err = %v", name, err)
		}
	}
	if _, err := r.Like(f.ctx, "00000000-0000-4000-8000-000000000000", viewer, time.Now()); !errors.Is(err, domain.ErrPostNotFound) {
		t.Fatalf("Like unknown err = %v", err)
	}
}

func TestCommentReplyRules(t *testing.T) {
	f := newPostFixture(t)
	r := newInteractionRepo(f)
	author := f.user("active")
	u := f.user("active")
	post := f.seed(author, time.Now())
	other := f.seed(author, time.Now())

	top := f.comment(r, post, u, nil, "top")
	reply := f.comment(r, post, author, &top.ID, "reply")
	if _, c := f.counts(post); c != 2 {
		t.Fatalf("comment_count = %d, want 2", c)
	}

	gone := f.comment(r, post, u, nil, "gone")
	if err := r.DeleteComment(f.ctx, gone.ID, u, time.Now()); err != nil {
		t.Fatal(err)
	}
	_, before := f.counts(post)
	_, otherBefore := f.counts(other)

	bad := map[string]string{"reply-to-reply": reply.ID, "other-post parent": top.ID, "deleted parent": gone.ID,
		"unknown parent": "00000000-0000-4000-8000-000000000000"}
	for name, parent := range bad {
		target := post
		if name == "other-post parent" {
			target = other
		}
		p := parent
		if _, err := r.CreateComment(f.ctx, domain.Comment{PostID: target, AuthorUserID: u, ParentCommentID: &p, Body: "x", CreatedAt: time.Now()}); !errors.Is(err, domain.ErrCommentParentInvalid) {
			t.Fatalf("%s err = %v; want ErrCommentParentInvalid", name, err)
		}
	}
	if _, c := f.counts(post); c != before {
		t.Fatalf("comment_count changed on failure: %d -> %d", before, c)
	}
	if _, c := f.counts(other); c != otherBefore {
		t.Fatalf("other comment_count changed on failure: %d -> %d", otherBefore, c)
	}
	var rc int
	_ = f.db.QueryRow(f.ctx, `SELECT reply_count FROM social_comments WHERE id = $1::uuid`, top.ID).Scan(&rc)
	if rc != 1 {
		t.Fatalf("reply_count = %d, want 1", rc)
	}
}

func TestDeleteCommentRulesAndCounters(t *testing.T) {
	f := newPostFixture(t)
	r := newInteractionRepo(f)
	author := f.user("active")
	u := f.user("active")
	third := f.user("active")
	post := f.seed(author, time.Now())

	top := f.comment(r, post, u, nil, "parent")
	reply := f.comment(r, post, third, &top.ID, "child")
	if _, c := f.counts(post); c != 2 {
		t.Fatalf("comment_count = %d, want 2", c)
	}

	if err := r.DeleteComment(f.ctx, top.ID, third, time.Now()); !errors.Is(err, domain.ErrCommentNotFound) {
		t.Fatalf("third-party delete err = %v", err)
	}
	if err := r.DeleteComment(f.ctx, "00000000-0000-4000-8000-000000000000", u, time.Now()); !errors.Is(err, domain.ErrCommentNotFound) {
		t.Fatalf("unknown delete err = %v", err)
	}
	// Post author may delete someone else's comment.
	if err := r.DeleteComment(f.ctx, top.ID, author, time.Now()); err != nil {
		t.Fatalf("post author delete: %v", err)
	}
	if err := r.DeleteComment(f.ctx, top.ID, u, time.Now()); !errors.Is(err, domain.ErrCommentNotFound) {
		t.Fatalf("repeat delete err = %v", err)
	}
	// Only the parent comment itself leaves the count; the active reply stays.
	if _, c := f.counts(post); c != 1 {
		t.Fatalf("comment_count after parent delete = %d, want 1", c)
	}

	list, err := r.ListComments(f.ctx, post, u, nil, 10)
	if err != nil || len(list) != 1 {
		t.Fatalf("ListComments = %d, %v", len(list), err)
	}
	if !list[0].Deleted || list[0].Body != "" || list[0].ID != top.ID || list[0].IsMine || list[0].ReplyCount != 1 {
		t.Fatalf("deleted parent view = %+v", list[0])
	}
	if len(list[0].Replies) != 1 || list[0].Replies[0].ID != reply.ID || list[0].Replies[0].Body != "child" {
		t.Fatalf("replies = %+v", list[0].Replies)
	}

	// Deleting the last reply: parent has no active replies any more -> omitted.
	if err := r.DeleteComment(f.ctx, reply.ID, third, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, c := f.counts(post); c != 0 {
		t.Fatalf("comment_count = %d, want 0", c)
	}
	var rc int
	_ = f.db.QueryRow(f.ctx, `SELECT reply_count FROM social_comments WHERE id = $1::uuid`, top.ID).Scan(&rc)
	if rc != 0 {
		t.Fatalf("parent reply_count = %d, want 0", rc)
	}
	if list, err = r.ListComments(f.ctx, post, u, nil, 10); err != nil || len(list) != 0 {
		t.Fatalf("list after = %d, %v; want empty", len(list), err)
	}
}

func TestListCommentsAndReplies(t *testing.T) {
	f := newPostFixture(t)
	r := newInteractionRepo(f)
	author := f.user("active")
	u := f.user("active")
	post := f.seed(author, time.Now())

	base := time.Now().UTC().Add(-time.Hour)
	mk := func(parent *string, body string, i int) domain.Comment {
		c, err := r.CreateComment(f.ctx, domain.Comment{PostID: post, AuthorUserID: u, ParentCommentID: parent, Body: body,
			CreatedAt: base.Add(time.Duration(i) * time.Second)})
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	c1 := mk(nil, "c1", 0)
	c2 := mk(nil, "c2", 1)
	c3 := mk(nil, "c3", 2)
	for i, b := range []string{"r1", "r2", "r3"} {
		mk(&c1.ID, b, 10+i)
	}

	page, err := r.ListComments(f.ctx, post, u, nil, 2)
	if err != nil || len(page) != 2 || page[0].ID != c1.ID || page[1].ID != c2.ID {
		t.Fatalf("page1 = %+v, %v", page, err)
	}
	if page[0].ReplyCount != 3 || len(page[0].Replies) != 2 || page[0].Replies[0].Body != "r1" || page[0].Replies[1].Body != "r2" {
		t.Fatalf("first-2 replies = %+v (reply_count %d)", page[0].Replies, page[0].ReplyCount)
	}
	if !page[0].IsMine || page[0].Author.ID != u || page[1].Replies == nil || len(page[1].Replies) != 0 {
		t.Fatalf("view flags = %+v", page[0])
	}
	cur := domain.Cursor{At: page[1].CreatedAt, ID: page[1].ID}
	page, err = r.ListComments(f.ctx, post, u, &cur, 2)
	if err != nil || len(page) != 1 || page[0].ID != c3.ID {
		t.Fatalf("page2 = %+v, %v", page, err)
	}

	replies, err := r.ListReplies(f.ctx, c1.ID, u, nil, 10)
	if err != nil || len(replies) != 3 || replies[0].Body != "r1" || replies[2].Body != "r3" {
		t.Fatalf("replies = %+v, %v", replies, err)
	}
	rc := domain.Cursor{At: replies[0].CreatedAt, ID: replies[0].ID}
	if replies, err = r.ListReplies(f.ctx, c1.ID, u, &rc, 10); err != nil || len(replies) != 2 {
		t.Fatalf("replies after cursor = %d, %v", len(replies), err)
	}
	if _, err := r.ListReplies(f.ctx, replies[0].ID, u, nil, 10); !errors.Is(err, domain.ErrCommentNotFound) {
		t.Fatalf("replies of a reply err = %v", err)
	}
	if _, err := r.ListReplies(f.ctx, "00000000-0000-4000-8000-000000000000", u, nil, 10); !errors.Is(err, domain.ErrCommentNotFound) {
		t.Fatalf("replies of unknown err = %v", err)
	}
}

func TestGetComment(t *testing.T) {
	f := newPostFixture(t)
	r := newInteractionRepo(f)
	author := f.user("active")
	u := f.user("active")
	post := f.seed(author, time.Now())
	c := f.comment(r, post, u, nil, "hi")
	v, err := r.GetComment(f.ctx, c.ID, u)
	if err != nil || v.Body != "hi" || !v.IsMine || v.Author.Name != "Post Test" || v.Author.ID != u {
		t.Fatalf("GetComment = %+v, %v", v, err)
	}
	if v, _ = r.GetComment(f.ctx, c.ID, author); v.IsMine {
		t.Fatal("IsMine must be false for another viewer")
	}
	if _, err := r.GetComment(f.ctx, "00000000-0000-4000-8000-000000000000", u); !errors.Is(err, domain.ErrCommentNotFound) {
		t.Fatalf("unknown err = %v", err)
	}
}

func TestListCommentsQueryUsesTopIndex(t *testing.T) {
	f := newPostFixture(t)
	r := newInteractionRepo(f)
	author := f.user("active")
	post := f.seed(author, time.Now())
	f.comment(r, post, author, nil, "halo")

	q, args := topCommentsQuery(post, author, nil, 20)
	tx, err := f.db.Begin(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(f.ctx) }()
	if _, err := tx.Exec(f.ctx, `SET LOCAL enable_seqscan = off`); err != nil {
		t.Fatal(err)
	}
	var plan string
	if err := tx.QueryRow(f.ctx, `EXPLAIN (FORMAT JSON) `+q, args...).Scan(&plan); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(plan, "idx_social_comments_top") {
		t.Fatalf("plan does not use idx_social_comments_top:\n%s", plan)
	}
}

func TestDeletedCommentOfBlockedAuthorKeepsThirdPartyReplies(t *testing.T) {
	f := newPostFixture(t)
	r := newInteractionRepo(f)
	a, b, c, postAuthor := f.user("active"), f.user("active"), f.user("active"), f.user("active")
	post := f.seed(postAuthor, time.Now())
	if err := NewRelationRepository(f.db).Block(f.ctx, a, b, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	top := f.comment(r, post, b, nil, "from blocked")
	reply := f.comment(r, post, c, &top.ID, "from third")

	// Not deleted: the blocked author's comment stays hidden for A.
	if list, err := r.ListComments(f.ctx, post, a, nil, 10); err != nil || len(list) != 0 {
		t.Fatalf("active blocked comment visible: %d %v", len(list), err)
	}
	if _, err := r.ListReplies(f.ctx, top.ID, a, nil, 10); !errors.Is(err, domain.ErrCommentNotFound) {
		t.Fatalf("ListReplies of active blocked parent = %v", err)
	}

	if err := r.DeleteComment(f.ctx, top.ID, b, time.Now()); err != nil {
		t.Fatal(err)
	}
	list, err := r.ListComments(f.ctx, post, a, nil, 10)
	if err != nil || len(list) != 1 {
		t.Fatalf("ListComments = %d %v, want placeholder", len(list), err)
	}
	if !list[0].Deleted || list[0].Body != "" || list[0].Author.ID != "" {
		t.Fatalf("placeholder = %+v", list[0])
	}
	if len(list[0].Replies) != 1 || list[0].Replies[0].ID != reply.ID {
		t.Fatalf("replies = %+v", list[0].Replies)
	}
	replies, err := r.ListReplies(f.ctx, top.ID, a, nil, 10)
	if err != nil || len(replies) != 1 || replies[0].ID != reply.ID {
		t.Fatalf("ListReplies = %+v %v", replies, err)
	}
	if _, err := r.GetComment(f.ctx, top.ID, a); err != nil {
		t.Fatalf("GetComment placeholder = %v", err)
	}
}
