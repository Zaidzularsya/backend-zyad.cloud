package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"zyad.cloud/internal/modules/social/domain"
	"zyad.cloud/internal/modules/social/repository"
)

// fakeEdit makes fakePostStore run the Allow hook against a stored post, like
// the repository does under the row lock.
func (f *fakePostStore) Edit(_ context.Context, in repository.EditPostInput) (domain.Post, error) {
	f.edits = append(f.edits, in)
	v, ok := f.views[in.PostID]
	if !ok || v.AuthorUserID != in.AuthorID {
		return domain.Post{}, domain.ErrPostNotFound
	}
	if in.Allow != nil {
		if err := in.Allow(v.Post); err != nil {
			return domain.Post{}, err
		}
	}
	v.Body, v.EditedAt = in.Body, &in.Now
	f.views[in.PostID] = v
	return v.Post, nil
}

type fakeEditWindow struct {
	minutes int
	err     error
}

func (f fakeEditWindow) EditWindowMinutes(context.Context) (int, error) { return f.minutes, f.err }

func publishedPost(at time.Time) domain.PostView {
	return domain.PostView{Post: domain.Post{ID: feedPost, AuthorUserID: feedUser, Status: domain.PostPublished, PublishedAt: &at},
		IsMine: true, Photos: []domain.PhotoView{}}
}

func TestEditPostUpdatesBodyAndReturnsEditedPost(t *testing.T) {
	f := newFeedFixture()
	f.posts.views[feedPost] = publishedPost(feedNow.Add(-400 * 24 * time.Hour))
	dto, err := f.svc.Edit(context.Background(), feedUser, feedPost, "  baru  ", []string{feedMedia})
	if err != nil {
		t.Fatal(err)
	}
	if dto.Body != "baru" || dto.EditedAt == nil || !dto.EditedAt.Equal(feedNow) {
		t.Fatalf("dto = body %q edited %v", dto.Body, dto.EditedAt)
	}
	in := f.posts.edits[0]
	if in.Now.Location() != time.UTC || len(in.MediaIDs) != 1 || in.MediaIDs[0] != feedMedia {
		t.Fatalf("edit input = %+v", in)
	}
}

func TestEditPostValidation(t *testing.T) {
	f := newFeedFixture()
	f.posts.views[feedPost] = publishedPost(feedNow)
	cases := []struct {
		body  string
		media []string
		want  error
	}{
		{"", nil, domain.ErrPostEmpty},
		{"x", []string{feedMedia, feedMedia}, domain.ErrMediaInvalid},
		{"x", []string{"not-a-uuid"}, domain.ErrMediaInvalid},
		{"x", []string{feedMedia, feedMedia[:35] + "1", feedMedia[:35] + "2", feedMedia[:35] + "3", feedMedia[:35] + "4"}, domain.ErrTooManyPhotos},
	}
	for _, c := range cases {
		if _, err := f.svc.Edit(context.Background(), feedUser, feedPost, c.body, c.media); !errors.Is(err, c.want) {
			t.Errorf("Edit(%q, %v) err = %v, want %v", c.body, c.media, err, c.want)
		}
	}
	if len(f.posts.edits) != 0 {
		t.Fatalf("invalid edits must not reach the store: %d", len(f.posts.edits))
	}
}

func TestEditPostWindow(t *testing.T) {
	f := newFeedFixture()
	f.svc.WithEditWindow(fakeEditWindow{minutes: 15})
	f.posts.views[feedPost] = publishedPost(feedNow.Add(-16 * time.Minute))
	if _, err := f.svc.Edit(context.Background(), feedUser, feedPost, "x", nil); !errors.Is(err, domain.ErrEditWindowExpired) {
		t.Fatalf("err = %v, want ErrEditWindowExpired", err)
	}
	f.posts.views[feedPost] = publishedPost(feedNow.Add(-14 * time.Minute))
	if _, err := f.svc.Edit(context.Background(), feedUser, feedPost, "x", nil); err != nil {
		t.Fatalf("inside window err = %v", err)
	}
}

func TestEditPostWindowSourceError(t *testing.T) {
	f := newFeedFixture()
	boom := errors.New("db down")
	f.svc.WithEditWindow(fakeEditWindow{err: boom})
	f.posts.views[feedPost] = publishedPost(feedNow)
	if _, err := f.svc.Edit(context.Background(), feedUser, feedPost, "x", nil); !errors.Is(err, boom) {
		t.Fatalf("err = %v, want source error", err)
	}
}

func TestEditPostSuspended(t *testing.T) {
	f := newFeedFixture()
	f.svc.WithSuspension(&fakeSuspension{suspended: true})
	f.posts.views[feedPost] = publishedPost(feedNow)
	if _, err := f.svc.Edit(context.Background(), feedUser, feedPost, "x", nil); !errors.Is(err, domain.ErrSocialSuspended) {
		t.Fatalf("err = %v, want ErrSocialSuspended", err)
	}
}

func TestEditPostNotOwner(t *testing.T) {
	f := newFeedFixture()
	f.posts.views[feedPost] = publishedPost(feedNow)
	if _, err := f.svc.Edit(context.Background(), feedMedia, feedPost, "x", nil); !errors.Is(err, domain.ErrPostNotFound) {
		t.Fatalf("err = %v, want ErrPostNotFound", err)
	}
}
