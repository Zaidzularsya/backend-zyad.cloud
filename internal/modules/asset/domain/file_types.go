package domain

import (
	"path"
	"sort"
	"strings"
)

// Category mengelompokkan file untuk filter di UI Storage > Files.
type Category string

const (
	CategoryDocument Category = "document"
	CategoryImage    Category = "image"
	CategoryVideo    Category = "video"
	CategoryAudio    Category = "audio"
	CategoryArchive  Category = "archive"
)

func (c Category) IsValid() bool {
	switch c {
	case CategoryDocument, CategoryImage, CategoryVideo, CategoryAudio, CategoryArchive:
		return true
	default:
		return false
	}
}

// fileTypes adalah satu-satunya sumber ekstensi -> MIME. MIME dokumen
// disamakan dengan mailbox/service/attachment_types.go; MIME dari browser
// diabaikan karena berbeda antar OS.
var fileTypes = map[string]string{
	".pdf":  "application/pdf",
	".doc":  "application/msword",
	".docx": "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
	".xls":  "application/vnd.ms-excel",
	".xlsx": "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
	".ppt":  "application/vnd.ms-powerpoint",
	".pptx": "application/vnd.openxmlformats-officedocument.presentationml.presentation",
	".csv":  "text/csv",
	".txt":  "text/plain",
	".jpg":  "image/jpeg",
	".jpeg": "image/jpeg",
	".png":  "image/png",
	".webp": "image/webp",
	".gif":  "image/gif",
	".mp4":  "video/mp4",
	".mp3":  "audio/mpeg",
	".zip":  "application/zip",
}

// MimeForFilename mengembalikan MIME dari ekstensi (case-insensitive).
// false bila ekstensi tidak dikenal atau tidak ada.
func MimeForFilename(filename string) (string, bool) {
	mimeType, ok := fileTypes[strings.ToLower(path.Ext(filename))]
	return mimeType, ok
}

// CategoryForMime: MIME yang tidak dikenal dianggap dokumen.
func CategoryForMime(mime string) Category {
	switch {
	case strings.HasPrefix(mime, "image/"):
		return CategoryImage
	case strings.HasPrefix(mime, "video/"):
		return CategoryVideo
	case strings.HasPrefix(mime, "audio/"):
		return CategoryAudio
	case mime == "application/zip":
		return CategoryArchive
	default:
		return CategoryDocument
	}
}

// MimeTypesForCategory mengembalikan MIME unik (terurut) milik kategori.
func MimeTypesForCategory(c Category) []string {
	seen := map[string]bool{}
	var out []string
	for _, mimeType := range fileTypes {
		if seen[mimeType] || CategoryForMime(mimeType) != c {
			continue
		}
		seen[mimeType] = true
		out = append(out, mimeType)
	}
	sort.Strings(out)
	return out
}

// Origin menunjukkan dari fitur mana sebuah file berasal.
type Origin string

const (
	OriginManual     Origin = "manual"
	OriginCRMLead    Origin = "crm_lead"
	OriginCRMContact Origin = "crm_contact"
	OriginMail       Origin = "mail"
	OriginQuotation  Origin = "quotation"
	OriginInvoice    Origin = "invoice"
)

// OriginFromLabel menurunkan asal file dari label asset_objects.
func OriginFromLabel(label string) Origin {
	switch {
	case strings.HasPrefix(label, "crm_lead:"):
		return OriginCRMLead
	case strings.HasPrefix(label, "crm_contact:"):
		return OriginCRMContact
	case strings.HasPrefix(label, "mail_message:"):
		return OriginMail
	case label == "quotation":
		return OriginQuotation
	case label == "invoice":
		return OriginInvoice
	default:
		return OriginManual
	}
}
