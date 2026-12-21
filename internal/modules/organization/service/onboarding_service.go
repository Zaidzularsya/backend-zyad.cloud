package service

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	coreerrors "zyad.cloud/internal/core/errors"
	"zyad.cloud/internal/modules/organization/dto"
	"zyad.cloud/internal/modules/organization/repository"
)

var workspaceSlugPattern = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)
var workspaceSlugCleaner = regexp.MustCompile(`[^a-z0-9]+`)

type OnboardingStore interface {
	CreateWorkspace(context.Context, repository.CreateWorkspaceParams) (repository.MembershipOrganization, error)
	CreateOwnedWorkspace(context.Context, repository.CreateWorkspaceParams) (repository.MembershipOrganization, error)
}

// DefaultAccessProvisioner gives a freshly created workspace its free-tier
// features (from the default catalog product) so feature guards pass for new
// tenants. The concrete implementation is composed in the app wiring layer.
type DefaultAccessProvisioner interface {
	ProvisionDefaultAccess(ctx context.Context, organizationID string) error
}

type OnboardingService struct {
	store         OnboardingStore
	defaultAccess DefaultAccessProvisioner
	now           func() time.Time
}

type OnboardingMetadata struct {
	RequestID string
	IPAddress string
	UserAgent string
}

func NewOnboardingService(store OnboardingStore) *OnboardingService {
	return &OnboardingService{store: store, now: time.Now}
}

// SetDefaultAccessProvisioner wires the optional post-onboarding default
// access provisioning step.
func (s *OnboardingService) SetDefaultAccessProvisioner(provisioner DefaultAccessProvisioner) {
	s.defaultAccess = provisioner
}

func (s *OnboardingService) CreateWorkspace(
	ctx context.Context,
	userID string,
	sessionID string,
	request dto.CreateWorkspaceRequest,
	metadata OnboardingMetadata,
) (dto.CreateWorkspaceResponse, error) {
	if !validUUID(userID) || !validUUID(sessionID) {
		return dto.CreateWorkspaceResponse{}, validationError("user_id and session_id must be valid UUIDs")
	}
	params, err := s.workspaceParams(userID, sessionID, request, metadata)
	if err != nil {
		return dto.CreateWorkspaceResponse{}, err
	}
	result, err := s.store.CreateWorkspace(ctx, params)
	if err != nil {
		return dto.CreateWorkspaceResponse{}, mapOnboardingError(err)
	}
	provisionDefaultAccess(ctx, s.defaultAccess, result.Organization.ID)
	return dto.CreateWorkspaceResponse{
		CurrentOrganization: userOrganizationResponse(result, result.Organization.ID),
	}, nil
}

// CreateOwnedWorkspace membuat workspace customer dengan user sebagai owner tanpa sesi login, untuk
// checkout publik pelanggan tenant. Workspace ini menerima akses dasar pelanggan, bukan paket Free
// (provisioner membedakannya dari metadata); sisanya berasal dari contract tenant.
func (s *OnboardingService) CreateOwnedWorkspace(
	ctx context.Context,
	userID string,
	request dto.CreateWorkspaceRequest,
	metadata OnboardingMetadata,
) (string, error) {
	if !validUUID(userID) {
		return "", validationError("user_id must be a valid UUID")
	}
	params, err := s.workspaceParams(userID, "", request, metadata)
	if err != nil {
		return "", err
	}
	result, err := s.store.CreateOwnedWorkspace(ctx, params)
	if err != nil {
		return "", mapOnboardingError(err)
	}
	provisionDefaultAccess(ctx, s.defaultAccess, result.Organization.ID)
	return result.Organization.ID, nil
}

// provisionDefaultAccess is non-fatal: the workspace is already committed, so a
// provisioning failure must not fail its creation (retrying would hit a slug
// conflict). Calling the provisioner again once the products exist repairs it.
func provisionDefaultAccess(ctx context.Context, provisioner DefaultAccessProvisioner, organizationID string) {
	if provisioner == nil {
		return
	}
	if err := provisioner.ProvisionDefaultAccess(ctx, organizationID); err != nil {
		slog.Default().Error("provision default access failed", "organization_id", organizationID, "error", err)
	}
}

func (s *OnboardingService) workspaceParams(
	userID string,
	sessionID string,
	request dto.CreateWorkspaceRequest,
	metadata OnboardingMetadata,
) (repository.CreateWorkspaceParams, error) {
	if s.store == nil {
		return repository.CreateWorkspaceParams{}, coreerrors.New(
			"WORKSPACE_ONBOARDING_STORE_REQUIRED",
			"workspace onboarding store is required",
			http.StatusInternalServerError,
		)
	}
	name := strings.TrimSpace(request.Name)
	if name == "" {
		return repository.CreateWorkspaceParams{}, validationError("workspace name is required")
	}
	slug := normalizeWorkspaceSlug(request.Slug)
	if slug == "" {
		slug = normalizeWorkspaceSlug(name)
	}
	if !workspaceSlugPattern.MatchString(slug) {
		return repository.CreateWorkspaceParams{}, validationError("workspace slug must be a valid DNS label")
	}
	return repository.CreateWorkspaceParams{
		UserID:        strings.TrimSpace(userID),
		SessionID:     strings.TrimSpace(sessionID),
		Slug:          slug,
		Name:          name,
		Timezone:      strings.TrimSpace(request.Timezone),
		Locale:        strings.TrimSpace(request.Locale),
		Region:        strings.TrimSpace(request.Region),
		Metadata:      request.Metadata,
		RequestID:     strings.TrimSpace(metadata.RequestID),
		IPAddress:     strings.TrimSpace(metadata.IPAddress),
		UserAgent:     strings.TrimSpace(metadata.UserAgent),
		CorrelationAt: s.now().UTC(),
	}, nil
}

func normalizeWorkspaceSlug(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	value = workspaceSlugCleaner.ReplaceAllString(value, "-")
	return strings.Trim(value, "-")
}

func mapOnboardingError(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return coreerrors.New(
			"UNAUTHORIZED",
			"authenticated session was not found",
			http.StatusUnauthorized,
		)
	}
	if errors.Is(err, repository.ErrOrganizationOwnerRoleNotFound) {
		return coreerrors.New(
			"WORKSPACE_OWNER_ROLE_NOT_FOUND",
			"organization owner role is not configured",
			http.StatusInternalServerError,
		)
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "23505":
			return coreerrors.New(
				"WORKSPACE_SLUG_ALREADY_EXISTS",
				"workspace slug already exists",
				http.StatusConflict,
			)
		case "23503":
			return coreerrors.New(
				"WORKSPACE_OWNER_NOT_FOUND",
				"workspace owner was not found",
				http.StatusUnprocessableEntity,
			)
		}
	}
	return coreerrors.Wrap(
		"WORKSPACE_ONBOARDING_FAILED",
		"failed to create workspace",
		http.StatusInternalServerError,
		err,
	)
}
