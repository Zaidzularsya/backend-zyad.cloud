package service

import (
	"context"
	"errors"

	coretenant "zyad.cloud/internal/core/tenant"
)

// Antarmuka kanal: diimplementasikan adapter di modul mailbox & whatsapp
// (receivable tidak mengimpor keduanya).

type Attachment struct {
	Filename, MimeType string
	Content            []byte
}

// ChannelError: kanal tidak bisa dipakai (validasi/konfigurasi), bukan kegagalan kirim.
// Reason aman ditampilkan ke pengguna.
type ChannelError struct{ Reason string }

func (e *ChannelError) Error() string { return e.Reason }

var ErrChannelUnavailable = errors.New("channel unavailable")

func (e *ChannelError) Is(target error) bool { return target == ErrChannelUnavailable }

type EmailInput struct {
	SenderUserID, To, Subject, BodyHTML, ContactID, ClientRequestID string
	// Text: teks polos (bagian text/plain); boleh kosong.
	Text       string
	Attachment *Attachment
}

// WhatsAppInput dikirim dengan CanReadAll=true oleh adapter: pengirim invoice adalah
// pengguna penagihan, bukan pemilik percakapan CRM.
type WhatsAppInput struct {
	SenderUserID, ContactID, Text string
	Attachment                    *Attachment
	// FallbackToText: bila lampiran gagal terkirim di provider, cukup kirim Text.
	// Hanya diset bila Text memuat link invoice, supaya pelanggan tetap bisa
	// melihat/membayar invoice walau PDF tidak sampai.
	FallbackToText bool
}

type EmailSender interface {
	SendInvoiceEmail(ctx context.Context, scope coretenant.Scope, in EmailInput) (externalID string, err error)
}

type WhatsAppSender interface {
	SendInvoiceWhatsApp(ctx context.Context, scope coretenant.Scope, in WhatsAppInput) (externalID, recipient string, err error)
}

// EmailSenderPolicy: implementasi opsional EmailSender. Bila ada dan RequiresSenderUser false,
// kanal email tidak menuntut PIC/pengirim default.
type EmailSenderPolicy interface {
	RequiresSenderUser(ctx context.Context, scope coretenant.Scope) bool
}

type EmailIdentity struct{ FromEmail, FromName, ReplyToEmail string }

// EmailIdentitySource: implementasi opsional EmailSender; dipakai Pengaturan Penagihan.
type EmailIdentitySource interface {
	EmailIdentity(ctx context.Context, scope coretenant.Scope) (EmailIdentity, bool)
}
