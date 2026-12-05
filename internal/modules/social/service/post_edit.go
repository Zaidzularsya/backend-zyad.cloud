package service

import (
	"context"

	"zyad.cloud/internal/modules/social/domain"
	"zyad.cloud/internal/modules/social/repository"
)

// EditWindowSource returns the platform edit window in minutes (0 = no limit).
type EditWindowSource interface {
	EditWindowMinutes(ctx context.Context) (int, error)
}

// WithEditWindow enforces the platform edit window on Edit; without it posts
// can always be edited.
func (s *FeedService) WithEditWindow(src EditWindowSource) *FeedService {
	s.editWindow = src
	return s
}

// Edit replaces the body and media of the caller's own published personal
// post. mediaIDs is the complete list in display order. A post of someone
// else is ErrPostNotFound; one that is not published or was removed by a
// moderator is ErrPostNotEditable; a post older than the edit window is
// ErrEditWindowExpired.
func (s *FeedService) Edit(ctx context.Context, userID, postID, body string, mediaIDs []string) (PostDTO, error) {
	now := s.clock().UTC()
	if err := requireNotSuspended(ctx, s.suspension, userID, now); err != nil {
		return PostDTO{}, err
	}
	body, err := domain.NormalizePostBody(body, len(mediaIDs))
	if err != nil {
		return PostDTO{}, err
	}
	if err := validateMediaIDs(mediaIDs); err != nil {
		return PostDTO{}, err
	}
	window := 0
	if s.editWindow != nil {
		if window, err = s.editWindow.EditWindowMinutes(ctx); err != nil {
			return PostDTO{}, err
		}
	}
	if mediaIDs == nil {
		mediaIDs = []string{}
	}
	if _, err := s.posts.Edit(ctx, repository.EditPostInput{
		PostID: postID, AuthorID: userID, Body: body, MediaIDs: mediaIDs, Now: now,
		Allow: func(p domain.Post) error {
			if !domain.EditAllowed(p.PublishedAt, now, window) {
				return domain.ErrEditWindowExpired
			}
			return nil
		},
	}); err != nil {
		return PostDTO{}, err
	}
	return s.Get(ctx, userID, postID)
}

// validateMediaIDs rejects malformed or repeated media ids.
func validateMediaIDs(mediaIDs []string) error {
	seen := make(map[string]bool, len(mediaIDs))
	for _, id := range mediaIDs {
		if !feedUUIDPattern.MatchString(id) || seen[id] {
			return domain.ErrMediaInvalid
		}
		seen[id] = true
	}
	return nil
}
