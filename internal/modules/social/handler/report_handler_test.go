package handler_test

import (
	"context"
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

type fakeReportAPI struct {
	in      domain.ReportInput
	by      string
	created bool
	err     error
	calls   int
}

func (f *fakeReportAPI) Report(_ context.Context, by string, in domain.ReportInput) (service.ReportDTO, bool, error) {
	f.calls++
	f.by, f.in = by, in
	return service.ReportDTO{ID: "r1", TargetType: in.TargetType, TargetID: in.TargetID, Reason: in.Reason, CreatedAt: time.Date(2026, 12, 3, 1, 0, 0, 0, time.UTC)}, f.created, f.err
}

func newReportEngine(h *handler.ReportHandler) *gin.Engine {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	api := engine.Group("/api/v1")
	protected := api.Group("")
	protected.Use(middleware.Authenticate(tokenAuth{}))
	social.RegisterRoutes(api, protected, social.Handlers{Report: h})
	return engine
}

const reportsPath = "/api/v1/social/reports"

var reportBody = `{"target_type":"post","target_id":"` + hTarget + `","reason":"spam","note":"iklan"}`

func TestReportRouteAbsentWhenFlagOff(t *testing.T) {
	if w := do(newReportEngine(nil), http.MethodPost, reportsPath, reportBody, "v1"); w.Code != http.StatusNotFound {
		t.Fatalf("flag off = %d, want 404", w.Code)
	}
}

func TestReportCreatedVersusExisting(t *testing.T) {
	api := &fakeReportAPI{created: true}
	engine := newReportEngine(handler.NewReportHandler(api, nil, nil))
	w := do(engine, http.MethodPost, reportsPath, reportBody, "v1")
	if w.Code != http.StatusCreated || !strings.Contains(w.Body.String(), `"id":"r1"`) {
		t.Fatalf("created = %d %s", w.Code, w.Body.String())
	}
	if api.by != hUser || api.in.TargetType != "post" || api.in.TargetID != hTarget || api.in.Reason != "spam" || api.in.Note == nil || *api.in.Note != "iklan" {
		t.Fatalf("service input = %q %+v", api.by, api.in)
	}
	api.created = false
	if w := do(engine, http.MethodPost, reportsPath, reportBody, "v1"); w.Code != http.StatusOK {
		t.Fatalf("existing = %d %s", w.Code, w.Body.String())
	}
}

func TestReportRequiresVerifiedEmail(t *testing.T) {
	api := &fakeReportAPI{}
	w := do(newReportEngine(handler.NewReportHandler(api, nil, nil)), http.MethodPost, reportsPath, reportBody, "u1")
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "EMAIL_NOT_VERIFIED") || api.calls != 0 {
		t.Fatalf("unverified = %d %s calls=%d", w.Code, w.Body.String(), api.calls)
	}
}

func TestReportErrorMapping(t *testing.T) {
	for _, tc := range []struct {
		err  error
		code int
		body string
	}{
		{domain.ErrReportSelf, http.StatusUnprocessableEntity, "REPORT_SELF"},
		{domain.ErrReportInvalid, http.StatusUnprocessableEntity, "REPORT_INVALID"},
		{domain.ErrPostNotFound, http.StatusNotFound, "POST_NOT_FOUND"},
		{domain.ErrCommentNotFound, http.StatusNotFound, "COMMENT_NOT_FOUND"},
		{domain.ErrSocialUserNotFound, http.StatusNotFound, "USER_NOT_FOUND"},
		{domain.ErrSocialSuspended, http.StatusForbidden, "SOCIAL_SUSPENDED"},
	} {
		engine := newReportEngine(handler.NewReportHandler(&fakeReportAPI{err: tc.err}, nil, nil))
		w := do(engine, http.MethodPost, reportsPath, reportBody, "v1")
		if w.Code != tc.code || !strings.Contains(w.Body.String(), tc.body) {
			t.Fatalf("%v -> %d %s", tc.err, w.Code, w.Body.String())
		}
	}
}

func TestReportRateLimit(t *testing.T) {
	for _, tc := range []struct {
		name  string
		age   time.Duration
		limit int
	}{{"old", 48 * time.Hour, 20}, {"new", time.Hour, 10}} {
		counter := &fakeCounter{counts: map[string]int64{}}
		engine := newReportEngine(handler.NewReportHandler(&fakeReportAPI{created: true}, counter, fakeAges{created: time.Now().Add(-tc.age)}))
		for i := 0; i < tc.limit; i++ {
			if w := do(engine, http.MethodPost, reportsPath, reportBody, "v1"); w.Code != http.StatusCreated {
				t.Fatalf("%s: request %d = %d", tc.name, i+1, w.Code)
			}
		}
		if w := do(engine, http.MethodPost, reportsPath, reportBody, "v1"); w.Code != http.StatusTooManyRequests {
			t.Fatalf("%s: over limit = %d", tc.name, w.Code)
		}
		var userKey, ipKey bool
		for k := range counter.counts {
			userKey = userKey || strings.HasPrefix(k, "rl:social:report:user:"+hUser+":")
			ipKey = ipKey || strings.HasPrefix(k, "rl:social:report:ip:")
		}
		if !userKey || !ipKey {
			t.Fatalf("%s: counter keys = %v", tc.name, counter.counts)
		}
	}
}
