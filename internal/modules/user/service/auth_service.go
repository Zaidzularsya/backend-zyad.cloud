package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"zyad.cloud/internal/config"
	coreauth "zyad.cloud/internal/core/auth"
	coreerrors "zyad.cloud/internal/core/errors"
	"zyad.cloud/internal/core/middleware"
	notificationdomain "zyad.cloud/internal/core/notification/domain"
	notificationpublisher "zyad.cloud/internal/core/notification/publisher"
	"zyad.cloud/internal/modules/user/dto"
	"zyad.cloud/internal/modules/user/model"
)

var ErrLoginUserNotFound = errors.New("login user not found")
var ErrRefreshTokenNotFound = errors.New("refresh token not found")
var ErrCurrentUserNotFound = errors.New("current user not found")
var ErrPasswordResetUserNotFound = errors.New("password reset user not found")
var ErrPasswordResetTokenNotFound = errors.New("password reset token not found")
var ErrPasswordChangeUserNotFound = errors.New("password change user not found")
var ErrSessionNotFound = errors.New("session not found")
var ErrEmailVerificationTokenNotFound = errors.New("email verification token not found")
var ErrEmailAlreadyVerified = errors.New("email already verified")
var ErrGoogleIdentityNotFound = errors.New("google identity not found")
var ErrGoogleEmailUserNotFound = errors.New("google email user not found")
var ErrEmailTaken = errors.New("email already registered")
var ErrGoogleDefaultRoleNotFound = errors.New("google default role not found")

const passwordResetRequestedEvent = "auth.password_reset_requested"
const passwordChangedEvent = "auth.password_changed"
const emailVerificationRequestedEvent = "auth.email_verification"
const welcomeEvent = "auth.welcome"

type LoginRepository interface {
	FindLoginUserByIdentifier(ctx context.Context, identifier string) (LoginUser, error)
	FindGoogleUserBySubject(ctx context.Context, subject string) (GoogleAuthUser, error)
	FindGoogleUserByEmail(ctx context.Context, email string) (GoogleAuthUser, error)
	LinkGoogleIdentity(ctx context.Context, link GoogleIdentityLink) (GoogleAuthUser, error)
	// TakeOverUnverifiedForGoogle claims an account whose email was never verified:
	// the password is cleared and all sessions are revoked so a pre-registrant cannot keep access.
	TakeOverUnverifiedForGoogle(ctx context.Context, link GoogleIdentityLink) (GoogleAuthUser, error)
	CreateGoogleUser(ctx context.Context, registration GoogleUserRegistration) (GoogleAuthUser, error)
	// CreatePasswordUser inserts an active user with email_verified_at NULL; a taken email returns ErrEmailTaken.
	CreatePasswordUser(ctx context.Context, registration PasswordUserRegistration) (LoginUser, error)
	FindPasswordResetUserByEmail(ctx context.Context, email string) (PasswordResetUser, error)
	FindPasswordResetTokenByHash(ctx context.Context, tokenHash string) (PasswordResetToken, error)
	FindPasswordChangeUser(ctx context.Context, userID string) (PasswordChangeUser, error)
	FindRefreshSessionByTokenHash(ctx context.Context, tokenHash string) (RefreshSession, error)
	FindCurrentUser(ctx context.Context, userID string, sessionID string) (CurrentUser, error)
	CreateSession(ctx context.Context, session NewSession) (string, error)
	CreatePasswordResetToken(ctx context.Context, token NewPasswordResetToken) error
	CompletePasswordReset(ctx context.Context, tokenHash string, passwordHash string, usedAt time.Time) (PasswordResetUser, error)
	ChangePassword(ctx context.Context, change PasswordChange) error
	RevokeSession(ctx context.Context, sessionID string, revokedAt time.Time) error
	RotateRefreshToken(ctx context.Context, rotation RefreshTokenRotation) error
	UpdateLastLogin(ctx context.Context, userID string, at time.Time) error
	RecordLoginHistory(ctx context.Context, history LoginHistoryRecord) error
	ListSessions(ctx context.Context, userID string) ([]CurrentSession, error)
	RevokeUserSession(ctx context.Context, sessionID string, userID string, revokedAt time.Time) error
	RevokeAllSessions(ctx context.Context, userID string, excludeSessionID string, revokedAt time.Time) error
	CreateEmailVerificationToken(ctx context.Context, token NewEmailVerificationToken) error
	FindEmailVerificationTokenByHash(ctx context.Context, tokenHash string) (EmailVerificationToken, error)
	CompleteEmailVerification(ctx context.Context, tokenHash string, verifiedAt time.Time) (EmailVerificationUser, error)
	FindEmailVerificationUserByEmail(ctx context.Context, email string) (EmailVerificationTargetUser, error)
	// ClaimWelcomeEmail returns true only for the first caller per user.
	ClaimWelcomeEmail(ctx context.Context, userID string, at time.Time) (bool, error)
}

type NotificationEventPublisher interface {
	Publish(ctx context.Context, event notificationpublisher.Event) (notificationdomain.OutboxEvent, error)
}

type GoogleTokenVerifier interface {
	Verify(ctx context.Context, rawToken string) (coreauth.GoogleIDTokenClaims, error)
}

type GoogleWorkspaceProvisioner interface {
	ProvisionGoogleWorkspace(
		ctx context.Context,
		userID string,
		sessionID string,
		workspaceName string,
		metadata LoginHistoryRecord,
	) error
}

type LoginUser struct {
	ID           string
	Name         string
	Email        string
	Username     string
	PasswordHash string
	Status       model.UserStatus
	DeletedAt    *time.Time
	Roles        []string
	Permissions  []string
}

type GoogleAuthUser struct {
	ID              string
	Name            string
	Email           string
	Username        string
	Status          model.UserStatus
	DeletedAt       *time.Time
	EmailVerifiedAt *time.Time
	Roles           []string
	Permissions     []string
}

type GoogleIdentityLink struct {
	UserID         string
	ProviderUserID string
	ProviderEmail  string
	VerifiedAt     time.Time
	IPAddress      string
	UserAgent      string
}

type GoogleUserRegistration struct {
	Subject      string
	Email        string
	Name         string
	AvatarURL    string
	UsernameBase string
	Status       model.UserStatus
	RoleSlug     string
	VerifiedAt   time.Time
	IPAddress    string
	UserAgent    string
}

type PasswordUserRegistration struct {
	Name         string
	Email        string
	PasswordHash string
	UsernameBase string
	RoleSlug     string
	IPAddress    string
	UserAgent    string
	CreatedAt    time.Time
}

type NewSession struct {
	UserID           string
	RefreshTokenHash string
	DeviceName       string
	UserAgent        string
	IPAddress        string
	ExpiresAt        time.Time
}

type PasswordResetUser struct {
	ID     string
	Name   string
	Email  string
	Status model.UserStatus
}

type PasswordChangeUser struct {
	ID           string
	Name         string
	Email        string
	PasswordHash string
}

type PasswordChange struct {
	UserID             string
	CurrentSessionID   string
	PasswordHash       string
	LogoutOtherDevices bool
	ChangedAt          time.Time
	IPAddress          string
	UserAgent          string
}

type NewPasswordResetToken struct {
	UserID    string
	TokenHash string
	ExpiresAt time.Time
}

type PasswordResetToken struct {
	ID        string
	UserID    string
	ExpiresAt time.Time
	UsedAt    *time.Time
}

type NewEmailVerificationToken struct {
	UserID    string
	Email     string
	TokenHash string
	ExpiresAt time.Time
}

type EmailVerificationToken struct {
	ID        string
	UserID    string
	Email     string
	TokenHash string
	ExpiresAt time.Time
	UsedAt    *time.Time
}

type EmailVerificationUser struct {
	ID    string
	Name  string
	Email string
}

type EmailVerificationTargetUser struct {
	ID              string
	Name            string
	Email           string
	Status          model.UserStatus
	EmailVerifiedAt *time.Time
}

type RefreshSession struct {
	TokenID           string
	SessionID         string
	UserID            string
	Name              string
	Email             string
	Username          string
	Status            model.UserStatus
	TokenRevokedAt    *time.Time
	TokenReplacedByID string
	SessionRevokedAt  *time.Time
	SessionExpiresAt  time.Time
	Roles             []string
	Permissions       []string
}

type RefreshTokenRotation struct {
	OldTokenID        string
	SessionID         string
	UserID            string
	NewTokenHash      string
	RotatedAt         time.Time
	NewTokenExpiresAt time.Time
}

type LoginHistoryRecord struct {
	UserID     string
	Identifier string
	Event      model.LoginEvent
	Success    bool
	IPAddress  string
	UserAgent  string
	DeviceName string
	Reason     string
}

type CurrentUser struct {
	ID              string
	Name            string
	Email           string
	Username        string
	Phone           string
	Status          model.UserStatus
	EmailVerifiedAt *time.Time
	PhoneVerifiedAt *time.Time
	Profile         CurrentUserProfile
	Roles           []string
	Permissions     []string
	// ActiveOrganizationPermissions: permission dari role org pada organisasi
	// aktif sesi. Hanya untuk tampilan UI; tidak dipakai sebagai guard global.
	ActiveOrganizationPermissions []string
	Session                       CurrentSession
}

type CurrentUserProfile struct {
	AvatarURL  string
	Bio        string
	JobTitle   string
	Department string
	Company    string
	Address    string
	Timezone   string
	Language   string
}

type CurrentSession struct {
	ID         string
	DeviceName string
	IPAddress  string
	UserAgent  string
	LastUsedAt *time.Time
	CreatedAt  time.Time
	ExpiresAt  time.Time
	RevokedAt  *time.Time
}

type AuthService struct {
	repo                  LoginRepository
	notificationPublisher NotificationEventPublisher
	googleVerifier        GoogleTokenVerifier
	googleWorkspace       GoogleWorkspaceProvisioner
	accessTokenManager    *coreauth.TokenManager
	refreshTokenManager   *coreauth.TokenManager
	accessTTL             time.Duration
	refreshTTL            time.Duration
	rememberMeTTL         time.Duration
	resetTokenTTL         time.Duration
	verificationTokenTTL  time.Duration
	passwordMinLength     int
	passwordRegisterOn    bool
	signupHooks           SignupHooks
	googleEnabled         bool
	googleAutoRegister    bool
	googleAutoLinkEmail   bool
	googleDefaultRole     string
	googleDefaultStatus   model.UserStatus
	appName               string
	frontendURL           string
	notificationLocale    string
	notificationAttempts  int
	now                   func() time.Time
	currentOrganization   CurrentOrganizationProvider
}

func (s *AuthService) SetCurrentOrganizationProvider(provider CurrentOrganizationProvider) {
	s.currentOrganization = provider
}

func NewAuthService(repo LoginRepository, cfg config.Config) (*AuthService, error) {
	accessManager, err := coreauth.NewTokenManager(cfg.Auth.Secret, cfg.App.Name)
	if err != nil {
		return nil, fmt.Errorf("access token manager: %w", err)
	}
	refreshManager, err := coreauth.NewTokenManager(cfg.Auth.RefreshSecret, cfg.App.Name)
	if err != nil {
		return nil, fmt.Errorf("refresh token manager: %w", err)
	}

	accessTTL, err := parseConfigDuration(cfg.Auth.ExpiresIn)
	if err != nil {
		return nil, fmt.Errorf("parse access token ttl: %w", err)
	}
	refreshTTL, err := parseConfigDuration(cfg.Auth.RefreshExpiresIn)
	if err != nil {
		return nil, fmt.Errorf("parse refresh token ttl: %w", err)
	}
	rememberMeTTL, err := parseConfigDuration(cfg.Auth.RememberMeRefreshExpiresIn)
	if err != nil {
		return nil, fmt.Errorf("parse remember me refresh token ttl: %w", err)
	}
	resetTokenTTL, err := parseConfigDuration(cfg.Auth.ResetTokenExpiresIn)
	if err != nil {
		return nil, fmt.Errorf("parse reset token ttl: %w", err)
	}
	verificationTokenTTL, err := parseConfigDuration(cfg.Auth.VerificationTokenExpiresIn)
	if err != nil {
		return nil, fmt.Errorf("parse verification token ttl: %w", err)
	}

	return &AuthService{
		repo:                 repo,
		accessTokenManager:   accessManager,
		refreshTokenManager:  refreshManager,
		accessTTL:            accessTTL,
		refreshTTL:           refreshTTL,
		rememberMeTTL:        rememberMeTTL,
		resetTokenTTL:        resetTokenTTL,
		verificationTokenTTL: verificationTokenTTL,
		passwordMinLength:    cfg.Auth.PasswordMinLength,
		passwordRegisterOn:   cfg.Auth.PasswordRegisterEnabled,
		googleEnabled:        cfg.Auth.Google.Enabled,
		googleAutoRegister:   cfg.Auth.Google.AutoRegister,
		googleAutoLinkEmail:  cfg.Auth.Google.AutoLinkVerifiedEmail,
		googleDefaultRole:    strings.TrimSpace(cfg.Auth.Google.DefaultRole),
		googleDefaultStatus:  model.UserStatus(cfg.Auth.Google.DefaultStatus),
		appName:              cfg.App.Name,
		frontendURL:          cfg.App.FrontendURL,
		notificationLocale:   cfg.Notification.DefaultLocale,
		notificationAttempts: cfg.Notification.MaxAttempts,
		now:                  time.Now,
	}, nil
}

func (s *AuthService) SetNotificationPublisher(publisher NotificationEventPublisher) {
	s.notificationPublisher = publisher
}

func (s *AuthService) SetGoogleTokenVerifier(verifier GoogleTokenVerifier) {
	s.googleVerifier = verifier
}

func (s *AuthService) SetGoogleWorkspaceProvisioner(provisioner GoogleWorkspaceProvisioner) {
	s.googleWorkspace = provisioner
}

func (s *AuthService) Login(ctx context.Context, req dto.LoginRequest, metadata LoginHistoryRecord) (dto.LoginResponse, error) {
	identifier := strings.TrimSpace(req.Identifier)
	if identifier == "" || req.Password == "" {
		return dto.LoginResponse{}, coreerrors.New("VALIDATION_ERROR", "identifier and password are required", http.StatusUnprocessableEntity)
	}

	user, err := s.repo.FindLoginUserByIdentifier(ctx, identifier)
	if err != nil {
		s.recordLoginAttempt(ctx, LoginHistoryRecord{
			Identifier: identifier,
			Event:      model.LoginEventFailedLogin,
			Success:    false,
			IPAddress:  metadata.IPAddress,
			UserAgent:  metadata.UserAgent,
			DeviceName: metadata.DeviceName,
			Reason:     "invalid_credentials",
		})
		if !errors.Is(err, ErrLoginUserNotFound) {
			return dto.LoginResponse{}, coreerrors.Wrap("AUTH_LOGIN_FAILED", "failed to login", http.StatusInternalServerError, err)
		}
		return dto.LoginResponse{}, coreerrors.New("AUTH_INVALID_CREDENTIALS", "invalid identifier or password", http.StatusUnauthorized)
	}

	if !coreauth.VerifyPassword(req.Password, user.PasswordHash) {
		s.recordLoginAttempt(ctx, LoginHistoryRecord{
			UserID:     user.ID,
			Identifier: identifier,
			Event:      model.LoginEventFailedLogin,
			Success:    false,
			IPAddress:  metadata.IPAddress,
			UserAgent:  metadata.UserAgent,
			DeviceName: metadata.DeviceName,
			Reason:     "invalid_credentials",
		})
		return dto.LoginResponse{}, coreerrors.New("AUTH_INVALID_CREDENTIALS", "invalid identifier or password", http.StatusUnauthorized)
	}

	if !userCanLogin(user) {
		s.recordLoginAttempt(ctx, LoginHistoryRecord{
			UserID:     user.ID,
			Identifier: identifier,
			Event:      model.LoginEventFailedLogin,
			Success:    false,
			IPAddress:  metadata.IPAddress,
			UserAgent:  metadata.UserAgent,
			DeviceName: metadata.DeviceName,
			Reason:     string(user.Status),
		})
		return dto.LoginResponse{}, inactiveUserError(user.Status)
	}

	refreshTTL := s.refreshTTL
	if req.RememberMe {
		refreshTTL = s.rememberMeTTL
	}
	now := s.now().UTC()

	refreshToken, err := coreauth.NewRandomToken(32)
	if err != nil {
		return dto.LoginResponse{}, coreerrors.Wrap("AUTH_TOKEN_CREATE_FAILED", "failed to create refresh token", http.StatusInternalServerError, err)
	}
	refreshTokenHash := coreauth.HashToken(refreshToken)
	sessionID, err := s.repo.CreateSession(ctx, NewSession{
		UserID:           user.ID,
		RefreshTokenHash: refreshTokenHash,
		DeviceName:       firstNonEmpty(req.DeviceName, metadata.DeviceName),
		UserAgent:        metadata.UserAgent,
		IPAddress:        metadata.IPAddress,
		ExpiresAt:        now.Add(refreshTTL),
	})
	if err != nil {
		return dto.LoginResponse{}, coreerrors.Wrap("AUTH_SESSION_CREATE_FAILED", "failed to create session", http.StatusInternalServerError, err)
	}

	accessToken, err := s.accessTokenManager.Generate(coreauth.Claims{
		UserID:      user.ID,
		SessionID:   sessionID,
		Email:       user.Email,
		Username:    user.Username,
		Roles:       user.Roles,
		Permissions: user.Permissions,
		TokenType:   coreauth.TokenTypeAccess,
	}, s.accessTTL)
	if err != nil {
		return dto.LoginResponse{}, coreerrors.Wrap("AUTH_TOKEN_CREATE_FAILED", "failed to create access token", http.StatusInternalServerError, err)
	}

	if err := s.repo.UpdateLastLogin(ctx, user.ID, now); err != nil {
		return dto.LoginResponse{}, coreerrors.Wrap("AUTH_LAST_LOGIN_UPDATE_FAILED", "failed to update last login", http.StatusInternalServerError, err)
	}
	s.recordLoginAttempt(ctx, LoginHistoryRecord{
		UserID:     user.ID,
		Identifier: identifier,
		Event:      model.LoginEventLogin,
		Success:    true,
		IPAddress:  metadata.IPAddress,
		UserAgent:  metadata.UserAgent,
		DeviceName: metadata.DeviceName,
	})

	return dto.LoginResponse{
		AccessToken:  accessToken,
		RefreshToken: refreshToken,
		TokenType:    "Bearer",
		ExpiresIn:    int64(s.accessTTL.Seconds()),
		User: dto.AuthUserView{
			ID:          user.ID,
			Name:        user.Name,
			Email:       user.Email,
			Username:    user.Username,
			Status:      string(user.Status),
			Roles:       user.Roles,
			Permissions: user.Permissions,
		},
	}, nil
}

// verifyGoogleToken memeriksa konfigurasi Google dan memverifikasi ID token. Penolakan
// email_verified=false sengaja diserahkan ke pemanggil (status HTTP-nya berbeda per jalur).
func (s *AuthService) verifyGoogleToken(ctx context.Context, idToken string, metadata LoginHistoryRecord) (coreauth.GoogleIDTokenClaims, error) {
	if !s.googleEnabled {
		return coreauth.GoogleIDTokenClaims{}, coreerrors.New("AUTH_GOOGLE_DISABLED", "google authentication is disabled", http.StatusForbidden)
	}
	if s.googleVerifier == nil {
		return coreauth.GoogleIDTokenClaims{}, coreerrors.New("AUTH_GOOGLE_DISABLED", "google authentication is not configured", http.StatusForbidden)
	}

	claims, err := s.googleVerifier.Verify(ctx, idToken)
	if err != nil {
		code := "AUTH_GOOGLE_TOKEN_INVALID"
		message := "google id token is invalid"
		if errors.Is(err, coreauth.ErrGoogleIDTokenAudienceInvalid) {
			code = "AUTH_GOOGLE_AUDIENCE_INVALID"
			message = "google id token audience is invalid"
		}
		s.recordLoginAttempt(ctx, LoginHistoryRecord{
			Identifier: "google",
			Event:      model.LoginEventFailedLogin,
			Success:    false,
			IPAddress:  metadata.IPAddress,
			UserAgent:  metadata.UserAgent,
			DeviceName: metadata.DeviceName,
			Reason:     "google_token_invalid",
		})
		return coreauth.GoogleIDTokenClaims{}, coreerrors.New(code, message, http.StatusUnauthorized)
	}
	return claims, nil
}

func (s *AuthService) GoogleAuth(ctx context.Context, req dto.GoogleAuthRequest, metadata LoginHistoryRecord) (dto.GoogleAuthResponse, error) {
	intent, err := dto.NormalizeIntent(string(req.Intent))
	if err != nil {
		return dto.GoogleAuthResponse{}, err
	}
	claims, err := s.verifyGoogleToken(ctx, req.IDToken, metadata)
	if err != nil {
		return dto.GoogleAuthResponse{}, err
	}
	if !claims.EmailVerified {
		s.recordLoginAttempt(ctx, LoginHistoryRecord{
			Identifier: strings.ToLower(claims.Email),
			Event:      model.LoginEventFailedLogin,
			Success:    false,
			IPAddress:  metadata.IPAddress,
			UserAgent:  metadata.UserAgent,
			DeviceName: metadata.DeviceName,
			Reason:     "google_email_unverified",
		})
		return dto.GoogleAuthResponse{}, coreerrors.New("AUTH_GOOGLE_EMAIL_UNVERIFIED", "google email is not verified", http.StatusUnprocessableEntity)
	}

	now := s.now().UTC()
	user, isNewUser, activated, err := s.resolveGoogleUser(ctx, claims, metadata, now)
	if err != nil {
		return dto.GoogleAuthResponse{}, err
	}
	if !googleUserCanLogin(user) {
		s.recordLoginAttempt(ctx, LoginHistoryRecord{
			UserID:     user.ID,
			Identifier: strings.ToLower(user.Email),
			Event:      model.LoginEventFailedLogin,
			Success:    false,
			IPAddress:  metadata.IPAddress,
			UserAgent:  metadata.UserAgent,
			DeviceName: metadata.DeviceName,
			Reason:     string(user.Status),
		})
		return dto.GoogleAuthResponse{}, inactiveUserError(user.Status)
	}

	refreshTTL := s.refreshTTL
	if req.RememberMe {
		refreshTTL = s.rememberMeTTL
	}
	token, err := s.issueLoginTokens(ctx, loginTokenUser{
		ID:          user.ID,
		Name:        user.Name,
		Email:       user.Email,
		Username:    user.Username,
		Status:      user.Status,
		Roles:       user.Roles,
		Permissions: user.Permissions,
	}, refreshTTL, firstNonEmpty(req.DeviceName, metadata.DeviceName), metadata, now)
	if err != nil {
		return dto.GoogleAuthResponse{}, err
	}
	if isNewUser {
		s.notifyUserRegistered(ctx, user.ID, req.Attribution)
	}
	// Taking over an unverified account is the moment its email becomes verified,
	// so it gets the welcome email just like a brand-new user.
	if isNewUser || activated {
		s.queueWelcomeEmail(ctx, user.ID, user.Name, user.Email)
	}
	if isNewUser && intent == dto.IntentOperator && s.googleWorkspace != nil {
		if err := s.googleWorkspace.ProvisionGoogleWorkspace(
			ctx,
			user.ID,
			token.SessionID,
			firstNonEmpty(user.Name, user.Email),
			metadata,
		); err != nil {
			return dto.GoogleAuthResponse{}, err
		}
	}

	s.recordLoginAttempt(ctx, LoginHistoryRecord{
		UserID:     user.ID,
		Identifier: strings.ToLower(user.Email),
		Event:      model.LoginEventLogin,
		Success:    true,
		IPAddress:  metadata.IPAddress,
		UserAgent:  metadata.UserAgent,
		DeviceName: metadata.DeviceName,
		Reason:     "google",
	})

	return dto.GoogleAuthResponse{
		AccessToken:  token.AccessToken,
		RefreshToken: token.RefreshToken,
		TokenType:    token.TokenType,
		ExpiresIn:    token.ExpiresIn,
		IsNewUser:    isNewUser,
		User:         token.User,
	}, nil
}

func (s *AuthService) resolveGoogleUser(
	ctx context.Context,
	claims coreauth.GoogleIDTokenClaims,
	metadata LoginHistoryRecord,
	now time.Time,
) (GoogleAuthUser, bool, bool, error) {
	subject := strings.TrimSpace(claims.Subject)
	email := strings.ToLower(strings.TrimSpace(claims.Email))
	if subject == "" || email == "" {
		return GoogleAuthUser{}, false, false, coreerrors.New("AUTH_GOOGLE_TOKEN_INVALID", "google id token is missing required claims", http.StatusUnauthorized)
	}

	user, err := s.repo.FindGoogleUserBySubject(ctx, subject)
	if err == nil {
		return user, false, false, nil
	}
	if !errors.Is(err, ErrGoogleIdentityNotFound) {
		return GoogleAuthUser{}, false, false, coreerrors.Wrap("AUTH_GOOGLE_FAILED", "failed to authenticate with google", http.StatusInternalServerError, err)
	}

	user, err = s.repo.FindGoogleUserByEmail(ctx, email)
	if err == nil {
		if !s.googleAutoLinkEmail {
			s.recordLoginAttempt(ctx, LoginHistoryRecord{
				UserID:     user.ID,
				Identifier: email,
				Event:      model.LoginEventFailedLogin,
				Success:    false,
				IPAddress:  metadata.IPAddress,
				UserAgent:  metadata.UserAgent,
				DeviceName: metadata.DeviceName,
				Reason:     "google_auto_link_disabled",
			})
			return GoogleAuthUser{}, false, false, coreerrors.New("AUTH_GOOGLE_EMAIL_CONFLICT", "google email is already used", http.StatusConflict)
		}
		link := GoogleIdentityLink{
			UserID:         user.ID,
			ProviderUserID: subject,
			ProviderEmail:  email,
			VerifiedAt:     now,
			IPAddress:      metadata.IPAddress,
			UserAgent:      metadata.UserAgent,
		}
		// An account whose email was never verified may have been pre-registered by someone
		// else with a password; linking would let that person keep access after the real
		// owner signs in with Google, so the account is taken over instead.
		linkFn := s.repo.LinkGoogleIdentity
		activated := false
		if user.EmailVerifiedAt == nil {
			linkFn = s.repo.TakeOverUnverifiedForGoogle
			activated = true
		}
		linkedUser, err := linkFn(ctx, link)
		if err != nil {
			return GoogleAuthUser{}, false, false, coreerrors.Wrap("AUTH_GOOGLE_LINK_FAILED", "failed to link google identity", http.StatusInternalServerError, err)
		}
		return linkedUser, false, activated, nil
	}
	if !errors.Is(err, ErrGoogleEmailUserNotFound) {
		return GoogleAuthUser{}, false, false, coreerrors.Wrap("AUTH_GOOGLE_FAILED", "failed to authenticate with google", http.StatusInternalServerError, err)
	}

	if !s.googleAutoRegister {
		s.recordLoginAttempt(ctx, LoginHistoryRecord{
			Identifier: email,
			Event:      model.LoginEventFailedLogin,
			Success:    false,
			IPAddress:  metadata.IPAddress,
			UserAgent:  metadata.UserAgent,
			DeviceName: metadata.DeviceName,
			Reason:     "google_registration_disabled",
		})
		return GoogleAuthUser{}, false, false, coreerrors.New("AUTH_REGISTRATION_DISABLED", "google registration is disabled", http.StatusForbidden)
	}

	registeredUser, err := s.repo.CreateGoogleUser(ctx, GoogleUserRegistration{
		Subject:      subject,
		Email:        email,
		Name:         firstNonEmpty(claims.Name, email),
		AvatarURL:    claims.Picture,
		UsernameBase: googleUsernameBase(email),
		Status:       s.googleDefaultStatus,
		RoleSlug:     s.googleDefaultRole,
		VerifiedAt:   now,
		IPAddress:    metadata.IPAddress,
		UserAgent:    metadata.UserAgent,
	})
	if err != nil {
		if errors.Is(err, ErrGoogleDefaultRoleNotFound) {
			return GoogleAuthUser{}, false, false, coreerrors.Wrap("AUTH_GOOGLE_DEFAULT_ROLE_INVALID", "google default role is invalid", http.StatusInternalServerError, err)
		}
		return GoogleAuthUser{}, false, false, coreerrors.Wrap("AUTH_GOOGLE_REGISTER_FAILED", "failed to register google user", http.StatusInternalServerError, err)
	}
	return registeredUser, true, false, nil
}

type loginTokenUser struct {
	ID          string
	Name        string
	Email       string
	Username    string
	Status      model.UserStatus
	Roles       []string
	Permissions []string
}

type loginTokenResult struct {
	dto.LoginResponse
	SessionID string
}

func (s *AuthService) issueLoginTokens(
	ctx context.Context,
	user loginTokenUser,
	refreshTTL time.Duration,
	deviceName string,
	metadata LoginHistoryRecord,
	now time.Time,
) (loginTokenResult, error) {
	refreshToken, err := coreauth.NewRandomToken(32)
	if err != nil {
		return loginTokenResult{}, coreerrors.Wrap("AUTH_TOKEN_CREATE_FAILED", "failed to create refresh token", http.StatusInternalServerError, err)
	}
	refreshTokenHash := coreauth.HashToken(refreshToken)
	sessionID, err := s.repo.CreateSession(ctx, NewSession{
		UserID:           user.ID,
		RefreshTokenHash: refreshTokenHash,
		DeviceName:       deviceName,
		UserAgent:        metadata.UserAgent,
		IPAddress:        metadata.IPAddress,
		ExpiresAt:        now.Add(refreshTTL),
	})
	if err != nil {
		return loginTokenResult{}, coreerrors.Wrap("AUTH_SESSION_CREATE_FAILED", "failed to create session", http.StatusInternalServerError, err)
	}

	accessToken, err := s.accessTokenManager.Generate(coreauth.Claims{
		UserID:      user.ID,
		SessionID:   sessionID,
		Email:       user.Email,
		Username:    user.Username,
		Roles:       user.Roles,
		Permissions: user.Permissions,
		TokenType:   coreauth.TokenTypeAccess,
	}, s.accessTTL)
	if err != nil {
		return loginTokenResult{}, coreerrors.Wrap("AUTH_TOKEN_CREATE_FAILED", "failed to create access token", http.StatusInternalServerError, err)
	}

	if err := s.repo.UpdateLastLogin(ctx, user.ID, now); err != nil {
		return loginTokenResult{}, coreerrors.Wrap("AUTH_LAST_LOGIN_UPDATE_FAILED", "failed to update last login", http.StatusInternalServerError, err)
	}

	return loginTokenResult{
		LoginResponse: dto.LoginResponse{
			AccessToken:  accessToken,
			RefreshToken: refreshToken,
			TokenType:    "Bearer",
			ExpiresIn:    int64(s.accessTTL.Seconds()),
			User: dto.AuthUserView{
				ID:          user.ID,
				Name:        user.Name,
				Email:       user.Email,
				Username:    user.Username,
				Status:      string(user.Status),
				Roles:       user.Roles,
				Permissions: user.Permissions,
			},
		},
		SessionID: sessionID,
	}, nil
}

func (s *AuthService) Logout(ctx context.Context, accessToken string, metadata LoginHistoryRecord) error {
	claims, err := s.accessTokenManager.Parse(strings.TrimSpace(accessToken))
	if err != nil {
		return coreerrors.New("UNAUTHORIZED", "invalid access token", http.StatusUnauthorized)
	}
	if claims.TokenType != coreauth.TokenTypeAccess || claims.UserID == "" || claims.SessionID == "" {
		return coreerrors.New("UNAUTHORIZED", "invalid access token", http.StatusUnauthorized)
	}

	now := s.now().UTC()
	if err := s.repo.RevokeSession(ctx, claims.SessionID, now); err != nil {
		return coreerrors.Wrap("AUTH_SESSION_REVOKE_FAILED", "failed to revoke session", http.StatusInternalServerError, err)
	}

	s.recordLoginAttempt(ctx, LoginHistoryRecord{
		UserID:     claims.UserID,
		Event:      model.LoginEventLogout,
		Success:    true,
		IPAddress:  metadata.IPAddress,
		UserAgent:  metadata.UserAgent,
		DeviceName: metadata.DeviceName,
	})
	s.recordLoginAttempt(ctx, LoginHistoryRecord{
		UserID:     claims.UserID,
		Event:      model.LoginEventTokenRevoked,
		Success:    true,
		IPAddress:  metadata.IPAddress,
		UserAgent:  metadata.UserAgent,
		DeviceName: metadata.DeviceName,
	})

	return nil
}

func (s *AuthService) RefreshToken(ctx context.Context, req dto.RefreshTokenRequest, metadata LoginHistoryRecord) (dto.TokenResponse, error) {
	refreshToken := strings.TrimSpace(req.RefreshToken)
	if refreshToken == "" {
		return dto.TokenResponse{}, coreerrors.New("VALIDATION_ERROR", "refresh token is required", http.StatusUnprocessableEntity)
	}

	now := s.now().UTC()
	refreshTokenHash := coreauth.HashToken(refreshToken)
	session, err := s.repo.FindRefreshSessionByTokenHash(ctx, refreshTokenHash)
	if err != nil {
		if errors.Is(err, ErrRefreshTokenNotFound) {
			return dto.TokenResponse{}, coreerrors.New("AUTH_TOKEN_REVOKED", "refresh token is invalid or revoked", http.StatusUnauthorized)
		}
		return dto.TokenResponse{}, coreerrors.Wrap("AUTH_REFRESH_FAILED", "failed to refresh token", http.StatusInternalServerError, err)
	}

	if session.TokenRevokedAt != nil || session.TokenReplacedByID != "" {
		_ = s.repo.RevokeSession(ctx, session.SessionID, now)
		s.recordLoginAttempt(ctx, LoginHistoryRecord{
			UserID:     session.UserID,
			Event:      model.LoginEventTokenRevoked,
			Success:    false,
			IPAddress:  metadata.IPAddress,
			UserAgent:  metadata.UserAgent,
			DeviceName: metadata.DeviceName,
			Reason:     "refresh_token_reuse",
		})
		return dto.TokenResponse{}, coreerrors.New("AUTH_TOKEN_REVOKED", "refresh token has been reused", http.StatusUnauthorized)
	}

	if session.SessionRevokedAt != nil || !session.SessionExpiresAt.After(now) {
		return dto.TokenResponse{}, coreerrors.New("AUTH_TOKEN_REVOKED", "session is expired or revoked", http.StatusUnauthorized)
	}
	if !session.Status.CanLogin() {
		return dto.TokenResponse{}, inactiveUserError(session.Status)
	}

	newRefreshToken, err := coreauth.NewRandomToken(32)
	if err != nil {
		return dto.TokenResponse{}, coreerrors.Wrap("AUTH_TOKEN_CREATE_FAILED", "failed to create refresh token", http.StatusInternalServerError, err)
	}
	newRefreshTokenHash := coreauth.HashToken(newRefreshToken)
	newRefreshExpiresAt := now.Add(s.refreshTTL)

	if err := s.repo.RotateRefreshToken(ctx, RefreshTokenRotation{
		OldTokenID:        session.TokenID,
		SessionID:         session.SessionID,
		UserID:            session.UserID,
		NewTokenHash:      newRefreshTokenHash,
		RotatedAt:         now,
		NewTokenExpiresAt: newRefreshExpiresAt,
	}); err != nil {
		return dto.TokenResponse{}, coreerrors.Wrap("AUTH_REFRESH_FAILED", "failed to rotate refresh token", http.StatusInternalServerError, err)
	}

	accessToken, err := s.accessTokenManager.Generate(coreauth.Claims{
		UserID:      session.UserID,
		SessionID:   session.SessionID,
		Email:       session.Email,
		Username:    session.Username,
		Roles:       session.Roles,
		Permissions: session.Permissions,
		TokenType:   coreauth.TokenTypeAccess,
	}, s.accessTTL)
	if err != nil {
		return dto.TokenResponse{}, coreerrors.Wrap("AUTH_TOKEN_CREATE_FAILED", "failed to create access token", http.StatusInternalServerError, err)
	}

	s.recordLoginAttempt(ctx, LoginHistoryRecord{
		UserID:     session.UserID,
		Event:      model.LoginEventTokenRefresh,
		Success:    true,
		IPAddress:  metadata.IPAddress,
		UserAgent:  metadata.UserAgent,
		DeviceName: metadata.DeviceName,
	})

	return dto.TokenResponse{
		AccessToken:  accessToken,
		RefreshToken: newRefreshToken,
		TokenType:    "Bearer",
		ExpiresIn:    int64(s.accessTTL.Seconds()),
	}, nil
}

func (s *AuthService) ForgotPassword(ctx context.Context, req dto.ForgotPasswordRequest, _ LoginHistoryRecord) error {
	email := strings.TrimSpace(strings.ToLower(req.Email))
	if email == "" {
		return coreerrors.New("VALIDATION_ERROR", "email is required", http.StatusUnprocessableEntity)
	}

	user, err := s.repo.FindPasswordResetUserByEmail(ctx, email)
	if err != nil {
		if errors.Is(err, ErrPasswordResetUserNotFound) {
			return nil
		}
		return coreerrors.Wrap("AUTH_FORGOT_PASSWORD_FAILED", "failed to request password reset", http.StatusInternalServerError, err)
	}

	if !user.Status.CanLogin() {
		return nil
	}

	token, err := coreauth.NewRandomToken(32)
	if err != nil {
		return coreerrors.Wrap("AUTH_RESET_TOKEN_CREATE_FAILED", "failed to create reset token", http.StatusInternalServerError, err)
	}

	expiresAt := s.now().UTC().Add(s.resetTokenTTL)
	if err := s.repo.CreatePasswordResetToken(ctx, NewPasswordResetToken{
		UserID:    user.ID,
		TokenHash: coreauth.HashToken(token),
		ExpiresAt: expiresAt,
	}); err != nil {
		return coreerrors.Wrap("AUTH_RESET_TOKEN_STORE_FAILED", "failed to store reset token", http.StatusInternalServerError, err)
	}

	if s.notificationPublisher == nil {
		return nil
	}

	_, err = s.notificationPublisher.Publish(ctx, notificationpublisher.Event{
		Type:   passwordResetRequestedEvent,
		UserID: user.ID,
		Recipient: notificationdomain.NotificationRecipient{
			Type:   "user",
			UserID: user.ID,
			Name:   user.Name,
			Email:  user.Email,
		},
		Payload: map[string]any{
			"app_name":   firstNonEmpty(s.appName, "Zyad Cloud"),
			"user_id":    user.ID,
			"user_name":  user.Name,
			"user_email": user.Email,
			"email":      user.Email,
			"reset_url":  s.resetPasswordURL(token),
			"expired_at": expiresAt.Format(time.RFC3339),
		},
		Locale:      s.notificationLocale,
		MaxAttempts: s.notificationAttempts,
	})
	if err != nil {
		return coreerrors.Wrap("AUTH_RESET_NOTIFICATION_FAILED", "failed to queue reset notification", http.StatusInternalServerError, err)
	}

	return nil
}

func (s *AuthService) ValidateResetToken(ctx context.Context, req dto.ValidateResetTokenRequest) (dto.ValidateResetTokenResponse, error) {
	token := strings.TrimSpace(req.Token)
	if token == "" {
		return dto.ValidateResetTokenResponse{}, coreerrors.New("VALIDATION_ERROR", "token is required", http.StatusUnprocessableEntity)
	}

	resetToken, err := s.repo.FindPasswordResetTokenByHash(ctx, coreauth.HashToken(token))
	if err != nil {
		if errors.Is(err, ErrPasswordResetTokenNotFound) {
			return dto.ValidateResetTokenResponse{}, resetTokenInvalidError()
		}
		return dto.ValidateResetTokenResponse{}, coreerrors.Wrap("AUTH_RESET_TOKEN_VALIDATE_FAILED", "failed to validate reset token", http.StatusInternalServerError, err)
	}

	if resetToken.UsedAt != nil || !resetToken.ExpiresAt.After(s.now().UTC()) {
		return dto.ValidateResetTokenResponse{}, resetTokenInvalidError()
	}

	return dto.ValidateResetTokenResponse{
		Valid:     true,
		ExpiresAt: resetToken.ExpiresAt.UTC().Format(time.RFC3339),
	}, nil
}

func (s *AuthService) ResetPassword(ctx context.Context, req dto.ResetPasswordRequest) error {
	token := strings.TrimSpace(req.Token)
	if token == "" || req.Password == "" || req.PasswordConfirmation == "" {
		return coreerrors.New("VALIDATION_ERROR", "token, password, and password confirmation are required", http.StatusUnprocessableEntity)
	}
	if req.Password != req.PasswordConfirmation {
		return coreerrors.New("AUTH_PASSWORD_CONFIRMATION_MISMATCH", "password confirmation does not match", http.StatusUnprocessableEntity)
	}
	if len(req.Password) < s.passwordMinLength {
		return coreerrors.New(
			"AUTH_PASSWORD_POLICY_FAILED",
			fmt.Sprintf("password must be at least %d characters", s.passwordMinLength),
			http.StatusUnprocessableEntity,
		)
	}

	passwordHash, err := coreauth.HashPassword(req.Password)
	if err != nil {
		return coreerrors.Wrap("AUTH_PASSWORD_HASH_FAILED", "failed to hash password", http.StatusInternalServerError, err)
	}

	changedAt := s.now().UTC()
	user, err := s.repo.CompletePasswordReset(ctx, coreauth.HashToken(token), passwordHash, changedAt)
	if err != nil {
		if errors.Is(err, ErrPasswordResetTokenNotFound) {
			return resetTokenInvalidError()
		}
		return coreerrors.Wrap("AUTH_RESET_PASSWORD_FAILED", "failed to reset password", http.StatusInternalServerError, err)
	}

	// The password reset is already committed, so a queue failure must not
	// make the client retry with a token that has been consumed.
	s.publishPasswordChanged(ctx, user.ID, user.Name, user.Email, changedAt)

	return nil
}

func (s *AuthService) ChangePassword(
	ctx context.Context,
	userID string,
	sessionID string,
	req dto.ChangePasswordRequest,
	metadata LoginHistoryRecord,
) error {
	if strings.TrimSpace(userID) == "" || strings.TrimSpace(sessionID) == "" {
		return coreerrors.New("UNAUTHORIZED", "authenticated user is required", http.StatusUnauthorized)
	}
	if req.CurrentPassword == "" || req.NewPassword == "" || req.NewPasswordConfirmation == "" {
		return coreerrors.New(
			"VALIDATION_ERROR",
			"current password, new password, and new password confirmation are required",
			http.StatusUnprocessableEntity,
		)
	}
	if req.NewPassword != req.NewPasswordConfirmation {
		return coreerrors.New("AUTH_PASSWORD_CONFIRMATION_MISMATCH", "password confirmation does not match", http.StatusUnprocessableEntity)
	}
	if len(req.NewPassword) < s.passwordMinLength {
		return coreerrors.New(
			"AUTH_PASSWORD_POLICY_FAILED",
			fmt.Sprintf("password must be at least %d characters", s.passwordMinLength),
			http.StatusUnprocessableEntity,
		)
	}

	user, err := s.repo.FindPasswordChangeUser(ctx, userID)
	if err != nil {
		if errors.Is(err, ErrPasswordChangeUserNotFound) {
			return coreerrors.New("UNAUTHORIZED", "authenticated user is not available", http.StatusUnauthorized)
		}
		return coreerrors.Wrap("AUTH_CHANGE_PASSWORD_FAILED", "failed to change password", http.StatusInternalServerError, err)
	}
	if !coreauth.VerifyPassword(req.CurrentPassword, user.PasswordHash) {
		return coreerrors.New("AUTH_CURRENT_PASSWORD_INVALID", "current password is invalid", http.StatusUnprocessableEntity)
	}

	passwordHash, err := coreauth.HashPassword(req.NewPassword)
	if err != nil {
		return coreerrors.Wrap("AUTH_PASSWORD_HASH_FAILED", "failed to hash password", http.StatusInternalServerError, err)
	}

	changedAt := s.now().UTC()
	if err := s.repo.ChangePassword(ctx, PasswordChange{
		UserID:             user.ID,
		CurrentSessionID:   sessionID,
		PasswordHash:       passwordHash,
		LogoutOtherDevices: req.LogoutOtherDevices,
		ChangedAt:          changedAt,
		IPAddress:          metadata.IPAddress,
		UserAgent:          metadata.UserAgent,
	}); err != nil {
		return coreerrors.Wrap("AUTH_CHANGE_PASSWORD_FAILED", "failed to change password", http.StatusInternalServerError, err)
	}

	s.publishPasswordChanged(ctx, user.ID, user.Name, user.Email, changedAt)
	return nil
}

func (s *AuthService) CurrentUser(ctx context.Context, accessToken string) (dto.CurrentUserResponse, error) {
	currentUser, err := s.currentUserFromAccessToken(ctx, accessToken)
	if err != nil {
		return dto.CurrentUserResponse{}, err
	}

	response := currentUserResponse(currentUser)
	// A failing lookup must not break /auth/me: degrade to null and log.
	if s.currentOrganization != nil {
		current, err := s.currentOrganization.CurrentOrganization(ctx, currentUser.ID, currentUser.Session.ID)
		if err != nil {
			slog.Warn("resolve current organization failed", "user_id", currentUser.ID, "error", err)
		} else {
			response.CurrentOrganization = current
		}
	}
	return response, nil
}

func (s *AuthService) AuthenticateAccessToken(ctx context.Context, accessToken string) (middleware.AuthenticatedUser, error) {
	currentUser, err := s.currentUserFromAccessToken(ctx, accessToken)
	if err != nil {
		return middleware.AuthenticatedUser{}, err
	}

	return middleware.AuthenticatedUser{
		ID:            currentUser.ID,
		SessionID:     currentUser.Session.ID,
		Status:        string(currentUser.Status),
		Roles:         currentUser.Roles,
		Permissions:   currentUser.Permissions,
		Email:         currentUser.Email,
		EmailVerified: currentUser.EmailVerifiedAt != nil,
	}, nil
}

func (s *AuthService) currentUserFromAccessToken(ctx context.Context, accessToken string) (CurrentUser, error) {
	claims, err := s.accessTokenManager.Parse(strings.TrimSpace(accessToken))
	if err != nil {
		return CurrentUser{}, coreerrors.New("UNAUTHORIZED", "invalid access token", http.StatusUnauthorized)
	}
	if claims.TokenType != coreauth.TokenTypeAccess || claims.UserID == "" || claims.SessionID == "" {
		return CurrentUser{}, coreerrors.New("UNAUTHORIZED", "invalid access token", http.StatusUnauthorized)
	}

	currentUser, err := s.repo.FindCurrentUser(ctx, claims.UserID, claims.SessionID)
	if err != nil {
		if errors.Is(err, ErrCurrentUserNotFound) {
			return CurrentUser{}, coreerrors.New("UNAUTHORIZED", "current user session is not active", http.StatusUnauthorized)
		}
		return CurrentUser{}, coreerrors.Wrap("AUTH_CURRENT_USER_FAILED", "failed to get current user", http.StatusInternalServerError, err)
	}
	if currentUser.Session.RevokedAt != nil || !currentUser.Session.ExpiresAt.After(s.now().UTC()) {
		return CurrentUser{}, coreerrors.New("UNAUTHORIZED", "current user session is not active", http.StatusUnauthorized)
	}
	if !currentUser.Status.CanLogin() {
		return CurrentUser{}, inactiveUserError(currentUser.Status)
	}

	return currentUser, nil
}

func (s *AuthService) recordLoginAttempt(ctx context.Context, history LoginHistoryRecord) {
	_ = s.repo.RecordLoginHistory(ctx, history)
}

func (s *AuthService) publishPasswordChanged(ctx context.Context, userID string, name string, email string, changedAt time.Time) {
	if s.notificationPublisher == nil {
		return
	}

	_, _ = s.notificationPublisher.Publish(ctx, notificationpublisher.Event{
		Type:   passwordChangedEvent,
		UserID: userID,
		Recipient: notificationdomain.NotificationRecipient{
			Type:   "user",
			UserID: userID,
			Name:   name,
			Email:  email,
		},
		Payload: map[string]any{
			"app_name":   firstNonEmpty(s.appName, "Zyad Cloud"),
			"user_id":    userID,
			"user_name":  name,
			"user_email": email,
			"email":      email,
			"changed_at": changedAt.Format(time.RFC3339),
		},
		Locale:      s.notificationLocale,
		MaxAttempts: s.notificationAttempts,
	})
}

// queueWelcomeEmail sends the one-time welcome email. It is best-effort: the
// claim guarantees at most one email per user, and any failure only logs a
// warning (without the email address) so account activation never fails.
func (s *AuthService) queueWelcomeEmail(ctx context.Context, userID string, name string, email string) {
	if s.notificationPublisher == nil {
		return
	}
	// Keep the claim and publish together even if the client disconnects.
	ctx = context.WithoutCancel(ctx)

	claimed, err := s.repo.ClaimWelcomeEmail(ctx, userID, s.now().UTC())
	if err != nil {
		slog.Warn("welcome email claim failed", "user_id", userID, "error", err)
		return
	}
	if !claimed {
		return
	}

	if _, err := s.notificationPublisher.Publish(ctx, notificationpublisher.Event{
		Type:   welcomeEvent,
		UserID: userID,
		Recipient: notificationdomain.NotificationRecipient{
			Type:   "user",
			UserID: userID,
			Name:   name,
			Email:  email,
		},
		Payload: map[string]any{
			"app_name":      firstNonEmpty(s.appName, "Zyad Cloud"),
			"user_id":       userID,
			"user_name":     name,
			"user_email":    email,
			"email":         email,
			"dashboard_url": s.dashboardURL(),
		},
		Locale:      s.notificationLocale,
		MaxAttempts: s.notificationAttempts,
	}); err != nil {
		slog.Warn("welcome email publish failed", "user_id", userID, "error", err)
	}
}

func (s *AuthService) dashboardURL() string {
	base := strings.TrimRight(strings.TrimSpace(s.frontendURL), "/")
	if base == "" {
		base = "http://localhost:3001"
	}
	return base + "/app"
}

func userCanLogin(user LoginUser) bool {
	return user.DeletedAt == nil && user.Status.CanLogin()
}

func googleUserCanLogin(user GoogleAuthUser) bool {
	return user.DeletedAt == nil && user.Status.CanLogin()
}

func googleUsernameBase(email string) string {
	localPart, _, ok := strings.Cut(strings.ToLower(strings.TrimSpace(email)), "@")
	if !ok {
		localPart = strings.ToLower(strings.TrimSpace(email))
	}
	var b strings.Builder
	for _, r := range localPart {
		switch {
		case r >= 'a' && r <= 'z':
			b.WriteRune(r)
		case r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == '_' || r == '-' || r == '.':
			b.WriteRune(r)
		default:
			b.WriteRune('_')
		}
	}
	base := strings.Trim(b.String(), "._-")
	if base == "" {
		return "google_user"
	}
	if len(base) > 80 {
		return base[:80]
	}
	return base
}

func inactiveUserError(status model.UserStatus) error {
	switch status {
	case model.UserStatusInactive:
		return coreerrors.New("AUTH_ACCOUNT_INACTIVE", "account is inactive", http.StatusForbidden)
	case model.UserStatusPending, model.UserStatusInvited:
		return coreerrors.New("AUTH_ACCOUNT_PENDING", "account is pending activation", http.StatusForbidden)
	case model.UserStatusSuspended:
		return coreerrors.New("AUTH_ACCOUNT_SUSPENDED", "account is suspended", http.StatusForbidden)
	case model.UserStatusBanned:
		return coreerrors.New("AUTH_ACCOUNT_BANNED", "account is banned", http.StatusForbidden)
	default:
		return coreerrors.New("AUTH_ACCOUNT_INACTIVE", "account is not active", http.StatusForbidden)
	}
}

func resetTokenInvalidError() error {
	return coreerrors.New("AUTH_RESET_TOKEN_INVALID", "reset token is invalid or expired", http.StatusUnprocessableEntity)
}

func parseConfigDuration(value string) (time.Duration, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0, errors.New("duration is required")
	}
	if strings.HasSuffix(value, "d") {
		days := strings.TrimSuffix(value, "d")
		duration, err := time.ParseDuration(days + "h")
		if err != nil {
			return 0, err
		}
		return duration * 24, nil
	}
	return time.ParseDuration(value)
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func (s *AuthService) resetPasswordURL(token string) string {
	base := strings.TrimRight(strings.TrimSpace(s.frontendURL), "/")
	if base == "" {
		base = "http://localhost:3001"
	}
	return base + "/reset-password?token=" + url.QueryEscape(token)
}

func currentUserResponse(user CurrentUser) dto.CurrentUserResponse {
	return dto.CurrentUserResponse{
		ID:              user.ID,
		Name:            user.Name,
		Email:           user.Email,
		Username:        user.Username,
		Phone:           user.Phone,
		Status:          string(user.Status),
		EmailVerifiedAt: timeStringPtr(user.EmailVerifiedAt),
		PhoneVerifiedAt: timeStringPtr(user.PhoneVerifiedAt),
		Profile: dto.CurrentUserProfile{
			AvatarURL:  user.Profile.AvatarURL,
			Bio:        user.Profile.Bio,
			JobTitle:   user.Profile.JobTitle,
			Department: user.Profile.Department,
			Company:    user.Profile.Company,
			Address:    user.Profile.Address,
			Timezone:   user.Profile.Timezone,
			Language:   user.Profile.Language,
		},
		Roles:                         user.Roles,
		Permissions:                   user.Permissions,
		ActiveOrganizationPermissions: user.ActiveOrganizationPermissions,
		CurrentOrganization:           nil,
		Session: dto.CurrentSession{
			ID:         user.Session.ID,
			DeviceName: user.Session.DeviceName,
			IPAddress:  user.Session.IPAddress,
			LastUsedAt: timeStringPtr(user.Session.LastUsedAt),
			ExpiresAt:  user.Session.ExpiresAt.UTC().Format(time.RFC3339),
		},
	}
}

func timeStringPtr(value *time.Time) *string {
	if value == nil {
		return nil
	}
	formatted := value.UTC().Format(time.RFC3339)
	return &formatted
}

func (s *AuthService) ListSessions(ctx context.Context, userID string) ([]CurrentSession, error) {
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return nil, coreerrors.New("VALIDATION_ERROR", "user_id is required", http.StatusUnprocessableEntity)
	}

	sessions, err := s.repo.ListSessions(ctx, userID)
	if err != nil {
		return nil, coreerrors.Wrap("AUTH_SESSION_LIST_FAILED", "failed to list sessions", http.StatusInternalServerError, err)
	}
	return sessions, nil
}

func (s *AuthService) RevokeSession(ctx context.Context, sessionID string, userID string) error {
	sessionID = strings.TrimSpace(sessionID)
	userID = strings.TrimSpace(userID)
	if sessionID == "" || userID == "" {
		return coreerrors.New("VALIDATION_ERROR", "session_id and user_id are required", http.StatusUnprocessableEntity)
	}

	now := s.now().UTC()
	err := s.repo.RevokeUserSession(ctx, sessionID, userID, now)
	if err != nil {
		if errors.Is(err, ErrSessionNotFound) {
			return coreerrors.New("AUTH_SESSION_NOT_FOUND", "session not found or already revoked", http.StatusNotFound)
		}
		return coreerrors.Wrap("AUTH_SESSION_REVOKE_FAILED", "failed to revoke session", http.StatusInternalServerError, err)
	}
	return nil
}

func (s *AuthService) LogoutAll(ctx context.Context, userID string, excludeSessionID string) error {
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return coreerrors.New("VALIDATION_ERROR", "user_id is required", http.StatusUnprocessableEntity)
	}

	now := s.now().UTC()
	err := s.repo.RevokeAllSessions(ctx, userID, excludeSessionID, now)
	if err != nil {
		return coreerrors.Wrap("AUTH_LOGOUT_ALL_FAILED", "failed to revoke sessions", http.StatusInternalServerError, err)
	}
	return nil
}

func (s *AuthService) VerifyEmail(ctx context.Context, req dto.VerifyEmailRequest) error {
	token := strings.TrimSpace(req.Token)
	if token == "" {
		return coreerrors.New("VALIDATION_ERROR", "token is required", http.StatusUnprocessableEntity)
	}

	tokenHash := coreauth.HashToken(token)
	now := s.now().UTC()

	verified, err := s.repo.CompleteEmailVerification(ctx, tokenHash, now)
	if err != nil {
		if errors.Is(err, ErrEmailVerificationTokenNotFound) {
			return coreerrors.New("AUTH_VERIFY_TOKEN_INVALID", "verification token is invalid or expired", http.StatusUnprocessableEntity)
		}
		return coreerrors.Wrap("AUTH_VERIFY_EMAIL_FAILED", "failed to verify email", http.StatusInternalServerError, err)
	}

	s.queueWelcomeEmail(ctx, verified.ID, verified.Name, verified.Email)

	return nil
}

func (s *AuthService) ResendVerificationEmail(ctx context.Context, req dto.ResendVerificationEmailRequest) error {
	email := strings.TrimSpace(strings.ToLower(req.Email))
	if email == "" {
		return coreerrors.New("VALIDATION_ERROR", "email is required", http.StatusUnprocessableEntity)
	}

	user, err := s.repo.FindEmailVerificationUserByEmail(ctx, email)
	if err != nil {
		if errors.Is(err, ErrLoginUserNotFound) {
			// Generic success response to avoid user enumeration
			return nil
		}
		return coreerrors.Wrap("AUTH_RESEND_VERIFICATION_FAILED", "failed to resend verification email", http.StatusInternalServerError, err)
	}

	if user.EmailVerifiedAt != nil {
		return coreerrors.New("AUTH_EMAIL_ALREADY_VERIFIED", "email is already verified", http.StatusConflict)
	}

	if user.Status == model.UserStatusSuspended || user.Status == model.UserStatusBanned || user.Status == model.UserStatusDeleted {
		// Generic success response to avoid exposing disabled user details
		return nil
	}

	return s.issueEmailVerification(ctx, user.ID, user.Name, user.Email)
}

// issueEmailVerification stores a fresh verification token and queues the email.
func (s *AuthService) issueEmailVerification(ctx context.Context, userID string, name string, email string) error {
	token, err := coreauth.NewRandomToken(32)
	if err != nil {
		return coreerrors.Wrap("AUTH_VERIFY_TOKEN_CREATE_FAILED", "failed to create verification token", http.StatusInternalServerError, err)
	}

	tokenHash := coreauth.HashToken(token)
	expiresAt := s.now().UTC().Add(s.verificationTokenTTL)

	if err := s.repo.CreateEmailVerificationToken(ctx, NewEmailVerificationToken{
		UserID:    userID,
		Email:     email,
		TokenHash: tokenHash,
		ExpiresAt: expiresAt,
	}); err != nil {
		return coreerrors.Wrap("AUTH_VERIFY_TOKEN_STORE_FAILED", "failed to store verification token", http.StatusInternalServerError, err)
	}

	if s.notificationPublisher == nil {
		return nil
	}

	_, err = s.notificationPublisher.Publish(ctx, notificationpublisher.Event{
		Type:   emailVerificationRequestedEvent,
		UserID: userID,
		Recipient: notificationdomain.NotificationRecipient{
			Type:   "user",
			UserID: userID,
			Name:   name,
			Email:  email,
		},
		Payload: map[string]any{
			"app_name":         firstNonEmpty(s.appName, "Zyad Cloud"),
			"user_id":          userID,
			"user_name":        name,
			"user_email":       email,
			"email":            email,
			"verification_url": s.emailVerificationURL(token),
			"expired_at":       expiresAt.Format(time.RFC3339),
		},
		Locale:      s.notificationLocale,
		MaxAttempts: s.notificationAttempts,
	})
	if err != nil {
		return coreerrors.Wrap("AUTH_VERIFY_NOTIFICATION_FAILED", "failed to queue verification notification", http.StatusInternalServerError, err)
	}

	return nil
}

func (s *AuthService) emailVerificationURL(token string) string {
	base := strings.TrimRight(strings.TrimSpace(s.frontendURL), "/")
	if base == "" {
		base = "http://localhost:3001"
	}
	return base + "/verify-email?token=" + url.QueryEscape(token)
}
