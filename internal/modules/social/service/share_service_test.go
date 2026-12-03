package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"zyad.cloud/internal/modules/social/domain"
)

type fakeShareStore struct {
	trending       []domain.PostView
	recent         []domain.PostView
	trendingCalls  int
	trendingExcl   string
	trendingSince  time.Time
	trendingLimit  int
	recentCalls    int
	recentExcl     []string
	recentLimit    int
	resolvedSlug   string
	resolveOrg     string
	resolveErr     error
	trendingErr    error
	resolveInvoked int
}

func (f *fakeShareStore) ListTrending(_ context.Context, excl string, since time.Time, limit int) ([]domain.PostView, error) {
	f.trendingCalls++
	f.trendingExcl, f.trendingSince, f.trendingLimit = excl, since, limit
	return f.trending, f.trendingErr
}

func (f *fakeShareStore) ListRecentWithPhotos(_ context.Context, excl []string, limit int) ([]domain.PostView, error) {
	f.recentCalls++
	f.recentExcl, f.recentLimit = excl, limit
	return f.recent, nil
}

func (f *fakeShareStore) ResolvePageSlug(_ context.Context, slug string) (string, error) {
	f.resolveInvoked++
	f.resolvedSlug = slug
	return f.resolveOrg, f.resolveErr
}

func shareViews(ids ...string) []domain.PostView {
	out := make([]domain.PostView, 0, len(ids))
	for _, id := range ids {
		out = append(out, domain.PostView{Post: domain.Post{ID: id, Body: id}})
	}
	return out
}

const (
	shareOpen = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaa0"
	shareT1   = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaa1"
	shareT2   = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaa2"
	shareR1   = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaa3"
	shareR2   = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaa4"
	shareR3   = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaa5"
	shareR4   = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaa6"
)

func TestShareTrendingFillsUpToSixAndExcludesOpenedAndTrending(t *testing.T) {
	f := newFeedFixture()
	store := &fakeShareStore{trending: shareViews(shareT1, shareT2), recent: shareViews(shareR1, shareR2, shareR3, shareR4)}
	svc := NewShareService(store, f.svc, nil, nil, func() time.Time { return feedNow })

	got, err := svc.Trending(context.Background(), shareOpen)
	if err != nil {
		t.Fatalf("Trending: %v", err)
	}
	if len(got) != 6 {
		t.Fatalf("len = %d, want 6", len(got))
	}
	if store.trendingExcl != shareOpen || store.trendingLimit != 6 {
		t.Fatalf("trending args excl=%q limit=%d", store.trendingExcl, store.trendingLimit)
	}
	if want := feedNow.Add(-7 * 24 * time.Hour); !store.trendingSince.Equal(want) {
		t.Fatalf("since = %v, want %v", store.trendingSince, want)
	}
	if store.recentLimit != 4 {
		t.Fatalf("recent limit = %d, want 4", store.recentLimit)
	}
	wantExcl := map[string]bool{shareOpen: true, shareT1: true, shareT2: true}
	if len(store.recentExcl) != 3 {
		t.Fatalf("recent exclude = %v", store.recentExcl)
	}
	for _, id := range store.recentExcl {
		if !wantExcl[id] {
			t.Fatalf("unexpected exclude %q in %v", id, store.recentExcl)
		}
	}
}

func TestShareTrendingSkipsRecentWhenFull(t *testing.T) {
	f := newFeedFixture()
	store := &fakeShareStore{trending: shareViews(shareT1, shareT2, shareR1, shareR2, shareR3, shareR4, shareOpen)}
	svc := NewShareService(store, f.svc, nil, nil, func() time.Time { return feedNow })
	got, err := svc.Trending(context.Background(), "")
	if err != nil {
		t.Fatalf("Trending: %v", err)
	}
	if len(got) != 6 || store.recentCalls != 0 {
		t.Fatalf("len=%d recentCalls=%d, want 6 and 0", len(got), store.recentCalls)
	}
}

func TestShareTrendingError(t *testing.T) {
	f := newFeedFixture()
	store := &fakeShareStore{trendingErr: errors.New("db")}
	svc := NewShareService(store, f.svc, nil, nil, nil)
	if _, err := svc.Trending(context.Background(), ""); err == nil {
		t.Fatal("want error")
	}
}

func TestSharePostRejectsNonUUIDWithoutStoreCall(t *testing.T) {
	f := newFeedFixture()
	svc := NewShareService(&fakeShareStore{}, f.svc, nil, nil, nil)
	_, err := svc.Post(context.Background(), "bukan-uuid")
	if !errors.Is(err, domain.ErrPostNotFound) {
		t.Fatalf("err = %v, want ErrPostNotFound", err)
	}
	if len(f.posts.views) != 0 {
		t.Fatal("unexpected store state")
	}
}

func TestSharePostUsesAnonymousViewer(t *testing.T) {
	f := newFeedFixture()
	f.posts.views[shareOpen] = domain.PostView{Post: domain.Post{ID: shareOpen, Body: "halo"}, Photos: []domain.PhotoView{}}
	svc := NewShareService(&fakeShareStore{}, f.svc, nil, nil, nil)
	got, err := svc.Post(context.Background(), shareOpen)
	if err != nil || got.ID != shareOpen {
		t.Fatalf("Post = %+v, %v", got, err)
	}
	if _, err := svc.Post(context.Background(), shareT1); !errors.Is(err, domain.ErrPostNotFound) {
		t.Fatalf("missing post err = %v", err)
	}
}

func TestShareTenantResolvesSlugLowercased(t *testing.T) {
	store := &fakeShareStore{resolveErr: domain.ErrPageNotFound}
	svc := NewShareService(store, newFeedFixture().svc, nil, nil, nil)
	if _, _, err := svc.Tenant(context.Background(), "Slug-Besar"); !errors.Is(err, domain.ErrPageNotFound) {
		t.Fatalf("err = %v", err)
	}
	if store.resolvedSlug != "slug-besar" {
		t.Fatalf("slug = %q", store.resolvedSlug)
	}
}

func TestShareProfileEmptyUsernameNotFound(t *testing.T) {
	pstore := &fakeProfileStore{}
	profiles := NewProfileService(pstore, nil, &fakePager{})
	svc := NewShareService(&fakeShareStore{}, newFeedFixture().svc, profiles, nil, nil)
	if _, _, err := svc.Profile(context.Background(), "  "); !errors.Is(err, domain.ErrSocialUserNotFound) {
		t.Fatalf("err = %v", err)
	}
	if pstore.resolved != "" {
		t.Fatal("store must not be called")
	}
}
