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

const hTarget = "55555555-5555-4555-8555-555555555555"

type fakeRelationAPI struct {
	calls []string
	err   error
}

func (f *fakeRelationAPI) Follow(context.Context, string, string) (service.FollowResult, error) {
	f.calls = append(f.calls, "follow")
	return service.FollowResult{Following: true, FollowerCount: 3}, f.err
}
func (f *fakeRelationAPI) Unfollow(context.Context, string, string) (service.FollowResult, error) {
	f.calls = append(f.calls, "unfollow")
	return service.FollowResult{FollowerCount: 2}, f.err
}
func (f *fakeRelationAPI) Block(context.Context, string, string) error {
	f.calls = append(f.calls, "block")
	return f.err
}
func (f *fakeRelationAPI) Unblock(context.Context, string, string) error {
	f.calls = append(f.calls, "unblock")
	return f.err
}
func (f *fakeRelationAPI) Mute(context.Context, string, string) error {
	f.calls = append(f.calls, "mute")
	return f.err
}
func (f *fakeRelationAPI) Unmute(context.Context, string, string) error {
	f.calls = append(f.calls, "unmute")
	return f.err
}

func sampleUsers() service.UserPage {
	u := "ani"
	return service.UserPage{Items: []domain.UserSummary{{ID: hTarget, Name: "Ani", Username: &u, FollowedByMe: true,
		At: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)}}, NextCursor: "nx"}
}

func (f *fakeRelationAPI) ListBlocks(context.Context, string, string, int) (service.UserPage, error) {
	f.calls = append(f.calls, "blocks")
	return sampleUsers(), f.err
}
func (f *fakeRelationAPI) ListMutes(context.Context, string, string, int) (service.UserPage, error) {
	f.calls = append(f.calls, "mutes")
	return sampleUsers(), f.err
}
func (f *fakeRelationAPI) ListFollowers(context.Context, string, string, string, int) (service.UserPage, error) {
	f.calls = append(f.calls, "followers")
	return sampleUsers(), f.err
}
func (f *fakeRelationAPI) ListFollowing(context.Context, string, string, string, int) (service.UserPage, error) {
	f.calls = append(f.calls, "following")
	return sampleUsers(), f.err
}

func newRelationEngine(h *handler.RelationHandler) *gin.Engine {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	api := engine.Group("/api/v1")
	protected := api.Group("")
	protected.Use(middleware.Authenticate(tokenAuth{}))
	social.RegisterRoutes(api, protected, social.Handlers{Relation: h})
	return engine
}

var relationRoutes = []struct {
	method, path string
	want         int
	write        bool
}{
	{http.MethodPut, "/api/v1/social/users/" + hTarget + "/follow", http.StatusOK, true},
	{http.MethodDelete, "/api/v1/social/users/" + hTarget + "/follow", http.StatusOK, true},
	{http.MethodPut, "/api/v1/social/users/" + hTarget + "/block", http.StatusNoContent, true},
	{http.MethodDelete, "/api/v1/social/users/" + hTarget + "/block", http.StatusNoContent, true},
	{http.MethodPut, "/api/v1/social/users/" + hTarget + "/mute", http.StatusNoContent, true},
	{http.MethodDelete, "/api/v1/social/users/" + hTarget + "/mute", http.StatusNoContent, true},
	{http.MethodGet, "/api/v1/social/me/blocks", http.StatusOK, false},
	{http.MethodGet, "/api/v1/social/me/mutes", http.StatusOK, false},
	{http.MethodGet, "/api/v1/social/users/" + hTarget + "/followers", http.StatusOK, false},
	{http.MethodGet, "/api/v1/social/users/" + hTarget + "/following", http.StatusOK, false},
}

func TestRelationRoutesAbsentWhenFlagOff(t *testing.T) {
	engine := newRelationEngine(nil)
	for _, r := range relationRoutes {
		if w := do(engine, r.method, r.path, "", "v1"); w.Code != http.StatusNotFound {
			t.Fatalf("%s %s = %d, want 404", r.method, r.path, w.Code)
		}
	}
}

func TestRelationRoutesMountedAndWritesNeedVerifiedEmail(t *testing.T) {
	api := &fakeRelationAPI{}
	engine := newRelationEngine(handler.NewRelationHandler(api, nil, nil))
	for _, r := range relationRoutes {
		if w := do(engine, r.method, r.path, "", "v1"); w.Code != r.want {
			t.Fatalf("%s %s = %d (%s), want %d", r.method, r.path, w.Code, w.Body.String(), r.want)
		}
	}
	api.calls = nil
	for _, r := range relationRoutes {
		w := do(engine, r.method, r.path, "", "u1")
		if r.write && (w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "EMAIL_NOT_VERIFIED")) {
			t.Fatalf("%s %s unverified = %d %s", r.method, r.path, w.Code, w.Body.String())
		}
		if !r.write && w.Code != http.StatusOK {
			t.Fatalf("%s %s unverified read = %d", r.method, r.path, w.Code)
		}
	}
	if strings.Join(api.calls, ",") != "blocks,mutes,followers,following" {
		t.Fatalf("service reached by unverified writes: %v", api.calls)
	}
}

func TestRelationNonUUIDIs404(t *testing.T) {
	api := &fakeRelationAPI{}
	engine := newRelationEngine(handler.NewRelationHandler(api, nil, nil))
	for _, r := range relationRoutes {
		path := strings.Replace(r.path, hTarget, "x", 1)
		if path == r.path {
			continue
		}
		w := do(engine, r.method, path, "", "v1")
		if w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), "USER_NOT_FOUND") {
			t.Fatalf("%s %s = %d %s", r.method, path, w.Code, w.Body.String())
		}
	}
	if len(api.calls) != 0 {
		t.Fatalf("service reached: %v", api.calls)
	}
}

func TestRelationResponseShapes(t *testing.T) {
	engine := newRelationEngine(handler.NewRelationHandler(&fakeRelationAPI{}, nil, nil))
	w := do(engine, http.MethodPut, "/api/v1/social/users/"+hTarget+"/follow", "", "v1")
	var env struct {
		Data map[string]any `json:"data"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &env)
	if strings.Join(keysOf(env.Data), ",") != "follower_count,following" || env.Data["following"] != true || env.Data["follower_count"] != float64(3) {
		t.Fatalf("follow = %s", w.Body.String())
	}
	w = do(engine, http.MethodDelete, "/api/v1/social/users/"+hTarget+"/follow", "", "v1")
	if !strings.Contains(w.Body.String(), `"following":false`) {
		t.Fatalf("unfollow = %s", w.Body.String())
	}

	w = do(engine, http.MethodGet, "/api/v1/social/me/blocks", "", "v1")
	var page struct {
		Data struct {
			Items      []map[string]any `json:"items"`
			NextCursor *string          `json:"next_cursor"`
		} `json:"data"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &page)
	if len(page.Data.Items) != 1 || page.Data.NextCursor == nil || *page.Data.NextCursor != "nx" {
		t.Fatalf("page = %s", w.Body.String())
	}
	if got := strings.Join(keysOf(page.Data.Items[0]), ","); got != "avatar_url,followed_by_me,id,name,username" {
		t.Fatalf("item keys = %s", got)
	}
}

func TestRelationErrorMapping(t *testing.T) {
	for _, c := range []struct {
		err    error
		status int
		code   string
	}{
		{domain.ErrSocialUserNotFound, 404, "USER_NOT_FOUND"},
		{domain.ErrCannotFollowSelf, 422, "CANNOT_FOLLOW_SELF"},
		{domain.ErrCannotTargetSelf, 422, "CANNOT_TARGET_SELF"},
	} {
		engine := newRelationEngine(handler.NewRelationHandler(&fakeRelationAPI{err: c.err}, nil, nil))
		w := do(engine, http.MethodPut, "/api/v1/social/users/"+hTarget+"/follow", "", "v1")
		if w.Code != c.status || !strings.Contains(w.Body.String(), c.code) {
			t.Fatalf("%v = %d %s", c.err, w.Code, w.Body.String())
		}
	}
	// The new 404 must not be shadowed by the Tahap 1 claim-specific message.
	engine := newRelationEngine(handler.NewRelationHandler(&fakeRelationAPI{err: domain.ErrSocialUserNotFound}, nil, nil))
	w := do(engine, http.MethodPut, "/api/v1/social/users/"+hTarget+"/follow", "", "v1")
	if !strings.Contains(w.Body.String(), "Pengguna tidak ditemukan.") {
		t.Fatalf("message = %s", w.Body.String())
	}
}

func TestRelationRateLimits(t *testing.T) {
	for _, tc := range []struct {
		name, method, path string
		age                time.Duration
		limit              int
		ok                 int
		prefix             string
	}{
		{"follow old", http.MethodPut, "/api/v1/social/users/" + hTarget + "/follow", 48 * time.Hour, 60, 200, "rl:social:feed:follow:"},
		{"follow new", http.MethodPut, "/api/v1/social/users/" + hTarget + "/follow", time.Hour, 30, 200, "rl:social:feed:follow:"},
		{"block old", http.MethodPut, "/api/v1/social/users/" + hTarget + "/block", 48 * time.Hour, 60, 204, "rl:social:feed:block:"},
		{"mute shares block bucket", http.MethodPut, "/api/v1/social/users/" + hTarget + "/mute", 48 * time.Hour, 60, 204, "rl:social:feed:block:"},
	} {
		counter := &fakeCounter{counts: map[string]int64{}}
		engine := newRelationEngine(handler.NewRelationHandler(&fakeRelationAPI{}, counter, fakeAges{created: time.Now().Add(-tc.age)}))
		for i := 0; i < tc.limit; i++ {
			if w := do(engine, tc.method, tc.path, "", "v1"); w.Code != tc.ok {
				t.Fatalf("%s: request %d = %d", tc.name, i+1, w.Code)
			}
		}
		if w := do(engine, tc.method, tc.path, "", "v1"); w.Code != http.StatusTooManyRequests {
			t.Fatalf("%s: over limit = %d", tc.name, w.Code)
		}
		var userKey, ipKey bool
		for k := range counter.counts {
			userKey = userKey || strings.HasPrefix(k, tc.prefix+"user:"+hUser+":")
			ipKey = ipKey || strings.HasPrefix(k, tc.prefix+"ip:")
		}
		if !userKey || !ipKey {
			t.Fatalf("%s: counter keys = %v", tc.name, counter.counts)
		}
	}
}
