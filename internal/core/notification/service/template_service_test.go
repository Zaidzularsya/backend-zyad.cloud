package service

import (
	"context"
	"testing"

	"zyad.cloud/internal/core/notification/domain"
	"zyad.cloud/internal/core/notification/dto"
	"zyad.cloud/internal/core/notification/repository"
)

type fakeTemplateCRUDRepo struct {
	stored  domain.NotificationTemplate
	created domain.NotificationTemplate
	updated domain.NotificationTemplate
}

func (r *fakeTemplateCRUDRepo) Create(_ context.Context, t *domain.NotificationTemplate) error {
	r.created = *t
	t.ID = "tpl-1"
	return nil
}
func (r *fakeTemplateCRUDRepo) FindByID(context.Context, string) (domain.NotificationTemplate, error) {
	return r.stored, nil
}
func (r *fakeTemplateCRUDRepo) List(context.Context, repository.TemplateListFilter) ([]domain.NotificationTemplate, error) {
	return nil, nil
}
func (r *fakeTemplateCRUDRepo) Update(_ context.Context, t *domain.NotificationTemplate) error {
	r.updated = *t
	return nil
}
func (r *fakeTemplateCRUDRepo) SoftDelete(context.Context, string) error { return nil }
func (r *fakeTemplateCRUDRepo) Activate(context.Context, string) error   { return nil }
func (r *fakeTemplateCRUDRepo) Deactivate(context.Context, string) error { return nil }
func (r *fakeTemplateCRUDRepo) Archive(context.Context, string) error    { return nil }

func TestCreateTemplateDefaultsCategorySupport(t *testing.T) {
	repo := &fakeTemplateCRUDRepo{}
	svc := NewTemplateService(repo, nil, nil)
	req := dto.CreateTemplateRequest{Code: "payment.paid", Name: "Demo", Channel: "email", SubjectTemplate: "Subjek", BodyTemplate: paidBody, AvailableVariables: paidVars}

	if _, err := svc.CreateTemplate(context.Background(), req); err != nil {
		t.Fatalf("CreateTemplate() error = %v", err)
	}
	if repo.created.Category != "support" {
		t.Fatalf("Category = %q, want support", repo.created.Category)
	}

	req.Category = "billing"
	if _, err := svc.CreateTemplate(context.Background(), req); err != nil {
		t.Fatalf("CreateTemplate() error = %v", err)
	}
	if repo.created.Category != "billing" {
		t.Fatalf("Category = %q, want billing", repo.created.Category)
	}
}

func TestUpdateTemplateKeepsCategoryWhenEmpty(t *testing.T) {
	repo := &fakeTemplateCRUDRepo{stored: domain.NotificationTemplate{
		ID: "tpl-1", Code: "payment.paid", Name: "Demo", Channel: domain.ChannelEmail,
		Locale: "id-ID", SubjectTemplate: "Subjek", BodyTemplate: paidBody, Category: "billing",
		AvailableVariables: domainPaidVars(),
	}}
	svc := NewTemplateService(repo, nil, nil)
	name := "Nama Baru"

	if _, err := svc.UpdateTemplate(context.Background(), "tpl-1", dto.UpdateTemplateRequest{Name: &name}); err != nil {
		t.Fatalf("UpdateTemplate() error = %v", err)
	}
	if repo.updated.Category != "billing" {
		t.Fatalf("Category = %q, want billing (unchanged)", repo.updated.Category)
	}

	info := "info"
	if _, err := svc.UpdateTemplate(context.Background(), "tpl-1", dto.UpdateTemplateRequest{Category: &info}); err != nil {
		t.Fatalf("UpdateTemplate() error = %v", err)
	}
	if repo.updated.Category != "info" {
		t.Fatalf("Category = %q, want info", repo.updated.Category)
	}
}

const paidBody = "{{app_name}} {{customer_name}} {{invoice_number}} {{amount}} {{paid_at}}"

var paidVars = []dto.VariableItem{
	{Key: "app_name", Required: true}, {Key: "customer_name", Required: true}, {Key: "invoice_number", Required: true},
	{Key: "amount", Required: true}, {Key: "paid_at", Required: true},
}

func domainPaidVars() []domain.NotificationVariable {
	return variableItemsToDomain(paidVars)
}
