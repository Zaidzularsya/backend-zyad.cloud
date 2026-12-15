package handler_test

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"zyad.cloud/internal/core/middleware"
	coretenant "zyad.cloud/internal/core/tenant"
	"zyad.cloud/internal/modules/social/domain"
	"zyad.cloud/internal/modules/social/handler"
)

type fakePageCommentAPI struct {
	org, actor, comment, reason string
	calls                       int
	err                         error
}

func (f *fakePageCommentAPI) RemovePageComment(_ context.Context, org, actor, comment, reason string) error {
	f.calls++
	f.org, f.actor, f.comment, f.reason = org, actor, comment, reason
	return f.err
}

func newPageCommentEngine(api *fakePageCommentAPI, checker selectiveChecker) *gin.Engine {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	protected := engine.Group("/api/v1")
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
	handler.NewPageCommentHandler(api).RegisterRoutes(group, checker)
	return engine
}

const pageCommentPath = "/api/v1/app/social/page/comments/" + hTarget

func TestPageCommentRemovalUsesTenantOrganization(t *testing.T) {
	api := &fakePageCommentAPI{}
	engine := newPageCommentEngine(api, selectiveChecker{})
	w := do(engine, http.MethodDelete, pageCommentPath, `{"reason":"kasar"}`, "v1")
	if w.Code != http.StatusNoContent || api.org != "org-1" || api.actor != hUser || api.comment != hTarget || api.reason != "kasar" {
		t.Fatalf("delete = %d %+v", w.Code, api)
	}
}

func TestPageCommentRemovalNeedsModeratePermissionAndVerifiedEmail(t *testing.T) {
	api := &fakePageCommentAPI{}
	deny := newPageCommentEngine(api, selectiveChecker{deny: map[string]bool{"social.moderate": true}})
	if w := do(deny, http.MethodDelete, pageCommentPath, `{"reason":"x"}`, "v1"); w.Code != http.StatusForbidden {
		t.Fatalf("no permission = %d", w.Code)
	}
	if w := do(newPageCommentEngine(api, selectiveChecker{}), http.MethodDelete, pageCommentPath, `{"reason":"x"}`, "u1"); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "EMAIL_NOT_VERIFIED") {
		t.Fatalf("unverified = %d %s", w.Code, w.Body.String())
	}
	if api.calls != 0 {
		t.Fatal("service reached")
	}
}

func TestPageCommentRemovalErrors(t *testing.T) {
	for _, tc := range []struct {
		err  error
		code int
		body string
	}{
		{domain.ErrCommentNotFound, http.StatusNotFound, "COMMENT_NOT_FOUND"},
		{domain.ErrModerationInvalid, http.StatusUnprocessableEntity, "MODERATION_INVALID"},
	} {
		engine := newPageCommentEngine(&fakePageCommentAPI{err: tc.err}, selectiveChecker{})
		w := do(engine, http.MethodDelete, pageCommentPath, `{"reason":"x"}`, "v1")
		if w.Code != tc.code || !strings.Contains(w.Body.String(), tc.body) {
			t.Fatalf("%v -> %d %s", tc.err, w.Code, w.Body.String())
		}
	}
}
