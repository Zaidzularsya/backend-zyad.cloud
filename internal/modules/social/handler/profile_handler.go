package handler

import (
	"context"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	coreerrors "zyad.cloud/internal/core/errors"
	corehttp "zyad.cloud/internal/core/http"
	"zyad.cloud/internal/core/middleware"
	"zyad.cloud/internal/modules/social/domain"
	"zyad.cloud/internal/modules/social/service"
)

// ProfileAPI is the profile use case (service.ProfileService).
type ProfileAPI interface {
	Get(ctx context.Context, viewerID, targetID string) (service.ProfileDTO, error)
	GetByUsername(ctx context.Context, viewerID, username string) (service.ProfileDTO, error)
	ListUserPosts(ctx context.Context, viewerID, targetID, cursor string, limit int) (service.FeedPage, error)
	SearchUsers(ctx context.Context, viewerID, q string) ([]domain.UserSummary, error)
}

// User search: 30 requests per minute per user; the per-IP bucket allows
// several users behind one NAT.
const (
	searchUserLimit = 30
	searchWindow    = time.Minute
	searchIPFactor  = 3
	searchMinRunes  = 2
	searchMaxRunes  = 100
)

// usernamePattern bounds what may reach the database as a username lookup.
var usernamePattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,100}$`)

// ProfileHandler serves public profiles; mounted only when SOCIAL_FEED_ENABLED is true.
type ProfileHandler struct {
	svc     ProfileAPI
	share   *service.ShareLinks
	counter middleware.RateCounter
}

// WithSearchRateLimit enables the user-search rate limit (nil counter, e.g.
// no Redis, disables it; nil-safe like WithShareLinks).
func (h *ProfileHandler) WithSearchRateLimit(counter middleware.RateCounter) *ProfileHandler {
	if h != nil {
		h.counter = counter
	}
	return h
}

// WithShareLinks enables share_url on profiles and their posts (nil-safe, see FeedHandler).
func (h *ProfileHandler) WithShareLinks(l *service.ShareLinks) *ProfileHandler {
	if h != nil {
		h.share = l
	}
	return h
}

func NewProfileHandler(svc ProfileAPI) *ProfileHandler { return &ProfileHandler{svc: svc} }

// RegisterRoutes mounts on the protected group (auth, no tenant middleware).
func (h *ProfileHandler) RegisterRoutes(protected *gin.RouterGroup) {
	perIP := middleware.RateLimit(h.counter, "rl:social:usersearch:ip:", searchIPFactor*searchUserLimit, searchWindow,
		func(c *gin.Context) string { return c.ClientIP() })
	perUser := middleware.RateLimit(h.counter, "rl:social:usersearch:user:", searchUserLimit, searchWindow,
		func(c *gin.Context) string {
			if user, ok := middleware.AuthenticatedUserFromContext(c); ok && user.ID != "" {
				return user.ID
			}
			return "unknown"
		})
	protected.GET("/social/users/search", perIP, perUser, h.Search)
	protected.GET("/social/users/by-username/:username", h.GetByUsername)
	protected.GET("/social/users/:id", h.Get)
	protected.GET("/social/users/:id/posts", h.ListPosts)
}

func (h *ProfileHandler) Get(c *gin.Context) {
	user, id, ok := relationTarget(c, "get social profile")
	if !ok {
		return
	}
	p, err := h.svc.Get(c.Request.Context(), user.ID, id)
	if err != nil {
		failSocial(c, "get social profile", err)
		return
	}
	corehttp.OK(c, "success", toProfileResponse(p, newShareCtx(c, h.share, user.ID)))
}

func (h *ProfileHandler) GetByUsername(c *gin.Context) {
	user, ok := requireUser(c)
	if !ok {
		return
	}
	username := c.Param("username")
	if !usernamePattern.MatchString(username) {
		failSocial(c, "get social profile by username", domain.ErrSocialUserNotFound)
		return
	}
	p, err := h.svc.GetByUsername(c.Request.Context(), user.ID, username)
	if err != nil {
		failSocial(c, "get social profile by username", err)
		return
	}
	corehttp.OK(c, "success", toProfileResponse(p, newShareCtx(c, h.share, user.ID)))
}

func (h *ProfileHandler) ListPosts(c *gin.Context) {
	user, id, ok := relationTarget(c, "list social user posts")
	if !ok {
		return
	}
	page, err := h.svc.ListUserPosts(c.Request.Context(), user.ID, id, c.Query("cursor"), queryLimit(c))
	if err != nil {
		failSocial(c, "list social user posts", err)
		return
	}
	corehttp.OK(c, "success", toFeedPageResponse(page, newShareCtx(c, h.share, user.ID)))
}

type userSearchResponse struct {
	Items []userSummaryResponse `json:"items"`
}

// Search finds users by name/username for the "new message" picker.
func (h *ProfileHandler) Search(c *gin.Context) {
	user, ok := requireUser(c)
	if !ok {
		return
	}
	q := strings.TrimSpace(c.Query("q"))
	if n := utf8.RuneCountInString(q); n < searchMinRunes || n > searchMaxRunes {
		corehttp.Fail(c, coreerrors.New("VALIDATION_ERROR", "Kata kunci pencarian harus 2 sampai 100 karakter.", http.StatusUnprocessableEntity))
		return
	}
	users, err := h.svc.SearchUsers(c.Request.Context(), user.ID, q)
	if err != nil {
		failSocial(c, "search social users", err)
		return
	}
	items := make([]userSummaryResponse, 0, len(users))
	for _, u := range users {
		items = append(items, userSummaryResponse{ID: u.ID, Name: u.Name, Username: u.Username, AvatarURL: u.AvatarURL, FollowedByMe: u.FollowedByMe})
	}
	corehttp.OK(c, "success", userSearchResponse{Items: items})
}
