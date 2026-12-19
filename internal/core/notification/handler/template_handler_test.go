package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"zyad.cloud/internal/core/notification/domain"
	"zyad.cloud/internal/core/notification/repository"
	"zyad.cloud/internal/core/notification/service"
	notificationtemplate "zyad.cloud/internal/core/notification/template"
)

func TestListTemplatesRejectsInvalidCategory(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/admin/notification-templates?category=bogus", nil)

	// service nil: validasi kategori harus menolak sebelum service dipanggil.
	(&TemplateHandler{}).ListTemplates(c)

	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status = %d, want 422; body=%s", rec.Code, rec.Body.String())
	}
}

type previewRepoStub struct{ tpl domain.NotificationTemplate }

func (r previewRepoStub) Create(context.Context, *domain.NotificationTemplate) error { return nil }
func (r previewRepoStub) FindByID(context.Context, string) (domain.NotificationTemplate, error) {
	return r.tpl, nil
}
func (r previewRepoStub) List(context.Context, repository.TemplateListFilter) ([]domain.NotificationTemplate, error) {
	return nil, nil
}
func (r previewRepoStub) Update(context.Context, *domain.NotificationTemplate) error { return nil }
func (r previewRepoStub) SoftDelete(context.Context, string) error                   { return nil }
func (r previewRepoStub) Activate(context.Context, string) error                     { return nil }
func (r previewRepoStub) Deactivate(context.Context, string) error                   { return nil }
func (r previewRepoStub) Archive(context.Context, string) error                      { return nil }

func TestPreviewTemplateResponseIncludesHTMLForEmail(t *testing.T) {
	gin.SetMode(gin.TestMode)
	layout, err := notificationtemplate.NewEmailLayout(notificationtemplate.EmailBrand{AppName: "Zyad"})
	if err != nil {
		t.Fatal(err)
	}
	repo := previewRepoStub{tpl: domain.NotificationTemplate{
		ID: "tpl-1", Code: "lead.created", Channel: domain.ChannelEmail, Locale: "id-ID", Category: "support",
		SubjectTemplate: "Lead {{lead_name}}", BodyTemplate: "Lead {{lead_name}}: {{crm_url}}",
		AvailableVariables: []domain.NotificationVariable{{Key: "app_name", Required: true}, {Key: "lead_name", Required: true}, {Key: "lead_source", Required: true}, {Key: "crm_url", Required: true}},
	}}
	svc := service.NewTemplateService(repo, nil, nil, service.WithTemplateEmailPreview(layout, func(context.Context, string) string { return "" }))

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Params = gin.Params{{Key: "id", Value: "tpl-1"}}
	body := `{"payload":{"app_name":"Zyad","lead_name":"Budi","lead_source":"web","crm_url":"https://app.example.test/l/1"}}`
	c.Request = httptest.NewRequest(http.MethodPost, "/admin/notification-templates/tpl-1/preview", strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")

	(&TemplateHandler{service: svc}).PreviewTemplate(c)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Data struct {
			Body string `json:"body"`
			HTML string `json:"html"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(resp.Data.HTML, "Budi") || !strings.Contains(resp.Data.HTML, "https://app.example.test/l/1") {
		t.Fatalf("html = %q", resp.Data.HTML)
	}
	if !strings.Contains(resp.Data.HTML, `data-role="action"`) {
		t.Fatalf("html missing action button: %q", resp.Data.HTML)
	}
	if resp.Data.Body == "" {
		t.Fatalf("body empty")
	}
}
