package handler_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"zyad.cloud/internal/core/middleware"
	"zyad.cloud/internal/modules/social"
	"zyad.cloud/internal/modules/social/domain"
	"zyad.cloud/internal/modules/social/handler"
	"zyad.cloud/internal/modules/social/service"
)

type fakeProfileAPI struct {
	calls []string
	err   error
	dto   service.ProfileDTO
	found []domain.UserSummary
}

func (f *fakeProfileAPI) Get(_ context.Context, _, id string) (service.ProfileDTO, error) {
	f.calls = append(f.calls, "get:"+id)
	return f.dto, f.err
}
func (f *fakeProfileAPI) GetByUsername(_ context.Context, _, name string) (service.ProfileDTO, error) {
	f.calls = append(f.calls, "by:"+name)
	return f.dto, f.err
}
func (f *fakeProfileAPI) ListUserPosts(_ context.Context, _, id, _ string, _ int) (service.FeedPage, error) {
	f.calls = append(f.calls, "posts:"+id)
	return service.FeedPage{NextCursor: "nx"}, f.err
}

func (f *fakeProfileAPI) SearchUsers(_ context.Context, _, q string) ([]domain.UserSummary, error) {
	f.calls = append(f.calls, "search:"+q)
	return f.found, f.err
}

func newProfileEngine(h *handler.ProfileHandler) *gin.Engine {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	api := engine.Group("/api/v1")
	protected := api.Group("")
	protected.Use(middleware.Authenticate(tokenAuth{}))
	social.RegisterRoutes(api, protected, social.Handlers{Profile: h})
	return engine
}

func sampleProfile() service.ProfileDTO {
	u, c := "ani", "11.01.01"
	return service.ProfileDTO{
		Profile: domain.Profile{ID: hTarget, Name: "Ani", Username: &u, RegionCode: &c, FollowerCount: 3, FollowingCount: 2, PostCount: 5, FollowedByMe: true},
		Region:  &service.RegionNameDTO{Code: c, DistrictName: "Bakongan", RegencyName: "Aceh Selatan"},
	}
}

func TestProfileRoutesAbsentWhenFlagOff(t *testing.T) {
	engine := newProfileEngine(nil)
	for _, p := range []string{hTarget, "by-username/ani", hTarget + "/posts"} {
		if w := do(engine, http.MethodGet, "/api/v1/social/users/"+p, "", "v1"); w.Code != http.StatusNotFound {
			t.Fatalf("%s = %d, want 404", p, w.Code)
		}
	}
}

func TestProfileJSONShapeHasNoContactFields(t *testing.T) {
	api := &fakeProfileAPI{dto: sampleProfile()}
	engine := newProfileEngine(handler.NewProfileHandler(api))
	w := do(engine, http.MethodGet, "/api/v1/social/users/"+hTarget, "", "v1")
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d %s", w.Code, w.Body.String())
	}
	var env struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"id", "name", "username", "avatar_url", "bio", "region", "follower_count", "following_count",
		"post_count", "followed_by_me", "follows_me", "is_me", "muted_by_me"} {
		if _, ok := env.Data[k]; !ok {
			t.Errorf("missing key %q", k)
		}
	}
	for _, k := range []string{"email", "phone", "organization_id", "tenant", "tenant_id", "region_code"} {
		if _, ok := env.Data[k]; ok {
			t.Errorf("profile must not expose %q", k)
		}
	}
	region, _ := env.Data["region"].(map[string]any)
	if region["district_name"] != "Bakongan" || region["regency_name"] != "Aceh Selatan" || region["code"] != "11.01.01" {
		t.Fatalf("region = %v", env.Data["region"])
	}
}

func TestProfileRegionNullWhenUnset(t *testing.T) {
	api := &fakeProfileAPI{dto: service.ProfileDTO{Profile: domain.Profile{ID: hTarget, Name: "Ani"}}}
	engine := newProfileEngine(handler.NewProfileHandler(api))
	w := do(engine, http.MethodGet, "/api/v1/social/users/"+hTarget, "", "v1")
	if !strings.Contains(w.Body.String(), `"region":null`) {
		t.Fatalf("body = %s", w.Body.String())
	}
}

func TestProfileByUsernameRejectsBadCharsWithoutCallingService(t *testing.T) {
	api := &fakeProfileAPI{dto: sampleProfile()}
	engine := newProfileEngine(handler.NewProfileHandler(api))
	for _, name := range []string{"a%20b", "a%27b", "a%25b", "a@b", strings.Repeat("a", 101), "x%2Fy", "%E2%82%AC"} {
		if w := do(engine, http.MethodGet, "/api/v1/social/users/by-username/"+name, "", "v1"); w.Code != http.StatusNotFound {
			t.Fatalf("%q = %d, want 404", name, w.Code)
		}
	}
	if len(api.calls) != 0 {
		t.Fatalf("service reached: %v", api.calls)
	}
	if w := do(engine, http.MethodGet, "/api/v1/social/users/by-username/Ani.x_y-1", "", "v1"); w.Code != http.StatusOK {
		t.Fatalf("valid username = %d %s", w.Code, w.Body.String())
	}
	if len(api.calls) != 1 || api.calls[0] != "by:Ani.x_y-1" {
		t.Fatalf("calls = %v", api.calls)
	}
}

func TestProfileNonUUIDIs404AndNotFoundMaps(t *testing.T) {
	api := &fakeProfileAPI{dto: sampleProfile()}
	engine := newProfileEngine(handler.NewProfileHandler(api))
	for _, p := range []string{"x", "x/posts"} {
		if w := do(engine, http.MethodGet, "/api/v1/social/users/"+p, "", "v1"); w.Code != http.StatusNotFound {
			t.Fatalf("%s = %d", p, w.Code)
		}
	}
	if len(api.calls) != 0 {
		t.Fatalf("service reached: %v", api.calls)
	}
	api.err = domain.ErrSocialUserNotFound
	w := do(engine, http.MethodGet, "/api/v1/social/users/"+hTarget+"/posts", "", "v1")
	if w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), "USER_NOT_FOUND") {
		t.Fatalf("posts = %d %s", w.Code, w.Body.String())
	}
}

func TestProfilePostsOK(t *testing.T) {
	api := &fakeProfileAPI{}
	engine := newProfileEngine(handler.NewProfileHandler(api))
	w := do(engine, http.MethodGet, "/api/v1/social/users/"+hTarget+"/posts", "", "u1")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"next_cursor":"nx"`) {
		t.Fatalf("posts = %d %s", w.Code, w.Body.String())
	}
}

func TestSearchUsers_MinLength(t *testing.T) {
	api := &fakeProfileAPI{}
	engine := newProfileEngine(handler.NewProfileHandler(api))
	for _, q := range []string{"", "a", "%20a%20", "%20%20", "%C3%A9", strings.Repeat("a", 101)} {
		w := do(engine, http.MethodGet, "/api/v1/social/users/search?q="+q, "", "v1")
		if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "VALIDATION_ERROR") {
			t.Fatalf("q=%q = %d %s", q, w.Code, w.Body.String())
		}
	}
	if w := do(engine, http.MethodGet, "/api/v1/social/users/search", "", "v1"); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("missing q = %d", w.Code)
	}
	if len(api.calls) != 0 {
		t.Fatalf("service reached: %v", api.calls)
	}
}

func TestSearchUsers_TrimsAndReturnsItems(t *testing.T) {
	ani := "ani"
	api := &fakeProfileAPI{found: []domain.UserSummary{{ID: hTarget, Name: "Ani", Username: &ani, FollowedByMe: true}}}
	engine := newProfileEngine(handler.NewProfileHandler(api))
	w := do(engine, http.MethodGet, "/api/v1/social/users/search?q=%20an%20", "", "v1")
	if w.Code != http.StatusOK || len(api.calls) != 1 || api.calls[0] != "search:an" {
		t.Fatalf("code=%d calls=%v body=%s", w.Code, api.calls, w.Body.String())
	}
	for _, want := range []string{`"items":[`, `"username":"ani"`, `"avatar_url":null`, `"followed_by_me":true`} {
		if !strings.Contains(w.Body.String(), want) {
			t.Fatalf("body %s lacks %s", w.Body.String(), want)
		}
	}
	// Static /search must not be swallowed by /:id.
	api.found = nil
	w = do(engine, http.MethodGet, "/api/v1/social/users/search?q=zz", "", "v1")
	if !strings.Contains(w.Body.String(), `"items":[]`) {
		t.Fatalf("empty result body = %s", w.Body.String())
	}
}
