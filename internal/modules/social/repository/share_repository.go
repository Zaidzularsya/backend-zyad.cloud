package repository

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"zyad.cloud/internal/modules/social/domain"
	"zyad.cloud/internal/platform/database"
)

// ShareRepository serves the anonymous, server-rendered share pages. All reads
// use domain.AnonymousViewerID and the shared visibility rules, so they never
// expose anything a logged-out visitor could not already see.
type ShareRepository struct {
	db    *database.Pool
	posts *PostRepository
}

func NewShareRepository(db *database.Pool) *ShareRepository {
	return &ShareRepository{db: db, posts: NewPostRepository(db)}
}

// hasReadyPhotoSQL mirrors the filter of photosFor: a post only counts as
// "with photo" when a photo that would actually be rendered exists.
// Alias contract: p = social_posts; the subquery uses m.
const hasReadyPhotoSQL = `EXISTS (SELECT 1 FROM social_media_objects m
	WHERE m.post_id = p.id AND m.status = 'ready' AND m.quarantine_state = 'none'
	AND m.key_1080 IS NOT NULL AND m.key_320 IS NOT NULL)`

// ListTrending returns visible published posts with a ready photo published at
// or after since, ordered by like_count + 2*comment_count DESC (ties: newest
// first). excludePostID (may be "") is left out.
func (r *ShareRepository) ListTrending(ctx context.Context, excludePostID string, since time.Time, limit int) ([]domain.PostView, error) {
	exclude := []string{}
	if excludePostID != "" {
		exclude = append(exclude, excludePostID)
	}
	q := postViewSelect + ` WHERE ` + visiblePostSQL + ` AND ` + hasReadyPhotoSQL +
		` AND p.published_at >= $2 AND NOT (p.id = ANY($3::uuid[]))` +
		` ORDER BY (p.like_count + 2 * ` + commentCountSQL + `) DESC, p.published_at DESC, p.id DESC` +
		fmt.Sprintf(` LIMIT %d`, limit)
	return r.posts.listViews(ctx, domain.AnonymousViewerID, q, []any{domain.AnonymousViewerID, since, exclude})
}

// ListRecentWithPhotos returns the newest visible posts with a ready photo,
// without an age limit, skipping excludePostIDs. It fills up Lagi ramai.
func (r *ShareRepository) ListRecentWithPhotos(ctx context.Context, excludePostIDs []string, limit int) ([]domain.PostView, error) {
	if excludePostIDs == nil {
		excludePostIDs = []string{}
	}
	q := postViewSelect + ` WHERE ` + visiblePostSQL + ` AND ` + hasReadyPhotoSQL +
		` AND NOT (p.id = ANY($2::uuid[]))` +
		fmt.Sprintf(` ORDER BY p.published_at DESC, p.id DESC LIMIT %d`, limit)
	return r.posts.listViews(ctx, domain.AnonymousViewerID, q, []any{domain.AnonymousViewerID, excludePostIDs})
}

// ResolvePageSlug maps an organization slug (case-insensitive) to its id. Only
// an active organization with an active social page resolves; anything else is
// ErrPageNotFound.
func (r *ShareRepository) ResolvePageSlug(ctx context.Context, slug string) (string, error) {
	var orgID string
	err := r.db.QueryRow(ctx, `
		SELECT sp.organization_id::text
		FROM social_pages sp JOIN organizations o ON o.id = sp.organization_id
		WHERE lower(o.slug) = lower($1) AND o.deleted_at IS NULL AND `+pageVisibleSQL, slug).Scan(&orgID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", domain.ErrPageNotFound
	}
	if err != nil {
		return "", fmt.Errorf("resolve page slug: %w", err)
	}
	return orgID, nil
}
