package mailsender

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"zyad.cloud/internal/core/crypto"
	"zyad.cloud/internal/platform/mail"
)

const testSecret = "test-app-secret"

type fakeStore struct {
	mu        sync.Mutex
	sender    Sender
	transport Transport
	err       error
	calls     int
	recorded  []recordedTest
}

type recordedTest struct{ id, status, msg string }

func (f *fakeStore) FindActiveSenderWithTransport(_ context.Context, _ Category) (Sender, Transport, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.err != nil {
		return Sender{}, Transport{}, f.err
	}
	return f.sender, f.transport, nil
}

func (f *fakeStore) RecordTransportTest(_ context.Context, id, status, msg string, _ time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.recorded = append(f.recorded, recordedTest{id, status, msg})
	return nil
}

type stubMailer struct{ cfg mail.SMTPConfig }

func (stubMailer) Send(context.Context, mail.Message) (mail.Result, error) {
	return mail.Result{}, nil
}

type envMailer struct{}

func (envMailer) Send(context.Context, mail.Message) (mail.Result, error) {
	return mail.Result{}, nil
}

func newStore(t *testing.T, security string) *fakeStore {
	t.Helper()
	enc, err := crypto.EncryptSecret(testSecret, "pw-123")
	if err != nil {
		t.Fatal(err)
	}
	return &fakeStore{
		sender: Sender{
			Category: CategoryBilling, FromEmail: "billing@example.test", FromName: "Billing",
			ReplyToEmail: "reply@example.test", ReplyToName: "Reply", TransportID: "tr-1", IsActive: true,
		},
		transport: Transport{
			ID: "tr-1", Host: "smtp.example.test", Port: 587, Security: security,
			Username: "user", PasswordEncrypted: enc, IsActive: true,
		},
	}
}

type captured struct{ cfgs []mail.SMTPConfig }

func (c *captured) factory(cfg mail.SMTPConfig) mail.Mailer {
	c.cfgs = append(c.cfgs, cfg)
	return stubMailer{cfg: cfg}
}

func TestResolverUsesActiveSender(t *testing.T) {
	store := newStore(t, "starttls")
	cap := &captured{}
	r := NewResolver(store, envMailer{}, testSecret, false, WithMailerFactory(cap.factory))

	got := r.Resolve(context.Background(), CategoryBilling)
	if got.Source != "db" || got.From != "billing@example.test" || got.FromName != "Billing" ||
		got.ReplyTo != "reply@example.test" || got.ReplyToName != "Reply" || got.TransportID != "tr-1" {
		t.Fatalf("unexpected resolved: %+v", got)
	}
	if len(cap.cfgs) != 1 {
		t.Fatalf("factory calls = %d", len(cap.cfgs))
	}
	c := cap.cfgs[0]
	if c.Host != "smtp.example.test" || c.Port != 587 || c.User != "user" || c.Password != "pw-123" || c.From != "billing@example.test" {
		t.Fatalf("unexpected cfg: %+v", c)
	}
	if c.DialControl == nil {
		t.Fatal("DialControl must be set")
	}
}

func TestResolverFallsBackWhenNoSender(t *testing.T) {
	store := &fakeStore{err: ErrNotFound}
	env := envMailer{}
	r := NewResolver(store, env, testSecret, false)
	got := r.Resolve(context.Background(), CategoryInfo)
	if got.Source != "env" || got.Mailer != mail.Mailer(env) || got.From != "" {
		t.Fatalf("unexpected: %+v", got)
	}
}

func TestResolverFallsBackOnOtherStoreError(t *testing.T) {
	store := &fakeStore{err: errors.New("db down")}
	r := NewResolver(store, envMailer{}, testSecret, false)
	r.Resolve(context.Background(), CategoryInfo)
	r.Resolve(context.Background(), CategoryInfo)
	if store.calls != 2 {
		t.Fatalf("non-ErrNotFound errors must not be cached, calls = %d", store.calls)
	}
}

func TestResolverFallsBackWhenTransportInactive(t *testing.T) {
	store := newStore(t, "ssl")
	store.transport.IsActive = false
	r := NewResolver(store, envMailer{}, testSecret, false)
	if got := r.Resolve(context.Background(), CategoryBilling); got.Source != "env" {
		t.Fatalf("want env, got %+v", got)
	}
	store.transport.IsActive = true
	store.sender.IsActive = false
	r.Invalidate()
	if got := r.Resolve(context.Background(), CategoryBilling); got.Source != "env" {
		t.Fatalf("want env for inactive sender, got %+v", got)
	}
}

func TestResolverDecryptFailureFallsBackAndMarksTransport(t *testing.T) {
	store := newStore(t, "ssl")
	r := NewResolver(store, envMailer{}, "another-secret", false)
	got := r.Resolve(context.Background(), CategoryBilling)
	if got.Source != "env" {
		t.Fatalf("want env, got %+v", got)
	}
	if len(store.recorded) != 1 {
		t.Fatalf("recorded = %+v", store.recorded)
	}
	rec := store.recorded[0]
	if rec.id != "tr-1" || rec.status != "failed" || rec.msg != "Kredensial tidak bisa dibaca, simpan ulang password" {
		t.Fatalf("unexpected record: %+v", rec)
	}
}

func TestResolverCachesFor60Seconds(t *testing.T) {
	store := newStore(t, "ssl")
	now := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	r := NewResolver(store, envMailer{}, testSecret, false,
		WithClock(func() time.Time { return now }),
		WithMailerFactory(new(captured).factory))

	r.Resolve(context.Background(), CategoryBilling)
	now = now.Add(59 * time.Second)
	r.Resolve(context.Background(), CategoryBilling)
	if store.calls != 1 {
		t.Fatalf("calls at 59s = %d", store.calls)
	}
	now = now.Add(2 * time.Second)
	r.Resolve(context.Background(), CategoryBilling)
	if store.calls != 2 {
		t.Fatalf("calls at 61s = %d", store.calls)
	}
}

func TestResolverCachesNotFound(t *testing.T) {
	store := &fakeStore{err: ErrNotFound}
	r := NewResolver(store, envMailer{}, testSecret, false)
	r.Resolve(context.Background(), CategoryInfo)
	r.Resolve(context.Background(), CategoryInfo)
	if store.calls != 1 {
		t.Fatalf("calls = %d", store.calls)
	}
}

func TestResolverInvalidateForcesReload(t *testing.T) {
	store := newStore(t, "ssl")
	r := NewResolver(store, envMailer{}, testSecret, false, WithMailerFactory(new(captured).factory))
	r.Resolve(context.Background(), CategoryBilling)
	r.Invalidate()
	r.Resolve(context.Background(), CategoryBilling)
	if store.calls != 2 {
		t.Fatalf("calls = %d", store.calls)
	}
}

func TestResolverMapsSecurityModes(t *testing.T) {
	cases := []struct {
		security           string
		secure, tls, reqTL bool
	}{
		{"ssl", true, false, false},
		{"starttls", false, true, true},
		{"none", false, false, false},
	}
	for _, tc := range cases {
		t.Run(tc.security, func(t *testing.T) {
			store := newStore(t, tc.security)
			cap := &captured{}
			r := NewResolver(store, envMailer{}, testSecret, true, WithMailerFactory(cap.factory))
			r.Resolve(context.Background(), CategoryBilling)
			if len(cap.cfgs) != 1 {
				t.Fatalf("factory calls = %d", len(cap.cfgs))
			}
			c := cap.cfgs[0]
			if c.Secure != tc.secure || c.TLS != tc.tls || c.RequireTLS != tc.reqTL {
				t.Fatalf("cfg = %+v", c)
			}
		})
	}
}

func TestResolverUnknownCategoryUsesSupport(t *testing.T) {
	store := newStore(t, "ssl")
	var asked Category
	r := NewResolver(&categorySpy{fakeStore: store, asked: &asked}, envMailer{}, testSecret, false,
		WithMailerFactory(new(captured).factory))
	r.Resolve(context.Background(), Category("bogus"))
	if asked != CategorySupport {
		t.Fatalf("asked %q", asked)
	}
}

type categorySpy struct {
	*fakeStore
	asked *Category
}

func (s *categorySpy) FindActiveSenderWithTransport(ctx context.Context, c Category) (Sender, Transport, error) {
	*s.asked = c
	return s.fakeStore.FindActiveSenderWithTransport(ctx, c)
}

// blockingStore menahan query untuk kategori tertentu sampai release ditutup
// atau ctx selesai.
type blockingStore struct {
	*fakeStore
	block   Category
	entered chan struct{}
	release chan struct{}
}

func (b *blockingStore) FindActiveSenderWithTransport(ctx context.Context, c Category) (Sender, Transport, error) {
	if c == b.block {
		select {
		case b.entered <- struct{}{}:
		default:
		}
		select {
		case <-b.release:
		case <-ctx.Done():
			return Sender{}, Transport{}, ctx.Err()
		}
	}
	return b.fakeStore.FindActiveSenderWithTransport(ctx, c)
}

func TestResolverSlowCategoryDoesNotBlockOthers(t *testing.T) {
	bs := &blockingStore{fakeStore: newStore(t, "ssl"), block: CategoryInfo,
		entered: make(chan struct{}, 1), release: make(chan struct{})}
	r := NewResolver(bs, envMailer{}, testSecret, false, WithMailerFactory(new(captured).factory))
	// billing di-cache sebelum info mulai menggantung.
	r.Resolve(context.Background(), CategoryBilling)

	done := make(chan struct{})
	go func() { r.Resolve(context.Background(), CategoryInfo); close(done) }()
	<-bs.entered

	finished := make(chan string, 2)
	go func() { finished <- r.Resolve(context.Background(), CategoryBilling).Source }() // cached
	go func() { finished <- r.Resolve(context.Background(), CategoryAccount).Source }() // cold
	for i := 0; i < 2; i++ {
		select {
		case src := <-finished:
			if src != "db" {
				t.Fatalf("source = %s", src)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("Resolve blocked by slow category")
		}
	}
	close(bs.release)
	<-done
}

func TestResolverInvalidateDuringLoadDoesNotCacheStale(t *testing.T) {
	bs := &blockingStore{fakeStore: newStore(t, "ssl"), block: CategoryBilling,
		entered: make(chan struct{}, 1), release: make(chan struct{})}
	r := NewResolver(bs, envMailer{}, testSecret, false, WithMailerFactory(new(captured).factory))

	done := make(chan struct{})
	go func() { r.Resolve(context.Background(), CategoryBilling); close(done) }()
	<-bs.entered
	r.Invalidate()
	close(bs.release)
	<-done

	r.Resolve(context.Background(), CategoryBilling)
	if bs.calls != 2 {
		t.Fatalf("stale result was cached, calls = %d", bs.calls)
	}
}

func TestResolverQueryTimeoutFallsBackToEnv(t *testing.T) {
	bs := &blockingStore{fakeStore: newStore(t, "ssl"), block: CategoryBilling,
		entered: make(chan struct{}, 1), release: make(chan struct{})}
	r := NewResolver(bs, envMailer{}, testSecret, false, WithQueryTimeout(20*time.Millisecond))

	start := time.Now()
	got := r.Resolve(context.Background(), CategoryBilling)
	if got.Source != "env" {
		t.Fatalf("want env, got %+v", got)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatal("timeout not honored")
	}
}

func TestResolverConcurrentMixedCategories(t *testing.T) {
	store := newStore(t, "starttls")
	r := NewResolver(store, envMailer{}, testSecret, false, WithMailerFactory(new(syncCaptured).factory))
	cats := AllCategories()
	var wg sync.WaitGroup
	for i := 0; i < 64; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if i%16 == 0 {
				r.Invalidate()
			}
			r.Resolve(context.Background(), cats[i%len(cats)])
		}(i)
	}
	wg.Wait()
}

type syncCaptured struct{ mu sync.Mutex }

func (c *syncCaptured) factory(cfg mail.SMTPConfig) mail.Mailer {
	c.mu.Lock()
	defer c.mu.Unlock()
	return stubMailer{cfg: cfg}
}
