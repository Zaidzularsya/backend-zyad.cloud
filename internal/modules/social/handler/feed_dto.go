package handler

import (
	"time"

	"zyad.cloud/internal/modules/social/service"
)

type createUploadRequest struct {
	ContentType string `json:"content_type"`
	SizeBytes   int64  `json:"size_bytes"`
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
	LikeCount     int             `json:"like_count"`
	CommentCount  int             `json:"comment_count"`
	LikedByMe     bool            `json:"liked_by_me"`
	SavedByMe     bool            `json:"saved_by_me"`
	IsMine        bool            `json:"is_mine"`
	Page          *pageBadge      `json:"page"`
	// ModerationState is present only for the author (visible | hidden_pending_review).
	ModerationState string `json:"moderation_state,omitempty"`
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

func toPostResponse(p service.PostDTO) postResponse {
	photos := make([]photoResponse, 0, len(p.Photos))
	for _, ph := range p.Photos {
		photos = append(photos, photoResponse{ID: ph.ID, Width: ph.Width, Height: ph.Height, URL: ph.URL, ThumbURL: ph.ThumbURL})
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
	return postResponse{
		Page: badge,
		ID:   p.ID, Status: p.Status, FailureReason: p.FailureReason, Body: p.Body,
		CreatedAt: p.CreatedAt.UTC(), PublishedAt: published,
		Author:          authorResponse{ID: p.Author.ID, Name: p.Author.Name, Username: p.Author.Username, AvatarURL: p.Author.AvatarURL},
		ModerationState: p.ModerationState,
		Photos:          photos, LikeCount: p.LikeCount, CommentCount: p.CommentCount, LikedByMe: p.LikedByMe, SavedByMe: p.SavedByMe, IsMine: p.IsMine,
	}
}

func toFeedPageResponse(page service.FeedPage) feedPageResponse {
	items := make([]postResponse, 0, len(page.Items))
	for _, p := range page.Items {
		items = append(items, toPostResponse(p))
	}
	out := feedPageResponse{Items: items}
	if page.NextCursor != "" {
		next := page.NextCursor
		out.NextCursor = &next
	}
	return out
}
