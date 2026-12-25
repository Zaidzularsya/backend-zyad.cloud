//go:build integration

package repository

import (
	"context"
	"testing"
	"time"

	"zyad.cloud/internal/core/notification/domain"
	"zyad.cloud/internal/platform/database/testutil"
)

func TestTemplateRepositoryLifecycleIntegration(t *testing.T) {
	db := testutil.OpenTestDatabase(t)
	repo := NewTemplateRepository(db)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	code := testutil.UniqueCode("auth.password_reset")
	template := domain.NotificationTemplate{
		Code:            code,
		Name:            "Password Reset",
		Channel:         domain.ChannelEmail,
		Locale:          "id-ID",
		SubjectTemplate: "Reset password",
		BodyTemplate:    "Hello {{name}}, reset link: {{reset_link}}",
		AvailableVariables: []domain.NotificationVariable{
			{Key: "name", Description: "Recipient name", Required: true},
			{Key: "reset_link", Description: "Reset password link", Required: true},
		},
		SamplePayload: map[string]any{
			"name":       "Admin",
			"reset_link": "https://example.test/reset",
		},
		IsActive: true,
	}

	if err := repo.Create(ctx, &template); err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	if template.ID == "" {
		t.Fatal("Create() did not populate template ID")
	}
	if template.Status != domain.TemplateStatusDraft {
		t.Fatalf("Create() Status = %q, want %q", template.Status, domain.TemplateStatusDraft)
	}

	found, err := repo.FindByID(ctx, template.ID)
	if err != nil {
		t.Fatalf("FindByID() error = %v", err)
	}
	if found.Code != code {
		t.Fatalf("FindByID() Code = %q, want %q", found.Code, code)
	}
	if len(found.AvailableVariables) != 2 {
		t.Fatalf("FindByID() AvailableVariables length = %d, want 2", len(found.AvailableVariables))
	}

	if err := repo.Activate(ctx, template.ID); err != nil {
		t.Fatalf("Activate() error = %v", err)
	}

	active, err := repo.FindActiveByCodeChannelLocale(ctx, code, domain.ChannelEmail, "id-ID")
	if err != nil {
		t.Fatalf("FindActiveByCodeChannelLocale() error = %v", err)
	}
	if !active.CanBeUsed() {
		t.Fatal("FindActiveByCodeChannelLocale() returned template that cannot be used")
	}

	activeOnly := true
	list, err := repo.List(ctx, TemplateListFilter{
		Code:     code,
		Channel:  domain.ChannelEmail,
		IsActive: &activeOnly,
		Limit:    10,
	})
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	if len(list) != 1 {
		t.Fatalf("List() length = %d, want 1", len(list))
	}

	if err := repo.SoftDelete(ctx, template.ID); err != nil {
		t.Fatalf("SoftDelete() error = %v", err)
	}

	if _, err := repo.FindActiveByCodeChannelLocale(ctx, code, domain.ChannelEmail, "id-ID"); err == nil {
		t.Fatal("FindActiveByCodeChannelLocale() expected error after soft delete")
	}
}

func TestTemplateRepositoryCategoryByIDIntegration(t *testing.T) {
	db := testutil.OpenTestDatabase(t)
	repo := NewTemplateRepository(db)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	template := domain.NotificationTemplate{
		Code: testutil.UniqueCode("category.lookup"), Name: "Category", Channel: domain.ChannelEmail, Locale: "id-ID",
		SubjectTemplate: "S", BodyTemplate: "B", IsActive: true,
	}
	if err := repo.Create(ctx, &template); err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	t.Cleanup(func() { _ = repo.SoftDelete(context.Background(), template.ID) })

	if _, err := db.Exec(ctx, `UPDATE notification_templates SET category = 'billing' WHERE id = $1`, template.ID); err != nil {
		t.Fatalf("set category: %v", err)
	}
	got, err := repo.CategoryByID(ctx, template.ID)
	if err != nil || got != "billing" {
		t.Fatalf("CategoryByID() = %q, %v; want billing", got, err)
	}
	if _, err := repo.CategoryByID(ctx, "00000000-0000-0000-0000-000000000000"); err == nil {
		t.Fatal("CategoryByID(unknown) expected error")
	}
}

func TestTemplateRepositoryPersistsCategory(t *testing.T) {
	db := testutil.OpenTestDatabase(t)
	repo := NewTemplateRepository(db)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	template := domain.NotificationTemplate{
		Code: testutil.UniqueCode("category.persist"), Name: "Category", Channel: domain.ChannelEmail, Locale: "id-ID",
		SubjectTemplate: "S", BodyTemplate: "B", IsActive: true, Category: "billing",
	}
	if err := repo.Create(ctx, &template); err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	t.Cleanup(func() { _ = repo.SoftDelete(context.Background(), template.ID) })
	if template.Category != "billing" {
		t.Fatalf("Create() Category = %q, want billing", template.Category)
	}

	template.Category = "account"
	if err := repo.Update(ctx, &template); err != nil {
		t.Fatalf("Update() error = %v", err)
	}
	found, err := repo.FindByID(ctx, template.ID)
	if err != nil || found.Category != "account" {
		t.Fatalf("FindByID() Category = %q, %v; want account", found.Category, err)
	}

	empty := domain.NotificationTemplate{
		Code: testutil.UniqueCode("category.default"), Name: "Default", Channel: domain.ChannelEmail, Locale: "id-ID",
		SubjectTemplate: "S", BodyTemplate: "B", IsActive: true,
	}
	if err := repo.Create(ctx, &empty); err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	t.Cleanup(func() { _ = repo.SoftDelete(context.Background(), empty.ID) })
	if empty.Category != "support" {
		t.Fatalf("Create() empty Category = %q, want support", empty.Category)
	}
}

func TestTemplateListFiltersByCategory(t *testing.T) {
	db := testutil.OpenTestDatabase(t)
	repo := NewTemplateRepository(db)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	code := testutil.UniqueCode("category.filter")
	for _, category := range []string{"billing", "info"} {
		template := domain.NotificationTemplate{
			Code: code, Name: "Filter", Channel: domain.ChannelEmail, Locale: "id-ID", Version: map[string]int{"billing": 1, "info": 2}[category],
			SubjectTemplate: "S", BodyTemplate: "B", Category: category,
		}
		if err := repo.Create(ctx, &template); err != nil {
			t.Fatalf("Create(%s) error = %v", category, err)
		}
		t.Cleanup(func() { _ = repo.SoftDelete(context.Background(), template.ID) })
	}

	list, err := repo.List(ctx, TemplateListFilter{Code: code, Category: "billing"})
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	if len(list) != 1 || list[0].Category != "billing" {
		t.Fatalf("List(category=billing) = %+v, want exactly 1 billing", list)
	}
}
