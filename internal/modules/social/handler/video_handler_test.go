package handler_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"zyad.cloud/internal/modules/social/handler"
	"zyad.cloud/internal/modules/social/service"
)

func (f *fakeFeedAPI) Reels(_ context.Context, _, cursor string, _ int) (service.FeedPage, error) {
	f.calls = append(f.calls, "reels:"+cursor)
	p := samplePost()
	p.Photos = []service.PhotoDTO{}
	p.Video = &service.VideoDTO{ID: "v1", Width: 720, Height: 1280, DurationMS: 20000,
		URL: "https://m.test/v.mp4", PosterURL: "https://m.test/v_poster.jpg"}
	return service.FeedPage{Items: []service.PostDTO{p}, NextCursor: "next"}, nil
}

func TestReelsRouteReturnsVideoPosts(t *testing.T) {
	api := &fakeFeedAPI{}
	engine := newFeedEngine(handler.NewFeedHandler(api, nil, nil))
	w := do(engine, http.MethodGet, "/api/v1/social/reels?cursor=c1", "", "u1")
	if w.Code != http.StatusOK {
		t.Fatalf("reels = %d %s", w.Code, w.Body.String())
	}
	if len(api.calls) != 1 || api.calls[0] != "reels:c1" {
		t.Fatalf("calls = %v", api.calls)
	}
	var env struct {
		Data struct {
			Items []struct {
				Photos []any `json:"photos"`
				Video  *struct {
					ID         string `json:"id"`
					Width      int    `json:"width"`
					Height     int    `json:"height"`
					DurationMS int    `json:"duration_ms"`
					URL        string `json:"url"`
					PosterURL  string `json:"poster_url"`
				} `json:"video"`
			} `json:"items"`
			NextCursor *string `json:"next_cursor"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	if len(env.Data.Items) != 1 || env.Data.NextCursor == nil || *env.Data.NextCursor != "next" {
		t.Fatalf("body = %s", w.Body.String())
	}
	item := env.Data.Items[0]
	if item.Photos == nil || len(item.Photos) != 0 || item.Video == nil {
		t.Fatalf("item = %s", w.Body.String())
	}
	v := *item.Video
	if v.ID != "v1" || v.Width != 720 || v.Height != 1280 || v.DurationMS != 20000 ||
		v.URL != "https://m.test/v.mp4" || v.PosterURL != "https://m.test/v_poster.jpg" {
		t.Fatalf("video = %+v", v)
	}
}

func TestPhotoPostHasNullVideo(t *testing.T) {
	api := &fakeFeedAPI{}
	engine := newFeedEngine(handler.NewFeedHandler(api, nil, nil))
	w := do(engine, http.MethodGet, "/api/v1/social/feed", "", "u1")
	var env struct {
		Data struct {
			Items []map[string]json.RawMessage `json:"items"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil || len(env.Data.Items) != 1 {
		t.Fatalf("body = %s (%v)", w.Body.String(), err)
	}
	raw, ok := env.Data.Items[0]["video"]
	if !ok || string(raw) != "null" {
		t.Fatalf("video = %q present=%v", raw, ok)
	}
}

func TestShareOGImageUsesVideoPoster(t *testing.T) {
	f := newShareFixture(t, handler.SharePageConfig{})
	f.svc.post.Photos = nil
	f.svc.post.Video = &service.VideoDTO{ID: "v1", Width: 720, Height: 1280, DurationMS: 20000,
		URL: "https://m.example.test/v.mp4?s=1", PosterURL: "https://m.example.test/v_poster.jpg?s=1"}
	w := shareGet(f.engine, "/p/"+sharePost+"/og-image", chromeUA)
	if w.Code != http.StatusFound || w.Header().Get("Location") != "https://m.example.test/v_poster.jpg?s=1" {
		t.Fatalf("status=%d location=%q", w.Code, w.Header().Get("Location"))
	}
}
