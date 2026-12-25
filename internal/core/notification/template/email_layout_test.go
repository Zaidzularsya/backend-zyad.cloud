package template

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

var interTagSpace = regexp.MustCompile(`>\s+<`)

func testBrand() EmailBrand {
	return EmailBrand{
		AppName:     "Zyad Cloud",
		CompanyName: "PT Zyad Technovation Indonesia",
		LogoURL:     "https://app.example.test/branding/zyad-logo-email.png",
		PrivacyURL:  "https://app.example.test/legal/privacy",
	}
}

func TestBodyToHTMLParagraphsAndBreaks(t *testing.T) {
	got := string(BodyToHTML("A\n\nB\nC"))
	got = interTagSpace.ReplaceAllString(strings.TrimSpace(got), "><")
	if got != "<p style=\"margin:0 0 16px 0;\">A</p><p style=\"margin:0 0 16px 0;\">B<br>C</p>" {
		t.Fatalf("BodyToHTML() = %q", got)
	}
}

func TestBodyToHTMLEscapes(t *testing.T) {
	got := string(BodyToHTML(`Halo <script>alert(1)</script> & "x"`))
	if !strings.Contains(got, "&lt;script&gt;") || !strings.Contains(got, "&amp;") {
		t.Fatalf("BodyToHTML() = %q, want escaped output", got)
	}
	if strings.Contains(got, "<script>") {
		t.Fatalf("BodyToHTML() = %q, must not contain raw <script>", got)
	}
}

func TestBodyToHTMLLinksTrimPunctuation(t *testing.T) {
	for _, suffix := range []string{".", ",", ")", "!", "?", ";", ":"} {
		got := string(BodyToHTML("Buka https://app.example.test/a?b=1&c=2" + suffix + " Lalu"))
		if !strings.Contains(got, `href="https://app.example.test/a?b=1&amp;c=2"`) {
			t.Fatalf("suffix %q: href missing in %q", suffix, got)
		}
		if !strings.Contains(got, "</a>"+suffix) {
			t.Fatalf("suffix %q: punctuation must be outside </a> in %q", suffix, got)
		}
	}
}

func TestBodyToHTMLIgnoresNonHTTP(t *testing.T) {
	for _, in := range []string{"javascript:alert(1)", "ftp://x"} {
		if got := string(BodyToHTML(in)); strings.Contains(got, "<a") {
			t.Fatalf("BodyToHTML(%q) = %q, must not link", in, got)
		}
	}
}

func TestActionLabel(t *testing.T) {
	cases := map[string]string{
		"verification_url": "Verifikasi email",
		"reset_url":        "Atur ulang password",
		"invitation_url":   "Terima undangan",
		"claim_url":        "Terima undangan",
		"invoice_url":      "Lihat invoice",
		"dashboard_url":    "Buka Zyad Cloud",
		"review_url":       "Tinjau sekarang",
		"deal_url":         "Buka tautan",
	}
	for key, want := range cases {
		if got := ActionLabel(key); got != want {
			t.Errorf("ActionLabel(%q) = %q, want %q", key, got, want)
		}
	}
}

func TestEmailLayoutRender(t *testing.T) {
	layout, err := NewEmailLayout(testBrand())
	if err != nil {
		t.Fatalf("NewEmailLayout() error = %v", err)
	}
	out, err := layout.Render(EmailContent{
		Subject: "Verifikasi <email> Anda",
		Body:    "Halo,\n\nKlik tombol di bawah.",
		Action:  &EmailAction{URL: "https://app.example.test/x", Label: "Verifikasi email"},
		ReplyTo: "support@example.test",
	})
	if err != nil {
		t.Fatalf("Render() error = %v", err)
	}
	for _, want := range []string{
		`src="https://app.example.test/branding/zyad-logo-email.png"`,
		`alt="Zyad Cloud"`,
		`href="https://app.example.test/x"`,
		"Verifikasi email",
		"PT Zyad Technovation Indonesia",
		"support@example.test",
		`href="https://app.example.test/legal/privacy"`,
		"<title>Verifikasi &lt;email&gt; Anda</title>",
		`data-role="action"`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q", want)
		}
	}
	if !strings.Contains(out, "<img") {
		t.Error("output missing <img")
	}
	if strings.Contains(out, "—") {
		t.Error("output contains em dash")
	}
}

func TestEmailLayoutFooterYearUsesInjectedClock(t *testing.T) {
	layout, err := NewEmailLayout(testBrand())
	if err != nil {
		t.Fatal(err)
	}
	layout.now = func() time.Time { return time.Date(2031, 1, 2, 0, 0, 0, 0, time.UTC) }
	out, err := layout.Render(EmailContent{Subject: "S", Body: "B"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "© 2031 PT Zyad Technovation Indonesia") {
		t.Fatalf("footer year not rendered from injected clock")
	}
}

func TestEmailLayoutRenderWithoutActionOrReplyTo(t *testing.T) {
	layout, err := NewEmailLayout(testBrand())
	if err != nil {
		t.Fatal(err)
	}
	out, err := layout.Render(EmailContent{Subject: "S", Body: "B"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, `data-role="action"`) {
		t.Error("unexpected action element")
	}
	if strings.Contains(out, "Balas email ini") {
		t.Error("unexpected reply-to line")
	}
}

func TestEmailLayoutRejectsNonHTTPAction(t *testing.T) {
	layout, err := NewEmailLayout(testBrand())
	if err != nil {
		t.Fatal(err)
	}
	out, err := layout.Render(EmailContent{
		Subject: "S", Body: "B",
		Action: &EmailAction{URL: "javascript:x", Label: "Klik"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, `data-role="action"`) || strings.Contains(out, "javascript:") {
		t.Fatalf("non-http action must not render: %s", out)
	}
}

func TestEmailLayoutRenderWithoutURLs(t *testing.T) {
	layout, err := NewEmailLayout(EmailBrand{AppName: "Zyad Cloud", CompanyName: "PT Zyad Technovation Indonesia"})
	if err != nil {
		t.Fatal(err)
	}
	out, err := layout.Render(EmailContent{Subject: "S", Body: "B"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "<img") {
		t.Error("unexpected <img")
	}
	if strings.Contains(out, "Kebijakan Privasi") {
		t.Error("unexpected privacy link")
	}
	if !strings.Contains(out, "Zyad Cloud") {
		t.Error("AppName must still be shown as text")
	}
}

// TestWriteEmailLayoutSample writes sample HTML for manual QA. It only runs
// when EMAIL_LAYOUT_SAMPLE_OUT names an output directory.
func TestWriteEmailLayoutSample(t *testing.T) {
	dir := os.Getenv("EMAIL_LAYOUT_SAMPLE_OUT")
	if dir == "" {
		t.Skip("EMAIL_LAYOUT_SAMPLE_OUT not set")
	}
	layout, err := NewEmailLayout(testBrand())
	if err != nil {
		t.Fatal(err)
	}
	body := "Halo Admin,\n\nKami menerima permintaan untuk mengatur ulang password akun Anda.\nJika bukan Anda, abaikan email ini. Tautan: https://app.example.test/reset?token=abc."
	samples := map[string]EmailContent{
		"with-action.html": {
			Subject: "Atur ulang password Zyad Cloud",
			Body:    body,
			Action:  &EmailAction{URL: "https://app.example.test/reset?token=abc", Label: "Atur ulang password"},
			ReplyTo: "support@example.test",
		},
		"without-action.html": {
			Subject: "Password Anda sudah diubah",
			Body:    "Halo Admin,\n\nPassword akun Anda berhasil diubah pada 2026-06-12 10:00 WIB.",
		},
	}
	for name, content := range samples {
		out, err := layout.Render(content)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(out), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}
