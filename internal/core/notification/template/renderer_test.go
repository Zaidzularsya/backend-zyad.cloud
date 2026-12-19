package template

import (
	"errors"
	"testing"

	"zyad.cloud/internal/core/notification/domain"
)

func TestRendererRenderSubjectAndBody(t *testing.T) {
	renderer := NewRenderer(nil)

	rendered, err := renderer.Render(validPasswordResetTemplate(), map[string]any{
		"app_name":   "Zyad Cloud",
		"user_name":  "Admin",
		"reset_url":  "https://app.example.test/reset",
		"expired_at": "2026-06-12 10:00 WIB",
	})
	if err != nil {
		t.Fatalf("Render() error = %v", err)
	}
	if rendered.Subject != "Reset password for Zyad Cloud" {
		t.Fatalf("Render() Subject = %q", rendered.Subject)
	}
	if rendered.Body != "Hello Admin, open https://app.example.test/reset before 2026-06-12 10:00 WIB." {
		t.Fatalf("Render() Body = %q", rendered.Body)
	}
}

func TestRendererMissingRequiredVariableReturnsError(t *testing.T) {
	renderer := NewRenderer(nil)

	_, err := renderer.Render(validPasswordResetTemplate(), map[string]any{
		"app_name":  "Zyad Cloud",
		"user_name": "Admin",
		"reset_url": "https://app.example.test/reset",
	})
	if !errors.Is(err, ErrMissingRequiredVariable) {
		t.Fatalf("Render() error = %v, want ErrMissingRequiredVariable", err)
	}
}

func TestRendererOptionalVariableEmptyIsAllowed(t *testing.T) {
	renderer := NewRenderer(nil)
	template := domain.NotificationTemplate{
		Code:         "lead.created",
		Name:         "Lead Created",
		Channel:      domain.ChannelWhatsApp,
		Locale:       "id-ID",
		BodyTemplate: "Lead {{lead_name}} from {{lead_source}} phone {{lead_phone}} assigned to {{assigned_sales_name}}: {{crm_url}}",
		AvailableVariables: []domain.NotificationVariable{
			{Key: "app_name", Required: true},
			{Key: "lead_name", Required: true},
			{Key: "lead_source", Required: true},
			{Key: "lead_phone", Required: false},
			{Key: "assigned_sales_name", Required: false},
			{Key: "crm_url", Required: true},
		},
	}

	rendered, err := renderer.Render(template, map[string]any{
		"app_name":    "Zyad Cloud",
		"lead_name":   "Budi",
		"lead_source": "landing_page",
		"crm_url":     "https://app.example.test/admin/leads/123",
	})
	if err != nil {
		t.Fatalf("Render() error = %v", err)
	}
	if rendered.Body != "Lead Budi from landing_page phone  assigned to : https://app.example.test/admin/leads/123" {
		t.Fatalf("Render() Body = %q", rendered.Body)
	}
}

func TestRendererPreviewUsesSamplePayload(t *testing.T) {
	renderer := NewRenderer(nil)
	template := validPasswordResetTemplate()
	template.SamplePayload = map[string]any{
		"app_name":   "Zyad Cloud",
		"user_name":  "Admin",
		"reset_url":  "https://app.example.test/reset",
		"expired_at": "2026-06-12 10:00 WIB",
	}

	rendered, err := renderer.Preview(template, nil)
	if err != nil {
		t.Fatalf("Preview() error = %v", err)
	}
	if rendered.Subject != "Reset password for Zyad Cloud" {
		t.Fatalf("Preview() Subject = %q", rendered.Subject)
	}
}

func TestRendererSetsActionFromFirstURLVariable(t *testing.T) {
	renderer := NewRenderer(nil)

	rendered, err := renderer.Render(validPasswordResetTemplate(), map[string]any{
		"app_name":   "Zyad Cloud",
		"user_name":  "Admin",
		"reset_url":  "https://app.example.test/reset",
		"expired_at": "2026-06-12 10:00 WIB",
	})
	if err != nil {
		t.Fatalf("Render() error = %v", err)
	}
	if rendered.Action == nil {
		t.Fatal("Action = nil, want reset action")
	}
	if rendered.Action.URL != "https://app.example.test/reset" || rendered.Action.Label != "Atur ulang password" {
		t.Fatalf("Action = %+v", *rendered.Action)
	}
}

func TestRendererActionNilWithoutURLVariable(t *testing.T) {
	renderer := NewRenderer(nil)
	tpl := domain.NotificationTemplate{
		Code:            "auth.password_changed",
		Name:            "Password Changed",
		Channel:         domain.ChannelEmail,
		Locale:          "id-ID",
		SubjectTemplate: "Password changed for {{app_name}}",
		BodyTemplate:    "Hello {{user_name}}, changed at {{changed_at}}.",
		AvailableVariables: []domain.NotificationVariable{
			{Key: "app_name", Required: true},
			{Key: "user_name", Required: true},
			{Key: "changed_at", Required: true},
		},
	}
	rendered, err := renderer.Render(tpl, map[string]any{
		"app_name": "Zyad Cloud", "user_name": "Admin", "changed_at": "2026-06-12 10:00 WIB",
	})
	if err != nil {
		t.Fatalf("Render() error = %v", err)
	}
	if rendered.Action != nil {
		t.Fatalf("Action = %+v, want nil", *rendered.Action)
	}
}

func TestRendererActionSkipsInvalidURLValues(t *testing.T) {
	renderer := NewRenderer(nil)
	tpl := domain.NotificationTemplate{
		Code:            "lead.created",
		Name:            "Lead Created",
		Channel:         domain.ChannelEmail,
		Locale:          "id-ID",
		SubjectTemplate: "Lead {{lead_name}}",
		BodyTemplate:    "Lead {{lead_name}}: {{crm_url}}",
		AvailableVariables: []domain.NotificationVariable{
			{Key: "app_name", Required: true},
			{Key: "lead_name", Required: true},
			{Key: "lead_source", Required: true},
			{Key: "crm_url", Required: false},
		},
	}
	rendered, err := renderer.Render(tpl, map[string]any{"app_name": "Zyad Cloud", "lead_name": "A", "lead_source": "web", "crm_url": "javascript:x"})
	if err != nil {
		t.Fatalf("Render() error = %v", err)
	}
	if rendered.Action != nil {
		t.Fatalf("Action = %+v, want nil for non-http value", *rendered.Action)
	}
}

func TestRendererActionUsesNextURLWhenFirstIsNotHTTP(t *testing.T) {
	registry := &VariableRegistry{variables: map[string][]domain.NotificationVariable{
		"test.two_urls": {
			{Key: "app_name", Required: true},
			{Key: "reset_url", Required: false},
			{Key: "dashboard_url", Required: false},
		},
	}}
	renderer := NewRenderer(registry)
	tpl := domain.NotificationTemplate{
		Code:               "test.two_urls",
		Name:               "Two URLs",
		Channel:            domain.ChannelEmail,
		Locale:             "id-ID",
		SubjectTemplate:    "Halo {{app_name}}",
		BodyTemplate:       "Satu {{reset_url}} dua {{dashboard_url}}",
		AvailableVariables: registry.Get("test.two_urls"),
	}

	rendered, err := renderer.Render(tpl, map[string]any{
		"app_name":      "Zyad Cloud",
		"reset_url":     "javascript:alert(1)",
		"dashboard_url": "https://app.example.test/app",
	})
	if err != nil {
		t.Fatalf("Render() error = %v", err)
	}
	if rendered.Action == nil {
		t.Fatal("Action = nil, want the second URL variable")
	}
	if rendered.Action.URL != "https://app.example.test/app" || rendered.Action.Label != "Buka Zyad Cloud" {
		t.Fatalf("Action = %+v", *rendered.Action)
	}
}
