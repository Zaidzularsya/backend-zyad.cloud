package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"zyad.cloud/internal/modules/user/dto"
	"zyad.cloud/internal/modules/user/service"
	"zyad.cloud/internal/platform/firsttouch"

	"github.com/gin-gonic/gin"
)

type fakeGoogleAuthenticator struct {
	calls int
	req   dto.GoogleAuthRequest
	err   error
}

func (f *fakeGoogleAuthenticator) GoogleAuth(_ context.Context, req dto.GoogleAuthRequest, _ service.LoginHistoryRecord) (dto.GoogleAuthResponse, error) {
	f.calls++
	f.req = req
	return dto.GoogleAuthResponse{}, f.err
}

func newIntentRouter(fake *fakeGoogleAuthenticator) *gin.Engine {
	gin.SetMode(gin.TestMode)
	h := &AuthHandler{googleAuth: fake, frontendURL: "https://app.example.test"}
	router := gin.New()
	h.RegisterRoutes(router)
	return router
}

func TestGoogleCallbackPassesIntentQuery(t *testing.T) {
	cases := map[string]dto.RegistrationIntent{
		"/auth/google/callback?intent=social": dto.IntentSocial,
		"/auth/google/callback":               dto.IntentOperator,
	}
	for target, want := range cases {
		fake := &fakeGoogleAuthenticator{err: context.Canceled} // stop after the call; redirect is not under test
		router := newIntentRouter(fake)

		form := url.Values{"credential": {"tok"}, "g_csrf_token": {"c"}}
		req := httptest.NewRequest(http.MethodPost, target, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.AddCookie(&http.Cookie{Name: "g_csrf_token", Value: "c"})
		router.ServeHTTP(httptest.NewRecorder(), req)

		if fake.calls != 1 || fake.req.Intent != want {
			t.Fatalf("%s: calls=%d intent=%q, want intent %q", target, fake.calls, fake.req.Intent, want)
		}
	}
}

func TestGoogleCallbackInvalidIntentRedirects(t *testing.T) {
	fake := &fakeGoogleAuthenticator{}
	router := newIntentRouter(fake)

	form := url.Values{"credential": {"tok"}, "g_csrf_token": {"c"}}
	req := httptest.NewRequest(http.MethodPost, "/auth/google/callback?intent=admin", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(&http.Cookie{Name: "g_csrf_token", Value: "c"})
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "https://app.example.test/auth/login?google_error=1" {
		t.Fatalf("status=%d location=%q", rec.Code, rec.Header().Get("Location"))
	}
	if fake.calls != 0 {
		t.Fatal("service must not be called")
	}
}

func TestGoogleAuthRejectsUnknownIntent(t *testing.T) {
	fake := &fakeGoogleAuthenticator{}
	router := newIntentRouter(fake)

	req := httptest.NewRequest(http.MethodPost, "/auth/google", strings.NewReader(`{"id_token":"tok","intent":"admin"}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "VALIDATION_ERROR") {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if fake.calls != 0 {
		t.Fatal("service must not be called")
	}
}

func callGoogleCallback(t *testing.T, fake *fakeGoogleAuthenticator, refCookie *http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	router := newIntentRouter(fake)
	form := url.Values{"credential": {"tok"}, "g_csrf_token": {"c"}}
	req := httptest.NewRequest(http.MethodPost, "/auth/google/callback?intent=social", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(&http.Cookie{Name: "g_csrf_token", Value: "c"})
	if refCookie != nil {
		req.AddCookie(refCookie)
	}
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

func TestGoogleCallbackCarriesFirstTouchCookie(t *testing.T) {
	seen := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	val := firsttouch.Encode(firsttouch.Value{Code: "ABCD2345", Channel: "wa", PostID: "p1", FirstSeenAt: seen})
	fake := &fakeGoogleAuthenticator{err: context.Canceled}
	callGoogleCallback(t, fake, &http.Cookie{Name: firsttouch.CookieName, Value: val})

	if fake.req.Intent != dto.IntentSocial {
		t.Fatalf("intent=%q", fake.req.Intent)
	}
	got := fake.req.Attribution
	if got == nil || got.Code != "ABCD2345" || got.Channel != "wa" || got.PostID != "p1" || !got.FirstSeenAt.Equal(seen) {
		t.Fatalf("attribution=%+v", got)
	}
}

func TestGoogleCallbackBrokenFirstTouchCookieIsIgnored(t *testing.T) {
	// The service stub fails so the Redis hand-off is not reached; what matters
	// is that the broken cookie neither blocks the call nor produces Attribution.
	fake := &fakeGoogleAuthenticator{err: context.Canceled}
	rec := callGoogleCallback(t, fake, &http.Cookie{Name: firsttouch.CookieName, Value: "%%not-base64"})

	if fake.calls != 1 || fake.req.Attribution != nil {
		t.Fatalf("calls=%d attribution=%+v", fake.calls, fake.req.Attribution)
	}
	if strings.Contains(rec.Header().Get("Location"), "google_error=csrf") {
		t.Fatalf("unexpected csrf redirect %q", rec.Header().Get("Location"))
	}
}

func TestGoogleCallbackWithoutFirstTouchCookie(t *testing.T) {
	fake := &fakeGoogleAuthenticator{err: context.Canceled}
	callGoogleCallback(t, fake, nil)
	if fake.calls != 1 || fake.req.Attribution != nil {
		t.Fatalf("calls=%d attribution=%+v", fake.calls, fake.req.Attribution)
	}
}
