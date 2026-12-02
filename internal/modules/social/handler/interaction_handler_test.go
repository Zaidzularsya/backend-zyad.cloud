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

const hComment = "44444444-4444-4444-8444-444444444444"

type fakeInteractionAPI struct {
	calls  []string
	err    error
	body   string
	parent *string
	page   []service.CommentDTO
}

func sampleComment() service.CommentDTO {
	body := "halo"
	parent := hComment
	return service.CommentDTO{
		ID: hComment, PostID: hPost, ParentID: nil, Body: &body,
		Author:    domain.AuthorView{ID: hUser, Name: "Ani"},
		CreatedAt: time.Date(2026, 11, 30, 3, 0, 0, 0, time.UTC), ReplyCount: 1, IsMine: true,
		Replies: []service.CommentDTO{{ID: "r1", PostID: hPost, ParentID: &parent, Body: &body, Author: domain.AuthorView{ID: "u2", Name: "Budi"},
			CreatedAt: time.Date(2026, 11, 30, 3, 1, 0, 0, time.UTC), Replies: []service.CommentDTO{}}},
	}
}

func (f *fakeInteractionAPI) Like(context.Context, string, string) (service.LikeResult, error) {
	f.calls = append(f.calls, "like")
	return service.LikeResult{LikeCount: 4, LikedByMe: true}, f.err
}
func (f *fakeInteractionAPI) Unlike(context.Context, string, string) (service.LikeResult, error) {
	f.calls = append(f.calls, "unlike")
	return service.LikeResult{LikeCount: 3}, f.err
}
func (f *fakeInteractionAPI) CreateComment(_ context.Context, _, _, body string, parent *string) (service.CommentDTO, error) {
	f.calls = append(f.calls, "comment")
	f.body, f.parent = body, parent
	return sampleComment(), f.err
}
func (f *fakeInteractionAPI) ListComments(context.Context, string, string, string, int) (service.CommentPage, error) {
	f.calls = append(f.calls, "list")
	if f.page != nil {
		return service.CommentPage{Items: f.page}, nil
	}
	return service.CommentPage{Items: []service.CommentDTO{sampleComment()}, NextCursor: "nx"}, nil
}
func (f *fakeInteractionAPI) ListReplies(context.Context, string, string, string, int) (service.CommentPage, error) {
	f.calls = append(f.calls, "replies")
	return service.CommentPage{Items: []service.CommentDTO{}}, nil
}
func (f *fakeInteractionAPI) DeleteComment(context.Context, string, string) error {
	f.calls = append(f.calls, "delete")
	return f.err
}

func newInteractionEngine(h *handler.InteractionHandler) *gin.Engine {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	api := engine.Group("/api/v1")
	protected := api.Group("")
	protected.Use(middleware.Authenticate(tokenAuth{}))
	social.RegisterRoutes(api, protected, social.Handlers{Interaction: h})
	return engine
}

var interactionRoutes = []struct {
	method, path, body string
	want               int
}{
	{http.MethodPut, "/api/v1/social/posts/" + hPost + "/like", "", http.StatusOK},
	{http.MethodDelete, "/api/v1/social/posts/" + hPost + "/like", "", http.StatusOK},
	{http.MethodPost, "/api/v1/social/posts/" + hPost + "/comments", `{"body":"halo"}`, http.StatusCreated},
	{http.MethodGet, "/api/v1/social/posts/" + hPost + "/comments", "", http.StatusOK},
	{http.MethodGet, "/api/v1/social/comments/" + hComment + "/replies", "", http.StatusOK},
	{http.MethodDelete, "/api/v1/social/comments/" + hComment, "", http.StatusNoContent},
}

func TestInteractionRoutesAbsentWhenFlagOff(t *testing.T) {
	engine := newInteractionEngine(nil)
	for _, r := range interactionRoutes {
		if w := do(engine, r.method, r.path, r.body, "v1"); w.Code != http.StatusNotFound {
			t.Fatalf("%s %s = %d, want 404", r.method, r.path, w.Code)
		}
	}
}

func TestInteractionRoutesMountedAndVerifiedWrites(t *testing.T) {
	api := &fakeInteractionAPI{}
	engine := newInteractionEngine(handler.NewInteractionHandler(api, nil, nil))
	for _, r := range interactionRoutes {
		if w := do(engine, r.method, r.path, r.body, "v1"); w.Code != r.want {
			t.Fatalf("%s %s = %d (%s), want %d", r.method, r.path, w.Code, w.Body.String(), r.want)
		}
	}
	api.calls = nil
	for i, r := range interactionRoutes {
		w := do(engine, r.method, r.path, r.body, "u1")
		isWrite := r.method != http.MethodGet
		if isWrite && (w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "EMAIL_NOT_VERIFIED")) {
			t.Fatalf("route %d unverified = %d %s", i, w.Code, w.Body.String())
		}
		if !isWrite && w.Code != http.StatusOK {
			t.Fatalf("route %d unverified read = %d", i, w.Code)
		}
	}
	if strings.Join(api.calls, ",") != "list,replies" {
		t.Fatalf("service calls for unverified = %v", api.calls)
	}
}

func TestInteractionNonUUIDIs404(t *testing.T) {
	api := &fakeInteractionAPI{}
	engine := newInteractionEngine(handler.NewInteractionHandler(api, nil, nil))
	for _, c := range []struct{ method, path, code string }{
		{http.MethodPut, "/api/v1/social/posts/x/like", "POST_NOT_FOUND"},
		{http.MethodPost, "/api/v1/social/posts/x/comments", "POST_NOT_FOUND"},
		{http.MethodGet, "/api/v1/social/posts/x/comments", "POST_NOT_FOUND"},
		{http.MethodGet, "/api/v1/social/comments/x/replies", "COMMENT_NOT_FOUND"},
		{http.MethodDelete, "/api/v1/social/comments/x", "COMMENT_NOT_FOUND"},
	} {
		w := do(engine, c.method, c.path, `{"body":"x"}`, "v1")
		if w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), c.code) {
			t.Fatalf("%s %s = %d %s", c.method, c.path, w.Code, w.Body.String())
		}
	}
	if len(api.calls) != 0 {
		t.Fatalf("service reached: %v", api.calls)
	}
}

func TestLikeAndCommentResponseShapes(t *testing.T) {
	api := &fakeInteractionAPI{}
	engine := newInteractionEngine(handler.NewInteractionHandler(api, nil, nil))
	w := do(engine, http.MethodPut, "/api/v1/social/posts/"+hPost+"/like", "", "v1")
	var like struct {
		Data map[string]any `json:"data"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &like)
	if strings.Join(keysOf(like.Data), ",") != "like_count,liked_by_me" || like.Data["like_count"] != float64(4) || like.Data["liked_by_me"] != true {
		t.Fatalf("like = %s", w.Body.String())
	}

	w = do(engine, http.MethodPost, "/api/v1/social/posts/"+hPost+"/comments", `{"body":" halo ","parent_id":"`+hComment+`"}`, "v1")
	if api.body != " halo " || api.parent == nil || *api.parent != hComment {
		t.Fatalf("service got body=%q parent=%v", api.body, api.parent)
	}
	var env struct {
		Data map[string]any `json:"data"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &env)
	if got := strings.Join(keysOf(env.Data), ","); got != "author,body,created_at,deleted,id,is_mine,parent_id,post_id,replies,reply_count" {
		t.Fatalf("comment keys = %s", got)
	}
	if env.Data["parent_id"] != nil || env.Data["created_at"] != "2026-11-30T03:00:00Z" {
		t.Fatalf("comment = %v", env.Data)
	}
	reply := env.Data["replies"].([]any)[0].(map[string]any)
	if reply["parent_id"] != hComment || reply["replies"] == nil {
		t.Fatalf("reply = %v", reply)
	}

	w = do(engine, http.MethodGet, "/api/v1/social/posts/"+hPost+"/comments", "", "v1")
	if !strings.Contains(w.Body.String(), `"next_cursor":"nx"`) {
		t.Fatalf("list = %s", w.Body.String())
	}
}

func TestDeletedCommentRendersNullBody(t *testing.T) {
	deleted := service.CommentDTO{ID: hComment, PostID: hPost, Deleted: true, ReplyCount: 1, Replies: []service.CommentDTO{}}
	engine := newInteractionEngine(handler.NewInteractionHandler(&fakeInteractionAPI{page: []service.CommentDTO{deleted}}, nil, nil))
	w := do(engine, http.MethodGet, "/api/v1/social/posts/"+hPost+"/comments", "", "v1")
	if !strings.Contains(w.Body.String(), `"body":null`) || !strings.Contains(w.Body.String(), `"deleted":true`) {
		t.Fatalf("deleted comment = %s", w.Body.String())
	}
}

func TestCommentBodyOver1000RunesIs422(t *testing.T) {
	svc := service.NewInteractionService(&noStore{}, nil, nil)
	engine := newInteractionEngine(handler.NewInteractionHandler(svc, nil, nil))
	body := `{"body":"` + strings.Repeat("あ", 1001) + `"}`
	w := do(engine, http.MethodPost, "/api/v1/social/posts/"+hPost+"/comments", body, "v1")
	if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "COMMENT_INVALID") {
		t.Fatalf("1001 runes = %d %s", w.Code, w.Body.String())
	}
	body = `{"body":"ok","parent_id":"nope"}`
	w = do(engine, http.MethodPost, "/api/v1/social/posts/"+hPost+"/comments", body, "v1")
	if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "COMMENT_PARENT_INVALID") {
		t.Fatalf("bad parent = %d %s", w.Code, w.Body.String())
	}
}

// noStore fails the test if validation lets a request through.
type noStore struct{ fakeInteractionStoreStub }

type fakeInteractionStoreStub struct{}

func (fakeInteractionStoreStub) Like(context.Context, string, string, time.Time) (int, error) {
	panic("store reached")
}
func (fakeInteractionStoreStub) Unlike(context.Context, string, string) (int, error) {
	panic("store reached")
}
func (fakeInteractionStoreStub) CreateComment(context.Context, domain.Comment) (domain.Comment, error) {
	panic("store reached")
}
func (fakeInteractionStoreStub) ListComments(context.Context, string, string, *domain.Cursor, int) ([]domain.CommentView, error) {
	panic("store reached")
}
func (fakeInteractionStoreStub) ListReplies(context.Context, string, string, *domain.Cursor, int) ([]domain.CommentView, error) {
	panic("store reached")
}
func (fakeInteractionStoreStub) DeleteComment(context.Context, string, string, time.Time) error {
	panic("store reached")
}
func (fakeInteractionStoreStub) GetComment(context.Context, string, string) (domain.CommentView, error) {
	panic("store reached")
}

func TestInteractionErrorMapping(t *testing.T) {
	for _, c := range []struct {
		err  error
		code int
		name string
	}{
		{domain.ErrCommentNotFound, 404, "COMMENT_NOT_FOUND"},
		{domain.ErrPostNotFound, 404, "POST_NOT_FOUND"},
	} {
		api := &fakeInteractionAPI{err: c.err}
		engine := newInteractionEngine(handler.NewInteractionHandler(api, nil, nil))
		w := do(engine, http.MethodDelete, "/api/v1/social/comments/"+hComment, "", "v1")
		if w.Code != c.code || !strings.Contains(w.Body.String(), c.name) {
			t.Fatalf("%v = %d %s", c.err, w.Code, w.Body.String())
		}
	}
}

func TestLikeAndCommentRateLimits(t *testing.T) {
	for _, tc := range []struct {
		name, method, path, body string
		age                      time.Duration
		limit                    int
		ok                       int
		prefix                   string
	}{
		{"like old", http.MethodPut, "/api/v1/social/posts/" + hPost + "/like", "", 48 * time.Hour, 120, 200, "rl:social:feed:like:"},
		{"like new", http.MethodPut, "/api/v1/social/posts/" + hPost + "/like", "", time.Hour, 60, 200, "rl:social:feed:like:"},
		{"comment old", http.MethodPost, "/api/v1/social/posts/" + hPost + "/comments", `{"body":"x"}`, 48 * time.Hour, 30, 201, "rl:social:feed:comment:"},
		{"comment new", http.MethodPost, "/api/v1/social/posts/" + hPost + "/comments", `{"body":"x"}`, time.Hour, 15, 201, "rl:social:feed:comment:"},
	} {
		counter := &fakeCounter{counts: map[string]int64{}}
		engine := newInteractionEngine(handler.NewInteractionHandler(&fakeInteractionAPI{}, counter, fakeAges{created: time.Now().Add(-tc.age)}))
		for i := 0; i < tc.limit; i++ {
			// Spread across IPs would hide the per-user bucket; stay on one user, and the per-IP bucket is 3x.
			if w := do(engine, tc.method, tc.path, tc.body, "v1"); w.Code != tc.ok {
				if w.Code == http.StatusTooManyRequests && i >= tc.limit {
					break
				}
				t.Fatalf("%s: request %d = %d", tc.name, i+1, w.Code)
			}
		}
		if w := do(engine, tc.method, tc.path, tc.body, "v1"); w.Code != http.StatusTooManyRequests {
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
