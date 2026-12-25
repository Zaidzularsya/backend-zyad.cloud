package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestCORSWithOptionsRestrictsCredentialedOrigins(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(CORSWithOptions(CORSOptions{
		PlatformPrimaryDomain: "zyad.cloud",
		FrontendURL:           "https://zyad.cloud",
		AllowLocalhost:        false,
	}))
	r.GET("/ping", func(c *gin.Context) { c.String(http.StatusOK, "ok") })

	cases := []struct {
		name      string
		origin    string
		wantAllow bool
	}{
		{"platform apex", "https://zyad.cloud", true},
		{"tenant subdomain", "https://isp-a.zyad.cloud", true},
		{"untrusted evil origin", "https://evil.example", false},
		{"suffix attack", "https://evilzyad.cloud", false},
		{"localhost disallowed in prod", "http://zyad.localhost", false},
		{"no origin header", "", false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/ping", nil)
			if tc.origin != "" {
				req.Header.Set("Origin", tc.origin)
			}
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)

			if w.Code != http.StatusOK {
				t.Fatalf("status = %d", w.Code)
			}
			if w.Header().Get("Vary") != "Origin" {
				t.Errorf("Vary = %q, want Origin", w.Header().Get("Vary"))
			}
			gotACAO := w.Header().Get("Access-Control-Allow-Origin")
			gotCred := w.Header().Get("Access-Control-Allow-Credentials")
			if tc.wantAllow {
				if gotACAO != tc.origin || gotCred != "true" {
					t.Errorf("got ACAO=%q Cred=%q, want %q/true", gotACAO, gotCred, tc.origin)
				}
			} else {
				if gotACAO != "" || gotCred != "" {
					t.Errorf("untrusted origin must not receive CORS headers: ACAO=%q Cred=%q", gotACAO, gotCred)
				}
			}
		})
	}
}

func TestCORSWithOptionsAllowsLocalhostInDev(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(CORSWithOptions(CORSOptions{
		PlatformPrimaryDomain: "zyad.localhost",
		FrontendURL:           "http://zyad.localhost",
		AllowLocalhost:        true,
	}))
	r.GET("/ping", func(c *gin.Context) { c.String(http.StatusOK, "ok") })

	req := httptest.NewRequest(http.MethodGet, "/ping", nil)
	req.Header.Set("Origin", "http://tenant.zyad.localhost")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Header().Get("Access-Control-Allow-Origin") != "http://tenant.zyad.localhost" {
		t.Fatalf("ACAO = %q", w.Header().Get("Access-Control-Allow-Origin"))
	}
}
