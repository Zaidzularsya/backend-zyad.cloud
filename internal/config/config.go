package config

import (
	"fmt"
	"net/netip"
	"sync"
	"time"

	"zyad.cloud/internal/platform/storage"
)

type Config struct {
	App          AppConfig
	Database     DatabaseConfig
	Redis        RedisConfig
	Auth         AuthConfig
	SeedAdmin    SeedAdminConfig
	Notification NotificationConfig
	HTTP         HTTPConfig
	MultiTenant  MultiTenantConfig
	Mail         MailConfig
	Mikrotik     MikrotikConfig
	Doku         DokuConfig
	WhatsApp     WhatsAppConfig
	Discord      DiscordConfig
	Security     SecurityConfig
	Storage      StorageConfig
	SelfServe       SelfServeConfig
	Social          SocialConfig
	DomainRegistrar DomainRegistrarConfig
}

var loadEnvOnce sync.Once

func Load() Config {
	loadEnvOnce.Do(func() {
		_ = loadDefaultDotEnv()
	})

	app := LoadApp()
	auth := LoadAuth()
	mt := LoadMultiTenant()
	return Config{
		App:             app,
		Database:        LoadDatabase(),
		Redis:           LoadRedis(),
		Auth:            auth,
		SeedAdmin:       LoadSeedAdmin(),
		Notification:    LoadNotification(),
		HTTP:            LoadHTTP(),
		MultiTenant:     mt,
		Mail:            LoadMail(),
		Mikrotik:        LoadMikrotik(),
		Doku:            LoadDoku(),
		WhatsApp:        LoadWhatsApp(),
		Discord:         LoadDiscord(),
		Security:        LoadSecurity(),
		Storage:         LoadStorage(),
		SelfServe:       LoadSelfServe(),
		Social:          LoadSocial(app.FrontendURL, auth.Secret),
		DomainRegistrar: LoadDomainRegistrar(mt),
	}
}

type AppConfig struct {
	Name           string
	Host           string
	URL            string
	FrontendURL    string
	Secret         string
	Version        string
	Port           int
	OrganizationID string
	Env            string
	// ReceivableManualCreation membuka pembuatan invoice/pelanggan manual lewat HTTP.
	// Default mati: pelanggan hanya lewat kontak CRM.
	ReceivableManualCreation bool
}

type DatabaseConfig struct {
	Type                  string
	Host                  string
	Port                  int
	Username              string
	Password              string
	Name                  string
	Schema                string
	SSLMode               string
	ConnectTimeoutSeconds int
}

type RedisConfig struct {
	Host     string
	Port     int
	Password string
}

type AuthConfig struct {
	Secret                     string
	ExpiresIn                  string
	RefreshSecret              string
	RefreshExpiresIn           string
	RememberMeRefreshExpiresIn string
	ResetTokenExpiresIn        string
	VerificationTokenExpiresIn string
	OTPExpiresIn               string
	OTPMaxAttempts             int
	PasswordMinLength          int
	PasswordRegisterEnabled    bool
	CookieSecret               string
	CookieExpiresIn            string
	Google                     GoogleAuthConfig
}

type GoogleAuthConfig struct {
	Enabled               bool
	ClientIDs             []string
	AutoRegister          bool
	AutoLinkVerifiedEmail bool
	DefaultRole           string
	DefaultStatus         string
}

type SeedAdminConfig struct {
	Name     string
	Username string
	Email    string
	Password string
	WhatsApp string
	Role     string
}

// SocialConfig: social identity features (referral share links).
type SocialConfig struct {
	// ShareURLBase is the origin referral links point to: <base>/r/<code>.
	ShareURLBase string
	// ClaimURLBase is the origin of claim invite links: <base>/claim?token=<token>.
	ClaimURLBase string
	// IPHashSecret keys the HMAC-SHA256 of visitor IPs in attribution events.
	IPHashSecret string
	// AppAndroidURL / AppIOSURL: tautan unduh app (kosong atau https://). Dipakai
	// halaman ringan dan GET /public/social/app-links.
	AppAndroidURL string
	AppIOSURL     string
	// Feed: feed sosial (postingan + foto), di belakang flag SOCIAL_FEED_ENABLED.
	Feed SocialFeedConfig
}

// SocialFeedConfig: konfigurasi feed sosial. Storage = instance S3 terpisah dari storage aset tenant.
type SocialFeedConfig struct {
	Enabled bool
	Storage storage.S3Config
	// MediaBaseURL: awal URL sajian media, mis. https://media.zyad.cloud/v/<env>.
	MediaBaseURL string
	// LinkSecret: secret secure_link nginx untuk menandatangani URL foto.
	LinkSecret     string
	UserQuotaBytes int64
	TotalCapBytes  int64
	VipsBin        string
	// VideoEnabled: terima upload video MP4/MOV (worker butuh ffmpeg + ffprobe).
	VideoEnabled bool
	FfmpegBin    string
	FfprobeBin   string
}

// SelfServeConfig: aktor otomatis checkout self-serve (modul CRM).
type SelfServeConfig struct {
	BotEmail       string
	DealOwnerEmail string // kosong → bot
	// FreeProductSKU: SKU produk katalog platform yang fiturnya menjadi paket gratis workspace baru.
	FreeProductSKU string
	// GraceDays: masa tenggang setelah jatuh tempo sebelum workspace ditangguhkan (0–60).
	GraceDays int
	// GraceDaysInvalid: nilai SELF_SERVE_GRACE_DAYS di luar rentang/bukan angka, sehingga default dipakai.
	GraceDaysInvalid bool
}

type HTTPConfig struct {
	ReadTimeoutSeconds  int
	WriteTimeoutSeconds int
	IdleTimeoutSeconds  int
}

type MultiTenantConfig struct {
	PlatformOrganizationID   string
	PlatformOrganizationSlug string
	PlatformOrganizationName string
	PlatformPrimaryDomain    string
	ReservedSubdomains       []string
	TrustedProxyCIDRs        []string
	TrustForwardedHost       bool
	DefaultDataPlacement     string
	CustomDomainTLSEnabled   bool
	CustomDomainAskToken     string
	CustomDomainCNAME        string
	CustomDomainPublicIP     string
}

type MailConfig struct {
	Host     string
	Port     int
	User     string
	Password string
	From     string
	Secure   bool
	TLS      bool
	// MailboxAllowPrivateHosts lets user-connected mailboxes (CRM email)
	// use private/loopback mail servers. Development only: in production it
	// would let users reach internal services through the SMTP client.
	MailboxAllowPrivateHosts bool
	// MailSyncIntervalSeconds: how often the worker polls every connected
	// mailbox's INBOX over IMAP (Fase 3). Not realtime — IMAP IDLE would be,
	// but needs one held connection per mailbox; polling is simpler to run
	// for many tenants.
	MailSyncIntervalSeconds int
	// MailSyncInitialDays bounds how far back the first sync of a mailbox
	// reaches (INBOX only; Sent is tracked from emails this app sends).
	MailSyncInitialDays int
	// MailSyncBatchLimit caps messages fetched per mailbox per sync pass, so
	// one slow/huge mailbox cannot starve the others.
	MailSyncBatchLimit int
	// MicrosoftOAuth* is the Entra ID app registration used to connect
	// Outlook.com / Microsoft 365 mailboxes (SMTP/IMAP over XOAUTH2).
	// Empty client id disables "Sign in with Microsoft".
	MicrosoftOAuthClientID     string
	MicrosoftOAuthClientSecret string
	// MicrosoftOAuthTenant: "common" (personal + work accounts) by default.
	MicrosoftOAuthTenant string
	// MicrosoftOAuthRedirectURL must match a Web redirect URI of the app
	// registration exactly; defaults to the frontend callback page.
	MicrosoftOAuthRedirectURL string
}

type NotificationConfig struct {
	DefaultLocale         string
	ProviderMode          string
	MaxAttempts           int
	WorkerIntervalSeconds int
	WorkerBatchSize       int
}

type MikrotikConfig struct {
	Host     string
	Username string
	Password string
	// AllowedPrivateCIDRs lists private ranges (e.g. a WireGuard tunnel) that
	// tenant routers may use as host. Parsed from MIKROTIK_ALLOWED_PRIVATE_CIDRS.
	AllowedPrivateCIDRs []netip.Prefix
	// SetupAllowREST enables setup apply/cleanup for routers on the REST
	// transport, which has no real-router evidence yet (default false).
	// Parsed from MIKROTIK_SETUP_ALLOW_REST.
	SetupAllowREST bool
	// IsolationMode controls the isolation engine: "off" (default), "dry_run"
	// or "on". Unknown values fall back to "off". Parsed from MIKROTIK_ISOLATION_MODE.
	IsolationMode string
	// SetupPlatformHost / SetupPayHost / SetupExtraHosts feed the isolir
	// allowlist so operators never type hosts. They accept a bare host or a
	// URL. Parsed from MIKROTIK_SETUP_PLATFORM_HOST (default APP_URL),
	// MIKROTIK_SETUP_PAY_HOST (default APP_FRONTEND_URL) and
	// MIKROTIK_SETUP_EXTRA_HOSTS (comma list; change without a code deploy).
	SetupPlatformHost string
	SetupPayHost      string
	SetupExtraHosts   []string
	// VPN configures the hub for routers without a public IP (MIKROTIK_VPN_*).
	VPN MikrotikVPNConfig
}

// DokuConfig holds DOKU Checkout API credentials. ClientID + SecretKey drive
// the per-request HMAC signature scheme (both outgoing checkout calls and
// incoming notification verification). APIKey is DOKU's newer dashboard-issued
// key (doku_key_...); it is not used by the Checkout API but kept configured
// for other DOKU surfaces.
type DokuConfig struct {
	BaseURL   string
	ClientID  string
	SecretKey string
	APIKey    string
}

type WhatsAppConfig struct {
	Provider       string
	URL            string
	APIKey         string
	Session        string
	Sender         string
	CallbackURL    string
	TimeoutSeconds int
	// WebhookHMACKey is set as config.webhooks[].hmac.key on every WAHA session
	// the app creates, and used to verify X-Webhook-Hmac on inbound webhooks.
	WebhookHMACKey           string
	Engine                   string
	SendRatePerMinute        int
	WorkerIntervalSeconds    int
	ReconcileIntervalSeconds int
	TelegramBot              string
	ForumChatID              string
	TopikNews                string
}

type DiscordConfig struct {
	Provider         string
	Enabled          bool
	WebhookURL       string
	BotToken         string
	DefaultChannelID string
	Username         string
	AvatarURL        string
}

type SecurityConfig struct {
	EncryptionKey string
}

// StorageConfig mengatur penyimpanan file (media upload).
//
// Driver memilih provider aktif:
//   - "local": simpan di disk di bawah LocalPath (default). Di VPS taruh di
//     shared/ agar tahan deploy.
//   - "s3": simpan di object storage S3-compatible (MinIO self-hosted).
//     Field S3* wajib diisi saat Driver == "s3".
type StorageConfig struct {
	Driver    string
	LocalPath string

	S3Endpoint      string
	S3Region        string
	S3Bucket        string
	S3AccessKey     string
	S3SecretKey     string
	S3UsePathStyle  bool
	S3PresignExpiry time.Duration
}

// DomainRegistrarConfig configures the IDCloudHost SRS domain reseller adapter
// and Cloudflare Auto-DNS provisioning. Defaults to "mock" drivers so local
// development and CI never call live registrars or spend balance.
type DomainRegistrarConfig struct {
	Driver                   string // "mock" | "idcloudhost"
	IDCloudHostBaseURL       string
	IDCloudHostAPIKey        string
	IDCloudHostWebhookSecret string
	MockInitialBalanceIDR    int64
	MinBalanceAlertIDR       int64
	CloudflareDNSDriver      string // "mock" | "cloudflare"
	CloudflareBaseURL        string
	CloudflareAPIToken       string
	CloudflareAccountID      string
	AutoDNSTargetIPv4        string
	HTTPTimeoutSeconds       int
	WorkerIntervalSeconds    int
}

func (c AppConfig) Address() string {
	if c.Host == "" {
		return fmt.Sprintf(":%d", c.Port)
	}
	return fmt.Sprintf("%s:%d", c.Host, c.Port)
}
