package app

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"zyad.cloud/internal/config"
	"zyad.cloud/internal/modules/social"
	"zyad.cloud/internal/modules/social/domain"
	socialhandler "zyad.cloud/internal/modules/social/handler"
	socialservice "zyad.cloud/internal/modules/social/service"
	"zyad.cloud/internal/modules/social/sharepage"
)

type emptySharePages struct{}

func (emptySharePages) Post(context.Context, string) (socialservice.PostDTO, error) {
	return socialservice.PostDTO{}, domain.ErrPostNotFound
}
func (emptySharePages) Trending(context.Context, string) ([]socialservice.PostDTO, error) {
	return nil, nil
}
func (emptySharePages) Profile(context.Context, string) (socialservice.ProfileDTO, []socialservice.PostDTO, error) {
	return socialservice.ProfileDTO{}, nil, domain.ErrSocialUserNotFound
}
func (emptySharePages) Tenant(context.Context, string) (socialservice.PublicPageDTO, []socialservice.PostDTO, error) {
	return socialservice.PublicPageDTO{}, nil, domain.ErrPageNotFound
}

func shareRouterStatus(t *testing.T, h *socialhandler.SharePageHandler, path string) int {
	t.Helper()
	router, err := newRouter(Dependencies{
		Config:         config.Config{App: config.AppConfig{Env: "test"}},
		SocialHandlers: social.Handlers{SharePage: h},
	})
	if err != nil {
		t.Fatalf("newRouter: %v", err)
	}
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
	return w.Code
}

func TestShareRoutesMountedOnEngineRootOnlyWhenHandlerSet(t *testing.T) {
	renderer, err := sharepage.New()
	if err != nil {
		t.Fatal(err)
	}
	h := socialhandler.NewSharePageHandler(emptySharePages{}, &fakeSocialAttribution{}, renderer, nil, socialhandler.SharePageConfig{BaseURL: "https://share.example.test"})

	// Mounted: a rendered 404 page / a 200 page, never the bare router 404 body.
	if got := shareRouterStatus(t, h, "/r/ABCD2345"); got != http.StatusOK {
		t.Fatalf("/r with handler = %d, want 200", got)
	}
	if got := shareRouterStatus(t, h, "/r/_assets/og-default.png"); got != http.StatusOK {
		t.Fatalf("og asset = %d, want 200", got)
	}
	if got := shareRouterStatus(t, h, "/p/not-a-uuid"); got != http.StatusNotFound {
		t.Fatalf("/p/not-a-uuid = %d", got)
	}
	// Flag off (handler nil): the /r page does not exist.
	if got := shareRouterStatus(t, nil, "/r/ABCD2345"); got != http.StatusNotFound {
		t.Fatalf("/r without handler = %d, want 404", got)
	}
}
