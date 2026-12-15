package domain

import (
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	MaxPostBodyRunes    = 2000
	MaxCommentBodyRunes = 1000
	MaxPhotosPerPost    = 4
	MaxPhotoBytes       = 10 << 20
	MaxEventsPerBatch   = 100
)

// Post statuses (social_posts.status).
const (
	PostProcessing = "processing"
	PostPublished  = "published"
	PostFailed     = "failed"
)

// Media object statuses (social_media_objects.status).
const (
	MediaUploading  = "uploading"
	MediaQueued     = "queued"
	MediaProcessing = "processing"
	MediaReady      = "ready"
	MediaFailed     = "failed"
	MediaDeleted    = "deleted"
)

var (
	ErrPostEmpty            = errors.New("post has no text and no photo")
	ErrPostBodyTooLong      = errors.New("post body too long")
	ErrTooManyPhotos        = errors.New("too many photos")
	ErrUnsupportedMediaType = errors.New("unsupported media type")
	ErrUploadPurposeInvalid = errors.New("upload purpose must be post or dm")
	ErrMediaTooLarge        = errors.New("media size out of range")
	ErrMediaInvalid         = errors.New("media invalid")
	ErrMediaQuotaExceeded   = errors.New("media quota exceeded")
	ErrMediaStorageFull     = errors.New("media storage full")
	ErrMediaStateChanged    = errors.New("media state changed")
	ErrPostNotFound         = errors.New("post not found")
	ErrCommentInvalid       = errors.New("comment invalid")
	ErrCommentParentInvalid = errors.New("comment parent invalid")
	ErrCommentNotFound      = errors.New("comment not found")
	ErrFeedScopeUnsupported = errors.New("feed scope unsupported")
	ErrRegionNotSet         = errors.New("viewer region not set")
	ErrCursorInvalid        = errors.New("cursor invalid")
	ErrEventInvalid         = errors.New("event invalid")
	ErrLeaseLost            = errors.New("media lease lost")

	// Relations (3b-2a). ErrSocialUserNotFound is deliberately separate from
	// ErrUserNotFound, which the claim flow maps to an email-specific message.
	ErrSocialUserNotFound = errors.New("social user not found")
	ErrCannotFollowSelf   = errors.New("cannot follow self")
	ErrCannotTargetSelf   = errors.New("cannot block or mute self")

	// Pages (3b-2b).
	ErrPageNotAllowed = errors.New("organization cannot activate a social page")
	ErrPageNotActive  = errors.New("social page is not active")
	ErrPageNotFound   = errors.New("social page not found")

	// Moderation (3c): the acting user is suspended from social writes.
	ErrSocialSuspended = errors.New("social user suspended")

	// Edits (phase B): the post exists but cannot be edited (not published, or
	// removed by a moderator), or the platform edit window has passed.
	ErrPostNotEditable   = errors.New("post not editable")
	ErrEditWindowExpired = errors.New("post edit window expired")
)

// EditAllowed reports whether a post published at publishedAt may still be
// edited at now. windowMinutes <= 0 disables the window (always allowed); with
// a window, a post that was never published is not editable.
func EditAllowed(publishedAt *time.Time, now time.Time, windowMinutes int) bool {
	if windowMinutes <= 0 {
		return true
	}
	if publishedAt == nil {
		return false
	}
	return !now.After(publishedAt.Add(time.Duration(windowMinutes) * time.Minute))
}

// Page statuses (social_pages.status).
const (
	PageActive   = "active"
	PageInactive = "inactive"
)

// Page is the social_pages row: an organization's official page. Display data
// is a snapshot taken in the tenant context, because the source tables are RLS.
type Page struct {
	OrganizationID   string
	Status           string
	DisplayName      string
	LogoURL          *string
	ServiceAreaCodes []string
	ActivatedAt      time.Time
	RefreshedAt      time.Time
}

// PageSnapshot is the display data copied into social_pages.
type PageSnapshot struct {
	DisplayName      string
	LogoURL          *string
	ServiceAreaCodes []string
}

// FeedScope selects which feed ListFeed builds.
type FeedScope string

const (
	ScopeGlobal    FeedScope = "global"
	ScopeFollowing FeedScope = "following"
	ScopeRegion    FeedScope = "region"
)

// Server-written event types for relations (never accepted from clients).
const (
	EventFollow = "follow"
	EventSave   = "save"
	EventHide   = "hide"
)

// UserSummary is a compact user row for follow/block/mute lists. At is the
// relation's created_at and drives the keyset cursor.
type UserSummary struct {
	ID           string
	Name         string
	Username     *string
	AvatarURL    *string
	FollowedByMe bool
	At           time.Time
}

// Post mirrors social_posts.
type Post struct {
	ID            string
	AuthorUserID  string
	Body          string
	Status        string
	FailureReason *string
	LikeCount     int
	CommentCount  int
	CreatedAt     time.Time
	PublishedAt   *time.Time
	DeletedAt     *time.Time
	DeletedBy     *string
	// PageOrganizationID is set when the post was published as a tenant page.
	PageOrganizationID *string
	// ModerationState is visible | hidden_pending_review | removed.
	ModerationState string
	// EditedAt is set once the author has edited the post.
	EditedAt *time.Time
}

// PageBadge is the page a post was published as (the official badge in the feed).
type PageBadge struct {
	OrganizationID string
	Name           string
	LogoURL        *string
}

// MediaObject mirrors social_media_objects.
type MediaObject struct {
	ID            string
	OwnerUserID   string
	Kind          string
	Status        string
	SourceKey     *string
	ContentType   *string
	DeclaredBytes *int64
	SizeBytes     int64
	Key1080       *string
	Key320        *string
	Width         *int
	Height        *int
	PostID        *string
	Position      *int
	Attempts      int
	LeaseUntil    *time.Time
	NextAttemptAt *time.Time
	Error         *string
	CreatedAt     time.Time
	ProcessedAt   *time.Time
	DeletedAt     *time.Time
	PurgeAfter    *time.Time

	QuarantineState    string
	QuarantineAttempts int
	// QuarantineToken is the generation of the row's quarantine job; only the
	// claim holding the current token may mark progress or delete objects.
	QuarantineToken int64
}

// ReadyMedia is the processed result of one photo, handed from the worker to
// the repository.
type ReadyMedia struct {
	LargeKey, ThumbKey string
	Width, Height      int
	SizeBytes          int64
	// DurationMS is set for a video (nil for a photo).
	DurationMS *int
}

// Comment mirrors social_comments.
type Comment struct {
	ID              string
	PostID          string
	AuthorUserID    string
	ParentCommentID *string
	Body            string
	ReplyCount      int
	CreatedAt       time.Time
	DeletedAt       *time.Time
	DeletedBy       *string
	// ModerationState is visible | removed.
	ModerationState string
}

type AuthorView struct {
	ID        string
	Name      string
	Username  *string
	AvatarURL *string
}

// PhotoView carries storage keys; the delivery layer turns them into signed URLs.
type PhotoView struct {
	ID            string
	Width, Height int
	LargeKey      string
	ThumbKey      string
	// Kind is photo or video; for a video LargeKey is the MP4 and ThumbKey the poster.
	Kind       string
	DurationMS int
}

type PostView struct {
	Post
	Author    AuthorView
	Photos    []PhotoView
	LikedByMe bool
	SavedByMe bool
	IsMine    bool
	// Page is nil for personal posts.
	Page *PageBadge
	// SavedAt is set only by the saved list (keyset cursor of that list).
	SavedAt *time.Time
}

type CommentView struct {
	Comment
	Author  AuthorView
	Replies []CommentView
	IsMine  bool
	Deleted bool
	// RemovedByModerator marks a placeholder produced by moderation (Deleted is also true).
	RemovedByModerator bool
}

// Event is one feed impression/interaction record.
type Event struct {
	UserID    *string
	PostID    string
	Type      string
	Surface   string
	DwellMS   *int
	CreatedAt time.Time
}

// NormalizePostBody trims body and validates it against the photo count.
func NormalizePostBody(body string, photoCount int) (string, error) {
	if photoCount > MaxPhotosPerPost {
		return "", ErrTooManyPhotos
	}
	body = strings.TrimSpace(body)
	if utf8.RuneCountInString(body) > MaxPostBodyRunes {
		return "", ErrPostBodyTooLong
	}
	if body == "" && photoCount == 0 {
		return "", ErrPostEmpty
	}
	return body, nil
}

// NormalizeCommentBody trims body; it must be 1..MaxCommentBodyRunes runes.
func NormalizeCommentBody(body string) (string, error) {
	body = strings.TrimSpace(body)
	n := utf8.RuneCountInString(body)
	if n == 0 || n > MaxCommentBodyRunes {
		return "", ErrCommentInvalid
	}
	return body, nil
}

// PhotoExtension maps a declared content type to a file extension and checks
// the declared size (1..MaxPhotoBytes).
func PhotoExtension(contentType string, size int64) (string, error) {
	var ext string
	switch contentType {
	case "image/jpeg":
		ext = "jpg"
	case "image/png":
		ext = "png"
	case "image/webp":
		ext = "webp"
	default:
		return "", ErrUnsupportedMediaType
	}
	if size < 1 || size > MaxPhotoBytes {
		return "", ErrMediaTooLarge
	}
	return ext, nil
}

// Cursor is a keyset position (published_at, id) for feed pagination.
type Cursor struct {
	At time.Time
	ID string
}

// Encode returns base64url (no padding) of "RFC3339Nano|uuid".
func (c Cursor) Encode() string {
	raw := c.At.UTC().Format(time.RFC3339Nano) + "|" + c.ID
	return base64.RawURLEncoding.EncodeToString([]byte(raw))
}

func DecodeCursor(s string) (Cursor, error) {
	raw, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return Cursor{}, ErrCursorInvalid
	}
	ts, id, ok := strings.Cut(string(raw), "|")
	if !ok || !uuidPattern.MatchString(id) {
		return Cursor{}, ErrCursorInvalid
	}
	at, err := time.Parse(time.RFC3339Nano, ts)
	if err != nil {
		return Cursor{}, ErrCursorInvalid
	}
	return Cursor{At: at, ID: id}, nil
}

// MediaKeys builds object keys using the UTC year/month of at.
func MediaKeys(mediaID string, at time.Time, ext string) (source, large, thumb string) {
	u := at.UTC()
	ym := fmt.Sprintf("%04d/%02d", u.Year(), int(u.Month()))
	return fmt.Sprintf("upload/%s/%s.%s", ym, mediaID, ext),
		fmt.Sprintf("photo/%s/%s_1080.webp", ym, mediaID),
		fmt.Sprintf("photo/%s/%s_320.webp", ym, mediaID)
}

// SniffImage detects JPEG/PNG/WebP by magic bytes.
func SniffImage(head []byte) (string, bool) {
	switch {
	case len(head) >= 3 && head[0] == 0xFF && head[1] == 0xD8 && head[2] == 0xFF:
		return "image/jpeg", true
	case len(head) >= 8 && string(head[:8]) == "\x89PNG\r\n\x1a\n":
		return "image/png", true
	case len(head) >= 12 && string(head[:4]) == "RIFF" && string(head[8:12]) == "WEBP":
		return "image/webp", true
	}
	return "", false
}

// Quarantine states (social_media_objects.quarantine_state, spec §5.6).
const (
	QuarantineNone           = "none"
	QuarantinePending        = "pending"
	QuarantineQuarantined    = "quarantined"
	QuarantineRestorePending = "restore_pending"
	QuarantinePurgePending   = "purge_pending"
	QuarantinePurged         = "purged"
)

// QuarantineRetryDelay is the wait after the attempt-th failed quarantine job
// (1-based). It never gives up: past the third attempt it retries hourly.
func QuarantineRetryDelay(attempt int) time.Duration {
	switch {
	case attempt <= 1:
		return 30 * time.Second
	case attempt == 2:
		return 2 * time.Minute
	case attempt == 3:
		return 10 * time.Minute
	}
	return time.Hour
}

// RetryDelay is the wait after the attempt-th failed processing attempt
// (1-based). Attempts beyond the third are not retried.
func RetryDelay(attempt int) (time.Duration, bool) {
	switch attempt {
	case 1:
		return 30 * time.Second, true
	case 2:
		return 2 * time.Minute, true
	case 3:
		return 10 * time.Minute, true
	}
	return 0, false
}

// Profile is the public profile of a user as seen by one viewer. It carries
// no contact (email/phone), tenant or billing data. FollowerCount counts only
// followers whose account is active (the single definition, also used by the
// follow/unfollow response).
type Profile struct {
	ID             string
	Name           string
	Username       *string
	AvatarURL      *string
	Bio            *string
	RegionCode     *string
	FollowerCount  int
	FollowingCount int
	PostCount      int
	FollowedByMe   bool
	FollowsMe      bool
	IsMe           bool
	MutedByMe      bool
}

// AnonymousViewerID is the viewer id for reads on behalf of logged-out
// visitors. It matches no user, so block/like/save lookups never hit.
const AnonymousViewerID = "00000000-0000-0000-0000-000000000000"

// PublicPage is the viewer-facing business page: snapshot display data plus
// counters. It deliberately carries no contact, member or billing data.
type PublicPage struct {
	OrganizationID string
	// Slug is organizations.slug, the stable public handle of the page.
	Slug             string
	Name             string
	LogoURL          *string
	ServiceAreaCodes []string
	FollowerCount    int
	PostCount        int
	FollowedByMe     bool
	// LandingURL is https://<host> of the organization's active custom domain,
	// else its active subdomain; nil when it has neither.
	LandingURL *string
}
