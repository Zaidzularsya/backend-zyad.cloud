package handler_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/gin-gonic/gin"

	"zyad.cloud/internal/core/middleware"
	coretenant "zyad.cloud/internal/core/tenant"
	"zyad.cloud/internal/modules/social"
	"zyad.cloud/internal/modules/social/domain"
	"zyad.cloud/internal/modules/social/handler"
	"zyad.cloud/internal/modules/social/service"
)

type fakePageAPI struct {
	status service.PageStatusDTO
	err    error
	calls  []string
}

func (f *fakePageAPI) Status(context.Context, coretenant.Context) (service.PageStatusDTO, error) {
	f.calls = append(f.calls, "status")
	return f.status, f.err
}
func (f *fakePageAPI) Activate(context.Context, coretenant.Context, string) (domain.Page, error) {
	f.calls = append(f.calls, "activate")
	return domain.Page{OrganizationID: "org-1", Status: domain.PageActive, DisplayName: "BudiNet"}, f.err
}
func (f *fakePageAPI) Deactivate(context.Context, coretenant.Context) error {
	f.calls = append(f.calls, "deactivate")
	return f.err
}

type denyChecker struct{ deny bool }

func (d denyChecker) Can(context.Context, string, []string) error { return d.err() }
func (d denyChecker) CanOrganization(context.Context, string, string, []string) error {
	return d.err()
}
func (d denyChecker) err() error {
	if d.deny {
		return context.Canceled
	}
	return nil
}

func newPageEngine(h *handler.PageTenantHandler, deny bool) *gin.Engine {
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
		h.RegisterRoutes(group, denyChecker{deny: deny})
	}
	return engine
}

func TestPageRoutesAbsentWhenFlagOff(t *testing.T) {
	engine := newPageEngine(nil, false)
	for _, m := range []string{http.MethodGet, http.MethodPut, http.MethodDelete} {
		if w := do(engine, m, "/api/v1/app/social/page", "", "v1"); w.Code != http.StatusNotFound {
			t.Fatalf("%s = %d, want 404", m, w.Code)
		}
	}
}

func TestPageWritesNeedManagePermission(t *testing.T) {
	api := &fakePageAPI{}
	engine := newPageEngine(handler.NewPageTenantHandler(api), true)
	for _, m := range []string{http.MethodPut, http.MethodDelete} {
		if w := do(engine, m, "/api/v1/app/social/page", "", "v1"); w.Code != http.StatusForbidden {
			t.Fatalf("%s = %d, want 403", m, w.Code)
		}
	}
	if len(api.calls) != 0 {
		t.Fatalf("service called despite 403: %v", api.calls)
	}
	// Reading stays open to any tenant member.
	if w := do(engine, http.MethodGet, "/api/v1/app/social/page", "", "v1"); w.Code != http.StatusOK {
		t.Fatalf("GET = %d", w.Code)
	}
}

func TestPageGetReportsCheckoutWorkspaceReason(t *testing.T) {
	reason := "checkout_workspace"
	api := &fakePageAPI{status: service.PageStatusDTO{Status: "none", Reason: &reason}}
	engine := newPageEngine(handler.NewPageTenantHandler(api), false)
	w := do(engine, http.MethodGet, "/api/v1/app/social/page", "", "v1")
	var body struct {
		Data struct {
			Status      string  `json:"status"`
			CanActivate bool    `json:"can_activate"`
			Reason      *string `json:"reason"`
			Page        any     `json:"page"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || w.Code != http.StatusOK {
		t.Fatalf("GET = %d %s", w.Code, w.Body.String())
	}
	d := body.Data
	if d.CanActivate || d.Reason == nil || *d.Reason != reason || d.Status != "none" || d.Page != nil {
		t.Fatalf("data = %+v", d)
	}
}

func TestPageActivateConflictAndDeactivate(t *testing.T) {
	api := &fakePageAPI{err: domain.ErrPageNotAllowed}
	engine := newPageEngine(handler.NewPageTenantHandler(api), false)
	if w := do(engine, http.MethodPut, "/api/v1/app/social/page", "", "v1"); w.Code != http.StatusConflict {
		t.Fatalf("PUT = %d, want 409 (%s)", w.Code, w.Body.String())
	}
	api.err = nil
	if w := do(engine, http.MethodPut, "/api/v1/app/social/page", "", "v1"); w.Code != http.StatusOK {
		t.Fatalf("PUT ok = %d", w.Code)
	}
	if w := do(engine, http.MethodDelete, "/api/v1/app/social/page", "", "v1"); w.Code != http.StatusNoContent {
		t.Fatalf("DELETE = %d", w.Code)
	}
}
