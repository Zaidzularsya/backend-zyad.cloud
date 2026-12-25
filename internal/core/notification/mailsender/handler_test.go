package mailsender

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	goredis "github.com/redis/go-redis/v9"

	coreerrors "zyad.cloud/internal/core/errors"
	"zyad.cloud/internal/core/middleware"
	permissionmiddleware "zyad.cloud/internal/core/permission/middleware"
	coretenant "zyad.cloud/internal/core/tenant"
)

type fakeChecker struct{ allowed map[string]bool }

func (f fakeChecker) Can(_ context.Context, _ string, perms []string) error {
	for _, p := range perms {
		if !f.allowed[p] {
			return coreerrors.New("FORBIDDEN", "forbidden", http.StatusForbidden)
		}
	}
	return nil
}

type fakeCounter struct{ n int64 }

func (f *fakeCounter) Incr(ctx context.Context, _ string) *goredis.IntCmd {
	f.n++
	cmd := goredis.NewIntCmd(ctx)
	cmd.SetVal(f.n)
	return cmd
}
func (f *fakeCounter) Expire(ctx context.Context, _ string, _ time.Duration) *goredis.BoolCmd {
	cmd := goredis.NewBoolCmd(ctx)
	cmd.SetVal(true)
	return cmd
}

type fakeSvc struct{ testCalls int }

func (f *fakeSvc) ListTransports(context.Context) ([]TransportResponse, error) {
	return []TransportResponse{{ID: "t1", Name: "Utama", HasPassword: true}}, nil
}
func (f *fakeSvc) CreateTransport(context.Context, TransportRequest, AuditContext) (TransportResponse, error) {
	return TransportResponse{ID: "t1", HasPassword: true}, nil
}
func (f *fakeSvc) UpdateTransport(context.Context, string, TransportRequest, AuditContext) (TransportResponse, error) {
	return TransportResponse{ID: "t1", HasPassword: true}, nil
}
func (f *fakeSvc) SendTransportTest(context.Context, string, string, string, string) (TestResult, error) {
	f.testCalls++
	return TestResult{Status: "ok"}, nil
}
func (f *fakeSvc) ListSenders(context.Context) ([]CategorySenderItem, error) {
	return []CategorySenderItem{{Category: "billing", Label: "Tagihan", EffectiveSource: "env"}}, nil
}
func (f *fakeSvc) SaveSender(context.Context, string, SenderRequest, AuditContext) (SenderResponse, error) {
	return SenderResponse{Category: "billing"}, nil
}
func (f *fakeSvc) SendCategoryTest(context.Context, string, string, string) (TestResult, error) {
	f.testCalls++
	return TestResult{Status: "ok"}, nil
}

func newTestRouter(t *testing.T, allowed map[string]bool, counter middleware.RateCounter) (*gin.Engine, *fakeSvc) {
	t.Helper()
	return newTestRouterOrg(t, coretenant.OrganizationTypePlatform, allowed, counter)
}

func newTestRouterOrg(t *testing.T, orgType coretenant.OrganizationType, allowed map[string]bool, counter middleware.RateCounter) (*gin.Engine, *fakeSvc) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	tc, err := coretenant.NewVerifiedContext(coretenant.VerifiedContextInput{
		OrganizationID: "org-1", OrganizationSlug: "platform", OrganizationType: orgType,
		OrganizationStatus: coretenant.OrganizationStatusActive, ResolutionSource: coretenant.ResolutionSourceInternal,
		DataPlacement: coretenant.DataPlacementShared,
	})
	if err != nil {
		t.Fatal(err)
	}
	r := gin.New()
	g := r.Group("/", func(c *gin.Context) {
		permissionmiddleware.SetUserID(c, "user-1")
		c.Set(middleware.AuthenticatedUserContextKey, middleware.AuthenticatedUser{ID: "user-1", Email: "admin@example.test"})
		middleware.SetTenantContext(c, tc)
		c.Next()
	})
	svc := &fakeSvc{}
	NewHandler(svc, fakeChecker{allowed: allowed}, counter).RegisterRoutes(g)
	return r, svc
}

func do(r *gin.Engine, method, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

var readRoutes = [][2]string{
	{"GET", "/platform/mail/transports"},
	{"GET", "/platform/mail/senders"},
}

var writeRoutes = [][3]string{
	{"POST", "/platform/mail/transports", `{}`},
	{"PUT", "/platform/mail/transports/t1", `{}`},
	{"POST", "/platform/mail/transports/t1/test", `{}`},
	{"PUT", "/platform/mail/senders/billing", `{}`},
	{"POST", "/platform/mail/senders/billing/test", `{}`},
}

func TestMailRoutesRequireReadPermission(t *testing.T) {
	r, _ := newTestRouter(t, map[string]bool{}, nil)
	for _, rt := range readRoutes {
		if w := do(r, rt[0], rt[1], ""); w.Code != http.StatusForbidden {
			t.Fatalf("%s %s without perm = %d", rt[0], rt[1], w.Code)
		}
	}
	r, _ = newTestRouter(t, map[string]bool{"platform.mail.sender.read": true}, nil)
	for _, rt := range readRoutes {
		if w := do(r, rt[0], rt[1], ""); w.Code != http.StatusOK {
			t.Fatalf("%s %s with read = %d", rt[0], rt[1], w.Code)
		}
	}
}

func TestMailWriteRoutesRequireManage(t *testing.T) {
	r, _ := newTestRouter(t, map[string]bool{"platform.mail.sender.read": true}, nil)
	for _, rt := range writeRoutes {
		if w := do(r, rt[0], rt[1], rt[2]); w.Code != http.StatusForbidden {
			t.Fatalf("%s %s with read only = %d", rt[0], rt[1], w.Code)
		}
	}
	r, _ = newTestRouter(t, map[string]bool{"platform.mail.sender.manage": true}, nil)
	wantCreated := map[string]int{"POST /platform/mail/transports": http.StatusCreated}
	for _, rt := range writeRoutes {
		want := http.StatusOK
		if v, ok := wantCreated[rt[0]+" "+rt[1]]; ok {
			want = v
		}
		if w := do(r, rt[0], rt[1], rt[2]); w.Code != want {
			t.Fatalf("%s %s with manage = %d, want %d", rt[0], rt[1], w.Code, want)
		}
	}
}

func TestTransportResponseNeverContainsPassword(t *testing.T) {
	r, _ := newTestRouter(t, map[string]bool{"platform.mail.sender.read": true, "platform.mail.sender.manage": true}, nil)
	for _, w := range []*httptest.ResponseRecorder{
		do(r, "GET", "/platform/mail/transports", ""),
		do(r, "POST", "/platform/mail/transports", `{"password":"x"}`),
		do(r, "PUT", "/platform/mail/transports/t1", `{"password":"x"}`),
	} {
		var body map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		raw := w.Body.String()
		if strings.Contains(raw, `"password"`) || strings.Contains(raw, "password_encrypted") || !strings.Contains(raw, `"has_password":true`) {
			t.Fatalf("body = %s", raw)
		}
	}
}

func TestTestEndpointRateLimited(t *testing.T) {
	r, svc := newTestRouter(t, map[string]bool{"platform.mail.sender.manage": true}, &fakeCounter{})
	for i := 1; i <= 5; i++ {
		if w := do(r, "POST", "/platform/mail/transports/t1/test", `{}`); w.Code != http.StatusOK {
			t.Fatalf("call %d = %d", i, w.Code)
		}
	}
	w := do(r, "POST", "/platform/mail/transports/t1/test", `{}`)
	if w.Code != http.StatusTooManyRequests || !strings.Contains(w.Body.String(), "RATE_LIMITED") {
		t.Fatalf("call 6 = %d %s", w.Code, w.Body.String())
	}
	if svc.testCalls != 5 {
		t.Fatalf("service called %d times", svc.testCalls)
	}
}

func TestTestEndpointAcceptsEmptyBody(t *testing.T) {
	r, _ := newTestRouter(t, map[string]bool{"platform.mail.sender.manage": true}, nil)
	req := httptest.NewRequest("POST", "/platform/mail/senders/billing/test", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("code = %d %s", w.Code, w.Body.String())
	}
}

func TestMailRoutesRejectNonPlatformTenant(t *testing.T) {
	r, _ := newTestRouterOrg(t, coretenant.OrganizationTypeCustomer,
		map[string]bool{"platform.mail.sender.read": true, "platform.mail.sender.manage": true}, nil)
	for _, rt := range readRoutes {
		if w := do(r, rt[0], rt[1], ""); w.Code != http.StatusForbidden {
			t.Fatalf("%s %s = %d", rt[0], rt[1], w.Code)
		}
	}
	for _, rt := range writeRoutes {
		if w := do(r, rt[0], rt[1], rt[2]); w.Code != http.StatusForbidden {
			t.Fatalf("%s %s = %d", rt[0], rt[1], w.Code)
		}
	}
}
