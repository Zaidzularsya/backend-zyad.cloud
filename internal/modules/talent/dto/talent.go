package dto

import "time"

type PublicBatchResponse struct {
	ID                   string     `json:"id"`
	Slug                 string     `json:"slug"`
	Title                string     `json:"title"`
	Description          string     `json:"description"`
	Status               string     `json:"status"`
	Capacity             int        `json:"capacity"`
	RegistrationOpensAt  *time.Time `json:"registration_opens_at,omitempty"`
	RegistrationClosesAt *time.Time `json:"registration_closes_at,omitempty"`
	StartsAt             *time.Time `json:"starts_at,omitempty"`
	EndsAt               *time.Time `json:"ends_at,omitempty"`
	IsRegistrationOpen   bool       `json:"is_registration_open"`
	RegistrationState    string     `json:"registration_state"`
}

type SubmitApplicationRequest struct {
	BatchID              string `json:"batch_id"`
	FullName             string `json:"full_name" binding:"required,max=150"`
	WhatsApp             string `json:"whatsapp" binding:"required,max=32"`
	City                 string `json:"city" binding:"required,max=100"`
	Background           string `json:"background" binding:"required"`
	ExperienceSummary    string `json:"experience_summary" binding:"max=2000"`
	RoleInterest         string `json:"role_interest"`
	DeviceSpecs          string `json:"device_specs" binding:"required,max=500"`
	WeeklyHours          int    `json:"weekly_hours" binding:"required,min=1,max=80"`
	Motivation           string `json:"motivation" binding:"required,max=3000"`
	PortfolioURL         string `json:"portfolio_url" binding:"max=500"`
	ExpectedRateAmount   int64  `json:"expected_rate_amount" binding:"required,min=1"`
	ExpectedRateUnit     string `json:"expected_rate_unit" binding:"required"`
	RateNotes            string `json:"rate_notes" binding:"max=1000"`
	IsAge18Plus          bool   `json:"is_age_18_plus"`
	ConsentSelectionData bool   `json:"consent_selection_data"`
	ConsentClientSharing bool   `json:"consent_client_sharing"`
}

type UpdateMyApplicationRequest struct {
	FullName             *string `json:"full_name" binding:"omitempty,max=150"`
	WhatsApp             *string `json:"whatsapp" binding:"omitempty,max=32"`
	City                 *string `json:"city" binding:"omitempty,max=100"`
	Background           *string `json:"background"`
	ExperienceSummary    *string `json:"experience_summary" binding:"omitempty,max=2000"`
	RoleInterest         *string `json:"role_interest"`
	DeviceSpecs          *string `json:"device_specs" binding:"omitempty,max=500"`
	WeeklyHours          *int    `json:"weekly_hours" binding:"omitempty,min=1,max=80"`
	Motivation           *string `json:"motivation" binding:"omitempty,max=3000"`
	PortfolioURL         *string `json:"portfolio_url" binding:"omitempty,max=500"`
	ExpectedRateAmount   *int64  `json:"expected_rate_amount" binding:"omitempty,min=1"`
	ExpectedRateUnit     *string `json:"expected_rate_unit"`
	RateNotes            *string `json:"rate_notes" binding:"omitempty,max=1000"`
	ConsentClientSharing *bool   `json:"consent_client_sharing"`
}

// MyApplicationResponse is returned ONLY to the authenticated applicant.
// Internal fields (admin_notes, reviewed_by) are intentionally excluded.
type MyApplicationResponse struct {
	ID                      string     `json:"id"`
	BatchID                 string     `json:"batch_id"`
	BatchSlug               string     `json:"batch_slug"`
	BatchTitle              string     `json:"batch_title"`
	FullName                string     `json:"full_name"`
	Email                   string     `json:"email"`
	WhatsApp                string     `json:"whatsapp"`
	City                    string     `json:"city"`
	Background              string     `json:"background"`
	ExperienceSummary       string     `json:"experience_summary"`
	RoleInterest            string     `json:"role_interest"`
	DeviceSpecs             string     `json:"device_specs"`
	WeeklyHours             int        `json:"weekly_hours"`
	Motivation              string     `json:"motivation"`
	PortfolioURL            string     `json:"portfolio_url"`
	ExpectedRateAmount      int64      `json:"expected_rate_amount"`
	ExpectedRateUnit        string     `json:"expected_rate_unit"`
	RateNotes               string     `json:"rate_notes"`
	IsAge18Plus             bool       `json:"is_age_18_plus"`
	ConsentSelectionData    bool       `json:"consent_selection_data"`
	ConsentSelectionAt      time.Time  `json:"consent_selection_at"`
	ConsentClientSharing    bool       `json:"consent_client_sharing"`
	ConsentClientSharingAt  *time.Time `json:"consent_client_sharing_at,omitempty"`
	Status                  string     `json:"status"`
	DataDeletionRequestedAt *time.Time `json:"data_deletion_requested_at,omitempty"`
	CreatedAt               time.Time  `json:"created_at"`
	UpdatedAt               time.Time  `json:"updated_at"`
}

type MyPortalStateResponse struct {
	ActiveBatch  *PublicBatchResponse    `json:"active_batch"`
	Application  *MyApplicationResponse  `json:"application"`
	Batches      []PublicBatchResponse   `json:"batches"`
	Applications []MyApplicationResponse `json:"applications"`
}

type TalentDocumentResponse struct {
	ID          string    `json:"id"`
	DocType     string    `json:"doc_type"`
	Title       string    `json:"title"`
	FileName    string    `json:"file_name"`
	ContentType string    `json:"content_type"`
	FileSize    int64     `json:"file_size"`
	CreatedAt   time.Time `json:"created_at"`
}

// AdminBatchResponse is returned to Super Admin on /platform/talent/batches.
type AdminBatchResponse struct {
	ID                   string         `json:"id"`
	Slug                 string         `json:"slug"`
	Title                string         `json:"title"`
	Description          string         `json:"description"`
	Status               string         `json:"status"`
	Capacity             int            `json:"capacity"`
	RegistrationOpensAt  *time.Time     `json:"registration_opens_at,omitempty"`
	RegistrationClosesAt *time.Time     `json:"registration_closes_at,omitempty"`
	StartsAt             *time.Time     `json:"starts_at,omitempty"`
	EndsAt               *time.Time     `json:"ends_at,omitempty"`
	ApplicationCount     int            `json:"application_count"`
	StatusCounts         map[string]int `json:"status_counts"`
	MaterialCount        int            `json:"material_count"`
	TaskCount            int            `json:"task_count"`
	AnnouncementCount    int            `json:"announcement_count"`
	ScheduleCount        int            `json:"schedule_count"`
	IsRegistrationOpen   bool           `json:"is_registration_open"`
	RegistrationState    string         `json:"registration_state"`
	CreatedAt            time.Time      `json:"created_at"`
	UpdatedAt            time.Time      `json:"updated_at"`
}

type CreateBatchRequest struct {
	Slug                 string     `json:"slug" binding:"required,max=100"`
	Title                string     `json:"title" binding:"required,max=200"`
	Description          string     `json:"description" binding:"max=2000"`
	Status               string     `json:"status"`
	Capacity             int        `json:"capacity" binding:"required,min=1,max=1000"`
	RegistrationOpensAt  *time.Time `json:"registration_opens_at"`
	RegistrationClosesAt *time.Time `json:"registration_closes_at"`
	StartsAt             *time.Time `json:"starts_at"`
	EndsAt               *time.Time `json:"ends_at"`
}

type UpdateBatchRequest struct {
	Title                *string    `json:"title" binding:"omitempty,max=200"`
	Description          *string    `json:"description" binding:"omitempty,max=2000"`
	Status               *string    `json:"status"`
	Capacity             *int       `json:"capacity" binding:"omitempty,min=1,max=1000"`
	RegistrationOpensAt  *time.Time `json:"registration_opens_at"`
	RegistrationClosesAt *time.Time `json:"registration_closes_at"`
	StartsAt             *time.Time `json:"starts_at"`
	EndsAt               *time.Time `json:"ends_at"`
}

type AdminApplicationResponse struct {
	ID                      string     `json:"id"`
	BatchID                 string     `json:"batch_id"`
	BatchSlug               string     `json:"batch_slug"`
	BatchTitle              string     `json:"batch_title"`
	UserID                  string     `json:"user_id"`
	FullName                string     `json:"full_name"`
	Email                   string     `json:"email"`
	WhatsApp                string     `json:"whatsapp"`
	City                    string     `json:"city"`
	Background              string     `json:"background"`
	ExperienceSummary       string     `json:"experience_summary"`
	RoleInterest            string     `json:"role_interest"`
	DeviceSpecs             string     `json:"device_specs"`
	WeeklyHours             int        `json:"weekly_hours"`
	Motivation              string     `json:"motivation"`
	PortfolioURL            string     `json:"portfolio_url"`
	ExpectedRateAmount      int64      `json:"expected_rate_amount"`
	ExpectedRateUnit        string     `json:"expected_rate_unit"`
	RateNotes               string     `json:"rate_notes"`
	IsAge18Plus             bool       `json:"is_age_18_plus"`
	ConsentSelectionData    bool       `json:"consent_selection_data"`
	ConsentSelectionAt      time.Time  `json:"consent_selection_at"`
	ConsentClientSharing    bool       `json:"consent_client_sharing"`
	ConsentClientSharingAt  *time.Time `json:"consent_client_sharing_at,omitempty"`
	Status                  string     `json:"status"`
	AdminNotes              string     `json:"admin_notes"`
	ReviewedBy              *string    `json:"reviewed_by,omitempty"`
	ReviewedAt              *time.Time `json:"reviewed_at,omitempty"`
	DataDeletionRequestedAt *time.Time `json:"data_deletion_requested_at,omitempty"`
	CreatedAt               time.Time  `json:"created_at"`
	UpdatedAt               time.Time  `json:"updated_at"`
}

type AdminApplicationSummaryResponse struct {
	Total      int `json:"total"`
	Registered int `json:"registered"`
	Invited    int `json:"invited"`
	Accepted   int `json:"accepted"`
	Waitlisted int `json:"waitlisted"`
	Rejected   int `json:"rejected"`
}

type AdminApplicationListResponse struct {
	Items   []AdminApplicationResponse      `json:"items"`
	Summary AdminApplicationSummaryResponse `json:"summary"`
	Total   int                             `json:"total"`
	Page    int                             `json:"page"`
	PerPage int                             `json:"per_page"`
}

type UpdateApplicationStatusRequest struct {
	Status      string  `json:"status" binding:"required"`
	AdminNotes  *string `json:"admin_notes" binding:"omitempty,max=4000"`
	NotifyEmail *bool   `json:"notify_email"`
}

type UpdateApplicationStatusResponse struct {
	Application   AdminApplicationResponse `json:"application"`
	EmailNotified bool                     `json:"email_notified"`
	EmailError    string                   `json:"email_error,omitempty"`
}
