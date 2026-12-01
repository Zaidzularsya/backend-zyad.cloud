package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	goredis "github.com/redis/go-redis/v9"

	"zyad.cloud/internal/config"
	"zyad.cloud/internal/core/middleware"
	socialhandler "zyad.cloud/internal/modules/social/handler"
	socialrepo "zyad.cloud/internal/modules/social/repository"
	socialservice "zyad.cloud/internal/modules/social/service"
	"zyad.cloud/internal/platform/database"
	"zyad.cloud/internal/platform/redis"
	"zyad.cloud/internal/platform/storage"
)

// buildSocialFeed returns nil when SOCIAL_FEED_ENABLED=false: no feed routes
// and no social S3 provider (SOCIAL_STORAGE_* may be empty). The social
// storage is its own S3Provider, separate from the tenant asset storage.
func buildSocialFeed(db *database.Pool, redisClient *redis.Client, cfg config.SocialFeedConfig, regions socialservice.RegionNamer) (*socialhandler.FeedHandler, *socialhandler.InteractionHandler, *socialhandler.EventHandler, *socialhandler.RelationHandler, *socialhandler.ProfileHandler, *socialhandler.SaveHandler, error) {
	if !cfg.Enabled {
		return nil, nil, nil, nil, nil, nil, nil
	}
	provider, err := newSocialFeedStorage(cfg.Storage)
	if err != nil {
		return nil, nil, nil, nil, nil, nil, fmt.Errorf("social feed storage: %w", err)
	}
	var idem socialservice.IdempotencyStore
	var counter middleware.RateCounter
	if redisClient != nil {
		idem = socialPostIdempotency{client: redisClient.Client}
		counter = redisClient
	}
	svc := socialservice.NewFeedService(
		socialrepo.NewPostRepository(db),
		socialrepo.NewMediaRepository(db),
		provider,
		storage.NewSecureLinkSigner(cfg.MediaBaseURL, cfg.LinkSecret),
		idem,
		socialservice.FeedLimits{UserQuotaBytes: cfg.UserQuotaBytes, TotalCapBytes: cfg.TotalCapBytes},
		time.Now,
	)
	events := socialservice.NewEventService(socialrepo.NewEventRepository(db), time.Now)
	interactions := socialservice.NewInteractionService(socialrepo.NewInteractionRepository(db), events, time.Now)
	relations := socialservice.NewRelationService(socialrepo.NewRelationRepository(db), events, time.Now)
	profiles := socialservice.NewProfileService(socialrepo.NewProfileRepository(db), regions, svc)
	saves := socialservice.NewSaveService(socialrepo.NewSaveRepository(db), svc, events, time.Now)
	ages := socialAccountAges{db: db}
	return socialhandler.NewFeedHandler(svc, counter, ages), socialhandler.NewInteractionHandler(interactions, counter, ages), socialhandler.NewEventHandler(events, counter, ages), socialhandler.NewRelationHandler(relations, counter, ages), socialhandler.NewProfileHandler(profiles), socialhandler.NewSaveHandler(saves, counter, ages), nil
}

// SocialFeedWorker holds the worker jobs of the social feed (spec §6.3, §6.13).
type SocialFeedWorker struct {
	Processor *socialservice.MediaProcessor
	Janitor   *socialservice.MediaJanitor
}

// NewSocialFeedWorker returns nil when SOCIAL_FEED_ENABLED=false (jobs are not
// registered). With the flag on, the config must be complete.
func NewSocialFeedWorker(db *database.Pool, cfg config.SocialFeedConfig, log *slog.Logger) (*SocialFeedWorker, error) {
	if !cfg.Enabled {
		return nil, nil
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	provider, err := newSocialFeedStorage(cfg.Storage)
	if err != nil {
		return nil, fmt.Errorf("social feed storage: %w", err)
	}
	media := socialrepo.NewMediaRepository(db)
	return &SocialFeedWorker{
		Processor: socialservice.NewMediaProcessor(media, provider, socialservice.NewVipsConverter(cfg.VipsBin), time.Now, log),
		Janitor:   socialservice.NewMediaJanitor(media, provider, time.Now, log),
	}, nil
}

// NewSocialPartitionMaintainer builds the social_events partition job; it has
// no external dependency and runs regardless of the feed flag.
func NewSocialPartitionMaintainer(db *database.Pool) *socialservice.EventService {
	return socialservice.NewEventService(socialrepo.NewEventRepository(db), time.Now)
}

// newSocialFeedStorage always signs Content-Length: quota and the bucket cap
// count the declared size, so the PUT must not be able to exceed it.
func newSocialFeedStorage(cfg storage.S3Config) (*storage.S3Provider, error) {
	cfg.SignContentLength = true
	return storage.NewS3Provider(cfg)
}

// socialPostIdempotency stores Idempotency-Key → post id with SETNX.
type socialPostIdempotency struct {
	client *goredis.Client
}

func (s socialPostIdempotency) Lookup(ctx context.Context, key string) (string, error) {
	id, err := s.client.Get(ctx, key).Result()
	if errors.Is(err, goredis.Nil) {
		return "", nil
	}
	return id, err
}

func (s socialPostIdempotency) Remember(ctx context.Context, key, postID string, ttl time.Duration) (string, error) {
	stored, err := s.client.SetNX(ctx, key, postID, ttl).Result()
	if err != nil || stored {
		return "", err
	}
	return s.Lookup(ctx, key)
}

// socialAccountAges reads users.created_at for the new-account rate limit
// (one query per rate-limited write).
type socialAccountAges struct {
	db *database.Pool
}

func (a socialAccountAges) UserCreatedAt(ctx context.Context, userID string) (time.Time, error) {
	var created time.Time
	if err := a.db.QueryRow(ctx, `SELECT created_at FROM users WHERE id = $1::uuid`, userID).Scan(&created); err != nil {
		return time.Time{}, fmt.Errorf("read user created_at: %w", err)
	}
	return created, nil
}
