package dispatcher

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"zyad.cloud/internal/core/notification/domain"
	"zyad.cloud/internal/core/notification/mailsender"
	notificationtemplate "zyad.cloud/internal/core/notification/template"
	"zyad.cloud/internal/platform/mail"
)

// SenderResolver memilih mailer + identitas pengirim per kategori template.
type SenderResolver interface {
	Resolve(ctx context.Context, category mailsender.Category) mailsender.Resolved
}

type EmailDispatcherOption func(*EmailDispatcher)

// WithSenderResolver mengaktifkan pengiriman lewat pengirim per kategori.
// Tanpa opsi ini dispatcher memakai mailer bawaan seperti sebelumnya.
func WithSenderResolver(r SenderResolver) EmailDispatcherOption {
	return func(d *EmailDispatcher) { d.resolver = r }
}

// emailRenderer membungkus layout HTML agar dispatcher bisa diuji tanpa layout asli.
type emailRenderer interface {
	Render(notificationtemplate.EmailContent) (string, error)
}

// WithEmailLayout mengaktifkan bagian HTML pada email. Tanpa opsi ini email
// dikirim teks saja seperti sebelumnya.
func WithEmailLayout(l *notificationtemplate.EmailLayout) EmailDispatcherOption {
	return func(d *EmailDispatcher) {
		if l != nil {
			d.layout = l
		}
	}
}

func withRenderer(r emailRenderer) EmailDispatcherOption {
	return func(d *EmailDispatcher) { d.layout = r }
}

type EmailDispatcher struct {
	mailer   mail.Mailer
	resolver SenderResolver
	layout   emailRenderer
	now      func() time.Time
}

func NewEmailDispatcher(mailer mail.Mailer, opts ...EmailDispatcherOption) *EmailDispatcher {
	d := &EmailDispatcher{
		mailer: mailer,
		now:    time.Now,
	}
	for _, opt := range opts {
		opt(d)
	}
	return d
}

func (d *EmailDispatcher) Channel() domain.Channel {
	return domain.ChannelEmail
}

func (d *EmailDispatcher) Send(ctx context.Context, message Message) (ProviderResult, error) {
	if strings.TrimSpace(message.Destination) == "" {
		return ProviderResult{}, fmt.Errorf("%w: email destination is required", ErrInvalidMessage)
	}
	if strings.TrimSpace(message.Subject) == "" {
		return ProviderResult{}, fmt.Errorf("%w: email subject is required", ErrInvalidMessage)
	}

	mailer := d.mailer
	out := mail.Message{
		To:       message.Destination,
		Subject:  message.Subject,
		Body:     message.Body,
		Metadata: message.Metadata,
	}
	var resolved *mailsender.Resolved
	if d.resolver != nil {
		category := mailsender.CategorySupport
		if raw, ok := message.Metadata["template_category"].(string); ok && mailsender.Category(raw).Valid() {
			category = mailsender.Category(raw)
		}
		r := d.resolver.Resolve(ctx, category)
		resolved = &r
		if r.Mailer != nil {
			mailer = r.Mailer
		}
		out.From, out.FromName = r.From, r.FromName
		out.ReplyTo, out.ReplyToName = r.ReplyTo, r.ReplyToName
	}
	if d.layout != nil {
		content := notificationtemplate.EmailContent{Subject: message.Subject, Body: message.Body, ReplyTo: out.ReplyTo}
		if url, _ := message.Metadata["action_url"].(string); url != "" {
			label, _ := message.Metadata["action_label"].(string)
			content.Action = &notificationtemplate.EmailAction{URL: url, Label: label}
		}
		html, err := d.layout.Render(content)
		if err != nil {
			code, _ := message.Metadata["template_code"].(string)
			slog.Warn("notification: render email HTML gagal, kirim teks", "template_code", code, "error", err)
		} else {
			out.HTMLBody = html
		}
	}
	if mailer == nil {
		return ProviderResult{}, fmt.Errorf("%w: mailer is required", ErrProviderFailed)
	}

	result, err := mailer.Send(ctx, out)
	if err != nil {
		return ProviderResult{}, fmt.Errorf("%w: %v", ErrProviderFailed, err)
	}

	sentAt := result.SentAt
	if sentAt.IsZero() {
		sentAt = d.now().UTC()
	}

	raw := result.Raw
	if resolved != nil {
		raw = make(map[string]any, len(result.Raw)+4)
		for k, v := range result.Raw {
			raw[k] = v
		}
		raw["from_email"] = resolved.From
		raw["reply_to"] = resolved.ReplyTo
		raw["transport_id"] = resolved.TransportID
		raw["sender_source"] = resolved.Source
	}

	return ProviderResult{
		Provider:          result.Provider,
		ProviderMessageID: result.MessageID,
		RawResponse:       raw,
		SentAt:            sentAt,
	}, nil
}
