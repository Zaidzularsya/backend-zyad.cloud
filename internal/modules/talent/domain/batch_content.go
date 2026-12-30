package domain

import "time"

type BatchRoleScope string

const (
	RoleScopeAll              BatchRoleScope = "all"
	RoleScopeSolutionEngineer BatchRoleScope = "solution_engineer"
	RoleScopeQA               BatchRoleScope = "qa"
)

func (r BatchRoleScope) Valid() bool {
	switch r {
	case RoleScopeAll, RoleScopeSolutionEngineer, RoleScopeQA:
		return true
	}
	return false
}

type BatchTaskKind string

const (
	TaskKindAssignment         BatchTaskKind = "assignment"
	TaskKindQuestionnaire      BatchTaskKind = "questionnaire"
	TaskKindProjectRequirement BatchTaskKind = "project_requirement"
)

func (k BatchTaskKind) Valid() bool {
	switch k {
	case TaskKindAssignment, TaskKindQuestionnaire, TaskKindProjectRequirement:
		return true
	}
	return false
}

type BatchMaterial struct {
	ID                   string
	BatchID              string
	WeekLabel            string
	Title                string
	Description          string
	RoleScope            BatchRoleScope
	DurationLabel        string
	VideoURL             string
	PDFFileName          string
	PDFObjectKey         string
	PDFFileSize          int64
	ThumbnailObjectKey   string
	ThumbnailContentType string
	SortOrder            int
	IsPublished          bool
	CreatedBy            *string
	CreatedAt            time.Time
	UpdatedAt            time.Time
}

type QuestionnaireQuestion struct {
	Question string   `json:"question"`
	Type     string   `json:"type"` // text | textarea | single_choice | multi_choice
	Required bool     `json:"required"`
	Options  []string `json:"options,omitempty"`
}

type BatchTask struct {
	ID            string
	BatchID       string
	Kind          BatchTaskKind
	StageLabel    string
	Title         string
	Description   string
	RoleScope     BatchRoleScope
	Deliverable   string
	QACriteria    string
	Questions     []QuestionnaireQuestion
	WeightPercent int
	DueAt         *time.Time
	SortOrder     int
	IsPublished   bool
	CreatedBy     *string
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

type ForumPostCategory string

const (
	ForumCategoryPengumuman ForumPostCategory = "pengumuman"
	ForumCategoryDiskusi    ForumPostCategory = "diskusi"
	ForumCategoryTanyaQA    ForumPostCategory = "tanya_qa"
	ForumCategoryShowcase   ForumPostCategory = "showcase"
)

func (c ForumPostCategory) Valid() bool {
	switch c {
	case ForumCategoryPengumuman, ForumCategoryDiskusi, ForumCategoryTanyaQA, ForumCategoryShowcase:
		return true
	}
	return false
}

func (c ForumPostCategory) ValidForTalent() bool {
	switch c {
	case ForumCategoryDiskusi, ForumCategoryTanyaQA, ForumCategoryShowcase:
		return true
	}
	return false
}

type BatchAnnouncementComment struct {
	ID             string
	AnnouncementID string
	BatchID        string
	UserID         *string
	AuthorName     string
	AuthorRole     string
	IsMentor       bool
	Body           string
	LikesCount     int
	LikedByMe      bool
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

type BatchAnnouncement struct {
	ID             string
	BatchID        string
	Category       ForumPostCategory
	AuthorName     string
	AuthorRole     string
	IsMentor       bool
	Title          string
	Body           string
	CodeSnippet    string
	CodeLang       string
	Tags           []string
	IsPinned       bool
	IsPublished    bool
	LikesCount     int
	LikedByMe      bool
	BookmarkedByMe bool
	Comments       []BatchAnnouncementComment
	CreatedBy      *string
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

type BatchSchedulePhaseKind string

const (
	SchedulePhaseRegistration BatchSchedulePhaseKind = "registration"
	SchedulePhaseLearning     BatchSchedulePhaseKind = "learning"
	SchedulePhaseTask         BatchSchedulePhaseKind = "task"
	SchedulePhaseAssessment   BatchSchedulePhaseKind = "assessment"
	SchedulePhaseAnnouncement BatchSchedulePhaseKind = "announcement"
	SchedulePhaseCustom       BatchSchedulePhaseKind = "custom"
)

func (p BatchSchedulePhaseKind) Valid() bool {
	switch p {
	case SchedulePhaseRegistration, SchedulePhaseLearning, SchedulePhaseTask,
		SchedulePhaseAssessment, SchedulePhaseAnnouncement, SchedulePhaseCustom:
		return true
	}
	return false
}

type BatchSchedule struct {
	ID          string
	BatchID     string
	PhaseKind   BatchSchedulePhaseKind
	CustomLabel string
	Title       string
	Description string
	StartsAt    time.Time
	EndsAt      time.Time
	SortOrder   int
	IsPublished bool
	CreatedBy   *string
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

type TaskSubmissionStatus string

const (
	SubmissionStatusDraft     TaskSubmissionStatus = "draft"
	SubmissionStatusSubmitted TaskSubmissionStatus = "submitted"
	SubmissionStatusGraded    TaskSubmissionStatus = "graded"
)

func (s TaskSubmissionStatus) ValidSelfService() bool {
	return s == SubmissionStatusDraft || s == SubmissionStatusSubmitted
}

type TaskSubmission struct {
	ID             string
	TaskID         string
	BatchID        string
	UserID         string
	Status         TaskSubmissionStatus
	SubmissionURL  string
	DemoURL        string
	Notes          string
	Answers        []string
	QAChecks       []bool
	Score          *int
	MentorFeedback string
	SubmittedAt    *time.Time
	GradedAt       *time.Time
	CreatedAt      time.Time
	UpdatedAt      time.Time
}
