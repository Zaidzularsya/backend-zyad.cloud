package handler_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"zyad.cloud/internal/modules/social/domain"
	"zyad.cloud/internal/modules/social/handler"
	"zyad.cloud/internal/modules/social/service"
)

func (f *fakeFeedAPI) Edit(_ context.Context, userID, postID, body string, mediaIDs []string) (service.PostDTO, error) {
	f.calls = append(f.calls, "edit")
	f.gotBody, f.gotMedia = body, mediaIDs
	if f.editErr != nil {
		return service.PostDTO{}, f.editErr
	}
	p := samplePost()
	edited := time.Date(2026, 12, 5, 4, 0, 0, 0, time.UTC)
	p.Body, p.EditedAt = body, &edited
	return p, nil
}

func TestEditPostReturnsEditedPost(t *testing.T) {
	api := &fakeFeedAPI{}
	engine := newFeedEngine(handler.NewFeedHandler(api, nil, nil))
	w := do(engine, http.MethodPatch, "/api/v1/social/posts/"+hPost, `{"body":"baru","media_ids":["m1","m2"]}`, "v1")
	if w.Code != http.StatusOK {
		t.Fatalf("code = %d %s", w.Code, w.Body.String())
	}
	var resp struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Data["body"] != "baru" || resp.Data["edited_at"] != "2026-12-05T04:00:00Z" {
		t.Fatalf("data = %v", resp.Data)
	}
	if api.gotBody != "baru" || strings.Join(api.gotMedia, ",") != "m1,m2" {
		t.Fatalf("service got %q %v", api.gotBody, api.gotMedia)
	}
}

func TestEditPostRequiresBodyAndMediaIDs(t *testing.T) {
	api := &fakeFeedAPI{}
	engine := newFeedEngine(handler.NewFeedHandler(api, nil, nil))
	for _, body := range []string{`{"body":"x"}`, `{"media_ids":[]}`, `not json`} {
		w := do(engine, http.MethodPatch, "/api/v1/social/posts/"+hPost, body, "v1")
		if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "VALIDATION_ERROR") {
			t.Fatalf("%s = %d %s", body, w.Code, w.Body.String())
		}
	}
	// Empty media list with text is a valid edit (drops every photo).
	if w := do(engine, http.MethodPatch, "/api/v1/social/posts/"+hPost, `{"body":"x","media_ids":[]}`, "v1"); w.Code != http.StatusOK {
		t.Fatalf("empty media = %d %s", w.Code, w.Body.String())
	}
}

func TestEditPostGuards(t *testing.T) {
	api := &fakeFeedAPI{}
	engine := newFeedEngine(handler.NewFeedHandler(api, nil, nil))
	if w := do(engine, http.MethodPatch, "/api/v1/social/posts/"+hPost, `{"body":"x","media_ids":[]}`, "u1"); w.Code != http.StatusForbidden {
		t.Fatalf("unverified = %d", w.Code)
	}
	if w := do(engine, http.MethodPatch, "/api/v1/social/posts/nope", `{"body":"x","media_ids":[]}`, "v1"); w.Code != http.StatusNotFound {
		t.Fatalf("non-uuid = %d", w.Code)
	}
	if len(api.calls) != 0 {
		t.Fatalf("service reached: %v", api.calls)
	}
}

func TestEditPostErrorMapping(t *testing.T) {
	cases := []struct {
		err  error
		code int
		want string
	}{
		{domain.ErrPostNotEditable, http.StatusConflict, "POST_NOT_EDITABLE"},
		{domain.ErrEditWindowExpired, http.StatusConflict, "EDIT_WINDOW_EXPIRED"},
		{domain.ErrPostNotFound, http.StatusNotFound, "POST_NOT_FOUND"},
		{domain.ErrMediaInvalid, http.StatusUnprocessableEntity, "MEDIA_INVALID"},
	}
	for _, c := range cases {
		api := &fakeFeedAPI{editErr: c.err}
		engine := newFeedEngine(handler.NewFeedHandler(api, nil, nil))
		w := do(engine, http.MethodPatch, "/api/v1/social/posts/"+hPost, `{"body":"x","media_ids":[]}`, "v1")
		if w.Code != c.code || !strings.Contains(w.Body.String(), c.want) {
			t.Fatalf("%v = %d %s", c.err, w.Code, w.Body.String())
		}
	}
}
