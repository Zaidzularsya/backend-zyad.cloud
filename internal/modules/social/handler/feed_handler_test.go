package handler_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	goredis "github.com/redis/go-redis/v9"

	"zyad.cloud/internal/core/middleware"
	"zyad.cloud/internal/modules/social"
	"zyad.cloud/internal/modules/social/domain"
	"zyad.cloud/internal/modules/social/handler"
	"zyad.cloud/internal/modules/social/service"
)

const (
	hUser = "11111111-1111-4111-8111-111111111111"
	hPost = "33333333-3333-4333-8333-333333333333"
)

type fakeFeedAPI struct {
	calls     []string
	created   bool
	idemKey   string
	gotBody   string
	gotMedia  []string
	feedScope string
	feedErr   error
	editErr   error
	purpose   string
}

func samplePost() service.PostDTO {
	created := time.Date(2026, 11, 30, 3, 0, 0, 0, time.UTC)
	username := "ani"
	return service.PostDTO{
		ID: hPost, Status: domain.PostPublished, Body: "halo", CreatedAt: created, PublishedAt: &created,
		Author:    domain.AuthorView{ID: hUser, Name: "Ani", Username: &username},
		Photos:    []service.PhotoDTO{{ID: "p1", Width: 1080, Height: 810, URL: "https://m.test/a", ThumbURL: "https://m.test/b"}},
		LikeCount: 3, CommentCount: 2, IsMine: true, SavedByMe: true,
	}
}

func (f *fakeFeedAPI) CreateUploadFor(_ context.Context, userID, purpose, contentType string, size int64) (service.UploadTicket, error) {
	f.calls = append(f.calls, "upload")
	f.purpose = purpose
	return service.UploadTicket{MediaID: "m1", URL: "https://s3.test/x", Method: "PUT",
		Headers: map[string]string{"Content-Type": contentType}, ExpiresAt: time.Date(2026, 11, 30, 3, 15, 0, 0, time.UTC)}, nil
}

func (f *fakeFeedAPI) CreatePost(_ context.Context, userID, body string, mediaIDs []string, idemKey string) (service.PostDTO, bool, error) {
	f.calls = append(f.calls, "post")
	f.idemKey, f.gotBody, f.gotMedia = idemKey, body, mediaIDs
	return samplePost(), f.created, nil
}

func (f *fakeFeedAPI) Feed(_ context.Context, _, scope, _ string, _ int) (service.FeedPage, error) {
	f.calls = append(f.calls, "feed")
	f.feedScope = scope
	if f.feedErr != nil {
		return service.FeedPage{}, f.feedErr
	}
	return service.FeedPage{Items: []service.PostDTO{samplePost()}}, nil
}

func (f *fakeFeedAPI) Get(_ context.Context, _, postID string) (service.PostDTO, error) {
	f.calls = append(f.calls, "get")
	return samplePost(), nil
}

func (f *fakeFeedAPI) Mine(context.Context, string, string, int) (service.FeedPage, error) {
	f.calls = append(f.calls, "mine")
	return service.FeedPage{Items: []service.PostDTO{}, NextCursor: "abc"}, nil
}

func (f *fakeFeedAPI) Delete(context.Context, string, string) error {
	f.calls = append(f.calls, "delete")
	return nil
}

type fakeCounter struct {
	mu     sync.Mutex
	counts map[string]int64
}

func (f *fakeCounter) Incr(ctx context.Context, key string) *goredis.IntCmd {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.counts[key]++
	cmd := goredis.NewIntCmd(ctx)
	cmd.SetVal(f.counts[key])
	return cmd
}

func (f *fakeCounter) Expire(ctx context.Context, _ string, _ time.Duration) *goredis.BoolCmd {
	return goredis.NewBoolCmd(ctx)
}

type fakeAges struct{ created time.Time }

func (f fakeAges) UserCreatedAt(context.Context, string) (time.Time, error) { return f.created, nil }

// tokens starting with "v" are verified users.
type tokenAuth struct{}

func (tokenAuth) AuthenticateAccessToken(_ context.Context, token string) (middleware.AuthenticatedUser, error) {
	return middleware.AuthenticatedUser{ID: hUser, EmailVerified: strings.HasPrefix(token, "v")}, nil
}

func newFeedEngine(feed *handler.FeedHandler) *gin.Engine {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	api := engine.Group("/api/v1")
	protected := api.Group("")
	protected.Use(middleware.Authenticate(tokenAuth{}))
	social.RegisterRoutes(api, protected, social.Handlers{Feed: feed})
	return engine
}

func do(engine *gin.Engine, method, path, body, token string, headers ...string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)
	return w
}

var feedRoutes = []struct{ method, path, body string }{
	{http.MethodPost, "/api/v1/social/media/uploads", `{"content_type":"image/jpeg","size_bytes":10}`},
	{http.MethodPost, "/api/v1/social/posts", `{"body":"halo"}`},
	{http.MethodGet, "/api/v1/social/feed", ""},
	{http.MethodGet, "/api/v1/social/posts/" + hPost, ""},
	{http.MethodGet, "/api/v1/social/me/posts", ""},
	{http.MethodDelete, "/api/v1/social/posts/" + hPost, ""},
}

func TestFeedRoutesAbsentWhenFlagOff(t *testing.T) {
	engine := newFeedEngine(nil)
	for _, r := range feedRoutes {
		if w := do(engine, r.method, r.path, r.body, "v1"); w.Code != http.StatusNotFound {
			t.Fatalf("%s %s = %d, want 404", r.method, r.path, w.Code)
		}
	}
}

func TestFeedRoutesMounted(t *testing.T) {
	api := &fakeFeedAPI{created: true}
	engine := newFeedEngine(handler.NewFeedHandler(api, nil, nil))
	want := []int{http.StatusCreated, http.StatusCreated, http.StatusOK, http.StatusOK, http.StatusOK, http.StatusNoContent}
	for i, r := range feedRoutes {
		if w := do(engine, r.method, r.path, r.body, "v1"); w.Code != want[i] {
			t.Fatalf("%s %s = %d (%s), want %d", r.method, r.path, w.Code, w.Body.String(), want[i])
		}
	}
}

func TestFeedWritesRequireVerifiedEmail(t *testing.T) {
	api := &fakeFeedAPI{created: true}
	engine := newFeedEngine(handler.NewFeedHandler(api, nil, nil))
	for _, r := range []int{0, 1, 5} {
		route := feedRoutes[r]
		w := do(engine, route.method, route.path, route.body, "u1")
		if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "EMAIL_NOT_VERIFIED") {
			t.Fatalf("%s %s = %d %s", route.method, route.path, w.Code, w.Body.String())
		}
	}
	if len(api.calls) != 0 {
		t.Fatalf("service reached: %v", api.calls)
	}
	// Reads only need auth.
	if w := do(engine, http.MethodGet, "/api/v1/social/feed", "", "u1"); w.Code != http.StatusOK {
		t.Fatalf("feed unverified = %d", w.Code)
	}
}

func TestFeedNonUUIDIs404WithoutService(t *testing.T) {
	api := &fakeFeedAPI{}
	engine := newFeedEngine(handler.NewFeedHandler(api, nil, nil))
	for _, m := range []string{http.MethodGet, http.MethodDelete} {
		w := do(engine, m, "/api/v1/social/posts/not-a-uuid", "", "v1")
		if w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), "POST_NOT_FOUND") {
			t.Fatalf("%s = %d %s", m, w.Code, w.Body.String())
		}
	}
	if len(api.calls) != 0 {
		t.Fatalf("service reached: %v", api.calls)
	}
}

func keysOf(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func TestCreatePostResponseContract(t *testing.T) {
	api := &fakeFeedAPI{created: true}
	engine := newFeedEngine(handler.NewFeedHandler(api, nil, nil))
	w := do(engine, http.MethodPost, "/api/v1/social/posts", `{"body":" halo ","media_ids":["a","b"]}`, "v1", "Idempotency-Key", "k-1")
	if w.Code != http.StatusCreated {
		t.Fatalf("code = %d %s", w.Code, w.Body.String())
	}
	if api.idemKey != "k-1" || api.gotBody != " halo " || len(api.gotMedia) != 2 {
		t.Fatalf("service got key=%q body=%q media=%v", api.idemKey, api.gotBody, api.gotMedia)
	}
	var env struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	got := strings.Join(keysOf(env.Data), ",")
	want := "author,body,comment_count,created_at,edited_at,failure_reason,id,is_mine,like_count,liked_by_me,page,photos,published_at,saved_by_me,status,video"
	if got != want {
		t.Fatalf("post keys = %s\nwant      %s", got, want)
	}
	if _, ok := env.Data["failure_reason"]; !ok || env.Data["failure_reason"] != nil {
		t.Fatalf("failure_reason must be null: %v", env.Data["failure_reason"])
	}
	author := env.Data["author"].(map[string]any)
	if strings.Join(keysOf(author), ",") != "avatar_url,id,name,username" || author["avatar_url"] != nil {
		t.Fatalf("author = %v", author)
	}
	photo := env.Data["photos"].([]any)[0].(map[string]any)
	if strings.Join(keysOf(photo), ",") != "height,id,thumb_url,url,width" {
		t.Fatalf("photo = %v", photo)
	}
	if env.Data["saved_by_me"] != true || env.Data["liked_by_me"] != false {
		t.Fatalf("saved_by_me = %v liked_by_me = %v", env.Data["saved_by_me"], env.Data["liked_by_me"])
	}
	if env.Data["created_at"] != "2026-11-30T03:00:00Z" {
		t.Fatalf("created_at = %v", env.Data["created_at"])
	}

	api.created = false
	if w := do(engine, http.MethodPost, "/api/v1/social/posts", `{"body":"halo"}`, "v1", "Idempotency-Key", "k-1"); w.Code != http.StatusOK {
		t.Fatalf("idempotent replay = %d, want 200", w.Code)
	}
}

func TestFeedAndUploadShapes(t *testing.T) {
	api := &fakeFeedAPI{created: true}
	engine := newFeedEngine(handler.NewFeedHandler(api, nil, nil))
	w := do(engine, http.MethodGet, "/api/v1/social/feed?scope=region", "", "v1")
	if api.feedScope != "region" || w.Code != http.StatusOK {
		t.Fatalf("scope passthrough: %q %d", api.feedScope, w.Code)
	}
	var feed struct {
		Data struct {
			Items      []map[string]any `json:"items"`
			NextCursor *string          `json:"next_cursor"`
		} `json:"data"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &feed)
	if len(feed.Data.Items) != 1 || feed.Data.NextCursor != nil || !strings.Contains(w.Body.String(), `"next_cursor":null`) {
		t.Fatalf("feed = %s", w.Body.String())
	}
	w = do(engine, http.MethodGet, "/api/v1/social/me/posts", "", "v1")
	if !strings.Contains(w.Body.String(), `"next_cursor":"abc"`) || !strings.Contains(w.Body.String(), `"items":[]`) {
		t.Fatalf("mine = %s", w.Body.String())
	}
	w = do(engine, http.MethodPost, "/api/v1/social/media/uploads", `{"content_type":"image/png","size_bytes":5}`, "v1")
	var up struct {
		Data struct {
			MediaID string `json:"media_id"`
			Upload  struct {
				URL       string            `json:"url"`
				Method    string            `json:"method"`
				Headers   map[string]string `json:"headers"`
				ExpiresAt string            `json:"expires_at"`
			} `json:"upload"`
		} `json:"data"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &up)
	if up.Data.MediaID != "m1" || up.Data.Upload.Method != "PUT" || up.Data.Upload.Headers["Content-Type"] != "image/png" ||
		up.Data.Upload.ExpiresAt != "2026-11-30T03:15:00Z" || up.Data.Upload.URL == "" {
		t.Fatalf("upload = %s", w.Body.String())
	}
}

func TestPostRateLimitHalvedForNewAccounts(t *testing.T) {
	for _, tc := range []struct {
		name  string
		age   time.Duration
		limit int
	}{{"old", 48 * time.Hour, 10}, {"new", time.Hour, 5}} {
		counter := &fakeCounter{counts: map[string]int64{}}
		api := &fakeFeedAPI{created: true}
		engine := newFeedEngine(handler.NewFeedHandler(api, counter, fakeAges{created: time.Now().Add(-tc.age)}))
		for i := 0; i < tc.limit; i++ {
			if w := do(engine, http.MethodPost, "/api/v1/social/posts", `{"body":"x"}`, "v1"); w.Code != http.StatusCreated {
				t.Fatalf("%s: request %d = %d", tc.name, i+1, w.Code)
			}
		}
		if w := do(engine, http.MethodPost, "/api/v1/social/posts", `{"body":"x"}`, "v1"); w.Code != http.StatusTooManyRequests {
			t.Fatalf("%s: request over limit = %d", tc.name, w.Code)
		}
		var userKey, ipKey bool
		for k := range counter.counts {
			userKey = userKey || strings.HasPrefix(k, "rl:social:feed:post:user:"+hUser+":")
			ipKey = ipKey || strings.HasPrefix(k, "rl:social:feed:post:ip:")
		}
		if !userKey || !ipKey {
			t.Fatalf("%s: counter keys = %v", tc.name, counter.counts)
		}
	}
}

func TestFeedScopeErrors(t *testing.T) {
	for _, tc := range []struct {
		err  error
		code int
		body string
	}{
		{domain.ErrRegionNotSet, http.StatusConflict, "REGION_NOT_SET"},
		{domain.ErrFeedScopeUnsupported, http.StatusUnprocessableEntity, "FEED_SCOPE_UNSUPPORTED"},
	} {
		api := &fakeFeedAPI{feedErr: tc.err}
		engine := newFeedEngine(handler.NewFeedHandler(api, nil, nil))
		w := do(engine, http.MethodGet, "/api/v1/social/feed?scope=region", "", "v1")
		if w.Code != tc.code || !strings.Contains(w.Body.String(), tc.body) {
			t.Fatalf("%v -> %d %s", tc.err, w.Code, w.Body.String())
		}
	}
}

func TestCreateUploadPassesPurpose(t *testing.T) {
	api := &fakeFeedAPI{}
	engine := newFeedEngine(handler.NewFeedHandler(api, nil, nil))
	w := do(engine, http.MethodPost, "/api/v1/social/media/uploads", `{"content_type":"image/png","size_bytes":5,"purpose":" dm "}`, "v1")
	if w.Code != http.StatusCreated || api.purpose != "dm" {
		t.Fatalf("upload = %d %s purpose=%q", w.Code, w.Body.String(), api.purpose)
	}
	w = do(engine, http.MethodPost, "/api/v1/social/media/uploads", `{"content_type":"image/png","size_bytes":5}`, "v1")
	if w.Code != http.StatusCreated || api.purpose != "" {
		t.Fatalf("default purpose = %q", api.purpose)
	}
}
