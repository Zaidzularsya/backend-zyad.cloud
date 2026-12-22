package middleware

import (
	"net/http"
	"net/url"
	"strings"

	"github.com/gin-gonic/gin"
)

// CORSOptions restricts credentialed cross-origin requests to trusted platform
// origins so untrusted third-party sites (or arbitrary custom domains) cannot
// receive reflected Access-Control-Allow-Origin with credentials.
type CORSOptions struct {
	PlatformPrimaryDomain string
	FrontendURL           string
	AllowLocalhost        bool
}

func CORS() gin.HandlerFunc {
	return CORSWithOptions(CORSOptions{AllowLocalhost: true})
}

func CORSWithOptions(opts CORSOptions) gin.HandlerFunc {
	primary := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(opts.PlatformPrimaryDomain)), ".")
	frontendOrigin := normalizeOrigin(opts.FrontendURL)

	return func(c *gin.Context) {
		c.Header("Vary", "Origin")
		origin := strings.TrimSpace(c.GetHeader("Origin"))
		if origin != "" && isAllowedCORSOrigin(origin, primary, frontendOrigin, opts.AllowLocalhost) {
			c.Header("Access-Control-Allow-Origin", origin)
			c.Header("Access-Control-Allow-Credentials", "true")
			c.Header("Access-Control-Allow-Headers", "Content-Type, Content-Length, Accept-Encoding, X-CSRF-Token, Authorization, accept, origin, Cache-Control, X-Requested-With, X-Organization-ID, X-Org-Id, X-Tenant-ID, Idempotency-Key")
			c.Header("Access-Control-Allow-Methods", "POST, OPTIONS, GET, PUT, PATCH, DELETE")
		}

		if c.Request.Method == "OPTIONS" {
			c.AbortWithStatus(http.StatusNoContent)
			return
		}

		c.Next()
	}
}

func normalizeOrigin(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	return strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host)
}

func isAllowedCORSOrigin(origin, primaryDomain, frontendOrigin string, allowLocalhost bool) bool {
	u, err := url.Parse(origin)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return false
	}
	normalized := strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host)
	if frontendOrigin != "" && normalized == frontendOrigin {
		return true
	}
	host := strings.ToLower(u.Hostname())
	if primaryDomain != "" && (host == primaryDomain || strings.HasSuffix(host, "."+primaryDomain)) {
		return true
	}
	if allowLocalhost && (host == "localhost" || strings.HasSuffix(host, ".localhost") || host == "127.0.0.1") {
		return true
	}
	return false
}
