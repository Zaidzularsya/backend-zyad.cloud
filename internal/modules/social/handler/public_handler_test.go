package handler_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	"zyad.cloud/internal/modules/social"
	"zyad.cloud/internal/modules/social/handler"
	"zyad.cloud/internal/modules/social/service"
)

type noAttribution struct{}

func (noAttribution) IsKnownCode(context.Context, string) (bool, error)     { return false, nil }
func (noAttribution) RecordVisit(context.Context, service.VisitInput) error { return nil }

func appLinks(t *testing.T, h *handler.PublicHandler) map[string]*string {
	t.Helper()
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	api := engine.Group("/api/v1")
	social.RegisterRoutes(api, api.Group(""), social.Handlers{Public: h})
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/public/social/app-links", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", w.Code, w.Body)
	}
	var env struct {
		Data map[string]*string `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	return env.Data
}

func TestAppLinksNullWhenUnset(t *testing.T) {
	data := appLinks(t, handler.NewPublicHandler(noAttribution{}, nil))
	for _, k := range []string{"android_url", "ios_url"} {
		v, ok := data[k]
		if !ok || v != nil {
			t.Fatalf("%s = %v (present=%v), want explicit null", k, v, ok)
		}
	}
}

func TestAppLinksConfigured(t *testing.T) {
	data := appLinks(t, handler.NewPublicHandler(noAttribution{}, nil).WithAppLinks("https://play.example.test/a", ""))
	if data["android_url"] == nil || *data["android_url"] != "https://play.example.test/a" {
		t.Fatalf("android_url = %v", data["android_url"])
	}
	if data["ios_url"] != nil {
		t.Fatalf("ios_url = %v, want null", data["ios_url"])
	}
}
