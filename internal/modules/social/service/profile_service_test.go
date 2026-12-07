package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"zyad.cloud/internal/modules/social/domain"
)

type fakeProfileStore struct {
	profile  domain.Profile
	resolved string
	err      error
	gotLimit int
	gotAfter *domain.Cursor
	views    []domain.PostView
}

func (f *fakeProfileStore) GetProfile(_ context.Context, target, _ string) (domain.Profile, error) {
	p := f.profile
	p.ID = target
	return p, f.err
}
func (f *fakeProfileStore) ResolveUsername(_ context.Context, u string) (string, error) {
	f.resolved = u
	return "id-of-" + u, f.err
}
func (f *fakeProfileStore) ListUserPosts(_ context.Context, _, _ string, after *domain.Cursor, limit int) ([]domain.PostView, error) {
	f.gotAfter, f.gotLimit = after, limit
	return f.views, f.err
}

func (f *fakeProfileStore) SearchUsers(_ context.Context, _, q string, limit int) ([]domain.UserSummary, error) {
	f.gotLimit = limit
	f.resolved = q
	return nil, f.err
}

type fakeRegionNamer struct {
	dto *RegionNameDTO
	err error
}

func (f fakeRegionNamer) Describe(context.Context, string) (*RegionNameDTO, error) {
	return f.dto, f.err
}

type fakePager struct{ limit int }

func (f *fakePager) PublishedPage(views []domain.PostView, limit int) FeedPage {
	f.limit = limit
	return FeedPage{NextCursor: "next"}
}

func TestProfileRegionResolution(t *testing.T) {
	code := "11.01.01"
	dto := &RegionNameDTO{Code: code, DistrictName: "Bakongan", RegencyName: "Aceh Selatan"}
	cases := []struct {
		name   string
		code   *string
		namer  RegionNamer
		wantNP bool
	}{
		{"resolved", &code, fakeRegionNamer{dto: dto}, false},
		{"no code", nil, fakeRegionNamer{dto: dto}, true},
		{"namer error degrades to null", &code, fakeRegionNamer{err: errors.New("db")}, true},
		{"unusable code", &code, fakeRegionNamer{}, true},
		{"nil namer", &code, nil, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			svc := NewProfileService(&fakeProfileStore{profile: domain.Profile{RegionCode: c.code}}, c.namer, &fakePager{})
			got, err := svc.Get(context.Background(), "v", "t")
			if err != nil {
				t.Fatal(err)
			}
			if (got.Region == nil) != c.wantNP {
				t.Fatalf("region = %+v, want nil=%v", got.Region, c.wantNP)
			}
		})
	}
}

func TestProfileGetByUsernamePassesNameThrough(t *testing.T) {
	store := &fakeProfileStore{}
	svc := NewProfileService(store, nil, &fakePager{})
	got, err := svc.GetByUsername(context.Background(), "v", "ANI")
	if err != nil || store.resolved != "ANI" || got.ID != "id-of-ANI" {
		t.Fatalf("got %+v resolved=%q err=%v", got, store.resolved, err)
	}
	store.err = domain.ErrSocialUserNotFound
	if _, err := svc.GetByUsername(context.Background(), "v", "x"); !errors.Is(err, domain.ErrSocialUserNotFound) {
		t.Fatalf("err = %v", err)
	}
}

func TestListUserPostsCursorAndLimit(t *testing.T) {
	store, pager := &fakeProfileStore{}, &fakePager{}
	svc := NewProfileService(store, nil, pager)
	if _, err := svc.ListUserPosts(context.Background(), "v", "t", "garbage", 10); !errors.Is(err, domain.ErrCursorInvalid) {
		t.Fatalf("bad cursor = %v", err)
	}
	cur := domain.Cursor{At: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), ID: "11111111-1111-4111-8111-111111111111"}.Encode()
	page, err := svc.ListUserPosts(context.Background(), "v", "t", cur, 10)
	if err != nil || page.NextCursor != "next" {
		t.Fatalf("page = %+v %v", page, err)
	}
	if store.gotAfter == nil || store.gotLimit != 11 || pager.limit != 10 {
		t.Fatalf("after=%v storeLimit=%d pagerLimit=%d, want limit+1 fetch", store.gotAfter, store.gotLimit, pager.limit)
	}
	store.err = domain.ErrSocialUserNotFound
	if _, err := svc.ListUserPosts(context.Background(), "v", "t", "", 0); !errors.Is(err, domain.ErrSocialUserNotFound) {
		t.Fatalf("err = %v", err)
	}
}
