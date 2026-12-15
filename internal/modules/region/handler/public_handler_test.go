package handler

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	goredis "github.com/redis/go-redis/v9"

	"zyad.cloud/internal/core/middleware"
	"zyad.cloud/internal/modules/region/domain"
	"zyad.cloud/internal/modules/region/service"
)

type fakeRegions struct {
	searchQ     string
	searchLevel domain.Level
	searchLimit int
	resolveIn   service.ResolveInput
	resolveErr  error
}

func (f *fakeRegions) Children(_ context.Context, parent string) ([]domain.Region, error) {
	if parent == "" {
		return []domain.Region{{Code: "32", Level: domain.LevelProvince, Name: "Jawa Barat", Active: true}}, nil
	}
	return []domain.Region{{Code: "32.16", ParentCode: "32", Level: domain.LevelRegency, Name: "Kabupaten Bekasi", RegencyKind: "kabupaten", Active: true}}, nil
}

func (f *fakeRegions) Search(_ context.Context, q string, level domain.Level, limit int) ([]service.RegionWithAncestors, error) {
	f.searchQ, f.searchLevel, f.searchLimit = q, level, limit
	return []service.RegionWithAncestors{{
		Region:      domain.Region{Code: "32.16.09", ParentCode: "32.16", Level: domain.LevelDistrict, Name: "Cikarang Utara", Active: true},
		RegencyName: "Kabupaten Bekasi", ProvinceName: "Jawa Barat",
	}}, nil
}

func (f *fakeRegions) Resolve(_ context.Context, in service.ResolveInput) (service.ResolveResult, error) {
	f.resolveIn = in
	if f.resolveErr != nil {
		return service.ResolveResult{}, f.resolveErr
	}
	return service.ResolveResult{Status: service.ResolveStatusMatched, Candidates: []service.ResolveCandidate{{
		RegionWithAncestors: service.RegionWithAncestors{
			Region:      domain.Region{Code: "32.16.09", ParentCode: "32.16", Level: domain.LevelDistrict, Name: "Cikarang Utara", Active: true},
			RegencyName: "Kabupaten Bekasi", ProvinceName: "Jawa Barat",
		},
		Score: 1,
	}}}, nil
}

type fakeCounter struct {
	mu     sync.Mutex
	counts map[string]int64
}

func (f *fakeCounter) Incr(ctx context.Context, key string) *goredis.IntCmd {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.counts[key]++
	cmd := goredis.NewIntCmd(ctx)
	cmd.SetVal(f.counts[key])
	return cmd
}

func (f *fakeCounter) Expire(ctx context.Context, _ string, _ time.Duration) *goredis.BoolCmd {
	return goredis.NewBoolCmd(ctx)
}

func newTestEngine(svc PublicRegions, counter *fakeCounter) *gin.Engine {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	var c middleware.RateCounter
	if counter != nil { // avoid a typed-nil interface
		c = counter
	}
	NewPublicHandler(svc, c).RegisterRoutes(engine.Group("/api/v1"))
	return engine
}

func do(engine *gin.Engine, method, target, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)
	return w
}

func TestChildrenAndSearchResponses(t *testing.T) {
	svc := &fakeRegions{}
	engine := newTestEngine(svc, nil)

	w := do(engine, http.MethodGet, "/api/v1/public/regions", "")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"code":"32"`) || !strings.Contains(w.Body.String(), `"parent_code":null`) {
		t.Fatalf("provinces: %d %s", w.Code, w.Body)
	}
	if got := w.Header().Get("Cache-Control"); got != "public, max-age=86400" {
		t.Fatalf("children Cache-Control = %q", got)
	}
	if w := do(engine, http.MethodGet, "/api/v1/public/regions?parent=32", ""); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"regency_kind":"kabupaten"`) {
		t.Fatalf("regencies: %d %s", w.Code, w.Body)
	}
	if w := do(engine, http.MethodGet, "/api/v1/public/regions?parent=32%27--", ""); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("malformed parent: %d %s", w.Code, w.Body)
	}

	w = do(engine, http.MethodGet, "/api/v1/public/regions/search?q=Cikarang&limit=5", "")
	body := w.Body.String()
	if w.Code != http.StatusOK || !strings.Contains(body, `"regency_name":"Kabupaten Bekasi"`) || !strings.Contains(body, `"province_name":"Jawa Barat"`) {
		t.Fatalf("search: %d %s", w.Code, body)
	}
	if svc.searchQ != "Cikarang" || svc.searchLevel != domain.LevelDistrict || svc.searchLimit != 5 {
		t.Fatalf("search args %q %q %d", svc.searchQ, svc.searchLevel, svc.searchLimit)
	}
	if got := w.Header().Get("Cache-Control"); got != "public, max-age=86400" {
		t.Fatalf("search Cache-Control = %q", got)
	}
	for _, target := range []string{
		"/api/v1/public/regions/search?q=Cikarang&level=village",
		"/api/v1/public/regions/search?q=Cikarang&limit=abc",
		"/api/v1/public/regions/search?q=" + strings.Repeat("a", 101),
	} {
		if w := do(engine, http.MethodGet, target, ""); w.Code != http.StatusUnprocessableEntity {
			t.Fatalf("%s: %d", target, w.Code)
		}
	}
}

func TestSearchRejectsShortQuery(t *testing.T) {
	engine := newTestEngine(&fakeRegions{}, nil)
	for _, q := range []string{"ci", "", "%20%20ci%20", "%00%00ci"} {
		w := do(engine, http.MethodGet, "/api/v1/public/regions/search?q="+q, "")
		if w.Code != http.StatusUnprocessableEntity {
			t.Fatalf("q=%q: %d %s", q, w.Code, w.Body)
		}
		if cc := w.Header().Get("Cache-Control"); strings.Contains(cc, "public") {
			t.Fatalf("error response cached publicly: %q", cc)
		}
	}
}

func TestSearchHandlesInvalidUTF8(t *testing.T) {
	svc := &fakeRegions{}
	engine := newTestEngine(svc, nil)
	w := do(engine, http.MethodGet, "/api/v1/public/regions/search?q=%FF%00cik", "")
	if w.Code >= 500 {
		t.Fatalf("invalid UTF-8: %d %s", w.Code, w.Body)
	}
	if w.Code == http.StatusOK && svc.searchQ != "cik" {
		t.Fatalf("query not sanitized: %q", svc.searchQ)
	}
}

func TestResolveRejectsOversizedField(t *testing.T) {
	svc := &fakeRegions{}
	engine := newTestEngine(svc, nil)
	long := strings.Repeat("a", 101)
	for _, body := range []string{
		`{"district":"` + long + `"}`,
		`{"province":"` + long + `","district":"Setu"}`,
		`{"regency":"` + long + `","district":"Setu"}`,
		`{"province":"Jawa Barat"}`,
		`{"district":"\u0000"}`,
		`not json`,
	} {
		if w := do(engine, http.MethodPost, "/api/v1/public/regions/resolve", body); w.Code != http.StatusUnprocessableEntity {
			t.Fatalf("%s: %d %s", body, w.Code, w.Body)
		}
	}

	w := do(engine, http.MethodPost, "/api/v1/public/regions/resolve", `{"province":"West Java","regency":"Bekasi Regency","district":"Cikarang\u0000 Utara"}`)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"status":"matched"`) || !strings.Contains(w.Body.String(), `"score":1`) {
		t.Fatalf("resolve: %d %s", w.Code, w.Body)
	}
	if svc.resolveIn.District != "Cikarang Utara" || svc.resolveIn.Province != "West Java" {
		t.Fatalf("resolve input %+v", svc.resolveIn)
	}
	if got := w.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("resolve Cache-Control = %q", got)
	}
}

func TestPublicRegionRoutesRateLimited(t *testing.T) {
	counter := &fakeCounter{counts: map[string]int64{}}
	engine := newTestEngine(&fakeRegions{}, counter)
	routes := []struct{ method, target, body string }{
		{http.MethodGet, "/api/v1/public/regions", ""},
		{http.MethodGet, "/api/v1/public/regions/search?q=cikarang", ""},
		{http.MethodPost, "/api/v1/public/regions/resolve", `{"district":"Setu"}`},
	}
	for i := 1; i <= 120; i++ {
		r := routes[i%len(routes)]
		if w := do(engine, r.method, r.target, r.body); w.Code != http.StatusOK {
			t.Fatalf("request %d (%s %s): %d", i, r.method, r.target, w.Code)
		}
	}
	if w := do(engine, http.MethodGet, "/api/v1/public/regions", ""); w.Code != http.StatusTooManyRequests {
		t.Fatalf("request 121: %d, want 429", w.Code)
	}
	if len(counter.counts) == 0 {
		t.Fatal("no rate limit keys recorded")
	}
	for k := range counter.counts {
		if !strings.HasPrefix(k, "rl:region:ip:") {
			t.Fatalf("rate limit key %q", k)
		}
	}
}

func TestResolveDoesNotLogBody(t *testing.T) {
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	defer slog.SetDefault(prev)

	svc := &fakeRegions{resolveErr: errors.New("database unavailable")}
	engine := newTestEngine(svc, nil)
	body := `{"province":"Provinsi Rahasia","regency":"Kabupaten Rahasia","district":"Kecamatan Rahasia"}`
	if w := do(engine, http.MethodPost, "/api/v1/public/regions/resolve", body); w.Code != http.StatusInternalServerError {
		t.Fatalf("resolve failure: %d %s", w.Code, w.Body)
	}
	if !strings.Contains(buf.String(), "resolve") {
		t.Fatalf("expected an error log line, got %q", buf.String())
	}
	if strings.Contains(buf.String(), "Rahasia") {
		t.Fatalf("resolve body leaked into logs: %q", buf.String())
	}
}

func TestResolveCapsBodyAt4KB(t *testing.T) {
	svc := &fakeRegions{}
	engine := newTestEngine(svc, nil)
	// Unknown fields are ignored by the decoder, so only the body cap can reject this.
	body := func(pad int) string {
		return `{"district":"Setu","pad":"` + strings.Repeat("a", pad) + `"}`
	}
	w := do(engine, http.MethodPost, "/api/v1/public/regions/resolve", body(5000))
	if w.Code != http.StatusRequestEntityTooLarge || !strings.Contains(w.Body.String(), `"VALIDATION_ERROR"`) {
		t.Fatalf("oversized body: %d %s", w.Code, w.Body)
	}
	if strings.Contains(w.Body.String(), "aaaa") {
		t.Fatalf("error echoes request content: %s", w.Body)
	}
	if w := do(engine, http.MethodPost, "/api/v1/public/regions/resolve", body(3900)); w.Code != http.StatusOK {
		t.Fatalf("body under 4KB: %d %s", w.Code, w.Body)
	}
}
