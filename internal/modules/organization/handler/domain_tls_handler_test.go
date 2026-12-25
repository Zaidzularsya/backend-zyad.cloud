package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/jackc/pgx/v5"

	"zyad.cloud/internal/modules/organization/model"
	"zyad.cloud/internal/modules/organization/repository"
)

type fakeDomainTLSStore struct {
	resolved map[string]repository.ResolvedDomain
}

func (f fakeDomainTLSStore) ResolveActiveHost(_ context.Context, host string) (repository.ResolvedDomain, error) {
	if r, ok := f.resolved[host]; ok {
		return r, nil
	}
	return repository.ResolvedDomain{}, pgx.ErrNoRows
}

func TestDomainTLSHandlerAllowSecurity(t *testing.T) {
	gin.SetMode(gin.TestMode)
	activeOrg := model.Organization{ID: "org-1", Status: "active"}
	suspendedOrg := model.Organization{ID: "org-2", Status: "suspended"}
	store := fakeDomainTLSStore{
		resolved: map[string]repository.ResolvedDomain{
			"toko.example.com": {
				Domain:       model.OrganizationDomain{Type: model.DomainTypeCustom, CanonicalHost: "toko.example.com", Status: model.DomainStatusActive},
				Organization: activeOrg,
			},
			"pending.example.com": {
				Domain:       model.OrganizationDomain{Type: model.DomainTypeCustom, CanonicalHost: "pending.example.com", Status: model.DomainStatusPending},
				Organization: activeOrg,
			},
			"suspended.example.com": {
				Domain:       model.OrganizationDomain{Type: model.DomainTypeCustom, CanonicalHost: "suspended.example.com", Status: model.DomainStatusActive},
				Organization: suspendedOrg,
			},
			"sub.zyad.online": {
				Domain:       model.OrganizationDomain{Type: model.DomainTypeSubdomain, CanonicalHost: "sub.zyad.online", Status: model.DomainStatusActive},
				Organization: activeOrg,
			},
		},
	}

	r := gin.New()
	NewDomainTLSHandler(store, "zyad.online", "secret-ask-token").RegisterRoutes(r.Group("/api/v1"))

	do := func(remoteAddr, token, domain string) int {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/internal/domains/allow?domain="+domain, nil)
		req.RemoteAddr = remoteAddr
		if token != "" {
			req.Header.Set("X-Domain-Ask-Token", token)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w.Code
	}

	if got := do("127.0.0.1:41234", "secret-ask-token", "toko.example.com"); got != http.StatusOK {
		t.Fatalf("active custom domain from loopback = %d, want 200", got)
	}
	if got := do("203.0.113.10:41234", "secret-ask-token", "toko.example.com"); got != http.StatusForbidden {
		t.Fatalf("non-loopback request = %d, want 403", got)
	}
	// Proxied loopback request carrying X-Forwarded-For must also be refused.
	req := httptest.NewRequest(http.MethodGet, "/api/v1/internal/domains/allow?domain=toko.example.com", nil)
	req.RemoteAddr = "127.0.0.1:41234"
	req.Header.Set("X-Domain-Ask-Token", "secret-ask-token")
	req.Header.Set("X-Forwarded-For", "203.0.113.10")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusForbidden {
		t.Fatalf("proxied loopback with X-Forwarded-For = %d, want 403", w.Code)
	}
	if got := do("127.0.0.1:41234", "wrong", "toko.example.com"); got != http.StatusUnauthorized {
		t.Fatalf("bad token = %d, want 401", got)
	}
	if got := do("127.0.0.1:41234", "secret-ask-token", "pending.example.com"); got != http.StatusNotFound {
		t.Fatalf("pending custom domain = %d, want 404", got)
	}
	if got := do("127.0.0.1:41234", "secret-ask-token", "suspended.example.com"); got != http.StatusNotFound {
		t.Fatalf("suspended org custom domain = %d, want 404", got)
	}
	if got := do("127.0.0.1:41234", "secret-ask-token", "sub.zyad.online"); got != http.StatusForbidden {
		t.Fatalf("platform subdomain = %d, want 403", got)
	}
	if got := do("127.0.0.1:41234", "secret-ask-token", "unknown.example.com"); got != http.StatusNotFound {
		t.Fatalf("unregistered domain = %d, want 404", got)
	}
	if got := do("127.0.0.1:41234", "secret-ask-token", "127.0.0.1"); got != http.StatusBadRequest {
		t.Fatalf("IP literal = %d, want 400", got)
	}
}
