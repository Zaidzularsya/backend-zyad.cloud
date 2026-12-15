package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"time"

	"zyad.cloud/internal/config"
	"zyad.cloud/internal/core/businesstime"
	coretenant "zyad.cloud/internal/core/tenant"
	inboxdomain "zyad.cloud/internal/modules/inbox/domain"
	inboxrepo "zyad.cloud/internal/modules/inbox/repository"
	inboxservice "zyad.cloud/internal/modules/inbox/service"
	organizationrepo "zyad.cloud/internal/modules/organization/repository"
	organizationservice "zyad.cloud/internal/modules/organization/service"
	"zyad.cloud/internal/platform/database"
	"zyad.cloud/internal/platform/redis"
)

const (
	billingRemindersIdentity = "billing-reminders"
	// billingIssuedWindowDays: an invoice issued up to this many days ago is
	// still announced (covers worker downtime); the dedupe key keeps it single.
	billingIssuedWindowDays = 2
	billingDueSoonDays      = 3
	billingReadPermission   = "organization.billing.read"
)

// invoiceLinker returns the public link of a platform invoice (same link as
// the subscription page shows). Optional: without it data.url is omitted.
type invoiceLinker interface {
	Link(ctx context.Context, invoiceID string) (string, error)
}

// billingReminders writes in-app notifications about subscription invoices
// (receivable invoices of the platform organization billed to a workspace's
// linked company) to the workspace owners and billing readers.
type billingReminders struct {
	db            *database.Pool
	sink          inboxservice.Sink
	platformOrgID string
	clock         func() time.Time
	links         invoiceLinker
}

func newBillingReminders(db *database.Pool, sink inboxservice.Sink, platformOrgID string, clock func() time.Time) billingReminders {
	if clock == nil {
		clock = time.Now
	}
	return billingReminders{db: db, sink: sink, platformOrgID: platformOrgID, clock: clock}
}

type subscriptionInvoiceRow struct {
	TenantID, InvoiceID, Number, Status, Total, AmountPaid string
	IssueDate, DueDate                                     *time.Time
}

// Run sends the due reminders once. Notifications are deduplicated per user
// and invoice, so running it repeatedly is safe. Only a failure to read the
// invoices is returned; a failing tenant is logged and skipped.
func (b billingReminders) Run(ctx context.Context) error {
	today := businesstime.DayOf(b.clock())
	invoices, err := b.candidates(ctx, today)
	if err != nil {
		return err
	}
	recipients := map[string][]string{}
	for _, inv := range invoices {
		entries := reminderEntries(inv, today)
		if len(entries) == 0 {
			continue
		}
		users, ok := recipients[inv.TenantID]
		if !ok {
			users, err = b.recipients(ctx, inv.TenantID)
			if err != nil {
				if errors.Is(err, context.Canceled) {
					return err
				}
				slog.ErrorContext(ctx, "billing reminders: recipients unavailable", "organization_id", inv.TenantID, "error", err)
				continue
			}
			recipients[inv.TenantID] = users
		}
		if len(users) == 0 {
			continue
		}
		url := b.link(ctx, inv.InvoiceID)
		for _, e := range entries {
			if url != "" {
				e.Data["url"] = url
			}
			for _, userID := range users {
				entry := e
				entry.UserID = userID
				b.sink.Notify(ctx, entry)
			}
		}
	}
	return nil
}

func (b billingReminders) link(ctx context.Context, invoiceID string) string {
	if b.links == nil {
		return ""
	}
	url, err := b.links.Link(ctx, invoiceID)
	if err != nil {
		slog.WarnContext(ctx, "billing reminders: invoice link unavailable", "invoice_id", invoiceID, "error", err)
		return ""
	}
	return url
}

// reminderEntries decides which notifications an invoice is due for today
// (UserID is filled per recipient by the caller).
func reminderEntries(inv subscriptionInvoiceRow, today time.Time) []inboxdomain.Entry {
	var out []inboxdomain.Entry
	daysLeft := 0
	dueDate := ""
	if inv.DueDate != nil {
		dueDate = inv.DueDate.Format(time.DateOnly)
		daysLeft = int(inv.DueDate.Sub(today).Hours() / 24)
	}
	entry := func(typ inboxdomain.Type, dedupe string, days int) inboxdomain.Entry {
		return inboxdomain.Entry{
			Type: typ, OrganizationID: inv.TenantID, TargetType: "invoice", TargetID: inv.InvoiceID,
			DedupeKey: dedupe,
			Data:      map[string]any{"invoice_number": inv.Number, "total": inv.Total, "due_date": dueDate, "days_left": days},
		}
	}
	open := inv.Status == "issued" || inv.Status == "overdue"
	if open && inv.IssueDate != nil && !inv.IssueDate.Before(today.AddDate(0, 0, -billingIssuedWindowDays)) {
		out = append(out, entry(inboxdomain.TypeInvoiceIssued, "inv_issued:"+inv.InvoiceID, daysLeft))
	}
	if inv.DueDate == nil {
		return out
	}
	if inv.Status == "issued" && inv.DueDate.Equal(today.AddDate(0, 0, billingDueSoonDays)) {
		out = append(out, entry(inboxdomain.TypeInvoiceDue, "inv_due3:"+inv.InvoiceID, billingDueSoonDays))
	}
	if open && inv.DueDate.Equal(today) && unpaid(inv) {
		out = append(out, entry(inboxdomain.TypeInvoiceDue, "inv_due0:"+inv.InvoiceID, 0))
	}
	return out
}

func unpaid(inv subscriptionInvoiceRow) bool {
	total, ok1 := new(big.Rat).SetString(inv.Total)
	paid, ok2 := new(big.Rat).SetString(inv.AmountPaid)
	return !ok1 || !ok2 || paid.Cmp(total) < 0
}

// candidates reads the open platform invoices that may need a reminder today.
// The chain mirrors TenantAccess.Subscription: company linked to the
// workspace → its non-cancelled sales orders → invoices of the sales order or
// of its contract. The tables are under FORCE RLS, so the read runs in a
// transaction scoped to the platform organization.
func (b billingReminders) candidates(ctx context.Context, today time.Time) ([]subscriptionInvoiceRow, error) {
	tx, err := b.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("billing reminders: begin: %w", err)
	}
	defer tx.Rollback(context.Background())
	if _, err := tx.Exec(ctx, "SELECT set_config('app.organization_id', $1, true)", b.platformOrgID); err != nil {
		return nil, fmt.Errorf("billing reminders: scope: %w", err)
	}
	rows, err := tx.Query(ctx, `
		WITH orders AS (
			SELECT c.tenant_organization_id AS tenant_id, s.id AS order_id, s.contract_id
			FROM crm_companies c
			JOIN crm_sales_orders s ON s.organization_id = c.organization_id AND s.company_id = c.id
			WHERE c.organization_id = $1::uuid AND c.tenant_organization_id IS NOT NULL
				AND c.deleted_at IS NULL AND s.status <> 'cancelled'
		)
		SELECT DISTINCT o.tenant_id::text, i.id::text, COALESCE(i.invoice_number, ''), i.status,
			i.grand_total::text, i.amount_paid::text, i.issue_date, i.due_date
		FROM orders o
		JOIN receivable_invoices i ON i.organization_id = $1::uuid
			AND ((i.source_type = 'sales_order' AND i.source_id = o.order_id)
				OR (o.contract_id IS NOT NULL AND i.contract_id = o.contract_id))
		WHERE i.status IN ('issued', 'overdue')
			AND (i.issue_date >= $2::date - $3::int OR i.due_date IN ($2::date, $2::date + $4::int))`,
		b.platformOrgID, today, billingIssuedWindowDays, billingDueSoonDays)
	if err != nil {
		return nil, fmt.Errorf("billing reminders: read invoices: %w", err)
	}
	defer rows.Close()
	var out []subscriptionInvoiceRow
	for rows.Next() {
		var r subscriptionInvoiceRow
		if err := rows.Scan(&r.TenantID, &r.InvoiceID, &r.Number, &r.Status, &r.Total, &r.AmountPaid, &r.IssueDate, &r.DueDate); err != nil {
			return nil, fmt.Errorf("billing reminders: scan invoice: %w", err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("billing reminders: read invoices: %w", err)
	}
	return out, nil
}

// recipients lists the active members of the workspace who are its owner or
// hold organization.billing.read there (role grant or direct allow, not
// denied), resolved like the permission repository does for one organization.
// These tables are not under RLS: the organization filter is explicit.
func (b billingReminders) recipients(ctx context.Context, organizationID string) ([]string, error) {
	rows, err := b.db.Query(ctx, `
		SELECT DISTINCT m.user_id::text
		FROM organization_memberships m
		JOIN users u ON u.id = m.user_id AND u.deleted_at IS NULL
		WHERE m.organization_id = $1::uuid AND m.status = 'active'
			AND (
				m.is_owner
				OR EXISTS (
					SELECT 1 FROM user_roles ur JOIN roles r ON r.id = ur.role_id
					WHERE ur.user_id = m.user_id
						AND (ur.organization_id = m.organization_id OR ur.organization_id IS NULL)
						AND (r.slug = 'organization_owner' OR r.role_name = 'organization_owner'))
				OR (
					(EXISTS (
						SELECT 1 FROM user_roles ur
						JOIN role_permissions rp ON rp.role_id = ur.role_id
						JOIN permissions p ON p.id = rp.permission_id
						WHERE ur.user_id = m.user_id AND ur.organization_id = m.organization_id AND p.slug = $2)
					OR EXISTS (
						SELECT 1 FROM user_permissions up JOIN permissions p ON p.id = up.permission_id
						WHERE up.user_id = m.user_id AND up.organization_id = m.organization_id
							AND p.slug = $2 AND up.effect = 'allow'))
					AND NOT EXISTS (
						SELECT 1 FROM user_permissions up JOIN permissions p ON p.id = up.permission_id
						WHERE up.user_id = m.user_id AND up.organization_id = m.organization_id
							AND p.slug = $2 AND up.effect = 'deny')))
		ORDER BY 1`, organizationID, billingReadPermission)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// platformInvoiceLinks issues the invoice's public link through the receivable
// invoice service, as subscriptionReader.Link does for the subscription page.
type platformInvoiceLinks struct {
	link  func(ctx context.Context, scope coretenant.Scope, id, userID string) (string, time.Time, error)
	scope func(ctx context.Context) (coretenant.Scope, error)
}

func (l platformInvoiceLinks) Link(ctx context.Context, invoiceID string) (string, error) {
	scope, err := l.scope(ctx)
	if err != nil {
		return "", fmt.Errorf("platform scope: %w", err)
	}
	url, _, err := l.link(ctx, scope, invoiceID, "")
	return url, err
}

// BillingReminderRunner is the worker entry point of the subscription invoice
// reminders.
type BillingReminderRunner struct{ reminders billingReminders }

func (r *BillingReminderRunner) Run(ctx context.Context) error { return r.reminders.Run(ctx) }

// NewBillingReminderRunner wires the reminders for cmd/worker. It returns nil
// when SOCIAL_FEED_ENABLED=false (the notification inbox is off). Without
// Redis the unread-count push is in-process only (no API connection gets it;
// clients still see the notification on their next fetch). When the
// receivable module cannot be built the reminders are sent without url.
func NewBillingReminderRunner(cfg config.Config, db *database.Pool, redisClient *redis.Client, log *slog.Logger) *BillingReminderRunner {
	if !cfg.Social.Feed.Enabled {
		return nil
	}
	sink := inboxservice.NewInboxService(inboxrepo.NewNotificationRepository(db), newUserEventBus(redisClient, log), time.Now)
	reminders := newBillingReminders(db, sink, cfg.MultiTenant.PlatformOrganizationID, time.Now)

	module, err := newWorkerReceivableModule(cfg, db, log)
	if err != nil {
		log.Warn("billing reminders: invoice links disabled", "error", err)
	} else {
		resolver := organizationservice.NewWorkerResolver(organizationrepo.NewOrganizationRepository(db), billingRemindersIdentity)
		reminders.links = platformInvoiceLinks{
			link: module.Invoices.Link,
			scope: func(ctx context.Context) (coretenant.Scope, error) {
				tc, err := resolver.ResolveWorkerOrganization(ctx, cfg.MultiTenant.PlatformOrganizationID, billingRemindersIdentity)
				if err != nil {
					return coretenant.Scope{}, err
				}
				return coretenant.NewScope(tc)
			},
		}
	}
	return &BillingReminderRunner{reminders: reminders}
}
