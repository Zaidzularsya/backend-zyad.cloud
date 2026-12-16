package mail

import (
	"bufio"
	"context"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"zyad.cloud/internal/config"
)

func TestNoopMailerSend(t *testing.T) {
	mailer := NewNoopMailer()

	result, err := mailer.Send(context.Background(), Message{
		To:      "admin@example.test",
		Subject: "Hello",
		Body:    "World",
	})
	if err != nil {
		t.Fatalf("Send() error = %v", err)
	}
	if result.Provider != "noop" {
		t.Fatalf("Provider = %q, want noop", result.Provider)
	}
	if result.MessageID == "" {
		t.Fatal("MessageID is empty")
	}
	if result.Raw["noop"] != true {
		t.Fatalf("Raw noop = %#v, want true", result.Raw["noop"])
	}
}

func TestNewMailerFromConfigReturnsNoopWhenHostEmpty(t *testing.T) {
	mailer := NewMailerFromConfig(config.MailConfig{})
	if _, ok := mailer.(NoopMailer); !ok {
		t.Fatalf("mailer = %T, want NoopMailer", mailer)
	}
}

func TestNewMailerFromConfigReturnsSMTPWhenHostConfigured(t *testing.T) {
	mailer := NewMailerFromConfig(config.MailConfig{
		Host: "smtp.example.test",
		Port: 587,
		From: "noreply@example.test",
	})
	if _, ok := mailer.(*SMTPMailer); !ok {
		t.Fatalf("mailer = %T, want *SMTPMailer", mailer)
	}
}

func TestBuildMessage(t *testing.T) {
	message := string(buildMessage(
		"noreply@example.test",
		"user@example.test",
		"Selamat datang",
		"Halo",
	))

	for _, want := range []string{
		"From: noreply@example.test",
		"To: user@example.test",
		"Subject: Selamat datang",
		"MIME-Version: 1.0",
		"Content-Type: text/plain; charset=UTF-8",
		"\r\n\r\nHalo",
	} {
		if !strings.Contains(message, want) {
			t.Fatalf("message does not contain %q:\n%s", want, message)
		}
	}
}

func TestResolveSenderUsesMailFromAsDisplayName(t *testing.T) {
	envelopeFrom, headerFrom := resolveSender(SMTPConfig{
		User: "sender@example.test",
		From: "Zyad Cloud",
	})

	if envelopeFrom != "sender@example.test" {
		t.Fatalf("envelopeFrom = %q, want sender@example.test", envelopeFrom)
	}
	if headerFrom != `"Zyad Cloud" <sender@example.test>` {
		t.Fatalf("headerFrom = %q, want display name with sender address", headerFrom)
	}
}

func TestResolveSenderUsesMailFromAddressWhenEmail(t *testing.T) {
	envelopeFrom, headerFrom := resolveSender(SMTPConfig{
		User: "sender@example.test",
		From: "noreply@example.test",
	})

	if envelopeFrom != "noreply@example.test" {
		t.Fatalf("envelopeFrom = %q, want noreply@example.test", envelopeFrom)
	}
	if headerFrom != "<noreply@example.test>" {
		t.Fatalf("headerFrom = %q, want encoded noreply address", headerFrom)
	}
}

func TestBuildMessageWithoutOverridesIsUnchanged(t *testing.T) {
	got := string(buildMessage("noreply@example.test", "user@example.test", "Halo", "Isi"))
	want := "From: noreply@example.test\r\nTo: user@example.test\r\nSubject: Halo\r\n" +
		"MIME-Version: 1.0\r\nContent-Type: text/plain; charset=UTF-8\r\n" +
		"Content-Transfer-Encoding: 8bit\r\n\r\nIsi"
	if got != want {
		t.Fatalf("message changed:\n%q\nwant\n%q", got, want)
	}
	if strings.Contains(got, "Reply-To") {
		t.Fatal("unexpected Reply-To header")
	}
}

func TestBuildMessageWritesReplyTo(t *testing.T) {
	got := string(buildMessageWithReplyTo("noreply@example.test", `"Dukungan" <support@example.test>`, "user@example.test", "Halo", "Isi"))
	if !strings.Contains(got, "\r\nReply-To: \"Dukungan\" <support@example.test>\r\n") {
		t.Fatalf("missing Reply-To:\n%s", got)
	}
}

func TestBuildMessageStripsHeaderInjection(t *testing.T) {
	got := string(buildMessageWithReplyTo(
		"a@example.test\r\nBcc: x@example.test",
		"r@example.test\r\nBcc: y@example.test",
		"u@example.test",
		"Judul\r\nBcc: z@example.test",
		"Isi",
	))
	head := strings.SplitN(got, "\r\n\r\n", 2)[0]
	for _, line := range strings.Split(head, "\r\n") {
		if strings.HasPrefix(line, "Bcc:") {
			t.Fatalf("header injection: %q", head)
		}
	}
}

func TestSendRejectsInjectedFrom(t *testing.T) {
	m := NewSMTPMailer(SMTPConfig{Host: "127.0.0.1", Port: 1, From: "x@example.test"})
	_, err := m.Send(context.Background(), Message{
		To: "u@example.test", From: "a@example.test\r\nBcc: b@example.test", Body: "x",
	})
	if err == nil || !strings.Contains(err.Error(), "invalid from") {
		t.Fatalf("err = %v, want invalid from", err)
	}
}

type fakeSMTP struct {
	addr     string
	mailFrom string
	data     string
	done     chan struct{}
}

func startFakeSMTP(t *testing.T) *fakeSMTP {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeSMTP{addr: ln.Addr().String(), done: make(chan struct{})}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		defer close(f.done)
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		r := bufio.NewReader(conn)
		w := func(s string) { _, _ = conn.Write([]byte(s + "\r\n")) }
		w("220 fake ready")
		inData := false
		var data strings.Builder
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			line = strings.TrimRight(line, "\r\n")
			if inData {
				if line == "." {
					inData = false
					f.data = data.String()
					w("250 ok")
					continue
				}
				data.WriteString(line + "\r\n")
				continue
			}
			up := strings.ToUpper(line)
			switch {
			case strings.HasPrefix(up, "EHLO"), strings.HasPrefix(up, "HELO"):
				w("250 fake")
			case strings.HasPrefix(up, "MAIL FROM:"):
				f.mailFrom = line
				w("250 ok")
			case strings.HasPrefix(up, "RCPT TO:"):
				w("250 ok")
			case up == "DATA":
				inData = true
				w("354 go")
			case up == "QUIT":
				w("221 bye")
				return
			default:
				w("250 ok")
			}
		}
	}()
	return f
}

func sendVia(t *testing.T, msg Message) *fakeSMTP {
	t.Helper()
	f := startFakeSMTP(t)
	host, portStr, _ := net.SplitHostPort(f.addr)
	port, _ := strconv.Atoi(portStr)
	m := NewSMTPMailer(SMTPConfig{Host: host, Port: port, From: "noreply@example.test"})
	if _, err := m.Send(context.Background(), msg); err != nil {
		t.Fatalf("Send() error = %v", err)
	}
	<-f.done
	return f
}

func TestSendUsesMessageFromAsEnvelopeAndHeader(t *testing.T) {
	f := sendVia(t, Message{
		To: "u@example.test", Subject: "Halo", Body: "Isi",
		From: "from@example.test", FromName: "Nama",
		ReplyTo: "support@example.test", ReplyToName: "Dukungan",
	})
	if !strings.Contains(f.mailFrom, "<from@example.test>") {
		t.Fatalf("MAIL FROM = %q", f.mailFrom)
	}
	if !strings.Contains(f.data, "From: \"Nama\" <from@example.test>\r\n") {
		t.Fatalf("data:\n%s", f.data)
	}
	if !strings.Contains(f.data, "Reply-To: \"Dukungan\" <support@example.test>\r\n") {
		t.Fatalf("data:\n%s", f.data)
	}
}

func TestSendWithoutFromUsesConfigSender(t *testing.T) {
	f := sendVia(t, Message{To: "u@example.test", Subject: "Halo", Body: "Isi"})
	if !strings.Contains(f.mailFrom, "<noreply@example.test>") {
		t.Fatalf("MAIL FROM = %q", f.mailFrom)
	}
	if !strings.Contains(f.data, "From: <noreply@example.test>\r\n") || strings.Contains(f.data, "Reply-To") {
		t.Fatalf("data:\n%s", f.data)
	}
}

func TestSendTimesOutWhenServerNeverGreets(t *testing.T) {
	for _, secure := range []bool{false, true} {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		done := make(chan struct{})
		go func() {
			for {
				c, err := ln.Accept()
				if err != nil {
					return
				}
				go func() { <-done; _ = c.Close() }()
			}
		}()
		port := ln.Addr().(*net.TCPAddr).Port
		m := NewSMTPMailer(SMTPConfig{Host: "127.0.0.1", Port: port, From: "a@example.test", Secure: secure})
		ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
		start := time.Now()
		_, err = m.Send(ctx, Message{To: "b@example.test", Subject: "s", Body: "b"})
		cancel()
		close(done)
		_ = ln.Close()
		if err == nil {
			t.Fatalf("secure=%v: expected error", secure)
		}
		if el := time.Since(start); el > 3*time.Second {
			t.Fatalf("secure=%v: took %v", secure, el)
		}
	}
}
