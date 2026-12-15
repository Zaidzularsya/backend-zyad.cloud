package handler_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"zyad.cloud/internal/modules/social/domain"
	"zyad.cloud/internal/modules/social/handler"
)

type fakePostEditAdmin struct {
	calls   []string
	minutes int
	actor   string
	setErr  error
}

func (f *fakePostEditAdmin) Get(context.Context) (domain.PlatformSettings, error) {
	f.calls = append(f.calls, "get")
	return domain.PlatformSettings{PostEditWindowMinutes: f.minutes}, nil
}

func (f *fakePostEditAdmin) SetEditWindow(_ context.Context, minutes int, actorID string) (domain.PlatformSettings, error) {
	f.calls = append(f.calls, "set")
	if f.setErr != nil {
		return domain.PlatformSettings{}, f.setErr
	}
	f.minutes, f.actor = minutes, actorID
	at := time.Date(2026, 12, 5, 4, 0, 0, 0, time.UTC)
	return domain.PlatformSettings{PostEditWindowMinutes: minutes, UpdatedBy: &actorID, UpdatedAt: &at}, nil
}

func (f *fakePostEditAdmin) Revisions(_ context.Context, postID string) ([]domain.PostRevision, error) {
	f.calls = append(f.calls, "revisions:"+postID)
	return []domain.PostRevision{{Revision: 1, Body: "lama", MediaIDs: []string{"m1"},
		CreatedAt: time.Date(2026, 12, 5, 3, 0, 0, 0, time.UTC)}}, nil
}

func postEditEngine(admin *fakePostEditAdmin, perms map[string]bool) *gin.Engine {
	h := handler.NewModerationHandler(&fakeModerationAPI{}).WithPostEdits(admin)
	return newModerationEngine(h, gate{allow: perms})
}

var modPerm = map[string]bool{"platform.social.moderate": true}

func TestPostEditAdminRoutesNeedModeratePermission(t *testing.T) {
	admin := &fakePostEditAdmin{}
	engine := postEditEngine(admin, map[string]bool{"social.moderate": true})
	for _, r := range []struct{ method, path, body string }{
		{http.MethodGet, modBase + "/settings", ""},
		{http.MethodPut, modBase + "/settings", `{"post_edit_window_minutes":5}`},
		{http.MethodGet, modBase + "/posts/" + hTarget + "/revisions", ""},
	} {
		if w := do(engine, r.method, r.path, r.body, "v1"); w.Code != http.StatusForbidden {
			t.Fatalf("%s %s = %d", r.method, r.path, w.Code)
		}
	}
	if len(admin.calls) != 0 {
		t.Fatalf("reached: %v", admin.calls)
	}
}

func TestPostEditAdminSettings(t *testing.T) {
	admin := &fakePostEditAdmin{minutes: 0}
	engine := postEditEngine(admin, modPerm)
	w := do(engine, http.MethodGet, modBase+"/settings", "", "v1")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"post_edit_window_minutes":0`) {
		t.Fatalf("get = %d %s", w.Code, w.Body.String())
	}
	w = do(engine, http.MethodPut, modBase+"/settings", `{"post_edit_window_minutes":15}`, "v1")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"post_edit_window_minutes":15`) || admin.actor != hUser {
		t.Fatalf("put = %d %s actor %q", w.Code, w.Body.String(), admin.actor)
	}
	if w := do(engine, http.MethodPut, modBase+"/settings", `{}`, "v1"); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("missing field = %d", w.Code)
	}
	admin.setErr = domain.ErrPlatformSettingInvalid
	if w := do(engine, http.MethodPut, modBase+"/settings", `{"post_edit_window_minutes":-1}`, "v1"); w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "SETTING_INVALID") {
		t.Fatalf("invalid = %d %s", w.Code, w.Body.String())
	}
}

func TestPostEditAdminRevisions(t *testing.T) {
	admin := &fakePostEditAdmin{}
	engine := postEditEngine(admin, modPerm)
	w := do(engine, http.MethodGet, modBase+"/posts/"+hTarget+"/revisions", "", "v1")
	if w.Code != http.StatusOK {
		t.Fatalf("code = %d %s", w.Code, w.Body.String())
	}
	var resp struct {
		Data []map[string]any `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Data) != 1 || resp.Data[0]["body"] != "lama" || resp.Data[0]["revision"] != float64(1) {
		t.Fatalf("data = %v", resp.Data)
	}
	if w := do(engine, http.MethodGet, modBase+"/posts/nope/revisions", "", "v1"); w.Code != http.StatusNotFound {
		t.Fatalf("non-uuid = %d", w.Code)
	}
}

func TestPostEditAdminRoutesAbsentWithoutWiring(t *testing.T) {
	engine := newModerationEngine(handler.NewModerationHandler(&fakeModerationAPI{}), gate{allow: modPerm})
	if w := do(engine, http.MethodGet, modBase+"/settings", "", "v1"); w.Code != http.StatusNotFound {
		t.Fatalf("settings without wiring = %d", w.Code)
	}
}
