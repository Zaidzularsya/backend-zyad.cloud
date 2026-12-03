package service

import (
	"context"
	"log/slog"
	"net/url"
	"strings"
)

// ReferralCoder assigns or returns a user's referral code (AttributionService.EnsureCode).
type ReferralCoder interface {
	EnsureCode(ctx context.Context, userID string) (string, error)
}

// ShareLinks builds canonical share URLs for the server-rendered pages
// /p/<id>, /u/<username> and /t/<slug>. The origin is the configured share
// base, never the request Host. A nil *ShareLinks is valid; callers omit the field.
type ShareLinks struct {
	base  string
	codes ReferralCoder
	log   *slog.Logger
}

func NewShareLinks(base string, codes ReferralCoder, log *slog.Logger) *ShareLinks {
	if log == nil {
		log = slog.Default()
	}
	return &ShareLinks{base: strings.TrimRight(strings.TrimSpace(base), "/"), codes: codes, log: log}
}

// Ref returns the user's referral code, or "" when it cannot be obtained
// (logged as a warning; sharing still works without attribution).
func (s *ShareLinks) Ref(ctx context.Context, userID string) string {
	if s == nil || s.codes == nil || userID == "" {
		return ""
	}
	code, err := s.codes.EnsureCode(ctx, userID)
	if err != nil {
		s.log.Warn("share links: ensure referral code failed", "error", err)
		return ""
	}
	return code
}

func (s *ShareLinks) PostURL(postID, ref string) string {
	return s.build("/p/", postID, ref)
}

// ProfileURL is "" when the user has no username.
func (s *ShareLinks) ProfileURL(username, ref string) string {
	if username == "" {
		return ""
	}
	return s.build("/u/", username, ref)
}

func (s *ShareLinks) PageURL(slug, ref string) string {
	if slug == "" {
		return ""
	}
	return s.build("/t/", slug, ref)
}

func (s *ShareLinks) build(prefix, id, ref string) string {
	out := s.base + prefix + url.PathEscape(id)
	if ref != "" {
		out += "?ref=" + url.QueryEscape(ref)
	}
	return out
}
