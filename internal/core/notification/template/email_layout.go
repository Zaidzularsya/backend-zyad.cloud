package template

import (
	_ "embed"
	htmltemplate "html/template"
	"regexp"
	"strings"
	"time"
)

//go:embed layout_email.html
var layoutEmailHTML string

// EmailAction is the primary call-to-action button of an email.
type EmailAction struct {
	URL   string
	Label string
}

// EmailBrand holds the brand values shown in the email chrome.
type EmailBrand struct {
	AppName     string
	CompanyName string
	LogoURL     string
	PrivacyURL  string
}

// EmailContent is the per-message content placed inside the layout.
type EmailContent struct {
	Subject string
	Body    string
	Action  *EmailAction // nil means no button
	ReplyTo string       // empty means no reply line in the footer
}

// EmailLayout renders EmailContent into a branded, Gmail-safe HTML document.
type EmailLayout struct {
	brand EmailBrand
	tmpl  *htmltemplate.Template
	now   func() time.Time
}

type layoutData struct {
	Brand      EmailBrand
	Subject    string
	BodyHTML   htmltemplate.HTML
	ActionURL  string
	ActionText string
	ReplyTo    string
	Year       int
	LogoURL    string
	PrivacyURL string
}

// NewEmailLayout parses the embedded template. It fails if the template is broken.
func NewEmailLayout(brand EmailBrand) (*EmailLayout, error) {
	tmpl, err := htmltemplate.New("layout_email").Parse(layoutEmailHTML)
	if err != nil {
		return nil, err
	}
	return &EmailLayout{brand: brand, tmpl: tmpl, now: time.Now}, nil
}

func (l *EmailLayout) Render(c EmailContent) (string, error) {
	data := layoutData{
		Brand:    l.brand,
		Subject:  c.Subject,
		BodyHTML: BodyToHTML(c.Body),
		ReplyTo:  strings.TrimSpace(c.ReplyTo),
		Year:     l.now().UTC().Year(),
	}
	if isHTTPURL(l.brand.LogoURL) {
		data.LogoURL = l.brand.LogoURL
	}
	if isHTTPURL(l.brand.PrivacyURL) {
		data.PrivacyURL = l.brand.PrivacyURL
	}
	if c.Action != nil && isHTTPURL(c.Action.URL) {
		data.ActionURL = c.Action.URL
		data.ActionText = c.Action.Label
	}

	var b strings.Builder
	if err := l.tmpl.Execute(&b, data); err != nil {
		return "", err
	}
	return b.String(), nil
}

var (
	bodyURLPattern     = regexp.MustCompile(`https?://[^\s<>"]+`)
	bodyParagraphSplit = regexp.MustCompile(`\n{2,}`)
)

const bodyLinkTrimChars = ".,;:!?)"

// BodyToHTML converts plain text to HTML: everything is escaped, blank lines
// split paragraphs, single newlines become <br>, and http(s) URLs become links.
func BodyToHTML(body string) htmltemplate.HTML {
	body = strings.ReplaceAll(body, "\r\n", "\n")
	body = strings.TrimSpace(body)
	if body == "" {
		return ""
	}

	var out strings.Builder
	for _, paragraph := range bodyParagraphSplit.Split(body, -1) {
		out.WriteString(`<p style="margin:0 0 16px 0;">`)
		for i, line := range strings.Split(paragraph, "\n") {
			if i > 0 {
				out.WriteString("<br>")
			}
			out.WriteString(linkifyEscaped(line))
		}
		out.WriteString("</p>")
	}
	return htmltemplate.HTML(out.String()) //nolint:gosec // every fragment is escaped above
}

// linkifyEscaped escapes text and wraps http(s) URLs in anchors. URLs are found
// in the raw text so escaping never leaks into the matched URL.
func linkifyEscaped(text string) string {
	var out strings.Builder
	last := 0
	for _, loc := range bodyURLPattern.FindAllStringIndex(text, -1) {
		raw := text[loc[0]:loc[1]]
		url := strings.TrimRight(raw, bodyLinkTrimChars)
		if url == "http://" || url == "https://" {
			continue
		}
		end := loc[0] + len(url)
		out.WriteString(htmltemplate.HTMLEscapeString(text[last:loc[0]]))
		out.WriteString(`<a href="` + htmltemplate.HTMLEscapeString(url) + `" style="color:#0058BE;">` + htmltemplate.HTMLEscapeString(url) + `</a>`)
		last = end
	}
	out.WriteString(htmltemplate.HTMLEscapeString(text[last:]))
	return out.String()
}

// ActionLabel maps a *_url variable key to the button label.
func ActionLabel(variableKey string) string {
	switch variableKey {
	case "verification_url":
		return "Verifikasi email"
	case "reset_url":
		return "Atur ulang password"
	case "invitation_url", "claim_url":
		return "Terima undangan"
	case "invoice_url":
		return "Lihat invoice"
	case "dashboard_url":
		return "Buka Zyad Cloud"
	case "review_url":
		return "Tinjau sekarang"
	default:
		return "Buka tautan"
	}
}

func isHTTPURL(s string) bool {
	return strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://")
}
