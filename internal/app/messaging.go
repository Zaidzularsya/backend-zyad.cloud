package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"zyad.cloud/internal/config"
	"zyad.cloud/internal/core/realtime/userbus"
	"zyad.cloud/internal/modules/messaging"
	messagingdomain "zyad.cloud/internal/modules/messaging/domain"
	messaginghandler "zyad.cloud/internal/modules/messaging/handler"
	messagingrepo "zyad.cloud/internal/modules/messaging/repository"
	messagingservice "zyad.cloud/internal/modules/messaging/service"
	socialdomain "zyad.cloud/internal/modules/social/domain"
	socialrepo "zyad.cloud/internal/modules/social/repository"
	"zyad.cloud/internal/platform/database"
	"zyad.cloud/internal/platform/redis"
	"zyad.cloud/internal/platform/storage"
)

// dmPhotoURLTTL is the lifetime of a presigned DM photo download (spec: <= 5 minutes).
const dmPhotoURLTTL = 5 * time.Minute

// userEventBus is the per-user realtime bus shared by DM, the notification
// inbox and the WebSocket endpoint.
type userEventBus interface {
	userbus.Publisher
	userbus.Subscriber
}

// messagingModule is what the composition root needs from the messaging module.
type messagingModule struct {
	Handlers messaging.Handlers
	// Bus is always set (Redis pub/sub, or in-process without Redis) so later
	// consumers (WebSocket, inbox) share one instance.
	Bus userEventBus
}

// newUserEventBus uses Redis when available so events reach connections on
// any API process; without Redis only same-process subscribers get them.
func newUserEventBus(redisClient *redis.Client, log *slog.Logger) userEventBus {
	if redisClient == nil {
		return userbus.NewMemoryBus()
	}
	return userbus.NewBus(redisClient, log)
}

// buildMessaging wires DMs. The handler is nil when SOCIAL_FEED_ENABLED=false
// (routes absent, 404): DMs reuse the social media bucket, blocks and suspensions.
func buildMessaging(db *database.Pool, redisClient *redis.Client, feed config.SocialFeedConfig, core *socialFeedCore, log *slog.Logger) (messagingModule, error) {
	mod := messagingModule{Bus: newUserEventBus(redisClient, log)}
	if core == nil {
		return mod, nil
	}
	cfg := feed.Storage
	cfg.PresignExpiry = dmPhotoURLTTL
	presign, err := storage.NewS3Provider(cfg)
	if err != nil {
		return messagingModule{}, fmt.Errorf("dm photo storage: %w", err)
	}
	svc := messagingservice.NewDMService(messagingrepo.NewDMRepo(db), messagingservice.Deps{
		Blocks:     socialrepo.NewRelationRepository(db),
		Users:      dmUserDirectory{db: db},
		Suspension: socialrepo.NewUserStateRepository(db),
		Media:      dmMediaStore{media: socialrepo.NewMediaRepository(db)},
		Presigner:  dmPhotoPresigner{storage: presign},
		Bus:        mod.Bus,
		Clock:      time.Now,
		Log:        log,
	})
	mod.Handlers.DM = messaginghandler.NewDMHandler(svc, core.counter)
	return mod, nil
}

// dmUserDirectory: a DM can only be started with an active account.
type dmUserDirectory struct {
	db *database.Pool
}

func (d dmUserDirectory) IsActiveUser(ctx context.Context, userID string) (bool, error) {
	var ok bool
	if err := d.db.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM users WHERE id = $1::uuid AND status = 'active' AND deleted_at IS NULL)`,
		userID).Scan(&ok); err != nil {
		return false, fmt.Errorf("check dm user: %w", err)
	}
	return ok, nil
}

// dmMediaStore adapts the social media repository (kind dm_photo) to messaging.
type dmMediaStore struct {
	media *socialrepo.MediaRepository
}

func (s dmMediaStore) DMPhotos(ctx context.Context, ids []string) (map[string]messagingdomain.DMPhoto, error) {
	rows, err := s.media.DMPhotosByIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := make(map[string]messagingdomain.DMPhoto, len(rows))
	for _, m := range rows {
		out[m.ID] = toDMPhoto(m)
	}
	return out, nil
}

func (s dmMediaStore) QueueDMPhoto(ctx context.Context, id, ownerID string) (messagingdomain.DMPhoto, error) {
	m, err := s.media.QueueDMPhoto(ctx, id, ownerID)
	if err != nil {
		if errors.Is(err, socialdomain.ErrMediaNotFound) {
			return messagingdomain.DMPhoto{}, messagingdomain.ErrNotFound
		}
		return messagingdomain.DMPhoto{}, err
	}
	return toDMPhoto(m), nil
}

func toDMPhoto(m socialdomain.MediaObject) messagingdomain.DMPhoto {
	p := messagingdomain.DMPhoto{ID: m.ID, OwnerUserID: m.OwnerUserID, Status: m.Status}
	if m.Width != nil {
		p.Width = *m.Width
	}
	if m.Height != nil {
		p.Height = *m.Height
	}
	if m.Key1080 != nil {
		p.Key1080 = *m.Key1080
	}
	return p
}

// dmPhotoPresigner signs S3 GETs with the short DM lifetime. DM photos are
// never served through the public media host.
type dmPhotoPresigner struct {
	storage storage.PresignedStorage
}

func (p dmPhotoPresigner) PresignDMPhoto(ctx context.Context, key string) (string, time.Time, error) {
	res, err := p.storage.PresignGet(ctx, key)
	if err != nil {
		return "", time.Time{}, err
	}
	return res.URL, res.ExpiresAt, nil
}
