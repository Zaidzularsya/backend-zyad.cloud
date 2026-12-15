package service

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"zyad.cloud/internal/modules/social/domain"
)

const (
	iUser    = "11111111-1111-4111-8111-111111111111"
	iPost    = "33333333-3333-4333-8333-333333333333"
	iComment = "44444444-4444-4444-8444-444444444444"
)

type fakeInteractionStore struct {
	likeErr   error
	created   []domain.Comment
	listLimit int
	views     []domain.CommentView
}

func (f *fakeInteractionStore) Like(context.Context, string, string, time.Time) (int, error) {
	return 7, f.likeErr
}
func (f *fakeInteractionStore) Unlike(context.Context, string, string) (int, error) {
	return 6, f.likeErr
}
func (f *fakeInteractionStore) CreateComment(_ context.Context, in domain.Comment) (domain.Comment, error) {
	f.created = append(f.created, in)
	in.ID = iComment
	return in, nil
}
func (f *fakeInteractionStore) ListComments(_ context.Context, _, _ string, _ *domain.Cursor, limit int) ([]domain.CommentView, error) {
	f.listLimit = limit
	return f.views, nil
}
func (f *fakeInteractionStore) ListReplies(_ context.Context, _, _ string, _ *domain.Cursor, limit int) ([]domain.CommentView, error) {
	f.listLimit = limit
	return f.views, nil
}
func (f *fakeInteractionStore) DeleteComment(context.Context, string, string, time.Time) error {
	return nil
}
func (f *fakeInteractionStore) GetComment(_ context.Context, id, _ string) (domain.CommentView, error) {
	c := f.created[len(f.created)-1]
	c.ID = id
	return domain.CommentView{Comment: c, IsMine: true, Author: domain.AuthorView{ID: iUser, Name: "Ani"}}, nil
}

type recordingSink struct{ events []domain.Event }

func (r *recordingSink) Emit(_ context.Context, e domain.Event) { r.events = append(r.events, e) }

func TestLikeUnlikeEmitEventsOnlyOnSuccess(t *testing.T) {
	store, sink := &fakeInteractionStore{}, &recordingSink{}
	svc := NewInteractionService(store, sink, nil)
	res, err := svc.Like(context.Background(), iUser, iPost)
	if err != nil || res.LikeCount != 7 || !res.LikedByMe {
		t.Fatalf("Like = %+v, %v", res, err)
	}
	res, err = svc.Unlike(context.Background(), iUser, iPost)
	if err != nil || res.LikeCount != 6 || res.LikedByMe {
		t.Fatalf("Unlike = %+v, %v", res, err)
	}
	if len(sink.events) != 2 || sink.events[0].Type != "like" || sink.events[1].Type != "unlike" ||
		sink.events[0].PostID != iPost || *sink.events[0].UserID != iUser {
		t.Fatalf("events = %+v", sink.events)
	}
	store.likeErr = domain.ErrPostNotFound
	if _, err := svc.Like(context.Background(), iUser, iPost); !errors.Is(err, domain.ErrPostNotFound) {
		t.Fatalf("err = %v", err)
	}
	if len(sink.events) != 2 {
		t.Fatalf("failed like emitted an event: %+v", sink.events)
	}
}

func TestCreateCommentValidation(t *testing.T) {
	store, sink := &fakeInteractionStore{}, &recordingSink{}
	svc := NewInteractionService(store, sink, nil)
	for name, body := range map[string]string{"empty": "   ", "too long": strings.Repeat("あ", 1001)} {
		if _, err := svc.CreateComment(context.Background(), iUser, iPost, body, nil); !errors.Is(err, domain.ErrCommentInvalid) {
			t.Fatalf("%s err = %v", name, err)
		}
	}
	bad := "nope"
	if _, err := svc.CreateComment(context.Background(), iUser, iPost, "ok", &bad); !errors.Is(err, domain.ErrCommentParentInvalid) {
		t.Fatalf("bad parent err = %v", err)
	}
	if len(store.created) != 0 || len(sink.events) != 0 {
		t.Fatal("invalid input reached the store or emitted")
	}
	dto, err := svc.CreateComment(context.Background(), iUser, iPost, " "+strings.Repeat("あ", 1000)+" ", nil)
	if err != nil || dto.ID != iComment || dto.Body == nil || len([]rune(*dto.Body)) != 1000 || !dto.IsMine || dto.Author.Name != "Ani" {
		t.Fatalf("dto = %+v, %v", dto, err)
	}
	if len(sink.events) != 1 || sink.events[0].Type != "comment" {
		t.Fatalf("events = %+v", sink.events)
	}
}

func TestCommentPageDeletedAndCursor(t *testing.T) {
	at := time.Date(2026, 11, 30, 1, 0, 0, 0, time.UTC)
	mk := func(id string, deleted bool) domain.CommentView {
		return domain.CommentView{Comment: domain.Comment{ID: id, PostID: iPost, Body: "x", CreatedAt: at}, Deleted: deleted}
	}
	store := &fakeInteractionStore{views: []domain.CommentView{mk(iComment, true), mk("55555555-5555-4555-8555-555555555555", false), mk("66666666-6666-4666-8666-666666666666", false)}}
	svc := NewInteractionService(store, nil, nil)
	page, err := svc.ListComments(context.Background(), iUser, iPost, "", 2)
	if err != nil || store.listLimit != 3 || len(page.Items) != 2 || page.NextCursor == "" {
		t.Fatalf("page = %+v limit=%d err=%v", page, store.listLimit, err)
	}
	if !page.Items[0].Deleted || page.Items[0].Body != nil || page.Items[1].Body == nil || page.Items[0].Replies == nil {
		t.Fatalf("items = %+v", page.Items)
	}
	if _, err := svc.ListComments(context.Background(), iUser, iPost, "garbage", 2); !errors.Is(err, domain.ErrCursorInvalid) {
		t.Fatalf("cursor err = %v", err)
	}
}
