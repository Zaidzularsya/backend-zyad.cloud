package app

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	notificationdomain "zyad.cloud/internal/core/notification/domain"
	notificationpublisher "zyad.cloud/internal/core/notification/publisher"
	socialservice "zyad.cloud/internal/modules/social/service"
	"zyad.cloud/internal/platform/database"
)

// eventSocialModerationPostHidden is also the notification template code.
const eventSocialModerationPostHidden = "social.moderation_post_hidden"

// socialModerationNotifier implements socialservice.ModerationNotifier: it
// queues the auto-hide email for every active super admin (global role
// assignment, user_roles.organization_id IS NULL) through the notification outbox.
type socialModerationNotifier struct {
	db          *database.Pool
	publisher   notificationPublisher
	appName     string
	frontendURL string
	locale      string
	maxAttempts int
}

var _ socialservice.ModerationNotifier = socialModerationNotifier{}

type socialSuperAdmin struct{ id, name, email string }

func (n socialModerationNotifier) superAdmins(ctx context.Context) ([]socialSuperAdmin, error) {
	rows, err := n.db.Query(ctx, `
		SELECT DISTINCT u.id::text, u.name, u.email
		FROM users u
		JOIN user_roles ur ON ur.user_id = u.id AND ur.organization_id IS NULL
		JOIN roles r ON r.id = ur.role_id AND r.slug = 'super_admin'
		WHERE u.status = 'active' AND u.deleted_at IS NULL AND btrim(COALESCE(u.email, '')) <> ''
		ORDER BY u.id::text`)
	if err != nil {
		return nil, fmt.Errorf("list super admins: %w", err)
	}
	defer rows.Close()
	var out []socialSuperAdmin
	for rows.Next() {
		var a socialSuperAdmin
		if err := rows.Scan(&a.id, &a.name, &a.email); err != nil {
			return nil, fmt.Errorf("scan super admin: %w", err)
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (n socialModerationNotifier) PostAutoHidden(ctx context.Context, postID, excerpt string, reportCount int) error {
	if n.publisher == nil {
		return errors.New("social: notification publisher is not configured")
	}
	admins, err := n.superAdmins(ctx)
	if err != nil {
		return err
	}
	appName := strings.TrimSpace(n.appName)
	if appName == "" {
		appName = "Zyad Cloud"
	}
	reviewURL := strings.TrimRight(n.frontendURL, "/") + "/platform/social-moderation?target=post:" + postID
	var errs []error
	for _, a := range admins {
		_, err := n.publisher.Publish(ctx, notificationpublisher.Event{
			Type:      eventSocialModerationPostHidden,
			UserID:    a.id,
			Recipient: notificationdomain.NotificationRecipient{Type: "user", UserID: a.id, Name: a.name, Email: a.email},
			Payload: map[string]any{
				"app_name":     appName,
				"post_excerpt": excerpt,
				"report_count": strconv.Itoa(reportCount),
				"review_url":   reviewURL,
			},
			Locale:      n.locale,
			MaxAttempts: n.maxAttempts,
		})
		if err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
