package handler

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	permissionmiddleware "zyad.cloud/internal/core/permission/middleware"
	coretenant "zyad.cloud/internal/core/tenant"
	"zyad.cloud/internal/modules/receivable/domain"
	"zyad.cloud/internal/modules/receivable/service"
)

type fakeIdentitySource struct {
	id service.EmailIdentity
	ok bool
}

func (f fakeIdentitySource) EmailIdentity(context.Context, coretenant.Scope) (service.EmailIdentity, bool) {
	return f.id, f.ok
}

func settingsRouter(t *testing.T, opts ...SettingsHandlerOption) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	tc, err := coretenant.NewVerifiedContext(coretenant.VerifiedContextInput{
		OrganizationID: "11111111-1111-1111-1111-111111111111", OrganizationSlug: "a", OrganizationType: coretenant.OrganizationTypeCustomer,
		OrganizationStatus: coretenant.OrganizationStatusActive, MembershipID: "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa", MembershipStatus: "active",
		MembershipVersion: 1, ResolutionSource: coretenant.ResolutionSourceSession, DataPlacement: coretenant.DataPlacementShared,
	})
	if err != nil {
		t.Fatal(err)
	}
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Request = c.Request.WithContext(coretenant.WithContext(c.Request.Context(), tc))
		permissionmiddleware.SetUserID(c, "u1")
		c.Next()
	})
	svc := service.NewSettingsService(&memSettingsRepo{s: domain.Settings{InvoiceLeadDays: 7, PaymentTermsDays: 7, DefaultChannels: []string{"email"}}}, noMembers{})
	NewSettingsHandler(svc, opts...).RegisterRoutes(r.Group("/app/receivable"), grant("invoice.read", "receivable.settings"))
	return r
}

func TestSettingsGetIncludesPlatformEmailSender(t *testing.T) {
	r := settingsRouter(t, WithEmailIdentity(fakeIdentitySource{
		id: service.EmailIdentity{FromEmail: "billing@example.test", FromName: "Tagihan", ReplyToEmail: "reply@example.test"}, ok: true,
	}))
	for _, tc := range []struct{ method, body string }{
		{http.MethodGet, ""},
		{http.MethodPut, `{"invoice_lead_days":7,"payment_terms_days":7,"default_channels":["email"]}`},
	} {
		w := call(r, tc.method, base("/settings"), tc.body)
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"from_email":"billing@example.test"`) ||
			!strings.Contains(w.Body.String(), `"from_name":"Tagihan"`) || !strings.Contains(w.Body.String(), `"reply_to_email":"reply@example.test"`) {
			t.Fatalf("%s = %d %s", tc.method, w.Code, w.Body)
		}
	}
}

func TestSettingsGetPlatformEmailSenderNullByDefault(t *testing.T) {
	for _, r := range []*gin.Engine{
		settingsRouter(t),
		settingsRouter(t, WithEmailIdentity(fakeIdentitySource{ok: false})),
	} {
		w := call(r, http.MethodGet, base("/settings"), "")
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"platform_email_sender":null`) {
			t.Fatalf("get = %d %s", w.Code, w.Body)
		}
	}
}
