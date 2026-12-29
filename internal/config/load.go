package config

import (
	"bufio"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"zyad.cloud/internal/platform/storage"
)

func LoadApp() AppConfig {
	return AppConfig{
		Name:           getEnv("APP_NAME", "zyad.cloud"),
		Host:           getEnv("APP_HOST", "0.0.0.0"),
		URL:            getEnv("APP_URL", "http://localhost:3000"),
		FrontendURL:    getEnv("APP_FRONTEND_URL", "http://localhost:3001"),
		Secret:         getEnv("APP_SECRET", ""),
		Version:        getEnv("APP_VERSION", "dev"),
		Port:           getEnvInt("APP_PORT", 3000),
		OrganizationID: getEnv("APP_ORGANIZATION_ID", ""),
		Env:            getEnv("NODE_ENV", "development"),

		ReceivableManualCreation: getEnvBool("RECEIVABLE_MANUAL_CREATION_ENABLED", false),
	}
}

func LoadDatabase() DatabaseConfig {
	return DatabaseConfig{
		Type:                  getEnv("DB_TYPE", "postgres"),
		Host:                  getEnv("DB_HOST", "localhost"),
		Port:                  getEnvInt("DB_PORT", 5432),
		Username:              getEnv("DB_USERNAME", "postgres"),
		Password:              getEnv("DB_PASSWORD", "postgres"),
		Name:                  getEnv("DB_NAME", "zyad_cloud"),
		Schema:                getEnv("DB_SCHEMA", "public"),
		SSLMode:               getEnv("DB_SSL", "disable"),
		ConnectTimeoutSeconds: getEnvInt("DB_CONNECT_TIMEOUT_SECONDS", 5),
	}
}

func LoadTestDatabase() DatabaseConfig {
	loadEnvOnce.Do(func() {
		_ = loadDefaultDotEnv()
	})

	return DatabaseConfig{
		Type:                  getEnv("TEST_DB_TYPE", "postgres"),
		Host:                  getEnv("TEST_DB_HOST", "localhost"),
		Port:                  getEnvInt("TEST_DB_PORT", 5432),
		Username:              getEnv("TEST_DB_USERNAME", "postgres"),
		Password:              getEnv("TEST_DB_PASSWORD", "postgres"),
		Name:                  getEnv("TEST_DB_NAME", "zyad_cloud_test"),
		Schema:                getEnv("TEST_DB_SCHEMA", "public"),
		SSLMode:               getEnv("TEST_DB_SSL", "disable"),
		ConnectTimeoutSeconds: getEnvInt("TEST_DB_CONNECT_TIMEOUT_SECONDS", getEnvInt("DB_CONNECT_TIMEOUT_SECONDS", 5)),
	}
}

func LoadRedis() RedisConfig {
	return RedisConfig{
		Host:     getEnv("REDIS_HOST", "localhost"),
		Port:     getEnvInt("REDIS_PORT", 6379),
		Password: getEnv("REDIS_PASSWORD", ""),
	}
}

func LoadAuth() AuthConfig {
	return AuthConfig{
		Secret:                     getEnv("JWT_SECRET", "dev-only-jwt-secret-change-me-32-bytes"),
		ExpiresIn:                  getEnv("JWT_EXPIRES_IN", "15m"),
		RefreshSecret:              getEnv("JWT_REFRESH_SECRET", "dev-only-refresh-secret-change-me-32-bytes"),
		RefreshExpiresIn:           getEnv("JWT_REFRESH_EXPIRES_IN", "7d"),
		RememberMeRefreshExpiresIn: getEnv("JWT_REMEMBER_ME_REFRESH_EXPIRES_IN", "30d"),
		ResetTokenExpiresIn:        getEnv("AUTH_RESET_TOKEN_EXPIRES_IN", "15m"),
		VerificationTokenExpiresIn: getEnv("AUTH_VERIFICATION_TOKEN_EXPIRES_IN", "24h"),
		OTPExpiresIn:               getEnv("AUTH_OTP_EXPIRES_IN", "5m"),
		OTPMaxAttempts:             getEnvInt("AUTH_OTP_MAX_ATTEMPTS", 5),
		PasswordMinLength:          getEnvInt("AUTH_PASSWORD_MIN_LENGTH", 8),
		PasswordRegisterEnabled:    getEnvBool("AUTH_PASSWORD_REGISTER_ENABLED", false),
		CookieSecret:               getEnv("COOKIE_SECRET", ""),
		CookieExpiresIn:            getEnv("COOKIE_EXPIRES_IN", "24h"),
		Google: GoogleAuthConfig{
			Enabled:               getEnvBool("AUTH_GOOGLE_ENABLED", false),
			ClientIDs:             getEnvList("AUTH_GOOGLE_CLIENT_IDS", nil),
			AutoRegister:          getEnvBool("AUTH_GOOGLE_AUTO_REGISTER", true),
			AutoLinkVerifiedEmail: getEnvBool("AUTH_GOOGLE_AUTO_LINK_VERIFIED_EMAIL", true),
			DefaultRole:           getEnv("AUTH_GOOGLE_DEFAULT_ROLE", "member"),
			DefaultStatus:         strings.ToLower(getEnv("AUTH_GOOGLE_DEFAULT_STATUS", "active")),
		},
	}
}

func LoadSeedAdmin() SeedAdminConfig {
	return SeedAdminConfig{
		Name:     getEnv("SEED_ADMIN_NAME", ""),
		Username: getEnv("SEED_ADMIN_USERNAME", ""),
		Email:    getEnv("SEED_ADMIN_EMAIL", ""),
		Password: getEnv("SEED_ADMIN_PASSWORD", ""),
		WhatsApp: getEnv("SEED_ADMIN_WHATSAPP", ""),
		Role:     getEnv("SEED_ADMIN_ROLE", "super_admin"),
	}
}

const defaultSelfServeGraceDays = 7

// LoadSocial: SOCIAL_SHARE_URL_BASE and SOCIAL_CLAIM_URL_BASE default to the
// frontend URL; SOCIAL_IP_HASH_SECRET defaults to the JWT signing secret.
func LoadSocial(frontendURL, jwtSecret string) SocialConfig {
	return SocialConfig{
		ShareURLBase:  getEnv("SOCIAL_SHARE_URL_BASE", frontendURL),
		ClaimURLBase:  getEnv("SOCIAL_CLAIM_URL_BASE", frontendURL),
		IPHashSecret:  getEnv("SOCIAL_IP_HASH_SECRET", jwtSecret),
		AppAndroidURL: strings.TrimSpace(getEnv("SOCIAL_APP_ANDROID_URL", "")),
		AppIOSURL:     strings.TrimSpace(getEnv("SOCIAL_APP_IOS_URL", "")),
		Feed:          LoadSocialFeed(),
	}
}

func LoadSocialFeed() SocialFeedConfig {
	return SocialFeedConfig{
		Enabled: getEnvBool("SOCIAL_FEED_ENABLED", false),
		Storage: storage.S3Config{
			Endpoint:      getEnv("SOCIAL_STORAGE_ENDPOINT", ""),
			Region:        getEnv("SOCIAL_STORAGE_REGION", "us-east-1"),
			Bucket:        getEnv("SOCIAL_STORAGE_BUCKET", ""),
			AccessKey:     getEnv("SOCIAL_STORAGE_ACCESS_KEY", ""),
			SecretKey:     getEnv("SOCIAL_STORAGE_SECRET_KEY", ""),
			UsePathStyle:  true,
			PresignExpiry: 15 * time.Minute,
		},
		MediaBaseURL:   getEnv("SOCIAL_MEDIA_BASE_URL", ""),
		LinkSecret:     getEnv("SOCIAL_MEDIA_LINK_SECRET", ""),
		UserQuotaBytes: getEnvInt64("SOCIAL_MEDIA_USER_QUOTA_BYTES", 1<<30),
		TotalCapBytes:  getEnvInt64("SOCIAL_MEDIA_TOTAL_CAP_BYTES", 40<<30),
		VipsBin:        getEnv("SOCIAL_VIPS_BIN", "vipsthumbnail"),
		VideoEnabled:   getEnvBool("SOCIAL_VIDEO_ENABLED", false),
		FfmpegBin:      getEnv("SOCIAL_FFMPEG_BIN", "ffmpeg"),
		FfprobeBin:     getEnv("SOCIAL_FFPROBE_BIN", "ffprobe"),
	}
}

func LoadSelfServe() SelfServeConfig {
	grace, invalid := parseGraceDays(os.Getenv("SELF_SERVE_GRACE_DAYS"))
	return SelfServeConfig{
		BotEmail:         getEnv("SELF_SERVE_BOT_EMAIL", "self-serve-bot@zyad.cloud"),
		DealOwnerEmail:   getEnv("SELF_SERVE_DEAL_OWNER_EMAIL", ""),
		FreeProductSKU:   getEnv("SELF_SERVE_FREE_PRODUCT_SKU", "FREE"),
		GraceDays:        grace,
		GraceDaysInvalid: invalid,
	}
}

// parseGraceDays: kosong → default; bukan angka atau di luar 0–60 → default dan invalid=true.
func parseGraceDays(raw string) (days int, invalid bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return defaultSelfServeGraceDays, false
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 0 || n > 60 {
		return defaultSelfServeGraceDays, true
	}
	return n, false
}

func LoadHTTP() HTTPConfig {
	return HTTPConfig{
		ReadTimeoutSeconds:  getEnvInt("HTTP_READ_TIMEOUT_SECONDS", 15),
		WriteTimeoutSeconds: getEnvInt("HTTP_WRITE_TIMEOUT_SECONDS", 15),
		IdleTimeoutSeconds:  getEnvInt("HTTP_IDLE_TIMEOUT_SECONDS", 60),
	}
}

func LoadMultiTenant() MultiTenantConfig {
	primary := normalizeDomain(getEnv("PLATFORM_PRIMARY_DOMAIN", ""))
	defaultCNAME := ""
	if primary != "" {
		defaultCNAME = "domains." + primary
	}
	return MultiTenantConfig{
		PlatformOrganizationID:   getEnv("PLATFORM_ORGANIZATION_ID", getEnv("APP_ORGANIZATION_ID", "")),
		PlatformOrganizationSlug: getEnv("PLATFORM_ORGANIZATION_SLUG", "zyad-cloud"),
		PlatformOrganizationName: getEnv("PLATFORM_ORGANIZATION_NAME", "Zyad Cloud"),
		PlatformPrimaryDomain:    primary,
		ReservedSubdomains: normalizeList(getEnvList(
			"PLATFORM_RESERVED_SUBDOMAINS",
			[]string{"www", "api", "app", "admin", "talent", "bootcamp", "career", "academy"},
		)),
		TrustedProxyCIDRs:      getEnvList("TRUSTED_PROXY_CIDRS", nil),
		TrustForwardedHost:     getEnvBool("TRUST_FORWARDED_HOST", false),
		DefaultDataPlacement:   strings.ToLower(getEnv("TENANT_DEFAULT_DATA_PLACEMENT", "shared")),
		CustomDomainTLSEnabled: getEnvBool("CUSTOM_DOMAIN_TLS_ENABLED", false),
		CustomDomainAskToken:   strings.TrimSpace(getEnv("CUSTOM_DOMAIN_ASK_TOKEN", "")),
		CustomDomainCNAME:      normalizeDomain(getEnv("CUSTOM_DOMAIN_CNAME", defaultCNAME)),
		CustomDomainPublicIP:   strings.TrimSpace(getEnv("CUSTOM_DOMAIN_PUBLIC_IP", "")),
	}
}

func LoadMail() MailConfig {
	return MailConfig{
		Host:     getEnv("MAIL_HOST", ""),
		Port:     getEnvInt("MAIL_PORT", 587),
		User:     getEnv("MAIL_USER", ""),
		Password: getEnv("MAIL_PASSWORD", ""),
		From:     getEnv("MAIL_FROM", ""),
		Secure:   getEnvBool("MAIL_SECURE", false),
		TLS:      getEnvBool("MAIL_TLS", true),

		MailboxAllowPrivateHosts: getEnvBool("MAILBOX_ALLOW_PRIVATE_HOSTS", false),
		MailSyncIntervalSeconds:  getEnvInt("MAIL_SYNC_INTERVAL_SECONDS", 300),
		MailSyncInitialDays:      getEnvInt("MAIL_SYNC_INITIAL_DAYS", 30),
		MailSyncBatchLimit:       getEnvInt("MAIL_SYNC_BATCH_LIMIT", 200),

		MicrosoftOAuthClientID:     getEnv("MICROSOFT_OAUTH_CLIENT_ID", ""),
		MicrosoftOAuthClientSecret: getEnv("MICROSOFT_OAUTH_CLIENT_SECRET", ""),
		MicrosoftOAuthTenant:       getEnv("MICROSOFT_OAUTH_TENANT", "common"),
		MicrosoftOAuthRedirectURL: getEnv("MICROSOFT_OAUTH_REDIRECT_URL",
			strings.TrimRight(getEnv("APP_FRONTEND_URL", "http://localhost:3001"), "/")+"/oauth/microsoft/callback"),
	}
}

func LoadNotification() NotificationConfig {
	return NotificationConfig{
		DefaultLocale:         getEnv("NOTIFICATION_DEFAULT_LOCALE", "id-ID"),
		ProviderMode:          getEnv("NOTIFICATION_PROVIDER_MODE", "mail"),
		MaxAttempts:           getEnvInt("NOTIFICATION_MAX_ATTEMPTS", 3),
		WorkerIntervalSeconds: getEnvInt("NOTIFICATION_WORKER_INTERVAL_SECONDS", 10),
		WorkerBatchSize:       getEnvInt("NOTIFICATION_WORKER_BATCH_SIZE", 20),
	}
}

func LoadStorage() StorageConfig {
	return StorageConfig{
		Driver:    strings.ToLower(getEnv("STORAGE_DRIVER", "local")),
		LocalPath: getEnv("STORAGE_LOCAL_PATH", "./storage"),

		S3Endpoint:      getEnv("STORAGE_S3_ENDPOINT", ""),
		S3Region:        getEnv("STORAGE_S3_REGION", "us-east-1"),
		S3Bucket:        getEnv("STORAGE_S3_BUCKET", ""),
		S3AccessKey:     getEnv("STORAGE_S3_ACCESS_KEY", ""),
		S3SecretKey:     getEnv("STORAGE_S3_SECRET_KEY", ""),
		S3UsePathStyle:  getEnvBool("STORAGE_S3_USE_PATH_STYLE", true),
		S3PresignExpiry: getEnvDuration("STORAGE_S3_PRESIGN_EXPIRY", 15*time.Minute),
	}
}

func LoadMikrotik() MikrotikConfig {
	return MikrotikConfig{
		Host:     getEnv("MIKROTIK_HOST", ""),
		Username: getEnv("MIKROTIK_USERNAME", ""),
		Password: getEnv("MIKROTIK_PASSWORD", ""),

		AllowedPrivateCIDRs: parseAllowedPrivateCIDRs(getEnv("MIKROTIK_ALLOWED_PRIVATE_CIDRS", "")),
		SetupAllowREST:      getEnvBool("MIKROTIK_SETUP_ALLOW_REST", false),
		IsolationMode:       parseIsolationMode(getEnv("MIKROTIK_ISOLATION_MODE", "")),

		SetupPlatformHost: getEnv("MIKROTIK_SETUP_PLATFORM_HOST", getEnv("APP_URL", "")),
		SetupPayHost:      getEnv("MIKROTIK_SETUP_PAY_HOST", getEnv("APP_FRONTEND_URL", "")),
		SetupExtraHosts:   getEnvList("MIKROTIK_SETUP_EXTRA_HOSTS", nil),
		VPN: MikrotikVPNConfig{
			Enabled:         getEnvBool("MIKROTIK_VPN_ENABLED", false),
			Endpoint:        getEnv("MIKROTIK_VPN_ENDPOINT", ""),
			OpenVPNPort:     getEnvInt("MIKROTIK_VPN_OPENVPN_PORT", 1194),
			OpenVPNCAFile:   getEnv("MIKROTIK_VPN_OPENVPN_CA_FILE", ""),
			WireGuardPort:   getEnvInt("MIKROTIK_VPN_WIREGUARD_PORT", 51820),
			WireGuardPubKey: getEnv("MIKROTIK_VPN_WIREGUARD_PUBLIC_KEY", ""),
			HubToken:        getEnv("MIKROTIK_VPN_HUB_TOKEN", ""),
		},
	}
}

// forbiddenAllowRanges may never be (even partly) inside the tenant router
// allow list: loopback, link-local (incl. cloud metadata), "this network",
// unspecified and multicast.
var forbiddenAllowRanges = []netip.Prefix{
	netip.MustParsePrefix("127.0.0.0/8"),
	netip.MustParsePrefix("::1/128"),
	netip.MustParsePrefix("169.254.0.0/16"),
	netip.MustParsePrefix("fe80::/10"),
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("::/128"),
	netip.MustParsePrefix("224.0.0.0/4"),
	netip.MustParsePrefix("ff00::/8"),
	// VPN hub range: reachable only per router through its own /32.
	netip.MustParsePrefix("198.18.0.0/15"),
}

// parseAllowedPrivateCIDRs parses a comma-separated CIDR list. Invalid entries
// and any prefix that overlaps a forbidden range are skipped, so a typo or an
// over-wide prefix in env (e.g. 64.0.0.0/2, which contains 127/8) can never
// widen what tenant routers are allowed to reach. Choosing a narrow range that
// holds only tenant routers stays the operator's responsibility.
func parseAllowedPrivateCIDRs(raw string) []netip.Prefix {
	var prefixes []netip.Prefix
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		prefix, err := netip.ParsePrefix(part)
		if err != nil || overlapsForbidden(prefix) {
			continue
		}
		prefixes = append(prefixes, prefix)
	}
	return prefixes
}

func overlapsForbidden(p netip.Prefix) bool {
	for _, f := range forbiddenAllowRanges {
		if p.Overlaps(f) {
			return true
		}
	}
	return false
}

func LoadDoku() DokuConfig {
	return DokuConfig{
		BaseURL:  getEnv("DOKU_BASE_URL", "https://api-sandbox.doku.com"),
		ClientID: getEnv("DOKU_CLIENT_ID", ""),
		// DOKU_ACTIVE_SECRET is the Back Office "Secret Key" (SK-...);
		// DOKU_SECRET_KEY is accepted as an explicit alias.
		SecretKey: getEnv("DOKU_SECRET_KEY", getEnv("DOKU_ACTIVE_SECRET", "")),
		APIKey:    getEnv("DOKU_API_KEY", ""),
	}
}

func LoadDomainRegistrar(mt MultiTenantConfig) DomainRegistrarConfig {
	driver := strings.ToLower(strings.TrimSpace(getEnv("DOMAIN_REGISTRAR_DRIVER", "mock")))
	if driver != "idcloudhost" {
		driver = "mock"
	}
	cfDriver := strings.ToLower(strings.TrimSpace(getEnv("CLOUDFLARE_DNS_DRIVER", "mock")))
	if cfDriver != "cloudflare" {
		cfDriver = "mock"
	}
	targetIP := strings.TrimSpace(getEnv("DOMAIN_AUTO_DNS_TARGET_IPV4", mt.CustomDomainPublicIP))
	return DomainRegistrarConfig{
		Driver:                   driver,
		IDCloudHostBaseURL:       getEnv("IDCLOUDHOST_API_BASE_URL", "https://api.srs.idch.co.id/v1"),
		IDCloudHostAPIKey:        strings.TrimSpace(getEnv("IDCLOUDHOST_API_KEY", "")),
		IDCloudHostWebhookSecret: strings.TrimSpace(getEnv("IDCLOUDHOST_WEBHOOK_SECRET", "")),
		MockInitialBalanceIDR:    int64(getEnvInt("DOMAIN_REGISTRAR_MOCK_BALANCE_IDR", 5000000)),
		MinBalanceAlertIDR:       int64(getEnvInt("DOMAIN_REGISTRAR_MIN_BALANCE_ALERT_IDR", 1000000)),
		CloudflareDNSDriver:      cfDriver,
		CloudflareBaseURL:        getEnv("CLOUDFLARE_API_BASE_URL", "https://api.cloudflare.com/client/v4"),
		CloudflareAPIToken:       strings.TrimSpace(getEnv("CLOUDFLARE_API_TOKEN", "")),
		CloudflareAccountID:      strings.TrimSpace(getEnv("CLOUDFLARE_ACCOUNT_ID", "")),
		AutoDNSTargetIPv4:        targetIP,
		HTTPTimeoutSeconds:       getEnvInt("DOMAIN_REGISTRAR_HTTP_TIMEOUT_SECONDS", 30),
		WorkerIntervalSeconds:    getEnvInt("DOMAIN_REGISTRAR_WORKER_INTERVAL_SECONDS", 30),
	}
}

func LoadWhatsApp() WhatsAppConfig {
	return WhatsAppConfig{
		Provider:                 getEnv("WHATSAPP_PROVIDER", "noop"),
		URL:                      getEnv("WHATSAPP_API_URL", ""),
		APIKey:                   getEnv("WHATSAPP_API_KEY", ""),
		Session:                  getEnv("WHATSAPP_API_SESSION", ""),
		Sender:                   getEnv("WHATSAPP_SENDER", ""),
		CallbackURL:              getEnv("WHATSAPP_API_URL_CALLBACK", ""),
		TimeoutSeconds:           getEnvInt("WHATSAPP_TIMEOUT_SECONDS", 15),
		WebhookHMACKey:           getEnv("WHATSAPP_WEBHOOK_HMAC_KEY", ""),
		Engine:                   getEnv("WHATSAPP_ENGINE", "GOWS"),
		SendRatePerMinute:        getEnvInt("WHATSAPP_SEND_RATE_PER_MINUTE", 20),
		WorkerIntervalSeconds:    getEnvInt("WHATSAPP_WORKER_INTERVAL_SECONDS", 1),
		ReconcileIntervalSeconds: getEnvInt("WHATSAPP_RECONCILE_INTERVAL_SECONDS", 300),
		TelegramBot:              getEnv("TELEGRAM_BOT_TOKEN", ""),
		ForumChatID:              getEnv("LUNADESK_FORUM_CHATID", ""),
		TopikNews:                getEnv("TOPIK_NEWS", ""),
	}
}

func LoadDiscord() DiscordConfig {
	return DiscordConfig{
		Provider:         getEnv("DISCORD_PROVIDER", "noop"),
		Enabled:          getEnvBool("DISCORD_ENABLED", false),
		WebhookURL:       getEnv("DISCORD_WEBHOOK_URL", ""),
		BotToken:         getEnv("DISCORD_BOT_TOKEN", ""),
		DefaultChannelID: getEnv("DISCORD_DEFAULT_CHANNEL_ID", ""),
		Username:         getEnv("DISCORD_USERNAME", ""),
		AvatarURL:        getEnv("DISCORD_AVATAR_URL", ""),
	}
}

func LoadSecurity() SecurityConfig {
	return SecurityConfig{
		EncryptionKey: getEnv("ENCRYPTION_KEY", ""),
	}
}

func getEnv(key, fallback string) string {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return fallback
	}
	return value
}

func getEnvInt(key string, fallback int) int {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return fallback
	}
	n, err := strconv.Atoi(value)
	if err != nil {
		return fallback
	}
	return n
}

func getEnvInt64(key string, fallback int64) int64 {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return fallback
	}
	n, err := strconv.ParseInt(value, 10, 64)
	if err != nil || n <= 0 {
		return fallback
	}
	return n
}

func getEnvBool(key string, fallback bool) bool {
	value := strings.TrimSpace(strings.ToLower(os.Getenv(key)))
	if value == "" {
		return fallback
	}
	switch value {
	case "1", "true", "yes", "y", "on":
		return true
	case "0", "false", "no", "n", "off":
		return false
	default:
		return fallback
	}
}

func getEnvDuration(key string, fallback time.Duration) time.Duration {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return fallback
	}
	d, err := time.ParseDuration(value)
	if err != nil || d <= 0 {
		return fallback
	}
	return d
}

func getEnvList(key string, fallback []string) []string {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return append([]string(nil), fallback...)
	}

	items := strings.Split(value, ",")
	result := make([]string, 0, len(items))
	for _, item := range items {
		if item = strings.TrimSpace(item); item != "" {
			result = append(result, item)
		}
	}
	return result
}

func normalizeDomain(value string) string {
	return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(value)), ".")
}

func normalizeList(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	result := make([]string, 0, len(values))
	for _, value := range values {
		value = normalizeDomain(value)
		if value == "" {
			continue
		}
		if _, exists := seen[value]; exists {
			continue
		}
		seen[value] = struct{}{}
		result = append(result, value)
	}
	return result
}

func loadDotEnv(path string) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()

	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		key, value, ok := parseDotEnvLine(scanner.Text())
		if !ok {
			continue
		}
		if _, exists := os.LookupEnv(key); exists {
			continue
		}
		if err := os.Setenv(key, value); err != nil {
			return err
		}
	}
	return scanner.Err()
}

func loadDefaultDotEnv() error {
	path, err := findUp(".env")
	if err != nil {
		return err
	}
	return loadDotEnv(path)
}

func findUp(name string) (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}

	for {
		path := filepath.Join(dir, name)
		if _, err := os.Stat(path); err == nil {
			return path, nil
		}

		parent := filepath.Dir(dir)
		if parent == dir {
			return "", os.ErrNotExist
		}
		dir = parent
	}
}

func parseDotEnvLine(line string) (string, string, bool) {
	line = strings.TrimSpace(line)
	if line == "" || strings.HasPrefix(line, "#") {
		return "", "", false
	}

	line = strings.TrimPrefix(line, "export ")
	key, value, found := strings.Cut(line, "=")
	if !found {
		return "", "", false
	}

	key = strings.TrimSpace(key)
	if key == "" {
		return "", "", false
	}

	value = strings.TrimSpace(value)
	if len(value) >= 2 {
		quote := value[0]
		if (quote == '"' || quote == '\'') && value[len(value)-1] == quote {
			value = value[1 : len(value)-1]
		}
	}

	return key, value, true
}

// parseIsolationMode normalizes MIKROTIK_ISOLATION_MODE; anything other than
// "on" or "dry_run" (case-insensitive) is treated as "off" so a typo never enables the engine.
func parseIsolationMode(raw string) string {
	switch mode := strings.ToLower(strings.TrimSpace(raw)); mode {
	case "on", "dry_run":
		return mode
	default:
		return "off"
	}
}
