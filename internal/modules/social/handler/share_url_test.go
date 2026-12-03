package handler_test

import (
	"context"
	"encoding/json"
	"net/http"
	"sync/atomic"
	"testing"

	"zyad.cloud/internal/modules/social/domain"
	"zyad.cloud/internal/modules/social/handler"
	"zyad.cloud/internal/modules/social/service"
)

type countingCoder struct{ calls atomic.Int32 }

func (c *countingCoder) EnsureCode(context.Context, string) (string, error) {
	c.calls.Add(1)
	return "ABCD2345", nil
}

const linksBase = "https://zyad.test"

func newTestLinks() (*service.ShareLinks, *countingCoder) {
	coder := &countingCoder{}
	return service.NewShareLinks(linksBase, coder, nil), coder
}

type multiFeedAPI struct{ fakeFeedAPI }

func (m *multiFeedAPI) Feed(context.Context, string, string, string, int) (service.FeedPage, error) {
	items := make([]service.PostDTO, 20)
	for i := range items {
		items[i] = samplePost()
	}
	return service.FeedPage{Items: items}, nil
}

func decodeData(t *testing.T, body string) map[string]any {
	t.Helper()
	var env struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal([]byte(body), &env); err != nil {
		t.Fatalf("decode: %v (%s)", err, body)
	}
	return env.Data
}

func TestFeedShareURLEnsuresCodeOncePerRequest(t *testing.T) {
	links, coder := newTestLinks()
	engine := newFeedEngine(handler.NewFeedHandler(&multiFeedAPI{}, nil, nil).WithShareLinks(links))
	w := do(engine, http.MethodGet, "/api/v1/social/feed", "", "v1")
	if w.Code != http.StatusOK {
		t.Fatalf("status %d %s", w.Code, w.Body.String())
	}
	items := decodeData(t, w.Body.String())["items"].([]any)
	if len(items) != 20 {
		t.Fatalf("items = %d", len(items))
	}
	for _, it := range items {
		got := it.(map[string]any)["share_url"]
		if got != linksBase+"/p/"+hPost+"?ref=ABCD2345" {
			t.Fatalf("share_url = %v", got)
		}
	}
	if n := coder.calls.Load(); n != 1 {
		t.Fatalf("EnsureCode calls = %d, want 1", n)
	}
}

func TestPostDetailAndSavedShareURL(t *testing.T) {
	links, _ := newTestLinks()
	engine := newFeedEngine(handler.NewFeedHandler(&fakeFeedAPI{}, nil, nil).WithShareLinks(links))
	w := do(engine, http.MethodGet, "/api/v1/social/posts/"+hPost, "", "v1")
	if got := decodeData(t, w.Body.String())["share_url"]; got != linksBase+"/p/"+hPost+"?ref=ABCD2345" {
		t.Fatalf("detail share_url = %v", got)
	}
}

type stateFeedAPI struct {
	fakeFeedAPI
	status, moderation string
}

func (s *stateFeedAPI) Get(context.Context, string, string) (service.PostDTO, error) {
	p := samplePost()
	p.Status, p.ModerationState = s.status, s.moderation
	return p, nil
}

func TestShareURLOmittedWithoutLinksOrWhenUnpublished(t *testing.T) {
	engine := newFeedEngine(handler.NewFeedHandler(&fakeFeedAPI{}, nil, nil))
	w := do(engine, http.MethodGet, "/api/v1/social/posts/"+hPost, "", "v1")
	if _, ok := decodeData(t, w.Body.String())["share_url"]; ok {
		t.Fatalf("share_url present without links: %s", w.Body.String())
	}

	links, _ := newTestLinks()
	for name, api := range map[string]*stateFeedAPI{
		"unpublished":    {status: "processing"},
		"hidden pending": {status: domain.PostPublished, moderation: domain.ModerationHidden},
	} {
		engine = newFeedEngine(handler.NewFeedHandler(api, nil, nil).WithShareLinks(links))
		w = do(engine, http.MethodGet, "/api/v1/social/posts/"+hPost, "", "v1")
		if _, ok := decodeData(t, w.Body.String())["share_url"]; ok {
			t.Fatalf("%s: share_url present: %s", name, w.Body.String())
		}
	}
	api := &stateFeedAPI{status: domain.PostPublished, moderation: domain.ModerationVisible}
	engine = newFeedEngine(handler.NewFeedHandler(api, nil, nil).WithShareLinks(links))
	w = do(engine, http.MethodGet, "/api/v1/social/posts/"+hPost, "", "v1")
	if got := decodeData(t, w.Body.String())["share_url"]; got != linksBase+"/p/"+hPost+"?ref=ABCD2345" {
		t.Fatalf("visible share_url = %v", got)
	}
}

type savedWithPostAPI struct{ fakeSaveAPI }

func (s *savedWithPostAPI) ListSaved(context.Context, string, string, int) (service.FeedPage, error) {
	return service.FeedPage{Items: []service.PostDTO{samplePost()}}, nil
}

func TestSavedAndProfilePostsShareURL(t *testing.T) {
	links, coder := newTestLinks()
	engine := newSaveEngine(handler.NewSaveHandler(&savedWithPostAPI{}, nil, nil).WithShareLinks(links))
	w := do(engine, http.MethodGet, "/api/v1/social/me/saved", "", "v1")
	if w.Code != http.StatusOK {
		t.Fatalf("saved = %d", w.Code)
	}
	items := decodeData(t, w.Body.String())["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["share_url"] != linksBase+"/p/"+hPost+"?ref=ABCD2345" {
		t.Fatalf("saved items = %v", items)
	}
	if coder.calls.Load() != 1 {
		t.Fatalf("saved EnsureCode calls = %d", coder.calls.Load())
	}
}

func TestProfileShareURLNullWithoutUsername(t *testing.T) {
	links, _ := newTestLinks()
	api := &fakeProfileAPI{dto: sampleProfile()}
	engine := newProfileEngine(handler.NewProfileHandler(api).WithShareLinks(links))
	w := do(engine, http.MethodGet, "/api/v1/social/users/"+hTarget, "", "v1")
	if got := decodeData(t, w.Body.String())["share_url"]; got != linksBase+"/u/ani?ref=ABCD2345" {
		t.Fatalf("share_url = %v", got)
	}

	noName := sampleProfile()
	noName.Username = nil
	api = &fakeProfileAPI{dto: noName}
	engine = newProfileEngine(handler.NewProfileHandler(api).WithShareLinks(links))
	w = do(engine, http.MethodGet, "/api/v1/social/users/"+hTarget, "", "v1")
	data := decodeData(t, w.Body.String())
	v, ok := data["share_url"]
	if !ok || v != nil {
		t.Fatalf("share_url = %v present=%v, want explicit null", v, ok)
	}

	// Without links the field is omitted entirely.
	engine = newProfileEngine(handler.NewProfileHandler(api))
	w = do(engine, http.MethodGet, "/api/v1/social/users/"+hTarget, "", "v1")
	if _, ok := decodeData(t, w.Body.String())["share_url"]; ok {
		t.Fatalf("share_url present without links")
	}
}

type slugPageAPI struct{ fakePagePublicAPI }

func (s *slugPageAPI) Get(ctx context.Context, v, id string) (service.PublicPageDTO, error) {
	dto, err := s.fakePagePublicAPI.Get(ctx, v, id)
	dto.Slug = "toko-ani"
	return dto, err
}

func TestPublicPageShareURL(t *testing.T) {
	links, _ := newTestLinks()
	engine := newPagePublicEngine(handler.NewPagePublicHandler(&slugPageAPI{}, nil, nil).WithShareLinks(links))
	w := do(engine, http.MethodGet, "/api/v1/social/pages/"+hTarget, "", "v1")
	if got := decodeData(t, w.Body.String())["share_url"]; got != linksBase+"/t/toko-ani?ref=ABCD2345" {
		t.Fatalf("share_url = %v", got)
	}
}
