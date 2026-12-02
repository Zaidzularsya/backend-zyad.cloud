package handler_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	coreerrors "zyad.cloud/internal/core/errors"
	"zyad.cloud/internal/core/middleware"
	"zyad.cloud/internal/modules/social"
	"zyad.cloud/internal/modules/social/domain"
	"zyad.cloud/internal/modules/social/handler"
	"zyad.cloud/internal/modules/social/service"
)

type fakeModerationAPI struct {
	calls   []string
	reason  string
	until   *time.Time
	err     error
	status  string
	filter  [3]string
	limit   int
	content string
}

func (f *fakeModerationAPI) rec(name, reason string) error {
	f.calls, f.reason = append(f.calls, name), reason
	return f.err
}
func (f *fakeModerationAPI) Queue(_ context.Context, status, typ, cursor string, limit int) (service.QueuePage, error) {
	f.calls, f.filter, f.limit = append(f.calls, "queue"), [3]string{status, typ, cursor}, limit
	next := ""
	if f.status == "more" {
		next = "cur"
	}
	return service.QueuePage{Items: []domain.QueueItem{{TargetType: "post", TargetID: hTarget, ReportCount: 3,
		Reasons: map[string]int{"spam": 3}, LatestReportAt: time.Date(2026, 12, 3, 1, 0, 0, 0, time.UTC),
		Target: domain.TargetSummary{Excerpt: "x", ModerationState: "hidden_pending_review", PhotoCount: 1}}}, NextCursor: next}, f.err
}
func (f *fakeModerationAPI) Target(_ context.Context, typ, id string) (domain.TargetDetail, error) {
	f.calls = append(f.calls, "target:"+typ+":"+id)
	return domain.TargetDetail{TargetType: typ, TargetID: id, Body: "teks lengkap"}, f.err
}
func (f *fakeModerationAPI) Summary(context.Context) (domain.ModerationSummary, error) {
	f.calls = append(f.calls, "summary")
	return domain.ModerationSummary{OpenReports: 2, HiddenPendingReview: 1}, f.err
}
func (f *fakeModerationAPI) RestorePost(_ context.Context, _, _, r string) error {
	return f.rec("restore", r)
}
func (f *fakeModerationAPI) RemovePost(_ context.Context, _, _, r string) error {
	return f.rec("remove", r)
}
func (f *fakeModerationAPI) RemoveComment(_ context.Context, _, _, r string) error {
	return f.rec("rmcomment", r)
}
func (f *fakeModerationAPI) RestoreComment(_ context.Context, _, _, r string) error {
	return f.rec("rscomment", r)
}
func (f *fakeModerationAPI) Suspend(_ context.Context, _, _, r string, until *time.Time) error {
	f.until = until
	return f.rec("suspend", r)
}
func (f *fakeModerationAPI) Unsuspend(_ context.Context, _, _, r string) error {
	return f.rec("unsuspend", r)
}
func (f *fakeModerationAPI) DismissReport(_ context.Context, _, _, r string) error {
	return f.rec("dismiss", r)
}
func (f *fakeModerationAPI) MediaContent(_ context.Context, id, variant string) (io.ReadCloser, string, error) {
	f.calls = append(f.calls, "media:"+id+":"+variant)
	if f.err != nil {
		return nil, "", f.err
	}
	return io.NopCloser(strings.NewReader(f.content)), "image/webp", nil
}

// gate allows only the permissions it holds; it models the global (organization_id IS NULL) check.
type gate struct{ allow map[string]bool }

func (g gate) Can(_ context.Context, _ string, perms []string) error {
	for _, p := range perms {
		if !g.allow[p] {
			return coreerrors.New("FORBIDDEN", "insufficient permissions", http.StatusForbidden)
		}
	}
	return nil
}

func newModerationEngine(h *handler.ModerationHandler, checker gate) *gin.Engine {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	api := engine.Group("/api/v1")
	protected := api.Group("")
	protected.Use(middleware.Authenticate(tokenAuth{}))
	social.RegisterRoutes(api, protected, social.Handlers{Moderation: h})
	if h != nil {
		h.RegisterRoutes(protected, checker)
	}
	return engine
}

const modBase = "/api/v1/social/moderation"

var moderationRoutes = []struct{ method, path, body string }{
	{http.MethodGet, modBase + "/reports", ""},
	{http.MethodGet, modBase + "/summary", ""},
	{http.MethodGet, modBase + "/targets/post/" + hTarget, ""},
	{http.MethodGet, modBase + "/media/" + hTarget + "/content?variant=thumb", ""},
	{http.MethodPost, modBase + "/posts/" + hTarget + "/restore", `{"reason":"ok"}`},
	{http.MethodPost, modBase + "/posts/" + hTarget + "/remove", `{"reason":"ok"}`},
	{http.MethodPost, modBase + "/comments/" + hTarget + "/remove", `{"reason":"ok"}`},
	{http.MethodPost, modBase + "/comments/" + hTarget + "/restore", `{"reason":"ok"}`},
	{http.MethodPost, modBase + "/users/" + hTarget + "/suspend", `{"reason":"ok"}`},
	{http.MethodPost, modBase + "/users/" + hTarget + "/unsuspend", `{"reason":"ok"}`},
	{http.MethodPost, modBase + "/reports/" + hTarget + "/dismiss", `{"reason":"ok"}`},
}

func TestModerationRoutesAbsentWhenFlagOff(t *testing.T) {
	for _, r := range moderationRoutes {
		if w := do(newModerationEngine(nil, gate{}), r.method, r.path, r.body, "v1"); w.Code != http.StatusNotFound {
			t.Fatalf("%s %s = %d, want 404", r.method, r.path, w.Code)
		}
	}
}

func TestModerationGateDeniesWithoutGlobalPermission(t *testing.T) {
	api := &fakeModerationAPI{}
	engine := newModerationEngine(handler.NewModerationHandler(api), gate{allow: map[string]bool{"social.moderate": true, "platform.social.purge": true}})
	for _, r := range moderationRoutes {
		if w := do(engine, r.method, r.path, r.body, "v1"); w.Code != http.StatusForbidden {
			t.Fatalf("%s %s = %d, want 403", r.method, r.path, w.Code)
		}
	}
	if len(api.calls) != 0 {
		t.Fatalf("service reached without permission: %v", api.calls)
	}
}

func TestModerationGateAllowsSuperAdmin(t *testing.T) {
	api := &fakeModerationAPI{content: "bytes"}
	engine := newModerationEngine(handler.NewModerationHandler(api), gate{allow: map[string]bool{"platform.social.moderate": true}})
	for _, r := range moderationRoutes {
		if w := do(engine, r.method, r.path, r.body, "v1"); w.Code != http.StatusOK && w.Code != http.StatusNoContent {
			t.Fatalf("%s %s = %d %s", r.method, r.path, w.Code, w.Body.String())
		}
	}
	if len(api.calls) != len(moderationRoutes) {
		t.Fatalf("calls = %v", api.calls)
	}
}

func TestModerationRoutesRequireAuthentication(t *testing.T) {
	engine := newModerationEngine(handler.NewModerationHandler(&fakeModerationAPI{}), gate{allow: map[string]bool{"platform.social.moderate": true}})
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, httptest.NewRequest(http.MethodGet, modBase+"/summary", nil))
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("no token = %d", w.Code)
	}
}

func TestModerationActionsNeedReason(t *testing.T) {
	api := &fakeModerationAPI{err: domain.ErrModerationInvalid}
	engine := newModerationEngine(handler.NewModerationHandler(api), gate{allow: map[string]bool{"platform.social.moderate": true}})
	w := do(engine, http.MethodPost, modBase+"/posts/"+hTarget+"/remove", `{"reason":""}`, "v1")
	if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "MODERATION_INVALID") {
		t.Fatalf("empty reason = %d %s", w.Code, w.Body.String())
	}
	if w := do(engine, http.MethodPost, modBase+"/posts/"+hTarget+"/remove", `not json`, "v1"); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("bad body = %d", w.Code)
	}
}

func TestModerationErrorMapping(t *testing.T) {
	for _, tc := range []struct {
		err  error
		code int
		body string
	}{
		{domain.ErrPostDeletedByAuthor, http.StatusConflict, "POST_DELETED_BY_AUTHOR"},
		{domain.ErrModerationStateConflict, http.StatusConflict, "MODERATION_STATE_CONFLICT"},
		{domain.ErrPostNotFound, http.StatusNotFound, "POST_NOT_FOUND"},
		{domain.ErrReportNotFound, http.StatusNotFound, "REPORT_NOT_FOUND"},
		{domain.ErrMediaNotFound, http.StatusNotFound, "MEDIA_NOT_FOUND"},
		{domain.ErrCursorInvalid, http.StatusUnprocessableEntity, "CURSOR_INVALID"},
	} {
		api := &fakeModerationAPI{err: tc.err}
		engine := newModerationEngine(handler.NewModerationHandler(api), gate{allow: map[string]bool{"platform.social.moderate": true}})
		w := do(engine, http.MethodPost, modBase+"/posts/"+hTarget+"/restore", `{"reason":"ok"}`, "v1")
		if w.Code != tc.code || !strings.Contains(w.Body.String(), tc.body) {
			t.Fatalf("%v -> %d %s", tc.err, w.Code, w.Body.String())
		}
	}
}

func TestModerationQueueResponseAndParams(t *testing.T) {
	api := &fakeModerationAPI{status: "more"}
	engine := newModerationEngine(handler.NewModerationHandler(api), gate{allow: map[string]bool{"platform.social.moderate": true}})
	w := do(engine, http.MethodGet, modBase+"/reports?status=resolved&target_type=post&cursor=abc&limit=7", "", "v1")
	if w.Code != http.StatusOK || api.filter != [3]string{"resolved", "post", "abc"} || api.limit != 7 {
		t.Fatalf("queue = %d filter=%v limit=%d", w.Code, api.filter, api.limit)
	}
	for _, want := range []string{`"next_cursor":"cur"`, `"report_count":3`, `"reasons":{"spam":3}`, `"photo_count":1`, `"latest_report_at":"2026-12-03T01:00:00Z"`} {
		if !strings.Contains(w.Body.String(), want) {
			t.Fatalf("body missing %s: %s", want, w.Body.String())
		}
	}
	if w := do(engine, http.MethodGet, modBase+"/reports?limit=abc", "", "v1"); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("bad limit = %d", w.Code)
	}
}

func TestModerationSuspendPassesUntil(t *testing.T) {
	api := &fakeModerationAPI{}
	engine := newModerationEngine(handler.NewModerationHandler(api), gate{allow: map[string]bool{"platform.social.moderate": true}})
	w := do(engine, http.MethodPost, modBase+"/users/"+hTarget+"/suspend", `{"reason":"spam","until":"2026-12-10T00:00:00Z"}`, "v1")
	if w.Code != http.StatusNoContent || api.until == nil || !api.until.Equal(time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)) || api.reason != "spam" {
		t.Fatalf("suspend = %d until=%v reason=%q", w.Code, api.until, api.reason)
	}
}

func TestModerationMediaContentStreamsPrivately(t *testing.T) {
	api := &fakeModerationAPI{content: "RIFFdata"}
	engine := newModerationEngine(handler.NewModerationHandler(api), gate{allow: map[string]bool{"platform.social.moderate": true}})
	w := do(engine, http.MethodGet, modBase+"/media/"+hTarget+"/content?variant=thumb", "", "v1")
	if w.Code != http.StatusOK || w.Body.String() != "RIFFdata" || w.Header().Get("Content-Type") != "image/webp" ||
		w.Header().Get("Cache-Control") != "private, no-store" || api.calls[0] != "media:"+hTarget+":thumb" {
		t.Fatalf("media = %d %q headers=%v calls=%v", w.Code, w.Body.String(), w.Header(), api.calls)
	}
}
