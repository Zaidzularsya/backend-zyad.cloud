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

// PagePublicRepository serves the viewer-facing side of tenant pages: follow,
// the public page and its post list. All tables are global (no RLS).
type PagePublicRepository struct {
	db    *database.Pool
	posts *PostRepository
}

func NewPagePublicRepository(db *database.Pool) *PagePublicRepository {
	return &PagePublicRepository{db: db, posts: NewPostRepository(db)}
}

// pageVisibleSQL is true for an active page of an active organization.
// Aliases: sp = social_pages, o = organizations.
const pageVisibleSQL = `sp.status = 'active' AND o.status = 'active'`

func pageVisible(ctx context.Context, q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, orgID string) (bool, error) {
	var ok bool
	err := q.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM social_pages sp JOIN organizations o ON o.id = sp.organization_id
		               WHERE sp.organization_id = $1::uuid AND `+pageVisibleSQL+`)`, orgID).Scan(&ok)
	if err != nil {
		return false, fmt.Errorf("check social page: %w", err)
	}
	return ok, nil
}

// pageFollowerCount counts followers with an active account (same rule as
// followerCount for users).
func pageFollowerCount(ctx context.Context, tx pgx.Tx, orgID string) (int, error) {
	var n int
	if err := tx.QueryRow(ctx, `
		SELECT count(*) FROM social_page_follows f JOIN users u ON u.id = f.user_id AND u.status = 'active'
		WHERE f.organization_id = $1::uuid`, orgID).Scan(&n); err != nil {
		return 0, fmt.Errorf("count page followers: %w", err)
	}
	return n, nil
}

// FollowPage is idempotent. A page that is not active (or whose organization
// is not) is ErrPageNotFound.
func (r *PagePublicRepository) FollowPage(ctx context.Context, userID, orgID string, now time.Time) (int, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(context.Background())
	ok, err := pageVisible(ctx, tx, orgID)
	if err != nil {
		return 0, err
	}
	if !ok {
		return 0, domain.ErrPageNotFound
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO social_page_follows (user_id, organization_id, created_at) VALUES ($1::uuid, $2::uuid, $3)
		ON CONFLICT DO NOTHING`, userID, orgID, now); err != nil {
		return 0, fmt.Errorf("insert page follow: %w", err)
	}
	n, err := pageFollowerCount(ctx, tx, orgID)
	if err != nil {
		return 0, err
	}
	return n, tx.Commit(ctx)
}

// UnfollowPage is idempotent. The row is removed whatever the page status (so a
// follower can always leave), but an inactive page is still ErrPageNotFound.
func (r *PagePublicRepository) UnfollowPage(ctx context.Context, userID, orgID string) (int, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(context.Background())
	if _, err := tx.Exec(ctx, `DELETE FROM social_page_follows WHERE user_id = $1::uuid AND organization_id = $2::uuid`,
		userID, orgID); err != nil {
		return 0, fmt.Errorf("delete page follow: %w", err)
	}
	ok, err := pageVisible(ctx, tx, orgID)
	if err != nil {
		return 0, err
	}
	if !ok {
		if err := tx.Commit(ctx); err != nil {
			return 0, err
		}
		return 0, domain.ErrPageNotFound
	}
	n, err := pageFollowerCount(ctx, tx, orgID)
	if err != nil {
		return 0, err
	}
	return n, tx.Commit(ctx)
}

// GetPublicPage returns the page as seen by viewerID; an inactive page (or
// organization) is ErrPageNotFound. Snapshot fields come from social_pages;
// post_count counts the posts that are visible to everyone.
func (r *PagePublicRepository) GetPublicPage(ctx context.Context, orgID, viewerID string) (domain.PublicPage, error) {
	var p domain.PublicPage
	var host *string
	err := r.db.QueryRow(ctx, `
		SELECT sp.organization_id::text, o.slug, sp.display_name, sp.logo_url, sp.service_area_codes,
		  (SELECT count(*) FROM social_page_follows f JOIN users fu ON fu.id = f.user_id AND fu.status = 'active'
		    WHERE f.organization_id = sp.organization_id),
		  (SELECT count(*) FROM social_posts p JOIN users u ON u.id = p.author_user_id
		    WHERE p.page_organization_id = sp.organization_id AND `+visiblePostSQL+`),
		  EXISTS (SELECT 1 FROM social_page_follows f WHERE f.user_id = $2::uuid AND f.organization_id = sp.organization_id),
		  (SELECT d.canonical_host FROM organization_domains d
		    WHERE d.organization_id = sp.organization_id AND d.status = 'active' AND d.deleted_at IS NULL
		      AND d.type IN ('custom', 'subdomain')
		      AND (d.type <> 'custom' OR d.ssl_status = 'active')
		    ORDER BY (d.type = 'custom') DESC, d.is_primary DESC, d.created_at, d.id LIMIT 1)
		FROM social_pages sp JOIN organizations o ON o.id = sp.organization_id
		WHERE sp.organization_id = $1::uuid AND `+pageVisibleSQL,
		orgID, viewerID).Scan(&p.OrganizationID, &p.Slug, &p.Name, &p.LogoURL, &p.ServiceAreaCodes, &p.FollowerCount, &p.PostCount, &p.FollowedByMe, &host)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.PublicPage{}, domain.ErrPageNotFound
	}
	if err != nil {
		return domain.PublicPage{}, fmt.Errorf("get public page: %w", err)
	}
	if p.ServiceAreaCodes == nil {
		p.ServiceAreaCodes = []string{}
	}
	if host != nil && *host != "" {
		u := "https://" + *host
		p.LandingURL = &u
	}
	return p, nil
}

// ListPagePosts lists the page's visible posts for viewerID: the shared
// visibility rule plus the block rule against the staff author; mutes are not
// applied (same as a profile post list).
func (r *PagePublicRepository) ListPagePosts(ctx context.Context, orgID, viewerID string, after *domain.Cursor, limit int) ([]domain.PostView, error) {
	ok, err := pageVisible(ctx, r.db, orgID)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, domain.ErrPageNotFound
	}
	q := postViewSelect + ` WHERE p.page_organization_id = $2::uuid AND ` + visiblePostSQL +
		` AND ` + blockedPairSQL("$1::uuid", "p.author_user_id")
	args := []any{viewerID, orgID}
	if after != nil {
		q += ` AND (p.published_at, p.id) < ($3, $4::uuid)`
		args = append(args, after.At, after.ID)
	}
	q += fmt.Sprintf(` ORDER BY p.published_at DESC, p.id DESC LIMIT %d`, limit)
	return r.posts.listViews(ctx, viewerID, q, args)
}
