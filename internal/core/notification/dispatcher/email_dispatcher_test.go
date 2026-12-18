package dispatcher

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"zyad.cloud/internal/core/notification/domain"
	"zyad.cloud/internal/core/notification/mailsender"
	notificationtemplate "zyad.cloud/internal/core/notification/template"
	"zyad.cloud/internal/platform/mail"
)

func TestEmailDispatcherSend(t *testing.T) {
	sentAt := time.Date(2026, 6, 12, 10, 0, 0, 0, time.UTC)
	mailer := &fakeMailer{
		result: mail.Result{
			Provider:  "smtp",
			MessageID: "message-1",
			Raw:       map[string]any{"accepted": true},
			SentAt:    sentAt,
		},
	}
	dispatcher := NewEmailDispatcher(mailer)

	result, err := dispatcher.Send(context.Background(), Message{
		Channel:     domain.ChannelEmail,
		Destination: "admin@example.test",
		Subject:     "Hello",
		Body:        "World",
		Metadata:    map[string]any{"template_code": "auth.password_reset"},
	})
	if err != nil {
		t.Fatalf("Send() error = %v", err)
	}
	if dispatcher.Channel() != domain.ChannelEmail {
		t.Fatalf("Channel() = %q, want %q", dispatcher.Channel(), domain.ChannelEmail)
	}
	if mailer.message.To != "admin@example.test" {
		t.Fatalf("mailer To = %q, want admin@example.test", mailer.message.To)
	}
	if result.Provider != "smtp" {
		t.Fatalf("Provider = %q, want smtp", result.Provider)
	}
	if result.ProviderMessageID != "message-1" {
		t.Fatalf("ProviderMessageID = %q, want message-1", result.ProviderMessageID)
	}
	if !result.SentAt.Equal(sentAt) {
		t.Fatalf("SentAt = %v, want %v", result.SentAt, sentAt)
	}
}

func TestEmailDispatcherRequiresDestination(t *testing.T) {
	dispatcher := NewEmailDispatcher(&fakeMailer{})

	_, err := dispatcher.Send(context.Background(), Message{Subject: "Hello"})
	if !errors.Is(err, ErrInvalidMessage) {
		t.Fatalf("Send() error = %v, want ErrInvalidMessage", err)
	}
}

func TestEmailDispatcherRequiresSubject(t *testing.T) {
	dispatcher := NewEmailDispatcher(&fakeMailer{})

	_, err := dispatcher.Send(context.Background(), Message{Destination: "admin@example.test"})
	if !errors.Is(err, ErrInvalidMessage) {
		t.Fatalf("Send() error = %v, want ErrInvalidMessage", err)
	}
}

func TestEmailDispatcherMapsProviderError(t *testing.T) {
	dispatcher := NewEmailDispatcher(&fakeMailer{err: errors.New("smtp down")})

	_, err := dispatcher.Send(context.Background(), Message{
		Destination: "admin@example.test",
		Subject:     "Hello",
	})
	if !errors.Is(err, ErrProviderFailed) {
		t.Fatalf("Send() error = %v, want ErrProviderFailed", err)
	}
}

type fakeMailer struct {
	message mail.Message
	result  mail.Result
	err     error
}

func (m *fakeMailer) Send(_ context.Context, message mail.Message) (mail.Result, error) {
	m.message = message
	if m.err != nil {
		return mail.Result{}, m.err
	}
	return m.result, nil
}

type fakeSenderResolver struct {
	byCategory map[mailsender.Category]mailsender.Resolved
	asked      []mailsender.Category
}

func (r *fakeSenderResolver) Resolve(_ context.Context, c mailsender.Category) mailsender.Resolved {
	r.asked = append(r.asked, c)
	return r.byCategory[c]
}

func TestEmailDispatcherWithoutResolverUnchanged(t *testing.T) {
	mailer := &fakeMailer{}
	d := NewEmailDispatcher(mailer)
	_, err := d.Send(context.Background(), Message{
		Destination: "a@example.test", Subject: "S", Body: "B",
		Metadata: map[string]any{"template_category": "billing"},
	})
	if err != nil {
		t.Fatalf("Send() error = %v", err)
	}
	if mailer.message.From != "" || mailer.message.FromName != "" || mailer.message.ReplyTo != "" || mailer.message.ReplyToName != "" {
		t.Fatalf("message sender fields must stay empty: %+v", mailer.message)
	}
}

func TestEmailDispatcherUsesPerCategoryMailer(t *testing.T) {
	billing := &fakeMailer{result: mail.Result{Provider: "smtp"}}
	support := &fakeMailer{err: errors.New("support down")}
	resolver := &fakeSenderResolver{byCategory: map[mailsender.Category]mailsender.Resolved{
		mailsender.CategoryBilling: {Mailer: billing, From: "billing@example.test", FromName: "Billing", ReplyTo: "help@example.test", ReplyToName: "Help", Source: mailsender.SourceDB},
		mailsender.CategorySupport: {Mailer: support, Source: mailsender.SourceDB},
	}}
	d := NewEmailDispatcher(&fakeMailer{err: errors.New("default must not be used")}, WithSenderResolver(resolver))

	_, err := d.Send(context.Background(), Message{
		Destination: "a@example.test", Subject: "S", Body: "B",
		Metadata: map[string]any{"template_category": "billing"},
	})
	if err != nil {
		t.Fatalf("Send() error = %v", err)
	}
	m := billing.message
	if m.From != "billing@example.test" || m.FromName != "Billing" || m.ReplyTo != "help@example.test" || m.ReplyToName != "Help" {
		t.Fatalf("billing message = %+v", m)
	}

	// Tanpa kategori -> support.
	_, err = d.Send(context.Background(), Message{Destination: "a@example.test", Subject: "S"})
	if !errors.Is(err, ErrProviderFailed) {
		t.Fatalf("support send error = %v, want ErrProviderFailed", err)
	}
	if got := resolver.asked[len(resolver.asked)-1]; got != mailsender.CategorySupport {
		t.Fatalf("category = %q, want support", got)
	}
}

func TestEmailDispatcherRecordsSenderMetadata(t *testing.T) {
	for _, source := range []string{mailsender.SourceDB, mailsender.SourceEnv} {
		mailer := &fakeMailer{result: mail.Result{Provider: "smtp", Raw: map[string]any{"accepted": true}}}
		resolver := &fakeSenderResolver{byCategory: map[mailsender.Category]mailsender.Resolved{
			mailsender.CategoryAccount: {Mailer: mailer, From: "acc@example.test", ReplyTo: "r@example.test", TransportID: "t-1", Source: source},
		}}
		d := NewEmailDispatcher(nil, WithSenderResolver(resolver))
		res, err := d.Send(context.Background(), Message{
			Destination: "a@example.test", Subject: "S",
			Metadata: map[string]any{"template_category": "account"},
		})
		if err != nil {
			t.Fatalf("Send() error = %v", err)
		}
		raw := res.RawResponse
		if raw["sender_source"] != source || raw["from_email"] != "acc@example.test" || raw["reply_to"] != "r@example.test" || raw["transport_id"] != "t-1" {
			t.Fatalf("source %s raw = %#v", source, raw)
		}
		if raw["accepted"] != true {
			t.Fatalf("original raw keys lost: %#v", raw)
		}
	}
}

type failingRenderer struct{}

func (failingRenderer) Render(notificationtemplate.EmailContent) (string, error) {
	return "", errors.New("render boom")
}

func newTestLayout(t *testing.T) *notificationtemplate.EmailLayout {
	t.Helper()
	layout, err := notificationtemplate.NewEmailLayout(notificationtemplate.EmailBrand{AppName: "Zyad Cloud", CompanyName: "PT Contoh"})
	if err != nil {
		t.Fatalf("NewEmailLayout() error = %v", err)
	}
	return layout
}

func actionMessage() Message {
	return Message{
		Destination: "user@example.test",
		Subject:     "Reset",
		Body:        "Buka tautan berikut",
		Metadata: map[string]any{
			"template_category": "account",
			"action_url":        "https://app.example.test/reset",
			"action_label":      "Atur ulang kata sandi",
		},
	}
}

func TestEmailDispatcherRendersHTMLWithLayout(t *testing.T) {
	mailer := &fakeMailer{}
	resolver := &fakeSenderResolver{byCategory: map[mailsender.Category]mailsender.Resolved{
		mailsender.CategoryAccount: {Mailer: mailer, From: "acc@example.test", ReplyTo: "bantuan@example.test", Source: mailsender.SourceDB},
	}}
	d := NewEmailDispatcher(nil, WithSenderResolver(resolver), WithEmailLayout(newTestLayout(t)))

	if _, err := d.Send(context.Background(), actionMessage()); err != nil {
		t.Fatalf("Send() error = %v", err)
	}
	html := mailer.message.HTMLBody
	if !strings.Contains(html, `data-role="action"`) || !strings.Contains(html, "https://app.example.test/reset") || !strings.Contains(html, "Atur ulang kata sandi") {
		t.Fatalf("HTMLBody missing action button: %s", html)
	}
	if !strings.Contains(html, "bantuan@example.test") {
		t.Fatalf("HTMLBody missing reply-to line: %s", html)
	}
	if mailer.message.Body != "Buka tautan berikut" {
		t.Fatalf("Body = %q, want original text", mailer.message.Body)
	}
}

func TestEmailDispatcherWithoutLayoutSendsTextOnly(t *testing.T) {
	mailer := &fakeMailer{}
	d := NewEmailDispatcher(mailer)
	if _, err := d.Send(context.Background(), actionMessage()); err != nil {
		t.Fatalf("Send() error = %v", err)
	}
	if mailer.message.HTMLBody != "" {
		t.Fatalf("HTMLBody = %q, want empty", mailer.message.HTMLBody)
	}
}

func TestEmailDispatcherOldLogWithoutAction(t *testing.T) {
	mailer := &fakeMailer{}
	d := NewEmailDispatcher(mailer, WithEmailLayout(newTestLayout(t)))
	msg := actionMessage()
	msg.Metadata = map[string]any{"template_code": "auth.password_reset"}
	if _, err := d.Send(context.Background(), msg); err != nil {
		t.Fatalf("Send() error = %v", err)
	}
	if mailer.message.HTMLBody == "" {
		t.Fatal("HTMLBody empty, want HTML without button")
	}
	if strings.Contains(mailer.message.HTMLBody, `data-role="action"`) {
		t.Fatalf("HTMLBody has action button: %s", mailer.message.HTMLBody)
	}
}

func TestEmailDispatcherFallbackEnvNoReplyLine(t *testing.T) {
	mailer := &fakeMailer{}
	resolver := &fakeSenderResolver{byCategory: map[mailsender.Category]mailsender.Resolved{
		mailsender.CategoryAccount: {Mailer: mailer, From: "env@example.test", ReplyTo: "", Source: mailsender.SourceEnv},
	}}
	d := NewEmailDispatcher(nil, WithSenderResolver(resolver), WithEmailLayout(newTestLayout(t)))
	if _, err := d.Send(context.Background(), actionMessage()); err != nil {
		t.Fatalf("Send() error = %v", err)
	}
	if mailer.message.HTMLBody == "" || strings.Contains(mailer.message.HTMLBody, "Balas email ini") {
		t.Fatalf("unexpected HTMLBody: %s", mailer.message.HTMLBody)
	}
}

func TestEmailDispatcherLayoutErrorFallsBackToText(t *testing.T) {
	mailer := &fakeMailer{}
	d := NewEmailDispatcher(mailer)
	withRenderer(failingRenderer{})(d)
	if _, err := d.Send(context.Background(), actionMessage()); err != nil {
		t.Fatalf("Send() error = %v, want nil", err)
	}
	if mailer.message.HTMLBody != "" || mailer.message.Body != "Buka tautan berikut" {
		t.Fatalf("message = %+v, want text only", mailer.message)
	}
}
