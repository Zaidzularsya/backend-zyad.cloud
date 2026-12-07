package handler_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	goredis "github.com/redis/go-redis/v9"

	"zyad.cloud/internal/core/middleware"
	"zyad.cloud/internal/modules/messaging"
	"zyad.cloud/internal/modules/messaging/domain"
	"zyad.cloud/internal/modules/messaging/handler"
	"zyad.cloud/internal/modules/messaging/service"
)

const (
	hUser   = "11111111-1111-4111-8111-111111111111"
	hConv   = "33333333-3333-4333-8333-333333333333"
	hClient = "44444444-4444-4444-8444-444444444444"
)

type tokenAuth struct{}

func (tokenAuth) AuthenticateAccessToken(_ context.Context, token string) (middleware.AuthenticatedUser, error) {
	return middleware.AuthenticatedUser{ID: hUser, EmailVerified: strings.HasPrefix(token, "v")}, nil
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

type fakeDM struct {
	calls   []string
	created bool
	err     error
}

func (f *fakeDM) List(context.Context, string, string, int) (service.ConversationPage, error) {
	f.calls = append(f.calls, "list")
	return service.ConversationPage{Items: []service.ConversationDTO{}}, f.err
}
func (f *fakeDM) Start(context.Context, string, string) (service.ConversationDTO, bool, error) {
	f.calls = append(f.calls, "start")
	return service.ConversationDTO{ID: hConv}, f.created, f.err
}
func (f *fakeDM) UnreadCount(context.Context, string) (int, error) {
	f.calls = append(f.calls, "unread")
	return 4, f.err
}
func (f *fakeDM) Messages(context.Context, string, string, string, string, int) (service.MessagePage, error) {
	f.calls = append(f.calls, "messages")
	return service.MessagePage{Items: []service.MessageDTO{}}, f.err
}
func (f *fakeDM) Send(_ context.Context, _, _ string, in service.SendInput) (service.MessageDTO, bool, error) {
	f.calls = append(f.calls, "send")
	return service.MessageDTO{ID: "m1", ClientID: in.ClientID, Body: in.Body}, f.created, f.err
}
func (f *fakeDM) MarkRead(context.Context, string, string, string) (int, error) {
	f.calls = append(f.calls, "read")
	return 0, f.err
}
func (f *fakeDM) Delete(context.Context, string, string) error {
	f.calls = append(f.calls, "delete")
	return f.err
}
func (f *fakeDM) MediaURL(context.Context, string, string) (service.MediaURLDTO, error) {
	f.calls = append(f.calls, "media")
	return service.MediaURLDTO{URL: "https://s3.test/x"}, f.err
}
func (f *fakeDM) CompleteMedia(context.Context, string, string) (service.MediaStatusDTO, error) {
	f.calls = append(f.calls, "complete")
	return service.MediaStatusDTO{ID: "x", Status: "queued"}, f.err
}

func newEngine(h *handler.DMHandler) *gin.Engine {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	protected := engine.Group("/api/v1")
	protected.Use(middleware.Authenticate(tokenAuth{}))
	messaging.RegisterRoutes(protected, messaging.Handlers{DM: h})
	return engine
}

func do(engine *gin.Engine, method, path, body, token string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = "10.0.0.1:1234"
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)
	return w
}

const sendPath = "/api/v1/me/conversations/" + hConv + "/messages"
const sendBody = `{"client_id":"` + hClient + `","body":"hi"}`

func TestSendMessage_RequiresVerifiedEmail(t *testing.T) {
	api := &fakeDM{created: true}
	engine := newEngine(handler.NewDMHandler(api, nil))
	w := do(engine, http.MethodPost, sendPath, sendBody, "u1")
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "EMAIL_NOT_VERIFIED") || len(api.calls) != 0 {
		t.Fatalf("unverified = %d %s calls=%v", w.Code, w.Body.String(), api.calls)
	}
	// Reading needs no verification.
	if w := do(engine, http.MethodGet, sendPath, "", "u1"); w.Code != http.StatusOK {
		t.Fatalf("read unverified = %d %s", w.Code, w.Body.String())
	}
	w = do(engine, http.MethodPost, sendPath, sendBody, "v1")
	if w.Code != http.StatusCreated || !strings.Contains(w.Body.String(), `"client_id":"`+hClient+`"`) {
		t.Fatalf("verified = %d %s", w.Code, w.Body.String())
	}
	api.created = false
	if w := do(engine, http.MethodPost, sendPath, sendBody, "v1"); w.Code != http.StatusOK {
		t.Fatalf("retry = %d, want 200", w.Code)
	}
}

func TestSendMessage_RateLimited(t *testing.T) {
	api := &fakeDM{created: true}
	engine := newEngine(handler.NewDMHandler(api, &fakeCounter{counts: map[string]int64{}}))
	for i := 1; i <= 60; i++ {
		if w := do(engine, http.MethodPost, sendPath, sendBody, "v1"); w.Code != http.StatusCreated {
			t.Fatalf("call %d = %d %s", i, w.Code, w.Body.String())
		}
	}
	w := do(engine, http.MethodPost, sendPath, sendBody, "v1")
	if w.Code != http.StatusTooManyRequests || !strings.Contains(w.Body.String(), "RATE_LIMITED") {
		t.Fatalf("call 61 = %d %s", w.Code, w.Body.String())
	}
	if len(api.calls) != 60 {
		t.Fatalf("service calls = %d, want 60", len(api.calls))
	}
}

func TestRoutesAbsentWhenFeedDisabled(t *testing.T) {
	engine := newEngine(nil)
	for _, p := range [][2]string{
		{http.MethodGet, "/api/v1/me/conversations"},
		{http.MethodPost, "/api/v1/me/conversations"},
		{http.MethodGet, "/api/v1/me/conversations/unread-count"},
		{http.MethodGet, sendPath},
		{http.MethodPost, sendPath},
		{http.MethodPost, "/api/v1/me/conversations/" + hConv + "/read"},
		{http.MethodDelete, "/api/v1/me/conversations/" + hConv},
		{http.MethodGet, "/api/v1/me/dm/media/" + hClient},
		{http.MethodPost, "/api/v1/me/dm/media/" + hClient + "/complete"},
	} {
		if w := do(engine, p[0], p[1], "{}", "v1"); w.Code != http.StatusNotFound {
			t.Fatalf("%s %s = %d, want 404", p[0], p[1], w.Code)
		}
	}
}

func TestStartConversation_StatusAndErrorMapping(t *testing.T) {
	api := &fakeDM{created: true}
	engine := newEngine(handler.NewDMHandler(api, nil))
	body := `{"user_id":"` + hClient + `"}`
	if w := do(engine, http.MethodPost, "/api/v1/me/conversations", body, "v1"); w.Code != http.StatusCreated {
		t.Fatalf("new = %d %s", w.Code, w.Body.String())
	}
	api.created = false
	if w := do(engine, http.MethodPost, "/api/v1/me/conversations", body, "v1"); w.Code != http.StatusOK {
		t.Fatalf("existing = %d", w.Code)
	}
	for _, tc := range []struct {
		err    error
		status int
		code   string
	}{
		{domain.ErrInvalid, http.StatusUnprocessableEntity, "DM_INVALID"},
		{domain.ErrSelfConversation, http.StatusUnprocessableEntity, "DM_INVALID"},
		{domain.ErrClientIDConflict, http.StatusUnprocessableEntity, "DM_INVALID"},
		{domain.ErrCursorInvalid, http.StatusUnprocessableEntity, "DM_INVALID"},
		{domain.ErrNotFound, http.StatusNotFound, "DM_NOT_FOUND"},
		{domain.ErrBlocked, http.StatusForbidden, "DM_BLOCKED"},
		{domain.ErrSuspended, http.StatusForbidden, "SOCIAL_SUSPENDED"},
	} {
		api.err = tc.err
		w := do(engine, http.MethodPost, "/api/v1/me/conversations", body, "v1")
		if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.code) {
			t.Fatalf("%v = %d %s", tc.err, w.Code, w.Body.String())
		}
	}
}

func TestUnreadCountAndMalformedBody(t *testing.T) {
	api := &fakeDM{}
	engine := newEngine(handler.NewDMHandler(api, nil))
	w := do(engine, http.MethodGet, "/api/v1/me/conversations/unread-count", "", "u1")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"count":4`) {
		t.Fatalf("unread = %d %s", w.Code, w.Body.String())
	}
	w = do(engine, http.MethodPost, sendPath, `{"client_id":`, "v1")
	if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "DM_INVALID") {
		t.Fatalf("malformed = %d %s", w.Code, w.Body.String())
	}
}

func TestStartConversation_RequiresVerifiedEmail(t *testing.T) {
	api := &fakeDM{created: true}
	engine := newEngine(handler.NewDMHandler(api, nil))
	body := `{"user_id":"` + hClient + `"}`
	w := do(engine, http.MethodPost, "/api/v1/me/conversations", body, "u1")
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "EMAIL_NOT_VERIFIED") || len(api.calls) != 0 {
		t.Fatalf("unverified = %d %s calls=%v", w.Code, w.Body.String(), api.calls)
	}
	if w := do(engine, http.MethodPost, "/api/v1/me/conversations", body, "v1"); w.Code != http.StatusCreated {
		t.Fatalf("verified = %d %s", w.Code, w.Body.String())
	}
}

func TestStartConversation_RateLimited(t *testing.T) {
	api := &fakeDM{created: true}
	engine := newEngine(handler.NewDMHandler(api, &fakeCounter{counts: map[string]int64{}}))
	body := `{"user_id":"` + hClient + `"}`
	for i := 1; i <= 30; i++ {
		if w := do(engine, http.MethodPost, "/api/v1/me/conversations", body, "v1"); w.Code != http.StatusCreated {
			t.Fatalf("call %d = %d %s", i, w.Code, w.Body.String())
		}
	}
	w := do(engine, http.MethodPost, "/api/v1/me/conversations", body, "v1")
	if w.Code != http.StatusTooManyRequests || !strings.Contains(w.Body.String(), "RATE_LIMITED") {
		t.Fatalf("call 31 = %d %s", w.Code, w.Body.String())
	}
	// Sending keeps its own bucket.
	if w := do(engine, http.MethodPost, sendPath, sendBody, "v1"); w.Code != http.StatusCreated {
		t.Fatalf("send after start limit = %d", w.Code)
	}
}
