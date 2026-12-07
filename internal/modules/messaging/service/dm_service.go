// Package service holds the direct-message use cases.
package service

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"

	"zyad.cloud/internal/core/realtime/userbus"
	"zyad.cloud/internal/modules/messaging/domain"
)

const (
	maxBodyRunes = 4000
	defaultLimit = 20
	maxLimit     = 50
)

// Event types published on the user bus.
const (
	EventMessage = "dm.message"
	EventRead    = "dm.read"
	EventUnread  = "unread"
	EventTyping  = "dm.typing"
)

// BlockChecker reports a block in either direction between two users.
type BlockChecker interface {
	IsBlockedEitherWay(ctx context.Context, a, b string) (bool, error)
}

// UserDirectory reports whether a user exists and is active.
type UserDirectory interface {
	IsActiveUser(ctx context.Context, userID string) (bool, error)
}

// SuspensionChecker reports a social suspension (social user states).
type SuspensionChecker interface {
	IsSuspended(ctx context.Context, userID string, now time.Time) (bool, error)
}

// MediaStore reads and queues DM photos in the social media pipeline.
type MediaStore interface {
	// DMPhotos returns the DM photos among ids, keyed by id; others are absent.
	DMPhotos(ctx context.Context, ids []string) (map[string]domain.DMPhoto, error)
	// QueueDMPhoto hands an uploaded photo of ownerID to the worker; ErrNotFound
	// when it is not a DM photo of ownerID.
	QueueDMPhoto(ctx context.Context, id, ownerID string) (domain.DMPhoto, error)
}

// MediaPresigner signs a short-lived download URL for a private object.
type MediaPresigner interface {
	PresignDMPhoto(ctx context.Context, key string) (url string, expiresAt time.Time, err error)
}

// Deps are the collaborators of DMService. Suspension may be nil (no guard).
type Deps struct {
	Blocks     BlockChecker
	Users      UserDirectory
	Suspension SuspensionChecker
	Media      MediaStore
	Presigner  MediaPresigner
	Bus        userbus.Publisher
	Clock      func() time.Time
	Log        *slog.Logger
}

// DMService implements the 1:1 direct message rules.
type DMService struct {
	repo       domain.DMRepository
	blocks     BlockChecker
	users      UserDirectory
	suspension SuspensionChecker
	media      MediaStore
	presigner  MediaPresigner
	bus        userbus.Publisher
	clock      func() time.Time
	log        *slog.Logger
}

func NewDMService(repo domain.DMRepository, d Deps) *DMService {
	if d.Clock == nil {
		d.Clock = time.Now
	}
	if d.Log == nil {
		d.Log = slog.Default()
	}
	return &DMService{repo: repo, blocks: d.Blocks, users: d.Users, suspension: d.Suspension,
		media: d.Media, presigner: d.Presigner, bus: d.Bus, clock: d.Clock, log: d.Log}
}

// MediaDTO is the photo of a message; the image itself is fetched through MediaURL.
type MediaDTO struct {
	ID     string `json:"id"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
}

// MessageDTO is the wire shape of a message (REST and realtime events).
type MessageDTO struct {
	ID             string    `json:"id"`
	ConversationID string    `json:"conversation_id"`
	SenderID       string    `json:"sender_id"`
	Body           string    `json:"body"`
	ClientID       string    `json:"client_id"`
	Media          *MediaDTO `json:"media"`
	CreatedAt      time.Time `json:"created_at"`
}

// PeerDTO is the other participant.
type PeerDTO struct {
	ID        string  `json:"id"`
	Name      string  `json:"name"`
	Username  *string `json:"username"`
	AvatarURL *string `json:"avatar_url"`
}

// ConversationDTO is a conversation as seen by the caller.
type ConversationDTO struct {
	ID          string      `json:"id"`
	Peer        PeerDTO     `json:"peer"`
	LastMessage *MessageDTO `json:"last_message"`
	UnreadCount int         `json:"unread_count"`
	UpdatedAt   time.Time   `json:"updated_at"`
	Blocked     bool        `json:"blocked"`
}

type ConversationPage struct {
	Items      []ConversationDTO
	NextCursor *string
}

type MessagePage struct {
	Items      []MessageDTO
	NextCursor *string
}

// MediaURLDTO is a presigned download of a DM photo.
type MediaURLDTO struct {
	URL       string    `json:"url"`
	ExpiresAt time.Time `json:"expires_at"`
}

// MediaStatusDTO is the processing state of the caller's own DM photo.
type MediaStatusDTO struct {
	ID     string `json:"id"`
	Status string `json:"status"`
	Width  *int   `json:"width"`
	Height *int   `json:"height"`
}

// SendInput is a message to send; MediaID is a ready DM photo of the sender.
type SendInput struct {
	ClientID string
	Body     string
	MediaID  *string
}

func clampLimit(n int) int {
	if n <= 0 {
		return defaultLimit
	}
	if n > maxLimit {
		return maxLimit
	}
	return n
}

func decodeCursor(s string) (*domain.Cursor, error) {
	if s == "" {
		return nil, nil
	}
	c, err := domain.DecodeCursor(s)
	if err != nil {
		return nil, domain.ErrInvalid
	}
	return &c, nil
}

func (s *DMService) List(ctx context.Context, userID, cursor string, limit int) (ConversationPage, error) {
	after, err := decodeCursor(cursor)
	if err != nil {
		return ConversationPage{}, err
	}
	limit = clampLimit(limit)
	convs, err := s.repo.ListConversations(ctx, userID, after, limit)
	if err != nil {
		return ConversationPage{}, err
	}
	var msgs []domain.Message
	for _, cv := range convs {
		if cv.LastMessage != nil {
			msgs = append(msgs, *cv.LastMessage)
		}
	}
	photos, err := s.photosOf(ctx, msgs...)
	if err != nil {
		return ConversationPage{}, err
	}
	page := ConversationPage{Items: make([]ConversationDTO, 0, len(convs))}
	for _, cv := range convs {
		page.Items = append(page.Items, toConversationDTO(cv, photos))
	}
	if len(convs) == limit {
		last := convs[len(convs)-1]
		next := domain.Cursor{CreatedAt: last.UpdatedAt, ID: last.ID}.Encode()
		page.NextCursor = &next
	}
	return page, nil
}

// Start returns the conversation with other, creating it when needed.
func (s *DMService) Start(ctx context.Context, userID, otherID string) (ConversationDTO, bool, error) {
	if !domain.IsUUID(otherID) || strings.EqualFold(userID, otherID) {
		return ConversationDTO{}, false, domain.ErrInvalid
	}
	active, err := s.users.IsActiveUser(ctx, otherID)
	if err != nil {
		return ConversationDTO{}, false, err
	}
	if !active {
		return ConversationDTO{}, false, domain.ErrNotFound
	}
	if err := s.requireNotSuspended(ctx, userID); err != nil {
		return ConversationDTO{}, false, err
	}
	if err := s.requireNotBlocked(ctx, userID, otherID); err != nil {
		return ConversationDTO{}, false, err
	}
	convID, created, err := s.repo.GetOrCreate(ctx, userID, otherID)
	if errors.Is(err, domain.ErrSelfConversation) {
		return ConversationDTO{}, false, domain.ErrInvalid
	}
	if err != nil {
		return ConversationDTO{}, false, err
	}
	cv, err := s.repo.GetConversation(ctx, convID, userID)
	if err != nil {
		return ConversationDTO{}, false, err
	}
	var photos map[string]domain.DMPhoto
	if cv.LastMessage != nil {
		if photos, err = s.photosOf(ctx, *cv.LastMessage); err != nil {
			return ConversationDTO{}, false, err
		}
	}
	return toConversationDTO(cv, photos), created, nil
}

func (s *DMService) UnreadCount(ctx context.Context, userID string) (int, error) {
	return s.repo.UnreadTotal(ctx, userID)
}

// Messages pages a conversation's history: newest first by default or with
// before; oldest first with after (catching up). Both cursors is invalid.
func (s *DMService) Messages(ctx context.Context, userID, convID, beforeCursor, afterCursor string, limit int) (MessagePage, error) {
	if beforeCursor != "" && afterCursor != "" {
		return MessagePage{}, domain.ErrInvalid
	}
	before, err := decodeCursor(beforeCursor)
	if err != nil {
		return MessagePage{}, err
	}
	after, err := decodeCursor(afterCursor)
	if err != nil {
		return MessagePage{}, err
	}
	limit = clampLimit(limit)
	msgs, err := s.repo.ListMessages(ctx, convID, userID, before, after, limit)
	if err != nil {
		return MessagePage{}, err
	}
	photos, err := s.photosOf(ctx, msgs...)
	if err != nil {
		return MessagePage{}, err
	}
	page := MessagePage{Items: make([]MessageDTO, 0, len(msgs))}
	for _, m := range msgs {
		page.Items = append(page.Items, toMessageDTO(m, photos))
	}
	if len(msgs) == limit {
		last := msgs[len(msgs)-1]
		next := domain.Cursor{CreatedAt: last.CreatedAt, ID: last.ID}.Encode()
		page.NextCursor = &next
	}
	return page, nil
}

// Send stores a message. created=false is an idempotent retry (same client_id)
// returning the stored message; only a new message is published.
func (s *DMService) Send(ctx context.Context, userID, convID string, in SendInput) (MessageDTO, bool, error) {
	body := strings.TrimSpace(in.Body)
	if !domain.IsUUID(in.ClientID) || utf8.RuneCountInString(body) > maxBodyRunes {
		return MessageDTO{}, false, domain.ErrInvalid
	}
	var mediaID *string
	if in.MediaID != nil && strings.TrimSpace(*in.MediaID) != "" {
		id := strings.ToLower(strings.TrimSpace(*in.MediaID))
		if !domain.IsUUID(id) {
			return MessageDTO{}, false, domain.ErrInvalid
		}
		mediaID = &id
	}
	if body == "" && mediaID == nil {
		return MessageDTO{}, false, domain.ErrInvalid
	}

	peerID, err := s.repo.IsParticipant(ctx, convID, userID)
	if err != nil {
		return MessageDTO{}, false, err
	}
	if err := s.requireNotSuspended(ctx, userID); err != nil {
		return MessageDTO{}, false, err
	}
	if err := s.requireNotBlocked(ctx, userID, peerID); err != nil {
		return MessageDTO{}, false, err
	}
	photos := map[string]domain.DMPhoto{}
	if mediaID != nil {
		photo, err := s.sendablePhoto(ctx, userID, in.ClientID, *mediaID)
		if err != nil {
			return MessageDTO{}, false, err
		}
		photos[photo.ID] = photo
	}

	msg, created, err := s.repo.Send(ctx, convID, userID, domain.Message{Body: body, ClientID: in.ClientID, MediaID: mediaID})
	if errors.Is(err, domain.ErrClientIDConflict) || errors.Is(err, domain.ErrMediaInUse) {
		return MessageDTO{}, false, domain.ErrInvalid
	}
	if err != nil {
		return MessageDTO{}, false, err
	}
	dto := toMessageDTO(msg, photos)
	if created {
		s.publishMessage(ctx, userID, peerID, dto)
	}
	return dto, created, nil
}

// sendablePhoto checks the photo is the sender's own ready DM photo and not
// attached to another message (a retry of the same message is fine).
func (s *DMService) sendablePhoto(ctx context.Context, userID, clientID, mediaID string) (domain.DMPhoto, error) {
	photos, err := s.media.DMPhotos(ctx, []string{mediaID})
	if err != nil {
		return domain.DMPhoto{}, err
	}
	photo, ok := photos[mediaID]
	if !ok || !strings.EqualFold(photo.OwnerUserID, userID) || photo.Status != domain.DMPhotoReady {
		return domain.DMPhoto{}, domain.ErrInvalid
	}
	used, err := s.repo.MediaUsedByOtherMessage(ctx, mediaID, userID, clientID)
	if err != nil {
		return domain.DMPhoto{}, err
	}
	if used {
		return domain.DMPhoto{}, domain.ErrInvalid
	}
	return photo, nil
}

// publishMessage sends dm.message to both participants: the sender's other
// devices stay in sync, and the recipient also gets its new DM unread total.
func (s *DMService) publishMessage(ctx context.Context, senderID, recipientID string, dto MessageDTO) {
	payload, err := json.Marshal(dto)
	if err != nil {
		s.log.WarnContext(ctx, "dm: marshal message event", "error", err)
		return
	}
	ev := userbus.Event{Type: EventMessage, ConversationID: dto.ConversationID, MessageID: dto.ID, Message: payload}
	s.bus.PublishUser(ctx, senderID, ev)

	unread, err := s.repo.UnreadTotal(ctx, recipientID)
	if err != nil {
		s.log.WarnContext(ctx, "dm: read recipient unread total", "error", err)
	} else {
		ev.DMUnread = &unread
	}
	s.bus.PublishUser(ctx, recipientID, ev)
}

// MarkRead marks the conversation read up to messageID and returns the
// caller's DM unread total. The peer gets dm.read (unless either user blocked
// the other), the caller's devices unread.
func (s *DMService) MarkRead(ctx context.Context, userID, convID, messageID string) (int, error) {
	if !domain.IsUUID(messageID) {
		return 0, domain.ErrInvalid
	}
	peerID, err := s.repo.IsParticipant(ctx, convID, userID)
	if err != nil {
		return 0, err
	}
	total, err := s.repo.MarkRead(ctx, convID, userID, messageID)
	if err != nil {
		return 0, err
	}
	// A blocked peer (either direction) does not learn read receipts.
	blocked, err := s.blocks.IsBlockedEitherWay(ctx, userID, peerID)
	if err != nil {
		s.log.WarnContext(ctx, "dm: check block before read receipt", "error", err)
	}
	if err == nil && !blocked {
		s.bus.PublishUser(ctx, peerID, userbus.Event{Type: EventRead, ConversationID: convID, UserID: userID, MessageID: messageID})
	}
	s.bus.PublishUser(ctx, userID, userbus.Event{Type: EventUnread, DMUnread: &total})
	return total, nil
}

// Delete clears the conversation for the caller only; the caller's devices get
// the new DM unread total.
func (s *DMService) Delete(ctx context.Context, userID, convID string) error {
	if err := s.repo.Clear(ctx, convID, userID); err != nil {
		return err
	}
	total, err := s.repo.UnreadTotal(ctx, userID)
	if err != nil {
		s.log.WarnContext(ctx, "dm: read unread total after clear", "error", err)
		return nil
	}
	s.bus.PublishUser(ctx, userID, userbus.Event{Type: EventUnread, DMUnread: &total})
	return nil
}

// MediaURL presigns the large variant of a DM photo for a participant of a
// conversation holding a message with it. Anything else is ErrNotFound.
func (s *DMService) MediaURL(ctx context.Context, userID, mediaID string) (MediaURLDTO, error) {
	if !domain.IsUUID(mediaID) {
		return MediaURLDTO{}, domain.ErrNotFound
	}
	if err := s.repo.CanAccessMedia(ctx, mediaID, userID); err != nil {
		return MediaURLDTO{}, err
	}
	photos, err := s.media.DMPhotos(ctx, []string{strings.ToLower(mediaID)})
	if err != nil {
		return MediaURLDTO{}, err
	}
	photo, ok := photos[strings.ToLower(mediaID)]
	if !ok || photo.Status != domain.DMPhotoReady || photo.Key1080 == "" {
		return MediaURLDTO{}, domain.ErrNotFound
	}
	url, expires, err := s.presigner.PresignDMPhoto(ctx, photo.Key1080)
	if err != nil {
		return MediaURLDTO{}, err
	}
	return MediaURLDTO{URL: url, ExpiresAt: expires.UTC()}, nil
}

// CompleteMedia tells the worker the caller finished uploading a DM photo and
// returns its processing state; calling it again only reads the state, so the
// client polls it until ready (or failed) before sending.
func (s *DMService) CompleteMedia(ctx context.Context, userID, mediaID string) (MediaStatusDTO, error) {
	if !domain.IsUUID(mediaID) {
		return MediaStatusDTO{}, domain.ErrNotFound
	}
	photo, err := s.media.QueueDMPhoto(ctx, strings.ToLower(mediaID), userID)
	if err != nil {
		return MediaStatusDTO{}, err
	}
	out := MediaStatusDTO{ID: photo.ID, Status: photo.Status}
	if photo.Status == domain.DMPhotoReady {
		w, h := photo.Width, photo.Height
		out.Width, out.Height = &w, &h
	}
	return out, nil
}

func (s *DMService) requireNotSuspended(ctx context.Context, userID string) error {
	if s.suspension == nil {
		return nil
	}
	suspended, err := s.suspension.IsSuspended(ctx, userID, s.clock().UTC())
	if err != nil {
		return err
	}
	if suspended {
		return domain.ErrSuspended
	}
	return nil
}

func (s *DMService) requireNotBlocked(ctx context.Context, a, b string) error {
	blocked, err := s.blocks.IsBlockedEitherWay(ctx, a, b)
	if err != nil {
		return err
	}
	if blocked {
		return domain.ErrBlocked
	}
	return nil
}

// photosOf loads the photos attached to msgs (one query).
func (s *DMService) photosOf(ctx context.Context, msgs ...domain.Message) (map[string]domain.DMPhoto, error) {
	var ids []string
	for _, m := range msgs {
		if m.MediaID != nil {
			ids = append(ids, *m.MediaID)
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	return s.media.DMPhotos(ctx, ids)
}

func toMessageDTO(m domain.Message, photos map[string]domain.DMPhoto) MessageDTO {
	dto := MessageDTO{ID: m.ID, ConversationID: m.ConversationID, SenderID: m.SenderUserID, Body: m.Body,
		ClientID: m.ClientID, CreatedAt: m.CreatedAt.UTC()}
	// A photo that is gone (purged, deleted account) is shown as no photo.
	if m.MediaID != nil {
		if p, ok := photos[*m.MediaID]; ok && p.Status == domain.DMPhotoReady {
			dto.Media = &MediaDTO{ID: p.ID, Width: p.Width, Height: p.Height}
		}
	}
	return dto
}

func toConversationDTO(cv domain.Conversation, photos map[string]domain.DMPhoto) ConversationDTO {
	dto := ConversationDTO{
		ID:          cv.ID,
		Peer:        PeerDTO{ID: cv.Peer.ID, Name: cv.Peer.Name, AvatarURL: cv.Peer.AvatarURL},
		UnreadCount: cv.UnreadCount,
		UpdatedAt:   cv.UpdatedAt.UTC(),
		Blocked:     cv.Blocked,
	}
	if cv.Peer.Username != "" {
		u := cv.Peer.Username
		dto.Peer.Username = &u
	}
	if cv.LastMessage != nil {
		m := toMessageDTO(*cv.LastMessage, photos)
		dto.LastMessage = &m
	}
	return dto
}
