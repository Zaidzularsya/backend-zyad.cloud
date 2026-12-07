package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"sync/atomic"
	"time"

	coretenant "zyad.cloud/internal/core/tenant"
	"zyad.cloud/internal/modules/social/domain"
	"zyad.cloud/internal/modules/social/repository"
	"zyad.cloud/internal/platform/storage"
)

const (
	defaultFeedLimit = 20
	maxFeedLimit     = 50
	// idempotencyTTL: a retried create within this window returns the first post.
	idempotencyTTL = 24 * time.Hour
	// storageWarnPercent of TotalCapBytes triggers a warning log (notification in 3c).
	storageWarnPercent = 80
	maxIdempotencyKey  = 128
)

var feedUUIDPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// PostStore is the post persistence the feed needs (repository.PostRepository).
type PostStore interface {
	Create(ctx context.Context, in repository.CreatePostInput) (domain.Post, error)
	ListFeed(ctx context.Context, viewerID string, scope domain.FeedScope, after *domain.Cursor, limit int) ([]domain.PostView, error)
	ListByAuthor(ctx context.Context, authorID string, after *domain.Cursor, limit int) ([]domain.PostView, error)
	Get(ctx context.Context, postID, viewerID string) (domain.PostView, error)
	SoftDelete(ctx context.Context, postID, actorID string, now time.Time) error
	SoftDeletePagePost(ctx context.Context, postID, orgID, actorID string, canManage bool, now time.Time) error
	Edit(ctx context.Context, in repository.EditPostInput) (domain.Post, error)
	ListReels(ctx context.Context, viewerID string, after *domain.Cursor, limit int) ([]domain.PostView, error)
}

// PageSnapshotStore refreshes a page's snapshot before each page post
// (repository.PageRepository). It returns domain.ErrPageNotActive for a page that is not active.
type PageSnapshotStore interface {
	RefreshSnapshot(ctx context.Context, orgID string, snap domain.PageSnapshot, now time.Time) error
}

// MediaStore is the media persistence the upload flow needs (repository.MediaRepository).
type MediaStore interface {
	CreateUpload(ctx context.Context, m domain.MediaObject) error
	UserQuotaBytes(ctx context.Context, userID string) (int64, error)
	// UserQuotaLimit is the super admin override of the user's quota; nil = FeedLimits.UserQuotaBytes.
	UserQuotaLimit(ctx context.Context, userID string) (*int64, error)
	TotalBytes(ctx context.Context) (int64, error)
}

// IdempotencyStore remembers which post an Idempotency-Key produced.
// Remember is SETNX: it stores postID unless the key exists, and then returns
// the stored id instead. Lookup returns "" for an unknown key.
type IdempotencyStore interface {
	Lookup(ctx context.Context, key string) (string, error)
	Remember(ctx context.Context, key, postID string, ttl time.Duration) (existing string, err error)
}

// FeedLimits are the byte budgets from config (SOCIAL_MEDIA_*).
type FeedLimits struct {
	UserQuotaBytes int64
	TotalCapBytes  int64
	// VideoEnabled accepts MP4/MOV uploads (SOCIAL_VIDEO_ENABLED; the worker needs ffmpeg).
	VideoEnabled bool
}

// UploadTicket tells the app where to PUT the photo.
type UploadTicket struct {
	MediaID   string
	URL       string
	Method    string
	Headers   map[string]string
	ExpiresAt time.Time
}

type PhotoDTO struct {
	ID            string
	Width, Height int
	URL           string
	ThumbURL      string
}

// VideoDTO is the single video of a post: the transcoded MP4 and its poster.
type VideoDTO struct {
	ID            string
	Width, Height int
	DurationMS    int
	URL           string
	PosterURL     string
}

// PostDTO is a post with signed photo URLs, ready for the delivery layer.
type PostDTO struct {
	ID            string
	Status        string
	FailureReason *string
	Body          string
	CreatedAt     time.Time
	PublishedAt   *time.Time
	Author        domain.AuthorView
	Photos        []PhotoDTO
	// Video is set instead of Photos for a video post.
	Video        *VideoDTO
	LikeCount    int
	CommentCount int
	LikedByMe    bool
	SavedByMe    bool
	IsMine       bool
	// Page is nil for personal posts.
	Page *domain.PageBadge
	// ModerationState is set only when the viewer is the author (visible |
	// hidden_pending_review); empty for everyone else.
	ModerationState string
	// EditedAt is set once the author has edited the post.
	EditedAt *time.Time
}

// FeedPage is one keyset page; NextCursor is "" on the last page.
type FeedPage struct {
	Items      []PostDTO
	NextCursor string
}

// FeedService implements uploads, posting, the global feed and deletion.
type FeedService struct {
	posts      PostStore
	media      MediaStore
	presigner  storage.PresignedStorage
	signer     storage.MediaURLSigner
	idem       IdempotencyStore
	limits     FeedLimits
	clock      func() time.Time
	log        *slog.Logger
	newID      func() string
	pageSource PageSource
	pageStore  PageSnapshotStore
	suspension SuspensionChecker
	editWindow EditWindowSource
	// idemDown is set while the idempotency store fails, so an outage is logged once.
	idemDown atomic.Bool
}

func NewFeedService(posts PostStore, media MediaStore, presigner storage.PresignedStorage, signer storage.MediaURLSigner,
	idem IdempotencyStore, cfg FeedLimits, clock func() time.Time) *FeedService {
	if clock == nil {
		clock = time.Now
	}
	return &FeedService{
		posts: posts, media: media, presigner: presigner, signer: signer, idem: idem,
		limits: cfg, clock: clock, log: slog.Default(), newID: newUUIDv4,
	}
}

// WithPages enables posting as a tenant page. The page source/store are built
// elsewhere (they need modules this one does not import), so they are set after construction.
func (s *FeedService) WithPages(source PageSource, store PageSnapshotStore) *FeedService {
	s.pageSource, s.pageStore = source, store
	return s
}

// WithSuspension makes post creation (personal and page) refuse suspended users.
func (s *FeedService) WithSuspension(g SuspensionChecker) *FeedService {
	s.suspension = g
	return s
}

// CreateUpload reserves quota for one photo or video and presigns its PUT.
// Upload purposes: a feed post (photo or video) or a direct message (photo only).
const (
	UploadPurposePost = "post"
	UploadPurposeDM   = "dm"
)

// CreateUpload is CreateUploadFor with purpose post.
func (s *FeedService) CreateUpload(ctx context.Context, userID, contentType string, size int64) (UploadTicket, error) {
	return s.CreateUploadFor(ctx, userID, UploadPurposePost, contentType, size)
}

// CreateUploadFor presigns an upload. Purpose "" or post makes a feed photo or
// video; dm makes a private DM photo (videos are rejected). Both share the
// user quota and the bucket cap.
func (s *FeedService) CreateUploadFor(ctx context.Context, userID, purpose, contentType string, size int64) (UploadTicket, error) {
	var kind, ext string
	var err error
	switch purpose {
	case "", UploadPurposePost:
		kind, ext, err = domain.UploadSpec(contentType, size, s.limits.VideoEnabled)
	case UploadPurposeDM:
		kind = domain.MediaKindDMPhoto
		ext, err = domain.PhotoExtension(contentType, size)
	default:
		err = domain.ErrUploadPurposeInvalid
	}
	if err != nil {
		return UploadTicket{}, err
	}
	used, err := s.media.UserQuotaBytes(ctx, userID)
	if err != nil {
		return UploadTicket{}, err
	}
	quota := s.limits.UserQuotaBytes
	override, err := s.media.UserQuotaLimit(ctx, userID)
	if err != nil {
		return UploadTicket{}, err
	}
	if override != nil {
		quota = *override
	}
	if used+size > quota {
		return UploadTicket{}, domain.ErrMediaQuotaExceeded
	}
	total, err := s.media.TotalBytes(ctx)
	if err != nil {
		return UploadTicket{}, err
	}
	if s.limits.TotalCapBytes > 0 {
		if total >= s.limits.TotalCapBytes {
			s.log.ErrorContext(ctx, "social media storage cap reached", "total_bytes", total, "cap_bytes", s.limits.TotalCapBytes)
			return UploadTicket{}, domain.ErrMediaStorageFull
		}
		if total*100 >= s.limits.TotalCapBytes*storageWarnPercent {
			s.log.WarnContext(ctx, "social media storage above 80% of cap", "total_bytes", total, "cap_bytes", s.limits.TotalCapBytes)
		}
	}

	id := s.newID()
	source, _, _ := domain.MediaKeys(id, s.clock().UTC(), ext)
	// Presigning is a local signature; do it before inserting so a failure
	// leaves no row reserving quota.
	signed, err := s.presigner.PresignPut(ctx, source, contentType, size)
	if err != nil {
		return UploadTicket{}, fmt.Errorf("presign social upload: %w", err)
	}
	declared := size
	if err := s.media.CreateUpload(ctx, domain.MediaObject{
		ID: id, OwnerUserID: userID, Kind: kind, Status: domain.MediaUploading,
		SourceKey: &source, ContentType: &contentType, DeclaredBytes: &declared,
	}); err != nil {
		return UploadTicket{}, err
	}
	return UploadTicket{MediaID: id, URL: signed.URL, Method: signed.Method, Headers: signed.Headers, ExpiresAt: signed.ExpiresAt}, nil
}

// CreatePost validates and creates a post. created=false means idemKey matched
// an earlier post, which is returned unchanged.
func (s *FeedService) CreatePost(ctx context.Context, userID, body string, mediaIDs []string, idemKey string) (PostDTO, bool, error) {
	return s.createPost(ctx, userID, body, mediaIDs, idemKey, nil)
}

// CreatePagePost publishes a post as the page of the tenant in scope. The
// snapshot is read in the tenant context and stored first, so the post's regions
// are the page's current Area Layanan; a page that is not active is ErrPageNotActive.
func (s *FeedService) CreatePagePost(ctx context.Context, scope coretenant.Context, userID, body string, mediaIDs []string, idemKey string) (PostDTO, bool, error) {
	if s.pageSource == nil || s.pageStore == nil {
		return PostDTO{}, false, errors.New("social pages are not configured")
	}
	return s.createPost(ctx, userID, body, mediaIDs, idemKey, &scope)
}

// DeletePagePost soft-deletes a post of the tenant's own page. The author or a
// holder of social.page.manage (canManage, decided by the caller) may delete it;
// a post of another page, a personal post or anyone else is ErrPostNotFound.
func (s *FeedService) DeletePagePost(ctx context.Context, scope coretenant.Context, userID, postID string, canManage bool) error {
	return s.posts.SoftDeletePagePost(ctx, postID, scope.OrganizationID(), userID, canManage, s.clock().UTC())
}

// createPost is the shared create flow; page is non-nil for a page post.
func (s *FeedService) createPost(ctx context.Context, userID, body string, mediaIDs []string, idemKey string, page *coretenant.Context) (PostDTO, bool, error) {
	if err := requireNotSuspended(ctx, s.suspension, userID, s.clock()); err != nil {
		return PostDTO{}, false, err
	}
	body, err := domain.NormalizePostBody(body, len(mediaIDs))
	if err != nil {
		return PostDTO{}, false, err
	}
	if err := validateMediaIDs(mediaIDs); err != nil {
		return PostDTO{}, false, err
	}

	idemOwner := userID
	if page != nil {
		// A page post and a personal post must not share an Idempotency-Key.
		idemOwner = userID + ":page:" + page.OrganizationID()
	}
	key := s.idempotencyKey(idemOwner, idemKey)
	if key != "" {
		existing, ok := s.lookupIdempotent(ctx, key)
		if !ok {
			key = "" // store unavailable: proceed without idempotency
		} else if existing != "" {
			dto, err := s.Get(ctx, userID, existing)
			return dto, false, err
		}
	}

	in := repository.CreatePostInput{AuthorID: userID, Body: body, MediaIDs: mediaIDs, Now: s.clock().UTC()}
	if page != nil {
		orgID := page.OrganizationID()
		snap, err := s.pageSource.Snapshot(ctx, *page)
		if err != nil {
			return PostDTO{}, false, err
		}
		if err := s.pageStore.RefreshSnapshot(ctx, orgID, snap, in.Now); err != nil {
			return PostDTO{}, false, err
		}
		in.PageOrganizationID, in.RegionCodes = &orgID, snap.ServiceAreaCodes
	}
	post, err := s.posts.Create(ctx, in)
	if err != nil {
		// A concurrent duplicate may have attached the same media first.
		if key != "" && errors.Is(err, domain.ErrMediaInvalid) {
			if existing, ok := s.lookupIdempotent(ctx, key); ok && existing != "" {
				dto, getErr := s.Get(ctx, userID, existing)
				return dto, false, getErr
			}
		}
		return PostDTO{}, false, err
	}
	if key != "" {
		existing, err := s.idem.Remember(ctx, key, post.ID, idempotencyTTL)
		switch {
		case err != nil:
			s.idempotencyFailed(ctx, err)
		case existing != "" && existing != post.ID:
			// Lost a race with a concurrent duplicate: keep the first post only.
			if delErr := s.posts.SoftDelete(ctx, post.ID, userID, s.clock().UTC()); delErr != nil {
				s.log.WarnContext(ctx, "drop duplicate social post failed", "post_id", post.ID, "error", delErr)
			}
			dto, getErr := s.Get(ctx, userID, existing)
			return dto, false, getErr
		default:
			s.idemDown.Store(false)
		}
	}
	dto, err := s.Get(ctx, userID, post.ID)
	return dto, true, err
}

func (s *FeedService) idempotencyKey(userID, key string) string {
	if key == "" || s.idem == nil {
		return ""
	}
	if len(key) > maxIdempotencyKey {
		sum := sha256.Sum256([]byte(key))
		key = hex.EncodeToString(sum[:])
	}
	return "idem:social:post:" + userID + ":" + key
}

// lookupIdempotent returns ok=false when the store is unavailable.
func (s *FeedService) lookupIdempotent(ctx context.Context, key string) (string, bool) {
	existing, err := s.idem.Lookup(ctx, key)
	if err != nil {
		s.idempotencyFailed(ctx, err)
		return "", false
	}
	return existing, true
}

func (s *FeedService) idempotencyFailed(ctx context.Context, err error) {
	if s.idemDown.CompareAndSwap(false, true) {
		s.log.WarnContext(ctx, "social post idempotency store unavailable, continuing without it", "error", err)
	}
}

// Feed returns a feed page. scope is "" (global), "global", "following" or "region".
func (s *FeedService) Feed(ctx context.Context, viewerID, scope, cursor string, limit int) (FeedPage, error) {
	feedScope := domain.FeedScope(scope)
	switch feedScope {
	case "":
		feedScope = domain.ScopeGlobal
	case domain.ScopeGlobal, domain.ScopeFollowing, domain.ScopeRegion:
	default:
		return FeedPage{}, domain.ErrFeedScopeUnsupported
	}
	after, err := parseCursor(cursor)
	if err != nil {
		return FeedPage{}, err
	}
	limit = clampFeedLimit(limit)
	views, err := s.posts.ListFeed(ctx, viewerID, feedScope, after, limit+1)
	if err != nil {
		return FeedPage{}, err
	}
	return s.PublishedPage(views, limit), nil
}

// Reels returns visible posts with a vertical video of at most 3 minutes,
// newest first.
func (s *FeedService) Reels(ctx context.Context, viewerID, cursor string, limit int) (FeedPage, error) {
	after, err := parseCursor(cursor)
	if err != nil {
		return FeedPage{}, err
	}
	limit = clampFeedLimit(limit)
	views, err := s.posts.ListReels(ctx, viewerID, after, limit+1)
	if err != nil {
		return FeedPage{}, err
	}
	return s.PublishedPage(views, limit), nil
}

// Mine returns the caller's own posts in every status except deleted.
func (s *FeedService) Mine(ctx context.Context, userID, cursor string, limit int) (FeedPage, error) {
	after, err := parseCursor(cursor)
	if err != nil {
		return FeedPage{}, err
	}
	limit = clampFeedLimit(limit)
	views, err := s.posts.ListByAuthor(ctx, userID, after, limit+1)
	if err != nil {
		return FeedPage{}, err
	}
	return s.page(views, limit, func(v domain.PostView) time.Time { return v.CreatedAt }), nil
}

// PublishedPage renders views of published posts (cursor on published_at);
// used by the profile post list. views holds limit+1 rows when more exist.
func (s *FeedService) PublishedPage(views []domain.PostView, limit int) FeedPage {
	return s.page(views, limit, func(v domain.PostView) time.Time {
		if v.PublishedAt != nil {
			return *v.PublishedAt
		}
		return v.CreatedAt
	})
}

// SavedPage renders the saved list: the cursor is the save time, not the post time.
func (s *FeedService) SavedPage(views []domain.PostView, limit int) FeedPage {
	return s.page(views, limit, func(v domain.PostView) time.Time {
		if v.SavedAt != nil {
			return *v.SavedAt
		}
		return v.CreatedAt
	})
}

func (s *FeedService) Get(ctx context.Context, viewerID, postID string) (PostDTO, error) {
	view, err := s.posts.Get(ctx, postID, viewerID)
	if err != nil {
		return PostDTO{}, err
	}
	return s.toDTO(view, s.clock()), nil
}

// Delete soft-deletes the caller's own post; anything else is ErrPostNotFound.
func (s *FeedService) Delete(ctx context.Context, userID, postID string) error {
	return s.posts.SoftDelete(ctx, postID, userID, s.clock().UTC())
}

func (s *FeedService) page(views []domain.PostView, limit int, at func(domain.PostView) time.Time) FeedPage {
	next := ""
	if len(views) > limit {
		views = views[:limit]
		last := views[len(views)-1]
		next = domain.Cursor{At: at(last), ID: last.ID}.Encode()
	}
	now := s.clock()
	items := make([]PostDTO, 0, len(views))
	for _, v := range views {
		items = append(items, s.toDTO(v, now))
	}
	return FeedPage{Items: items, NextCursor: next}
}

// toDTO signs photo URLs; a photo whose keys cannot be signed is left out.
func (s *FeedService) toDTO(v domain.PostView, now time.Time) PostDTO {
	photos := make([]PhotoDTO, 0, len(v.Photos))
	var video *VideoDTO
	for _, ph := range v.Photos {
		large, thumb := s.signer.SignURL(ph.LargeKey, now), s.signer.SignURL(ph.ThumbKey, now)
		if large == "" || thumb == "" {
			continue
		}
		if ph.Kind == domain.MediaKindVideo {
			video = &VideoDTO{ID: ph.ID, Width: ph.Width, Height: ph.Height, DurationMS: ph.DurationMS, URL: large, PosterURL: thumb}
			continue
		}
		photos = append(photos, PhotoDTO{ID: ph.ID, Width: ph.Width, Height: ph.Height, URL: large, ThumbURL: thumb})
	}
	state := ""
	if v.IsMine {
		state = v.ModerationState
	}
	return PostDTO{
		ModerationState: state,
		ID:              v.ID, Status: v.Status, FailureReason: v.FailureReason, Body: v.Body,
		CreatedAt: v.CreatedAt, PublishedAt: v.PublishedAt, Author: v.Author, Photos: photos, Video: video,
		LikeCount: v.LikeCount, CommentCount: v.CommentCount, LikedByMe: v.LikedByMe, SavedByMe: v.SavedByMe, IsMine: v.IsMine, Page: v.Page,
		EditedAt: v.EditedAt,
	}
}

func parseCursor(cursor string) (*domain.Cursor, error) {
	if cursor == "" {
		return nil, nil
	}
	c, err := domain.DecodeCursor(cursor)
	if err != nil {
		return nil, err
	}
	c.At = c.At.UTC()
	return &c, nil
}

func clampFeedLimit(limit int) int {
	switch {
	case limit <= 0:
		return defaultFeedLimit
	case limit > maxFeedLimit:
		return maxFeedLimit
	}
	return limit
}

// newUUIDv4 generates media ids in Go because object keys embed them before
// the row exists.
func newUUIDv4() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(fmt.Sprintf("crypto/rand: %v", err))
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	h := hex.EncodeToString(b[:])
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}
