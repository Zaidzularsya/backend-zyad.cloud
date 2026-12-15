package dto

type UserListQuery struct {
	Page           int    `form:"page"`
	PerPage        int    `form:"per_page"`
	Search         string `form:"search"`
	Status         string `form:"status"`
	Role           string `form:"role"`
	OrganizationID string `form:"organization_id"`
	IncludeDeleted bool   `form:"include_deleted"`
	CreatedFrom    string `form:"created_from"`
	CreatedTo      string `form:"created_to"`
	Sort           string `form:"sort"`
	Direction      string `form:"direction"`
}

type UserDetailQuery struct {
	IncludeDeleted bool `form:"include_deleted"`
}

type CreateUserRequest struct {
	Name           string                   `json:"name" binding:"required"`
	Email          string                   `json:"email" binding:"required,email"`
	Username       string                   `json:"username"`
	Phone          string                   `json:"phone"`
	Password       string                   `json:"password"`
	Status         string                   `json:"status"`
	Profile        CreateUserProfileRequest `json:"profile"`
	Roles          []CreateUserRoleRequest  `json:"roles"`
	SendInvitation bool                     `json:"send_invitation"`
}

type CreateUserProfileRequest struct {
	AvatarURL  string `json:"avatar_url"`
	Bio        string `json:"bio"`
	JobTitle   string `json:"job_title"`
	Department string `json:"department"`
	Company    string `json:"company"`
	Address    string `json:"address"`
	Timezone   string `json:"timezone"`
	Language   string `json:"language"`
}

type CreateUserRoleRequest struct {
	RoleID         string  `json:"role_id" binding:"required"`
	OrganizationID *string `json:"organization_id"`
}

type UpdateUserRequest struct {
	Name       *string `json:"name"`
	Email      *string `json:"email"`
	Username   *string `json:"username"`
	Phone      *string `json:"phone"`
	Status     *string `json:"status"`
	AvatarURL  *string `json:"avatar_url"`
	Bio        *string `json:"bio"`
	JobTitle   *string `json:"job_title"`
	Department *string `json:"department"`
	Company    *string `json:"company"`
	Address    *string `json:"address"`
	Timezone   *string `json:"timezone"`
	Language   *string `json:"language"`
}

type BulkUserActionRequest struct {
	Action  string                `json:"action" binding:"required"`
	UserIDs []string              `json:"user_ids" binding:"required"`
	Payload BulkUserActionPayload `json:"payload"`
}

type BulkUserActionPayload struct {
	Status string `json:"status"`
	Reason string `json:"reason"`
}

type BulkUserActionResponse struct {
	Action    string                 `json:"action"`
	Total     int                    `json:"total"`
	Succeeded int                    `json:"succeeded"`
	Failed    int                    `json:"failed"`
	Results   []BulkUserActionResult `json:"results"`
}

type BulkUserActionResult struct {
	UserID  string               `json:"user_id"`
	Success bool                 `json:"success"`
	Error   *BulkUserActionError `json:"error,omitempty"`
}

type BulkUserActionError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type UpdateUserStatusRequest struct {
	Status string `json:"status" binding:"required"`
	Reason string `json:"reason"`
}

type UserStatusReasonRequest struct {
	Reason string `json:"reason" binding:"required"`
}

type UserListItem struct {
	ID              string   `json:"id"`
	Name            string   `json:"name"`
	Email           string   `json:"email"`
	Username        string   `json:"username,omitempty"`
	Phone           string   `json:"phone,omitempty"`
	Status          string   `json:"status"`
	EmailVerifiedAt *string  `json:"email_verified_at"`
	PhoneVerifiedAt *string  `json:"phone_verified_at"`
	LastLoginAt     *string  `json:"last_login_at"`
	Roles           []string `json:"roles"`
	CreatedAt       string   `json:"created_at"`
	UpdatedAt       string   `json:"updated_at"`
	DeletedAt       *string  `json:"deleted_at"`
}

type PaginationMeta struct {
	Page       int   `json:"page"`
	PerPage    int   `json:"per_page"`
	Total      int64 `json:"total"`
	TotalPages int   `json:"total_pages"`
}

type UserProfileDetail struct {
	AvatarURL  string `json:"avatar_url,omitempty"`
	Bio        string `json:"bio,omitempty"`
	JobTitle   string `json:"job_title,omitempty"`
	Department string `json:"department,omitempty"`
	Company    string `json:"company,omitempty"`
	Address    string `json:"address,omitempty"`
	Timezone   string `json:"timezone,omitempty"`
	Language   string `json:"language,omitempty"`
}

type UserRoleDetail struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Slug           string `json:"slug"`
	OrganizationID string `json:"organization_id,omitempty"`
	AssignedAt     string `json:"assigned_at"`
}

type UserPermissionDetail struct {
	ID             string `json:"id"`
	PermissionID   string `json:"permission_id"`
	Slug           string `json:"slug"`
	Effect         string `json:"effect"`
	OrganizationID string `json:"organization_id,omitempty"`
	AssignedAt     string `json:"assigned_at"`
}

type UserSessionSummary struct {
	Total        int64   `json:"total"`
	Active       int64   `json:"active"`
	Revoked      int64   `json:"revoked"`
	Expired      int64   `json:"expired"`
	LastActiveAt *string `json:"last_active_at"`
}

type UserAuditSummary struct {
	Total         int64   `json:"total"`
	LastEvent     string  `json:"last_event,omitempty"`
	LastEventAt   *string `json:"last_event_at"`
	LastActorID   string  `json:"last_actor_id,omitempty"`
	LastIPAddress string  `json:"last_ip_address,omitempty"`
}

type UserDetailResponse struct {
	ID              string                 `json:"id"`
	Name            string                 `json:"name"`
	Email           string                 `json:"email"`
	Username        string                 `json:"username,omitempty"`
	Phone           string                 `json:"phone,omitempty"`
	Status          string                 `json:"status"`
	EmailVerifiedAt *string                `json:"email_verified_at"`
	PhoneVerifiedAt *string                `json:"phone_verified_at"`
	LastLoginAt     *string                `json:"last_login_at"`
	Profile         UserProfileDetail      `json:"profile"`
	Roles           []UserRoleDetail       `json:"roles"`
	Permissions     []UserPermissionDetail `json:"direct_permissions"`
	Sessions        UserSessionSummary     `json:"sessions_summary"`
	Audit           UserAuditSummary       `json:"audit_summary"`
	CreatedAt       string                 `json:"created_at"`
	UpdatedAt       string                 `json:"updated_at"`
	DeletedAt       *string                `json:"deleted_at"`
}

type UpdateUsernameRequest struct {
	Username string `json:"username" binding:"required"`
}

type UpdateProfileRequest struct {
	Name       *string `json:"name"`
	Phone      *string `json:"phone"`
	Bio        *string `json:"bio"`
	JobTitle   *string `json:"job_title"`
	Department *string `json:"department"`
	Company    *string `json:"company"`
	Address    *string `json:"address"`
	Timezone   *string `json:"timezone"`
	Language   *string `json:"language"`
}

type UpdateAvatarRequest struct {
	// AvatarURL wajib ada di body; string kosong berarti menghapus avatar.
	AvatarURL *string `json:"avatar_url" binding:"required"`
}

// MeResponse is the GET /users/me payload: the full user detail plus account fields that
// only matter to the signed-in user.
type MeResponse struct {
	UserDetailResponse
	HasPassword               bool    `json:"has_password"`
	UsernameChangeAvailableAt *string `json:"username_change_available_at"`
	// CurrentOrganization reuses the organization module's UserOrganizationResponse shape
	// (same as /users/me/organizations); it is any so the user module does not import it.
	CurrentOrganization any `json:"current_organization"`
	// Region is the user's own district; null until the user picks one.
	Region *UserRegion `json:"region"`
}

// UserRegion is the user's district with its regency and province names.
type UserRegion struct {
	Code         string `json:"code"`
	DistrictName string `json:"district_name"`
	RegencyName  string `json:"regency_name"`
	ProvinceName string `json:"province_name"`
	Source       string `json:"source"`
}

// SetRegionRequest is the body of PUT /users/me/region. Source is validated by the service
// (gps | manual). Only the district code is accepted; coordinates are never sent to the server.
type SetRegionRequest struct {
	RegionCode string `json:"region_code" binding:"required,max=32"`
	Source     string `json:"source" binding:"required,max=16"`
}

type IdentityResponse struct {
	Provider      string `json:"provider"`
	ProviderEmail string `json:"provider_email"`
	LinkedAt      string `json:"linked_at"`
}
