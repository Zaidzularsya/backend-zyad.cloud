package handler_test

import (
	"context"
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

type fakeSaveAPI struct {
	calls []string
	err   error
}

func (f *fakeSaveAPI) Save(context.Context, string, string) error {
	f.calls = append(f.calls, "save")
	return f.err
}
func (f *fakeSaveAPI) Unsave(context.Context, string, string) error {
	f.calls = append(f.calls, "unsave")
	return f.err
}
func (f *fakeSaveAPI) ListSaved(context.Context, string, string, int) (service.FeedPage, error) {
	f.calls = append(f.calls, "list")
	return service.FeedPage{NextCursor: "nx"}, f.err
}

func newSaveEngine(h *handler.SaveHandler) *gin.Engine {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	api := engine.Group("/api/v1")
	protected := api.Group("")
	protected.Use(middleware.Authenticate(tokenAuth{}))
	social.RegisterRoutes(api, protected, social.Handlers{Save: h})
	return engine
}

const savePath = "/api/v1/social/posts/" + hTarget + "/save"

func TestSaveRoutesAbsentWhenFlagOff(t *testing.T) {
	engine := newSaveEngine(nil)
	for _, p := range [][2]string{{http.MethodPut, savePath}, {http.MethodDelete, savePath}, {http.MethodGet, "/api/v1/social/me/saved"}} {
		if w := do(engine, p[0], p[1], "", "v1"); w.Code != http.StatusNotFound {
			t.Fatalf("%s %s = %d, want 404", p[0], p[1], w.Code)
		}
	}
}

func TestSaveRoutesShapeAndVerifiedWrites(t *testing.T) {
	api := &fakeSaveAPI{}
	engine := newSaveEngine(handler.NewSaveHandler(api, nil, nil))
	w := do(engine, http.MethodPut, savePath, "", "v1")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"saved":true`) {
		t.Fatalf("save = %d %s", w.Code, w.Body.String())
	}
	w = do(engine, http.MethodDelete, savePath, "", "v1")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"saved":false`) {
		t.Fatalf("unsave = %d %s", w.Code, w.Body.String())
	}
	w = do(engine, http.MethodGet, "/api/v1/social/me/saved", "", "v1")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"next_cursor":"nx"`) || !strings.Contains(w.Body.String(), `"items":[]`) {
		t.Fatalf("list = %d %s", w.Code, w.Body.String())
	}
	api.calls = nil
	for _, m := range []string{http.MethodPut, http.MethodDelete} {
		w := do(engine, m, savePath, "", "u1")
		if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "EMAIL_NOT_VERIFIED") {
			t.Fatalf("%s unverified = %d %s", m, w.Code, w.Body.String())
		}
	}
	if len(api.calls) != 0 {
		t.Fatalf("service reached: %v", api.calls)
	}
}

func TestSaveNonUUIDIs404AndErrorMapping(t *testing.T) {
	api := &fakeSaveAPI{}
	engine := newSaveEngine(handler.NewSaveHandler(api, nil, nil))
	w := do(engine, http.MethodPut, "/api/v1/social/posts/x/save", "", "v1")
	if w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), "POST_NOT_FOUND") || len(api.calls) != 0 {
		t.Fatalf("non-uuid = %d %s calls=%v", w.Code, w.Body.String(), api.calls)
	}
	engine = newSaveEngine(handler.NewSaveHandler(&fakeSaveAPI{err: domain.ErrPostNotFound}, nil, nil))
	w = do(engine, http.MethodPut, savePath, "", "v1")
	if w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), "POST_NOT_FOUND") {
		t.Fatalf("not found = %d %s", w.Code, w.Body.String())
	}
}
