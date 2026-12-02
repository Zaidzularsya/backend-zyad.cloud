package storage

import (
	"crypto/md5" //nolint:gosec // dipaksa oleh nginx secure_link (md5), bukan untuk keamanan kriptografis lain.
	"encoding/base64"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// MediaURLSigner membuat URL sajian media yang ditandatangani. Key kosong/tidak aman → string kosong.
type MediaURLSigner interface {
	SignURL(key string, now time.Time) string
}

const secureLinkTTL = 2 * time.Hour

// SecureLinkSigner menghasilkan URL kompatibel nginx secure_link:
// s = base64url_nopad(md5("<e><uri> <secret>")). Expiry dibulatkan ke jam penuh + 2 jam
// supaya URL stabil per jam (cache-friendly) dan selalu berlaku >= 1 jam.
type SecureLinkSigner struct {
	baseURL string
	uriBase string // path dari baseURL, tanpa slash akhir
	secret  string
}

func NewSecureLinkSigner(baseURL, secret string) *SecureLinkSigner {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	uriBase := ""
	if u, err := url.Parse(baseURL); err == nil {
		uriBase = strings.TrimRight(u.Path, "/")
	}
	return &SecureLinkSigner{baseURL: baseURL, uriBase: uriBase, secret: secret}
}

func (s *SecureLinkSigner) SignURL(key string, now time.Time) string {
	if !validMediaKey(key) {
		return ""
	}
	expiry := now.Truncate(time.Hour).Add(secureLinkTTL).Unix()
	uri := s.uriBase + "/" + key
	return s.baseURL + "/" + key + "?e=" + strconv.FormatInt(expiry, 10) + "&s=" + s.signature(uri, expiry)
}

func (s *SecureLinkSigner) signature(uri string, expiry int64) string {
	sum := md5.Sum([]byte(strconv.FormatInt(expiry, 10) + uri + " " + s.secret)) //nolint:gosec
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// validMediaKey: hanya [A-Za-z0-9/._-], tidak kosong, tanpa "..", tanpa slash awal.
func validMediaKey(key string) bool {
	if key == "" || strings.HasPrefix(key, "/") || strings.Contains(key, "..") {
		return false
	}
	for _, r := range key {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '/', r == '.', r == '_', r == '-':
		default:
			return false
		}
	}
	return true
}
