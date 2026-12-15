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
	quota   *int64
	qargs   [2]string
	before  *time.Time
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
func (f *fakeModerationAPI) Storage(context.Context) (domain.StorageUsage, error) {
	f.calls = append(f.calls, "storage")
	pct := 85.0
	return domain.StorageUsage{ActiveBytes: 700, QuarantineBytes: 150, TotalBytes: 850, CapBytes: 1000, Percent: &pct}, f.err
}
func (f *fakeModerationAPI) UserQuota(_ context.Context, id string) (domain.UserQuota, error) {
	f.calls = append(f.calls, "quota:get:"+id)
	return domain.UserQuota{DefaultBytes: 1000, UsedBytes: 5}, f.err
}
func (f *fakeModerationAPI) SetUserQuota(_ context.Context, _, id, reason string, quota *int64) error {
	f.quota = quota
	return f.rec("quota:set:"+id, reason)
}
func (f *fakeModerationAPI) Quarantine(_ context.Context, userID string, before *time.Time, cursor string, limit int) (service.QuarantinePage, error) {
	f.calls, f.qargs, f.before, f.limit = append(f.calls, "quarantine"), [2]string{userID, cursor}, before, limit
	return service.QuarantinePage{Items: []domain.QuarantineItem{{PostID: hTarget, DeletedBy: "author", FileCount: 2, TotalBytes: 99, State: "quarantined",
		DeletedAt: time.Date(2026, 12, 3, 1, 0, 0, 0, time.UTC)}}, NextCursor: "nx"}, f.err
}
func (f *fakeModerationAPI) PurgePost(_ context.Context, _, id, reason string) (domain.PurgeResult, error) {
	return domain.PurgeResult{Requested: 2, Skipped: 1}, f.rec("purge:"+id, reason)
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
	{http.MethodGet, modBase + "/storage", ""},
	{http.MethodGet, modBase + "/quarantine", ""},
	{http.MethodGet, modBase + "/users/" + hTarget + "/quota", ""},
	{http.MethodPut, modBase + "/users/" + hTarget + "/quota", `{"quota_bytes":null,"reason":"ok"}`},
}

// purgeRoute is separate: it additionally needs platform.social.purge.
var purgeRoute = struct{ method, path, body string }{http.MethodDelete, modBase + "/quarantine/posts/" + hTarget, `{"reason":"ok"}`}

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

const purgePerm = "platform.social.purge"

func TestQuarantinePurgeNeedsPurgePermission(t *testing.T) {
	api := &fakeModerationAPI{}
	path := modBase + "/quarantine/posts/" + hTarget
	// A moderator without platform.social.purge is 403 and the service is never reached.
	engine := newModerationEngine(handler.NewModerationHandler(api), gate{allow: map[string]bool{"platform.social.moderate": true}})
	if w := do(engine, http.MethodDelete, path, `{"reason":"bersih"}`, "v1"); w.Code != http.StatusForbidden {
		t.Fatalf("without purge = %d, want 403", w.Code)
	}
	if len(api.calls) != 0 {
		t.Fatalf("service reached: %v", api.calls)
	}
	engine = newModerationEngine(handler.NewModerationHandler(api), gate{allow: map[string]bool{"platform.social.moderate": true, purgePerm: true}})
	w := do(engine, http.MethodDelete, path, `{"reason":"bersih"}`, "v1")
	if w.Code != http.StatusAccepted || api.reason != "bersih" || api.calls[0] != "purge:"+hTarget {
		t.Fatalf("with purge = %d %s calls=%v", w.Code, w.Body.String(), api.calls)
	}
	for _, want := range []string{`"requested":2`, `"skipped":1`} {
		if !strings.Contains(w.Body.String(), want) {
			t.Fatalf("body missing %s: %s", want, w.Body.String())
		}
	}
	// Having only the purge permission is not enough: the moderate gate still applies.
	engine = newModerationEngine(handler.NewModerationHandler(&fakeModerationAPI{}), gate{allow: map[string]bool{purgePerm: true}})
	if w := do(engine, http.MethodDelete, path, `{"reason":"bersih"}`, "v1"); w.Code != http.StatusForbidden {
		t.Fatalf("purge only = %d, want 403", w.Code)
	}
}

func TestQuarantinePurgeNotReadyIs409(t *testing.T) {
	api := &fakeModerationAPI{err: domain.ErrQuarantineNotReady}
	engine := newModerationEngine(handler.NewModerationHandler(api), gate{allow: map[string]bool{"platform.social.moderate": true, purgePerm: true}})
	w := do(engine, http.MethodDelete, modBase+"/quarantine/posts/"+hTarget, `{"reason":"x"}`, "v1")
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "QUARANTINE_NOT_READY") {
		t.Fatalf("not ready = %d %s", w.Code, w.Body.String())
	}
}

func TestStorageAndQuotaEndpoints(t *testing.T) {
	api := &fakeModerationAPI{}
	engine := newModerationEngine(handler.NewModerationHandler(api), gate{allow: map[string]bool{"platform.social.moderate": true}})
	w := do(engine, http.MethodGet, modBase+"/storage", "", "v1")
	for _, want := range []string{`"active_bytes":700`, `"quarantine_bytes":150`, `"total_bytes":850`, `"cap_bytes":1000`, `"percent":85`} {
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), want) {
			t.Fatalf("storage = %d, missing %s: %s", w.Code, want, w.Body.String())
		}
	}
	w = do(engine, http.MethodGet, modBase+"/users/"+hTarget+"/quota", "", "v1")
	for _, want := range []string{`"quota_bytes":null`, `"default_bytes":1000`, `"used_bytes":5`} {
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), want) {
			t.Fatalf("get quota = %d, missing %s: %s", w.Code, want, w.Body.String())
		}
	}
	if w := do(engine, http.MethodPut, modBase+"/users/"+hTarget+"/quota", `{"quota_bytes":2048,"reason":"naik"}`, "v1"); w.Code != http.StatusNoContent ||
		api.quota == nil || *api.quota != 2048 || api.reason != "naik" {
		t.Fatalf("set quota = %d quota=%v reason=%q", w.Code, api.quota, api.reason)
	}
	if w := do(engine, http.MethodPut, modBase+"/users/"+hTarget+"/quota", `{"quota_bytes":null,"reason":"reset"}`, "v1"); w.Code != http.StatusNoContent || api.quota != nil {
		t.Fatalf("reset quota = %d quota=%v", w.Code, api.quota)
	}
	api.err = domain.ErrQuotaInvalid
	if w := do(engine, http.MethodPut, modBase+"/users/"+hTarget+"/quota", `{"quota_bytes":-1,"reason":"x"}`, "v1"); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("invalid quota = %d, want 422", w.Code)
	}
}

func TestQuarantineListEndpoint(t *testing.T) {
	api := &fakeModerationAPI{}
	engine := newModerationEngine(handler.NewModerationHandler(api), gate{allow: map[string]bool{"platform.social.moderate": true}})
	w := do(engine, http.MethodGet, modBase+"/quarantine?user_id="+hTarget+"&cursor=abc&limit=5&before=2026-12-03T00:00:00Z", "", "v1")
	if w.Code != http.StatusOK || api.qargs != [2]string{hTarget, "abc"} || api.limit != 5 || api.before == nil {
		t.Fatalf("list = %d args=%v limit=%d before=%v", w.Code, api.qargs, api.limit, api.before)
	}
	for _, want := range []string{`"post_id":"` + hTarget + `"`, `"deleted_by":"author"`, `"file_count":2`, `"total_bytes":99`, `"state":"quarantined"`, `"next_cursor":"nx"`, `"deleted_at":"2026-12-03T01:00:00Z"`} {
		if !strings.Contains(w.Body.String(), want) {
			t.Fatalf("body missing %s: %s", want, w.Body.String())
		}
	}
	if w := do(engine, http.MethodGet, modBase+"/quarantine?before=kemarin", "", "v1"); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("bad before = %d", w.Code)
	}
}
