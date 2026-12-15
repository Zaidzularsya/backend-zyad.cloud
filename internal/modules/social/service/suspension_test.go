package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"zyad.cloud/internal/modules/social/domain"
)

// fakeSuspension reports a fixed state and records the time it was asked with.
type fakeSuspension struct {
	suspended bool
	err       error
	gotNow    time.Time
	calls     int
}

func (f *fakeSuspension) IsSuspended(_ context.Context, _ string, now time.Time) (bool, error) {
	f.calls++
	f.gotNow = now
	return f.suspended, f.err
}

func TestSuspendedUserWrites(t *testing.T) {
	ctx := context.Background()
	guard := &fakeSuspension{suspended: true}

	feed := newFeedFixture()
	feed.svc.WithSuspension(guard)
	pages := &fakePageSnapshots{}
	feed.svc.WithPages(pages, pages)
	store := &fakeInteractionStore{}
	interactions := NewInteractionService(store, nil, nil).WithSuspension(guard)
	relStore := &fakeRelationStore{}
	relations := NewRelationService(relStore, nil, nil).WithSuspension(guard)
	pagePub := &fakePagePublicStore{}
	pageFollow := NewPagePublicService(pagePub, nil, &fakePager{}, nil).WithSuspension(guard)

	actions := map[string]func() error{
		"create post": func() error {
			_, _, err := feed.svc.CreatePost(ctx, feedUser, "halo", nil, "")
			return err
		},
		"create page post": func() error {
			_, _, err := feed.svc.CreatePagePost(ctx, pageScope(t), feedUser, "halo", nil, "")
			return err
		},
		"comment": func() error {
			_, err := interactions.CreateComment(ctx, iUser, iPost, "hi", nil)
			return err
		},
		"like": func() error {
			_, err := interactions.Like(ctx, iUser, iPost)
			return err
		},
		"follow user": func() error {
			_, err := relations.Follow(ctx, iUser, "22222222-2222-4222-8222-222222222222")
			return err
		},
		"follow page": func() error {
			_, err := pageFollow.Follow(ctx, iUser, "o")
			return err
		},
	}
	for name, act := range actions {
		if err := act(); !errors.Is(err, domain.ErrSocialSuspended) {
			t.Fatalf("%s err = %v; want ErrSocialSuspended", name, err)
		}
	}
	if len(feed.posts.creates) != 0 || len(store.created) != 0 || len(relStore.calls) != 0 || len(pages.refreshed) != 0 {
		t.Fatal("a suspended user's write reached a store")
	}

	// Lapsed or absent suspension: the same actions go through, asked with a UTC clock.
	guard.suspended = false
	for name, act := range actions {
		if err := act(); err != nil {
			t.Fatalf("%s after unsuspend err = %v", name, err)
		}
	}
	if guard.gotNow.Location() != time.UTC {
		t.Fatalf("guard asked with %v; want UTC", guard.gotNow.Location())
	}

	// A guard failure fails closed instead of letting the write through.
	guard.err = errors.New("db down")
	if err := actions["like"](); err == nil || errors.Is(err, domain.ErrSocialSuspended) {
		t.Fatalf("guard error = %v; want the underlying error", err)
	}
}

func TestUnsuspendedGuardOptional(t *testing.T) {
	// Without WithSuspension the services behave as before (no guard configured).
	svc := NewInteractionService(&fakeInteractionStore{}, nil, nil)
	if _, err := svc.Like(context.Background(), iUser, iPost); err != nil {
		t.Fatal(err)
	}
}

func TestModerationStateOnlyForAuthor(t *testing.T) {
	f := newFeedFixture()
	view := domain.PostView{Post: domain.Post{ID: "p", ModerationState: "hidden_pending_review"}}
	if got := f.svc.toDTO(view, feedNow).ModerationState; got != "" {
		t.Fatalf("viewer DTO state = %q; want empty", got)
	}
	view.IsMine = true
	if got := f.svc.toDTO(view, feedNow).ModerationState; got != "hidden_pending_review" {
		t.Fatalf("author DTO state = %q", got)
	}
}
