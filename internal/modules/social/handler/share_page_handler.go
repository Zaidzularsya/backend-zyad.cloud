package handler

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"zyad.cloud/internal/core/businesstime"
	"zyad.cloud/internal/core/middleware"
	"zyad.cloud/internal/modules/social/domain"
	"zyad.cloud/internal/modules/social/service"
	"zyad.cloud/internal/modules/social/sharepage"
	"zyad.cloud/internal/platform/firsttouch"
)

const (
	shareRateLimitPerMinute = 120
	shareCardExcerptRunes   = 100
	shareDescriptionRunes   = 160

	shareCacheShared  = "public, max-age=60"
	shareCachePrivate = "private, no-store"
	shareCacheOGImage = "public, max-age=300"
	shareCacheAsset   = "public, max-age=86400"

	shareCSP = "default-src 'none'; img-src 'self' https:; style-src 'unsafe-inline'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"

	defaultOGPath = "/r/_assets/og-default.png"
)

var shareMonths = [...]string{"Jan", "Feb", "Mar", "Apr", "Mei", "Jun", "Jul", "Agu", "Sep", "Okt", "Nov", "Des"}

// SharePages is what the share pages read (service.ShareService).
type SharePages interface {
	Post(ctx context.Context, postID string) (service.PostDTO, error)
	Trending(ctx context.Context, excludePostID string) ([]service.PostDTO, error)
	Profile(ctx context.Context, username string) (service.ProfileDTO, []service.PostDTO, error)
	Tenant(ctx context.Context, slug string) (service.PublicPageDTO, []service.PostDTO, error)
}

// VisitRecorder records a landing visit (service.AttributionService).
type VisitRecorder interface {
	RecordVisit(ctx context.Context, in service.VisitInput) error
}

// SharePageConfig: BaseURL is the canonical origin (no trailing slash needed);
// every absolute URL on the pages is built from it, never from the Host header.
type SharePageConfig struct {
	BaseURL    string
	AndroidURL string
	IOSURL     string
	Log        *slog.Logger
}

// SharePageHandler serves the server-rendered public pages /p /u /t /r.
type SharePageHandler struct {
	svc      SharePages
	visits   VisitRecorder
	renderer *sharepage.Renderer
	counter  middleware.RateCounter
	cfg      SharePageConfig
}

func NewSharePageHandler(svc SharePages, visits VisitRecorder, r *sharepage.Renderer, counter middleware.RateCounter, cfg SharePageConfig) *SharePageHandler {
	cfg.BaseURL = strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	return &SharePageHandler{svc: svc, visits: visits, renderer: r, counter: counter, cfg: cfg}
}

// RegisterRoutes mounts the pages on the engine root (outside /api/v1).
func (h *SharePageHandler) RegisterRoutes(r gin.IRouter) {
	g := r.Group("", middleware.RateLimit(h.counter, "rl:share:ip:", shareRateLimitPerMinute, time.Minute,
		func(c *gin.Context) string { return c.ClientIP() }))
	g.GET("/p/:id", h.Post)
	g.GET("/p/:id/og-image", h.PostOGImage)
	g.GET("/u/:username", h.Profile)
	g.GET("/t/:slug", h.Tenant)
	g.GET("/r/_assets/og-default.png", h.DefaultOGImage)
	g.GET("/r/:code", h.Referral)
}

// shareQuery is the attribution context of one request.
type shareQuery struct {
	// ref is a well-formed code candidate ("" when absent or too long to be one).
	ref string
	// hasRef is true when the request carried any ref; it decides caching.
	hasRef  bool
	channel string
}

func (h *SharePageHandler) query(c *gin.Context, pathRef string) shareQuery {
	raw := pathRef
	if raw == "" {
		raw = c.Query("ref")
	}
	raw = strings.TrimSpace(strings.ToValidUTF8(raw, ""))
	q := shareQuery{hasRef: raw != "", channel: sharepage.NormalizeChannel(c.Query("utm_source"))}
	// A referral code is ReferralCodeLength characters; anything longer cannot
	// match and must not end up in links, the cookie or the database.
	if utf8.RuneCountInString(raw) <= domain.ReferralCodeLength {
		q.ref = raw
	}
	return q
}

// link builds an absolute internal URL that carries ref and utm_source along.
func (h *SharePageHandler) link(path string, q shareQuery) string {
	v := url.Values{}
	if q.ref != "" {
		v.Set("ref", q.ref)
	}
	if q.channel != "" {
		v.Set("utm_source", q.channel)
	}
	out := h.cfg.BaseURL + path
	if len(v) > 0 {
		out += "?" + v.Encode()
	}
	return out
}

func (h *SharePageHandler) cta() sharepage.CTA {
	v := url.Values{"intent": {"social"}, "redirect": {"/selamat-datang"}}
	return sharepage.CTA{
		HomeURL:     h.cfg.BaseURL,
		RegisterURL: h.cfg.BaseURL + "/auth/register?" + v.Encode(),
		LoginURL:    h.cfg.BaseURL + "/auth/login",
		AndroidURL:  h.cfg.AndroidURL,
		IOSURL:      h.cfg.IOSURL,
	}
}

func setShareHeaders(c *gin.Context) {
	c.Header("Content-Security-Policy", shareCSP)
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Referrer-Policy", "strict-origin-when-cross-origin")
}

// attribute sets the first-touch cookie and records the visit. Neither can fail
// the page.
func (h *SharePageHandler) attribute(c *gin.Context, q shareQuery, postID string) {
	if q.ref == "" {
		return
	}
	postID = domain.NormalizePostID(postID)
	if raw, err := c.Cookie(firsttouch.CookieName); err != nil {
		h.setCookie(c, q, postID)
	} else if _, ok := firsttouch.Decode(raw); !ok {
		h.setCookie(c, q, postID)
	}
	ua := c.GetHeader("User-Agent")
	if sharepage.IsCrawler(ua) {
		return
	}
	if err := h.visits.RecordVisit(c.Request.Context(), service.VisitInput{
		Code: q.ref, Channel: q.channel, PostID: postID, IP: c.ClientIP(), UserAgent: ua,
	}); err != nil {
		h.cfg.Log.Warn("share page: record visit failed", "error", err)
	}
}

func (h *SharePageHandler) setCookie(c *gin.Context, q shareQuery, postID string) {
	http.SetCookie(c.Writer, &http.Cookie{
		Name:  firsttouch.CookieName,
		Value: firsttouch.Encode(firsttouch.Value{Code: q.ref, Channel: q.channel, PostID: postID, FirstSeenAt: time.Now()}),
		Path:  "/", MaxAge: int(firsttouch.MaxAge / time.Second),
		// SameSite=None, not Lax: Google's redirect-mode sign-in submits a cross-site
		// top-level POST to /auth/google/callback, and a Lax cookie is not sent on
		// that request, so the attribution would always be lost. The value is
		// non-sensitive and re-validated server-side.
		Secure: true, HttpOnly: false, SameSite: http.SameSiteNoneMode,
	})
}

// write renders page into a buffer first so a template error becomes a plain 500.
func (h *SharePageHandler) write(c *gin.Context, status int, q shareQuery, page any) {
	var buf bytes.Buffer
	if err := h.renderer.Render(&buf, page); err != nil {
		h.cfg.Log.Error("share page: render failed", "error", err)
		h.fail(c)
		return
	}
	cache := shareCacheShared
	if q.hasRef {
		cache = shareCachePrivate
	}
	c.Header("Cache-Control", cache)
	c.Data(status, "text/html; charset=utf-8", buf.Bytes())
}

func (h *SharePageHandler) fail(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	c.Data(http.StatusInternalServerError, "text/plain; charset=utf-8", []byte("Terjadi kesalahan. Coba lagi nanti."))
}

func (h *SharePageHandler) trending(c *gin.Context, q shareQuery, exclude string) []sharepage.Card {
	posts, err := h.svc.Trending(c.Request.Context(), exclude)
	if err != nil {
		h.cfg.Log.Warn("share page: trending failed", "error", err)
		return nil
	}
	return h.cards(posts, q)
}

func (h *SharePageHandler) notFound(c *gin.Context, q shareQuery) {
	h.write(c, http.StatusNotFound, q, sharepage.NotFoundPage{
		Meta: sharepage.Meta{
			Title:       "Konten tidak tersedia - Zyad",
			Description: "Tautan ini salah, atau isinya sudah tidak bisa dilihat.",
			ImageURL:    h.cfg.BaseURL + defaultOGPath,
			NoIndex:     true,
		},
		CTA:      h.cta(),
		Trending: h.trending(c, q, ""),
	})
}

func isNotFound(err error) bool {
	return errors.Is(err, domain.ErrPostNotFound) || errors.Is(err, domain.ErrSocialUserNotFound) || errors.Is(err, domain.ErrPageNotFound)
}

func (h *SharePageHandler) Post(c *gin.Context) {
	setShareHeaders(c)
	id := c.Param("id")
	q := h.query(c, "")

	post, err := h.svc.Post(c.Request.Context(), id)
	if err != nil {
		if isNotFound(err) {
			// Do not tie the visit to a post that does not exist.
			h.attribute(c, q, "")
			h.notFound(c, q)
			return
		}
		h.attribute(c, q, id)
		h.cfg.Log.Error("share page: load post failed", "error", err)
		h.fail(c)
		return
	}
	h.attribute(c, q, id)
	canonical := h.cfg.BaseURL + "/p/" + post.ID
	image := h.cfg.BaseURL + defaultOGPath
	if hasOGPhoto(post) {
		image = canonical + "/og-image"
	}
	block := h.postBlock(post, q)
	desc := excerpt(post.Body, shareDescriptionRunes)
	if desc == "" {
		desc = block.AuthorName + " membagikan sesuatu di Zyad."
	}
	h.write(c, http.StatusOK, q, sharepage.PostPage{
		Meta: sharepage.Meta{
			Title: block.AuthorName + " di Zyad", Description: desc,
			CanonicalURL: canonical, ImageURL: image, OGType: "article",
		},
		CTA:      h.cta(),
		Post:     block,
		Trending: h.trending(c, q, post.ID),
	})
}

func (h *SharePageHandler) postBlock(p service.PostDTO, q shareQuery) sharepage.PostBlock {
	b := sharepage.PostBlock{
		AuthorName: p.Author.Name, AuthorAvatarURL: httpsOnly(deref(p.Author.AvatarURL)),
		Body: p.Body, LikeCount: p.LikeCount, CommentCount: p.CommentCount,
	}
	if p.Page != nil {
		b.AuthorName, b.AuthorAvatarURL, b.PageBadge = p.Page.Name, httpsOnly(deref(p.Page.LogoURL)), true
	} else if u := deref(p.Author.Username); u != "" {
		b.AuthorUsername = u
		b.AuthorURL = h.link("/u/"+url.PathEscape(u), q)
	}
	when := p.CreatedAt
	if p.PublishedAt != nil {
		when = *p.PublishedAt
	}
	b.PublishedAt = formatWIB(when)
	for _, ph := range sharePhotos(p) {
		if u := httpsOnly(ph.URL); u != "" {
			b.Photos = append(b.Photos, sharepage.Photo{URL: u, Width: ph.Width, Height: ph.Height})
		}
	}
	return b
}

// sharePhotos is what the share page shows as images: the photos, or for a
// video post its poster (the page has no player; the app plays the video).
func sharePhotos(p service.PostDTO) []service.PhotoDTO {
	if v := p.Video; v != nil {
		return []service.PhotoDTO{{ID: v.ID, Width: v.Width, Height: v.Height, URL: v.PosterURL, ThumbURL: v.PosterURL}}
	}
	return p.Photos
}

// hasOGPhoto reports whether the post has a first photo usable as og:image; the
// post page and PostOGImage must agree on it.
func hasOGPhoto(p service.PostDTO) bool {
	photos := sharePhotos(p)
	return len(photos) > 0 && httpsOnly(photos[0].URL) != ""
}

// PostOGImage redirects to a freshly signed URL of the first photo.
func (h *SharePageHandler) PostOGImage(c *gin.Context) {
	setShareHeaders(c)
	post, err := h.svc.Post(c.Request.Context(), c.Param("id"))
	if err != nil && !isNotFound(err) {
		h.cfg.Log.Error("share page: og-image load failed", "error", err)
		h.fail(c)
		return
	}
	if err != nil || !hasOGPhoto(post) {
		c.Header("Cache-Control", shareCacheShared)
		c.Status(http.StatusNotFound)
		return
	}
	c.Header("Cache-Control", shareCacheOGImage)
	c.Redirect(http.StatusFound, sharePhotos(post)[0].URL)
}

func (h *SharePageHandler) Profile(c *gin.Context) {
	setShareHeaders(c)
	q := h.query(c, "")
	h.attribute(c, q, "")

	profile, posts, err := h.svc.Profile(c.Request.Context(), c.Param("username"))
	if err != nil {
		if isNotFound(err) {
			h.notFound(c, q)
			return
		}
		h.cfg.Log.Error("share page: load profile failed", "error", err)
		h.fail(c)
		return
	}
	username := deref(profile.Username)
	desc := excerpt(deref(profile.Bio), shareDescriptionRunes)
	if desc == "" {
		desc = fmt.Sprintf("%d pengikut · %d postingan di Zyad", profile.FollowerCount, profile.PostCount)
	}
	avatar := httpsOnly(deref(profile.AvatarURL))
	image := avatar
	if image == "" {
		image = h.cfg.BaseURL + defaultOGPath
	}
	region := ""
	if profile.Region != nil {
		region = regionLabel(*profile.Region)
	}
	h.write(c, http.StatusOK, q, sharepage.ProfilePage{
		Meta: sharepage.Meta{
			Title: fmt.Sprintf("%s (@%s) di Zyad", profile.Name, username), Description: desc,
			CanonicalURL: h.cfg.BaseURL + "/u/" + url.PathEscape(username), ImageURL: image, OGType: "profile",
		},
		CTA:  h.cta(),
		Name: profile.Name, Username: username, AvatarURL: avatar, Bio: deref(profile.Bio), Region: region,
		FollowerCount: profile.FollowerCount, PostCount: profile.PostCount,
		Posts: h.cards(posts, q),
	})
}

func (h *SharePageHandler) Tenant(c *gin.Context) {
	setShareHeaders(c)
	q := h.query(c, "")
	h.attribute(c, q, "")

	page, posts, err := h.svc.Tenant(c.Request.Context(), c.Param("slug"))
	if err != nil {
		if isNotFound(err) {
			h.notFound(c, q)
			return
		}
		h.cfg.Log.Error("share page: load tenant page failed", "error", err)
		h.fail(c)
		return
	}
	slug := page.Slug
	if slug == "" {
		slug = strings.ToLower(c.Param("slug"))
	}
	logo := httpsOnly(deref(page.LogoURL))
	image := logo
	if image == "" {
		image = h.cfg.BaseURL + defaultOGPath
	}
	areas := make([]string, 0, len(page.ServiceAreas))
	for _, a := range page.ServiceAreas {
		if l := regionLabel(a); l != "" {
			areas = append(areas, l)
		}
	}
	h.write(c, http.StatusOK, q, sharepage.TenantPage{
		Meta: sharepage.Meta{
			Title:        page.Name + " di Zyad",
			Description:  fmt.Sprintf("%s · %d pengikut di Zyad", page.Name, page.FollowerCount),
			CanonicalURL: h.cfg.BaseURL + "/t/" + url.PathEscape(slug), ImageURL: image, OGType: "website",
		},
		CTA:  h.cta(),
		Name: page.Name, LogoURL: logo, LandingURL: httpsOnly(deref(page.LandingURL)),
		Areas: areas, FollowerCount: page.FollowerCount,
		Posts: h.cards(posts, q),
	})
}

// Referral always answers 200; it never says whether the code exists.
func (h *SharePageHandler) Referral(c *gin.Context) {
	setShareHeaders(c)
	q := h.query(c, c.Param("code"))
	h.attribute(c, q, "")
	h.write(c, http.StatusOK, q, sharepage.ReferralPage{
		Meta: sharepage.Meta{
			Title:        "Diajak bergabung ke Zyad",
			Description:  "Zyad adalah tempat warga dan usaha lokal berbagi kabar di sekitar mereka. Mendaftar gratis.",
			CanonicalURL: h.cfg.BaseURL, ImageURL: h.cfg.BaseURL + defaultOGPath, OGType: "website",
		},
		CTA:      h.cta(),
		Trending: h.trending(c, q, ""),
	})
}

func (h *SharePageHandler) DefaultOGImage(c *gin.Context) {
	c.Header("Cache-Control", shareCacheAsset)
	c.Header("X-Content-Type-Options", "nosniff")
	c.Data(http.StatusOK, "image/png", sharepage.DefaultOGImage)
}

func (h *SharePageHandler) cards(posts []service.PostDTO, q shareQuery) []sharepage.Card {
	out := make([]sharepage.Card, 0, len(posts))
	for _, p := range posts {
		name := p.Author.Name
		if p.Page != nil {
			name = p.Page.Name
		}
		card := sharepage.Card{
			URL: h.link("/p/"+p.ID, q), AuthorName: name, Excerpt: excerpt(p.Body, shareCardExcerptRunes),
		}
		if photos := sharePhotos(p); len(photos) > 0 {
			card.ThumbURL = httpsOnly(photos[0].ThumbURL)
		}
		out = append(out, card)
	}
	return out
}

// excerpt collapses whitespace and cuts to max runes (never inside an emoji).
func excerpt(s string, max int) string {
	return sharepage.Truncate(strings.Join(strings.Fields(s), " "), max)
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// httpsOnly drops anything that is not an absolute https URL: the page CSP only
// allows https images, and links must never be javascript: or relative.
func httpsOnly(u string) string {
	if strings.HasPrefix(u, "https://") {
		return u
	}
	return ""
}

func regionLabel(r service.RegionNameDTO) string {
	switch {
	case r.DistrictName != "" && r.RegencyName != "":
		return r.DistrictName + ", " + r.RegencyName
	case r.DistrictName != "":
		return r.DistrictName
	default:
		return r.RegencyName
	}
}

// formatWIB renders t in business time, e.g. "2 Des 2026 14.05".
func formatWIB(t time.Time) string {
	l := t.In(businesstime.Location())
	return fmt.Sprintf("%d %s %d %02d.%02d", l.Day(), shareMonths[l.Month()-1], l.Year(), l.Hour(), l.Minute())
}
