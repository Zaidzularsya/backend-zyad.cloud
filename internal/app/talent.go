package app

import (
	"context"
	"fmt"
	"strings"
	"time"

	"zyad.cloud/internal/config"
	"zyad.cloud/internal/core/notification/mailsender"
	permissionmiddleware "zyad.cloud/internal/core/permission/middleware"
	talenthandler "zyad.cloud/internal/modules/talent/handler"
	talentrepo "zyad.cloud/internal/modules/talent/repository"
	talentservice "zyad.cloud/internal/modules/talent/service"
	"zyad.cloud/internal/platform/database"
	"zyad.cloud/internal/platform/mail"
	"zyad.cloud/internal/platform/storage"
)

const talentEmailTimeout = 8 * time.Second

type talentStatusEmailAdapter struct {
	senders billingSenderResolver
}

func (a talentStatusEmailAdapter) SendStatusUpdate(ctx context.Context, in talentservice.StatusEmailInput) error {
	if a.senders == nil {
		return nil
	}
	resolved := a.senders.Resolve(ctx, mailsender.CategoryInfo)
	if resolved.Mailer == nil {
		return fmt.Errorf("platform mail sender is not configured")
	}
	subject, body := talentservice.BuildStatusEmailText(in)
	sendCtx, cancel := context.WithTimeout(ctx, talentEmailTimeout)
	defer cancel()
	_, err := resolved.Mailer.Send(sendCtx, mail.Message{
		To:          in.To,
		Subject:     subject,
		Body:        body,
		From:        resolved.From,
		FromName:    resolved.FromName,
		ReplyTo:     resolved.ReplyTo,
		ReplyToName: resolved.ReplyToName,
	})
	return err
}

func buildTalentPortalURL(cfg config.Config) string {
	primary := strings.TrimSpace(cfg.MultiTenant.PlatformPrimaryDomain)
	if primary != "" {
		scheme := "https"
		if strings.HasPrefix(strings.ToLower(cfg.App.FrontendURL), "http://") {
			scheme = "http"
		}
		return scheme + "://talent." + primary
	}
	return strings.TrimRight(cfg.App.FrontendURL, "/")
}

func buildTalentHandler(
	cfg config.Config,
	db *database.Pool,
	senders billingSenderResolver,
	checker permissionmiddleware.PermissionChecker,
	mediaStorage storage.MediaStorage,
) *talenthandler.Handler {
	repo := talentrepo.NewPostgresRepository(db)
	svc := talentservice.New(repo, talentStatusEmailAdapter{senders: senders}, buildTalentPortalURL(cfg))
	if docStore, ok := mediaStorage.(talentservice.DocumentStorage); ok {
		svc.SetDocumentStorage(docStore)
	}
	return talenthandler.New(svc, checker)
}
