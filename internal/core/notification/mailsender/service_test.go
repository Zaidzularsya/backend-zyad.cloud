package mailsender

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"zyad.cloud/internal/core/crypto"
	coreerrors "zyad.cloud/internal/core/errors"
	"zyad.cloud/internal/platform/mail"
)

type memStore struct {
	transports []Transport
	senders    []Sender
	counts     map[Category]int
	recorded   []recordedTest
	lastNewEnc string
	upserted   *Sender
}

func (m *memStore) ListTransports(context.Context) ([]Transport, error) { return m.transports, nil }
func (m *memStore) FindTransport(_ context.Context, id string) (Transport, error) {
	for _, t := range m.transports {
		if t.ID == id {
			return t, nil
		}
	}
	return Transport{}, ErrNotFound
}
func (m *memStore) CreateTransport(_ context.Context, t *Transport, _ AuditContext) error {
	if len(m.transports) > 0 {
		return ErrTransportExists
	}
	t.ID = "11111111-1111-1111-1111-111111111111"
	m.transports = append(m.transports, *t)
	return nil
}
func (m *memStore) UpdateTransport(_ context.Context, t Transport, newEnc string, _ AuditContext) error {
	m.lastNewEnc = newEnc
	for i := range m.transports {
		if m.transports[i].ID == t.ID {
			enc := m.transports[i].PasswordEncrypted
			if newEnc != "" {
				enc = newEnc
			}
			t.PasswordEncrypted = enc
			m.transports[i] = t
			return nil
		}
	}
	return ErrNotFound
}
func (m *memStore) RecordTransportTest(_ context.Context, id, status, msg string, _ time.Time) error {
	m.recorded = append(m.recorded, recordedTest{id, status, msg})
	return nil
}
func (m *memStore) ListSenders(context.Context) ([]Sender, error) { return m.senders, nil }
func (m *memStore) UpsertSender(_ context.Context, s *Sender, _ AuditContext) error {
	m.upserted = s
	return nil
}
func (m *memStore) CountTemplatesByCategory(context.Context) (map[Category]int, error) {
	return m.counts, nil
}

type fakeResolver struct {
	invalidated int
	resolved    Resolved
}

func (f *fakeResolver) Invalidate()                                { f.invalidated++ }
func (f *fakeResolver) Resolve(context.Context, Category) Resolved { return f.resolved }

type captureMailer struct {
	cfg mail.SMTPConfig
	msg mail.Message
	err error
}

func (c *captureMailer) Send(_ context.Context, m mail.Message) (mail.Result, error) {
	c.msg = m
	if c.err != nil {
		return mail.Result{}, c.err
	}
	return mail.Result{MessageID: "mid-1"}, nil
}

func newTestService(store *memStore, cm *captureMailer) (*Service, *fakeResolver) {
	res := &fakeResolver{}
	svc := NewService(store, res, testSecret, false, WithServiceMailerFactory(func(cfg mail.SMTPConfig) mail.Mailer {
		cm.cfg = cfg
		return cm
	}))
	return svc, res
}

func validTransportReq() TransportRequest {
	return TransportRequest{Name: "Utama", Host: "smtp.example.test", Port: 465, Security: "ssl", Username: "user@example.test", Password: "s3cret-pw"}
}

func appErr(t *testing.T, err error) *coreerrors.AppError {
	t.Helper()
	var ae *coreerrors.AppError
	if !errors.As(err, &ae) {
		t.Fatalf("want AppError, got %v", err)
	}
	return ae
}

func TestCreateTransportEncryptsPassword(t *testing.T) {
	store := &memStore{}
	svc, res := newTestService(store, &captureMailer{})
	resp, err := svc.CreateTransport(context.Background(), validTransportReq(), AuditContext{})
	if err != nil {
		t.Fatal(err)
	}
	stored := store.transports[0].PasswordEncrypted
	if stored == "" || stored == "s3cret-pw" || strings.Contains(stored, "s3cret-pw") {
		t.Fatalf("password not encrypted: %q", stored)
	}
	plain, err := crypto.DecryptSecret(testSecret, stored)
	if err != nil || plain != "s3cret-pw" {
		t.Fatalf("decrypt = %q, %v", plain, err)
	}
	if !resp.HasPassword || !resp.IsActive {
		t.Fatalf("resp = %+v", resp)
	}
	if res.invalidated != 1 {
		t.Fatalf("invalidated = %d", res.invalidated)
	}
}

func TestCreateTransportRejectsDisallowedPort(t *testing.T) {
	svc, res := newTestService(&memStore{}, &captureMailer{})
	req := validTransportReq()
	req.Port = 6379
	_, err := svc.CreateTransport(context.Background(), req, AuditContext{})
	ae := appErr(t, err)
	if ae.Code != "MAIL_VALIDATION_FAILED" || ae.Status != http.StatusUnprocessableEntity {
		t.Fatalf("err = %+v", ae)
	}
	if res.invalidated != 0 {
		t.Fatal("resolver invalidated on failure")
	}
}

func TestCreateTransportRejectsBadHostAndRequiresPassword(t *testing.T) {
	svc, _ := newTestService(&memStore{}, &captureMailer{})
	for _, host := range []string{"smtp://x.example.test", "smtp example.test", "a.example.test:465", ""} {
		req := validTransportReq()
		req.Host = host
		if ae := appErr(t, func() error { _, e := svc.CreateTransport(context.Background(), req, AuditContext{}); return e }()); ae.Code != "MAIL_VALIDATION_FAILED" {
			t.Fatalf("host %q: %+v", host, ae)
		}
	}
	req := validTransportReq()
	req.Password = ""
	if _, err := svc.CreateTransport(context.Background(), req, AuditContext{}); appErr(t, err).Code != "MAIL_VALIDATION_FAILED" {
		t.Fatal("empty password accepted on create")
	}
}

func TestCreateTransportSecondOneConflicts(t *testing.T) {
	store := &memStore{}
	svc, _ := newTestService(store, &captureMailer{})
	if _, err := svc.CreateTransport(context.Background(), validTransportReq(), AuditContext{}); err != nil {
		t.Fatal(err)
	}
	_, err := svc.CreateTransport(context.Background(), validTransportReq(), AuditContext{})
	if ae := appErr(t, err); ae.Code != "MAIL_TRANSPORT_EXISTS" || ae.Status != http.StatusConflict {
		t.Fatalf("err = %+v", ae)
	}
}

func TestUpdateTransportEmptyPasswordKeepsAndUnknownIs404(t *testing.T) {
	enc, _ := crypto.EncryptSecret(testSecret, "old")
	store := &memStore{transports: []Transport{{ID: "t1", Name: "A", Host: "smtp.example.test", Port: 465, Security: "ssl", PasswordEncrypted: enc, IsActive: true}}}
	svc, res := newTestService(store, &captureMailer{})
	req := validTransportReq()
	req.Password = ""
	resp, err := svc.UpdateTransport(context.Background(), "t1", req, AuditContext{})
	if err != nil {
		t.Fatal(err)
	}
	if store.lastNewEnc != "" || !resp.HasPassword || res.invalidated != 1 {
		t.Fatalf("newEnc=%q resp=%+v inv=%d", store.lastNewEnc, resp, res.invalidated)
	}
	_, err = svc.UpdateTransport(context.Background(), "nope", req, AuditContext{})
	if ae := appErr(t, err); ae.Code != "MAIL_TRANSPORT_NOT_FOUND" || ae.Status != http.StatusNotFound {
		t.Fatalf("err = %+v", ae)
	}
}

func TestSaveSenderRejectsHeaderInjection(t *testing.T) {
	store := &memStore{transports: []Transport{{ID: "t1", IsActive: true}}}
	svc, res := newTestService(store, &captureMailer{})
	bad := []SenderRequest{
		{FromEmail: "a@example.test\r\nBcc: b@example.test"},
		{FromEmail: "a@example.test", ReplyToEmail: "r@example.test\nBcc: b@example.test"},
		{FromEmail: "a@example.test", FromName: "Zyad\r\nBcc: b@example.test"},
		{FromEmail: "a@example.test", ReplyToName: "X\nY"},
		{FromEmail: "Nama <a@example.test>"},
		{FromEmail: "bukan-email"},
	}
	for i, req := range bad {
		_, err := svc.SaveSender(context.Background(), "billing", req, AuditContext{})
		if ae := appErr(t, err); ae.Code != "MAIL_VALIDATION_FAILED" {
			t.Fatalf("case %d: %+v", i, ae)
		}
	}
	if store.upserted != nil || res.invalidated != 0 {
		t.Fatal("invalid sender was stored")
	}
}

func TestSaveSenderRequiresTransport(t *testing.T) {
	svc, _ := newTestService(&memStore{}, &captureMailer{})
	_, err := svc.SaveSender(context.Background(), "billing", SenderRequest{FromEmail: "a@example.test"}, AuditContext{})
	if ae := appErr(t, err); ae.Code != "MAIL_TRANSPORT_REQUIRED" || ae.Status != http.StatusConflict {
		t.Fatalf("err = %+v", ae)
	}
}

func TestSaveSenderInvalidCategory(t *testing.T) {
	svc, _ := newTestService(&memStore{transports: []Transport{{ID: "t1"}}}, &captureMailer{})
	_, err := svc.SaveSender(context.Background(), "marketing", SenderRequest{FromEmail: "a@example.test"}, AuditContext{})
	if ae := appErr(t, err); ae.Code != "MAIL_CATEGORY_INVALID" || ae.Status != http.StatusUnprocessableEntity {
		t.Fatalf("err = %+v", ae)
	}
}

func TestSaveInvalidatesResolver(t *testing.T) {
	store := &memStore{transports: []Transport{{ID: "t1", IsActive: true}}}
	svc, res := newTestService(store, &captureMailer{})
	resp, err := svc.SaveSender(context.Background(), "billing", SenderRequest{FromEmail: "billing@example.test", FromName: "Zyad Billing"}, AuditContext{})
	if err != nil {
		t.Fatal(err)
	}
	if res.invalidated != 1 || store.upserted == nil || store.upserted.TransportID != "t1" || !store.upserted.IsActive {
		t.Fatalf("inv=%d upserted=%+v", res.invalidated, store.upserted)
	}
	if resp.Category != "billing" || resp.TransportID != "t1" {
		t.Fatalf("resp = %+v", resp)
	}
}

func TestListSendersLabelsAndSource(t *testing.T) {
	store := &memStore{
		transports: []Transport{{ID: "t1", IsActive: true}},
		senders:    []Sender{{Category: CategoryBilling, FromEmail: "b@example.test", TransportID: "t1", IsActive: true}},
		counts:     map[Category]int{CategoryAccount: 7},
	}
	svc, _ := newTestService(store, &captureMailer{})
	items, err := svc.ListSenders(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 4 || items[0].Label != "Akun & keamanan" || items[0].TemplateCount != 7 || items[0].Sender != nil || items[0].EffectiveSource != "env" {
		t.Fatalf("items[0] = %+v", items[0])
	}
	if items[1].Category != "billing" || items[1].Sender == nil || items[1].EffectiveSource != "db" {
		t.Fatalf("items[1] = %+v", items[1])
	}
}

func TestSendTestRecordsResult(t *testing.T) {
	enc, _ := crypto.EncryptSecret(testSecret, "hunter2-pw")
	store := &memStore{transports: []Transport{{ID: "t1", Name: "Utama", Host: "smtp.example.test", Port: 465, Security: "ssl", Username: "user@example.test", PasswordEncrypted: enc, IsActive: true}}}
	cm := &captureMailer{err: errors.New("smtp auth: 535 bad credentials for hunter2-pw\r\nX-Injected: 1 " + strings.Repeat("x", 600))}
	svc, _ := newTestService(store, cm)

	out, err := svc.SendTransportTest(context.Background(), "t1", "", "", "admin@example.test")
	if err != nil {
		t.Fatal(err)
	}
	if out.Status != "failed" || strings.Contains(out.Error, "hunter2-pw") || strings.ContainsAny(out.Error, "\r\n") || len([]rune(out.Error)) > 310 {
		t.Fatalf("out = %+v", out)
	}
	if len(store.recorded) != 1 || store.recorded[0].status != "failed" || store.recorded[0].msg != out.Error {
		t.Fatalf("recorded = %+v", store.recorded)
	}
	if cm.msg.To != "admin@example.test" || cm.cfg.Password != "hunter2-pw" || !cm.cfg.Secure || cm.cfg.DialControl == nil {
		t.Fatalf("msg=%+v cfg=%+v", cm.msg, cm.cfg)
	}

	cm.err = nil
	out, err = svc.SendTransportTest(context.Background(), "t1", "to@example.test", "", "admin@example.test")
	if err != nil || out.Status != "ok" || out.MessageID != "mid-1" {
		t.Fatalf("out=%+v err=%v", out, err)
	}
	if last := store.recorded[len(store.recorded)-1]; last.status != "ok" || last.msg != "" {
		t.Fatalf("last = %+v", last)
	}
}

func TestSendTestDialGuardErrorIsFriendly(t *testing.T) {
	store := &memStore{transports: []Transport{{ID: "t1", Name: "U", Username: "u@example.test", IsActive: true}}}
	cm := &captureMailer{}
	cm.err = errors.Join(errors.New("dial tcp"), mail.ErrHostNotAllowed)
	svc, _ := newTestService(store, cm)
	out, _ := svc.SendTransportTest(context.Background(), "t1", "", "", "a@example.test")
	if out.Status != "failed" || !strings.Contains(out.Error, "bukan alamat publik") {
		t.Fatalf("out = %+v", out)
	}
}

func TestSendTestRejectsBadRecipientAndUnknownTransport(t *testing.T) {
	svc, _ := newTestService(&memStore{}, &captureMailer{})
	if _, err := svc.SendTransportTest(context.Background(), "x", "bad\r\n@example.test", "", ""); appErr(t, err).Code != "MAIL_VALIDATION_FAILED" {
		t.Fatal("bad recipient accepted")
	}
	if _, err := svc.SendTransportTest(context.Background(), "x", "a@example.test", "", ""); appErr(t, err).Code != "MAIL_TRANSPORT_NOT_FOUND" {
		t.Fatal("unknown transport not 404")
	}
}

func TestSendCategoryTestUsesResolvedSender(t *testing.T) {
	store := &memStore{}
	cm := &captureMailer{}
	svc, res := newTestService(store, cm)
	res.resolved = Resolved{Mailer: cm, From: "billing@example.test", FromName: "Zyad Billing", ReplyTo: "r@example.test", TransportID: "t1", Source: SourceDB}
	out, err := svc.SendCategoryTest(context.Background(), "billing", "", "admin@example.test")
	if err != nil || out.Status != "ok" {
		t.Fatalf("out=%+v err=%v", out, err)
	}
	if cm.msg.From != "billing@example.test" || cm.msg.ReplyTo != "r@example.test" || cm.msg.Subject != "Email uji Zyad Cloud" || !strings.Contains(cm.msg.Body, "Tagihan") {
		t.Fatalf("msg = %+v", cm.msg)
	}
	if len(store.recorded) != 1 || store.recorded[0].id != "t1" {
		t.Fatalf("recorded = %+v", store.recorded)
	}
	if _, err := svc.SendCategoryTest(context.Background(), "zzz", "", "a@example.test"); appErr(t, err).Code != "MAIL_CATEGORY_INVALID" {
		t.Fatal("invalid category accepted")
	}
}

// Memakai SMTPMailer asli: guard dial harus menolak loopback sebelum koneksi terbuka.
func TestSendTransportTestRealDialGuardBlocksLoopback(t *testing.T) {
	store := &memStore{transports: []Transport{{ID: "t1", Name: "U", Host: "127.0.0.1", Port: 2525, Security: "none", Username: "u@example.test", IsActive: true}}}
	svc := NewService(store, &fakeResolver{}, testSecret, false)
	out, err := svc.SendTransportTest(context.Background(), "t1", "", "", "a@example.test")
	if err != nil || out.Status != "failed" || !strings.Contains(out.Error, "bukan alamat publik") {
		t.Fatalf("out=%+v err=%v", out, err)
	}
}

func TestSaveSenderRejectsInactiveTransport(t *testing.T) {
	store := &memStore{transports: []Transport{{ID: "t1", IsActive: false}}}
	svc, res := newTestService(store, &captureMailer{})
	_, err := svc.SaveSender(context.Background(), "billing", SenderRequest{FromEmail: "a@example.test"}, AuditContext{})
	if ae := appErr(t, err); ae.Code != "MAIL_TRANSPORT_REQUIRED" || ae.Status != http.StatusConflict {
		t.Fatalf("err = %+v", ae)
	}
	if store.upserted != nil || res.invalidated != 0 {
		t.Fatal("sender stored with inactive transport")
	}
}

func TestFirstActiveSenderEmailFollowsCategoryOrder(t *testing.T) {
	got := firstActiveSenderEmail([]Sender{
		{Category: CategoryInfo, FromEmail: "i@example.test", IsActive: true},
		{Category: CategoryAccount, FromEmail: "off@example.test", IsActive: false},
		{Category: CategoryBilling, FromEmail: "b@example.test", IsActive: true},
	})
	if got != "b@example.test" {
		t.Fatalf("got %q", got)
	}
}

func TestCreateTransportRejectsNoneSecurityWithCredentials(t *testing.T) {
	svc, _ := newTestService(&memStore{}, &captureMailer{})
	req := validTransportReq()
	req.Security = "none"
	req.Port = 25
	_, err := svc.CreateTransport(context.Background(), req, AuditContext{})
	ae := appErr(t, err)
	if ae.Code != "MAIL_VALIDATION_FAILED" || !strings.Contains(fmt.Sprintf("%v", ae.Data), "Gunakan SSL atau STARTTLS") {
		t.Fatalf("err = %+v", ae)
	}
}

func TestCreateTransportNoneWithoutCredentialsOK(t *testing.T) {
	svc, _ := newTestService(&memStore{}, &captureMailer{})
	req := validTransportReq()
	req.Security = "none"
	req.Port = 25
	req.Username = ""
	req.Password = ""
	if _, err := svc.CreateTransport(context.Background(), req, AuditContext{}); err != nil {
		t.Fatalf("none without credentials rejected: %v", err)
	}
}

func TestCreateTransportSSLWithUsernameRequiresPassword(t *testing.T) {
	svc, _ := newTestService(&memStore{}, &captureMailer{})
	req := validTransportReq()
	req.Username = "user@example.test"
	req.Password = ""
	ae := appErr(t, func() error { _, e := svc.CreateTransport(context.Background(), req, AuditContext{}); return e }())
	if ae.Code != "MAIL_VALIDATION_FAILED" || !strings.Contains(fmt.Sprintf("%v", ae.Data), "password") {
		t.Fatalf("err = %+v", ae)
	}
}

func TestSendTransportTestNonEmailUsernameSupportsExplicitAndDefaultFrom(t *testing.T) {
	enc, _ := crypto.EncryptSecret(testSecret, "sumopod-secret")
	store := &memStore{
		transports: []Transport{{
			ID: "t1", Name: "Sumopod", Host: "smtp.sumopod.com", Port: 465, Security: "ssl",
			Username: "sumopod_api_user", PasswordEncrypted: enc, IsActive: true,
		}},
	}
	cm := &captureMailer{}
	svc := NewService(
		store,
		&fakeResolver{},
		testSecret,
		false,
		WithDefaultFrom("noreply@example.test"),
		WithServiceMailerFactory(func(cfg mail.SMTPConfig) mail.Mailer {
			cm.cfg = cfg
			return cm
		}),
	)

	// 1. Explicit from_email overrides defaultFrom and works with non-email username
	out, err := svc.SendTransportTest(context.Background(), "t1", "to@example.test", "custom@example.test", "admin@example.test")
	if err != nil || out.Status != TestStatusOK {
		t.Fatalf("explicit from failed: out=%+v err=%v", out, err)
	}
	if cm.cfg.User != "sumopod_api_user" || cm.cfg.From != "custom@example.test" {
		t.Fatalf("cfg = %+v", cm.cfg)
	}

	// 2. Empty from_email falls back to defaultFrom (MAIL_FROM env) even with no category senders
	out, err = svc.SendTransportTest(context.Background(), "t1", "to@example.test", "", "admin@example.test")
	if err != nil || out.Status != TestStatusOK {
		t.Fatalf("defaultFrom fallback failed: out=%+v err=%v", out, err)
	}
	if cm.cfg.From != "noreply@example.test" {
		t.Fatalf("want fallback noreply@example.test, got %q", cm.cfg.From)
	}

	// 3. Invalid explicit from_email returns 422 validation error
	if _, err := svc.SendTransportTest(context.Background(), "t1", "to@example.test", "bukan-email", "admin@example.test"); appErr(t, err).Code != "MAIL_VALIDATION_FAILED" {
		t.Fatalf("invalid from_email accepted: %v", err)
	}
}
