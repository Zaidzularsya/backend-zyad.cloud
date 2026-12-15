package domain

import (
	"errors"
	"strings"
	"time"
	"unicode/utf8"
)

// Report targets and reasons (social_reports check constraints).
const (
	ReportTargetPost    = "post"
	ReportTargetComment = "comment"
	ReportTargetUser    = "user"

	ReportReasonOther = "other"

	ReportStatusOpen = "open"

	// ReportNoteMaxChars is the longest report note, counted in characters.
	ReportNoteMaxChars = 500
	// AutoHideReporters is how many eligible distinct reporters hide a post.
	AutoHideReporters = 3
	// ReporterMinAge is the minimum account age for a report to count toward auto-hide.
	ReporterMinAge = 24 * time.Hour
)

var (
	ErrReportInvalid = errors.New("report invalid")
	ErrReportSelf    = errors.New("cannot report own content")
)

var reportReasons = map[string]bool{
	"spam": true, "gambling": true, "pornography": true, "sara": true, "violence": true, "fraud": true, ReportReasonOther: true,
}

// ReportInput is a validated report request.
type ReportInput struct {
	ReporterID string
	TargetType string
	TargetID   string
	Reason     string
	Note       *string
}

// Report is a stored social_reports row. EligibleCount and TargetExcerpt are
// only set by ReportRepository.Create for post targets (the auto-hide email).
type Report struct {
	ID         string
	TargetType string
	TargetID   string
	Reason     string
	Note       *string
	Status     string
	CreatedAt  time.Time

	EligibleCount int
	TargetExcerpt string
}

// NormalizeReport validates target type and reason and trims the note. The note
// is mandatory for reason "other" and limited to ReportNoteMaxChars.
func NormalizeReport(in ReportInput) (ReportInput, error) {
	switch in.TargetType {
	case ReportTargetPost, ReportTargetComment, ReportTargetUser:
	default:
		return ReportInput{}, ErrReportInvalid
	}
	if !reportReasons[in.Reason] {
		return ReportInput{}, ErrReportInvalid
	}
	var note *string
	if in.Note != nil {
		if n := strings.TrimSpace(*in.Note); n != "" {
			note = &n
		}
	}
	if note != nil && utf8.RuneCountInString(*note) > ReportNoteMaxChars {
		return ReportInput{}, ErrReportInvalid
	}
	if in.Reason == ReportReasonOther && note == nil {
		return ReportInput{}, ErrReportInvalid
	}
	in.Note = note
	return in, nil
}
