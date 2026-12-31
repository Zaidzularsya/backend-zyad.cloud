package dto

import (
	"time"

	"zyad.cloud/internal/modules/talent/domain"
)

type BatchMaterialResponse struct {
	ID            string    `json:"id"`
	BatchID       string    `json:"batch_id"`
	WeekLabel     string    `json:"week_label"`
	Phase         string    `json:"phase"`
	Title         string    `json:"title"`
	Description   string    `json:"description"`
	RoleScope     string    `json:"role_scope"`
	DurationLabel string    `json:"duration_label"`
	VideoURL      string    `json:"video_url"`
	HasPDF        bool      `json:"has_pdf"`
	PDFFileName   string    `json:"pdf_file_name"`
	PDFFileSize   int64     `json:"pdf_file_size"`
	HasThumbnail  bool      `json:"has_thumbnail"`
	SortOrder     int       `json:"sort_order"`
	IsPublished   bool      `json:"is_published"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

type BatchTaskResponse struct {
	ID            string                         `json:"id"`
	BatchID       string                         `json:"batch_id"`
	Kind          string                         `json:"kind"`
	StageLabel    string                         `json:"stage_label"`
	Phase         string                         `json:"phase"`
	Title         string                         `json:"title"`
	Description   string                         `json:"description"`
	RoleScope     string                         `json:"role_scope"`
	Deliverable   string                         `json:"deliverable"`
	QACriteria    string                         `json:"qa_criteria"`
	Questions     []domain.QuestionnaireQuestion `json:"questions"`
	Config        domain.TaskConfig              `json:"config"`
	WeightPercent int                            `json:"weight_percent"`
	DueAt         *time.Time                     `json:"due_at,omitempty"`
	SortOrder     int                            `json:"sort_order"`
	IsPublished   bool                           `json:"is_published"`
	CreatedAt     time.Time                      `json:"created_at"`
	UpdatedAt     time.Time                      `json:"updated_at"`
}

type BatchAnnouncementCommentResponse struct {
	ID             string    `json:"id"`
	AnnouncementID string    `json:"announcement_id"`
	BatchID        string    `json:"batch_id"`
	UserID         *string   `json:"user_id,omitempty"`
	AuthorName     string    `json:"author_name"`
	AuthorRole     string    `json:"author_role"`
	IsMentor       bool      `json:"is_mentor"`
	Body           string    `json:"body"`
	LikesCount     int       `json:"likes_count"`
	LikedByMe      bool      `json:"liked_by_me"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

type BatchAnnouncementResponse struct {
	ID             string                             `json:"id"`
	BatchID        string                             `json:"batch_id"`
	Category       string                             `json:"category"`
	AuthorName     string                             `json:"author_name"`
	AuthorRole     string                             `json:"author_role"`
	IsMentor       bool                               `json:"is_mentor"`
	Title          string                             `json:"title"`
	Body           string                             `json:"body"`
	CodeSnippet    string                             `json:"code_snippet"`
	CodeLang       string                             `json:"code_lang"`
	Tags           []string                           `json:"tags"`
	IsPinned       bool                               `json:"is_pinned"`
	IsPublished    bool                               `json:"is_published"`
	LikesCount     int                                `json:"likes_count"`
	LikedByMe      bool                               `json:"liked_by_me"`
	BookmarkedByMe bool                               `json:"bookmarked_by_me"`
	Comments       []BatchAnnouncementCommentResponse `json:"comments"`
	CreatedBy      *string                            `json:"created_by,omitempty"`
	CreatedAt      time.Time                          `json:"created_at"`
	UpdatedAt      time.Time                          `json:"updated_at"`
}

type BatchContentBundleResponse struct {
	Batch         PublicBatchResponse         `json:"batch"`
	Materials     []BatchMaterialResponse     `json:"materials"`
	Tasks         []BatchTaskResponse         `json:"tasks"`
	Announcements []BatchAnnouncementResponse `json:"announcements"`
	Schedules     []BatchScheduleResponse     `json:"schedules"`
	Submissions   []TaskSubmissionResponse    `json:"submissions"`
}

type AdminBatchControlResponse struct {
	Batch         AdminBatchResponse          `json:"batch"`
	Materials     []BatchMaterialResponse     `json:"materials"`
	Tasks         []BatchTaskResponse         `json:"tasks"`
	Announcements []BatchAnnouncementResponse `json:"announcements"`
	Schedules     []BatchScheduleResponse     `json:"schedules"`
	TaskProgress  []TaskProgressResponse      `json:"task_progress"`
}

type UpsertBatchTaskRequest struct {
	Kind          string                         `json:"kind" binding:"required"`
	StageLabel    string                         `json:"stage_label" binding:"max=80"`
	Phase         string                         `json:"phase"`
	Title         string                         `json:"title" binding:"required,max=200"`
	Description   string                         `json:"description" binding:"max=4000"`
	RoleScope     string                         `json:"role_scope"`
	Deliverable   string                         `json:"deliverable" binding:"max=1000"`
	QACriteria    string                         `json:"qa_criteria" binding:"max=1500"`
	Questions     []domain.QuestionnaireQuestion `json:"questions"`
	Config        *domain.TaskConfig             `json:"config"`
	WeightPercent int                            `json:"weight_percent" binding:"min=0,max=100"`
	DueAt         *time.Time                     `json:"due_at"`
	SortOrder     int                            `json:"sort_order"`
	IsPublished   *bool                          `json:"is_published"`
}

type UpsertBatchAnnouncementRequest struct {
	Category    string   `json:"category"`
	Title       string   `json:"title" binding:"max=200"`
	Body        string   `json:"body" binding:"required,max=5000"`
	CodeSnippet string   `json:"code_snippet" binding:"max=6000"`
	CodeLang    string   `json:"code_lang" binding:"max=40"`
	Tags        []string `json:"tags"`
	IsPinned    bool     `json:"is_pinned"`
	IsPublished *bool    `json:"is_published"`
}

type CreateTalentForumPostRequest struct {
	Category    string   `json:"category" binding:"required"`
	Title       string   `json:"title" binding:"max=200"`
	Body        string   `json:"body" binding:"required,max=5000"`
	CodeSnippet string   `json:"code_snippet" binding:"max=6000"`
	CodeLang    string   `json:"code_lang" binding:"max=40"`
	Tags        []string `json:"tags"`
}

type CreateForumCommentRequest struct {
	Body string `json:"body" binding:"required,max=2000"`
}

type ForumToggleResponse struct {
	Active bool `json:"active"`
	Count  int  `json:"count,omitempty"`
}

type BatchScheduleResponse struct {
	ID          string    `json:"id"`
	BatchID     string    `json:"batch_id"`
	PhaseKind   string    `json:"phase_kind"`
	CustomLabel string    `json:"custom_label"`
	Title       string    `json:"title"`
	Description string    `json:"description"`
	StartsAt    time.Time `json:"starts_at"`
	EndsAt      time.Time `json:"ends_at"`
	SortOrder   int       `json:"sort_order"`
	IsPublished bool      `json:"is_published"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

type UpsertBatchScheduleRequest struct {
	PhaseKind   string    `json:"phase_kind" binding:"required"`
	CustomLabel string    `json:"custom_label" binding:"max=60"`
	Title       string    `json:"title" binding:"required,max=200"`
	Description string    `json:"description" binding:"max=2000"`
	StartsAt    time.Time `json:"starts_at" binding:"required"`
	EndsAt      time.Time `json:"ends_at" binding:"required"`
	SortOrder   int       `json:"sort_order"`
	IsPublished *bool     `json:"is_published"`
}

type TaskSubmissionResponse struct {
	ID             string           `json:"id"`
	TaskID         string           `json:"task_id"`
	BatchID        string           `json:"batch_id"`
	Status         string           `json:"status"`
	SubmissionURL  string           `json:"submission_url"`
	DemoURL        string           `json:"demo_url"`
	Notes          string           `json:"notes"`
	Answers        []string         `json:"answers"`
	AnswerMap      domain.AnswerMap `json:"answer_map"`
	QuestionScores map[string]int   `json:"question_scores,omitempty"`
	QAChecks       []bool           `json:"qa_checks"`
	Score          *int             `json:"score,omitempty"`
	MentorFeedback string           `json:"mentor_feedback"`
	SubmittedAt    *time.Time       `json:"submitted_at,omitempty"`
	GradedAt       *time.Time       `json:"graded_at,omitempty"`
	CreatedAt      time.Time        `json:"created_at"`
	UpdatedAt      time.Time        `json:"updated_at"`
}

type UpsertMyTaskSubmissionRequest struct {
	Status        string           `json:"status" binding:"required"`
	SubmissionURL string           `json:"submission_url" binding:"max=500"`
	DemoURL       string           `json:"demo_url" binding:"max=500"`
	Notes         string           `json:"notes" binding:"max=4000"`
	Answers       []string         `json:"answers"`
	AnswerMap     domain.AnswerMap `json:"answer_map"`
	QAChecks      []bool           `json:"qa_checks"`
}

type TaskProgressResponse struct {
	TaskID            string `json:"task_id"`
	Target            int    `json:"target"`
	Draft             int    `json:"draft"`
	Submitted         int    `json:"submitted"`
	RevisionRequested int    `json:"revision_requested"`
	Graded            int    `json:"graded"`
}

type TaskRespondentResponse struct {
	UserID            string                  `json:"user_id"`
	FullName          string                  `json:"full_name"`
	Email             string                  `json:"email"`
	RoleInterest      string                  `json:"role_interest"`
	ApplicationStatus string                  `json:"application_status"`
	Submission        *TaskSubmissionResponse `json:"submission"`
}

type TaskResponsesResponse struct {
	Task        BatchTaskResponse        `json:"task"`
	Respondents []TaskRespondentResponse `json:"respondents"`
}

type ReviewSubmissionRequest struct {
	Status string `json:"status" binding:"required,oneof=graded revision_requested"`
	Score  *int   `json:"score" binding:"omitempty,min=0,max=100"`
	// QuestionScores replaces Score for questionnaires: the final score is derived from it.
	QuestionScores map[string]int `json:"question_scores"`
	MentorFeedback string         `json:"mentor_feedback" binding:"max=4000"`
	// UpdatedAt is the submission version the mentor read; a newer one returns 409.
	UpdatedAt time.Time `json:"updated_at" binding:"required"`
}
