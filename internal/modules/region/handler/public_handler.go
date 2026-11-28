package handler

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	coreerrors "zyad.cloud/internal/core/errors"
	corehttp "zyad.cloud/internal/core/http"
	"zyad.cloud/internal/core/middleware"
	"zyad.cloud/internal/modules/region/domain"
	"zyad.cloud/internal/modules/region/service"
)

const (
	// regionIPLimitPerMinute is shared by the three public region routes.
	regionIPLimitPerMinute = 120
	maxTextFieldRunes      = 100
	minSearchQueryRunes    = 3
	cacheControlReference  = "public, max-age=86400"
)

// regionCodePattern: dotted Kemendagri code down to district level (32, 32.16, 32.16.09).
var regionCodePattern = regexp.MustCompile(`^[0-9]{2}(\.[0-9]{2}){0,2}$`)

// PublicRegions is the subset of the region service served without login.
type PublicRegions interface {
	Children(ctx context.Context, parentCode string) ([]domain.Region, error)
	Search(ctx context.Context, q string, level domain.Level, limit int) ([]service.RegionWithAncestors, error)
	Resolve(ctx context.Context, in service.ResolveInput) (service.ResolveResult, error)
}

// PublicHandler serves region browse, search and geocoder-name resolve. Resolve bodies
// (place names derived from the user's GPS position) are never logged or stored.
type PublicHandler struct {
	svc     PublicRegions
	counter middleware.RateCounter
}

func NewPublicHandler(svc PublicRegions, counter middleware.RateCounter) *PublicHandler {
	return &PublicHandler{svc: svc, counter: counter}
}

// RegisterRoutes mounts on the plain api group (no auth, no tenant host).
func (h *PublicHandler) RegisterRoutes(api *gin.RouterGroup) {
	g := api.Group("/public/regions",
		middleware.RateLimit(h.counter, "rl:region:ip:", regionIPLimitPerMinute, time.Minute, func(c *gin.Context) string { return c.ClientIP() }),
	)
	g.GET("", h.Children)
	g.GET("/search", h.Search)
	g.POST("/resolve", h.Resolve)
}

type regionItem struct {
	Code         string  `json:"code"`
	ParentCode   *string `json:"parent_code"`
	Level        string  `json:"level"`
	Name         string  `json:"name"`
	RegencyKind  *string `json:"regency_kind"`
	RegencyName  *string `json:"regency_name"`
	ProvinceName *string `json:"province_name"`
}

type resolveCandidate struct {
	regionItem
	Score float64 `json:"score"`
}

type resolveResponse struct {
	Status     string             `json:"status"`
	Candidates []resolveCandidate `json:"candidates"`
}

func nullable(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func toItem(r service.RegionWithAncestors) regionItem {
	return regionItem{
		Code:         r.Code,
		ParentCode:   nullable(r.ParentCode),
		Level:        string(r.Level),
		Name:         r.Name,
		RegencyKind:  nullable(r.RegencyKind),
		RegencyName:  nullable(r.RegencyName),
		ProvinceName: nullable(r.ProvinceName),
	}
}

// sanitizeText applies the public-input rules: reject over-long raw input, then drop
// invalid UTF-8 and NUL bytes. ok=false means the value is too long.
func sanitizeText(raw string) (string, bool) {
	if utf8.RuneCountInString(raw) > maxTextFieldRunes {
		return "", false
	}
	s := strings.ReplaceAll(strings.ToValidUTF8(raw, ""), "\x00", "")
	return strings.TrimSpace(s), true
}

func validationError(c *gin.Context, msg string) {
	corehttp.Fail(c, coreerrors.New("VALIDATION_ERROR", msg, http.StatusUnprocessableEntity))
}

func internalError(c *gin.Context, op string, err error) {
	// Only the operation and the error are logged, never request input.
	slog.ErrorContext(c.Request.Context(), "region request failed", "op", op, "error", err)
	corehttp.Fail(c, coreerrors.New("INTERNAL_ERROR", "internal server error", http.StatusInternalServerError))
}

// Children lists active direct children of ?parent= (provinces when absent).
func (h *PublicHandler) Children(c *gin.Context) {
	parent := strings.TrimSpace(c.Query("parent"))
	if parent != "" && !regionCodePattern.MatchString(parent) {
		validationError(c, "parent harus berupa kode wilayah.")
		return
	}
	regions, err := h.svc.Children(c.Request.Context(), parent)
	if err != nil {
		internalError(c, "list child regions", err)
		return
	}
	items := make([]regionItem, 0, len(regions))
	for _, r := range regions {
		items = append(items, toItem(service.RegionWithAncestors{Region: r}))
	}
	c.Header("Cache-Control", cacheControlReference)
	corehttp.OK(c, "success", items)
}

func (h *PublicHandler) Search(c *gin.Context) {
	q, ok := sanitizeText(c.Query("q"))
	if !ok {
		validationError(c, "q maksimal 100 karakter.")
		return
	}
	if utf8.RuneCountInString(q) < minSearchQueryRunes {
		validationError(c, "q minimal 3 karakter.")
		return
	}
	level := domain.Level(c.DefaultQuery("level", string(domain.LevelDistrict)))
	switch level {
	case domain.LevelProvince, domain.LevelRegency, domain.LevelDistrict:
	default:
		validationError(c, "level harus province, regency, atau district.")
		return
	}
	limit := 0
	if raw := c.Query("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 {
			validationError(c, "limit harus bilangan bulat positif.")
			return
		}
		limit = n
	}

	regions, err := h.svc.Search(c.Request.Context(), q, level, limit)
	if err != nil {
		internalError(c, "search regions", err)
		return
	}
	items := make([]regionItem, 0, len(regions))
	for _, r := range regions {
		items = append(items, toItem(r))
	}
	c.Header("Cache-Control", cacheControlReference)
	corehttp.OK(c, "success", items)
}

// maxResolveBodyBytes caps a resolve body: three fields of at most 100 runes fit
// many times over, and the decoder never reads an unbounded body.
const maxResolveBodyBytes = 4 << 10

type resolveRequest struct {
	Province string `json:"province"`
	Regency  string `json:"regency"`
	District string `json:"district"`
}

// Resolve matches geocoder place names to districts. Responses are never cached.
func (h *PublicHandler) Resolve(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxResolveBodyBytes)
	var req resolveRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			// Same convention as the public landing form submit.
			corehttp.Fail(c, coreerrors.New("VALIDATION_ERROR", "Body maksimal 4 KB.", http.StatusRequestEntityTooLarge))
			return
		}
		// Fixed message: decoder errors must not echo request content.
		validationError(c, "Body harus JSON {province?, regency?, district}.")
		return
	}
	var in service.ResolveInput
	for _, f := range []struct {
		raw *string
		dst *string
	}{{&req.Province, &in.Province}, {&req.Regency, &in.Regency}, {&req.District, &in.District}} {
		v, ok := sanitizeText(*f.raw)
		if !ok {
			validationError(c, "Setiap field maksimal 100 karakter.")
			return
		}
		*f.dst = v
	}
	if in.District == "" {
		validationError(c, "district wajib diisi.")
		return
	}

	res, err := h.svc.Resolve(c.Request.Context(), in)
	if err != nil {
		internalError(c, "resolve region", err)
		return
	}
	out := resolveResponse{Status: res.Status, Candidates: make([]resolveCandidate, 0, len(res.Candidates))}
	for _, cand := range res.Candidates {
		out.Candidates = append(out.Candidates, resolveCandidate{regionItem: toItem(cand.RegionWithAncestors), Score: cand.Score})
	}
	corehttp.OK(c, "success", out)
}
