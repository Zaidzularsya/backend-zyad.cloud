package handler

import (
	"errors"
	"log/slog"
	"net/http"
	"regexp"

	"github.com/gin-gonic/gin"

	coreerrors "zyad.cloud/internal/core/errors"
	corehttp "zyad.cloud/internal/core/http"
	"zyad.cloud/internal/core/middleware"
	"zyad.cloud/internal/modules/social/domain"
)

// domainErrors maps social sentinel errors to their HTTP contract.
var domainErrors = []struct {
	err    error
	code   string
	msg    string
	status int
}{
	{domain.ErrClaimNotAvailable, "CLAIM_NOT_AVAILABLE", "Klaim pelanggan tidak tersedia.", http.StatusNotFound},
	{domain.ErrCustomerLinkExists, "CUSTOMER_LINK_EXISTS", "Kontak ini sudah tertaut ke akun.", http.StatusConflict},
	{domain.ErrCustomerLinkNotFound, "CUSTOMER_LINK_NOT_FOUND", "Tautan pelanggan tidak ditemukan.", http.StatusNotFound},
	{domain.ErrUserNotFound, "USER_NOT_FOUND", "Pengguna dengan email tersebut belum terdaftar. Kirim undangan klaim ke kontak ini.", http.StatusNotFound},
	{domain.ErrInviteInvalid, "CLAIM_INVITE_INVALID", "Undangan tidak valid atau sudah dipakai.", http.StatusNotFound},
	{domain.ErrInviteExpired, "CLAIM_INVITE_EXPIRED", "Undangan sudah kedaluwarsa.", http.StatusGone},
	{domain.ErrContactEmailMissing, "CONTACT_EMAIL_REQUIRED", "Kontak belum memiliki email.", http.StatusUnprocessableEntity},
	{domain.ErrEmailNotVerified, "EMAIL_NOT_VERIFIED", "Verifikasi email Anda terlebih dahulu.", http.StatusForbidden},
	// Feed (3b-1).
	{domain.ErrPostEmpty, "POST_EMPTY", "Tulis sesuatu atau tambahkan foto.", http.StatusUnprocessableEntity},
	{domain.ErrPostBodyTooLong, "POST_BODY_TOO_LONG", "Teks postingan maksimal 2000 karakter.", http.StatusUnprocessableEntity},
	{domain.ErrTooManyPhotos, "TOO_MANY_PHOTOS", "Maksimal 4 foto per postingan.", http.StatusUnprocessableEntity},
	{domain.ErrUnsupportedMediaType, "UNSUPPORTED_MEDIA_TYPE", "Format tidak didukung. Foto: JPEG, PNG, WebP. Video: MP4, MOV.", http.StatusUnprocessableEntity},
	{domain.ErrUploadPurposeInvalid, "UPLOAD_PURPOSE_INVALID", "Tujuan upload harus post atau dm.", http.StatusUnprocessableEntity},
	{domain.ErrVideoTooLarge, "VIDEO_TOO_LARGE", "Ukuran video maksimal 300 MB.", http.StatusUnprocessableEntity},
	{domain.ErrMediaMixNotAllowed, "MEDIA_MIX_NOT_ALLOWED", "Postingan berisi 1-4 foto atau 1 video, tidak bisa dicampur.", http.StatusUnprocessableEntity},
	{domain.ErrMediaTooLarge, "MEDIA_TOO_LARGE", "Ukuran foto maksimal 10 MB.", http.StatusUnprocessableEntity},
	{domain.ErrMediaInvalid, "MEDIA_INVALID", "Foto tidak valid atau sudah dipakai.", http.StatusUnprocessableEntity},
	{domain.ErrCursorInvalid, "CURSOR_INVALID", "Kursor halaman tidak valid.", http.StatusUnprocessableEntity},
	{domain.ErrFeedScopeUnsupported, "FEED_SCOPE_UNSUPPORTED", "Jenis feed belum tersedia.", http.StatusUnprocessableEntity},
	{domain.ErrRegionNotSet, "REGION_NOT_SET", "Atur kecamatan Anda di profil untuk melihat feed wilayah.", http.StatusConflict},
	{domain.ErrMediaQuotaExceeded, "MEDIA_QUOTA_EXCEEDED", "Kuota penyimpanan foto Anda sudah penuh.", http.StatusUnprocessableEntity},
	{domain.ErrMediaStorageFull, "MEDIA_STORAGE_FULL", "Penyimpanan foto sedang penuh. Coba lagi nanti.", http.StatusServiceUnavailable},
	{domain.ErrCommentInvalid, "COMMENT_INVALID", "Komentar harus 1 sampai 1000 karakter.", http.StatusUnprocessableEntity},
	{domain.ErrCommentParentInvalid, "COMMENT_PARENT_INVALID", "Komentar yang dibalas tidak valid.", http.StatusUnprocessableEntity},
	{domain.ErrCommentNotFound, "COMMENT_NOT_FOUND", "Komentar tidak ditemukan.", http.StatusNotFound},
	{domain.ErrEventInvalid, "EVENT_INVALID", "Event tidak valid.", http.StatusUnprocessableEntity},
	{domain.ErrPostNotFound, "POST_NOT_FOUND", "Postingan tidak ditemukan.", http.StatusNotFound},
	// Edits (phase B).
	{domain.ErrPostNotEditable, "POST_NOT_EDITABLE", "Postingan ini tidak bisa diedit.", http.StatusConflict},
	{domain.ErrEditWindowExpired, "EDIT_WINDOW_EXPIRED", "Batas waktu edit sudah lewat.", http.StatusConflict},
	{domain.ErrPlatformSettingInvalid, "SETTING_INVALID", "Batas waktu edit harus 0 (tanpa batas) sampai 525600 menit.", http.StatusUnprocessableEntity},
	// Relations (3b-2a). Distinct sentinel from ErrUserNotFound above.
	{domain.ErrSocialUserNotFound, "USER_NOT_FOUND", "Pengguna tidak ditemukan.", http.StatusNotFound},
	{domain.ErrCannotFollowSelf, "CANNOT_FOLLOW_SELF", "Anda tidak dapat mengikuti diri sendiri.", http.StatusUnprocessableEntity},
	{domain.ErrCannotTargetSelf, "CANNOT_TARGET_SELF", "Anda tidak dapat memblokir atau membisukan diri sendiri.", http.StatusUnprocessableEntity},
	// Pages (3b-2b).
	{domain.ErrPageNotAllowed, "PAGE_NOT_ALLOWED", "Organisasi ini tidak dapat mengaktifkan halaman sosial.", http.StatusConflict},
	{domain.ErrPageNotActive, "PAGE_NOT_ACTIVE", "Halaman sosial belum aktif.", http.StatusConflict},
	{domain.ErrPageNotFound, "PAGE_NOT_FOUND", "Halaman tidak ditemukan.", http.StatusNotFound},
	// Moderation (3c).
	{domain.ErrReportInvalid, "REPORT_INVALID", "Alasan atau catatan laporan tidak valid.", http.StatusUnprocessableEntity},
	{domain.ErrReportSelf, "REPORT_SELF", "Anda tidak dapat melaporkan diri sendiri atau konten Anda.", http.StatusUnprocessableEntity},
	{domain.ErrModerationInvalid, "MODERATION_INVALID", "Alasan wajib diisi (1-500 karakter) dan parameter harus valid.", http.StatusUnprocessableEntity},
	{domain.ErrModerationStateConflict, "MODERATION_STATE_CONFLICT", "Konten sudah berada pada status tersebut.", http.StatusConflict},
	{domain.ErrPostDeletedByAuthor, "POST_DELETED_BY_AUTHOR", "Postingan sudah dihapus penulisnya.", http.StatusConflict},
	{domain.ErrReportNotFound, "REPORT_NOT_FOUND", "Laporan tidak ditemukan.", http.StatusNotFound},
	{domain.ErrMediaNotFound, "MEDIA_NOT_FOUND", "Media tidak ditemukan.", http.StatusNotFound},
	{domain.ErrQuarantineNotReady, "QUARANTINE_NOT_READY", "Media postingan belum siap dihapus permanen (belum selesai dikarantina).", http.StatusConflict},
	{domain.ErrQuotaInvalid, "QUOTA_INVALID", "Kuota harus kosong (default) atau antara 0 dan 1 TiB.", http.StatusUnprocessableEntity},
	{domain.ErrSocialSuspended, "SOCIAL_SUSPENDED", "Akun Anda sedang dibatasi dari fitur sosial.", http.StatusForbidden},
}

var uuidPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// isUUID guards ids that reach `::uuid` casts: a malformed value would otherwise
// surface as a database error (500).
func isUUID(s string) bool { return uuidPattern.MatchString(s) }

func failSocial(c *gin.Context, op string, err error) {
	var appErr *coreerrors.AppError
	if errors.As(err, &appErr) {
		corehttp.Fail(c, appErr)
		return
	}
	for _, d := range domainErrors {
		if errors.Is(err, d.err) {
			corehttp.Fail(c, coreerrors.New(d.code, d.msg, d.status))
			return
		}
	}
	slog.ErrorContext(c.Request.Context(), "social request failed", "op", op, "error", err)
	corehttp.Fail(c, coreerrors.New("INTERNAL_ERROR", "internal server error", http.StatusInternalServerError))
}

func requireUser(c *gin.Context) (middleware.AuthenticatedUser, bool) {
	user, ok := middleware.AuthenticatedUserFromContext(c)
	if !ok || user.ID == "" {
		corehttp.Fail(c, coreerrors.New("UNAUTHORIZED", "authenticated user is required", http.StatusUnauthorized))
		return middleware.AuthenticatedUser{}, false
	}
	return user, true
}
