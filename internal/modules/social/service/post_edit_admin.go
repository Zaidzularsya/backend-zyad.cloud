package service

import (
	"context"

	"zyad.cloud/internal/modules/social/domain"
)

// RevisionStore lists the stored revisions of a post (repository.PostRepository).
type RevisionStore interface {
	ListRevisions(ctx context.Context, postID string) ([]domain.PostRevision, error)
}

// PostEditAdmin is the moderator side of post edits: the platform edit window
// and the revision history.
type PostEditAdmin struct {
	*PlatformSettingsService
	revisions RevisionStore
}

func NewPostEditAdmin(settings *PlatformSettingsService, revisions RevisionStore) *PostEditAdmin {
	return &PostEditAdmin{PlatformSettingsService: settings, revisions: revisions}
}

// Revisions returns the post's earlier versions, oldest first.
func (a *PostEditAdmin) Revisions(ctx context.Context, postID string) ([]domain.PostRevision, error) {
	return a.revisions.ListRevisions(ctx, postID)
}
