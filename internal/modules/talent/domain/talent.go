package domain

import (
	"strings"
	"time"
)

type BatchStatus string

const (
	BatchStatusDraft    BatchStatus = "draft"
	BatchStatusOpen     BatchStatus = "open"
	BatchStatusClosed   BatchStatus = "closed"
	BatchStatusArchived BatchStatus = "archived"
)

func (s BatchStatus) Valid() bool {
	switch s {
	case BatchStatusDraft, BatchStatusOpen, BatchStatusClosed, BatchStatusArchived:
		return true
	}
	return false
}

type ApplicationStatus string

const (
	StatusRegistered ApplicationStatus = "registered"
	StatusInvited    ApplicationStatus = "invited"
	StatusAccepted   ApplicationStatus = "accepted"
	StatusWaitlisted ApplicationStatus = "waitlisted"
	StatusRejected   ApplicationStatus = "rejected"
)

func (s ApplicationStatus) Valid() bool {
	switch s {
	case StatusRegistered, StatusInvited, StatusAccepted, StatusWaitlisted, StatusRejected:
		return true
	}
	return false
}

func (s ApplicationStatus) LabelID() string {
	switch s {
	case StatusRegistered:
		return "Terdaftar"
	case StatusInvited:
		return "Diundang Seleksi"
	case StatusAccepted:
		return "Diterima"
	case StatusWaitlisted:
		return "Cadangan"
	case StatusRejected:
		return "Belum Diterima"
	default:
		return string(s)
	}
}

type RateUnit string

const (
	RateUnitPerProject RateUnit = "per_project"
	RateUnitPerWeek    RateUnit = "per_week"
	RateUnitPerMonth   RateUnit = "per_month"
)

func (u RateUnit) Valid() bool {
	switch u {
	case RateUnitPerProject, RateUnitPerWeek, RateUnitPerMonth:
		return true
	}
	return false
}

func (u RateUnit) LabelID() string {
	switch u {
	case RateUnitPerProject:
		return "per proyek"
	case RateUnitPerWeek:
		return "per minggu"
	case RateUnitPerMonth:
		return "per bulan"
	default:
		return string(u)
	}
}

type Background string

const (
	BackgroundNonTech        Background = "non_tech"
	BackgroundStudent        Background = "student"
	BackgroundITSupport      Background = "it_support"
	BackgroundNetworkInfra   Background = "network_infra"
	BackgroundJuniorDev      Background = "junior_dev"
	BackgroundCareerSwitcher Background = "career_switcher"
	BackgroundOther          Background = "other"
)

func (b Background) Valid() bool {
	switch b {
	case BackgroundNonTech, BackgroundStudent, BackgroundITSupport,
		BackgroundNetworkInfra, BackgroundJuniorDev, BackgroundCareerSwitcher, BackgroundOther:
		return true
	}
	return false
}

type RoleInterest string

const (
	RoleSolutionEngineer   RoleInterest = "solution_engineer"
	RoleAnalystCoordinator RoleInterest = "analyst_coordinator"
	RoleBuilder            RoleInterest = "builder"
	RoleQA                 RoleInterest = "qa"
	RoleDataOps            RoleInterest = "data_ops"
)

type DocumentType string

const (
	DocTypeKTP         DocumentType = "ktp"
	DocTypeCV          DocumentType = "cv"
	DocTypeCertificate DocumentType = "certificate"
	DocTypePortfolio   DocumentType = "portfolio"
	DocTypeOther       DocumentType = "other"
)

func (d DocumentType) Valid() bool {
	switch d {
	case DocTypeKTP, DocTypeCV, DocTypeCertificate, DocTypePortfolio, DocTypeOther:
		return true
	}
	return false
}

type Document struct {
	ID          string
	UserID      string
	DocType     DocumentType
	Title       string
	FileName    string
	ContentType string
	FileSize    int64
	ObjectKey   string
	CreatedAt   time.Time
}

func (r RoleInterest) Valid() bool {
	switch r {
	case RoleSolutionEngineer, RoleAnalystCoordinator, RoleBuilder, RoleQA, RoleDataOps:
		return true
	}
	return false
}

type Batch struct {
	ID                   string
	Slug                 string
	Title                string
	Description          string
	Status               BatchStatus
	Capacity             int
	RegistrationOpensAt  *time.Time
	RegistrationClosesAt *time.Time
	StartsAt             *time.Time
	EndsAt               *time.Time
	CreatedBy            *string
	CreatedAt            time.Time
	UpdatedAt            time.Time
	ApplicationCount     int
	StatusCounts         map[ApplicationStatus]int
	MaterialCount        int
	TaskCount            int
	AnnouncementCount    int
	ScheduleCount        int
}

// RegistrationWindowState evaluates whether new registrations are currently accepted.
// Returns state: "open" | "upcoming" | "expired" | "closed".
func (b Batch) RegistrationWindowState(now time.Time) (bool, string) {
	if b.Status != BatchStatusOpen {
		return false, "closed"
	}
	if b.RegistrationClosesAt != nil && now.After(*b.RegistrationClosesAt) {
		return false, "expired"
	}
	if b.RegistrationOpensAt != nil && now.Before(*b.RegistrationOpensAt) {
		return false, "upcoming"
	}
	return true, "open"
}

type Application struct {
	ID                      string
	BatchID                 string
	BatchSlug               string
	BatchTitle              string
	UserID                  string
	FullName                string
	Email                   string
	WhatsApp                string
	City                    string
	Background              Background
	ExperienceSummary       string
	RoleInterest            RoleInterest
	DeviceSpecs             string
	WeeklyHours             int
	Motivation              string
	PortfolioURL            string
	ExpectedRateAmount      int64
	ExpectedRateUnit        RateUnit
	RateNotes               string
	IsAge18Plus             bool
	ConsentSelectionData    bool
	ConsentSelectionAt      time.Time
	ConsentClientSharing    bool
	ConsentClientSharingAt  *time.Time
	Status                  ApplicationStatus
	AdminNotes              string
	ReviewedBy              *string
	ReviewedAt              *time.Time
	DataDeletionRequestedAt *time.Time
	CreatedAt               time.Time
	UpdatedAt               time.Time
}

type ApplicationSummary struct {
	Total      int
	Registered int
	Invited    int
	Accepted   int
	Waitlisted int
	Rejected   int
}

// AuditContext records actor and HTTP client metadata for audit_logs entries.
type AuditContext struct {
	ActorUserID string
	IPAddress   string
	UserAgent   string
}

// SanitizeCSVCell guards spreadsheet applications against CSV formula injection
// (OWASP CSV Injection) by prefixing cells beginning with =, +, -, @, tab, or CR.
func SanitizeCSVCell(raw string) string {
	trimmed := strings.TrimLeft(raw, " ")
	if trimmed == "" {
		return raw
	}
	switch trimmed[0] {
	case '=', '+', '-', '@', '\t', '\r':
		return "'" + raw
	}
	if len(raw) > 0 && (raw[0] == '\t' || raw[0] == '\r') {
		return "'" + raw
	}
	return raw
}
