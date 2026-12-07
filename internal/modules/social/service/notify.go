package service

import (
	"context"
	"log/slog"

	inboxdomain "zyad.cloud/internal/modules/inbox/domain"
	inboxservice "zyad.cloud/internal/modules/inbox/service"
)

// NotifyLookup resolves who should be notified and whether the actor may notify
// them (repository.NotifyRepository).
type NotifyLookup interface {
	// PostOwner returns the personal author of a post, "" for a page post or unknown post.
	PostOwner(ctx context.Context, postID string) (string, error)
	// CommentAuthor returns the comment's author, "" when unknown.
	CommentAuthor(ctx context.Context, commentID string) (string, error)
	// HasBlockOrMute reports a block in either direction, or owner muting actor.
	HasBlockOrMute(ctx context.Context, owner, actor string) (bool, error)
}

const notifyExcerptRunes = 80

// notifier emits inbox notifications as a side effect of a successful action.
// The zero value (no sink) does nothing; no failure ever reaches the caller.
type notifier struct {
	sink   inboxservice.Sink
	lookup NotifyLookup
}

func (n notifier) enabled() bool { return n.sink != nil && n.lookup != nil }

// postOwner resolves a post owner, logging lookup errors (the notification is skipped).
func (n notifier) postOwner(ctx context.Context, postID string) string {
	owner, err := n.lookup.PostOwner(ctx, postID)
	if err != nil {
		slog.WarnContext(ctx, "social notification: post owner lookup failed", "post_id", postID, "error", err)
		return ""
	}
	return owner
}

// send delivers e unless the recipient is the actor, or blocked/muted the actor.
func (n notifier) send(ctx context.Context, e inboxdomain.Entry) {
	if e.UserID == "" || e.UserID == e.ActorUserID {
		return
	}
	if e.ActorUserID != "" {
		blocked, err := n.lookup.HasBlockOrMute(ctx, e.UserID, e.ActorUserID)
		if err != nil {
			slog.WarnContext(ctx, "social notification: block/mute lookup failed", "error", err)
			return
		}
		if blocked {
			return
		}
	}
	n.sink.Notify(ctx, e)
}

func excerptRunes(body string, n int) string {
	r := []rune(body)
	if len(r) <= n {
		return body
	}
	return string(r[:n])
}

// postHidden tells a post's personal author that moderation hid or removed it.
// DedupeKey keeps it to one notification even if auto-hide and removal both happen.
func (n notifier) postHidden(ctx context.Context, postID string) {
	if !n.enabled() {
		return
	}
	n.send(ctx, inboxdomain.Entry{
		UserID: n.postOwner(ctx, postID), Type: inboxdomain.TypePostHidden,
		TargetType: "post", TargetID: postID, DedupeKey: "hidden:" + postID,
		Data: map[string]any{"post_id": postID},
	})
}
