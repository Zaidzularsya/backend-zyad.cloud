package domain

import "errors"

var (
	// ErrInvalid is a request the rules reject (bad id, empty or too long body,
	// unusable media, conversation with yourself).
	ErrInvalid = errors.New("messaging: invalid request")
	// ErrBlocked: one of the two users blocked the other.
	ErrBlocked = errors.New("messaging: blocked")
	// ErrSuspended: the sender is suspended from social features.
	ErrSuspended = errors.New("messaging: sender suspended")
)

// DMPhotoReady is the only status a photo can be sent or downloaded in.
const DMPhotoReady = "ready"

// DMPhoto is a private photo uploaded for a direct message (stored by the
// social media pipeline as kind dm_photo).
type DMPhoto struct {
	ID, OwnerUserID, Status string
	Width, Height           int
	// Key1080 is the object key of the large variant; empty until ready.
	Key1080 string
}
