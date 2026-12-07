package service

import (
	"context"
	"errors"
	"io"
	"time"

	inboxservice "zyad.cloud/internal/modules/inbox/service"
	"zyad.cloud/internal/modules/social/domain"
	"zyad.cloud/internal/platform/storage"
)

// ModerationStore is the moderation persistence (repository.ModerationRepository).
type ModerationStore interface {
	ListQueue(ctx context.Context, f domain.QueueFilter) ([]domain.QueueItem, error)
	GetTarget(ctx context.Context, targetType, targetID string) (domain.TargetDetail, error)
	Summary(ctx context.Context) (domain.ModerationSummary, error)
	SetPostState(ctx context.Context, postID, actorID, reason string, remove bool, now time.Time) error
	SetCommentState(ctx context.Context, commentID, actorID, reason string, remove bool, scopeOrgID string, now time.Time) error
	Suspend(ctx context.Context, userID, actorID, reason string, until *time.Time, now time.Time) error
	Unsuspend(ctx context.Context, userID, actorID, reason string, now time.Time) error
	DismissReport(ctx context.Context, reportID, actorID, reason string, now time.Time) error
	MediaForContent(ctx context.Context, mediaID string) (domain.MediaObject, error)
	StorageUsage(ctx context.Context) (active, quarantine int64, err error)
	UserQuotaOverride(ctx context.Context, userID string) (*int64, error)
	SetUserQuota(ctx context.Context, userID, actorID, reason string, quota *int64, now time.Time) error
	ListQuarantine(ctx context.Context, f domain.QuarantineFilter) ([]domain.QuarantineItem, error)
	PurgePost(ctx context.Context, postID, actorID, reason string, now time.Time) (domain.PurgeResult, error)
}

// UserUsage reads how many live media bytes a user holds (repository.MediaRepository).
type UserUsage interface {
	UserQuotaBytes(ctx context.Context, userID string) (int64, error)
}

// ModerationObjects is the part of the social bucket the content endpoint reads.
type ModerationObjects interface {
	Open(ctx context.Context, key string) (io.ReadCloser, string, error)
}

const (
	queueDefaultLimit = 20
	queueMaxLimit     = 100
)

// QueuePage is one page of the moderation queue.
type QueuePage struct {
	Items      []domain.QueueItem
	NextCursor string
}

// ModerationService implements the super admin moderation use cases and the
// tenant removal of comments on its own page posts.
type ModerationService struct {
	store   ModerationStore
	objects ModerationObjects
	clock   func() time.Time
	limits  FeedLimits
	usage   UserUsage
	notify  notifier
}

func NewModerationService(store ModerationStore, objects ModerationObjects, clock func() time.Time) *ModerationService {
	if clock == nil {
		clock = time.Now
	}
	return &ModerationService{store: store, objects: objects, clock: clock}
}

// WithStorage sets the byte budgets (default user quota, bucket cap) and the
// per-user usage reader used by the storage and quota endpoints.
func (s *ModerationService) WithStorage(limits FeedLimits, usage UserUsage) *ModerationService {
	s.limits, s.usage = limits, usage
	return s
}

// WithNotifications tells a post author when a moderator removes their post.
func (s *ModerationService) WithNotifications(sink inboxservice.Sink, lookup NotifyLookup) *ModerationService {
	s.notify = notifier{sink: sink, lookup: lookup}
	return s
}

// Queue lists reports per target. status defaults to open, limit to 20 (max 100).
func (s *ModerationService) Queue(ctx context.Context, status, targetType, cursor string, limit int) (QueuePage, error) {
	f := domain.QueueFilter{Status: status, TargetType: targetType, Limit: limit}
	if f.Status == "" {
		f.Status = domain.ReportStatusOpen
	}
	switch f.Status {
	case domain.ReportStatusOpen, domain.ReportStatusResolved, domain.ReportStatusDismissed:
	default:
		return QueuePage{}, domain.ErrModerationInvalid
	}
	switch f.TargetType {
	case "", domain.ReportTargetPost, domain.ReportTargetComment, domain.ReportTargetUser:
	default:
		return QueuePage{}, domain.ErrModerationInvalid
	}
	if f.Limit <= 0 {
		f.Limit = queueDefaultLimit
	}
	if f.Limit > queueMaxLimit {
		f.Limit = queueMaxLimit
	}
	if cursor != "" {
		c, err := domain.DecodeCursor(cursor)
		if err != nil {
			return QueuePage{}, err
		}
		f.After = &c
	}
	items, err := s.store.ListQueue(ctx, f)
	if err != nil {
		return QueuePage{}, err
	}
	page := QueuePage{Items: items}
	if len(items) == f.Limit {
		last := items[len(items)-1]
		page.NextCursor = domain.Cursor{At: last.LatestReportAt, ID: last.TargetID}.Encode()
	}
	return page, nil
}

func (s *ModerationService) Target(ctx context.Context, targetType, targetID string) (domain.TargetDetail, error) {
	switch targetType {
	case domain.ReportTargetPost, domain.ReportTargetComment, domain.ReportTargetUser:
	default:
		return domain.TargetDetail{}, domain.ErrModerationInvalid
	}
	if !feedUUIDPattern.MatchString(targetID) {
		return domain.TargetDetail{}, targetNotFound(targetType)
	}
	return s.store.GetTarget(ctx, targetType, targetID)
}

func (s *ModerationService) Summary(ctx context.Context) (domain.ModerationSummary, error) {
	return s.store.Summary(ctx)
}

func (s *ModerationService) RestorePost(ctx context.Context, actorID, postID, reason string) error {
	return s.postState(ctx, actorID, postID, reason, false)
}

func (s *ModerationService) RemovePost(ctx context.Context, actorID, postID, reason string) error {
	return s.postState(ctx, actorID, postID, reason, true)
}

func (s *ModerationService) postState(ctx context.Context, actorID, postID, reason string, remove bool) error {
	reason, err := domain.NormalizeReason(reason)
	if err != nil {
		return err
	}
	if !feedUUIDPattern.MatchString(postID) {
		return domain.ErrPostNotFound
	}
	if err := s.store.SetPostState(ctx, postID, actorID, reason, remove, s.clock().UTC()); err != nil {
		return err
	}
	if remove {
		s.notify.postHidden(context.WithoutCancel(ctx), postID)
	}
	return nil
}

func (s *ModerationService) RemoveComment(ctx context.Context, actorID, commentID, reason string) error {
	return s.commentState(ctx, actorID, commentID, reason, true, "")
}

func (s *ModerationService) RestoreComment(ctx context.Context, actorID, commentID, reason string) error {
	return s.commentState(ctx, actorID, commentID, reason, false, "")
}

// RemovePageComment is the tenant action: only comments on a post published as
// organizationID's page can be removed.
func (s *ModerationService) RemovePageComment(ctx context.Context, organizationID, actorID, commentID, reason string) error {
	return s.commentState(ctx, actorID, commentID, reason, true, organizationID)
}

func (s *ModerationService) commentState(ctx context.Context, actorID, commentID, reason string, remove bool, scopeOrgID string) error {
	reason, err := domain.NormalizeReason(reason)
	if err != nil {
		return err
	}
	if !feedUUIDPattern.MatchString(commentID) {
		return domain.ErrCommentNotFound
	}
	return s.store.SetCommentState(ctx, commentID, actorID, reason, remove, scopeOrgID, s.clock().UTC())
}

// Suspend suspends a user from social; until must be in the future (nil = no end).
func (s *ModerationService) Suspend(ctx context.Context, actorID, userID, reason string, until *time.Time) error {
	reason, err := domain.NormalizeReason(reason)
	if err != nil {
		return err
	}
	if !feedUUIDPattern.MatchString(userID) {
		return domain.ErrSocialUserNotFound
	}
	if userID == actorID {
		return domain.ErrCannotTargetSelf
	}
	now := s.clock().UTC()
	if until != nil {
		u := until.UTC()
		if !u.After(now) {
			return domain.ErrModerationInvalid
		}
		until = &u
	}
	return s.store.Suspend(ctx, userID, actorID, reason, until, now)
}

func (s *ModerationService) Unsuspend(ctx context.Context, actorID, userID, reason string) error {
	reason, err := domain.NormalizeReason(reason)
	if err != nil {
		return err
	}
	if !feedUUIDPattern.MatchString(userID) {
		return domain.ErrSocialUserNotFound
	}
	return s.store.Unsuspend(ctx, userID, actorID, reason, s.clock().UTC())
}

func (s *ModerationService) DismissReport(ctx context.Context, actorID, reportID, reason string) error {
	reason, err := domain.NormalizeReason(reason)
	if err != nil {
		return err
	}
	if !feedUUIDPattern.MatchString(reportID) {
		return domain.ErrReportNotFound
	}
	return s.store.DismissReport(ctx, reportID, actorID, reason, s.clock().UTC())
}

// MediaContent opens a photo variant for a moderator. The key follows the
// object's quarantine state: public keys while none/pending, quarantine/ keys
// while quarantined/purge_pending. During a move (pending, restore_pending)
// the object may already sit under either key, so the first miss falls back
// to the other. A purged object, or one missing under every candidate key, is
// ErrMediaNotFound. The caller closes the reader.
func (s *ModerationService) MediaContent(ctx context.Context, mediaID, variant string) (io.ReadCloser, string, error) {
	if variant == "" {
		variant = "large"
	}
	if variant != "large" && variant != "thumb" {
		return nil, "", domain.ErrModerationInvalid
	}
	if !feedUUIDPattern.MatchString(mediaID) {
		return nil, "", domain.ErrMediaNotFound
	}
	m, err := s.store.MediaForContent(ctx, mediaID)
	if err != nil {
		return nil, "", err
	}
	key := m.Key1080
	if variant == "thumb" {
		key = m.Key320
	}
	if key == nil {
		return nil, "", domain.ErrMediaNotFound
	}
	var candidates []string
	switch m.QuarantineState {
	case domain.QuarantineNone:
		candidates = []string{*key}
	case domain.QuarantinePending, domain.QuarantineRestorePending:
		candidates = []string{*key, QuarantineKey(*key)}
	case domain.QuarantineQuarantined, domain.QuarantinePurgePending:
		candidates = []string{QuarantineKey(*key)}
	default:
		return nil, "", domain.ErrMediaNotFound
	}
	for _, k := range candidates {
		rc, contentType, err := s.objects.Open(ctx, k)
		if errors.Is(err, storage.ErrObjectNotFound) {
			continue
		}
		if err != nil {
			return nil, "", err
		}
		return rc, contentType, nil
	}
	return nil, "", domain.ErrMediaNotFound
}

// Storage reports bucket usage against SOCIAL_MEDIA_TOTAL_CAP_BYTES.
func (s *ModerationService) Storage(ctx context.Context) (domain.StorageUsage, error) {
	active, quarantine, err := s.store.StorageUsage(ctx)
	if err != nil {
		return domain.StorageUsage{}, err
	}
	return domain.NewStorageUsage(active, quarantine, s.limits.TotalCapBytes), nil
}

// UserQuota returns the user's override (nil = default), the default and the live usage.
func (s *ModerationService) UserQuota(ctx context.Context, userID string) (domain.UserQuota, error) {
	if !feedUUIDPattern.MatchString(userID) {
		return domain.UserQuota{}, domain.ErrSocialUserNotFound
	}
	override, err := s.store.UserQuotaOverride(ctx, userID)
	if err != nil {
		return domain.UserQuota{}, err
	}
	q := domain.UserQuota{QuotaBytes: override, DefaultBytes: s.limits.UserQuotaBytes}
	if s.usage != nil {
		if q.UsedBytes, err = s.usage.UserQuotaBytes(ctx, userID); err != nil {
			return domain.UserQuota{}, err
		}
	}
	return q, nil
}

// SetUserQuota sets the per-user media quota; nil restores the default.
// A quota must be within 0..domain.MaxUserQuotaBytes.
func (s *ModerationService) SetUserQuota(ctx context.Context, actorID, userID, reason string, quota *int64) error {
	reason, err := domain.NormalizeReason(reason)
	if err != nil {
		return err
	}
	if !feedUUIDPattern.MatchString(userID) {
		return domain.ErrSocialUserNotFound
	}
	if quota != nil && (*quota < 0 || *quota > domain.MaxUserQuotaBytes) {
		return domain.ErrQuotaInvalid
	}
	return s.store.SetUserQuota(ctx, userID, actorID, reason, quota, s.clock().UTC())
}

// QuarantinePage is one page of the quarantine list.
type QuarantinePage struct {
	Items      []domain.QuarantineItem
	NextCursor string
}

// Quarantine lists posts whose media is quarantined; userID and before are optional filters.
func (s *ModerationService) Quarantine(ctx context.Context, userID string, before *time.Time, cursor string, limit int) (QuarantinePage, error) {
	if userID != "" && !feedUUIDPattern.MatchString(userID) {
		return QuarantinePage{}, domain.ErrModerationInvalid
	}
	f := domain.QuarantineFilter{UserID: userID, Before: before, Limit: limit}
	if f.Limit <= 0 {
		f.Limit = queueDefaultLimit
	}
	if f.Limit > queueMaxLimit {
		f.Limit = queueMaxLimit
	}
	if cursor != "" {
		c, err := domain.DecodeCursor(cursor)
		if err != nil {
			return QuarantinePage{}, err
		}
		f.After = &c
	}
	items, err := s.store.ListQuarantine(ctx, f)
	if err != nil {
		return QuarantinePage{}, err
	}
	page := QuarantinePage{Items: items}
	if len(items) == f.Limit {
		last := items[len(items)-1]
		page.NextCursor = domain.Cursor{At: last.DeletedAt, ID: last.PostID}.Encode()
	}
	return page, nil
}

// PurgePost queues permanent deletion of a post's quarantined files. The
// delivery layer must already have checked platform.social.purge.
func (s *ModerationService) PurgePost(ctx context.Context, actorID, postID, reason string) (domain.PurgeResult, error) {
	reason, err := domain.NormalizeReason(reason)
	if err != nil {
		return domain.PurgeResult{}, err
	}
	if !feedUUIDPattern.MatchString(postID) {
		return domain.PurgeResult{}, domain.ErrPostNotFound
	}
	return s.store.PurgePost(ctx, postID, actorID, reason, s.clock().UTC())
}
