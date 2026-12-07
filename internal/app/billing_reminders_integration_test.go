//go:build integration

package app

import (
	"context"
	"fmt"
	"testing"
	"time"

	inboxrepo "zyad.cloud/internal/modules/inbox/repository"
	inboxservice "zyad.cloud/internal/modules/inbox/service"
	"zyad.cloud/internal/platform/database"
	"zyad.cloud/internal/platform/database/testutil"
)

// 2026-12-07 10:00 WIB.
var billingReminderNow = time.Date(2026, 12, 7, 3, 0, 0, 0, time.UTC)

func billingDay(offset int) time.Time {
	return time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC).AddDate(0, 0, offset)
}

type billingReminderFixture struct {
	t        *testing.T
	ctx      context.Context
	db       *database.Pool
	platform string
	tenant   string
	owner    string
	reader   string
	member   string
	account  string // receivable account of the platform
	order    string // sales order of the tenant's company
	contract string
	suffix   string
	orgs     []string
	users    []string
	roles    []string
}

func newBillingReminderFixture(t *testing.T) *billingReminderFixture {
	t.Helper()
	db := testutil.OpenTestDatabase(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	t.Cleanup(cancel)
	f := &billingReminderFixture{t: t, ctx: ctx, db: db, suffix: fmt.Sprintf("%d", time.Now().UnixNano())}
	t.Cleanup(f.cleanup)

	f.platform = f.newOrg("platform")
	f.tenant = f.newOrg("tenant")
	f.owner = f.newMember(f.tenant, "owner", true)
	f.reader = f.newMember(f.tenant, "reader", false)
	f.member = f.newMember(f.tenant, "member", false)
	f.assignRole(f.reader, f.tenant, f.newRole("reader", true))
	f.assignRole(f.member, f.tenant, f.newRole("member", false))

	f.account = f.scoped(f.platform, `INSERT INTO receivable_accounts (organization_id, name) VALUES ($1, 'Tenant') RETURNING id::text`, f.platform)
	company := f.scoped(f.platform, `INSERT INTO crm_companies (organization_id, name, tenant_organization_id)
		VALUES ($1, 'Tenant Co', $2) RETURNING id::text`, f.platform, f.tenant)
	f.contract = f.scoped(f.platform, `INSERT INTO receivable_contracts (organization_id, account_id, contract_number, start_date)
		VALUES ($1, $2, $3, $4) RETURNING id::text`, f.platform, f.account, "CTR-"+f.suffix, billingDay(-30))
	f.order = f.newOrder(f.platform, company, &f.contract)
	return f
}

func (f *billingReminderFixture) newOrg(label string) string {
	f.t.Helper()
	var id string
	if err := f.db.QueryRow(f.ctx, `INSERT INTO organizations (type, slug, name, status, data_placement)
		VALUES ('customer', $1, $2, 'active', 'shared') RETURNING id::text`,
		"br-"+label+"-"+f.suffix, "Billing "+label).Scan(&id); err != nil {
		f.t.Fatalf("insert org: %v", err)
	}
	f.orgs = append(f.orgs, id)
	return id
}

func (f *billingReminderFixture) newMember(org, label string, owner bool) string {
	f.t.Helper()
	var id string
	if err := f.db.QueryRow(f.ctx, `INSERT INTO users (name, email, status) VALUES ($1, $2, 'active') RETURNING id::text`,
		label, label+"-"+f.suffix+"@example.test").Scan(&id); err != nil {
		f.t.Fatalf("insert user: %v", err)
	}
	f.users = append(f.users, id)
	if _, err := f.db.Exec(f.ctx, `INSERT INTO organization_memberships (organization_id, user_id, status, is_owner)
		VALUES ($1::uuid, $2::uuid, 'active', $3)`, org, id, owner); err != nil {
		f.t.Fatalf("insert membership: %v", err)
	}
	return id
}

// newRole creates a role, granting organization.billing.read when billing is true.
func (f *billingReminderFixture) newRole(label string, billing bool) string {
	f.t.Helper()
	var id string
	slug := "br-" + label + "-" + f.suffix
	if err := f.db.QueryRow(f.ctx, `INSERT INTO roles (role_name, slug) VALUES ($1, $1) RETURNING id::text`, slug).Scan(&id); err != nil {
		f.t.Fatalf("insert role: %v", err)
	}
	f.roles = append(f.roles, id)
	perm := "organization.billing.manage"
	if billing {
		perm = billingReadPermission
	}
	if _, err := f.db.Exec(f.ctx, `INSERT INTO role_permissions (role_id, permission_id)
		SELECT $1::uuid, id FROM permissions WHERE slug = $2`, id, perm); err != nil {
		f.t.Fatalf("grant permission: %v", err)
	}
	return id
}

func (f *billingReminderFixture) assignRole(user, org, role string) {
	f.t.Helper()
	if _, err := f.db.Exec(f.ctx, `INSERT INTO user_roles (user_id, role_id, organization_id) VALUES ($1::uuid, $2::uuid, $3::uuid)`,
		user, role, org); err != nil {
		f.t.Fatalf("assign role: %v", err)
	}
}

func (f *billingReminderFixture) newOrder(org, company string, contract *string) string {
	f.t.Helper()
	quotation := f.scoped(org, `INSERT INTO crm_quotations (organization_id, quotation_number) VALUES ($1, $2) RETURNING id::text`,
		org, "Q-"+f.suffix)
	return f.scoped(org, `INSERT INTO crm_sales_orders (organization_id, so_number, quotation_id, company_id, contract_id, status)
		VALUES ($1, $2, $3, $4, $5, 'confirmed') RETURNING id::text`, org, "SO-"+f.suffix, quotation, company, contract)
}

// invoice inserts a platform invoice; contract=true bills it through the contract instead of the sales order.
func (f *billingReminderFixture) invoice(number, status string, issue, due time.Time, contract bool) string {
	f.t.Helper()
	sourceType, sourceID, contractID := "sales_order", &f.order, (*string)(nil)
	if contract {
		sourceType, sourceID, contractID = "contract", nil, &f.contract
	}
	paid := "0"
	if status == "paid" {
		paid = "150000"
	}
	return f.scoped(f.platform, `INSERT INTO receivable_invoices
			(organization_id, account_id, invoice_number, status, source_type, source_id, contract_id, issue_date, due_date, grand_total, amount_paid)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, 150000, $10) RETURNING id::text`,
		f.platform, f.account, number+"-"+f.suffix, status, sourceType, sourceID, contractID, issue, due, paid)
}

func (f *billingReminderFixture) scoped(org, query string, args ...any) string {
	f.t.Helper()
	tx, err := f.db.Begin(f.ctx)
	if err != nil {
		f.t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	if _, err := tx.Exec(f.ctx, "SELECT set_config('app.organization_id', $1, true)", org); err != nil {
		f.t.Fatal(err)
	}
	var id string
	if err := tx.QueryRow(f.ctx, query, args...).Scan(&id); err != nil {
		f.t.Fatalf("%s: %v", query, err)
	}
	if err := tx.Commit(f.ctx); err != nil {
		f.t.Fatal(err)
	}
	return id
}

func (f *billingReminderFixture) run() {
	f.t.Helper()
	sink := inboxservice.NewInboxService(inboxrepo.NewNotificationRepository(f.db), nil, func() time.Time { return billingReminderNow })
	r := newBillingReminders(f.db, sink, f.platform, func() time.Time { return billingReminderNow })
	r.links = fakeInvoiceLinks{}
	if err := r.Run(f.ctx); err != nil {
		f.t.Fatalf("Run: %v", err)
	}
}

type fakeInvoiceLinks struct{}

func (fakeInvoiceLinks) Link(_ context.Context, invoiceID string) (string, error) {
	return "https://app.example.test/i/" + invoiceID, nil
}

type sentReminder struct {
	Type, Org, Dedupe, URL, DueDate, Total string
	DaysLeft                               int
}

// sent returns the notifications a user has for the invoice.
func (f *billingReminderFixture) sent(user, invoice string) []sentReminder {
	f.t.Helper()
	rows, err := f.db.Query(f.ctx, `
		SELECT type, COALESCE(organization_id::text, ''), COALESCE(dedupe_key, ''), COALESCE(data->>'url', ''),
			data->>'due_date', data->>'total', (data->>'days_left')::int
		FROM user_notifications WHERE user_id = $1::uuid AND target_type = 'invoice' AND target_id = $2::uuid
		ORDER BY dedupe_key`, user, invoice)
	if err != nil {
		f.t.Fatalf("read notifications: %v", err)
	}
	defer rows.Close()
	var out []sentReminder
	for rows.Next() {
		var s sentReminder
		if err := rows.Scan(&s.Type, &s.Org, &s.Dedupe, &s.URL, &s.DueDate, &s.Total, &s.DaysLeft); err != nil {
			f.t.Fatal(err)
		}
		out = append(out, s)
	}
	return out
}

func (f *billingReminderFixture) cleanup() {
	c := context.Background()
	for _, u := range f.users {
		_, _ = f.db.Exec(c, `DELETE FROM user_notifications WHERE user_id = $1::uuid`, u)
		_, _ = f.db.Exec(c, `DELETE FROM user_roles WHERE user_id = $1::uuid`, u)
	}
	for _, org := range f.orgs {
		tx, err := f.db.Begin(c)
		if err != nil {
			continue
		}
		_, _ = tx.Exec(c, "SELECT set_config('app.organization_id', $1, true)", org)
		for _, table := range []string{"receivable_invoices", "crm_sales_orders", "receivable_contracts", "receivable_accounts", "crm_quotations", "crm_companies"} {
			_, _ = tx.Exec(c, "DELETE FROM "+table+" WHERE organization_id = $1::uuid", org)
		}
		_ = tx.Commit(c)
		_, _ = f.db.Exec(c, `DELETE FROM organization_memberships WHERE organization_id = $1::uuid`, org)
	}
	for _, r := range f.roles {
		_, _ = f.db.Exec(c, `DELETE FROM roles WHERE id = $1::uuid`, r)
	}
	for _, u := range f.users {
		_, _ = f.db.Exec(c, `DELETE FROM users WHERE id = $1::uuid`, u)
	}
	for _, org := range f.orgs {
		_, _ = f.db.Exec(c, `DELETE FROM organizations WHERE id = $1::uuid`, org)
	}
}

func TestBillingReminders_IssuedOnceAcrossRuns(t *testing.T) {
	f := newBillingReminderFixture(t)
	inv := f.invoice("INV-NEW", "issued", billingDay(-1), billingDay(13), false)
	old := f.invoice("INV-OLD", "issued", billingDay(-3), billingDay(11), false)

	f.run()
	f.run()

	got := f.sent(f.owner, inv)
	if len(got) != 1 {
		t.Fatalf("owner notifications = %+v, want exactly one", got)
	}
	want := sentReminder{Type: "billing.invoice_issued", Org: f.tenant, Dedupe: "inv_issued:" + inv,
		URL: "https://app.example.test/i/" + inv, DueDate: "2026-12-20", Total: "150000.00", DaysLeft: 13}
	if got[0] != want {
		t.Fatalf("notification = %+v, want %+v", got[0], want)
	}
	if got := f.sent(f.owner, old); len(got) != 0 {
		t.Fatalf("invoice issued 3 days ago must not be announced, got %+v", got)
	}
}

func TestBillingReminders_DueH3AndH0(t *testing.T) {
	f := newBillingReminderFixture(t)
	h3 := f.invoice("INV-H3", "issued", billingDay(-10), billingDay(3), true) // through the contract
	h0 := f.invoice("INV-H0", "overdue", billingDay(-10), billingDay(0), false)
	h3Overdue := f.invoice("INV-H3-OVERDUE", "overdue", billingDay(-10), billingDay(3), false)

	f.run()
	f.run()

	if got := f.sent(f.owner, h3); len(got) != 1 || got[0].Type != "billing.invoice_due" || got[0].Dedupe != "inv_due3:"+h3 || got[0].DaysLeft != 3 {
		t.Fatalf("H-3 notifications = %+v, want one billing.invoice_due inv_due3 with days_left 3", got)
	}
	if got := f.sent(f.owner, h0); len(got) != 1 || got[0].Type != "billing.invoice_due" || got[0].Dedupe != "inv_due0:"+h0 || got[0].DaysLeft != 0 || got[0].DueDate != "2026-12-07" {
		t.Fatalf("H-0 notifications = %+v, want one billing.invoice_due inv_due0 with days_left 0", got)
	}
	if got := f.sent(f.owner, h3Overdue); len(got) != 0 {
		t.Fatalf("H-3 applies to issued invoices only, got %+v", got)
	}
}

func TestBillingReminders_PaidInvoiceSkipped(t *testing.T) {
	f := newBillingReminderFixture(t)
	paid := f.invoice("INV-PAID", "paid", billingDay(0), billingDay(0), false)
	voided := f.invoice("INV-VOID", "void", billingDay(0), billingDay(3), false)

	f.run()

	for _, inv := range []string{paid, voided} {
		if got := f.sent(f.owner, inv); len(got) != 0 {
			t.Fatalf("closed invoice must not notify, got %+v", got)
		}
	}
}

func TestBillingReminders_RecipientsOwnersAndBillingReaders(t *testing.T) {
	f := newBillingReminderFixture(t)
	inv := f.invoice("INV-R", "issued", billingDay(0), billingDay(14), false)

	f.run()

	for name, user := range map[string]string{"owner": f.owner, "billing reader": f.reader} {
		if got := f.sent(user, inv); len(got) != 1 {
			t.Fatalf("%s notifications = %+v, want one", name, got)
		}
	}
	if got := f.sent(f.member, inv); len(got) != 0 {
		t.Fatalf("member without organization.billing.read must not be notified, got %+v", got)
	}
}

func TestBillingReminders_ReceivableOfTenantCustomersIgnored(t *testing.T) {
	f := newBillingReminderFixture(t)
	// The tenant sells to its own customer workspace, who is linked like a subscription.
	customer := f.newOrg("customer")
	customerOwner := f.newMember(customer, "customer-owner", true)
	account := f.scoped(f.tenant, `INSERT INTO receivable_accounts (organization_id, name) VALUES ($1, 'Customer') RETURNING id::text`, f.tenant)
	company := f.scoped(f.tenant, `INSERT INTO crm_companies (organization_id, name, tenant_organization_id)
		VALUES ($1, 'Customer Co', $2) RETURNING id::text`, f.tenant, customer)
	order := f.newOrder(f.tenant, company, nil)
	own := f.scoped(f.tenant, `INSERT INTO receivable_invoices
			(organization_id, account_id, invoice_number, status, source_type, source_id, issue_date, due_date, grand_total)
		VALUES ($1, $2, $3, 'issued', 'sales_order', $4, $5, $5, 99000) RETURNING id::text`,
		f.tenant, account, "TEN-"+f.suffix, order, billingDay(0))

	f.run()

	for _, user := range []string{f.owner, f.reader, customerOwner} {
		if got := f.sent(user, own); len(got) != 0 {
			t.Fatalf("tenant's own receivable must not notify, got %+v", got)
		}
	}
}

func TestBillingReminders_TwoTenantsIsolated(t *testing.T) {
	f := newBillingReminderFixture(t)
	invA := f.invoice("INV-A", "issued", billingDay(0), billingDay(14), false)

	// Tenant B is a second workspace subscribed to the same platform.
	tenantB := f.newOrg("tenant-b")
	ownerB := f.newMember(tenantB, "owner-b", true)
	companyB := f.scoped(f.platform, `INSERT INTO crm_companies (organization_id, name, tenant_organization_id)
		VALUES ($1, 'Tenant B Co', $2) RETURNING id::text`, f.platform, tenantB)
	quotationB := f.scoped(f.platform, `INSERT INTO crm_quotations (organization_id, quotation_number) VALUES ($1, $2) RETURNING id::text`,
		f.platform, "QB-"+f.suffix)
	orderB := f.scoped(f.platform, `INSERT INTO crm_sales_orders (organization_id, so_number, quotation_id, company_id, status)
		VALUES ($1, $2, $3, $4, 'confirmed') RETURNING id::text`, f.platform, "SOB-"+f.suffix, quotationB, companyB)
	invB := f.scoped(f.platform, `INSERT INTO receivable_invoices
			(organization_id, account_id, invoice_number, status, source_type, source_id, issue_date, due_date, grand_total)
		VALUES ($1, $2, $3, 'issued', 'sales_order', $4, $5, $6, 150000) RETURNING id::text`,
		f.platform, f.account, "INV-B-"+f.suffix, orderB, billingDay(0), billingDay(14))

	f.run()

	if got := f.sent(ownerB, invA); len(got) != 0 {
		t.Fatalf("tenant B owner got tenant A's invoice: %+v", got)
	}
	if got := f.sent(f.owner, invB); len(got) != 0 {
		t.Fatalf("tenant A owner got tenant B's invoice: %+v", got)
	}
	if got := f.sent(ownerB, invB); len(got) != 1 || got[0].Org != tenantB {
		t.Fatalf("tenant B owner notifications = %+v, want one for tenant B", got)
	}
	if got := f.sent(f.owner, invA); len(got) != 1 || got[0].Org != f.tenant {
		t.Fatalf("tenant A owner notifications = %+v, want one for tenant A", got)
	}
	var foreign int
	if err := f.db.QueryRow(f.ctx, `SELECT count(*) FROM user_notifications
		WHERE user_id = $1::uuid AND target_type = 'invoice' AND organization_id IS DISTINCT FROM $2::uuid`, ownerB, tenantB).Scan(&foreign); err != nil || foreign != 0 {
		t.Fatalf("tenant B owner has %d invoice notifications of other organizations (err=%v)", foreign, err)
	}
}
