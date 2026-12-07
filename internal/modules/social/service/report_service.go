package service

import (
	"context"
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"

	inboxservice "zyad.cloud/internal/modules/inbox/service"
	"zyad.cloud/internal/modules/social/domain"
)

// ReportStore is the report persistence (repository.ReportRepository).
type ReportStore interface {
	Create(ctx context.Context, in domain.ReportInput, now time.Time) (report domain.Report, created, autoHidden bool, err error)
}

// ModerationNotifier tells the super admins that a post was hidden automatically
// (adapter in internal/app, so the social module imports no notification code).
type ModerationNotifier interface {
	PostAutoHidden(ctx context.Context, postID, excerpt string, reportCount int) error
}

// ReportDTO is a report ready for the delivery layer.
type ReportDTO struct {
	ID         string
	TargetType string
	TargetID   string
	Reason     string
	Note       *string
	CreatedAt  time.Time
}

const autoHideExcerptChars = 120

// ReportService implements user reports and the auto-hide notification.
type ReportService struct {
	store      ReportStore
	notifier   ModerationNotifier
	suspension SuspensionChecker
	clock      func() time.Time
	notify     notifier
}

func NewReportService(store ReportStore, notifier ModerationNotifier, clock func() time.Time) *ReportService {
	if clock == nil {
		clock = time.Now
	}
	return &ReportService{store: store, notifier: notifier, clock: clock}
}

// WithSuspension makes suspended users unable to report.
func (s *ReportService) WithSuspension(g SuspensionChecker) *ReportService {
	s.suspension = g
	return s
}

// WithNotifications tells the post author when their post is hidden automatically.
func (s *ReportService) WithNotifications(sink inboxservice.Sink, lookup NotifyLookup) *ReportService {
	s.notify = notifier{sink: sink, lookup: lookup}
	return s
}

// Report files a report; created is false when the reporter already has an open
// report on the target. The email goes out only for the report that actually
// hid the post, after the transaction committed; a failed email is logged, not returned.
func (s *ReportService) Report(ctx context.Context, reporterID string, in domain.ReportInput) (ReportDTO, bool, error) {
	now := s.clock().UTC()
	if err := requireNotSuspended(ctx, s.suspension, reporterID, now); err != nil {
		return ReportDTO{}, false, err
	}
	in, err := domain.NormalizeReport(in)
	if err != nil {
		return ReportDTO{}, false, err
	}
	if !feedUUIDPattern.MatchString(in.TargetID) {
		return ReportDTO{}, false, targetNotFound(in.TargetType)
	}
	in.ReporterID = reporterID
	r, created, autoHidden, err := s.store.Create(ctx, in, now)
	if err != nil {
		return ReportDTO{}, false, err
	}
	if autoHidden {
		s.notify.postHidden(context.WithoutCancel(ctx), r.TargetID)
	}
	if autoHidden && s.notifier != nil {
		if err := s.notifier.PostAutoHidden(context.WithoutCancel(ctx), r.TargetID, excerpt(r.TargetExcerpt), r.EligibleCount); err != nil {
			slog.WarnContext(ctx, "social auto-hide notification failed", "post_id", r.TargetID, "error", err)
		}
	}
	return ReportDTO{ID: r.ID, TargetType: r.TargetType, TargetID: r.TargetID, Reason: r.Reason, Note: r.Note, CreatedAt: r.CreatedAt}, created, nil
}

func targetNotFound(targetType string) error {
	switch targetType {
	case domain.ReportTargetComment:
		return domain.ErrCommentNotFound
	case domain.ReportTargetUser:
		return domain.ErrSocialUserNotFound
	}
	return domain.ErrPostNotFound
}

func excerpt(body string) string {
	body = strings.Join(strings.Fields(body), " ")
	if utf8.RuneCountInString(body) <= autoHideExcerptChars {
		return body
	}
	return string([]rune(body)[:autoHideExcerptChars]) + "..."
}
