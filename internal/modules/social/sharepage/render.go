// Package sharepage renders the lightweight public share pages (/p /u /t /r
// and the 404) as server-side HTML. No JavaScript is emitted; all user text goes
// through html/template auto-escaping.
package sharepage

import (
	"bytes"
	"embed"
	"fmt"
	"html/template"
	"io"
)

//go:embed templates/*.tmpl
var templateFS embed.FS

//go:embed assets/og-default.png
var DefaultOGImage []byte

// Renderer holds the parsed templates. It is safe for concurrent use.
type Renderer struct {
	post, profile, tenant, referral, notFound *template.Template
}

func parse(page string) (*template.Template, error) {
	return template.ParseFS(templateFS, "templates/layout.tmpl", "templates/cards.tmpl", "templates/"+page+".tmpl")
}

// New parses the embedded templates once.
func New() (*Renderer, error) {
	r := &Renderer{}
	for page, dst := range map[string]**template.Template{
		"post": &r.post, "profile": &r.profile, "tenant": &r.tenant,
		"referral": &r.referral, "notfound": &r.notFound,
	} {
		t, err := parse(page)
		if err != nil {
			return nil, fmt.Errorf("sharepage: parse %s: %w", page, err)
		}
		*dst = t
	}
	return r, nil
}

// Render writes the page matching the dynamic type of page. It renders into a
// buffer first so a template error never leaves a half-written response.
func (r *Renderer) Render(w io.Writer, page any) error {
	var t *template.Template
	switch page.(type) {
	case PostPage, *PostPage:
		t = r.post
	case ProfilePage, *ProfilePage:
		t = r.profile
	case TenantPage, *TenantPage:
		t = r.tenant
	case ReferralPage, *ReferralPage:
		t = r.referral
	case NotFoundPage, *NotFoundPage:
		t = r.notFound
	default:
		return fmt.Errorf("sharepage: unsupported page type %T", page)
	}
	var buf bytes.Buffer
	if err := t.ExecuteTemplate(&buf, "layout", page); err != nil {
		return err
	}
	_, err := w.Write(buf.Bytes())
	return err
}
