package handler_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"zyad.cloud/internal/core/middleware"
	"zyad.cloud/internal/modules/inbox"
	"zyad.cloud/internal/modules/inbox/domain"
	"zyad.cloud/internal/modules/inbox/handler"
	"zyad.cloud/internal/modules/inbox/service"
)

const hUser = "11111111-1111-4111-8111-111111111111"

type tokenAuth struct{}

func (tokenAuth) AuthenticateAccessToken(context.Context, string) (middleware.AuthenticatedUser, error) {
	return middleware.AuthenticatedUser{ID: hUser}, nil
}

type fakeInbox struct {
	page      service.Page
	err       error
	markCalls int
	markIDs   []string
	gotCursor string
	gotLimit  int
}

func (f *fakeInbox) List(_ context.Context, _, cursor string, limit int) (service.Page, error) {
	f.gotCursor, f.gotLimit = cursor, limit
	return f.page, f.err
}
func (f *fakeInbox) UnreadCount(context.Context, string) (int, error) { return 5, f.err }
func (f *fakeInbox) MarkRead(_ context.Context, _ string, ids []string) (int, error) {
	f.markCalls++
	f.markIDs = ids
	return 2, f.err
}

func newEngine(svc handler.InboxAPI) *gin.Engine {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	protected := engine.Group("/api/v1")
	protected.Use(middleware.Authenticate(tokenAuth{}))
	var h inbox.Handlers
	if svc != nil {
		h.Inbox = handler.NewInboxHandler(svc)
	}
	inbox.RegisterRoutes(protected, h)
	return engine
}

func do(engine *gin.Engine, method, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer t")
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)
	return w
}

func TestRoutesAbsentWhenFlagOff(t *testing.T) {
	if w := do(newEngine(nil), http.MethodGet, "/api/v1/me/notifications", ""); w.Code != http.StatusNotFound {
		t.Fatalf("code = %d, want 404", w.Code)
	}
}

func TestListNotifications_Shape(t *testing.T) {
	avatar, org, target := "https://m/a.webp", "22222222-2222-4222-8222-222222222222", "33333333-3333-4333-8333-333333333333"
	at := time.Date(2026, 12, 7, 1, 2, 3, 0, time.UTC)
	svc := &fakeInbox{page: service.Page{NextCursor: "nx", Items: []domain.Notification{
		{ID: "n1", Type: domain.TypeLike, Actor: &domain.Actor{ID: "a1", Name: "Ani", Username: "ani", AvatarURL: &avatar},
			ActorCount: 3, OrganizationID: &org, TargetType: "post", TargetID: &target,
			Data: map[string]any{"post_id": target}, Read: true, CreatedAt: at, UpdatedAt: at},
		{ID: "n2", Type: domain.TypeInvoiceDue, TargetType: "", CreatedAt: at, UpdatedAt: at},
	}}}
	w := do(newEngine(svc), http.MethodGet, "/api/v1/me/notifications?cursor=abc&limit=10", "")
	if w.Code != http.StatusOK || svc.gotCursor != "abc" || svc.gotLimit != 10 {
		t.Fatalf("code=%d cursor=%q limit=%d", w.Code, svc.gotCursor, svc.gotLimit)
	}
	var body struct {
		Data struct {
			Items      []map[string]any `json:"items"`
			NextCursor string           `json:"next_cursor"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Data.NextCursor != "nx" || len(body.Data.Items) != 2 {
		t.Fatalf("body = %s", w.Body.String())
	}
	first := body.Data.Items[0]
	for _, k := range []string{"id", "type", "actor", "actor_count", "organization_id", "target_type", "target_id", "data", "read", "created_at", "updated_at"} {
		if _, ok := first[k]; !ok {
			t.Fatalf("field %q missing in %v", k, first)
		}
	}
	actor := first["actor"].(map[string]any)
	if actor["username"] != "ani" || actor["avatar_url"] != avatar || first["actor_count"].(float64) != 3 || first["read"] != true {
		t.Fatalf("first = %v", first)
	}
	second := body.Data.Items[1]
	if second["actor"] != nil || second["organization_id"] != nil || second["target_id"] != nil {
		t.Fatalf("second should have null actor/org/target: %v", second)
	}
	if d, ok := second["data"].(map[string]any); !ok || len(d) != 0 {
		t.Fatalf("data should be {}: %v", second["data"])
	}
}

func TestListNotifications_InvalidCursor(t *testing.T) {
	w := do(newEngine(&fakeInbox{err: domain.ErrCursorInvalid}), http.MethodGet, "/api/v1/me/notifications?cursor=x", "")
	if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "CURSOR_INVALID") {
		t.Fatalf("code=%d body=%s", w.Code, w.Body.String())
	}
}

func TestUnreadCount(t *testing.T) {
	w := do(newEngine(&fakeInbox{}), http.MethodGet, "/api/v1/me/notifications/unread-count", "")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"count":5`) {
		t.Fatalf("code=%d body=%s", w.Code, w.Body.String())
	}
}

func TestMarkRead_AllWhenIdsEmpty(t *testing.T) {
	for _, body := range []string{"", `{}`, `{"ids":[]}`} {
		svc := &fakeInbox{}
		w := do(newEngine(svc), http.MethodPost, "/api/v1/me/notifications/read", body)
		if w.Code != http.StatusOK || svc.markCalls != 1 || len(svc.markIDs) != 0 || !strings.Contains(w.Body.String(), `"unread_count":2`) {
			t.Fatalf("body %q: code=%d calls=%d ids=%v resp=%s", body, w.Code, svc.markCalls, svc.markIDs, w.Body.String())
		}
	}
}

func TestMarkRead_SpecificIDsAndInvalidBody(t *testing.T) {
	svc := &fakeInbox{}
	w := do(newEngine(svc), http.MethodPost, "/api/v1/me/notifications/read", `{"ids":["a","b"]}`)
	if w.Code != http.StatusOK || len(svc.markIDs) != 2 {
		t.Fatalf("code=%d ids=%v", w.Code, svc.markIDs)
	}
	svc = &fakeInbox{}
	if w := do(newEngine(svc), http.MethodPost, "/api/v1/me/notifications/read", `{"ids":`); w.Code != http.StatusUnprocessableEntity || svc.markCalls != 0 {
		t.Fatalf("bad json: code=%d calls=%d", w.Code, svc.markCalls)
	}
}
