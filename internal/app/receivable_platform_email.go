package app

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"zyad.cloud/internal/core/notification/mailsender"
	coretenant "zyad.cloud/internal/core/tenant"
	organizationmodel "zyad.cloud/internal/modules/organization/model"
	receivableservice "zyad.cloud/internal/modules/receivable/service"
	"zyad.cloud/internal/platform/mail"
)

// platformEmailTimeout membatasi satu sesi SMTP invoice platform. Pengiriman berjalan di dalam
// request HTTP (termasuk checkout self-serve), jadi harus di bawah write timeout HTTP 15 detik;
// tanpa batas, SMTP yang macet bisa menahan request sampai 60 detik dan pembeli kehilangan tautan bayar.
const platformEmailTimeout = 8 * time.Second

type billingSenderResolver interface {
	Resolve(ctx context.Context, category mailsender.Category) mailsender.Resolved
}

type organizationTypeReader interface {
	FindByID(ctx context.Context, id string) (organizationmodel.Organization, error)
}

// platformInvoiceEmail memilih jalur kirim invoice per kirim: organisasi platform dengan
// pengirim Tagihan aktif di DB memakai pengirim itu; selain itu (tenant, sumber env, tipe org
// tidak terbaca) memakai mailbox pribadi lewat fallback. Perakitan di internal/app agar
// receivable tidak mengimpor notification/organization.
type platformInvoiceEmail struct {
	orgs     organizationTypeReader
	senders  billingSenderResolver
	fallback receivableservice.EmailSender
}

var (
	_ receivableservice.EmailSender         = platformInvoiceEmail{}
	_ receivableservice.EmailSenderPolicy   = platformInvoiceEmail{}
	_ receivableservice.EmailIdentitySource = platformInvoiceEmail{}
)

// platformSender mengembalikan (resolved, true) hanya bila org platform DAN pengirim berasal dari DB.
// Dipanggil di setiap GET/PUT pengaturan, jadi tidak boleh gagal: error baca org jatuh ke mailbox.
func (p platformInvoiceEmail) platformSender(ctx context.Context, scope coretenant.Scope) (mailsender.Resolved, bool) {
	org, err := p.orgs.FindByID(ctx, scope.OrganizationID())
	if err != nil {
		slog.WarnContext(ctx, "receivable: tipe organisasi tidak terbaca, email invoice lewat mailbox",
			"organization_id", scope.OrganizationID(), "error", err)
		return mailsender.Resolved{}, false
	}
	if !org.IsPlatform() {
		return mailsender.Resolved{}, false
	}
	resolved := p.senders.Resolve(ctx, mailsender.CategoryBilling)
	if resolved.Source != mailsender.SourceDB || resolved.Mailer == nil {
		return mailsender.Resolved{}, false
	}
	return resolved, true
}

func (p platformInvoiceEmail) SendInvoiceEmail(ctx context.Context, scope coretenant.Scope, in receivableservice.EmailInput) (string, error) {
	resolved, ok := p.platformSender(ctx, scope)
	if !ok {
		return p.fallback.SendInvoiceEmail(ctx, scope, in)
	}
	msg := mail.Message{
		To: in.To, Subject: in.Subject, Body: in.Text, HTMLBody: in.BodyHTML,
		From: resolved.From, FromName: resolved.FromName,
		ReplyTo: resolved.ReplyTo, ReplyToName: resolved.ReplyToName,
	}
	if in.Attachment != nil {
		contentType := in.Attachment.MimeType
		if contentType == "" {
			contentType = "application/pdf"
		}
		msg.Attachments = []mail.Attachment{{
			Filename: in.Attachment.Filename, ContentType: contentType, Content: in.Attachment.Content,
		}}
	}
	// Gagal kirim tidak jatuh ke mailbox: bisa terkirim ganda dan menyamarkan konfigurasi rusak.
	sendCtx, cancel := context.WithTimeout(ctx, platformEmailTimeout)
	defer cancel()
	result, err := resolved.Mailer.Send(sendCtx, msg)
	if err != nil {
		return "", fmt.Errorf("platform billing email: %w", err)
	}
	return result.MessageID, nil
}

func (p platformInvoiceEmail) RequiresSenderUser(ctx context.Context, scope coretenant.Scope) bool {
	_, ok := p.platformSender(ctx, scope)
	return !ok
}

func (p platformInvoiceEmail) EmailIdentity(ctx context.Context, scope coretenant.Scope) (receivableservice.EmailIdentity, bool) {
	resolved, ok := p.platformSender(ctx, scope)
	if !ok {
		return receivableservice.EmailIdentity{}, false
	}
	return receivableservice.EmailIdentity{FromEmail: resolved.From, FromName: resolved.FromName, ReplyToEmail: resolved.ReplyTo}, true
}
