package mailsender

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"zyad.cloud/internal/core/crypto"
	"zyad.cloud/internal/platform/mail"
)

const (
	resolverTTL          = 60 * time.Second
	resolverQueryTimeout = 3 * time.Second

	// DecryptFailedMessage disimpan ke last_test_error saat password transport
	// tidak bisa didekripsi (mis. APP_SECRET berganti).
	DecryptFailedMessage = "Kredensial tidak bisa dibaca, simpan ulang password"

	SourceDB  = "db"
	SourceEnv = "env"
)

// Resolved adalah pilihan mailer + identitas pengirim untuk satu kategori.
// Untuk Source "env" hanya Mailer yang terisi (perilaku lama).
type Resolved struct {
	Mailer      mail.Mailer
	From        string
	FromName    string
	ReplyTo     string
	ReplyToName string
	TransportID string
	Source      string
}

type resolverStore interface {
	FindActiveSenderWithTransport(ctx context.Context, category Category) (Sender, Transport, error)
	RecordTransportTest(ctx context.Context, id, status, errMsg string, at time.Time) error
}

type ResolverOption func(*Resolver)

func WithClock(now func() time.Time) ResolverOption {
	return func(r *Resolver) { r.now = now }
}

// WithQueryTimeout mengubah batas waktu query store (default 3 detik).
func WithQueryTimeout(d time.Duration) ResolverOption {
	return func(r *Resolver) { r.timeout = d }
}

func WithMailerFactory(f func(mail.SMTPConfig) mail.Mailer) ResolverOption {
	return func(r *Resolver) { r.newMailer = f }
}

type cacheEntry struct {
	resolved  Resolved
	expiresAt time.Time
}

// Resolver memilih mailer per kategori dari DB, dengan fallback ke mailer env.
type Resolver struct {
	store        resolverStore
	fallback     mail.Mailer
	secret       string
	allowPrivate bool
	now          func() time.Time
	newMailer    func(mail.SMTPConfig) mail.Mailer

	timeout time.Duration

	mu    sync.Mutex
	cache map[Category]cacheEntry
	gen   uint64
}

func NewResolver(store resolverStore, fallback mail.Mailer, secret string, allowPrivate bool, opts ...ResolverOption) *Resolver {
	r := &Resolver{
		store:        store,
		fallback:     fallback,
		secret:       secret,
		allowPrivate: allowPrivate,
		now:          time.Now,
		newMailer:    func(cfg mail.SMTPConfig) mail.Mailer { return mail.NewSMTPMailer(cfg) },
		cache:        make(map[Category]cacheEntry),
		timeout:      resolverQueryTimeout,
	}
	for _, opt := range opts {
		opt(r)
	}
	return r
}

// Invalidate membuang seluruh cache; dipanggil setelah transport/pengirim disimpan.
// Load yang sedang berjalan saat Invalidate dipanggil tidak akan menyimpan hasilnya.
func (r *Resolver) Invalidate() {
	r.mu.Lock()
	r.cache = make(map[Category]cacheEntry)
	r.gen++
	r.mu.Unlock()
}

// Resolve tidak pernah gagal: kondisi apa pun yang tidak bisa dipakai jatuh ke mailer env.
// Lock hanya melindungi cache; query ke store berjalan di luar lock agar satu
// kategori yang lambat tidak menahan kategori lain.
func (r *Resolver) Resolve(ctx context.Context, category Category) Resolved {
	if !category.Valid() {
		category = CategorySupport
	}

	r.mu.Lock()
	if e, ok := r.cache[category]; ok && r.now().Before(e.expiresAt) {
		r.mu.Unlock()
		return e.resolved
	}
	gen := r.gen
	r.mu.Unlock()

	res, cacheable := r.load(ctx, category)
	if cacheable {
		r.mu.Lock()
		if r.gen == gen {
			r.cache[category] = cacheEntry{resolved: res, expiresAt: r.now().Add(resolverTTL)}
		}
		r.mu.Unlock()
	}
	return res
}

// load mengembalikan hasil dan apakah hasil itu boleh di-cache.
func (r *Resolver) load(ctx context.Context, category Category) (Resolved, bool) {
	qctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()

	sender, transport, err := r.store.FindActiveSenderWithTransport(qctx, category)
	switch {
	case errors.Is(err, ErrNotFound):
		return r.envResolved(), true
	case err != nil:
		slog.Error("mail sender: gagal memuat pengirim, memakai mailer env", "category", string(category), "error", err)
		return r.envResolved(), false
	}
	if !sender.IsActive || !transport.IsActive {
		return r.envResolved(), true
	}

	password := ""
	if transport.PasswordEncrypted != "" {
		password, err = crypto.DecryptSecret(r.secret, transport.PasswordEncrypted)
		if err != nil {
			slog.Error("mail sender: dekripsi password transport gagal, memakai mailer env",
				"transport_id", transport.ID, "category", string(category))
			rctx, rcancel := context.WithTimeout(ctx, r.timeout)
			defer rcancel()
			if recErr := r.store.RecordTransportTest(rctx, transport.ID, "failed", DecryptFailedMessage, r.now()); recErr != nil {
				slog.Error("mail sender: gagal mencatat status transport", "transport_id", transport.ID, "error", recErr)
			}
			return r.envResolved(), true
		}
	}

	cfg := mail.SMTPConfig{
		Host:        transport.Host,
		Port:        transport.Port,
		User:        transport.Username,
		Password:    password,
		From:        sender.FromEmail,
		DialControl: mail.PublicDialControl(r.allowPrivate),
	}
	switch transport.Security {
	case "ssl":
		cfg.Secure = true
	case "starttls":
		cfg.TLS = true
		cfg.RequireTLS = true
	}

	return Resolved{
		Mailer:      r.newMailer(cfg),
		From:        sender.FromEmail,
		FromName:    sender.FromName,
		ReplyTo:     sender.ReplyToEmail,
		ReplyToName: sender.ReplyToName,
		TransportID: transport.ID,
		Source:      SourceDB,
	}, true
}

func (r *Resolver) envResolved() Resolved {
	return Resolved{Mailer: r.fallback, Source: SourceEnv}
}
