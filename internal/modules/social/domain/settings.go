package domain

import (
	"errors"
	"time"
)

// TenantSettings is the social_tenant_settings row of one organization.
type TenantSettings struct {
	OrganizationID string
	// CustomerClaimAutoOffer: offer this tenant's CRM contacts to users whose
	// verified email matches. Default true when the row is absent.
	CustomerClaimAutoOffer bool
	UpdatedBy              string
	// UpdatedAt is nil while the tenant still runs on defaults.
	UpdatedAt *time.Time
}

// DefaultTenantSettings is what an organization without a settings row gets.
func DefaultTenantSettings(organizationID string) TenantSettings {
	return TenantSettings{OrganizationID: organizationID, CustomerClaimAutoOffer: true}
}

// PlatformSettings is the single social_platform_settings row (super admin).
type PlatformSettings struct {
	// PostEditWindowMinutes limits how long after publishing an author may edit
	// a post; 0 = no limit (the default).
	PostEditWindowMinutes int
	UpdatedBy             *string
	UpdatedAt             *time.Time
}

// MaxPostEditWindowMinutes is the longest edit window a super admin can set (one year).
const MaxPostEditWindowMinutes = 525600

// AuditPlatformSettingsChanged is written when a super admin changes a social platform setting.
const AuditPlatformSettingsChanged = "social.platform_settings_changed"

// ErrPlatformSettingInvalid: a platform setting value is out of range.
var ErrPlatformSettingInvalid = errors.New("platform setting invalid")

// PostRevision is a version of a post as it was before one of its edits.
type PostRevision struct {
	Revision  int
	Body      string
	MediaIDs  []string
	EditedBy  *string
	CreatedAt time.Time
}
