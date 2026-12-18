package app

import (
	"context"
	"errors"
	"testing"
	"time"

	"zyad.cloud/internal/core/notification/mailsender"
	coretenant "zyad.cloud/internal/core/tenant"
	mailboxservice "zyad.cloud/internal/modules/mailbox/service"
	organizationmodel "zyad.cloud/internal/modules/organization/model"
	receivableservice "zyad.cloud/internal/modules/receivable/service"
	"zyad.cloud/internal/platform/mail"
)

type fakeInvoiceOrgs struct {
	org organizationmodel.Organization
	err error
}

func (f fakeInvoiceOrgs) FindByID(context.Context, string) (organizationmodel.Organization, error) {
	return f.org, f.err
}

type fakeBillingResolver struct {
	resolved   mailsender.Resolved
	calls      int
	categories []mailsender.Category
}

func (f *fakeBillingResolver) Resolve(_ context.Context, category mailsender.Category) mailsender.Resolved {
	f.calls++
	f.categories = append(f.categories, category)
	return f.resolved
}

type fakeInvoiceFallback struct {
	inputs []receivableservice.EmailInput
}

func (f *fakeInvoiceFallback) SendInvoiceEmail(_ context.Context, _ coretenant.Scope, in receivableservice.EmailInput) (string, error) {
	f.inputs = append(f.inputs, in)
	return "fallback-id", nil
}

type fakeInvoiceMailer struct {
	messages []mail.Message
	err      error
	ctxs     []context.Context
}

func (f *fakeInvoiceMailer) Send(ctx context.Context, m mail.Message) (mail.Result, error) {
	f.ctxs = append(f.ctxs, ctx)
	f.messages = append(f.messages, m)
	if f.err != nil {
		return mail.Result{}, f.err
	}
	return mail.Result{MessageID: "billing-msg-1"}, nil
}

func platformEmailScope(t *testing.T) coretenant.Scope {
	t.Helper()
	scope, err := coretenant.NewScope(mikrotikTenantContext(t, "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb"))
	if err != nil {
		t.Fatal(err)
	}
	return scope
}

func platformOrg() organizationmodel.Organization {
	return organizationmodel.Organization{Type: coretenant.OrganizationTypePlatform}
}

func tenantOrg() organizationmodel.Organization {
	return organizationmodel.Organization{Type: coretenant.OrganizationTypeCustomer}
}

func billingResolved(m mail.Mailer, source string) mailsender.Resolved {
	return mailsender.Resolved{
		Mailer: m, From: "billing@example.test", FromName: "Zyad Billing",
		ReplyTo: "billing@example.test", Source: source,
	}
}

func testInvoiceInput() receivableservice.EmailInput {
	return receivableservice.EmailInput{
		SenderUserID: "u1", To: "buyer@example.test", Subject: "Invoice INV-1",
		Text: "Halo", BodyHTML: "<p>Halo</p>",
		Attachment: &receivableservice.Attachment{Filename: "INV-1.pdf", Content: []byte("%PDF-1")},
	}
}

func TestPlatformInvoiceEmailTenantOrgUsesMailbox(t *testing.T) {
	mailer := &fakeInvoiceMailer{}
	fb := &fakeInvoiceFallback{}
	p := platformInvoiceEmail{
		orgs:     fakeInvoiceOrgs{org: tenantOrg()},
		senders:  &fakeBillingResolver{resolved: billingResolved(mailer, mailsender.SourceDB)},
		fallback: fb,
	}
	in := testInvoiceInput()
	id, err := p.SendInvoiceEmail(context.Background(), platformEmailScope(t), in)
	if err != nil || id != "fallback-id" {
		t.Fatalf("id=%q err=%v", id, err)
	}
	if len(fb.inputs) != 1 || len(mailer.messages) != 0 {
		t.Fatalf("fallback=%d mailer=%d", len(fb.inputs), len(mailer.messages))
	}
	got := fb.inputs[0]
	if got.To != in.To || got.Subject != in.Subject || got.Text != in.Text || got.BodyHTML != in.BodyHTML ||
		got.SenderUserID != in.SenderUserID || got.Attachment != in.Attachment {
		t.Fatalf("input berubah: %+v", got)
	}
}

func TestPlatformInvoiceEmailEnvSourceUsesMailbox(t *testing.T) {
	mailer := &fakeInvoiceMailer{}
	fb := &fakeInvoiceFallback{}
	p := platformInvoiceEmail{
		orgs:     fakeInvoiceOrgs{org: platformOrg()},
		senders:  &fakeBillingResolver{resolved: billingResolved(mailer, mailsender.SourceEnv)},
		fallback: fb,
	}
	if _, err := p.SendInvoiceEmail(context.Background(), platformEmailScope(t), testInvoiceInput()); err != nil {
		t.Fatal(err)
	}
	if len(fb.inputs) != 1 || len(mailer.messages) != 0 {
		t.Fatalf("fallback=%d mailer=%d", len(fb.inputs), len(mailer.messages))
	}
}

func TestPlatformInvoiceEmailSendsViaBillingSender(t *testing.T) {
	mailer := &fakeInvoiceMailer{}
	fb := &fakeInvoiceFallback{}
	resolver := &fakeBillingResolver{resolved: billingResolved(mailer, mailsender.SourceDB)}
	p := platformInvoiceEmail{
		orgs:     fakeInvoiceOrgs{org: platformOrg()},
		senders:  resolver,
		fallback: fb,
	}
	id, err := p.SendInvoiceEmail(context.Background(), platformEmailScope(t), testInvoiceInput())
	if len(resolver.categories) != 1 || resolver.categories[0] != mailsender.CategoryBilling {
		t.Fatalf("categories = %v", resolver.categories)
	}
	if err != nil || id != "billing-msg-1" {
		t.Fatalf("id=%q err=%v", id, err)
	}
	if len(fb.inputs) != 0 || len(mailer.messages) != 1 {
		t.Fatalf("fallback=%d mailer=%d", len(fb.inputs), len(mailer.messages))
	}
	m := mailer.messages[0]
	if m.To != "buyer@example.test" || m.Subject != "Invoice INV-1" ||
		m.From != "billing@example.test" || m.FromName != "Zyad Billing" || m.ReplyTo != "billing@example.test" ||
		m.Body != "Halo" || m.HTMLBody != "<p>Halo</p>" {
		t.Fatalf("message = %+v", m)
	}
	if len(m.Attachments) != 1 || m.Attachments[0].Filename != "INV-1.pdf" ||
		m.Attachments[0].ContentType != "application/pdf" || string(m.Attachments[0].Content) != "%PDF-1" {
		t.Fatalf("attachments = %+v", m.Attachments)
	}
}

func TestPlatformInvoiceEmailSendHasDeadline(t *testing.T) {
	mailer := &fakeInvoiceMailer{}
	p := platformInvoiceEmail{
		orgs:     fakeInvoiceOrgs{org: platformOrg()},
		senders:  &fakeBillingResolver{resolved: billingResolved(mailer, mailsender.SourceDB)},
		fallback: &fakeInvoiceFallback{},
	}
	before := time.Now()
	if _, err := p.SendInvoiceEmail(context.Background(), platformEmailScope(t), testInvoiceInput()); err != nil {
		t.Fatal(err)
	}
	if len(mailer.ctxs) != 1 {
		t.Fatalf("mailer calls = %d", len(mailer.ctxs))
	}
	deadline, ok := mailer.ctxs[0].Deadline()
	if !ok {
		t.Fatal("context ke mailer tanpa deadline")
	}
	if deadline.After(before.Add(8*time.Second + time.Second)) {
		t.Fatalf("deadline terlalu jauh: %v", deadline.Sub(before))
	}
}

func TestPlatformInvoiceEmailSMTPErrorDoesNotFallBack(t *testing.T) {
	mailer := &fakeInvoiceMailer{err: errors.New("smtp down")}
	fb := &fakeInvoiceFallback{}
	p := platformInvoiceEmail{
		orgs:     fakeInvoiceOrgs{org: platformOrg()},
		senders:  &fakeBillingResolver{resolved: billingResolved(mailer, mailsender.SourceDB)},
		fallback: fb,
	}
	_, err := p.SendInvoiceEmail(context.Background(), platformEmailScope(t), testInvoiceInput())
	if err == nil {
		t.Fatal("expected error")
	}
	var ce *receivableservice.ChannelError
	if errors.As(err, &ce) {
		t.Fatalf("must not be ChannelError: %v", err)
	}
	if len(fb.inputs) != 0 {
		t.Fatalf("fallback dipanggil %d kali", len(fb.inputs))
	}
}

func TestPlatformInvoiceEmailOrgLookupErrorUsesMailbox(t *testing.T) {
	mailer := &fakeInvoiceMailer{}
	fb := &fakeInvoiceFallback{}
	p := platformInvoiceEmail{
		orgs:     fakeInvoiceOrgs{err: errors.New("db down")},
		senders:  &fakeBillingResolver{resolved: billingResolved(mailer, mailsender.SourceDB)},
		fallback: fb,
	}
	if _, err := p.SendInvoiceEmail(context.Background(), platformEmailScope(t), testInvoiceInput()); err != nil {
		t.Fatal(err)
	}
	if len(fb.inputs) != 1 || len(mailer.messages) != 0 {
		t.Fatalf("fallback=%d mailer=%d", len(fb.inputs), len(mailer.messages))
	}
}

func TestPlatformInvoiceEmailNotRequiresSenderUser(t *testing.T) {
	mailer := &fakeInvoiceMailer{}
	scope := platformEmailScope(t)
	plat := platformInvoiceEmail{
		orgs:    fakeInvoiceOrgs{org: platformOrg()},
		senders: &fakeBillingResolver{resolved: billingResolved(mailer, mailsender.SourceDB)},
	}
	if plat.RequiresSenderUser(context.Background(), scope) {
		t.Fatal("platform + db sender must not require sender user")
	}
	id, ok := plat.EmailIdentity(context.Background(), scope)
	if !ok || id.FromEmail != "billing@example.test" || id.FromName != "Zyad Billing" || id.ReplyToEmail != "billing@example.test" {
		t.Fatalf("identity = %+v ok=%v", id, ok)
	}

	ten := platformInvoiceEmail{
		orgs:    fakeInvoiceOrgs{org: tenantOrg()},
		senders: &fakeBillingResolver{resolved: billingResolved(mailer, mailsender.SourceDB)},
	}
	if !ten.RequiresSenderUser(context.Background(), scope) {
		t.Fatal("tenant must require sender user")
	}
	if _, ok := ten.EmailIdentity(context.Background(), scope); ok {
		t.Fatal("tenant identity must not be ok")
	}
}

func TestReceivableEmailSenderWrapsOnlyWhenWired(t *testing.T) {
	wired := receivableEmailSender(receivableBuild{
		BillingSenders: &fakeBillingResolver{}, Organizations: fakeInvoiceOrgs{},
	})
	if _, ok := wired.(platformInvoiceEmail); !ok {
		t.Fatalf("wired = %T, want platformInvoiceEmail", wired)
	}
	plain := receivableEmailSender(receivableBuild{})
	if _, ok := plain.(*mailboxservice.InvoiceMailer); !ok {
		t.Fatalf("plain = %T, want *InvoiceMailer", plain)
	}
}
