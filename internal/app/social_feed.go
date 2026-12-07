package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5"
	goredis "github.com/redis/go-redis/v9"

	"zyad.cloud/internal/config"
	"zyad.cloud/internal/core/middleware"
	notificationpublisher "zyad.cloud/internal/core/notification/publisher"
	notificationrepo "zyad.cloud/internal/core/notification/repository"
	coretenant "zyad.cloud/internal/core/tenant"
	landingdomain "zyad.cloud/internal/modules/landing/domain"
	regionservice "zyad.cloud/internal/modules/region/service"
	socialdomain "zyad.cloud/internal/modules/social/domain"
	socialhandler "zyad.cloud/internal/modules/social/handler"
	socialrepo "zyad.cloud/internal/modules/social/repository"
	socialservice "zyad.cloud/internal/modules/social/service"
	"zyad.cloud/internal/modules/social/sharepage"
	"zyad.cloud/internal/platform/database"
	"zyad.cloud/internal/platform/redis"
	"zyad.cloud/internal/platform/storage"
)

// socialFeedCore is what page posting reuses from the feed: the service and
// the write rate-limit inputs. Nil when SOCIAL_FEED_ENABLED=false.
type socialFeedCore struct {
	svc     *socialservice.FeedService
	counter middleware.RateCounter
	ages    socialhandler.AccountAges
	// objects is the social bucket, used by the moderator media content endpoint.
	objects socialservice.MediaObjectStorage
	// limits are the configured media budgets (default user quota, bucket cap).
	limits socialservice.FeedLimits
	// settings is the cached platform settings shared by the edit window rule
	// and the moderator settings endpoint, so a change is seen at once here.
	settings *socialservice.PlatformSettingsService
	posts    *socialrepo.PostRepository
}

// buildSocialFeed returns nil when SOCIAL_FEED_ENABLED=false: no feed routes
// and no social S3 provider (SOCIAL_STORAGE_* may be empty). The social
// storage is its own S3Provider, separate from the tenant asset storage.
func buildSocialFeed(db *database.Pool, redisClient *redis.Client, cfg config.SocialFeedConfig, regions socialservice.RegionNamer, notify *lateNotifySink) (*socialhandler.FeedHandler, *socialhandler.InteractionHandler, *socialhandler.EventHandler, *socialhandler.RelationHandler, *socialhandler.ProfileHandler, *socialhandler.SaveHandler, *socialFeedCore, error) {
	if !cfg.Enabled {
		return nil, nil, nil, nil, nil, nil, nil, nil
	}
	provider, err := newSocialFeedStorage(cfg.Storage)
	if err != nil {
		return nil, nil, nil, nil, nil, nil, nil, fmt.Errorf("social feed storage: %w", err)
	}
	var idem socialservice.IdempotencyStore
	var counter middleware.RateCounter
	if redisClient != nil {
		idem = socialPostIdempotency{client: redisClient.Client}
		counter = redisClient
	}
	userStates := socialrepo.NewUserStateRepository(db)
	limits := socialservice.FeedLimits{UserQuotaBytes: cfg.UserQuotaBytes, TotalCapBytes: cfg.TotalCapBytes, VideoEnabled: cfg.VideoEnabled}
	posts := socialrepo.NewPostRepository(db)
	settings := socialservice.NewPlatformSettingsService(socialrepo.NewPlatformSettingsRepository(db), time.Now)
	svc := socialservice.NewFeedService(
		posts,
		socialrepo.NewMediaRepository(db),
		provider,
		storage.NewSecureLinkSigner(cfg.MediaBaseURL, cfg.LinkSecret),
		idem,
		limits,
		time.Now,
	).WithSuspension(userStates).WithEditWindow(settings)
	events := socialservice.NewEventService(socialrepo.NewEventRepository(db), time.Now)
	interactionSvc := socialservice.NewInteractionService(socialrepo.NewInteractionRepository(db), events, time.Now).WithSuspension(userStates)
	relations := socialservice.NewRelationService(socialrepo.NewRelationRepository(db), events, time.Now).WithSuspension(userStates)
	if notify != nil {
		lookup := socialrepo.NewNotifyRepository(db)
		interactionSvc.WithNotifications(notify, lookup)
		relations.WithNotifications(notify, lookup)
	}
	interactions := interactionSvc
	profiles := socialservice.NewProfileService(socialrepo.NewProfileRepository(db), regions, svc)
	saves := socialservice.NewSaveService(socialrepo.NewSaveRepository(db), svc, events, time.Now)
	ages := socialAccountAges{db: db}
	return socialhandler.NewFeedHandler(svc, counter, ages), socialhandler.NewInteractionHandler(interactions, counter, ages), socialhandler.NewEventHandler(events, counter, ages), socialhandler.NewRelationHandler(relations, counter, ages), socialhandler.NewProfileHandler(profiles).WithSearchRateLimit(counter), socialhandler.NewSaveHandler(saves, counter, ages), &socialFeedCore{svc: svc, counter: counter, ages: ages, objects: provider, limits: limits, settings: settings, posts: posts}, nil
}

// SocialFeedWorker holds the worker jobs of the social feed (spec §6.3, §6.13).
type SocialFeedWorker struct {
	Processor *socialservice.MediaProcessor
	// VideoProcessor transcodes videos with ffmpeg on its own ticker; nil while
	// SOCIAL_VIDEO_ENABLED=false.
	VideoProcessor *socialservice.MediaProcessor
	Janitor   *socialservice.MediaJanitor
	// Quarantiner moves media of deleted posts to quarantine/ (and back/purge).
	Quarantiner *socialservice.MediaQuarantiner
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
	var video *socialservice.MediaProcessor
	if cfg.VideoEnabled {
		video = socialservice.NewVideoProcessor(media, provider, socialservice.NewFfmpegTranscoder(cfg.FfmpegBin, cfg.FfprobeBin), time.Now, log)
	}
	return &SocialFeedWorker{
		VideoProcessor: video,
		Processor:   socialservice.NewMediaProcessor(media, provider, socialservice.NewVipsConverter(cfg.VipsBin), time.Now, log),
		Janitor:     socialservice.NewMediaJanitor(media, provider, time.Now, log),
		Quarantiner: socialservice.NewMediaQuarantiner(media, provider, time.Now, log),
	}, nil
}

// NewSocialStorageAlerter builds the 80%/90% media storage warning job. It
// returns nil when the feed is disabled or no cap is configured (nothing to
// warn about). It shares the super-admin email adapter of the auto-hide notice.
func NewSocialStorageAlerter(db *database.Pool, cfg config.Config, log *slog.Logger) *socialservice.StorageAlerter {
	if !cfg.Social.Feed.Enabled || cfg.Social.Feed.TotalCapBytes <= 0 {
		return nil
	}
	notifier := socialModerationNotifier{
		db:          db,
		publisher:   notificationpublisher.NewOutboxPublisher(notificationrepo.NewOutboxRepository(db), cfg.Notification.MaxAttempts),
		appName:     cfg.App.Name,
		frontendURL: cfg.App.FrontendURL,
		locale:      cfg.Notification.DefaultLocale,
		maxAttempts: cfg.Notification.MaxAttempts,
	}
	return socialservice.NewStorageAlerter(socialrepo.NewModerationRepository(db), notifier, cfg.Social.Feed.TotalCapBytes, log)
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

// socialPageBranding reads the tenant's default landing branding (RLS table).
type socialPageBranding interface {
	GetDefault(ctx context.Context, scope coretenant.Scope) (landingdomain.LandingBranding, error)
}

// socialPageAreas lists the tenant's Area Layanan (RLS table).
type socialPageAreas interface {
	List(ctx context.Context, scope coretenant.Context) (regionservice.ServiceAreaView, error)
}

// socialPageSource implements socialservice.PageSource: it reads the page
// snapshot inputs from organizations (no RLS), landing branding and service
// areas (RLS, read in the tenant context) so the social module imports none of them.
type socialPageSource struct {
	db          *database.Pool
	branding    socialPageBranding
	areas       socialPageAreas
	frontendURL string
}

// Stable reasons returned by Eligibility.
const (
	pageReasonNotCustomer = "not_customer"
	pageReasonInactive    = "inactive"
	pageReasonCheckout    = "checkout_workspace"
)

func (s socialPageSource) Eligibility(ctx context.Context, scope coretenant.Context) (bool, string, error) {
	orgType, status, _, checkout, err := s.org(ctx, scope.OrganizationID())
	if err != nil {
		return false, "", err
	}
	switch {
	case orgType != "customer":
		return false, pageReasonNotCustomer, nil
	case status != "active":
		return false, pageReasonInactive, nil
	case checkout:
		return false, pageReasonCheckout, nil
	}
	return true, "", nil
}

func (s socialPageSource) org(ctx context.Context, orgID string) (orgType, status, name string, checkout bool, err error) {
	err = s.db.QueryRow(ctx, `
		SELECT type, status, name, COALESCE(metadata, '{}'::jsonb) ? 'tenant_checkout_organization_id'
		FROM organizations WHERE id = $1::uuid`, orgID).Scan(&orgType, &status, &name, &checkout)
	if err != nil {
		return "", "", "", false, fmt.Errorf("read organization for social page: %w", err)
	}
	return orgType, status, name, checkout, nil
}

func (s socialPageSource) Snapshot(ctx context.Context, scope coretenant.Context) (socialdomain.PageSnapshot, error) {
	_, _, name, _, err := s.org(ctx, scope.OrganizationID())
	if err != nil {
		return socialdomain.PageSnapshot{}, err
	}
	snap := socialdomain.PageSnapshot{DisplayName: name, ServiceAreaCodes: []string{}}

	tenantScope, err := coretenant.NewScope(scope)
	if err != nil {
		return socialdomain.PageSnapshot{}, fmt.Errorf("tenant scope: %w", err)
	}
	branding, err := s.branding.GetDefault(ctx, tenantScope)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return socialdomain.PageSnapshot{}, fmt.Errorf("read branding: %w", err)
	}
	if err == nil {
		snap.LogoURL = absoluteLogoURL(branding.LogoLightURL, s.frontendURL)
	}

	view, err := s.areas.List(ctx, scope)
	if err != nil {
		return socialdomain.PageSnapshot{}, fmt.Errorf("read service areas: %w", err)
	}
	for _, a := range view.Items {
		snap.ServiceAreaCodes = append(snap.ServiceAreaCodes, a.Code)
	}
	return snap, nil
}

// absoluteLogoURL returns nil for an empty or unsafe logo. Only absolute
// http(s):// URLs and relative "/…" paths are accepted (the latter made absolute
// with the frontend origin); protocol-relative "//host", other schemes and
// values with quotes, whitespace or control characters are rejected because the
// URL ends up in markup rendered by clients.
func absoluteLogoURL(logo, frontendURL string) *string {
	logo = strings.TrimSpace(logo)
	if logo == "" || strings.ContainsAny(logo, "\"'<> \t\r\n\\") || strings.IndexFunc(logo, unicode.IsControl) >= 0 {
		return nil
	}
	switch {
	case strings.HasPrefix(logo, "https://"), strings.HasPrefix(logo, "http://"):
	case strings.HasPrefix(logo, "/") && !strings.HasPrefix(logo, "//"):
		logo = strings.TrimRight(frontendURL, "/") + logo
	default:
		return nil
	}
	return &logo
}

// buildSocialPageTenant returns nil when SOCIAL_FEED_ENABLED=false (routes absent, 404).
func buildSocialPageTenant(db *database.Pool, enabled bool, source socialservice.PageSource) *socialhandler.PageTenantHandler {
	if !enabled {
		return nil
	}
	svc := socialservice.NewPageService(source, socialrepo.NewPageRepository(db), time.Now)
	return socialhandler.NewPageTenantHandler(svc)
}

// buildSocialPagePost enables posting as a page on the feed service and returns
// its handler; nil when the feed is disabled.
func buildSocialPagePost(db *database.Pool, core *socialFeedCore, source socialservice.PageSource) *socialhandler.PagePostHandler {
	if core == nil {
		return nil
	}
	core.svc.WithPages(source, socialrepo.NewPageRepository(db))
	return socialhandler.NewPagePostHandler(core.svc, core.counter, core.ages)
}

// buildSocialPagePublic returns nil when the feed is disabled (routes absent, 404).
func buildSocialPagePublic(db *database.Pool, core *socialFeedCore, regions socialservice.RegionNamer) *socialhandler.PagePublicHandler {
	if core == nil {
		return nil
	}
	svc := socialservice.NewPagePublicService(socialrepo.NewPagePublicRepository(db), regions, core.svc, time.Now).WithSuspension(socialrepo.NewUserStateRepository(db))
	return socialhandler.NewPagePublicHandler(svc, core.counter, core.ages)
}

// buildSocialSharePages returns nil when the feed is disabled (routes absent, 404).
// The share pages read as an anonymous viewer through their own service instances.
func buildSocialSharePages(db *database.Pool, core *socialFeedCore, regions socialservice.RegionNamer, visits socialhandler.VisitRecorder, cfg socialConfig) (*socialhandler.SharePageHandler, error) {
	if core == nil {
		return nil, nil
	}
	renderer, err := sharepage.New()
	if err != nil {
		return nil, fmt.Errorf("share pages: %w", err)
	}
	profiles := socialservice.NewProfileService(socialrepo.NewProfileRepository(db), regions, core.svc)
	pages := socialservice.NewPagePublicService(socialrepo.NewPagePublicRepository(db), regions, core.svc, time.Now)
	svc := socialservice.NewShareService(socialrepo.NewShareRepository(db), core.svc, profiles, pages, time.Now)
	return socialhandler.NewSharePageHandler(svc, visits, renderer, core.counter, socialhandler.SharePageConfig{
		BaseURL: cfg.ShareURLBase, AndroidURL: cfg.AppAndroidURL, IOSURL: cfg.AppIOSURL,
	}), nil
}

// buildSocialReport returns nil when the feed is disabled (route absent, 404).
func buildSocialReport(db *database.Pool, core *socialFeedCore, notifier socialservice.ModerationNotifier, notify *lateNotifySink) *socialhandler.ReportHandler {
	if core == nil {
		return nil
	}
	svc := socialservice.NewReportService(socialrepo.NewReportRepository(db), notifier, time.Now).WithSuspension(socialrepo.NewUserStateRepository(db))
	if notify != nil {
		svc.WithNotifications(notify, socialrepo.NewNotifyRepository(db))
	}
	return socialhandler.NewReportHandler(svc, core.counter, core.ages)
}

// buildSocialModeration returns the super admin moderation handler and the
// tenant page-comment handler; both nil when the feed is disabled (routes absent, 404).
func buildSocialModeration(db *database.Pool, core *socialFeedCore, notify *lateNotifySink) (*socialhandler.ModerationHandler, *socialhandler.PageCommentHandler) {
	if core == nil {
		return nil, nil
	}
	svc := socialservice.NewModerationService(socialrepo.NewModerationRepository(db), core.objects, time.Now).
		WithStorage(core.limits, socialrepo.NewMediaRepository(db))
	if notify != nil {
		svc.WithNotifications(notify, socialrepo.NewNotifyRepository(db))
	}
	edits := socialservice.NewPostEditAdmin(core.settings, core.posts)
	return socialhandler.NewModerationHandler(svc).WithPostEdits(edits), socialhandler.NewPageCommentHandler(svc)
}
