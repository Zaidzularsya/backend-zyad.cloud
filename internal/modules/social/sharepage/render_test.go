package sharepage

import (
	"bytes"
	"strings"
	"testing"
)

func mustRender(t *testing.T, page any) string {
	t.Helper()
	r, err := New()
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := r.Render(&buf, page); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

func basePost() PostPage {
	return PostPage{
		Meta: Meta{Title: "Budi di Zyad", Description: "deskripsi", CanonicalURL: "https://example.test/p/1", ImageURL: "https://example.test/p/1/og-image", OGType: "article"},
		CTA:  CTA{RegisterURL: "https://example.test/auth/register?intent=social&redirect=/selamat-datang", LoginURL: "https://example.test/auth/login"},
		Post: PostBlock{AuthorName: "Budi", AuthorUsername: "budi", AuthorURL: "https://example.test/u/budi", Body: "<script>alert(1)</script>\nbaris2", LikeCount: 3, CommentCount: 1, PublishedAt: "2 Des 2026 14.05",
			Photos: []Photo{{URL: "https://cdn.example.test/a.jpg", Width: 1080, Height: 720}}},
	}
}

func TestRenderEscapesBody(t *testing.T) {
	out := mustRender(t, basePost())
	if !strings.Contains(out, "&lt;script&gt;") {
		t.Error("body not escaped")
	}
	if strings.Contains(out, "<script") {
		t.Error("output must not contain <script")
	}
	if !strings.Contains(out, "white-space:pre-line") && !strings.Contains(out, "white-space: pre-line") {
		t.Error("missing pre-line")
	}
}

func TestRenderMeta(t *testing.T) {
	out := mustRender(t, basePost())
	for _, want := range []string{
		`<html lang="id">`,
		`property="og:title"`, `property="og:description"`,
		`property="og:url" content="https://example.test/p/1"`,
		`property="og:image"`, `property="og:type" content="article"`,
		`property="og:site_name" content="Zyad"`,
		`name="twitter:card" content="summary_large_image"`,
		`rel="canonical" href="https://example.test/p/1"`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %s", want)
		}
	}
}

func TestRenderNoIndex(t *testing.T) {
	p := basePost()
	if strings.Contains(mustRender(t, p), `name="robots"`) {
		t.Error("robots must be absent")
	}
	p.Meta.NoIndex = true
	if !strings.Contains(mustRender(t, p), `name="robots" content="noindex"`) {
		t.Error("robots noindex missing")
	}
}

func TestRenderDownloadLinks(t *testing.T) {
	p := basePost()
	out := mustRender(t, p)
	if strings.Contains(out, "Unduh") {
		t.Error("no download links expected")
	}
	p.CTA.AndroidURL = "https://play.example.test/app"
	p.CTA.IOSURL = "https://apps.example.test/app"
	out = mustRender(t, p)
	for _, u := range []string{`href="https://play.example.test/app"`, `href="https://apps.example.test/app"`} {
		if !strings.Contains(out, u) {
			t.Errorf("missing %s", u)
		}
	}
}

func TestRenderCardURLEscaped(t *testing.T) {
	p := basePost()
	p.Trending = []Card{{URL: "https://example.test/p/2?ref=A&utm_source=wa", ThumbURL: "https://cdn.example.test/t.jpg", AuthorName: "Sari", Excerpt: "isi"}}
	out := mustRender(t, p)
	if !strings.Contains(out, `href="https://example.test/p/2?ref=A&amp;utm_source=wa"`) {
		t.Error("card url not escaped")
	}
	if !strings.Contains(out, `loading="lazy"`) || !strings.Contains(out, "Lagi ramai") || !strings.Contains(out, "Lihat lebih banyak di Zyad") {
		t.Error("trending section incomplete")
	}
}

func TestRenderOtherPages(t *testing.T) {
	cta := CTA{RegisterURL: "https://example.test/r", LoginURL: "https://example.test/l"}
	meta := Meta{Title: "t", CanonicalURL: "https://example.test/x", OGType: "website"}
	pages := map[string]struct {
		page any
		want string
	}{
		"profile":  {ProfilePage{Meta: meta, CTA: cta, Name: "Budi", Username: "budi", Bio: "<b>bio</b>", FollowerCount: 2, PostCount: 1}, "&lt;b&gt;bio&lt;/b&gt;"},
		"tenant":   {TenantPage{Meta: meta, CTA: cta, Name: "Toko", Areas: []string{"Kec. A"}, LandingURL: "https://t.example.test"}, "Kec. A"},
		"referral": {ReferralPage{Meta: meta, CTA: cta}, "Diajak bergabung ke Zyad"},
		"notfound": {NotFoundPage{Meta: Meta{Title: "x", NoIndex: true}, CTA: cta}, "Konten ini tidak tersedia"},
	}
	for name, c := range pages {
		out := mustRender(t, c.page)
		if !strings.Contains(out, c.want) {
			t.Errorf("%s: missing %q", name, c.want)
		}
		if strings.Contains(out, "<script") {
			t.Errorf("%s: contains <script", name)
		}
		if !strings.Contains(out, "Daftar gratis") {
			t.Errorf("%s: missing register CTA", name)
		}
	}
}

func TestRenderUnknownType(t *testing.T) {
	r, _ := New()
	if err := r.Render(&bytes.Buffer{}, 42); err == nil {
		t.Error("expected error")
	}
}

func TestDefaultOGImage(t *testing.T) {
	if len(DefaultOGImage) == 0 || len(DefaultOGImage) > 60*1024 {
		t.Fatalf("size %d", len(DefaultOGImage))
	}
}

func TestRenderOnlyFirstPhotoIsEager(t *testing.T) {
	p := basePost()
	p.Post.Photos = []Photo{
		{URL: "https://cdn.example.test/a.jpg", Width: 1080, Height: 720},
		{URL: "https://cdn.example.test/b.jpg", Width: 1080, Height: 720},
		{URL: "https://cdn.example.test/c.jpg", Width: 1080, Height: 720},
	}
	out := mustRender(t, p)
	first := strings.Index(out, "https://cdn.example.test/a.jpg")
	second := strings.Index(out, "https://cdn.example.test/b.jpg")
	if first < 0 || second < 0 {
		t.Fatal("photos missing")
	}
	firstTag := out[first:second]
	if strings.Contains(firstTag[:strings.Index(firstTag, ">")], "loading=") {
		t.Errorf("first photo must be eager: %s", firstTag)
	}
	if got := strings.Count(out[second:], `loading="lazy"`); got != 2 {
		t.Errorf("lazy photos after the first = %d, want 2", got)
	}
}

func TestRenderLogoLinksToHome(t *testing.T) {
	p := basePost()
	p.CTA.HomeURL = "https://example.test"
	out := mustRender(t, p)
	if !strings.Contains(out, `<a class="logo" href="https://example.test"`) {
		t.Errorf("logo must link to HomeURL")
	}
}
