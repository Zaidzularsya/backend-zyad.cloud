package template

import "testing"

func TestVariableRegistryGetReturnsCopy(t *testing.T) {
	registry := NewVariableRegistry()

	variables := registry.Get("auth.password_reset")
	if len(variables) != 4 {
		t.Fatalf("Get() length = %d, want 4", len(variables))
	}
	if variables[0].Key != "app_name" {
		t.Fatalf("Get() first key = %q, want app_name", variables[0].Key)
	}

	variables[0].Key = "changed"
	again := registry.Get("auth.password_reset")
	if again[0].Key != "app_name" {
		t.Fatalf("Get() returned mutable registry data, got key %q", again[0].Key)
	}
}

func TestVariableRegistryHas(t *testing.T) {
	registry := NewVariableRegistry()

	if !registry.Has("lead.created", "crm_url") {
		t.Fatal("Has() crm_url = false, want true")
	}
	if registry.Has("lead.created", "unknown") {
		t.Fatal("Has() unknown = true, want false")
	}
	if registry.Has("unknown.template", "crm_url") {
		t.Fatal("Has() unknown template = true, want false")
	}
}

func TestVariableRegistryCodes(t *testing.T) {
	registry := NewVariableRegistry()

	codes := registry.Codes()
	want := []string{
		"auth.email_verification",
		"auth.password_changed",
		"auth.password_reset",
		"auth.welcome",
		"crm.quotation_approved",
		"crm.quotation_revision_requested",
		"crm.sales_order_created",
		"landing.activation_paid",
		"lead.created",
		"mikrotik.isolation_task_failed",
		"payment.paid",
		"permission.updated",
		"receivable.invoice_send_failed",
		"receivable.payout_account_assigned",
		"receivable.payout_account_rejected",
		"receivable.payout_account_submitted",
		"receivable.payout_account_verified",
		"security.new_login",
		"self_serve.workspace_reactivated",
		"self_serve.workspace_suspended",
		"social.customer_claim_invite",
		"social.media_storage_warning",
		"social.moderation_post_hidden",
		"user.invitation",
		"whatsapp.session_disconnected",
	}
	if len(codes) != len(want) {
		t.Fatalf("Codes() length = %d, want %d", len(codes), len(want))
	}
	for i := range want {
		if codes[i] != want[i] {
			t.Fatalf("Codes()[%d] = %q, want %q", i, codes[i], want[i])
		}
	}
}
