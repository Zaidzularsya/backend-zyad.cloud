package service

import (
	"context"
	"errors"
	"testing"

	coreerrors "zyad.cloud/internal/core/errors"
	"zyad.cloud/internal/core/notification/domain"
	notificationtemplate "zyad.cloud/internal/core/notification/template"
)

func TestNotificationRuleServiceBuildPasswordResetNotification(t *testing.T) {
	service := NewNotificationRuleService()

	notification, err := service.BuildNotification(context.Background(), NotificationEvent{
		ID:     "event-1",
		Type:   "auth.password_reset_requested",
		UserID: "user-1",
		Payload: map[string]any{
			"app_name":   "Zyad Cloud",
			"user_id":    "user-1",
			"user_name":  "Admin",
			"user_email": "admin@example.test",
			"reset_url":  "https://app.example.test/reset",
			"expired_at": "2026-06-12 10:00 WIB",
		},
	})
	if err != nil {
		t.Fatalf("BuildNotification() error = %v", err)
	}

	if notification.TemplateCode != "auth.password_reset" {
		t.Fatalf("TemplateCode = %q, want auth.password_reset", notification.TemplateCode)
	}
	if notification.Channel != domain.ChannelEmail {
		t.Fatalf("Channel = %q, want %q", notification.Channel, domain.ChannelEmail)
	}
	if notification.Recipient.UserID != "user-1" || notification.Recipient.Email != "admin@example.test" {
		t.Fatalf("Recipient = %#v", notification.Recipient)
	}
	if notification.Locale != "id-ID" {
		t.Fatalf("Locale = %q, want id-ID", notification.Locale)
	}
}

func TestNotificationRuleServiceBuildEmailVerificationNotification(t *testing.T) {
	service := NewNotificationRuleService()

	notification, err := service.BuildNotification(context.Background(), NotificationEvent{
		ID:     "event-v",
		Type:   "auth.email_verification",
		UserID: "user-1",
		Recipient: domain.NotificationRecipient{
			Type:   "user",
			UserID: "user-1",
			Name:   "Admin",
			Email:  "admin@example.test",
		},
		Payload: map[string]any{
			"app_name":         "Zyad Cloud",
			"user_id":          "user-1",
			"user_name":        "Admin",
			"user_email":       "admin@example.test",
			"email":            "admin@example.test",
			"verification_url": "https://app.example.test/verify?token=x",
			"expired_at":       "2026-06-12 10:00 WIB",
		},
	})
	if err != nil {
		t.Fatalf("BuildNotification() error = %v", err)
	}

	if notification.TemplateCode != "auth.email_verification" {
		t.Fatalf("TemplateCode = %q, want auth.email_verification", notification.TemplateCode)
	}
	if notification.Channel != domain.ChannelEmail {
		t.Fatalf("Channel = %q, want %q", notification.Channel, domain.ChannelEmail)
	}
	if notification.Recipient.Email != "admin@example.test" {
		t.Fatalf("Recipient.Email = %q, want admin@example.test", notification.Recipient.Email)
	}
	if notification.Locale != "id-ID" {
		t.Fatalf("Locale = %q, want id-ID", notification.Locale)
	}
}

func TestNotificationRuleServiceBuildPasswordChangedNotification(t *testing.T) {
	service := NewNotificationRuleService()

	notification, err := service.BuildNotification(context.Background(), NotificationEvent{
		ID:     "event-2",
		Type:   "auth.password_changed",
		UserID: "user-1",
		Payload: map[string]any{
			"app_name":   "Zyad Cloud",
			"user_id":    "user-1",
			"user_name":  "Admin",
			"user_email": "admin@example.test",
			"changed_at": "2026-06-12T10:00:00Z",
		},
	})
	if err != nil {
		t.Fatalf("BuildNotification() error = %v", err)
	}
	if notification.TemplateCode != "auth.password_changed" {
		t.Fatalf("TemplateCode = %q, want auth.password_changed", notification.TemplateCode)
	}
	if notification.Recipient.Email != "admin@example.test" {
		t.Fatalf("Recipient.Email = %q", notification.Recipient.Email)
	}
}

func TestNotificationRuleServiceBuildInvitationNotification(t *testing.T) {
	service := NewNotificationRuleService()

	notification, err := service.BuildNotification(context.Background(), NotificationEvent{
		ID:             "event-2",
		Type:           "user.invited",
		OrganizationID: "org-1",
		Payload: map[string]any{
			"app_name":          "Zyad Cloud",
			"inviter_name":      "Owner",
			"invitee_email":     "member@example.test",
			"organization_name": "Acme Network",
			"invitation_url":    "https://app.example.test/invitations/accept",
			"expired_at":        "2026-06-19 10:00 WIB",
		},
	})
	if err != nil {
		t.Fatalf("BuildNotification() error = %v", err)
	}

	if notification.TemplateCode != "user.invitation" {
		t.Fatalf("TemplateCode = %q, want user.invitation", notification.TemplateCode)
	}
	if notification.Channel != domain.ChannelEmail {
		t.Fatalf("Channel = %q, want %q", notification.Channel, domain.ChannelEmail)
	}
	if notification.Recipient.Email != "member@example.test" {
		t.Fatalf("Recipient.Email = %q", notification.Recipient.Email)
	}
	if notification.OrganizationID != "org-1" {
		t.Fatalf("OrganizationID = %q, want org-1", notification.OrganizationID)
	}
}

func TestNotificationRuleServiceUnknownEvent(t *testing.T) {
	service := NewNotificationRuleService()

	_, err := service.BuildNotification(context.Background(), NotificationEvent{
		Type: "unknown.event",
	})
	if err == nil {
		t.Fatal("BuildNotification() error = nil, want error")
	}

	var appErr *coreerrors.AppError
	if !errors.As(err, &appErr) {
		t.Fatalf("error type = %T, want AppError", err)
	}
	if appErr.Code != "NOTIFICATION_RULE_NOT_FOUND" {
		t.Fatalf("error code = %q, want NOTIFICATION_RULE_NOT_FOUND", appErr.Code)
	}
}

func TestNotificationRuleServiceBuildReceivableSendFailedNotification(t *testing.T) {
	service := NewNotificationRuleService()

	notification, err := service.BuildNotification(context.Background(), NotificationEvent{
		ID:             "event-1",
		Type:           "receivable.invoice_send_failed",
		OrganizationID: "org-1",
		UserID:         "user-1",
		Recipient:      domain.NotificationRecipient{Type: "user", UserID: "user-1", Name: "Sari", Email: "sari@example.test"},
		Payload:        map[string]any{"user_name": "Sari", "invoice_number": "INV-2026-0001"},
	})
	if err != nil {
		t.Fatalf("BuildNotification() error = %v", err)
	}
	if notification.TemplateCode != "receivable.invoice_send_failed" || notification.Channel != domain.ChannelEmail || notification.Locale != "id-ID" {
		t.Fatalf("notification = %#v", notification)
	}
}

// Payload fixtures mirror what each publisher really sends (see audit in the
// platform-console PB-01 ledger); recipients are filled by the publisher.
func TestNotificationRuleServiceBuildsAuditedRules(t *testing.T) {
	service := NewNotificationRuleService()
	recipient := domain.NotificationRecipient{Type: "user", UserID: "user-1", Name: "Sari", Email: "sari@example.test"}

	cases := []struct {
		name     string
		event    string
		template string
		payload  map[string]any
	}{
		{"sales order created", "crm.sales_order_created", "crm.sales_order_created", map[string]any{
			"app_name": "Zyad Cloud", "user_name": "Sari", "so_number": "SO-1", "quotation_number": "QUO-1", "so_url": "https://x.test/so/1"}},
		{"quotation approved", "crm.quotation_approved", "crm.quotation_approved", map[string]any{
			"app_name": "Zyad Cloud", "user_name": "Sari", "quotation_number": "QUO-1", "responder_name": "Budi", "deal_url": "https://x.test/d/1"}},
		{"quotation revision requested", "crm.quotation_revision_requested", "crm.quotation_revision_requested", map[string]any{
			"app_name": "Zyad Cloud", "user_name": "Sari", "quotation_number": "QUO-1", "responder_name": "Budi",
			"deal_url": "https://x.test/d/1", "categories": "Harga/diskon", "note": "diskon"}},
		{"social post hidden", "social.moderation_post_hidden", "social.moderation_post_hidden", map[string]any{
			"app_name": "Zyad Cloud", "post_excerpt": "x", "report_count": "3", "review_url": "https://x.test/m"}},
		{"social storage warning", "social.media_storage_warning", "social.media_storage_warning", map[string]any{
			"app_name": "Zyad Cloud", "percent": "80", "active_bytes": "1", "quarantine_bytes": "1", "total_bytes": "2", "cap_bytes": "10"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			n, err := service.BuildNotification(context.Background(), NotificationEvent{
				ID: "e", Type: tc.event, UserID: "user-1", Recipient: recipient, Payload: tc.payload,
			})
			if err != nil {
				t.Fatalf("BuildNotification() error = %v", err)
			}
			if n.TemplateCode != tc.template {
				t.Fatalf("TemplateCode = %q, want %q", n.TemplateCode, tc.template)
			}
			if n.Channel != domain.ChannelEmail {
				t.Fatalf("Channel = %q, want email", n.Channel)
			}
			if n.Recipient.Email == "" {
				t.Fatal("Recipient.Email is empty")
			}
		})
	}
}

func TestDefaultNotificationRulesTemplateCodesAreRegistered(t *testing.T) {
	registry := notificationtemplate.NewVariableRegistry()
	for eventType, rule := range defaultNotificationRules() {
		if len(registry.Get(rule.TemplateCode)) == 0 {
			t.Errorf("rule %q uses template code %q which is not in the variable registry", eventType, rule.TemplateCode)
		}
	}
}

func TestNotificationRuleServiceBuildWelcomeNotification(t *testing.T) {
	service := NewNotificationRuleService()

	notification, err := service.BuildNotification(context.Background(), NotificationEvent{
		ID:     "event-welcome",
		Type:   "auth.welcome",
		UserID: "user-1",
		Payload: map[string]any{
			"app_name":      "Zyad Cloud",
			"user_id":       "user-1",
			"user_name":     "Sari",
			"user_email":    "sari@example.test",
			"dashboard_url": "https://app.example.test/app",
		},
	})
	if err != nil {
		t.Fatalf("BuildNotification() error = %v", err)
	}
	if notification.TemplateCode != "auth.welcome" || notification.Channel != domain.ChannelEmail {
		t.Fatalf("got template %q channel %q", notification.TemplateCode, notification.Channel)
	}
}
