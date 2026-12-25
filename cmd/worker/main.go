package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"zyad.cloud/internal/app"
	"zyad.cloud/internal/config"
	notificationconsumer "zyad.cloud/internal/core/notification/consumer"
	notificationdispatcher "zyad.cloud/internal/core/notification/dispatcher"
	"zyad.cloud/internal/core/notification/mailsender"
	notificationrepo "zyad.cloud/internal/core/notification/repository"
	notificationservice "zyad.cloud/internal/core/notification/service"
	notificationtemplate "zyad.cloud/internal/core/notification/template"
	mailboxservice "zyad.cloud/internal/modules/mailbox/service"
	organizationrepo "zyad.cloud/internal/modules/organization/repository"
	organizationservice "zyad.cloud/internal/modules/organization/service"
	receivableservice "zyad.cloud/internal/modules/receivable/service"
	socialservice "zyad.cloud/internal/modules/social/service"
	whatsapprealtime "zyad.cloud/internal/modules/whatsapp/realtime"
	whatsapprepo "zyad.cloud/internal/modules/whatsapp/repository"
	whatsappservice "zyad.cloud/internal/modules/whatsapp/service"
	"zyad.cloud/internal/platform/database"
	"zyad.cloud/internal/platform/logger"
	"zyad.cloud/internal/platform/mail"
	redisplatform "zyad.cloud/internal/platform/redis"
)

func main() {
	once := flag.Bool("once", false, "run one worker batch then exit")
	flag.Parse()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	cfg := config.Load()
	log := logger.New(cfg.App.Env)

	db, err := database.Connect(ctx, cfg.Database, log)
	if err != nil {
		log.Error("failed to connect database", "error", err)
		os.Exit(1)
	}
	defer db.Close()

	notificationService, err := buildNotificationService(db, cfg, log)
	if err != nil {
		log.Error("failed to build notification service", "error", err)
		os.Exit(1)
	}
	worker := buildNotificationWorker(db, notificationService, log)

	batchSize := cfg.Notification.WorkerBatchSize
	if batchSize <= 0 {
		batchSize = 20
	}

	reconciler := buildWhatsAppReconciler(db, cfg, log)
	// Redis only carries realtime hints to the API's SSE streams; the worker
	// works without it (clients fall back to polling).
	var whatsappBus *whatsapprealtime.Bus
	redisClient, redisErr := redisplatform.Connect(ctx, cfg.Redis, log)
	if redisErr != nil {
		log.Warn("redis unavailable, whatsapp realtime disabled", "error", redisErr)
		redisClient = nil
	} else {
		defer redisClient.Close()
		whatsappBus = app.NewWhatsAppRealtimeBus(redisClient, log)
	}
	inbound := app.NewWhatsAppInboundProcessor(cfg, db, whatsappBus, log)
	mailSync := app.NewMailSyncService(cfg, db, log)
	overdue := app.NewReceivableOverdueRunner(db)
	billingRun, err := app.NewReceivableBillingRunner(cfg, db, log)
	if err != nil {
		log.Warn("receivable billing run disabled", "error", err)
	}

	selfServeSuspend, err := app.NewSelfServeSuspendRunner(cfg, db, log)
	if err != nil {
		log.Warn("self-serve suspend job disabled", "error", err)
	}

	// nil when MIKROTIK_ISOLATION_MODE is off (the default).
	mikrotikIsolation, err := app.NewMikrotikIsolationRunner(cfg, db, log)
	if err != nil {
		log.Warn("mikrotik isolation job disabled", "error", err)
	}

	// Flag on with incomplete SOCIAL_* env is an operator error: stop loudly
	// instead of running a worker that can never process photos.
	if err := cfg.Social.Feed.Validate(); err != nil {
		log.Error("invalid social feed config", "error", err)
		os.Exit(1)
	}
	// nil when SOCIAL_FEED_ENABLED=false: processor and janitor not registered.
	socialFeed, err := app.NewSocialFeedWorker(db, cfg.Social.Feed, log)
	if err != nil {
		log.Error("failed to build social feed worker", "error", err)
		os.Exit(1)
	}
	// nil when the feed is off or no media cap is configured.
	var socialStorageAlerter *socialservice.StorageAlerter
	if socialFeed != nil {
		socialStorageAlerter = app.NewSocialStorageAlerter(db, cfg, log)
	}
	// nil when SOCIAL_FEED_ENABLED=false: the notification inbox is off. With
	// Redis the unread count reaches the API's WebSocket clients live.
	billingReminders := app.NewBillingReminderRunner(cfg, db, redisClient, log)
	domainRegistrar := app.NewDomainRegistrarWorkerRunner(cfg, db, log)
	// Always registered (spec §6.13): keeps social_events partitions ahead.
	socialPartitions := app.NewSocialPartitionMaintainer(db)

	if *once {
		runSocialPartitions(ctx, log, socialPartitions)
		if socialFeed != nil {
			runSocialMediaProcessor(ctx, log, socialFeed.Processor)
			if socialFeed.VideoProcessor != nil {
				runSocialMediaProcessor(ctx, log, socialFeed.VideoProcessor)
			}
			runSocialMediaJanitor(ctx, log, socialFeed.Janitor)
			runSocialMediaQuarantine(ctx, log, socialFeed.Quarantiner)
			runSocialStorageAlert(ctx, log, socialStorageAlerter)
		}
		if billingReminders != nil {
			runBillingReminders(ctx, log, billingReminders)
		}
		if err := runBatch(ctx, log, worker, notificationService, batchSize); err != nil && !errors.Is(err, context.Canceled) {
			log.Error("worker batch failed", "error", err)
			os.Exit(1)
		}
		if inbound != nil {
			runWhatsAppInbound(ctx, log, inbound)
		}
		if reconciler != nil {
			runWhatsAppReconcile(ctx, log, reconciler)
		}
		if mailSync != nil {
			runMailSync(ctx, log, mailSync)
		}
		runReceivableOverdue(ctx, log, overdue)
		if billingRun != nil {
			runReceivableBillingRun(ctx, log, billingRun)
		}
		if selfServeSuspend != nil {
			runSelfServeSuspend(ctx, log, selfServeSuspend)
		}
		if mikrotikIsolation != nil {
			runMikrotikIsolation(ctx, log, mikrotikIsolation)
		}
		if domainRegistrar != nil {
			if n, err := domainRegistrar.RunProvisioningBatch(ctx, 20); err != nil {
				log.Warn("domain registrar provisioning batch failed", "error", err)
			} else if n > 0 {
				log.Info("domain registrar provisioning batch completed", "processed", n)
			}
		}
		return
	}

	if inbound != nil {
		inboundInterval := time.Duration(cfg.WhatsApp.WorkerIntervalSeconds) * time.Second
		if inboundInterval <= 0 {
			inboundInterval = 5 * time.Second
		}
		log.Info("starting whatsapp inbound processor", "interval", inboundInterval.String())
		go runEvery(ctx, inboundInterval, func() { runWhatsAppInbound(ctx, log, inbound) })
	}

	if reconciler != nil {
		reconcileInterval := time.Duration(cfg.WhatsApp.ReconcileIntervalSeconds) * time.Second
		if reconcileInterval <= 0 {
			reconcileInterval = 5 * time.Minute
		}
		log.Info("starting whatsapp session reconciler", "interval", reconcileInterval.String())
		go runEvery(ctx, reconcileInterval, func() { runWhatsAppReconcile(ctx, log, reconciler) })
	}

	if mailSync != nil {
		syncInterval := time.Duration(cfg.Mail.MailSyncIntervalSeconds) * time.Second
		if syncInterval <= 0 {
			syncInterval = 5 * time.Minute
		}
		log.Info("starting mail sync", "interval", syncInterval.String())
		go runEvery(ctx, syncInterval, func() { runMailSync(ctx, log, mailSync) })
	}

	log.Info("starting receivable overdue job", "interval", receivableOverdueInterval.String())
	go runEvery(ctx, receivableOverdueInterval, func() { runReceivableOverdue(ctx, log, overdue) })

	if billingRun != nil {
		log.Info("starting receivable billing run job", "interval", receivableBillingRunInterval.String())
		go runEvery(ctx, receivableBillingRunInterval, func() { runReceivableBillingRun(ctx, log, billingRun) })
	}

	if selfServeSuspend != nil {
		log.Info("starting self-serve suspend job", "interval", selfServeSuspendInterval.String())
		go runEvery(ctx, selfServeSuspendInterval, func() { runSelfServeSuspend(ctx, log, selfServeSuspend) })
	}

	if mikrotikIsolation != nil {
		log.Info("starting mikrotik isolation job", "interval", mikrotikIsolationInterval.String(), "mode", cfg.Mikrotik.IsolationMode)
		go runEvery(ctx, mikrotikIsolationInterval, func() { runMikrotikIsolation(ctx, log, mikrotikIsolation) })
	}

	// runEvery runs fn immediately, which is the maintenance run at startup.
	log.Info("starting social partition maintenance", "interval", socialPartitionInterval.String())
	go runEvery(ctx, socialPartitionInterval, func() { runSocialPartitions(ctx, log, socialPartitions) })

	if socialFeed != nil {
		log.Info("starting social media processor", "interval", socialMediaProcessorInterval.String())
		go runEvery(ctx, socialMediaProcessorInterval, func() { runSocialMediaProcessor(ctx, log, socialFeed.Processor) })
		if socialFeed.VideoProcessor != nil {
			// Own goroutine: one transcode can take minutes and must not hold photos back.
			log.Info("starting social video processor", "interval", socialMediaProcessorInterval.String())
			go runEvery(ctx, socialMediaProcessorInterval, func() { runSocialMediaProcessor(ctx, log, socialFeed.VideoProcessor) })
		}
		log.Info("starting social media janitor", "interval", socialMediaJanitorInterval.String())
		go runEvery(ctx, socialMediaJanitorInterval, func() { runSocialMediaJanitor(ctx, log, socialFeed.Janitor) })
		log.Info("starting social media quarantine", "interval", socialMediaProcessorInterval.String())
		go runEvery(ctx, socialMediaProcessorInterval, func() { runSocialMediaQuarantine(ctx, log, socialFeed.Quarantiner) })
		if socialStorageAlerter != nil {
			// Own ticker: a slow or failing alert never delays the media jobs above.
			log.Info("starting social storage alert", "interval", socialStorageAlertInterval.String())
			go runEvery(ctx, socialStorageAlertInterval, func() { runSocialStorageAlert(ctx, log, socialStorageAlerter) })
		}
	}

	if billingReminders != nil {
		log.Info("starting billing reminders", "interval", billingRemindersInterval.String())
		go runEvery(ctx, billingRemindersInterval, func() { runBillingReminders(ctx, log, billingReminders) })
	}

	if domainRegistrar != nil {
		drInterval := time.Duration(cfg.DomainRegistrar.WorkerIntervalSeconds) * time.Second
		if drInterval <= 0 {
			drInterval = 30 * time.Second
		}
		log.Info("starting domain registrar provisioning worker", "interval", drInterval.String(), "driver", cfg.DomainRegistrar.Driver)
		go runEvery(ctx, drInterval, func() {
			if n, err := domainRegistrar.RunProvisioningBatch(ctx, 20); err != nil {
				log.Warn("domain registrar provisioning batch failed", "error", err)
			} else if n > 0 {
				log.Info("domain registrar provisioning batch completed", "processed", n)
			}
		})
		go runEvery(ctx, 6*time.Hour, func() {
			if n, err := domainRegistrar.PlatformSyncTLDCosts(ctx); err != nil {
				log.Warn("domain registrar TLD catalog sync failed", "error", err)
			} else {
				log.Info("domain registrar TLD catalog synced", "synced_tlds", n)
			}
		})
	}

	interval := time.Duration(cfg.Notification.WorkerIntervalSeconds) * time.Second
	if interval <= 0 {
		interval = 10 * time.Second
	}

	log.Info("starting notification worker", "interval", interval.String(), "batch_size", batchSize)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		if err := runBatch(ctx, log, worker, notificationService, batchSize); err != nil && !errors.Is(err, context.Canceled) {
			log.Error("worker batch failed", "error", err)
		}

		select {
		case <-ctx.Done():
			log.Info("notification worker stopped")
			return
		case <-ticker.C:
		}
	}
}

func buildNotificationWorker(db *database.Pool, notificationService *notificationservice.NotificationService, log *slog.Logger) *notificationconsumer.OutboxWorker {
	ruleService := notificationservice.NewNotificationRuleService()
	eventConsumer := notificationconsumer.NewNotificationEventConsumer(ruleService, notificationService)
	eventConsumer.SetLogger(log)
	outboxRepo := notificationrepo.NewOutboxRepository(db)
	worker := notificationconsumer.NewOutboxWorker(outboxRepo, eventConsumer)
	worker.SetTenantResolver(
		organizationservice.NewWorkerResolver(
			organizationrepo.NewOrganizationRepository(db),
			"notification-worker",
		),
		"notification-worker",
	)
	return worker
}

func buildNotificationService(db *database.Pool, cfg config.Config, log *slog.Logger) (*notificationservice.NotificationService, error) {
	templateRepo := notificationrepo.NewTemplateRepository(db)
	logRepo := notificationrepo.NewNotificationLogRepository(db)
	preferenceRepo := notificationrepo.NewPreferenceRepository(db)
	renderer := notificationtemplate.NewRenderer(notificationtemplate.NewVariableRegistry())
	mailsenderRepo := mailsender.NewRepository(db.Pool)
	mailsenderResolver := mailsender.NewResolver(mailsenderRepo, mail.NewMailerFromConfig(cfg.Mail), cfg.App.Secret, cfg.Mail.MailboxAllowPrivateHosts)

	emailLayout, err := notificationtemplate.NewEmailLayout(app.EmailBrandFromConfig(cfg))
	if err != nil {
		return nil, fmt.Errorf("build email layout: %w", err)
	}

	return notificationservice.NewNotificationService(
		templateRepo,
		logRepo,
		preferenceRepo,
		renderer,
		notificationdispatcher.NewEmailDispatcher(
			mail.NewMailerFromConfig(cfg.Mail),
			notificationdispatcher.WithSenderResolver(mailsenderResolver),
			notificationdispatcher.WithEmailLayout(emailLayout),
		),
		notificationdispatcher.NewWhatsAppDispatcher(app.NewWhatsAppNotificationClient(cfg, db, log)),
	), nil
}

func runBatch(
	ctx context.Context,
	log *slog.Logger,
	worker *notificationconsumer.OutboxWorker,
	notificationService *notificationservice.NotificationService,
	batchSize int,
) error {
	results, err := worker.RunOnce(ctx, batchSize)
	if err != nil {
		return err
	}
	if len(results) > 0 {
		log.Info("processed notification outbox events", "count", len(results))
	}

	retried, err := notificationService.RetryDue(ctx, batchSize)
	if err != nil {
		return err
	}
	if len(retried) > 0 {
		log.Info("processed notification retry logs", "count", len(retried))
	}

	return nil
}

// buildWhatsAppReconciler returns nil when WAHA is not configured, so the
// worker keeps running notification batches only.
func buildWhatsAppReconciler(db *database.Pool, cfg config.Config, log *slog.Logger) *whatsappservice.StatusReconciler {
	if app.NewWAHAProvider(cfg.WhatsApp) == nil {
		return nil
	}
	return whatsappservice.NewStatusReconciler(
		whatsapprepo.NewDirectoryRepository(db),
		app.NewWhatsAppWorkerResolver(db),
		app.NewWhatsAppSessionService(cfg, db, nil, log),
		log,
	)
}

func runWhatsAppReconcile(ctx context.Context, log *slog.Logger, reconciler *whatsappservice.StatusReconciler) {
	result, err := reconciler.RunOnce(ctx)
	if err != nil && !errors.Is(err, context.Canceled) {
		log.Error("whatsapp reconcile failed", "error", err)
		return
	}
	if result.Checked > 0 {
		log.Info("reconciled whatsapp sessions", "checked", result.Checked, "failed", result.Failed)
	}
}

const whatsappInboundBatchSize = 50

func runWhatsAppInbound(ctx context.Context, log *slog.Logger, processor *whatsappservice.InboundProcessor) {
	result, err := processor.RunOnce(ctx, whatsappInboundBatchSize)
	if err != nil && !errors.Is(err, context.Canceled) {
		log.Error("whatsapp inbound batch failed", "error", err)
		return
	}
	if result.Claimed > 0 {
		log.Info("processed whatsapp webhook events", "claimed", result.Claimed, "processed", result.Processed, "failed", result.Failed)
	}
}

// receivableOverdueInterval: jatuh tempo dihitung per hari WIB, jadi cek per jam sudah cukup.
const receivableOverdueInterval = time.Hour

func runReceivableOverdue(ctx context.Context, log *slog.Logger, runner *receivableservice.OverdueRunner) {
	result, err := runner.RunOnce(ctx)
	if err != nil && !errors.Is(err, context.Canceled) {
		log.Error("receivable overdue run failed", "error", err)
		return
	}
	if result.Marked > 0 || result.Failed > 0 {
		log.Info("marked overdue invoices", "organizations", result.Checked, "marked", result.Marked, "failed", result.Failed)
	}
}

// receivableBillingRunInterval: tanggal tagih dihitung per hari WIB; per jam cukup, dan run idempoten.
const receivableBillingRunInterval = time.Hour

func runReceivableBillingRun(ctx context.Context, log *slog.Logger, runner *receivableservice.BillingRunner) {
	result, err := runner.RunOnce(ctx)
	if err != nil && !errors.Is(err, context.Canceled) {
		log.Error("receivable billing run failed", "error", err)
		return
	}
	log.Info("receivable billing run", "organizations", result.Checked, "invoices", result.Invoices,
		"advanced", result.Advanced, "ended", result.Ended, "failed", result.Failed)
}

// selfServeSuspendInterval: batas grace dihitung per hari WIB; per jam cukup, dan run idempoten.
const selfServeSuspendInterval = time.Hour

func runSelfServeSuspend(ctx context.Context, log *slog.Logger, runner *app.SelfServeSuspendRunner) {
	result, err := runner.RunOnce(ctx)
	if err != nil && !errors.Is(err, context.Canceled) {
		log.Error("self-serve suspend run failed", "error", err)
	}
	log.Info("self-serve suspend", "checked", result.Checked, "suspended", result.Suspended, "skipped", result.Skipped)
}

// mikrotikIsolationInterval: due tasks (restore backoff starts at 30s) are only
// claimed on a tick, and the reconciler is the retry path after a failed task,
// so the tick is short; it is also the floor of every task backoff.
const mikrotikIsolationInterval = 2 * time.Minute

// runMikrotikIsolation logs counts only (never customer data), and only when
// something happened.
func runMikrotikIsolation(ctx context.Context, log *slog.Logger, runner *app.MikrotikIsolationRunner) {
	result, err := runner.RunOnce(ctx)
	if err != nil && !errors.Is(err, context.Canceled) {
		log.Error("mikrotik isolation run failed", "error", err)
		return
	}
	if result.Active() {
		log.Info("mikrotik isolation run", "organizations", result.Organizations, "skipped", result.Skipped,
			"failed", result.Failed, "accounts", result.Accounts, "accounts_failed", result.AccountsFailed,
			"tasks_done", result.Tasks.Done, "tasks_retried", result.Tasks.Retried, "tasks_failed", result.Tasks.Failed,
			"tasks_cancelled", result.Tasks.Cancelled, "tasks_skipped", result.Tasks.Skipped)
	}
}

func runMailSync(ctx context.Context, log *slog.Logger, sync *mailboxservice.SyncService) {
	result, err := sync.RunOnce(ctx)
	if err != nil && !errors.Is(err, context.Canceled) {
		log.Error("mail sync failed", "error", err)
		return
	}
	if result.Checked > 0 {
		log.Info("synced mailboxes", "checked", result.Checked, "synced", result.Synced, "failed", result.Failed)
	}
}

const (
	socialMediaProcessorInterval = 5 * time.Second
	// socialMediaDrainMax bounds one tick so other ticks are not starved.
	socialMediaDrainMax        = 20
	socialMediaJanitorInterval = time.Hour
	socialPartitionInterval    = 24 * time.Hour
	// socialStorageAlertInterval: the email itself is deduped per threshold per WIB day in the DB.
	socialStorageAlertInterval = 15 * time.Minute
)

// runSocialMediaProcessor drains up to socialMediaDrainMax media objects per tick.
func runSocialMediaProcessor(ctx context.Context, log *slog.Logger, processor *socialservice.MediaProcessor) {
	for i := 0; i < socialMediaDrainMax; i++ {
		processed, err := processor.RunOnce(ctx)
		if err != nil {
			if !errors.Is(err, context.Canceled) {
				log.Error("social media processor failed", "error", err)
			}
			return
		}
		if !processed {
			return
		}
	}
}

// runSocialMediaQuarantine drains up to socialMediaDrainMax quarantine jobs per tick.
func runSocialMediaQuarantine(ctx context.Context, log *slog.Logger, quarantiner *socialservice.MediaQuarantiner) {
	for i := 0; i < socialMediaDrainMax; i++ {
		handled, err := quarantiner.RunOnce(ctx)
		if err != nil {
			if !errors.Is(err, context.Canceled) {
				log.Error("social media quarantine failed", "error", err)
			}
			return
		}
		if !handled {
			return
		}
	}
}

// runSocialStorageAlert warns the super admins at 80%/90% of the media cap (deduped per day in the DB).
func runSocialStorageAlert(ctx context.Context, log *slog.Logger, alerter *socialservice.StorageAlerter) {
	if alerter == nil {
		return
	}
	if err := alerter.RunOnce(ctx, time.Now()); err != nil && !errors.Is(err, context.Canceled) {
		log.Error("social storage alert failed", "error", err)
	}
}

func runSocialMediaJanitor(ctx context.Context, log *slog.Logger, janitor *socialservice.MediaJanitor) {
	if err := janitor.RunOnce(ctx); err != nil && !errors.Is(err, context.Canceled) {
		log.Error("social media janitor failed", "error", err)
	}
}

func runSocialPartitions(ctx context.Context, log *slog.Logger, events *socialservice.EventService) {
	created, dropped, err := events.MaintainPartitions(ctx)
	if err != nil && !errors.Is(err, context.Canceled) {
		log.Error("social partition maintenance failed", "error", err)
	}
	if len(created) > 0 || len(dropped) > 0 {
		log.Info("social partition maintenance", "created", created, "dropped", dropped)
	}
}

// billingRemindersInterval: reminders are per WIB day and deduped per user and invoice.
const billingRemindersInterval = 15 * time.Minute

func runBillingReminders(ctx context.Context, log *slog.Logger, reminders *app.BillingReminderRunner) {
	if err := reminders.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
		log.Error("billing reminders failed", "error", err)
	}
}

// runEvery calls fn immediately and then on every tick until ctx is done.
func runEvery(ctx context.Context, interval time.Duration, fn func()) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		fn()
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
