package service

import (
	"context"
	"log/slog"
	"time"

	inboxdomain "zyad.cloud/internal/modules/inbox/domain"
	inboxservice "zyad.cloud/internal/modules/inbox/service"
	"zyad.cloud/internal/modules/social/domain"
)

// Event types written by the server (spec §6.9).
const (
	EventLike    = "like"
	EventUnlike  = "unlike"
	EventComment = "comment"
)

// InteractionStore is the like/comment persistence (repository.InteractionRepository).
type InteractionStore interface {
	Like(ctx context.Context, postID, userID string, now time.Time) (int, error)
	Unlike(ctx context.Context, postID, userID string) (int, error)
	CreateComment(ctx context.Context, in domain.Comment) (domain.Comment, error)
	ListComments(ctx context.Context, postID, viewerID string, after *domain.Cursor, limit int) ([]domain.CommentView, error)
	ListReplies(ctx context.Context, commentID, viewerID string, after *domain.Cursor, limit int) ([]domain.CommentView, error)
	DeleteComment(ctx context.Context, commentID, actorID string, now time.Time) error
	GetComment(ctx context.Context, commentID, viewerID string) (domain.CommentView, error)
}

// EventSink records feed events. Emit must not fail the caller: implementations
// swallow and log their own errors.
type EventSink interface {
	Emit(ctx context.Context, e domain.Event)
}

// NopEventSink discards events (default until the event recorder is wired).
type NopEventSink struct{}

func (NopEventSink) Emit(context.Context, domain.Event) {}

// LikeResult is the post's like state after a like/unlike.
type LikeResult struct {
	LikeCount int
	LikedByMe bool
}

// CommentDTO is a comment ready for the delivery layer. Body is nil and Author
// empty when Deleted.
type CommentDTO struct {
	ID         string
	PostID     string
	ParentID   *string
	Body       *string
	Author     domain.AuthorView
	CreatedAt  time.Time
	ReplyCount int
	Replies    []CommentDTO
	IsMine     bool
	Deleted    bool
	// RemovedByModerator marks a moderation placeholder (Deleted is also true).
	RemovedByModerator bool
}

// CommentPage is one keyset page; NextCursor is "" on the last page.
type CommentPage struct {
	Items      []CommentDTO
	NextCursor string
}

// InteractionService implements likes and one-level comments.
type InteractionService struct {
	store      InteractionStore
	events     EventSink
	clock      func() time.Time
	suspension SuspensionChecker
	notify     notifier
}

func NewInteractionService(store InteractionStore, events EventSink, clock func() time.Time) *InteractionService {
	if events == nil {
		events = NopEventSink{}
	}
	if clock == nil {
		clock = time.Now
	}
	return &InteractionService{store: store, events: events, clock: clock}
}

// WithSuspension makes like and comment refuse suspended users.
func (s *InteractionService) WithSuspension(g SuspensionChecker) *InteractionService {
	s.suspension = g
	return s
}

// WithNotifications emits like/comment/reply notifications. A nil sink or
// lookup leaves notifications off.
func (s *InteractionService) WithNotifications(sink inboxservice.Sink, lookup NotifyLookup) *InteractionService {
	s.notify = notifier{sink: sink, lookup: lookup}
	return s
}

func (s *InteractionService) Like(ctx context.Context, userID, postID string) (LikeResult, error) {
	if err := requireNotSuspended(ctx, s.suspension, userID, s.clock()); err != nil {
		return LikeResult{}, err
	}
	n, err := s.store.Like(ctx, postID, userID, s.clock().UTC())
	if err != nil {
		return LikeResult{}, err
	}
	s.emit(ctx, userID, postID, EventLike)
	s.notifyLike(context.WithoutCancel(ctx), userID, postID)
	return LikeResult{LikeCount: n, LikedByMe: true}, nil
}

func (s *InteractionService) Unlike(ctx context.Context, userID, postID string) (LikeResult, error) {
	n, err := s.store.Unlike(ctx, postID, userID)
	if err != nil {
		return LikeResult{}, err
	}
	s.emit(ctx, userID, postID, EventUnlike)
	return LikeResult{LikeCount: n, LikedByMe: false}, nil
}

// CreateComment adds a comment (parentID nil) or a one-level reply.
func (s *InteractionService) CreateComment(ctx context.Context, userID, postID, body string, parentID *string) (CommentDTO, error) {
	if err := requireNotSuspended(ctx, s.suspension, userID, s.clock()); err != nil {
		return CommentDTO{}, err
	}
	body, err := domain.NormalizeCommentBody(body)
	if err != nil {
		return CommentDTO{}, err
	}
	if parentID != nil && !feedUUIDPattern.MatchString(*parentID) {
		return CommentDTO{}, domain.ErrCommentParentInvalid
	}
	c, err := s.store.CreateComment(ctx, domain.Comment{
		PostID: postID, AuthorUserID: userID, ParentCommentID: parentID, Body: body, CreatedAt: s.clock().UTC(),
	})
	if err != nil {
		return CommentDTO{}, err
	}
	s.emit(ctx, userID, postID, EventComment)
	s.notifyComment(context.WithoutCancel(ctx), userID, postID, c.ID, body, parentID)
	view, err := s.store.GetComment(ctx, c.ID, userID)
	if err != nil {
		return CommentDTO{}, err
	}
	return toCommentDTO(view), nil
}

func (s *InteractionService) ListComments(ctx context.Context, viewerID, postID, cursor string, limit int) (CommentPage, error) {
	after, err := parseCursor(cursor)
	if err != nil {
		return CommentPage{}, err
	}
	limit = clampFeedLimit(limit)
	views, err := s.store.ListComments(ctx, postID, viewerID, after, limit+1)
	if err != nil {
		return CommentPage{}, err
	}
	return commentPage(views, limit), nil
}

func (s *InteractionService) ListReplies(ctx context.Context, viewerID, commentID, cursor string, limit int) (CommentPage, error) {
	after, err := parseCursor(cursor)
	if err != nil {
		return CommentPage{}, err
	}
	limit = clampFeedLimit(limit)
	views, err := s.store.ListReplies(ctx, commentID, viewerID, after, limit+1)
	if err != nil {
		return CommentPage{}, err
	}
	return commentPage(views, limit), nil
}

func (s *InteractionService) DeleteComment(ctx context.Context, userID, commentID string) error {
	return s.store.DeleteComment(ctx, commentID, userID, s.clock().UTC())
}

func (s *InteractionService) emit(ctx context.Context, userID, postID, typ string) {
	s.events.Emit(ctx, domain.Event{UserID: &userID, PostID: postID, Type: typ, CreatedAt: s.clock().UTC()})
}

func commentPage(views []domain.CommentView, limit int) CommentPage {
	next := ""
	if len(views) > limit {
		views = views[:limit]
		last := views[len(views)-1]
		next = domain.Cursor{At: last.CreatedAt, ID: last.ID}.Encode()
	}
	items := make([]CommentDTO, 0, len(views))
	for _, v := range views {
		items = append(items, toCommentDTO(v))
	}
	return CommentPage{Items: items, NextCursor: next}
}

func toCommentDTO(v domain.CommentView) CommentDTO {
	dto := CommentDTO{
		ID: v.ID, PostID: v.PostID, ParentID: v.ParentCommentID, Author: v.Author, CreatedAt: v.CreatedAt,
		ReplyCount: v.ReplyCount, IsMine: v.IsMine, Deleted: v.Deleted, RemovedByModerator: v.RemovedByModerator, Replies: make([]CommentDTO, 0, len(v.Replies)),
	}
	if !v.Deleted {
		body := v.Body
		dto.Body = &body
	}
	for _, r := range v.Replies {
		dto.Replies = append(dto.Replies, toCommentDTO(r))
	}
	return dto
}

func (s *InteractionService) notifyLike(ctx context.Context, actor, postID string) {
	if !s.notify.enabled() {
		return
	}
	owner := s.notify.postOwner(ctx, postID)
	s.notify.send(ctx, inboxdomain.Entry{
		UserID: owner, ActorUserID: actor, Type: inboxdomain.TypeLike,
		TargetType: "post", TargetID: postID, GroupKey: "like:" + postID,
		Data: map[string]any{"post_id": postID},
	})
}

// notifyComment: a top-level comment notifies the post owner (comment); a reply
// notifies the parent author (reply) and the post owner (comment) when that is
// a different user. A user is never notified twice for one action.
func (s *InteractionService) notifyComment(ctx context.Context, actor, postID, commentID, body string, parentID *string) {
	if !s.notify.enabled() {
		return
	}
	data := map[string]any{"post_id": postID, "comment_id": commentID, "excerpt": excerptRunes(body, notifyExcerptRunes)}
	parentAuthor := ""
	if parentID != nil {
		a, err := s.notify.lookup.CommentAuthor(ctx, *parentID)
		if err != nil {
			slog.WarnContext(ctx, "social notification: parent author lookup failed", "comment_id", *parentID, "error", err)
		}
		parentAuthor = a
		s.notify.send(ctx, inboxdomain.Entry{
			UserID: parentAuthor, ActorUserID: actor, Type: inboxdomain.TypeReply,
			TargetType: "post", TargetID: postID, Data: data,
		})
	}
	owner := s.notify.postOwner(ctx, postID)
	if owner == parentAuthor {
		return
	}
	s.notify.send(ctx, inboxdomain.Entry{
		UserID: owner, ActorUserID: actor, Type: inboxdomain.TypeComment,
		TargetType: "post", TargetID: postID, Data: data,
	})
}
