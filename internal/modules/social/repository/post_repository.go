package repository

import (
	"context"
	"fmt"
	"time"

	"zyad.cloud/internal/modules/social/domain"
	"zyad.cloud/internal/platform/database"
)

// visiblePostSQL is the viewer-independent visibility rule for posts.
// Aliases: p = social_posts, u = users (the author). Every viewer-aware path
// (feed, detail, like, comment) adds blockedPairSQL on top; IsVisible (events)
// uses this rule alone. Moderation and suspend rules are added here only.
var visiblePostSQL = "p.status = 'published' AND p.deleted_at IS NULL AND u.status = 'active' AND " +
	"p.moderation_state = 'visible' AND " + activeAuthorSQL + " AND " + pageActiveSQL

// activeAuthorSQL hides personal posts of a currently suspended author. Page
// posts stay: the page speaks for the organization, not for the staff member
// (a suspended staff member still cannot post as the page, see the service guard).
// Alias contract: p = social_posts; the subquery uses s (social_user_states).
var activeAuthorSQL = "(p.page_organization_id IS NOT NULL OR NOT " + suspendedUserSQL("p.author_user_id") + ")"

// commentCountSQL is the post's comment_count minus the visible comments of
// currently suspended users, which no viewer sees. Removed comments are not
// subtracted here: removal adjusts the stored counter itself.
var commentCountSQL = `(p.comment_count - (SELECT count(*) FROM social_comments hc
	WHERE hc.post_id = p.id AND hc.deleted_at IS NULL AND hc.moderation_state = 'visible'
	AND ` + suspendedUserSQL("hc.author_user_id") + `))`

// pageActiveSQL hides posts of a deactivated page (or of an inactive
// organization); personal posts (page_organization_id IS NULL) are unaffected.
// Reactivating the page makes its posts visible again.
//
// Alias contract: the outer query must alias social_posts as p. The subquery
// uses sp (social_pages) and o (organizations) internally, so callers must not
// use those aliases for anything else in the same scope.
const pageActiveSQL = `(p.page_organization_id IS NULL OR EXISTS (
	SELECT 1 FROM social_pages sp JOIN organizations o ON o.id = sp.organization_id
	WHERE sp.organization_id = p.page_organization_id AND sp.status = 'active' AND o.status = 'active'))`

// blockedPairSQL is the viewer-aware block rule: true when neither the viewer
// nor the author has blocked the other. viewerParam is a SQL placeholder
// (e.g. "$1::uuid"), authorCol a column holding the author's user id.
func blockedPairSQL(viewerParam, authorCol string) string {
	return fmt.Sprintf("NOT EXISTS (SELECT 1 FROM social_blocks b WHERE "+
		"(b.blocker_user_id = %[1]s AND b.blocked_user_id = %[2]s) OR "+
		"(b.blocker_user_id = %[2]s AND b.blocked_user_id = %[1]s))", viewerParam, authorCol)
}

// mutedSQL is true when the viewer has not muted the author. Mutes only
// filter the feed scopes, never detail/profile/saved.
func mutedSQL(viewerParam, authorCol string) string {
	return fmt.Sprintf("NOT EXISTS (SELECT 1 FROM social_mutes m WHERE m.muter_user_id = %s AND m.muted_user_id = %s)",
		viewerParam, authorCol)
}

var postViewSelect = `
	SELECT p.id::text, p.author_user_id::text, p.body, p.status, p.failure_reason, p.like_count, ` + commentCountSQL + `,
	       p.created_at, p.published_at, p.deleted_at, p.deleted_by::text,
	       u.name, u.username, up.avatar_url,
	       EXISTS (SELECT 1 FROM social_post_likes l WHERE l.post_id = p.id AND l.user_id = $1::uuid),
	       EXISTS (SELECT 1 FROM social_saves s WHERE s.post_id = p.id AND s.user_id = $1::uuid) AS saved_by_me,
	       p.page_organization_id::text, pg.display_name, pg.logo_url, p.moderation_state, p.edited_at
	FROM social_posts p
	JOIN users u ON u.id = p.author_user_id
	LEFT JOIN user_profiles up ON up.user_id = u.id
	LEFT JOIN social_pages pg ON pg.organization_id = p.page_organization_id`

// PostRepository reads/writes social_posts (global table, no RLS).
type PostRepository struct {
	db *database.Pool
}

func NewPostRepository(db *database.Pool) *PostRepository {
	return &PostRepository{db: db}
}

type CreatePostInput struct {
	AuthorID string
	Body     string
	MediaIDs []string
	Now      time.Time
	// PageOrganizationID publishes the post as that tenant page; its regions then
	// come from RegionCodes (the page's Area Layanan) instead of the author's profile.
	PageOrganizationID *string
	RegionCodes        []string
}

// Create inserts the post, attaches the media and snapshots the author's
// region in one transaction. Media must be owned by the author, still
// uploading and not yet attached; otherwise ErrMediaInvalid and nothing is kept.
func (r *PostRepository) Create(ctx context.Context, in CreatePostInput) (domain.Post, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return domain.Post{}, err
	}
	defer tx.Rollback(context.Background())

	status, published := domain.PostPublished, &in.Now
	if len(in.MediaIDs) > 0 {
		status, published = domain.PostProcessing, nil
	}
	var p domain.Post
	err = tx.QueryRow(ctx, `
		INSERT INTO social_posts (author_user_id, body, status, created_at, published_at, page_organization_id)
		VALUES ($1::uuid, $2, $3, $4, $5, $6::uuid)
		RETURNING id::text, author_user_id::text, body, status, failure_reason, like_count, comment_count,
		          created_at, published_at, deleted_at, deleted_by::text`,
		in.AuthorID, in.Body, status, in.Now, published, in.PageOrganizationID).
		Scan(&p.ID, &p.AuthorUserID, &p.Body, &p.Status, &p.FailureReason, &p.LikeCount, &p.CommentCount,
			&p.CreatedAt, &p.PublishedAt, &p.DeletedAt, &p.DeletedBy)
	if err != nil {
		return domain.Post{}, fmt.Errorf("insert post: %w", err)
	}
	for pos, mediaID := range in.MediaIDs {
		tag, err := tx.Exec(ctx, `
			UPDATE social_media_objects SET post_id = $1::uuid, position = $2, status = 'queued'
			WHERE id = $3::uuid AND owner_user_id = $4::uuid AND status = 'uploading' AND post_id IS NULL
			  AND kind <> 'dm_photo'`,
			p.ID, pos, mediaID, in.AuthorID)
		if err != nil {
			return domain.Post{}, fmt.Errorf("attach media: %w", err)
		}
		if tag.RowsAffected() != 1 {
			return domain.Post{}, domain.ErrMediaInvalid
		}
	}
	if len(in.MediaIDs) > 1 {
		if err := checkPostMediaMix(ctx, tx, p.ID); err != nil {
			return domain.Post{}, err
		}
	}
	p.PageOrganizationID = in.PageOrganizationID
	if in.PageOrganizationID != nil {
		// Empty RegionCodes inserts nothing: the post reaches Global/Following only.
		if _, err := tx.Exec(ctx, `
			INSERT INTO social_post_regions (post_id, region_code)
			SELECT DISTINCT $1::uuid, code FROM unnest($2::text[]) AS code`,
			p.ID, in.RegionCodes); err != nil {
			return domain.Post{}, fmt.Errorf("snapshot page regions: %w", err)
		}
	} else if _, err := tx.Exec(ctx, `
		INSERT INTO social_post_regions (post_id, region_code)
		SELECT $1::uuid, region_code FROM user_profiles WHERE user_id = $2::uuid AND region_code IS NOT NULL`,
		p.ID, in.AuthorID); err != nil {
		return domain.Post{}, fmt.Errorf("snapshot region: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return domain.Post{}, err
	}
	return p, nil
}

// followingSQL: posts of authors the viewer follows, posts of pages the viewer
// follows, plus the viewer's own.
const followingSQL = `(p.author_user_id = $1::uuid OR EXISTS (
	SELECT 1 FROM social_follows sf WHERE sf.follower_user_id = $1::uuid AND sf.followee_user_id = p.author_user_id)
	OR EXISTS (
	SELECT 1 FROM social_page_follows pf WHERE pf.user_id = $1::uuid AND pf.organization_id = p.page_organization_id))`

// regionSQL: posts whose region snapshot equals the viewer's current region.
const regionSQL = `EXISTS (SELECT 1 FROM social_post_regions r JOIN user_profiles up ON up.user_id = $1::uuid
	WHERE r.post_id = p.id AND r.region_code = up.region_code)`

// ListFeed returns one feed scope, newest first, after the keyset cursor.
// Every scope hides blocked pairs and muted authors; mutes never apply elsewhere.
// The region scope returns ErrRegionNotSet when the viewer has no region.
func (r *PostRepository) ListFeed(ctx context.Context, viewerID string, scope domain.FeedScope, after *domain.Cursor, limit int) ([]domain.PostView, error) {
	q := postViewSelect + ` WHERE ` + visiblePostSQL +
		` AND ` + blockedPairSQL("$1::uuid", "p.author_user_id") +
		` AND ` + mutedSQL("$1::uuid", "p.author_user_id")
	switch scope {
	case domain.ScopeGlobal:
	case domain.ScopeFollowing:
		q += ` AND ` + followingSQL
	case domain.ScopeRegion:
		var ok bool
		if err := r.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM user_profiles WHERE user_id = $1::uuid AND region_code IS NOT NULL)`,
			viewerID).Scan(&ok); err != nil {
			return nil, fmt.Errorf("check viewer region: %w", err)
		}
		if !ok {
			return nil, domain.ErrRegionNotSet
		}
		q += ` AND ` + regionSQL
	default:
		return nil, domain.ErrFeedScopeUnsupported
	}
	args := []any{viewerID}
	if after != nil {
		q += ` AND (p.published_at, p.id) < ($2, $3::uuid)`
		args = append(args, after.At, after.ID)
	}
	q += fmt.Sprintf(` ORDER BY p.published_at DESC, p.id DESC LIMIT %d`, limit)
	return r.listViews(ctx, viewerID, q, args)
}

// reelSQL: the post carries a ready, vertical video of at most 3 minutes
// (matches idx_social_media_objects_reel and domain.IsReel).
const reelSQL = `EXISTS (SELECT 1 FROM social_media_objects rm
	WHERE rm.post_id = p.id AND rm.kind = 'video' AND rm.status = 'ready' AND rm.quarantine_state = 'none'
	  AND rm.position IS NOT NULL AND rm.height > rm.width AND rm.duration_ms <= 180000)`

// ListReels returns visible posts with a Reels video, newest first, after the
// keyset cursor, with the same block and mute rules as the feed.
func (r *PostRepository) ListReels(ctx context.Context, viewerID string, after *domain.Cursor, limit int) ([]domain.PostView, error) {
	q := postViewSelect + ` WHERE ` + visiblePostSQL +
		` AND ` + blockedPairSQL("$1::uuid", "p.author_user_id") +
		` AND ` + mutedSQL("$1::uuid", "p.author_user_id") +
		` AND ` + reelSQL
	args := []any{viewerID}
	if after != nil {
		q += ` AND (p.published_at, p.id) < ($2, $3::uuid)`
		args = append(args, after.At, after.ID)
	}
	q += fmt.Sprintf(` ORDER BY p.published_at DESC, p.id DESC LIMIT %d`, limit)
	return r.listViews(ctx, viewerID, q, args)
}

// ListByAuthor returns the author's own posts in every status except deleted
// and moderator-removed (hidden_pending_review stays visible to the author).
// The cursor's At is compared against created_at. Viewer = author, so no block rule.
func (r *PostRepository) ListByAuthor(ctx context.Context, authorID string, after *domain.Cursor, limit int) ([]domain.PostView, error) {
	q := postViewSelect + ` WHERE p.author_user_id = $1::uuid AND p.deleted_at IS NULL AND p.moderation_state <> 'removed' AND ` + pageActiveSQL
	args := []any{authorID}
	if after != nil {
		q += ` AND (p.created_at, p.id) < ($2, $3::uuid)`
		args = append(args, after.At, after.ID)
	}
	q += fmt.Sprintf(` ORDER BY p.created_at DESC, p.id DESC LIMIT %d`, limit)
	return r.listViews(ctx, authorID, q, args)
}

// Get returns a post visible to the viewer (not blocked either way), or the
// viewer's own processing/failed/hidden_pending_review post.
func (r *PostRepository) Get(ctx context.Context, postID, viewerID string) (domain.PostView, error) {
	q := postViewSelect + ` WHERE p.id = $2::uuid AND p.deleted_at IS NULL
		AND ((` + visiblePostSQL + ` AND ` + blockedPairSQL("$1::uuid", "p.author_user_id") + `)
		     OR (p.author_user_id = $1::uuid AND p.moderation_state <> 'removed' AND ` + pageActiveSQL + `
		         AND (p.status IN ('processing', 'failed')
		              OR (p.status = 'published' AND p.moderation_state = 'hidden_pending_review'))))`
	views, err := r.listViews(ctx, viewerID, q, []any{viewerID, postID})
	if err != nil {
		return domain.PostView{}, err
	}
	if len(views) == 0 {
		return domain.PostView{}, domain.ErrPostNotFound
	}
	return views[0], nil
}

// IsVisible reports whether the post passes the shared visibility rule.
func (r *PostRepository) IsVisible(ctx context.Context, postID string) (bool, error) {
	var ok bool
	err := r.db.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM social_posts p JOIN users u ON u.id = p.author_user_id
		               WHERE p.id = $1::uuid AND `+visiblePostSQL+`)`, postID).Scan(&ok)
	return ok, err
}

// SoftDelete hides the post (author only) and queues its media for quarantine.
func (r *PostRepository) SoftDelete(ctx context.Context, postID, actorID string, now time.Time) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(context.Background())
	tag, err := tx.Exec(ctx, `
		UPDATE social_posts SET deleted_at = $3, deleted_by = $2::uuid
		WHERE id = $1::uuid AND author_user_id = $2::uuid AND deleted_at IS NULL`, postID, actorID, now)
	if err != nil {
		return fmt.Errorf("soft delete post: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrPostNotFound
	}
	if err := requestQuarantine(ctx, tx, postID, now); err != nil {
		return err
	}
	if err := closeReports(ctx, tx, domain.ReportTargetPost, postID, domain.ReportStatusDismissed, "", domain.ReportDismissedByAuthorNote, now); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// SoftDeletePagePost hides a post published as the page of orgID. The actor must
// be its author or canManage; any other combination (including a post of another
// page or a personal post) is ErrPostNotFound and changes nothing.
func (r *PostRepository) SoftDeletePagePost(ctx context.Context, postID, orgID, actorID string, canManage bool, now time.Time) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(context.Background())
	tag, err := tx.Exec(ctx, `
		UPDATE social_posts SET deleted_at = $4, deleted_by = $3::uuid
		WHERE id = $1::uuid AND page_organization_id = $2::uuid AND deleted_at IS NULL
		  AND ($5 OR author_user_id = $3::uuid)`, postID, orgID, actorID, now, canManage)
	if err != nil {
		return fmt.Errorf("soft delete page post: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return domain.ErrPostNotFound
	}
	if err := requestQuarantine(ctx, tx, postID, now); err != nil {
		return err
	}
	if err := closeReports(ctx, tx, domain.ReportTargetPost, postID, domain.ReportStatusDismissed, "", domain.ReportDismissedByAuthorNote, now); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (r *PostRepository) listViews(ctx context.Context, viewerID, q string, args []any) ([]domain.PostView, error) {
	rows, err := r.db.Query(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("query posts: %w", err)
	}
	defer rows.Close()
	views := []domain.PostView{}
	ids := []string{}
	for rows.Next() {
		var v domain.PostView
		var pageName, pageLogo *string
		if err := rows.Scan(&v.ID, &v.AuthorUserID, &v.Body, &v.Status, &v.FailureReason, &v.LikeCount, &v.CommentCount,
			&v.CreatedAt, &v.PublishedAt, &v.DeletedAt, &v.DeletedBy,
			&v.Author.Name, &v.Author.Username, &v.Author.AvatarURL, &v.LikedByMe, &v.SavedByMe,
			&v.PageOrganizationID, &pageName, &pageLogo, &v.ModerationState, &v.EditedAt); err != nil {
			return nil, err
		}
		if v.PageOrganizationID != nil && pageName != nil {
			v.Page = &domain.PageBadge{OrganizationID: *v.PageOrganizationID, Name: *pageName, LogoURL: pageLogo}
		}
		v.Author.ID = v.AuthorUserID
		v.IsMine = v.AuthorUserID == viewerID
		v.Photos = []domain.PhotoView{}
		views = append(views, v)
		ids = append(ids, v.ID)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return views, nil
	}
	photos, err := r.photosFor(ctx, ids)
	if err != nil {
		return nil, err
	}
	for i := range views {
		if ph := photos[views[i].ID]; ph != nil {
			views[i].Photos = ph
		}
	}
	return views, nil
}

// photosFor loads ready photos per post, ordered by position.
func (r *PostRepository) photosFor(ctx context.Context, postIDs []string) (map[string][]domain.PhotoView, error) {
	rows, err := r.db.Query(ctx, `
		SELECT post_id::text, id::text, COALESCE(width, 0), COALESCE(height, 0), key_1080, key_320,
		       kind, COALESCE(duration_ms, 0)
		FROM social_media_objects
		WHERE post_id = ANY($1::uuid[]) AND status = 'ready' AND quarantine_state = 'none' AND key_1080 IS NOT NULL AND key_320 IS NOT NULL
		ORDER BY post_id, position`, postIDs)
	if err != nil {
		return nil, fmt.Errorf("query photos: %w", err)
	}
	defer rows.Close()
	out := map[string][]domain.PhotoView{}
	for rows.Next() {
		var postID string
		var ph domain.PhotoView
		if err := rows.Scan(&postID, &ph.ID, &ph.Width, &ph.Height, &ph.LargeKey, &ph.ThumbKey, &ph.Kind, &ph.DurationMS); err != nil {
			return nil, err
		}
		out[postID] = append(out[postID], ph)
	}
	return out, rows.Err()
}
