package handler_test

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"zyad.cloud/internal/core/middleware"
	"zyad.cloud/internal/modules/social"
	"zyad.cloud/internal/modules/social/domain"
	"zyad.cloud/internal/modules/social/handler"
	"zyad.cloud/internal/modules/social/service"
)

type fakeEventAPI struct {
	got []service.EventInput
	err error
}

func (f *fakeEventAPI) Record(_ context.Context, _ string, in []service.EventInput) error {
	f.got = in
	return f.err
}

func newEventEngine(h *handler.EventHandler) *gin.Engine {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	api := engine.Group("/api/v1")
	protected := api.Group("")
	protected.Use(middleware.Authenticate(tokenAuth{}))
	social.RegisterRoutes(api, protected, social.Handlers{Event: h})
	return engine
}

const eventBody = `{"events":[{"post_id":"` + hPost + `","type":"view","surface":"global","dwell_ms":1200}]}`

func TestEventRouteAbsentWhenFlagOff(t *testing.T) {
	if w := do(newEventEngine(nil), http.MethodPost, "/api/v1/social/events", eventBody, "v1"); w.Code != http.StatusNotFound {
		t.Fatalf("code = %d", w.Code)
	}
}

func TestEventAccepted202ForUnverifiedUser(t *testing.T) {
	api := &fakeEventAPI{}
	engine := newEventEngine(handler.NewEventHandler(api, nil, nil))
	w := do(engine, http.MethodPost, "/api/v1/social/events", eventBody, "u1")
	if w.Code != http.StatusAccepted {
		t.Fatalf("code = %d %s", w.Code, w.Body.String())
	}
	if len(api.got) != 1 || api.got[0].Type != "view" || api.got[0].DwellMS == nil || *api.got[0].DwellMS != 1200 {
		t.Fatalf("input = %+v", api.got)
	}
}

func TestEventInvalidIs422(t *testing.T) {
	engine := newEventEngine(handler.NewEventHandler(&fakeEventAPI{err: domain.ErrEventInvalid}, nil, nil))
	w := do(engine, http.MethodPost, "/api/v1/social/events", eventBody, "u1")
	if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "EVENT_INVALID") {
		t.Fatalf("code = %d %s", w.Code, w.Body.String())
	}
	if w := do(engine, http.MethodPost, "/api/v1/social/events", `{"events":`, "u1"); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("malformed = %d", w.Code)
	}
}
