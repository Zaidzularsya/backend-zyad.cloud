package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"zyad.cloud/internal/modules/organization/dto"
	"zyad.cloud/internal/modules/organization/model"
	"zyad.cloud/internal/modules/organization/repository"
)

type fakeOnboardingStore struct {
	params      repository.CreateWorkspaceParams
	result      repository.MembershipOrganization
	err         error
	ownedCalled bool
}

func (s *fakeOnboardingStore) CreateOwnedWorkspace(
	_ context.Context,
	params repository.CreateWorkspaceParams,
) (repository.MembershipOrganization, error) {
	s.ownedCalled = true
	s.params = params
	return s.result, s.err
}

func (s *fakeOnboardingStore) CreateWorkspace(
	_ context.Context,
	params repository.CreateWorkspaceParams,
) (repository.MembershipOrganization, error) {
	s.params = params
	return s.result, s.err
}

func TestOnboardingServiceCreateWorkspaceDerivesSlugAndContext(t *testing.T) {
	store := &fakeOnboardingStore{
		result: repository.MembershipOrganization{
			Organization: model.Organization{
				ID:        "11111111-1111-1111-1111-111111111111",
				Slug:      "zyad-technovation",
				Name:      "Zyad Technovation",
				CreatedAt: time.Now(),
				UpdatedAt: time.Now(),
			},
			Membership: model.Membership{
				ID:             "22222222-2222-2222-2222-222222222222",
				OrganizationID: "11111111-1111-1111-1111-111111111111",
				UserID:         "33333333-3333-3333-3333-333333333333",
				Status:         model.MembershipStatusActive,
				IsOwner:        true,
				Version:        2,
				CreatedAt:      time.Now(),
				UpdatedAt:      time.Now(),
			},
			RoleSlugs: []string{"organization_owner"},
		},
	}
	service := NewOnboardingService(store)
	service.now = func() time.Time {
		return time.Date(2026, 6, 28, 1, 2, 3, 0, time.UTC)
	}

	response, err := service.CreateWorkspace(
		context.Background(),
		"33333333-3333-3333-3333-333333333333",
		"44444444-4444-4444-4444-444444444444",
		dto.CreateWorkspaceRequest{Name: " Zyad Technovation "},
		OnboardingMetadata{RequestID: "req-1", IPAddress: "127.0.0.1", UserAgent: "test"},
	)
	if err != nil {
		t.Fatalf("CreateWorkspace() error = %v", err)
	}
	if store.params.Slug != "zyad-technovation" ||
		store.params.Name != "Zyad Technovation" ||
		store.params.RequestID != "req-1" ||
		!store.params.CorrelationAt.Equal(time.Date(2026, 6, 28, 1, 2, 3, 0, time.UTC)) {
		t.Fatalf("CreateWorkspace() params = %#v", store.params)
	}
	if !response.CurrentOrganization.Membership.IsOwner ||
		response.CurrentOrganization.Membership.RoleSlugs[0] != "organization_owner" {
		t.Fatalf("CreateWorkspace() response = %#v", response)
	}
}

func TestOnboardingServiceCreateWorkspaceRejectsInvalidSlug(t *testing.T) {
	service := NewOnboardingService(&fakeOnboardingStore{})
	_, err := service.CreateWorkspace(
		context.Background(),
		"33333333-3333-3333-3333-333333333333",
		"44444444-4444-4444-4444-444444444444",
		dto.CreateWorkspaceRequest{Name: "!!!"},
		OnboardingMetadata{},
	)
	if err == nil {
		t.Fatal("CreateWorkspace() error = nil, want invalid slug error")
	}
}

type fakeDefaultAccessProvisioner struct {
	organizationIDs []string
	err             error
}

func (p *fakeDefaultAccessProvisioner) ProvisionDefaultAccess(
	_ context.Context,
	organizationID string,
) error {
	p.organizationIDs = append(p.organizationIDs, organizationID)
	return p.err
}

func TestOnboardingServiceCreateWorkspaceProvisionsDefaultAccess(t *testing.T) {
	store := &fakeOnboardingStore{
		result: repository.MembershipOrganization{
			Organization: model.Organization{ID: "11111111-1111-1111-1111-111111111111"},
		},
	}
	provisioner := &fakeDefaultAccessProvisioner{}
	service := NewOnboardingService(store)
	service.SetDefaultAccessProvisioner(provisioner)

	_, err := service.CreateWorkspace(
		context.Background(),
		"33333333-3333-3333-3333-333333333333",
		"44444444-4444-4444-4444-444444444444",
		dto.CreateWorkspaceRequest{Name: "Workspace"},
		OnboardingMetadata{},
	)
	if err != nil {
		t.Fatalf("CreateWorkspace() error = %v", err)
	}
	if len(provisioner.organizationIDs) != 1 ||
		provisioner.organizationIDs[0] != "11111111-1111-1111-1111-111111111111" {
		t.Fatalf("provisioner calls = %#v", provisioner.organizationIDs)
	}
}

func TestOnboardingServiceCreateWorkspaceProvisioningFailureIsNonFatal(t *testing.T) {
	store := &fakeOnboardingStore{
		result: repository.MembershipOrganization{
			Organization: model.Organization{ID: "11111111-1111-1111-1111-111111111111"},
		},
	}
	provisioner := &fakeDefaultAccessProvisioner{err: errors.New("plan missing")}
	service := NewOnboardingService(store)
	service.SetDefaultAccessProvisioner(provisioner)

	_, err := service.CreateWorkspace(
		context.Background(),
		"33333333-3333-3333-3333-333333333333",
		"44444444-4444-4444-4444-444444444444",
		dto.CreateWorkspaceRequest{Name: "Workspace"},
		OnboardingMetadata{},
	)
	if err != nil {
		t.Fatalf("CreateWorkspace() error = %v, want nil (provisioning is non-fatal)", err)
	}
}

func TestOnboardingServiceCreateOwnedWorkspaceNeedsNoSessionAndProvisionsBaseAccess(t *testing.T) {
	store := &fakeOnboardingStore{
		result: repository.MembershipOrganization{
			Organization: model.Organization{ID: "11111111-1111-1111-1111-111111111111"},
		},
	}
	provisioner := &fakeDefaultAccessProvisioner{}
	service := NewOnboardingService(store)
	service.SetDefaultAccessProvisioner(provisioner)

	id, err := service.CreateOwnedWorkspace(
		context.Background(),
		"33333333-3333-3333-3333-333333333333",
		dto.CreateWorkspaceRequest{Name: " Rina ", Slug: "rina-ab12cd34", Metadata: map[string]any{"k": "v"}},
		OnboardingMetadata{IPAddress: "203.0.113.1"},
	)
	if err != nil {
		t.Fatalf("CreateOwnedWorkspace() error = %v", err)
	}
	if id != "11111111-1111-1111-1111-111111111111" || !store.ownedCalled {
		t.Fatalf("id=%s ownedCalled=%v", id, store.ownedCalled)
	}
	if store.params.SessionID != "" || store.params.Name != "Rina" || store.params.Slug != "rina-ab12cd34" || store.params.Metadata["k"] != "v" {
		t.Fatalf("params = %#v", store.params)
	}
	if len(provisioner.organizationIDs) != 1 || provisioner.organizationIDs[0] != id {
		t.Fatalf("tenant buyer workspace must receive its base access: %v", provisioner.organizationIDs)
	}
}

func TestOnboardingServiceCreateOwnedWorkspaceValidates(t *testing.T) {
	service := NewOnboardingService(&fakeOnboardingStore{})
	if _, err := service.CreateOwnedWorkspace(context.Background(), "not-a-uuid", dto.CreateWorkspaceRequest{Name: "A"}, OnboardingMetadata{}); err == nil {
		t.Fatal("want invalid user id error")
	}
	if _, err := service.CreateOwnedWorkspace(context.Background(), "33333333-3333-3333-3333-333333333333", dto.CreateWorkspaceRequest{Name: "!!!"}, OnboardingMetadata{}); err == nil {
		t.Fatal("want invalid slug error")
	}
}
