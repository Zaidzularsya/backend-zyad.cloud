//go:build integration

package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	coreauth "zyad.cloud/internal/core/auth"
	"zyad.cloud/internal/modules/user/service"
	"zyad.cloud/internal/platform/database"
	"zyad.cloud/internal/platform/database/testutil"
)

func TestAuthRepositoryCompletePasswordResetIntegration(t *testing.T) {
	db := testutil.OpenTestDatabase(t)
	repo := NewAuthRepository(db)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	suffix := time.Now().UnixNano()
	email := fmt.Sprintf("reset-%d@example.test", suffix)
	username := fmt.Sprintf("reset-%d", suffix)
	oldPasswordHash, err := coreauth.HashPassword("old-secret-password")
	if err != nil {
		t.Fatalf("hash old password: %v", err)
	}

	var userID string
	err = db.QueryRow(ctx, `
		INSERT INTO users (name, email, username, password_hash, status)
		VALUES ('Reset Test', $1, $2, $3, 'active')
		RETURNING id
	`, email, username, oldPasswordHash).Scan(&userID)
	if err != nil {
		t.Fatalf("insert user: %v", err)
	}
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cleanupCancel()
		if _, err := db.Exec(cleanupCtx, `DELETE FROM users WHERE id = $1`, userID); err != nil {
			t.Errorf("cleanup user: %v", err)
		}
	})

	expiresAt := time.Now().UTC().Add(time.Hour)
	var sessionID string
	err = db.QueryRow(ctx, `
		INSERT INTO sessions (user_id, refresh_token_hash, expires_at)
		VALUES ($1, $2, $3)
		RETURNING id
	`, userID, fmt.Sprintf("session-hash-%d", suffix), expiresAt).Scan(&sessionID)
	if err != nil {
		t.Fatalf("insert session: %v", err)
	}
	if _, err := db.Exec(ctx, `
		INSERT INTO refresh_tokens (session_id, user_id, token_hash, expires_at)
		VALUES ($1, $2, $3, $4)
	`, sessionID, userID, fmt.Sprintf("refresh-hash-%d", suffix), expiresAt); err != nil {
		t.Fatalf("insert refresh token: %v", err)
	}

	resetTokenHash := fmt.Sprintf("reset-hash-%d", suffix)
	if _, err := db.Exec(ctx, `
		INSERT INTO password_reset_tokens (user_id, token_hash, expires_at)
		VALUES ($1, $2, $3)
	`, userID, resetTokenHash, expiresAt); err != nil {
		t.Fatalf("insert reset token: %v", err)
	}

	newPasswordHash, err := coreauth.HashPassword("new-secret-password")
	if err != nil {
		t.Fatalf("hash new password: %v", err)
	}
	usedAt := time.Now().UTC()
	user, err := repo.CompletePasswordReset(ctx, resetTokenHash, newPasswordHash, usedAt)
	if err != nil {
		t.Fatalf("complete password reset: %v", err)
	}
	if user.ID != userID || user.Email != email {
		t.Fatalf("completed user = %#v", user)
	}

	var storedPasswordHash string
	var tokenUsed bool
	var sessionRevoked bool
	var refreshRevoked bool
	err = db.QueryRow(ctx, `
		SELECT
			u.password_hash,
			prt.used_at IS NOT NULL,
			s.revoked_at IS NOT NULL,
			rt.revoked_at IS NOT NULL
		FROM users u
		JOIN password_reset_tokens prt ON prt.user_id = u.id
		JOIN sessions s ON s.user_id = u.id
		JOIN refresh_tokens rt ON rt.session_id = s.id
		WHERE u.id = $1 AND prt.token_hash = $2
	`, userID, resetTokenHash).Scan(
		&storedPasswordHash,
		&tokenUsed,
		&sessionRevoked,
		&refreshRevoked,
	)
	if err != nil {
		t.Fatalf("verify password reset: %v", err)
	}
	if !coreauth.VerifyPassword("new-secret-password", storedPasswordHash) {
		t.Fatal("new password hash was not stored")
	}
	if !tokenUsed || !sessionRevoked || !refreshRevoked {
		t.Fatalf("token/session state = used:%v session_revoked:%v refresh_revoked:%v", tokenUsed, sessionRevoked, refreshRevoked)
	}

	_, err = repo.CompletePasswordReset(ctx, resetTokenHash, newPasswordHash, usedAt.Add(time.Second))
	if !errors.Is(err, service.ErrPasswordResetTokenNotFound) {
		t.Fatalf("second reset error = %v, want ErrPasswordResetTokenNotFound", err)
	}
}

func TestAuthRepositoryChangePasswordIntegration(t *testing.T) {
	db := testutil.OpenTestDatabase(t)
	repo := NewAuthRepository(db)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	suffix := time.Now().UnixNano()
	email := fmt.Sprintf("change-%d@example.test", suffix)
	username := fmt.Sprintf("change-%d", suffix)
	oldPasswordHash, err := coreauth.HashPassword("old-secret-password")
	if err != nil {
		t.Fatalf("hash old password: %v", err)
	}

	var userID string
	err = db.QueryRow(ctx, `
		INSERT INTO users (name, email, username, password_hash, status)
		VALUES ('Change Test', $1, $2, $3, 'active')
		RETURNING id
	`, email, username, oldPasswordHash).Scan(&userID)
	if err != nil {
		t.Fatalf("insert user: %v", err)
	}
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cleanupCancel()
		if _, err := db.Exec(cleanupCtx, `DELETE FROM users WHERE id = $1`, userID); err != nil {
			t.Errorf("cleanup user: %v", err)
		}
	})

	expiresAt := time.Now().UTC().Add(time.Hour)
	currentSessionID := insertAuthSession(t, ctx, db, userID, fmt.Sprintf("current-%d", suffix), expiresAt)
	otherSessionID := insertAuthSession(t, ctx, db, userID, fmt.Sprintf("other-%d", suffix), expiresAt)

	newPasswordHash, err := coreauth.HashPassword("new-secret-password")
	if err != nil {
		t.Fatalf("hash new password: %v", err)
	}
	changedAt := time.Now().UTC()
	if err := repo.ChangePassword(ctx, service.PasswordChange{
		UserID:             userID,
		CurrentSessionID:   currentSessionID,
		PasswordHash:       newPasswordHash,
		LogoutOtherDevices: true,
		ChangedAt:          changedAt,
		IPAddress:          "127.0.0.1",
		UserAgent:          "integration-test",
	}); err != nil {
		t.Fatalf("change password: %v", err)
	}

	var storedPasswordHash string
	var currentSessionRevoked bool
	var currentRefreshRevoked bool
	var otherSessionRevoked bool
	var otherRefreshRevoked bool
	var auditCount int
	err = db.QueryRow(ctx, `
		SELECT
			u.password_hash,
			current_s.revoked_at IS NOT NULL,
			current_rt.revoked_at IS NOT NULL,
			other_s.revoked_at IS NOT NULL,
			other_rt.revoked_at IS NOT NULL,
			(
				SELECT count(*)
				FROM audit_logs
				WHERE actor_user_id = u.id
					AND event = 'password_changed'
			)
		FROM users u
		JOIN sessions current_s ON current_s.id = $2
		JOIN refresh_tokens current_rt ON current_rt.session_id = current_s.id
		JOIN sessions other_s ON other_s.id = $3
		JOIN refresh_tokens other_rt ON other_rt.session_id = other_s.id
		WHERE u.id = $1
	`, userID, currentSessionID, otherSessionID).Scan(
		&storedPasswordHash,
		&currentSessionRevoked,
		&currentRefreshRevoked,
		&otherSessionRevoked,
		&otherRefreshRevoked,
		&auditCount,
	)
	if err != nil {
		t.Fatalf("verify password change: %v", err)
	}
	if !coreauth.VerifyPassword("new-secret-password", storedPasswordHash) {
		t.Fatal("new password hash was not stored")
	}
	if currentSessionRevoked || currentRefreshRevoked {
		t.Fatal("current session and refresh token must remain active")
	}
	if !otherSessionRevoked || !otherRefreshRevoked {
		t.Fatal("other session and refresh token must be revoked")
	}
	if auditCount != 1 {
		t.Fatalf("audit count = %d, want 1", auditCount)
	}
}

func insertAuthSession(
	t *testing.T,
	ctx context.Context,
	db *database.Pool,
	userID string,
	tokenHash string,
	expiresAt time.Time,
) string {
	t.Helper()

	var sessionID string
	if err := db.QueryRow(ctx, `
		INSERT INTO sessions (user_id, refresh_token_hash, expires_at)
		VALUES ($1, $2, $3)
		RETURNING id
	`, userID, tokenHash, expiresAt).Scan(&sessionID); err != nil {
		t.Fatalf("insert session: %v", err)
	}
	if _, err := db.Exec(ctx, `
		INSERT INTO refresh_tokens (session_id, user_id, token_hash, expires_at)
		VALUES ($1, $2, $3, $4)
	`, sessionID, userID, "refresh-"+tokenHash, expiresAt); err != nil {
		t.Fatalf("insert refresh token: %v", err)
	}
	return sessionID
}

func TestAuthRepositoryPermissionSlugsReturnsGlobalScopeOnlyIntegration(t *testing.T) {
	db := testutil.OpenTestDatabase(t)
	repo := NewAuthRepository(db)
	ctx := context.Background()
	suffix := time.Now().UnixNano()

	var userID string
	if err := db.QueryRow(ctx, `
		INSERT INTO users (name, email, status)
		VALUES ('Permission Scope Auth User', $1, 'active')
		RETURNING id
	`, fmt.Sprintf("auth-permission-scope-%d@example.test", suffix)).Scan(&userID); err != nil {
		t.Fatalf("create user: %v", err)
	}
	var organizationID string
	if err := db.QueryRow(ctx, `
		INSERT INTO organizations (type, slug, name, status, data_placement)
		VALUES ('customer', $1, 'Auth Permission Scope', 'active', 'shared')
		RETURNING id
	`, fmt.Sprintf("auth-permission-scope-%d", suffix)).Scan(&organizationID); err != nil {
		t.Fatalf("create organization: %v", err)
	}

	globalSlug := fmt.Sprintf("global.scope.%d", suffix)
	organizationSlug := fmt.Sprintf("organization.scope.%d", suffix)
	var globalPermissionID string
	var organizationPermissionID string
	if err := db.QueryRow(ctx, `
		INSERT INTO permissions (permission_name, name, slug, module, action)
		VALUES ($1, $1, $1, 'global', 'scope')
		RETURNING id
	`, globalSlug).Scan(&globalPermissionID); err != nil {
		t.Fatalf("create global permission: %v", err)
	}
	if err := db.QueryRow(ctx, `
		INSERT INTO permissions (permission_name, name, slug, module, action)
		VALUES ($1, $1, $1, 'organization', 'scope')
		RETURNING id
	`, organizationSlug).Scan(&organizationPermissionID); err != nil {
		t.Fatalf("create organization permission: %v", err)
	}

	var globalRoleID string
	var organizationRoleID string
	if err := db.QueryRow(ctx, `
		INSERT INTO roles (role_name, slug)
		VALUES ($1, $1)
		RETURNING id
	`, fmt.Sprintf("global-scope-%d", suffix)).Scan(&globalRoleID); err != nil {
		t.Fatalf("create global role: %v", err)
	}
	if err := db.QueryRow(ctx, `
		INSERT INTO roles (role_name, slug)
		VALUES ($1, $1)
		RETURNING id
	`, fmt.Sprintf("organization-scope-%d", suffix)).Scan(&organizationRoleID); err != nil {
		t.Fatalf("create organization role: %v", err)
	}
	if _, err := db.Exec(ctx, `
		INSERT INTO role_permissions (role_id, permission_id, scope)
		VALUES ($1, $2, 'all'), ($3, $4, 'organization')
	`, globalRoleID, globalPermissionID,
		organizationRoleID, organizationPermissionID); err != nil {
		t.Fatalf("assign role permissions: %v", err)
	}
	if _, err := db.Exec(ctx, `
		INSERT INTO user_roles (user_id, role_id, organization_id)
		VALUES ($1, $2, NULL), ($1, $3, $4)
	`, userID, globalRoleID, organizationRoleID, organizationID); err != nil {
		t.Fatalf("assign user roles: %v", err)
	}

	t.Cleanup(func() {
		cleanupCtx := context.Background()
		_, _ = db.Exec(cleanupCtx, `DELETE FROM user_roles WHERE user_id = $1`, userID)
		_, _ = db.Exec(cleanupCtx, `DELETE FROM roles WHERE id IN ($1, $2)`, globalRoleID, organizationRoleID)
		_, _ = db.Exec(cleanupCtx, `DELETE FROM permissions WHERE id IN ($1, $2)`, globalPermissionID, organizationPermissionID)
		_, _ = db.Exec(cleanupCtx, `DELETE FROM organizations WHERE id = $1`, organizationID)
		_, _ = db.Exec(cleanupCtx, `DELETE FROM users WHERE id = $1`, userID)
	})

	permissions, err := repo.permissionSlugs(ctx, userID)
	if err != nil {
		t.Fatalf("permissionSlugs() error = %v", err)
	}
	if len(permissions) != 1 || permissions[0] != globalSlug {
		t.Fatalf("permissionSlugs() = %#v, want [%s]", permissions, globalSlug)
	}
}

func TestAuthRepositoryEmailVerificationIntegration(t *testing.T) {
	db := testutil.OpenTestDatabase(t)
	repo := NewAuthRepository(db)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	suffix := time.Now().UnixNano()
	email := fmt.Sprintf("verify-%d@example.test", suffix)
	username := fmt.Sprintf("verify-%d", suffix)

	var userID string
	err := db.QueryRow(ctx, `
		INSERT INTO users (name, email, username, status)
		VALUES ('Pending User', $1, $2, 'pending')
		RETURNING id
	`, email, username).Scan(&userID)
	if err != nil {
		t.Fatalf("insert user: %v", err)
	}
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cleanupCancel()
		_, _ = db.Exec(cleanupCtx, `DELETE FROM users WHERE id = $1`, userID)
	})

	targetUser, err := repo.FindEmailVerificationUserByEmail(ctx, email)
	if err != nil {
		t.Fatalf("FindEmailVerificationUserByEmail: %v", err)
	}
	if targetUser.ID != userID || targetUser.Status != "pending" || targetUser.EmailVerifiedAt != nil {
		t.Fatalf("unexpected target user details: %+v", targetUser)
	}

	tokenHash := fmt.Sprintf("token-hash-%d", suffix)
	expiresAt := time.Now().UTC().Add(time.Hour)
	err = repo.CreateEmailVerificationToken(ctx, service.NewEmailVerificationToken{
		UserID:    userID,
		Email:     email,
		TokenHash: tokenHash,
		ExpiresAt: expiresAt,
	})
	if err != nil {
		t.Fatalf("CreateEmailVerificationToken: %v", err)
	}

	tokenObj, err := repo.FindEmailVerificationTokenByHash(ctx, tokenHash)
	if err != nil {
		t.Fatalf("FindEmailVerificationTokenByHash: %v", err)
	}
	if tokenObj.UserID != userID || tokenObj.Email != email || tokenObj.UsedAt != nil {
		t.Fatalf("unexpected token details: %+v", tokenObj)
	}

	verifiedAt := time.Now().UTC()
	verifyUser, err := repo.CompleteEmailVerification(ctx, tokenHash, verifiedAt)
	if err != nil {
		t.Fatalf("CompleteEmailVerification: %v", err)
	}
	if verifyUser.ID != userID || verifyUser.Email != email {
		t.Fatalf("unexpected verified user: %+v", verifyUser)
	}

	var status string
	var emailVerifiedAt sql.NullTime
	var tokenUsedAt sql.NullTime
	err = db.QueryRow(ctx, `
		SELECT u.status, u.email_verified_at, evt.used_at
		FROM users u
		JOIN email_verification_tokens evt ON evt.user_id = u.id
		WHERE u.id = $1 AND evt.token_hash = $2
	`, userID, tokenHash).Scan(&status, &emailVerifiedAt, &tokenUsedAt)
	if err != nil {
		t.Fatalf("query updated details: %v", err)
	}

	if status != "active" {
		t.Fatalf("expected status 'active', got %q", status)
	}
	if !emailVerifiedAt.Valid || !tokenUsedAt.Valid {
		t.Fatalf("expected valid email_verified_at and token used_at, got %v and %v", emailVerifiedAt.Valid, tokenUsedAt.Valid)
	}
}

func TestTakeOverUnverifiedForGoogleRevokesSessionsAndPassword(t *testing.T) {
	db := testutil.OpenTestDatabase(t)
	repo := NewAuthRepository(db)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	suffix := time.Now().UnixNano()
	email := fmt.Sprintf("takeover-%d@example.test", suffix)
	username := fmt.Sprintf("takeover-%d", suffix)
	subject := fmt.Sprintf("google-sub-takeover-%d", suffix)

	var userID string
	if err := db.QueryRow(ctx, `
		INSERT INTO users (name, email, username, password_hash, status)
		VALUES ('Squatted', $1, $2, 'attacker-password-hash', 'active')
		RETURNING id
	`, email, username).Scan(&userID); err != nil {
		t.Fatalf("insert user: %v", err)
	}
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cleanupCancel()
		_, _ = db.Exec(cleanupCtx, `DELETE FROM users WHERE id = $1`, userID)
	})
	for i := 0; i < 2; i++ {
		if _, err := db.Exec(ctx, `
			INSERT INTO sessions (user_id, refresh_token_hash, expires_at)
			VALUES ($1, $2, now() + interval '1 day')
		`, userID, fmt.Sprintf("takeover-refresh-%d-%d", suffix, i)); err != nil {
			t.Fatalf("insert session: %v", err)
		}
	}

	verifiedAt := time.Now().UTC().Truncate(time.Second)
	user, err := repo.TakeOverUnverifiedForGoogle(ctx, service.GoogleIdentityLink{
		UserID:         userID,
		ProviderUserID: subject,
		ProviderEmail:  email,
		VerifiedAt:     verifiedAt,
	})
	if err != nil {
		t.Fatalf("TakeOverUnverifiedForGoogle: %v", err)
	}
	if user.ID != userID || user.EmailVerifiedAt == nil {
		t.Fatalf("unexpected user: %+v", user)
	}

	var passwordIsNull bool
	var emailVerifiedAt sql.NullTime
	if err := db.QueryRow(ctx, `
		SELECT password_hash IS NULL, email_verified_at FROM users WHERE id = $1
	`, userID).Scan(&passwordIsNull, &emailVerifiedAt); err != nil {
		t.Fatalf("query user: %v", err)
	}
	if !passwordIsNull {
		t.Fatal("expected password_hash to be NULL after takeover")
	}
	if !emailVerifiedAt.Valid {
		t.Fatal("expected email_verified_at to be set after takeover")
	}

	var activeSessions int
	if err := db.QueryRow(ctx, `
		SELECT count(*) FROM sessions WHERE user_id = $1 AND revoked_at IS NULL
	`, userID).Scan(&activeSessions); err != nil {
		t.Fatalf("count sessions: %v", err)
	}
	if activeSessions != 0 {
		t.Fatalf("expected all sessions revoked, %d still active", activeSessions)
	}

	var identityCount, auditCount int
	if err := db.QueryRow(ctx, `
		SELECT count(*) FROM auth_identities WHERE user_id = $1 AND provider = 'google' AND provider_user_id = $2
	`, userID, subject).Scan(&identityCount); err != nil {
		t.Fatalf("count identities: %v", err)
	}
	if identityCount != 1 {
		t.Fatalf("expected 1 google identity, got %d", identityCount)
	}
	if err := db.QueryRow(ctx, `
		SELECT count(*) FROM audit_logs WHERE target_user_id = $1 AND event = 'google_unverified_takeover'
	`, userID).Scan(&auditCount); err != nil {
		t.Fatalf("count audit: %v", err)
	}
	if auditCount != 1 {
		t.Fatalf("expected 1 takeover audit row, got %d", auditCount)
	}
}

// /auth/me harus memakai org efektif yang sama dengan resolver request: bila
// sessions.active_organization_id kosong dan user punya tepat satu membership aktif,
// permission role org tetap dikembalikan (FE memakainya untuk can()).
func TestAuthRepositoryActiveOrganizationPermissionSlugsFallbackIntegration(t *testing.T) {
	db := testutil.OpenTestDatabase(t)
	repo := NewAuthRepository(db)
	ctx := context.Background()
	suffix := time.Now().UnixNano()

	var userID, permissionID, roleID string
	if err := db.QueryRow(ctx, `
		INSERT INTO users (name, email, status)
		VALUES ('Active Org Fallback', $1, 'active')
		RETURNING id
	`, fmt.Sprintf("active-org-fallback-%d@example.test", suffix)).Scan(&userID); err != nil {
		t.Fatalf("create user: %v", err)
	}
	slug := fmt.Sprintf("fallback.perm.%d", suffix)
	if err := db.QueryRow(ctx, `
		INSERT INTO permissions (permission_name, name, slug, module, action)
		VALUES ($1, $1, $1, 'fallback', 'perm')
		RETURNING id
	`, slug).Scan(&permissionID); err != nil {
		t.Fatalf("create permission: %v", err)
	}
	if err := db.QueryRow(ctx, `
		INSERT INTO roles (role_name, slug) VALUES ($1, $1) RETURNING id
	`, fmt.Sprintf("fallback-role-%d", suffix)).Scan(&roleID); err != nil {
		t.Fatalf("create role: %v", err)
	}
	if _, err := db.Exec(ctx, `
		INSERT INTO role_permissions (role_id, permission_id, scope) VALUES ($1, $2, 'organization')
	`, roleID, permissionID); err != nil {
		t.Fatalf("assign role permission: %v", err)
	}

	var orgIDs []string
	newOrg := func(label, status string) string {
		var id string
		if err := db.QueryRow(ctx, `
			INSERT INTO organizations (type, slug, name, status, data_placement)
			VALUES ('customer', $1, $2, $3, 'shared')
			RETURNING id
		`, fmt.Sprintf("fallback-%s-%d", label, suffix), "Fallback "+label, status).Scan(&id); err != nil {
			t.Fatalf("create organization %s: %v", label, err)
		}
		orgIDs = append(orgIDs, id)
		return id
	}
	orgA := newOrg("a", "active")
	orgB := newOrg("b", "active")
	t.Cleanup(func() {
		c := context.Background()
		_, _ = db.Exec(c, `DELETE FROM sessions WHERE user_id = $1`, userID)
		_, _ = db.Exec(c, `DELETE FROM user_roles WHERE user_id = $1`, userID)
		_, _ = db.Exec(c, `DELETE FROM organization_memberships WHERE user_id = $1`, userID)
		_, _ = db.Exec(c, `DELETE FROM roles WHERE id = $1`, roleID)
		_, _ = db.Exec(c, `DELETE FROM permissions WHERE id = $1`, permissionID)
		for _, id := range orgIDs {
			_, _ = db.Exec(c, `DELETE FROM organizations WHERE id = $1`, id)
		}
		_, _ = db.Exec(c, `DELETE FROM users WHERE id = $1`, userID)
	})

	if _, err := db.Exec(ctx, `
		INSERT INTO organization_memberships (organization_id, user_id, status, is_owner)
		VALUES ($1, $2, 'active', true)
	`, orgA, userID); err != nil {
		t.Fatalf("create membership: %v", err)
	}
	if _, err := db.Exec(ctx, `
		INSERT INTO user_roles (user_id, role_id, organization_id) VALUES ($1, $2, $3)
	`, userID, roleID, orgA); err != nil {
		t.Fatalf("assign user role: %v", err)
	}
	var sessionID string
	if err := db.QueryRow(ctx, `
		INSERT INTO sessions (user_id, refresh_token_hash, expires_at)
		VALUES ($1, $2, $3) RETURNING id
	`, userID, fmt.Sprintf("fallback-session-%d", suffix), time.Now().UTC().Add(time.Hour)).Scan(&sessionID); err != nil {
		t.Fatalf("create session: %v", err)
	}

	t.Run("single active membership falls back", func(t *testing.T) {
		got, err := repo.activeOrganizationPermissionSlugs(ctx, userID, sessionID)
		if err != nil {
			t.Fatalf("activeOrganizationPermissionSlugs() error = %v", err)
		}
		if len(got) != 1 || got[0] != slug {
			t.Fatalf("got %#v, want [%s]", got, slug)
		}
	})

	t.Run("multiple active memberships stay empty", func(t *testing.T) {
		if _, err := db.Exec(ctx, `
			INSERT INTO organization_memberships (organization_id, user_id, status)
			VALUES ($1, $2, 'active')
		`, orgB, userID); err != nil {
			t.Fatalf("create second membership: %v", err)
		}
		got, err := repo.activeOrganizationPermissionSlugs(ctx, userID, sessionID)
		if err != nil {
			t.Fatalf("activeOrganizationPermissionSlugs() error = %v", err)
		}
		if len(got) != 0 {
			t.Fatalf("got %#v, want empty (ambiguous org)", got)
		}
	})

	t.Run("explicit session org wins", func(t *testing.T) {
		if _, err := db.Exec(ctx, `
			UPDATE sessions s
			SET active_organization_id = m.organization_id,
				active_membership_id = m.id,
				active_membership_version = m.version
			FROM organization_memberships m
			WHERE s.id = $1 AND m.user_id = s.user_id AND m.organization_id = $2
		`, sessionID, orgA); err != nil {
			t.Fatalf("set active org: %v", err)
		}
		got, err := repo.activeOrganizationPermissionSlugs(ctx, userID, sessionID)
		if err != nil {
			t.Fatalf("activeOrganizationPermissionSlugs() error = %v", err)
		}
		if len(got) != 1 || got[0] != slug {
			t.Fatalf("got %#v, want [%s]", got, slug)
		}
	})
}

func TestCreatePasswordUserDuplicateEmail(t *testing.T) {
	db := testutil.OpenTestDatabase(t)
	repo := NewAuthRepository(db)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	suffix := time.Now().UnixNano()
	email := fmt.Sprintf("register-%d@example.test", suffix)
	registration := service.PasswordUserRegistration{
		Name:         "Register Test",
		Email:        email,
		PasswordHash: "hash",
		UsernameBase: fmt.Sprintf("register-%d", suffix),
		RoleSlug:     "member",
		CreatedAt:    time.Now().UTC(),
	}

	user, err := repo.CreatePasswordUser(ctx, registration)
	if err != nil {
		t.Fatalf("create password user: %v", err)
	}
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cleanupCancel()
		if _, err := db.Exec(cleanupCtx, `DELETE FROM users WHERE id = $1`, user.ID); err != nil {
			t.Errorf("cleanup user: %v", err)
		}
	})

	var status string
	var verifiedAt sql.NullTime
	if err := db.QueryRow(ctx, `SELECT status, email_verified_at FROM users WHERE id = $1`, user.ID).Scan(&status, &verifiedAt); err != nil {
		t.Fatalf("read user: %v", err)
	}
	if status != "active" || verifiedAt.Valid {
		t.Fatalf("status=%q verified=%v, want active/unverified", status, verifiedAt.Valid)
	}

	registration.Email = email
	registration.UsernameBase = fmt.Sprintf("register-other-%d", suffix)
	if _, err := repo.CreatePasswordUser(ctx, registration); !errors.Is(err, service.ErrEmailTaken) {
		t.Fatalf("duplicate email error = %v, want ErrEmailTaken", err)
	}
}

func TestAuthRepositoryCompleteEmailVerificationRejectsStaleEmailIntegration(t *testing.T) {
	db := testutil.OpenTestDatabase(t)
	repo := NewAuthRepository(db)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	suffix := time.Now().UnixNano()
	oldEmail := fmt.Sprintf("stale-old-%d@example.test", suffix)
	newEmail := fmt.Sprintf("stale-new-%d@example.test", suffix)
	userID := insertUnverifiedUser(ctx, t, db, oldEmail, fmt.Sprintf("stale-%d", suffix))

	tokenHash := fmt.Sprintf("stale-token-hash-%d", suffix)
	if err := repo.CreateEmailVerificationToken(ctx, service.NewEmailVerificationToken{
		UserID: userID, Email: oldEmail, TokenHash: tokenHash, ExpiresAt: time.Now().UTC().Add(time.Hour),
	}); err != nil {
		t.Fatalf("CreateEmailVerificationToken: %v", err)
	}
	// The user changes their email after the token was sent to the old address.
	if _, err := db.Exec(ctx, `UPDATE users SET email = $2 WHERE id = $1`, userID, newEmail); err != nil {
		t.Fatalf("change email: %v", err)
	}

	_, err := repo.CompleteEmailVerification(ctx, tokenHash, time.Now().UTC())
	if !errors.Is(err, service.ErrEmailVerificationTokenNotFound) {
		t.Fatalf("CompleteEmailVerification with stale email: err = %v, want ErrEmailVerificationTokenNotFound", err)
	}
	if verifiedAt := emailVerifiedAt(ctx, t, db, userID); verifiedAt.Valid {
		t.Fatal("stale token must not verify the current email")
	}
}

func TestAuthRepositoryMarkEmailVerifiedBindsEmailIntegration(t *testing.T) {
	db := testutil.OpenTestDatabase(t)
	repo := NewAuthRepository(db)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	suffix := time.Now().UnixNano()
	email := fmt.Sprintf("mark-%d@example.test", suffix)
	userID := insertUnverifiedUser(ctx, t, db, email, fmt.Sprintf("mark-%d", suffix))

	// A different address leaves the user unverified.
	if err := repo.MarkEmailVerified(ctx, userID, "someone-else@example.test", time.Now().UTC()); err != nil {
		t.Fatalf("MarkEmailVerified other email: %v", err)
	}
	if emailVerifiedAt(ctx, t, db, userID).Valid {
		t.Fatal("a different email must not verify the user")
	}

	// The current address (case and spaces ignored) verifies and activates.
	first := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	if err := repo.MarkEmailVerified(ctx, userID, "  "+strings.ToUpper(email)+" ", first); err != nil {
		t.Fatalf("MarkEmailVerified: %v", err)
	}
	got := emailVerifiedAt(ctx, t, db, userID)
	if !got.Valid || !got.Time.Equal(first) {
		t.Fatalf("email_verified_at = %v, want %v", got, first)
	}
	var status string
	if err := db.QueryRow(ctx, `SELECT status FROM users WHERE id = $1`, userID).Scan(&status); err != nil {
		t.Fatalf("query status: %v", err)
	}
	if status != "active" {
		t.Fatalf("status = %q, want active", status)
	}

	// Already verified: untouched.
	if err := repo.MarkEmailVerified(ctx, userID, email, time.Now().UTC()); err != nil {
		t.Fatalf("MarkEmailVerified again: %v", err)
	}
	if again := emailVerifiedAt(ctx, t, db, userID); !again.Time.Equal(first) {
		t.Fatalf("email_verified_at changed to %v, want %v", again.Time, first)
	}
}

func insertUnverifiedUser(ctx context.Context, t *testing.T, db *database.Pool, email, username string) string {
	t.Helper()
	var userID string
	if err := db.QueryRow(ctx, `
		INSERT INTO users (name, email, username, status)
		VALUES ('Pending User', $1, $2, 'pending')
		RETURNING id
	`, email, username).Scan(&userID); err != nil {
		t.Fatalf("insert user: %v", err)
	}
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cleanupCancel()
		_, _ = db.Exec(cleanupCtx, `DELETE FROM users WHERE id = $1`, userID)
	})
	return userID
}

func emailVerifiedAt(ctx context.Context, t *testing.T, db *database.Pool, userID string) sql.NullTime {
	t.Helper()
	var at sql.NullTime
	if err := db.QueryRow(ctx, `SELECT email_verified_at FROM users WHERE id = $1`, userID).Scan(&at); err != nil {
		t.Fatalf("query email_verified_at: %v", err)
	}
	return at
}

func TestAuthRepositoryClaimWelcomeEmailOnceIntegration(t *testing.T) {
	db := testutil.OpenTestDatabase(t)
	repo := NewAuthRepository(db)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	suffix := time.Now().UnixNano()
	userID := insertUnverifiedUser(ctx, t, db, fmt.Sprintf("welcome-%d@example.test", suffix), fmt.Sprintf("welcome-%d", suffix))

	at := time.Now().UTC().Add(-time.Minute).Truncate(time.Second)
	first, err := repo.ClaimWelcomeEmail(ctx, userID, at)
	if err != nil || !first {
		t.Fatalf("first claim = %v, %v; want true, nil", first, err)
	}
	second, err := repo.ClaimWelcomeEmail(ctx, userID, time.Now().UTC())
	if err != nil || second {
		t.Fatalf("second claim = %v, %v; want false, nil", second, err)
	}

	var queued sql.NullTime
	if err := db.QueryRow(ctx, `SELECT welcome_email_queued_at FROM users WHERE id = $1`, userID).Scan(&queued); err != nil {
		t.Fatalf("query welcome_email_queued_at: %v", err)
	}
	if !queued.Valid || !queued.Time.Equal(at) {
		t.Fatalf("welcome_email_queued_at = %v, want %v", queued, at)
	}
}
