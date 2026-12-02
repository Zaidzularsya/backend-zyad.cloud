package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"zyad.cloud/internal/modules/social/domain"
)

type fakePagePublicStore struct {
	page     domain.PublicPage
	err      error
	gotLimit int
	gotAfter *domain.Cursor
	gotNow   time.Time
}

func (f *fakePagePublicStore) FollowPage(_ context.Context, _, _ string, now time.Time) (int, error) {
	f.gotNow = now
	return 5, f.err
}
func (f *fakePagePublicStore) UnfollowPage(context.Context, string, string) (int, error) {
	return 4, f.err
}
func (f *fakePagePublicStore) GetPublicPage(context.Context, string, string) (domain.PublicPage, error) {
	return f.page, f.err
}
func (f *fakePagePublicStore) ListPagePosts(_ context.Context, _, _ string, after *domain.Cursor, limit int) ([]domain.PostView, error) {
	f.gotAfter, f.gotLimit = after, limit
	return nil, f.err
}

type codeNamer struct{ fail map[string]error }

func (n codeNamer) Describe(_ context.Context, code string) (*RegionNameDTO, error) {
	if err := n.fail[code]; err != nil {
		return nil, err
	}
	if code == "gone" {
		return nil, nil
	}
	return &RegionNameDTO{Code: code, DistrictName: "D" + code, RegencyName: "R"}, nil
}

func TestPagePublicFollowUnfollow(t *testing.T) {
	store := &fakePagePublicStore{}
	svc := NewPagePublicService(store, nil, &fakePager{}, func() time.Time { return time.Date(2026, 12, 1, 7, 0, 0, 0, time.FixedZone("x", 7*3600)) })
	res, err := svc.Follow(context.Background(), "u", "o")
	if err != nil || !res.Following || res.FollowerCount != 5 || store.gotNow.Location() != time.UTC {
		t.Fatalf("follow = %+v %v now=%v", res, err, store.gotNow)
	}
	res, err = svc.Unfollow(context.Background(), "u", "o")
	if err != nil || res.Following || res.FollowerCount != 4 {
		t.Fatalf("unfollow = %+v %v", res, err)
	}
	store.err = domain.ErrPageNotFound
	if _, err := svc.Follow(context.Background(), "u", "o"); !errors.Is(err, domain.ErrPageNotFound) {
		t.Fatalf("err = %v", err)
	}
}

func TestPagePublicGetSkipsUnusableRegions(t *testing.T) {
	store := &fakePagePublicStore{page: domain.PublicPage{ServiceAreaCodes: []string{"a", "gone", "boom", "b"}}}
	svc := NewPagePublicService(store, codeNamer{fail: map[string]error{"boom": errors.New("db")}}, &fakePager{}, nil)
	dto, err := svc.Get(context.Background(), "v", "o")
	if err != nil {
		t.Fatal(err)
	}
	if len(dto.ServiceAreas) != 2 || dto.ServiceAreas[0].Code != "a" || dto.ServiceAreas[1].Code != "b" {
		t.Fatalf("areas = %+v", dto.ServiceAreas)
	}
	store.page.ServiceAreaCodes = nil
	if dto, _ = svc.Get(context.Background(), "v", "o"); dto.ServiceAreas == nil {
		t.Fatal("service areas must be an empty slice, not nil")
	}
	store.err = domain.ErrPageNotFound
	if _, err := svc.Get(context.Background(), "v", "o"); !errors.Is(err, domain.ErrPageNotFound) {
		t.Fatalf("err = %v", err)
	}
}

func TestPagePublicListPostsFetchesOneExtra(t *testing.T) {
	store := &fakePagePublicStore{}
	pager := &fakePager{}
	svc := NewPagePublicService(store, nil, pager, nil)
	if _, err := svc.ListPosts(context.Background(), "v", "o", "", 10); err != nil {
		t.Fatal(err)
	}
	if store.gotLimit != 11 || pager.limit != 10 || store.gotAfter != nil {
		t.Fatalf("limit=%d pager=%d after=%v", store.gotLimit, pager.limit, store.gotAfter)
	}
	if _, err := svc.ListPosts(context.Background(), "v", "o", "!!bad", 10); !errors.Is(err, domain.ErrCursorInvalid) {
		t.Fatalf("bad cursor err = %v", err)
	}
}
