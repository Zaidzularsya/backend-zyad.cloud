package domain

import "testing"

func TestMimeForFilename(t *testing.T) {
	docx := "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
	tests := []struct {
		name string
		want string
		ok   bool
	}{
		{"a.PDF", "application/pdf", true},
		{"lagu.mp3", "audio/mpeg", true},
		{"v.MP4", "video/mp4", true},
		{"x.docx", docx, true},
		{"foto.JPG", "image/jpeg", true},
		{"x.svg", "", false},
		{"x.html", "", false},
		{"x.exe", "", false},
		{"noext", "", false},
		{".pdf", "application/pdf", true},
	}
	for _, tt := range tests {
		got, ok := MimeForFilename(tt.name)
		if got != tt.want || ok != tt.ok {
			t.Errorf("MimeForFilename(%q) = (%q, %v), want (%q, %v)", tt.name, got, ok, tt.want, tt.ok)
		}
	}
}

func TestCategoryForMime(t *testing.T) {
	tests := map[string]Category{
		"application/pdf":       CategoryDocument,
		"text/csv":              CategoryDocument,
		"image/png":             CategoryImage,
		"image/jpeg":            CategoryImage,
		"video/mp4":             CategoryVideo,
		"audio/mpeg":            CategoryAudio,
		"application/zip":       CategoryArchive,
		"application/x-unknown": CategoryDocument,
		"":                      CategoryDocument,
	}
	for mime, want := range tests {
		if got := CategoryForMime(mime); got != want {
			t.Errorf("CategoryForMime(%q) = %q, want %q", mime, got, want)
		}
	}
}

func TestMimeTypesForCategory_NoOverlap(t *testing.T) {
	seen := map[string]Category{}
	for _, c := range []Category{CategoryDocument, CategoryImage, CategoryVideo, CategoryAudio, CategoryArchive} {
		if !c.IsValid() {
			t.Errorf("%q should be valid", c)
		}
		mimes := MimeTypesForCategory(c)
		if len(mimes) == 0 {
			t.Errorf("category %q has no mime types", c)
		}
		for _, m := range mimes {
			if prev, dup := seen[m]; dup {
				t.Errorf("mime %q in both %q and %q", m, prev, c)
			}
			seen[m] = c
			if CategoryForMime(m) != c {
				t.Errorf("CategoryForMime(%q) != %q", m, c)
			}
		}
	}
	if Category("bogus").IsValid() || MimeTypesForCategory(Category("bogus")) != nil {
		t.Error("unknown category must be invalid and have no mimes")
	}
}

func TestOriginFromLabel(t *testing.T) {
	tests := map[string]Origin{
		"crm_lead:123":    OriginCRMLead,
		"crm_contact:abc": OriginCRMContact,
		"mail_message:9":  OriginMail,
		"quotation":       OriginQuotation,
		"invoice":         OriginInvoice,
		"":                OriginManual,
		"foo":             OriginManual,
	}
	for label, want := range tests {
		if got := OriginFromLabel(label); got != want {
			t.Errorf("OriginFromLabel(%q) = %q, want %q", label, got, want)
		}
	}
}
