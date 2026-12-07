package handler

import (
	"time"

	"github.com/gin-gonic/gin"

	"zyad.cloud/internal/modules/social/domain"
	"zyad.cloud/internal/modules/social/service"
)

type createUploadRequest struct {
	ContentType string `json:"content_type"`
	SizeBytes   int64  `json:"size_bytes"`
	// Purpose is "post" (default) or "dm" (private DM photo).
	Purpose string `json:"purpose"`
}

type uploadTarget struct {
	URL       string            `json:"url"`
	Method    string            `json:"method"`
	Headers   map[string]string `json:"headers"`
	ExpiresAt time.Time         `json:"expires_at"`
}

type uploadResponse struct {
	MediaID string       `json:"media_id"`
	Upload  uploadTarget `json:"upload"`
}

type createPostRequest struct {
	Body     string   `json:"body"`
	MediaIDs []string `json:"media_ids"`
}

// editPostRequest: both fields are required (nil = missing).
type editPostRequest struct {
	Body     *string   `json:"body"`
	MediaIDs *[]string `json:"media_ids"`
}

type authorResponse struct {
	ID        string  `json:"id"`
	Name      string  `json:"name"`
	Username  *string `json:"username"`
	AvatarURL *string `json:"avatar_url"`
}

type photoResponse struct {
	ID       string `json:"id"`
	Width    int    `json:"width"`
	Height   int    `json:"height"`
	URL      string `json:"url"`
	ThumbURL string `json:"thumb_url"`
}

// videoResponse is the single video of a post (null for a photo or text post).
type videoResponse struct {
	ID         string `json:"id"`
	Width      int    `json:"width"`
	Height     int    `json:"height"`
	DurationMS int    `json:"duration_ms"`
	URL        string `json:"url"`
	PosterURL  string `json:"poster_url"`
}

// postResponse is the mobile contract of spec §6.5.
type postResponse struct {
	ID            string          `json:"id"`
	Status        string          `json:"status"`
	FailureReason *string         `json:"failure_reason"`
	Body          string          `json:"body"`
	CreatedAt     time.Time       `json:"created_at"`
	PublishedAt   *time.Time      `json:"published_at"`
	Author        authorResponse  `json:"author"`
	Photos        []photoResponse `json:"photos"`
	Video         *videoResponse  `json:"video"`
	LikeCount     int             `json:"like_count"`
	CommentCount  int             `json:"comment_count"`
	LikedByMe     bool            `json:"liked_by_me"`
	SavedByMe     bool            `json:"saved_by_me"`
	IsMine        bool            `json:"is_mine"`
	Page          *pageBadge      `json:"page"`
	// ModerationState is present only for the author (visible | hidden_pending_review).
	ModerationState string `json:"moderation_state,omitempty"`
	// ShareURL is the canonical link to the public share page of a published, publicly visible
	// post; omitted when share links are not wired, or the post is unpublished or hidden pending review.
	ShareURL string `json:"share_url,omitempty"`
	// EditedAt is set once the author has edited the post.
	EditedAt *time.Time `json:"edited_at"`
}

// shareCtx carries the share-link builder and the requester's referral code,
// resolved once per request (never per item). The zero value disables share_url.
type shareCtx struct {
	links *service.ShareLinks
	ref   string
}

// newShareCtx resolves the requester's referral code once; a nil links yields
// the zero value without touching the code store.
func newShareCtx(c *gin.Context, links *service.ShareLinks, userID string) shareCtx {
	if links == nil {
		return shareCtx{}
	}
	return shareCtx{links: links, ref: links.Ref(c.Request.Context(), userID)}
}

// pageBadge marks a post published as a tenant page; null for personal posts.
type pageBadge struct {
	OrganizationID string  `json:"organization_id"`
	Name           string  `json:"name"`
	LogoURL        *string `json:"logo_url"`
	Official       bool    `json:"official"`
}

type feedPageResponse struct {
	Items      []postResponse `json:"items"`
	NextCursor *string        `json:"next_cursor"`
}

func toPostResponse(p service.PostDTO, sc shareCtx) postResponse {
	photos := make([]photoResponse, 0, len(p.Photos))
	for _, ph := range p.Photos {
		photos = append(photos, photoResponse{ID: ph.ID, Width: ph.Width, Height: ph.Height, URL: ph.URL, ThumbURL: ph.ThumbURL})
	}
	var video *videoResponse
	if v := p.Video; v != nil {
		video = &videoResponse{ID: v.ID, Width: v.Width, Height: v.Height, DurationMS: v.DurationMS, URL: v.URL, PosterURL: v.PosterURL}
	}
	var published *time.Time
	if p.PublishedAt != nil {
		t := p.PublishedAt.UTC()
		published = &t
	}
	var badge *pageBadge
	if p.Page != nil {
		badge = &pageBadge{OrganizationID: p.Page.OrganizationID, Name: p.Page.Name, LogoURL: p.Page.LogoURL, Official: true}
	}
	shareURL := ""
	// ModerationState is only filled for the author; empty means visible.
	publiclyVisible := p.ModerationState == "" || p.ModerationState == domain.ModerationVisible
	if sc.links != nil && p.Status == domain.PostPublished && publiclyVisible {
		shareURL = sc.links.PostURL(p.ID, sc.ref)
	}
	return postResponse{
		ShareURL: shareURL,
		Page:     badge,
		ID:       p.ID, Status: p.Status, FailureReason: p.FailureReason, Body: p.Body,
		CreatedAt: p.CreatedAt.UTC(), PublishedAt: published,
		Author:          authorResponse{ID: p.Author.ID, Name: p.Author.Name, Username: p.Author.Username, AvatarURL: p.Author.AvatarURL},
		ModerationState: p.ModerationState,
		EditedAt:        utcPtr(p.EditedAt),
		Video:           video,
		Photos:          photos, LikeCount: p.LikeCount, CommentCount: p.CommentCount, LikedByMe: p.LikedByMe, SavedByMe: p.SavedByMe, IsMine: p.IsMine,
	}
}

func toFeedPageResponse(page service.FeedPage, sc shareCtx) feedPageResponse {
	items := make([]postResponse, 0, len(page.Items))
	for _, p := range page.Items {
		items = append(items, toPostResponse(p, sc))
	}
	out := feedPageResponse{Items: items}
	if page.NextCursor != "" {
		next := page.NextCursor
		out.NextCursor = &next
	}
	return out
}

func utcPtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}
