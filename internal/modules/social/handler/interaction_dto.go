package handler

import (
	"time"

	"zyad.cloud/internal/modules/social/service"
)

type likeResponse struct {
	LikeCount int  `json:"like_count"`
	LikedByMe bool `json:"liked_by_me"`
}

type createCommentRequest struct {
	Body     string  `json:"body"`
	ParentID *string `json:"parent_id"`
}

// commentResponse is the comment contract of spec §6.8. A deleted comment
// has body null and an empty author.
type commentResponse struct {
	ID         string            `json:"id"`
	PostID     string            `json:"post_id"`
	ParentID   *string           `json:"parent_id"`
	Body       *string           `json:"body"`
	Author     authorResponse    `json:"author"`
	CreatedAt  time.Time         `json:"created_at"`
	ReplyCount int               `json:"reply_count"`
	Replies    []commentResponse `json:"replies"`
	IsMine     bool              `json:"is_mine"`
	Deleted    bool              `json:"deleted"`
	// RemovedByModerator is true on a placeholder left by moderation.
	RemovedByModerator bool `json:"removed_by_moderator,omitempty"`
}

type commentPageResponse struct {
	Items      []commentResponse `json:"items"`
	NextCursor *string           `json:"next_cursor"`
}

func toCommentResponse(c service.CommentDTO) commentResponse {
	replies := make([]commentResponse, 0, len(c.Replies))
	for _, r := range c.Replies {
		replies = append(replies, toCommentResponse(r))
	}
	return commentResponse{
		ID: c.ID, PostID: c.PostID, ParentID: c.ParentID, Body: c.Body,
		Author:    authorResponse{ID: c.Author.ID, Name: c.Author.Name, Username: c.Author.Username, AvatarURL: c.Author.AvatarURL},
		CreatedAt: c.CreatedAt.UTC(), ReplyCount: c.ReplyCount, Replies: replies, IsMine: c.IsMine, Deleted: c.Deleted, RemovedByModerator: c.RemovedByModerator,
	}
}

func toCommentPageResponse(page service.CommentPage) commentPageResponse {
	items := make([]commentResponse, 0, len(page.Items))
	for _, c := range page.Items {
		items = append(items, toCommentResponse(c))
	}
	out := commentPageResponse{Items: items}
	if page.NextCursor != "" {
		next := page.NextCursor
		out.NextCursor = &next
	}
	return out
}
