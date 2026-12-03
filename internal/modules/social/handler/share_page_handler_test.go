package handler_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	goredis "github.com/redis/go-redis/v9"

	"zyad.cloud/internal/modules/social/domain"
	"zyad.cloud/internal/modules/social/handler"
	"zyad.cloud/internal/modules/social/service"
	"zyad.cloud/internal/modules/social/sharepage"
	"zyad.cloud/internal/platform/firsttouch"
)

const (
	shareBase = "https://share.example.test"
	sharePost = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaa0"
	shareCard = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaa1"
	chromeUA  = "Mozilla/5.0 (X11; Linux x86_64) Chrome/120.0 Safari/537.36"
)

type fakeSharePages struct {
	post      service.PostDTO
	postErr   error
	trending  []service.PostDTO
	profile   service.ProfileDTO
	profPosts []service.PostDTO
	profErr   error
	tenant    service.PublicPageDTO
	tenPosts  []service.PostDTO
	tenErr    error

	postCalls     int
	trendingCalls []string
}

func (f *fakeSharePages) Post(context.Context, string) (service.PostDTO, error) {
	f.postCalls++
	return f.post, f.postErr
}
func (f *fakeSharePages) Trending(_ context.Context, exclude string) ([]service.PostDTO, error) {
	f.trendingCalls = append(f.trendingCalls, exclude)
	return f.trending, nil
}
func (f *fakeSharePages) Profile(context.Context, string) (service.ProfileDTO, []service.PostDTO, error) {
	return f.profile, f.profPosts, f.profErr
}
func (f *fakeSharePages) Tenant(context.Context, string) (service.PublicPageDTO, []service.PostDTO, error) {
	return f.tenant, f.tenPosts, f.tenErr
}

type fakeVisits struct {
	calls []service.VisitInput
	err   error
}

func (f *fakeVisits) RecordVisit(_ context.Context, in service.VisitInput) error {
	f.calls = append(f.calls, in)
	return f.err
}

type passCounter struct{ n int64 }

func (c *passCounter) Incr(ctx context.Context, _ string) *goredis.IntCmd {
	c.n++
	cmd := goredis.NewIntCmd(ctx)
	cmd.SetVal(c.n)
	return cmd
}
func (c *passCounter) Expire(ctx context.Context, _ string, _ time.Duration) *goredis.BoolCmd {
	cmd := goredis.NewBoolCmd(ctx)
	cmd.SetVal(true)
	return cmd
}

type shareFixture struct {
	svc    *fakeSharePages
	visits *fakeVisits
	engine *gin.Engine
}

func newShareFixture(t *testing.T, cfg handler.SharePageConfig) shareFixture {
	t.Helper()
	gin.SetMode(gin.TestMode)
	r, err := sharepage.New()
	if err != nil {
		t.Fatal(err)
	}
	svc := &fakeSharePages{trending: []service.PostDTO{sharedCardPost()}}
	svc.post = sharedPost()
	visits := &fakeVisits{}
	cfg.BaseURL = shareBase
	h := handler.NewSharePageHandler(svc, visits, r, &passCounter{}, cfg)
	engine := gin.New()
	h.RegisterRoutes(engine)
	return shareFixture{svc: svc, visits: visits, engine: engine}
}

func sharedPost() service.PostDTO {
	user := "budi"
	now := time.Date(2026, 12, 2, 7, 5, 0, 0, time.UTC) // 14.05 WIB
	return service.PostDTO{
		ID: sharePost, Body: "Halo <b>warga</b>", PublishedAt: &now, CreatedAt: now,
		Author:    domain.AuthorView{ID: "u1", Name: "Budi", Username: &user},
		Photos:    []service.PhotoDTO{{ID: "p1", Width: 1080, Height: 720, URL: "https://m.example.test/big1.jpg?s=1", ThumbURL: "https://m.example.test/t1.jpg"}, {ID: "p2", Width: 1080, Height: 720, URL: "https://m.example.test/big2.jpg", ThumbURL: "https://m.example.test/t2.jpg"}},
		LikeCount: 4, CommentCount: 2,
	}
}

func sharedCardPost() service.PostDTO {
	return service.PostDTO{
		ID: shareCard, Body: strings.Repeat("x", 300),
		Author: domain.AuthorView{Name: "Sari"},
		Photos: []service.PhotoDTO{{URL: "https://m.example.test/big.jpg", ThumbURL: "https://m.example.test/thumb.jpg"}},
	}
}

func shareGet(engine *gin.Engine, path, ua string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	if ua != "" {
		req.Header.Set("User-Agent", ua)
	}
	for _, c := range cookies {
		req.AddCookie(c)
	}
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)
	return w
}

func mustContain(t *testing.T, body string, wants ...string) {
	t.Helper()
	for _, w := range wants {
		if !strings.Contains(body, w) {
			t.Errorf("body missing %q", w)
		}
	}
}

func TestSharePostPage(t *testing.T) {
	f := newShareFixture(t, handler.SharePageConfig{})
	w := shareGet(f.engine, "/p/"+sharePost, chromeUA)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d", w.Code)
	}
	h := w.Header()
	for k, want := range map[string]string{
		"Content-Type":            "text/html; charset=utf-8",
		"Content-Security-Policy": "default-src 'none'; img-src 'self' https:; style-src 'unsafe-inline'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'",
		"X-Content-Type-Options":  "nosniff",
		"Referrer-Policy":         "strict-origin-when-cross-origin",
		"Cache-Control":           "public, max-age=60",
	} {
		if got := h.Get(k); got != want {
			t.Errorf("%s = %q, want %q", k, got, want)
		}
	}
	if h.Get("Set-Cookie") != "" {
		t.Errorf("unexpected cookie %q", h.Get("Set-Cookie"))
	}
	body := w.Body.String()
	mustContain(t, body,
		`og:image" content="`+shareBase+`/p/`+sharePost+`/og-image"`,
		`og:url" content="`+shareBase+`/p/`+sharePost+`"`,
		`property="og:type" content="article"`,
		"Halo &lt;b&gt;warga&lt;/b&gt;",
		"2 Des 2026 14.05",
		`href="`+shareBase+`/p/`+shareCard+`"`,
		`src="https://m.example.test/thumb.jpg"`,
		`src="https://m.example.test/big1.jpg?s=1"`,
		`href="`+shareBase+`/auth/register?intent=social&amp;redirect=%2Fselamat-datang"`,
		`href="`+shareBase+`/auth/login"`,
		`<a class="logo" href="`+shareBase+`"`,
		`href="`+shareBase+`/u/budi"`,
	)
	if strings.Contains(body, "<b>warga") {
		t.Error("body not escaped")
	}
	if len(f.svc.trendingCalls) != 1 || f.svc.trendingCalls[0] != sharePost {
		t.Errorf("trending exclude = %v", f.svc.trendingCalls)
	}
	// Card excerpt is cut to 100 runes + ellipsis.
	if !strings.Contains(body, strings.Repeat("x", 100)+"…") || strings.Contains(body, strings.Repeat("x", 101)) {
		t.Error("card excerpt not truncated to 100 runes")
	}
}

func TestSharePostPageWithoutPhotoUsesDefaultImage(t *testing.T) {
	f := newShareFixture(t, handler.SharePageConfig{})
	f.svc.post.Photos = nil
	w := shareGet(f.engine, "/p/"+sharePost, chromeUA)
	mustContain(t, w.Body.String(), `og:image" content="`+shareBase+`/r/_assets/og-default.png"`)
}

func TestShareRefRecordsVisitAndSetsCookie(t *testing.T) {
	f := newShareFixture(t, handler.SharePageConfig{})
	w := shareGet(f.engine, "/p/"+sharePost+"?ref=ABCD2345&utm_source=wa", chromeUA)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d", w.Code)
	}
	if len(f.visits.calls) != 1 {
		t.Fatalf("visit calls = %d", len(f.visits.calls))
	}
	if v := f.visits.calls[0]; v.Code != "ABCD2345" || v.Channel != "wa" || v.PostID != sharePost || v.UserAgent != chromeUA {
		t.Fatalf("visit = %+v", v)
	}
	sc := w.Header().Get("Set-Cookie")
	for _, want := range []string{"zy_ref=", "Max-Age=2592000", "Path=/", "Secure", "SameSite=None"} {
		if !strings.Contains(sc, want) {
			t.Errorf("Set-Cookie %q missing %q", sc, want)
		}
	}
	if strings.Contains(sc, "HttpOnly") || strings.Contains(sc, "Domain") {
		t.Errorf("Set-Cookie must not have HttpOnly/Domain: %q", sc)
	}
	val := strings.TrimPrefix(strings.SplitN(sc, ";", 2)[0], "zy_ref=")
	got, ok := firsttouch.Decode(val)
	if !ok || got.Code != "ABCD2345" || got.Channel != "wa" || got.PostID != sharePost || got.FirstSeenAt.IsZero() {
		t.Fatalf("cookie = %+v ok=%v", got, ok)
	}
	if cc := w.Header().Get("Cache-Control"); cc != "private, no-store" {
		t.Errorf("Cache-Control = %q", cc)
	}
	mustContain(t, w.Body.String(), `href="`+shareBase+`/p/`+shareCard+`?ref=ABCD2345&amp;utm_source=wa"`)
}

func TestShareUnknownPostRecordsVisitWithoutPostID(t *testing.T) {
	f := newShareFixture(t, handler.SharePageConfig{})
	f.svc.postErr = domain.ErrPostNotFound
	w := shareGet(f.engine, "/p/"+sharePost+"?ref=ABCD2345", chromeUA)
	if w.Code != http.StatusNotFound {
		t.Fatalf("status = %d", w.Code)
	}
	if len(f.visits.calls) != 1 || f.visits.calls[0].PostID != "" {
		t.Fatalf("visits = %+v", f.visits.calls)
	}
	sc := w.Header().Get("Set-Cookie")
	val := strings.TrimPrefix(strings.SplitN(sc, ";", 2)[0], "zy_ref=")
	got, ok := firsttouch.Decode(val)
	if !ok || got.Code != "ABCD2345" || got.PostID != "" {
		t.Fatalf("cookie = %+v ok=%v", got, ok)
	}
}

func TestShareVisitErrorStillServesPage(t *testing.T) {
	f := newShareFixture(t, handler.SharePageConfig{})
	f.visits.err = errors.New("db down")
	w := shareGet(f.engine, "/p/"+sharePost+"?ref=ABCD2345", chromeUA)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d", w.Code)
	}
	if len(f.visits.calls) != 1 || !strings.Contains(w.Header().Get("Set-Cookie"), "zy_ref=") {
		t.Fatalf("visits=%d cookie=%q", len(f.visits.calls), w.Header().Get("Set-Cookie"))
	}
}

func TestShareOGImageMatchesOGImageEndpoint(t *testing.T) {
	f := newShareFixture(t, handler.SharePageConfig{})
	f.svc.post.Photos = []service.PhotoDTO{{ID: "p1", URL: "http://insecure.example.test/a.jpg"}}
	w := shareGet(f.engine, "/p/"+sharePost, chromeUA)
	mustContain(t, w.Body.String(), `og:image" content="`+shareBase+`/r/_assets/og-default.png"`)
	if w := shareGet(f.engine, "/p/"+sharePost+"/og-image", chromeUA); w.Code != http.StatusNotFound {
		t.Fatalf("og-image status = %d", w.Code)
	}
}

func TestShareCrawlerNoVisitButCookie(t *testing.T) {
	f := newShareFixture(t, handler.SharePageConfig{})
	w := shareGet(f.engine, "/p/"+sharePost+"?ref=ABCD2345&utm_source=wa", "WhatsApp/2.23")
	if w.Code != http.StatusOK || len(f.visits.calls) != 0 {
		t.Fatalf("status=%d visits=%d", w.Code, len(f.visits.calls))
	}
	if !strings.Contains(w.Header().Get("Set-Cookie"), "zy_ref=") {
		t.Error("cookie must still be set")
	}
}

func TestShareExistingCookie(t *testing.T) {
	f := newShareFixture(t, handler.SharePageConfig{})
	valid := firsttouch.Encode(firsttouch.Value{Code: "ZZZZ2222", Channel: "ig", FirstSeenAt: time.Now()})
	w := shareGet(f.engine, "/p/"+sharePost+"?ref=ABCD2345", chromeUA, &http.Cookie{Name: "zy_ref", Value: valid})
	if sc := w.Header().Get("Set-Cookie"); sc != "" {
		t.Errorf("valid cookie must not be overwritten, got %q", sc)
	}
	if len(f.visits.calls) != 1 {
		t.Errorf("visit still recorded, calls = %d", len(f.visits.calls))
	}
	w = shareGet(f.engine, "/p/"+sharePost+"?ref=ABCD2345", chromeUA, &http.Cookie{Name: "zy_ref", Value: "!!rusak!!"})
	if !strings.Contains(w.Header().Get("Set-Cookie"), "zy_ref=") {
		t.Error("broken cookie must be replaced")
	}
}

func TestShareOddRefAndChannel(t *testing.T) {
	f := newShareFixture(t, handler.SharePageConfig{})
	w := shareGet(f.engine, "/p/"+sharePost+"?ref=ABCD2345&utm_source=tiktok", chromeUA)
	if len(f.visits.calls) != 1 || f.visits.calls[0].Channel != "other" {
		t.Fatalf("visits = %+v", f.visits.calls)
	}
	mustContain(t, w.Body.String(), `ref=ABCD2345&amp;utm_source=other`)

	long := strings.Repeat("a", 500) + `"><script>`
	w = shareGet(f.engine, "/p/"+sharePost+"?ref="+long+"&utm_source=%22%3E%3Cscript%3E", chromeUA)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d", w.Code)
	}
	if strings.Contains(w.Body.String(), "<script") {
		t.Error("body contains <script")
	}
	if cc := w.Header().Get("Cache-Control"); cc != "private, no-store" {
		t.Errorf("Cache-Control = %q", cc)
	}
	if len(f.visits.calls) != 1 {
		t.Errorf("visits = %d, want only the first request's", len(f.visits.calls))
	}
	if sc := w.Header().Get("Set-Cookie"); sc != "" {
		t.Errorf("Set-Cookie = %q, want none", sc)
	}
	if strings.Contains(w.Body.String(), "?ref=") || strings.Contains(w.Body.String(), "&amp;ref=") {
		t.Error("card links carry ref= for an over-long ref")
	}
}

func TestShareNotFoundPages(t *testing.T) {
	f := newShareFixture(t, handler.SharePageConfig{})
	f.svc.postErr = domain.ErrPostNotFound
	f.svc.profErr = domain.ErrSocialUserNotFound
	f.svc.tenErr = domain.ErrPageNotFound
	for _, p := range []string{"/p/" + sharePost, "/u/x", "/t/x"} {
		w := shareGet(f.engine, p, chromeUA)
		if w.Code != http.StatusNotFound {
			t.Fatalf("%s status = %d", p, w.Code)
		}
		mustContain(t, w.Body.String(), `name="robots" content="noindex"`, "Konten ini tidak tersedia", "Lagi ramai")
		if cc := w.Header().Get("Cache-Control"); cc != "public, max-age=60" {
			t.Errorf("%s Cache-Control = %q", p, cc)
		}
	}
}

func TestShareReferralPageAlways200(t *testing.T) {
	f := newShareFixture(t, handler.SharePageConfig{})
	w := shareGet(f.engine, "/r/TIDAKADA", chromeUA)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d", w.Code)
	}
	mustContain(t, w.Body.String(), "Diajak bergabung ke Zyad", "Daftar gratis")
	if len(f.visits.calls) != 1 || f.visits.calls[0].Code != "TIDAKADA" {
		t.Fatalf("visits = %+v", f.visits.calls)
	}
	if !strings.Contains(w.Header().Get("Set-Cookie"), "zy_ref=") {
		t.Error("cookie missing on /r")
	}
}

func TestShareOGImage(t *testing.T) {
	f := newShareFixture(t, handler.SharePageConfig{})
	w := shareGet(f.engine, "/p/"+sharePost+"/og-image", chromeUA)
	if w.Code != http.StatusFound || w.Header().Get("Location") != "https://m.example.test/big1.jpg?s=1" {
		t.Fatalf("status=%d location=%q", w.Code, w.Header().Get("Location"))
	}
	if cc := w.Header().Get("Cache-Control"); cc != "public, max-age=300" {
		t.Errorf("Cache-Control = %q", cc)
	}
	f.svc.post.Photos = nil
	if w := shareGet(f.engine, "/p/"+sharePost+"/og-image", chromeUA); w.Code != http.StatusNotFound {
		t.Fatalf("no photo status = %d", w.Code)
	}
	f.svc.postErr = domain.ErrPostNotFound
	if w := shareGet(f.engine, "/p/"+sharePost+"/og-image", chromeUA); w.Code != http.StatusNotFound {
		t.Fatalf("missing post status = %d", w.Code)
	}
}

func TestShareDefaultOGAsset(t *testing.T) {
	f := newShareFixture(t, handler.SharePageConfig{})
	w := shareGet(f.engine, "/r/_assets/og-default.png", chromeUA)
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "image/png" || w.Body.Len() == 0 {
		t.Fatalf("status=%d ct=%q len=%d", w.Code, w.Header().Get("Content-Type"), w.Body.Len())
	}
}

func TestShareAppDownloadLinks(t *testing.T) {
	f := newShareFixture(t, handler.SharePageConfig{})
	if strings.Contains(shareGet(f.engine, "/p/"+sharePost, chromeUA).Body.String(), "Unduh") {
		t.Error("no download links expected when env empty")
	}
	f = newShareFixture(t, handler.SharePageConfig{AndroidURL: "https://play.example.test/a"})
	body := shareGet(f.engine, "/p/"+sharePost, chromeUA).Body.String()
	mustContain(t, body, `href="https://play.example.test/a"`, "Unduh untuk Android")
	if strings.Contains(body, "Unduh untuk iPhone") {
		t.Error("iOS link must be absent")
	}
}

func TestShareProfileAndTenantPages(t *testing.T) {
	f := newShareFixture(t, handler.SharePageConfig{})
	user, bio, avatar := "budi", "Tukang <i>kebun</i>", "https://m.example.test/avatar.jpg"
	f.svc.profile = service.ProfileDTO{
		Profile: domain.Profile{Name: "Budi", Username: &user, Bio: &bio, AvatarURL: &avatar, FollowerCount: 3, PostCount: 9},
		Region:  &service.RegionNameDTO{DistrictName: "Bakongan", RegencyName: "Aceh Selatan"},
	}
	f.svc.profPosts = []service.PostDTO{sharedCardPost()}
	w := shareGet(f.engine, "/u/BUDI", chromeUA)
	if w.Code != http.StatusOK {
		t.Fatalf("profile status = %d", w.Code)
	}
	mustContain(t, w.Body.String(),
		`og:url" content="`+shareBase+`/u/budi"`, `property="og:type" content="profile"`,
		`og:image" content="`+avatar+`"`, "Bakongan, Aceh Selatan", "Tukang &lt;i&gt;kebun&lt;/i&gt;")

	landing := "https://toko.example.test"
	f.svc.tenant = service.PublicPageDTO{
		PublicPage:   domain.PublicPage{Name: "Toko Maju", Slug: "toko-maju", FollowerCount: 5, LandingURL: &landing},
		ServiceAreas: []service.RegionNameDTO{{DistrictName: "Bakongan", RegencyName: "Aceh Selatan"}},
	}
	w = shareGet(f.engine, "/t/Toko-Maju", chromeUA)
	if w.Code != http.StatusOK {
		t.Fatalf("tenant status = %d", w.Code)
	}
	mustContain(t, w.Body.String(), `og:url" content="`+shareBase+`/t/toko-maju"`, `property="og:type" content="website"`,
		`og:image" content="`+shareBase+`/r/_assets/og-default.png"`, "Toko Maju", landing)
}

func TestShareRoutesAbsentWhenNotMounted(t *testing.T) {
	engine := gin.New()
	if w := shareGet(engine, "/p/"+sharePost, chromeUA); w.Code != http.StatusNotFound {
		t.Fatalf("status = %d", w.Code)
	}
}
