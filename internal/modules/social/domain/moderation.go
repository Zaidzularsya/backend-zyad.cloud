package domain

import (
	"errors"
	"strings"
	"time"
	"unicode/utf8"
)

// audit_logs events written by moderator actions (module 'social').
const (
	AuditPostRestored           = "social.post_restored"
	AuditPostRemoved            = "social.post_removed"
	AuditCommentRemoved         = "social.comment_removed"
	AuditCommentRestored        = "social.comment_restored"
	AuditCommentRemovedByTenant = "social.comment_removed_by_tenant"
	AuditUserSuspended          = "social.user_suspended"
	AuditUserUnsuspended        = "social.user_unsuspended"
	AuditReportDismissed        = "social.report_dismissed"
)

// Moderation states (social_posts / social_comments.moderation_state).
const (
	ModerationVisible = "visible"
	ModerationHidden  = "hidden_pending_review"
	ModerationRemoved = "removed"
)

// Report statuses other than open.
const (
	ReportStatusResolved  = "resolved"
	ReportStatusDismissed = "dismissed"
)

// ModerationReasonMaxChars is the longest moderator reason, counted in characters.
const ModerationReasonMaxChars = 500

// ReportDismissedByAuthorNote is the resolution note when the author deletes a
// reported post.
const ReportDismissedByAuthorNote = "dihapus penulis"

var (
	// ErrModerationInvalid covers a missing/overlong reason, a bad filter or a bad `until`.
	ErrModerationInvalid = errors.New("moderation request invalid")
	// ErrModerationStateConflict means the target is already in the requested state.
	ErrModerationStateConflict = errors.New("moderation state conflict")
	// ErrPostDeletedByAuthor: a moderator cannot act on a post its author deleted.
	ErrPostDeletedByAuthor = errors.New("post deleted by author")
	ErrReportNotFound      = errors.New("report not found")
	ErrMediaNotFound       = errors.New("media not found")
)

// NormalizeReason trims a moderator reason and enforces 1..ModerationReasonMaxChars characters.
func NormalizeReason(reason string) (string, error) {
	reason = strings.TrimSpace(reason)
	if reason == "" || utf8.RuneCountInString(reason) > ModerationReasonMaxChars {
		return "", ErrModerationInvalid
	}
	return reason, nil
}

// QueueFilter selects reports grouped per target; After is the keyset cursor
// (latest_report_at, target_id) and Limit is already clamped by the service.
type QueueFilter struct {
	Status     string
	TargetType string
	After      *Cursor
	Limit      int
}

// TargetPerson is an author reference in moderation read models.
type TargetPerson struct {
	ID       string  `json:"id"`
	Name     string  `json:"name"`
	Username *string `json:"username"`
}

// TargetSummary is the compact target shown in the queue.
type TargetSummary struct {
	Excerpt         string        `json:"excerpt"`
	Author          *TargetPerson `json:"author"`
	ModerationState string        `json:"moderation_state"`
	PhotoCount      int           `json:"photo_count"`
}

// QueueItem is one target with its grouped reports.
type QueueItem struct {
	TargetType     string         `json:"target_type"`
	TargetID       string         `json:"target_id"`
	Target         TargetSummary  `json:"target"`
	ReportCount    int            `json:"report_count"`
	Reasons        map[string]int `json:"reasons"`
	LatestReportAt time.Time      `json:"latest_report_at"`
}

// ModerationSummary feeds the badge in the admin UI.
type ModerationSummary struct {
	OpenReports         int `json:"open_reports"`
	HiddenPendingReview int `json:"hidden_pending_review"`
}

// ReportEntry is one report of a target.
type ReportEntry struct {
	ID             string     `json:"id"`
	ReporterID     string     `json:"reporter_id"`
	ReporterName   string     `json:"reporter_name"`
	Reason         string     `json:"reason"`
	Note           *string    `json:"note"`
	Status         string     `json:"status"`
	CreatedAt      time.Time  `json:"created_at"`
	ResolvedAt     *time.Time `json:"resolved_at"`
	ResolutionNote *string    `json:"resolution_note"`
}

// ModerationEvent is one audit_logs row about a target.
type ModerationEvent struct {
	Event       string    `json:"event"`
	ActorUserID *string   `json:"actor_user_id"`
	ActorName   *string   `json:"actor_name"`
	Reason      string    `json:"reason"`
	CreatedAt   time.Time `json:"created_at"`
}

// TargetPhoto is a photo of a post target. Moderators fetch the bytes through
// the media content endpoint; storage keys never leave the server.
type TargetPhoto struct {
	ID              string `json:"id"`
	Width           int    `json:"width"`
	Height          int    `json:"height"`
	QuarantineState string `json:"quarantine_state"`
}

// TargetPage is the page a post was published as.
type TargetPage struct {
	OrganizationID string `json:"organization_id"`
	Name           string `json:"name"`
}

// TargetDetail is the full content of a reported target.
type TargetDetail struct {
	TargetType      string            `json:"target_type"`
	TargetID        string            `json:"target_id"`
	Body            string            `json:"body"`
	Author          *TargetPerson     `json:"author"`
	Page            *TargetPage       `json:"page"`
	PostID          *string           `json:"post_id"`
	ModerationState string            `json:"moderation_state"`
	DeletedByAuthor bool              `json:"deleted_by_author"`
	Photos          []TargetPhoto     `json:"photos"`
	Reports         []ReportEntry     `json:"reports"`
	History         []ModerationEvent `json:"history"`
}
