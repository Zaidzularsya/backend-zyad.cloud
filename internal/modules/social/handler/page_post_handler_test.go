package handler_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"zyad.cloud/internal/core/middleware"
	coretenant "zyad.cloud/internal/core/tenant"
	"zyad.cloud/internal/modules/social"
	"zyad.cloud/internal/modules/social/domain"
	"zyad.cloud/internal/modules/social/handler"
	"zyad.cloud/internal/modules/social/service"
)

type fakePagePostAPI struct {
	calls     []string
	canManage bool
	err       error
	badge     *domain.PageBadge
}

func (f *fakePagePostAPI) CreatePagePost(_ context.Context, scope coretenant.Context, _, _ string, _ []string, _ string) (service.PostDTO, bool, error) {
	f.calls = append(f.calls, "create:"+scope.OrganizationID())
	p := samplePost()
	p.Page = f.badge
	return p, true, f.err
}

func (f *fakePagePostAPI) DeletePagePost(_ context.Context, scope coretenant.Context, _, _ string, canManage bool) error {
	f.calls = append(f.calls, "delete:"+scope.OrganizationID())
	f.canManage = canManage
	return f.err
}

// selective denies only the listed permissions.
type selectiveChecker struct{ deny map[string]bool }

func (s selectiveChecker) check(perms []string) error {
	for _, p := range perms {
		if s.deny[p] {
			return context.Canceled
		}
	}
	return nil
}
func (s selectiveChecker) Can(_ context.Context, _ string, p []string) error { return s.check(p) }
func (s selectiveChecker) CanOrganization(_ context.Context, _, _ string, p []string) error {
	return s.check(p)
}

// orgDenyGlobalAllow models a platform admin: the tenant-scoped check fails
// but the global one passes.
type orgDenyGlobalAllow struct{ err error }

func (o orgDenyGlobalAllow) Can(context.Context, string, []string) error { return nil }
func (o orgDenyGlobalAllow) CanOrganization(context.Context, string, string, []string) error {
	return o.err
}

func TestPagePostDeleteGlobalPermissionFallback(t *testing.T) {
	for _, orgErr := range []error{context.Canceled, errors.New("db down")} {
		api := &fakePagePostAPI{}
		gin.SetMode(gin.TestMode)
		engine := gin.New()
		protected := engine.Group("/api/v1").Group("")
		protected.Use(middleware.Authenticate(tokenAuth{}))
		group := protected.Group("/app/social")
		group.Use(func(c *gin.Context) {
			tc, _ := coretenant.NewVerifiedContext(coretenant.VerifiedContextInput{
				OrganizationID: "org-1", OrganizationSlug: "budinet", OrganizationType: coretenant.OrganizationTypeCustomer,
				OrganizationStatus: coretenant.OrganizationStatusActive, ResolutionSource: coretenant.ResolutionSourceInternal,
				DataPlacement: coretenant.DataPlacementShared,
			})
			c.Request = c.Request.WithContext(coretenant.WithContext(c.Request.Context(), tc))
		})
		handler.NewPagePostHandler(api, nil, nil).RegisterRoutes(group, orgDenyGlobalAllow{err: orgErr})
		w := do(engine, http.MethodDelete, "/api/v1/app/social/page/posts/"+hPost, "", "v1")
		if w.Code != http.StatusNoContent || !api.canManage {
			t.Fatalf("org err %v: DELETE = %d canManage=%v; global permission must grant manage", orgErr, w.Code, api.canManage)
		}
	}
}

func newPagePostEngine(h *handler.PagePostHandler, deny ...string) *gin.Engine {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	api := engine.Group("/api/v1")
	protected := api.Group("")
	protected.Use(middleware.Authenticate(tokenAuth{}))
	group := protected.Group("/app/social")
	group.Use(func(c *gin.Context) {
		tc, _ := coretenant.NewVerifiedContext(coretenant.VerifiedContextInput{
			OrganizationID: "org-1", OrganizationSlug: "budinet", OrganizationType: coretenant.OrganizationTypeCustomer,
			OrganizationStatus: coretenant.OrganizationStatusActive, ResolutionSource: coretenant.ResolutionSourceInternal,
			DataPlacement: coretenant.DataPlacementShared,
		})
		c.Request = c.Request.WithContext(coretenant.WithContext(c.Request.Context(), tc))
	})
	social.RegisterRoutes(api, protected, social.Handlers{})
	if h != nil {
		d := map[string]bool{}
		for _, p := range deny {
			d[p] = true
		}
		h.RegisterRoutes(group, selectiveChecker{deny: d})
	}
	return engine
}

func TestPagePostRoutesAbsentWhenFlagOff(t *testing.T) {
	engine := newPagePostEngine(nil)
	if w := do(engine, http.MethodPost, "/api/v1/app/social/page/posts", `{"body":"x"}`, "v1"); w.Code != http.StatusNotFound {
		t.Fatalf("POST = %d", w.Code)
	}
	if w := do(engine, http.MethodDelete, "/api/v1/app/social/page/posts/"+hPost, "", "v1"); w.Code != http.StatusNotFound {
		t.Fatalf("DELETE = %d", w.Code)
	}
}

func TestPagePostRequiresSocialPostPermission(t *testing.T) {
	api := &fakePagePostAPI{}
	engine := newPagePostEngine(handler.NewPagePostHandler(api, nil, nil), "social.post")
	w := do(engine, http.MethodPost, "/api/v1/app/social/page/posts", `{"body":"halo"}`, "v1")
	if w.Code != http.StatusForbidden || len(api.calls) != 0 {
		t.Fatalf("POST = %d %s calls=%v", w.Code, w.Body.String(), api.calls)
	}
}

func TestPagePostRequiresVerifiedEmail(t *testing.T) {
	api := &fakePagePostAPI{}
	engine := newPagePostEngine(handler.NewPagePostHandler(api, nil, nil))
	w := do(engine, http.MethodPost, "/api/v1/app/social/page/posts", `{"body":"halo"}`, "u1")
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "EMAIL_NOT_VERIFIED") || len(api.calls) != 0 {
		t.Fatalf("POST = %d %s", w.Code, w.Body.String())
	}
}

func TestPagePostCreateReturnsPageBadge(t *testing.T) {
	logo := "https://x.test/l.png"
	api := &fakePagePostAPI{badge: &domain.PageBadge{OrganizationID: "org-1", Name: "BudiNet", LogoURL: &logo}}
	engine := newPagePostEngine(handler.NewPagePostHandler(api, nil, nil))
	w := do(engine, http.MethodPost, "/api/v1/app/social/page/posts", `{"body":"halo"}`, "v1")
	if w.Code != http.StatusCreated || len(api.calls) != 1 || api.calls[0] != "create:org-1" {
		t.Fatalf("POST = %d %s calls=%v", w.Code, w.Body.String(), api.calls)
	}
	body := w.Body.String()
	for _, want := range []string{`"official":true`, `"name":"BudiNet"`, `"organization_id":"org-1"`} {
		if !strings.Contains(body, want) {
			t.Fatalf("body missing %s: %s", want, body)
		}
	}
}

func TestPersonalPostJSONHasNullPage(t *testing.T) {
	api := &fakeFeedAPI{created: true}
	engine := newFeedEngine(handler.NewFeedHandler(api, nil, nil))
	w := do(engine, http.MethodPost, "/api/v1/social/posts", `{"body":"halo"}`, "v1")
	if !strings.Contains(w.Body.String(), `"page":null`) {
		t.Fatalf("body = %s", w.Body.String())
	}
}

func TestPagePostDeleteComputesCanManage(t *testing.T) {
	for _, tc := range []struct {
		name string
		deny []string
		want bool
	}{{"owner", nil, true}, {"staff", []string{"social.page.manage"}, false}} {
		t.Run(tc.name, func(t *testing.T) {
			api := &fakePagePostAPI{}
			// social.post is always denied: delete must not depend on it.
			engine := newPagePostEngine(handler.NewPagePostHandler(api, nil, nil), append(tc.deny, "social.post")...)
			w := do(engine, http.MethodDelete, "/api/v1/app/social/page/posts/"+hPost, "", "v1")
			if w.Code != http.StatusNoContent || api.canManage != tc.want || api.calls[0] != "delete:org-1" {
				t.Fatalf("DELETE = %d canManage=%v calls=%v", w.Code, api.canManage, api.calls)
			}
		})
	}
}

func TestPagePostDeleteMapsNotFound(t *testing.T) {
	api := &fakePagePostAPI{err: domain.ErrPostNotFound}
	engine := newPagePostEngine(handler.NewPagePostHandler(api, nil, nil))
	if w := do(engine, http.MethodDelete, "/api/v1/app/social/page/posts/"+hPost, "", "v1"); w.Code != http.StatusNotFound {
		t.Fatalf("DELETE = %d", w.Code)
	}
	if w := do(engine, http.MethodDelete, "/api/v1/app/social/page/posts/xyz", "", "v1"); w.Code != http.StatusNotFound || len(api.calls) != 1 {
		t.Fatalf("non-uuid = %d calls=%v", w.Code, api.calls)
	}
}

func TestPagePostConflictWhenPageInactive(t *testing.T) {
	api := &fakePagePostAPI{err: domain.ErrPageNotActive}
	engine := newPagePostEngine(handler.NewPagePostHandler(api, nil, nil))
	w := do(engine, http.MethodPost, "/api/v1/app/social/page/posts", `{"body":"halo"}`, "v1")
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "PAGE_NOT_ACTIVE") {
		t.Fatalf("POST = %d %s", w.Code, w.Body.String())
	}
}
