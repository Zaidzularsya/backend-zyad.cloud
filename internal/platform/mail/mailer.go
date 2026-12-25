package mail

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"mime"
	"net"
	netmail "net/mail"
	"net/smtp"
	"strings"
	"syscall"
	"time"

	"zyad.cloud/internal/config"
)

type Message struct {
	To      string
	Subject string
	Body    string
	// HTMLBody, when set, sends multipart/alternative with Body as the
	// text/plain part. Empty keeps the legacy text/plain-only message.
	HTMLBody string
	Metadata map[string]any

	// From, when set, overrides the mailer's configured sender for both the
	// SMTP envelope and the From header. FromName is its display name.
	From     string
	FromName string
	// ReplyTo, when set, adds a Reply-To header. ReplyToName is its display name.
	ReplyTo     string
	ReplyToName string

	// Attachments, when set, sends multipart/mixed with the files attached.
	Attachments []Attachment
}

type Result struct {
	Provider  string
	MessageID string
	Raw       map[string]any
	SentAt    time.Time
}

type Mailer interface {
	Send(ctx context.Context, message Message) (Result, error)
}

type SMTPConfig struct {
	Host     string
	Port     int
	User     string
	Password string
	// OAuthToken, when set, authenticates with SASL XOAUTH2 as User
	// instead of a password.
	OAuthToken string
	From       string
	Secure     bool
	TLS        bool
	// RequireTLS fails the connection when TLS is set but the server does
	// not offer STARTTLS, instead of continuing in plaintext.
	RequireTLS bool
	// DialControl, when set, runs before each connection (e.g. to reject
	// private addresses for user-supplied hosts).
	DialControl func(network, address string, conn syscall.RawConn) error
}

type SMTPMailer struct {
	config SMTPConfig
}

func NewMailerFromConfig(cfg config.MailConfig) Mailer {
	if strings.TrimSpace(cfg.Host) == "" {
		return NewNoopMailer()
	}

	return NewSMTPMailer(SMTPConfig{
		Host:     cfg.Host,
		Port:     cfg.Port,
		User:     cfg.User,
		Password: cfg.Password,
		From:     cfg.From,
		Secure:   cfg.Secure,
		TLS:      cfg.TLS,
	})
}

func NewSMTPMailer(cfg SMTPConfig) *SMTPMailer {
	if cfg.Port == 0 {
		cfg.Port = 587
	}
	return &SMTPMailer{config: cfg}
}

func (m *SMTPMailer) Send(ctx context.Context, message Message) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}

	cfg := m.config
	host := strings.TrimSpace(cfg.Host)
	if host == "" {
		return Result{}, errors.New("mail host is required")
	}

	envelopeFrom, headerFrom := resolveSender(cfg)
	if from := strings.TrimSpace(message.From); from != "" {
		address, err := netmail.ParseAddress(from)
		if err != nil || !strings.EqualFold(address.Address, from) {
			return Result{}, errors.New("mail: invalid from address")
		}
		envelopeFrom = address.Address
		headerFrom = (&netmail.Address{Name: stripNewlines(message.FromName), Address: address.Address}).String()
	}
	headerReplyTo := ""
	if replyTo := strings.TrimSpace(message.ReplyTo); replyTo != "" {
		address, err := netmail.ParseAddress(replyTo)
		if err != nil || !strings.EqualFold(address.Address, replyTo) {
			return Result{}, errors.New("mail: invalid reply-to address")
		}
		headerReplyTo = (&netmail.Address{Name: stripNewlines(message.ReplyToName), Address: address.Address}).String()
	}
	if envelopeFrom == "" {
		return Result{}, errors.New("mail from is required")
	}

	to := strings.TrimSpace(message.To)
	if to == "" {
		return Result{}, errors.New("mail recipient is required")
	}

	address := net.JoinHostPort(host, fmt.Sprintf("%d", cfg.Port))
	client, err := dialSMTP(ctx, cfg, address)
	if err != nil {
		return Result{}, err
	}
	defer client.Close()

	if err := authenticate(client, cfg, host); err != nil {
		return Result{}, err
	}

	if err := client.Mail(envelopeFrom); err != nil {
		return Result{}, fmt.Errorf("smtp mail from: %w", err)
	}
	if err := client.Rcpt(to); err != nil {
		return Result{}, fmt.Errorf("smtp recipient: %w", err)
	}

	composedMessage, err := composeMessage(headerFrom, headerReplyTo, to, message.Subject, message.Body, message.HTMLBody, message.Attachments)
	if err != nil {
		return Result{}, fmt.Errorf("compose message: %w", err)
	}

	writer, err := client.Data()
	if err != nil {
		return Result{}, fmt.Errorf("smtp data: %w", err)
	}
	if _, err := writer.Write(composedMessage); err != nil {
		_ = writer.Close()
		return Result{}, fmt.Errorf("smtp write message: %w", err)
	}
	if err := writer.Close(); err != nil {
		return Result{}, fmt.Errorf("smtp close message: %w", err)
	}
	// Setelah DATA diterima server pesan sudah terkirim; kegagalan QUIT tidak boleh membuat
	// pemanggil menganggap gagal lalu mengirim ulang.
	if err := client.Quit(); err != nil {
		slog.Warn("mail: QUIT gagal setelah pesan diterima server", "error", err)
	}

	sentAt := time.Now().UTC()
	return Result{
		Provider:  "smtp",
		MessageID: fmt.Sprintf("smtp-%d", sentAt.UnixNano()),
		Raw: map[string]any{
			"to":      to,
			"subject": message.Subject,
		},
		SentAt: sentAt,
	}, nil
}

// smtpDefaultIOTimeout bounds the whole SMTP session when the caller's context
// has no deadline, so a server that never answers cannot block a worker.
const smtpDefaultIOTimeout = 60 * time.Second

// dialTCP mencoba IPv4 ("tcp4") lebih dulu untuk hostname agar query AAAA (IPv6) yang
// lambat/timeout (mis. resolver WSL2 atau domain SMTP IPv4-only) tidak menggagalkan dial.
// Bila host adalah literal IPv6 atau IPv4 gagal (mis. host IPv6-only), jatuh ke "tcp6".
func dialTCP(ctx context.Context, dialer *net.Dialer, address string) (net.Conn, error) {
	host, _, err := net.SplitHostPort(address)
	if err == nil {
		if ip := net.ParseIP(host); ip != nil && ip.To4() == nil {
			return dialer.DialContext(ctx, "tcp6", address)
		}
	}
	conn, err4 := dialer.DialContext(ctx, "tcp4", address)
	if err4 == nil || ctx.Err() != nil {
		return conn, err4
	}
	if errors.Is(err4, ErrHostNotAllowed) {
		return nil, err4
	}
	conn6, err6 := dialer.DialContext(ctx, "tcp6", address)
	if err6 == nil {
		return conn6, nil
	}
	return nil, err4
}

func dialSMTP(ctx context.Context, cfg SMTPConfig, address string) (*smtp.Client, error) {
	dialer := &net.Dialer{Timeout: 10 * time.Second, Control: cfg.DialControl}
	conn, err := dialTCP(ctx, dialer, address)
	if err != nil {
		return nil, fmt.Errorf("smtp dial: %w", err)
	}

	deadline, ok := ctx.Deadline()
	if !ok {
		deadline = time.Now().Add(smtpDefaultIOTimeout)
	}
	// The deadline covers every later read/write on this connection (greeting,
	// STARTTLS, AUTH, DATA), which net.Dialer.Timeout alone does not.
	if err := conn.SetDeadline(deadline); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("smtp set deadline: %w", err)
	}

	if cfg.Secure {
		tlsConn := tls.Client(conn, &tls.Config{
			ServerName: cfg.Host,
			MinVersion: tls.VersionTLS12,
		})
		if err := tlsConn.HandshakeContext(ctx); err != nil {
			_ = conn.Close()
			return nil, fmt.Errorf("smtp tls dial: %w", err)
		}
		client, err := smtp.NewClient(tlsConn, cfg.Host)
		if err != nil {
			_ = conn.Close()
			return nil, fmt.Errorf("smtp client: %w", err)
		}
		return client, nil
	}

	client, err := smtp.NewClient(conn, cfg.Host)
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("smtp client: %w", err)
	}

	if cfg.TLS {
		if ok, _ := client.Extension("STARTTLS"); ok {
			if err := client.StartTLS(&tls.Config{
				ServerName: cfg.Host,
				MinVersion: tls.VersionTLS12,
			}); err != nil {
				_ = client.Close()
				return nil, fmt.Errorf("smtp starttls: %w", err)
			}
		} else if cfg.RequireTLS {
			_ = client.Close()
			return nil, errors.New("smtp server does not support STARTTLS")
		}
	}

	return client, nil
}

// composeMessage builds the raw message. Without html it is the legacy
// text/plain message, byte for byte. With html it is multipart/alternative;
// if the addresses cannot be parsed for that path it falls back to the plain
// message, because a broken HTML layout must never block delivery. With
// attachments there is no fallback: an unparsable address is an error, so the
// recipient never gets a message that silently lacks its attachment.
func composeMessage(headerFrom, headerReplyTo, to, subject, text, html string, attachments []Attachment) ([]byte, error) {
	plain := func() ([]byte, error) {
		return buildMessageWithReplyTo(headerFrom, headerReplyTo, to, subject, text), nil
	}
	if html == "" && len(attachments) == 0 {
		return plain()
	}
	hasAttachments := len(attachments) > 0
	invalid := func(field string) ([]byte, error) {
		if hasAttachments {
			return nil, fmt.Errorf("mail: alamat %s tidak valid untuk lampiran", field)
		}
		return plainFallback(plain, field)
	}

	from, err := netmail.ParseAddress(headerFrom)
	if err != nil {
		return invalid("from")
	}
	recipient, err := netmail.ParseAddress(to)
	if err != nil {
		return invalid("to")
	}
	var replyTo *netmail.Address
	if headerReplyTo != "" {
		replyTo, err = netmail.ParseAddress(headerReplyTo)
		if err != nil {
			return invalid("reply_to")
		}
	}

	domain := ""
	if at := strings.LastIndex(from.Address, "@"); at >= 0 {
		domain = from.Address[at+1:]
	}
	messageID, err := NewMessageID(domain)
	if err != nil {
		return nil, err
	}
	return BuildMIME(MIMEMessage{
		From:        *from,
		ReplyTo:     replyTo,
		To:          []netmail.Address{*recipient},
		Subject:     subject,
		TextBody:    text,
		HTMLBody:    html,
		Attachments: attachments,
		MessageID:   messageID,
		Date:        time.Now().UTC(),
	})
}

// plainFallback logs why the HTML part was dropped. Only the field name is
// logged, never the address itself.
func plainFallback(plain func() ([]byte, error), field string) ([]byte, error) {
	slog.Warn("mail: alamat tidak bisa di-parse untuk MIME, kirim teks", "field", field)
	return plain()
}

func buildMessage(from, to, subject, body string) []byte {
	return buildMessageWithReplyTo(from, "", to, subject, body)
}

// buildMessageWithReplyTo adds a Reply-To header only when replyTo is
// non-empty. Header values never contain CR/LF.
func buildMessageWithReplyTo(from, replyTo, to, subject, body string) []byte {
	headers := []string{"From: " + stripNewlines(from)}
	if replyTo != "" {
		headers = append(headers, "Reply-To: "+stripNewlines(replyTo))
	}
	headers = append(headers,
		"To: "+stripNewlines(to),
		"Subject: "+mime.QEncoding.Encode("UTF-8", stripNewlines(subject)),
		"MIME-Version: 1.0",
		"Content-Type: text/plain; charset=UTF-8",
		"Content-Transfer-Encoding: 8bit",
	)
	return []byte(strings.Join(headers, "\r\n") + "\r\n\r\n" + body)
}

func resolveSender(cfg SMTPConfig) (envelopeFrom string, headerFrom string) {
	from := strings.TrimSpace(cfg.From)
	user := strings.TrimSpace(cfg.User)

	if isEmailAddress(from) {
		return from, (&netmail.Address{Address: from}).String()
	}
	if from != "" && isEmailAddress(user) {
		return user, (&netmail.Address{Name: from, Address: user}).String()
	}
	if user != "" {
		return user, (&netmail.Address{Address: user}).String()
	}
	return "", ""
}

func isEmailAddress(value string) bool {
	address, err := netmail.ParseAddress(value)
	return err == nil && strings.EqualFold(address.Address, value)
}

type NoopMailer struct {
	Provider string
}

func NewNoopMailer() NoopMailer {
	return NoopMailer{Provider: "noop"}
}

func (m NoopMailer) Send(_ context.Context, message Message) (Result, error) {
	provider := m.Provider
	if provider == "" {
		provider = "noop"
	}

	return Result{
		Provider:  provider,
		MessageID: "noop",
		Raw: map[string]any{
			"to":      message.To,
			"subject": message.Subject,
			"noop":    true,
		},
		SentAt: time.Now().UTC(),
	}, nil
}
