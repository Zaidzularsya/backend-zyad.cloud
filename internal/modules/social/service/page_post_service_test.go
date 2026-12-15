package service

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	coretenant "zyad.cloud/internal/core/tenant"
	"zyad.cloud/internal/modules/social/domain"
)

type fakePageSnapshots struct {
	snap      domain.PageSnapshot
	snapErr   error
	refreshed []domain.PageSnapshot
	inactive  bool
}

func (f *fakePageSnapshots) Eligibility(context.Context, coretenant.Context) (bool, string, error) {
	return true, "", nil
}

func (f *fakePageSnapshots) Snapshot(context.Context, coretenant.Context) (domain.PageSnapshot, error) {
	return f.snap, f.snapErr
}

func (f *fakePageSnapshots) RefreshSnapshot(_ context.Context, _ string, snap domain.PageSnapshot, _ time.Time) error {
	if f.inactive {
		return domain.ErrPageNotActive
	}
	f.refreshed = append(f.refreshed, snap)
	return nil
}

const pageOrg = "org-1"

func TestCreatePagePostUsesSnapshotRegions(t *testing.T) {
	f := newFeedFixture()
	pages := &fakePageSnapshots{snap: domain.PageSnapshot{DisplayName: "BudiNet", ServiceAreaCodes: []string{"31.71.01", "31.71.02"}}}
	f.svc.WithPages(pages, pages)

	_, created, err := f.svc.CreatePagePost(context.Background(), pageScope(t), feedUser, "halo", nil, "")
	if err != nil || !created {
		t.Fatalf("CreatePagePost = %v, %v", created, err)
	}
	if len(pages.refreshed) != 1 || pages.refreshed[0].DisplayName != "BudiNet" {
		t.Fatalf("snapshot not refreshed: %+v", pages.refreshed)
	}
	in := f.posts.creates[0]
	if in.PageOrganizationID == nil || *in.PageOrganizationID != pageOrg || !reflect.DeepEqual(in.RegionCodes, []string{"31.71.01", "31.71.02"}) {
		t.Fatalf("create input = %+v", in)
	}
}

func TestCreatePagePostInactivePageCreatesNothing(t *testing.T) {
	f := newFeedFixture()
	pages := &fakePageSnapshots{inactive: true}
	f.svc.WithPages(pages, pages)
	if _, _, err := f.svc.CreatePagePost(context.Background(), pageScope(t), feedUser, "halo", nil, ""); !errors.Is(err, domain.ErrPageNotActive) {
		t.Fatalf("err = %v, want ErrPageNotActive", err)
	}
	if len(f.posts.creates) != 0 {
		t.Fatalf("post created for inactive page: %+v", f.posts.creates)
	}
}

func TestCreatePagePostIdempotencyIsSeparateFromPersonal(t *testing.T) {
	f := newFeedFixture()
	pages := &fakePageSnapshots{}
	f.svc.WithPages(pages, pages)
	if _, _, err := f.svc.CreatePost(context.Background(), feedUser, "pribadi", nil, "k1"); err != nil {
		t.Fatal(err)
	}
	_, created, err := f.svc.CreatePagePost(context.Background(), pageScope(t), feedUser, "halaman", nil, "k1")
	if err != nil || !created || len(f.posts.creates) != 2 {
		t.Fatalf("page post with same key: created=%v err=%v creates=%d", created, err, len(f.posts.creates))
	}
}

func TestCreatePagePostWithoutPagesConfigured(t *testing.T) {
	f := newFeedFixture()
	if _, _, err := f.svc.CreatePagePost(context.Background(), pageScope(t), feedUser, "x", nil, ""); err == nil {
		t.Fatal("want error when pages are not wired")
	}
}

func TestDeletePagePostPassesOrgFromScope(t *testing.T) {
	f := newFeedFixture()
	if err := f.svc.DeletePagePost(context.Background(), pageScope(t), feedUser, feedPost, true); err != nil {
		t.Fatal(err)
	}
	if got := f.posts.pageDeletes; len(got) != 1 || got[0] != [3]string{feedPost, pageOrg, feedUser} || !f.posts.pageDeleteManage {
		t.Fatalf("delete args = %+v manage=%v", got, f.posts.pageDeleteManage)
	}
}
