package service

import (
	"context"
	"strings"
	"testing"

	"zyad.cloud/internal/core/notification/domain"
	"zyad.cloud/internal/core/notification/dto"
	"zyad.cloud/internal/core/notification/repository"
	notificationtemplate "zyad.cloud/internal/core/notification/template"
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

func previewTemplateFixture(channel domain.Channel) domain.NotificationTemplate {
	return domain.NotificationTemplate{
		ID: "tpl-1", Code: "lead.created", Name: "Lead", Channel: channel, Locale: "id-ID",
		Category: "billing", SubjectTemplate: "Lead baru {{lead_name}}",
		BodyTemplate: "Lead {{lead_name}} masuk: {{crm_url}}",
		AvailableVariables: []domain.NotificationVariable{
			{Key: "app_name", Required: true},
			{Key: "lead_name", Required: true},
			{Key: "lead_source", Required: true},
			{Key: "crm_url", Required: true},
		},
	}
}

var previewPayload = map[string]any{
	"app_name":    "Zyad",
	"lead_name":   "<b>Budi</b>",
	"lead_source": "landing",
	"crm_url":     "https://app.example.test/leads/1",
}

func newPreviewLayout(t *testing.T) *notificationtemplate.EmailLayout {
	t.Helper()
	layout, err := notificationtemplate.NewEmailLayout(notificationtemplate.EmailBrand{AppName: "Zyad", CompanyName: "PT Contoh"})
	if err != nil {
		t.Fatalf("NewEmailLayout() error = %v", err)
	}
	return layout
}

func TestPreviewTemplateReturnsHTMLForEmail(t *testing.T) {
	repo := &fakeTemplateCRUDRepo{stored: previewTemplateFixture(domain.ChannelEmail)}
	var gotCategory string
	svc := NewTemplateService(repo, nil, nil, WithTemplateEmailPreview(newPreviewLayout(t), func(_ context.Context, category string) string {
		gotCategory = category
		return "bantuan@example.test"
	}))

	preview, err := svc.PreviewTemplate(context.Background(), "tpl-1", previewPayload)
	if err != nil {
		t.Fatalf("PreviewTemplate() error = %v", err)
	}
	if gotCategory != "billing" {
		t.Fatalf("replyTo category = %q, want billing", gotCategory)
	}
	for _, want := range []string{"&lt;b&gt;Budi&lt;/b&gt;", "https://app.example.test/leads/1", "bantuan@example.test"} {
		if !strings.Contains(preview.HTML, want) {
			t.Fatalf("HTML missing %q:\n%s", want, preview.HTML)
		}
	}
	if !strings.Contains(preview.HTML, `data-role="action"`) {
		t.Fatalf("HTML missing action button:\n%s", preview.HTML)
	}
	if strings.Contains(preview.HTML, "<b>Budi</b>") {
		t.Fatalf("HTML contains unescaped body")
	}
	if preview.Rendered.Body == "" {
		t.Fatalf("text body must still be returned")
	}
}

func TestPreviewTemplateNoHTMLForWhatsApp(t *testing.T) {
	repo := &fakeTemplateCRUDRepo{stored: previewTemplateFixture(domain.ChannelWhatsApp)}
	svc := NewTemplateService(repo, nil, nil, WithTemplateEmailPreview(newPreviewLayout(t), func(context.Context, string) string { return "" }))

	preview, err := svc.PreviewTemplate(context.Background(), "tpl-1", previewPayload)
	if err != nil {
		t.Fatalf("PreviewTemplate() error = %v", err)
	}
	if preview.HTML != "" {
		t.Fatalf("HTML = %q, want empty for whatsapp", preview.HTML)
	}
}

func TestPreviewTemplateWithoutOptionNoHTML(t *testing.T) {
	repo := &fakeTemplateCRUDRepo{stored: previewTemplateFixture(domain.ChannelEmail)}
	svc := NewTemplateService(repo, nil, nil)

	preview, err := svc.PreviewTemplate(context.Background(), "tpl-1", previewPayload)
	if err != nil {
		t.Fatalf("PreviewTemplate() error = %v", err)
	}
	if preview.HTML != "" {
		t.Fatalf("HTML = %q, want empty without option", preview.HTML)
	}
}
