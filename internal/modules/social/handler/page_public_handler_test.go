package handler_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"zyad.cloud/internal/core/middleware"
	"zyad.cloud/internal/modules/social"
	"zyad.cloud/internal/modules/social/domain"
	"zyad.cloud/internal/modules/social/handler"
	"zyad.cloud/internal/modules/social/service"
)

type fakePagePublicAPI struct {
	calls []string
	err   error
}

func (f *fakePagePublicAPI) Follow(_ context.Context, _, id string) (service.FollowResult, error) {
	f.calls = append(f.calls, "follow:"+id)
	return service.FollowResult{Following: true, FollowerCount: 4}, f.err
}
func (f *fakePagePublicAPI) Unfollow(_ context.Context, _, id string) (service.FollowResult, error) {
	f.calls = append(f.calls, "unfollow:"+id)
	return service.FollowResult{FollowerCount: 3}, f.err
}
func (f *fakePagePublicAPI) Get(_ context.Context, _, id string) (service.PublicPageDTO, error) {
	f.calls = append(f.calls, "get:"+id)
	url := "https://toko.zyad.cloud"
	return service.PublicPageDTO{
		PublicPage:   domain.PublicPage{OrganizationID: id, Name: "Toko Ani", FollowerCount: 4, PostCount: 2, FollowedByMe: true, LandingURL: &url},
		ServiceAreas: []service.RegionNameDTO{{Code: "11.01.01", DistrictName: "Bakongan", RegencyName: "Aceh Selatan"}},
	}, f.err
}
func (f *fakePagePublicAPI) ListPosts(_ context.Context, _, id, _ string, _ int) (service.FeedPage, error) {
	f.calls = append(f.calls, "posts:"+id)
	return service.FeedPage{NextCursor: "nx"}, f.err
}

func newPagePublicEngine(h *handler.PagePublicHandler) *gin.Engine {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	api := engine.Group("/api/v1")
	protected := api.Group("")
	protected.Use(middleware.Authenticate(tokenAuth{}))
	social.RegisterRoutes(api, protected, social.Handlers{PagePublic: h})
	return engine
}

var pageRoutes = []struct {
	method, path string
	write        bool
}{
	{http.MethodGet, "/api/v1/social/pages/" + hTarget, false},
	{http.MethodGet, "/api/v1/social/pages/" + hTarget + "/posts", false},
	{http.MethodPut, "/api/v1/social/pages/" + hTarget + "/follow", true},
	{http.MethodDelete, "/api/v1/social/pages/" + hTarget + "/follow", true},
}

func TestPagePublicRoutesAbsentWhenFlagOff(t *testing.T) {
	engine := newPagePublicEngine(nil)
	for _, r := range pageRoutes {
		if w := do(engine, r.method, r.path, "", "v1"); w.Code != http.StatusNotFound {
			t.Fatalf("%s %s = %d, want 404", r.method, r.path, w.Code)
		}
	}
}

func TestPagePublicWritesRequireVerifiedEmail(t *testing.T) {
	api := &fakePagePublicAPI{}
	engine := newPagePublicEngine(handler.NewPagePublicHandler(api, nil, nil))
	for _, r := range pageRoutes {
		w := do(engine, r.method, r.path, "", "u1")
		if r.write && (w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "EMAIL_NOT_VERIFIED")) {
			t.Fatalf("%s %s unverified = %d %s", r.method, r.path, w.Code, w.Body.String())
		}
		if !r.write && w.Code != http.StatusOK {
			t.Fatalf("%s %s unverified read = %d", r.method, r.path, w.Code)
		}
	}
	for _, c := range api.calls {
		if strings.Contains(c, "follow") {
			t.Fatalf("service reached by unverified writes: %v", api.calls)
		}
	}
}

func TestPagePublicJSONShapeHasNoSensitiveFields(t *testing.T) {
	engine := newPagePublicEngine(handler.NewPagePublicHandler(&fakePagePublicAPI{}, nil, nil))
	w := do(engine, http.MethodGet, "/api/v1/social/pages/"+hTarget, "", "v1")
	var env struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"organization_id", "name", "logo_url", "service_areas", "follower_count", "post_count", "followed_by_me", "landing_url"} {
		if _, ok := env.Data[k]; !ok {
			t.Errorf("missing key %q", k)
		}
	}
	for _, k := range []string{"email", "phone", "members", "slug", "metadata", "service_area_codes"} {
		if _, ok := env.Data[k]; ok {
			t.Errorf("public page must not expose %q", k)
		}
	}
	areas, _ := env.Data["service_areas"].([]any)
	if len(areas) != 1 {
		t.Fatalf("service_areas = %v, want exactly 1", env.Data["service_areas"])
	}
	first, _ := areas[0].(map[string]any)
	if first["code"] != "11.01.01" || first["district_name"] != "Bakongan" || first["regency_name"] != "Aceh Selatan" {
		t.Fatalf("service_areas = %v", env.Data["service_areas"])
	}
	if env.Data["landing_url"] != "https://toko.zyad.cloud" {
		t.Fatalf("landing_url = %v", env.Data["landing_url"])
	}
}

func TestPagePublicFollowResponseAndErrors(t *testing.T) {
	api := &fakePagePublicAPI{}
	engine := newPagePublicEngine(handler.NewPagePublicHandler(api, nil, nil))
	w := do(engine, http.MethodPut, "/api/v1/social/pages/"+hTarget+"/follow", "", "v1")
	if strings.Join(keysOfBody(t, w.Body.Bytes()), ",") != "follower_count,following" || !strings.Contains(w.Body.String(), `"following":true`) {
		t.Fatalf("follow = %s", w.Body.String())
	}
	w = do(engine, http.MethodDelete, "/api/v1/social/pages/"+hTarget+"/follow", "", "v1")
	if !strings.Contains(w.Body.String(), `"following":false`) {
		t.Fatalf("unfollow = %s", w.Body.String())
	}

	// A malformed id is a 404 before the service is reached.
	api.calls = nil
	for _, r := range pageRoutes {
		w := do(engine, r.method, strings.Replace(r.path, hTarget, "x", 1), "", "v1")
		if w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), "PAGE_NOT_FOUND") {
			t.Fatalf("%s bad id = %d %s", r.method, w.Code, w.Body.String())
		}
	}
	if len(api.calls) != 0 {
		t.Fatalf("service reached: %v", api.calls)
	}

	api.err = domain.ErrPageNotFound
	for _, r := range pageRoutes {
		w := do(engine, r.method, r.path, "", "v1")
		if w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), "PAGE_NOT_FOUND") {
			t.Fatalf("%s %s inactive = %d %s", r.method, r.path, w.Code, w.Body.String())
		}
	}
}

func keysOfBody(t *testing.T, body []byte) []string {
	t.Helper()
	var env struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		t.Fatal(err)
	}
	return keysOf(env.Data)
}

// Page follows and user follows draw from the same `follow` bucket.
func TestPageFollowSharesFollowBucket(t *testing.T) {
	counter := &fakeCounter{counts: map[string]int64{}}
	ages := fakeAges{created: time.Now().Add(-48 * time.Hour)}
	engine := newPagePublicEngine(handler.NewPagePublicHandler(&fakePagePublicAPI{}, counter, ages))
	path := "/api/v1/social/pages/" + hTarget + "/follow"
	for i := 0; i < 60; i++ {
		if w := do(engine, http.MethodPut, path, "", "v1"); w.Code != http.StatusOK {
			t.Fatalf("request %d = %d", i+1, w.Code)
		}
	}
	if w := do(engine, http.MethodPut, path, "", "v1"); w.Code != http.StatusTooManyRequests {
		t.Fatalf("over limit = %d", w.Code)
	}
	var userKey bool
	for k := range counter.counts {
		userKey = userKey || strings.HasPrefix(k, "rl:social:feed:follow:user:"+hUser+":")
	}
	if !userKey {
		t.Fatalf("counter keys = %v", counter.counts)
	}
}
