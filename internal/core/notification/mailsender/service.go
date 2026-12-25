package mailsender

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	netmail "net/mail"
	"regexp"
	"strings"
	"time"
	"unicode"

	"zyad.cloud/internal/core/crypto"
	coreerrors "zyad.cloud/internal/core/errors"
	"zyad.cloud/internal/platform/mail"
)

const (
	maxTestErrorRunes = 300
	testSendTimeout   = 20 * time.Second
	testSubject       = "Email uji Zyad Cloud"
)

var categoryLabels = map[Category]string{
	CategoryAccount: "Akun & keamanan",
	CategoryBilling: "Tagihan",
	CategorySupport: "Dukungan & operasional",
	CategoryInfo:    "Info & pengumuman",
}

var hostPattern = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

// Store adalah subset Repository yang dipakai service.
type Store interface {
	ListTransports(ctx context.Context) ([]Transport, error)
	FindTransport(ctx context.Context, id string) (Transport, error)
	CreateTransport(ctx context.Context, t *Transport, audit AuditContext) error
	UpdateTransport(ctx context.Context, t Transport, newPasswordEncrypted string, audit AuditContext) error
	RecordTransportTest(ctx context.Context, id, status, errMsg string, at time.Time) error
	ListSenders(ctx context.Context) ([]Sender, error)
	UpsertSender(ctx context.Context, s *Sender, audit AuditContext) error
	CountTemplatesByCategory(ctx context.Context) (map[Category]int, error)
}

// ResolverPort adalah subset Resolver; instance-nya harus sama dengan yang dipakai dispatcher
// agar Invalidate membersihkan cache proses API ini.
type ResolverPort interface {
	Invalidate()
	Resolve(ctx context.Context, category Category) Resolved
}

type ServiceOption func(*Service)

func WithServiceMailerFactory(f func(mail.SMTPConfig) mail.Mailer) ServiceOption {
	return func(s *Service) { s.newMailer = f }
}

func WithServiceClock(now func() time.Time) ServiceOption {
	return func(s *Service) { s.now = now }
}

// WithDefaultFrom menetapkan alamat From bawaan (mis. MAIL_FROM dari env) sebagai fallback
// saat uji transport yang username SMTP-nya bukan alamat email (seperti Sumopod/SES/SendGrid).
func WithDefaultFrom(from string) ServiceOption {
	return func(s *Service) { s.defaultFrom = strings.TrimSpace(from) }
}

type Service struct {
	store        Store
	resolver     ResolverPort
	secret       string
	allowPrivate bool
	defaultFrom  string
	newMailer    func(mail.SMTPConfig) mail.Mailer
	now          func() time.Time
}

func NewService(store Store, resolver ResolverPort, secret string, allowPrivate bool, opts ...ServiceOption) *Service {
	s := &Service{
		store:        store,
		resolver:     resolver,
		secret:       secret,
		allowPrivate: allowPrivate,
		newMailer:    func(cfg mail.SMTPConfig) mail.Mailer { return mail.NewSMTPMailer(cfg) },
		now:          time.Now,
	}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

// --- error helpers ---

func validationError(fields ...FieldError) error {
	e := coreerrors.New("MAIL_VALIDATION_FAILED", "Data tidak valid", http.StatusUnprocessableEntity)
	e.Data = map[string]any{"fields": fields}
	return e
}

func errTransportNotFound() error {
	return coreerrors.New("MAIL_TRANSPORT_NOT_FOUND", "Server SMTP tidak ditemukan", http.StatusNotFound)
}

func errTransportRequired() error {
	return coreerrors.New("MAIL_TRANSPORT_REQUIRED", "Tambahkan server SMTP aktif terlebih dahulu", http.StatusConflict)
}

func errCategoryInvalid() error {
	return coreerrors.New("MAIL_CATEGORY_INVALID", "Kategori email tidak dikenal", http.StatusUnprocessableEntity)
}

// --- validation ---

func hasLineBreak(v string) bool { return strings.ContainsAny(v, "\r\n") }

// validEmail hanya menerima alamat polos (tanpa display name) dan menolak CR/LF.
func validEmail(v string) bool {
	if v == "" || len(v) > 254 || hasLineBreak(v) {
		return false
	}
	addr, err := netmail.ParseAddress(v)
	return err == nil && addr.Address == v
}

func validateName(field, v string, max int, required bool, fe *[]FieldError) {
	switch {
	case required && v == "":
		*fe = append(*fe, FieldError{field, "wajib diisi"})
	case len([]rune(v)) > max:
		*fe = append(*fe, FieldError{field, fmt.Sprintf("maksimal %d karakter", max)})
	case hasLineBreak(v):
		*fe = append(*fe, FieldError{field, "tidak boleh berisi baris baru"})
	}
}

func normalizeTransport(req TransportRequest, passwordRequired bool) (TransportRequest, error) {
	req.Name = strings.TrimSpace(req.Name)
	req.Host = strings.TrimSpace(req.Host)
	req.Security = strings.TrimSpace(req.Security)
	req.Username = strings.TrimSpace(req.Username)

	var fe []FieldError
	validateName("name", req.Name, 100, true, &fe)
	switch {
	case req.Host == "":
		fe = append(fe, FieldError{"host", "wajib diisi"})
	case len(req.Host) > 255 || !hostPattern.MatchString(req.Host):
		fe = append(fe, FieldError{"host", "isi hostname saja tanpa skema, spasi, atau port"})
	}
	if !mail.AllowedSMTPPort(req.Port) {
		fe = append(fe, FieldError{"port", "port harus 25, 465, 587, atau 2525"})
	}
	switch req.Security {
	case "ssl", "starttls", "none":
	default:
		fe = append(fe, FieldError{"security", "harus ssl, starttls, atau none"})
	}
	validateName("username", req.Username, 255, false, &fe)
	if req.Security == "none" && req.Username != "" {
		fe = append(fe, FieldError{"security", "Gunakan SSL atau STARTTLS bila memakai username dan password."})
	}
	if passwordRequired && req.Password == "" {
		fe = append(fe, FieldError{"password", "wajib diisi"})
	}
	if len(req.Password) > 500 {
		fe = append(fe, FieldError{"password", "terlalu panjang"})
	}
	if len(fe) > 0 {
		return req, validationError(fe...)
	}
	return req, nil
}

func normalizeSender(req SenderRequest) (SenderRequest, error) {
	req.FromEmail = strings.TrimSpace(req.FromEmail)
	req.FromName = strings.TrimSpace(req.FromName)
	req.ReplyToEmail = strings.TrimSpace(req.ReplyToEmail)
	req.ReplyToName = strings.TrimSpace(req.ReplyToName)

	var fe []FieldError
	if !validEmail(req.FromEmail) {
		fe = append(fe, FieldError{"from_email", "alamat email tidak valid"})
	}
	validateName("from_name", req.FromName, 150, false, &fe)
	if req.ReplyToEmail != "" && !validEmail(req.ReplyToEmail) {
		fe = append(fe, FieldError{"reply_to_email", "alamat email tidak valid"})
	}
	validateName("reply_to_name", req.ReplyToName, 150, false, &fe)
	if len(fe) > 0 {
		return req, validationError(fe...)
	}
	return req, nil
}

// --- transports ---

func toTransportResponse(t Transport) TransportResponse {
	return TransportResponse{
		ID: t.ID, Name: t.Name, Host: t.Host, Port: t.Port, Security: t.Security, Username: t.Username,
		HasPassword: t.HasPassword(), IsActive: t.IsActive, LastTestAt: t.LastTestAt,
		LastTestStatus: t.LastTestStatus, LastTestError: t.LastTestError, UpdatedAt: t.UpdatedAt,
	}
}

func (s *Service) ListTransports(ctx context.Context) ([]TransportResponse, error) {
	items, err := s.store.ListTransports(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]TransportResponse, 0, len(items))
	for _, t := range items {
		out = append(out, toTransportResponse(t))
	}
	return out, nil
}

func (s *Service) CreateTransport(ctx context.Context, req TransportRequest, audit AuditContext) (TransportResponse, error) {
	req, err := normalizeTransport(req, strings.TrimSpace(req.Username) != "")
	if err != nil {
		return TransportResponse{}, err
	}
	enc, err := crypto.EncryptSecret(s.secret, req.Password)
	if err != nil {
		return TransportResponse{}, fmt.Errorf("encrypt smtp password: %w", err)
	}
	t := Transport{
		Name: req.Name, Host: req.Host, Port: req.Port, Security: req.Security,
		Username: req.Username, PasswordEncrypted: enc, IsActive: req.IsActive == nil || *req.IsActive,
	}
	if err := s.store.CreateTransport(ctx, &t, audit); err != nil {
		if errors.Is(err, ErrTransportExists) {
			return TransportResponse{}, coreerrors.New("MAIL_TRANSPORT_EXISTS", "Server SMTP sudah ada, ubah yang sudah ada", http.StatusConflict)
		}
		return TransportResponse{}, err
	}
	s.resolver.Invalidate()
	return toTransportResponse(t), nil
}

func (s *Service) UpdateTransport(ctx context.Context, id string, req TransportRequest, audit AuditContext) (TransportResponse, error) {
	req, err := normalizeTransport(req, false)
	if err != nil {
		return TransportResponse{}, err
	}
	current, err := s.store.FindTransport(ctx, id)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return TransportResponse{}, errTransportNotFound()
		}
		return TransportResponse{}, err
	}
	newEnc := ""
	if req.Password != "" {
		if newEnc, err = crypto.EncryptSecret(s.secret, req.Password); err != nil {
			return TransportResponse{}, fmt.Errorf("encrypt smtp password: %w", err)
		}
	}
	t := Transport{
		ID: id, Name: req.Name, Host: req.Host, Port: req.Port, Security: req.Security,
		Username: req.Username, IsActive: current.IsActive,
	}
	if req.IsActive != nil {
		t.IsActive = *req.IsActive
	}
	if err := s.store.UpdateTransport(ctx, t, newEnc, audit); err != nil {
		if errors.Is(err, ErrNotFound) {
			return TransportResponse{}, errTransportNotFound()
		}
		return TransportResponse{}, err
	}
	s.resolver.Invalidate()
	updated, err := s.store.FindTransport(ctx, id)
	if err != nil {
		return TransportResponse{}, err
	}
	return toTransportResponse(updated), nil
}

// --- senders ---

func toSenderResponse(sd Sender) *SenderResponse {
	return &SenderResponse{
		Category: string(sd.Category), FromEmail: sd.FromEmail, FromName: sd.FromName,
		ReplyToEmail: sd.ReplyToEmail, ReplyToName: sd.ReplyToName, TransportID: sd.TransportID,
		IsActive: sd.IsActive, UpdatedAt: sd.UpdatedAt,
	}
}

func (s *Service) ListSenders(ctx context.Context) ([]CategorySenderItem, error) {
	senders, err := s.store.ListSenders(ctx)
	if err != nil {
		return nil, err
	}
	transports, err := s.store.ListTransports(ctx)
	if err != nil {
		return nil, err
	}
	counts, err := s.store.CountTemplatesByCategory(ctx)
	if err != nil {
		return nil, err
	}
	active := map[string]bool{}
	for _, t := range transports {
		active[t.ID] = t.IsActive
	}
	byCat := map[Category]Sender{}
	for _, sd := range senders {
		byCat[sd.Category] = sd
	}
	out := make([]CategorySenderItem, 0, len(AllCategories()))
	for _, c := range AllCategories() {
		item := CategorySenderItem{
			Category: string(c), Label: categoryLabels[c], TemplateCount: counts[c], EffectiveSource: SourceEnv,
		}
		if sd, ok := byCat[c]; ok {
			item.Sender = toSenderResponse(sd)
			if sd.IsActive && active[sd.TransportID] {
				item.EffectiveSource = SourceDB
			}
		}
		out = append(out, item)
	}
	return out, nil
}

func (s *Service) SaveSender(ctx context.Context, category string, req SenderRequest, audit AuditContext) (SenderResponse, error) {
	cat := Category(category)
	if !cat.Valid() {
		return SenderResponse{}, errCategoryInvalid()
	}
	req, err := normalizeSender(req)
	if err != nil {
		return SenderResponse{}, err
	}
	transports, err := s.store.ListTransports(ctx)
	if err != nil {
		return SenderResponse{}, err
	}
	if len(transports) == 0 {
		return SenderResponse{}, errTransportRequired()
	}
	// Hanya satu transport yang didukung; repository menjamin ini.
	transport := transports[0]
	if !transport.IsActive {
		return SenderResponse{}, errTransportRequired()
	}
	sd := Sender{
		Category: cat, FromEmail: req.FromEmail, FromName: req.FromName,
		ReplyToEmail: req.ReplyToEmail, ReplyToName: req.ReplyToName,
		TransportID: transport.ID, IsActive: req.IsActive == nil || *req.IsActive,
	}
	if err := s.store.UpsertSender(ctx, &sd, audit); err != nil {
		return SenderResponse{}, err
	}
	s.resolver.Invalidate()
	return *toSenderResponse(sd), nil
}

// --- test email ---

func (s *Service) resolveRecipient(to, fallback string) (string, error) {
	to = strings.TrimSpace(to)
	if to == "" {
		to = strings.TrimSpace(fallback)
	}
	if !validEmail(to) {
		return "", validationError(FieldError{"to", "alamat email tujuan tidak valid"})
	}
	return to, nil
}

// SendTransportTest mengirim email uji lewat transport (mailer dibangun langsung dari transport,
// tanpa melewati resolver) dan menyimpan hasilnya. Mendukung username SMTP non-email (mis. Sumopod)
// lewat from_email eksplisit, pengirim kategori aktif, atau fallback MAIL_FROM server.
func (s *Service) SendTransportTest(ctx context.Context, id, to, fromEmail, userEmail string) (TestResult, error) {
	rcpt, err := s.resolveRecipient(to, userEmail)
	if err != nil {
		return TestResult{}, err
	}
	explicitFrom := strings.TrimSpace(fromEmail)
	if explicitFrom != "" && !validEmail(explicitFrom) {
		return TestResult{}, validationError(FieldError{"from_email", "alamat email pengirim tidak valid"})
	}
	t, err := s.store.FindTransport(ctx, id)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return TestResult{}, errTransportNotFound()
		}
		return TestResult{}, err
	}

	password := ""
	if t.PasswordEncrypted != "" {
		if password, err = crypto.DecryptSecret(s.secret, t.PasswordEncrypted); err != nil {
			slog.Error("mail sender: dekripsi password transport gagal saat uji", "transport_id", t.ID)
			s.record(ctx, t.ID, TestStatusFailed, DecryptFailedMessage)
			return TestResult{Status: TestStatusFailed, Error: DecryptFailedMessage}, nil
		}
	}

	from := explicitFrom
	if from == "" {
		if senders, lerr := s.store.ListSenders(ctx); lerr == nil {
			from = firstActiveSenderEmail(senders)
		}
	}
	if from == "" && validEmail(t.Username) {
		from = t.Username
	}
	if from == "" && validEmail(s.defaultFrom) {
		from = s.defaultFrom
	}
	if from == "" {
		msg := "Isi alamat pengirim uji (From) atau atur pengirim kategori sebelum uji"
		s.record(ctx, t.ID, TestStatusFailed, msg)
		return TestResult{Status: TestStatusFailed, Error: msg}, nil
	}

	mailer := s.newMailer(s.smtpConfig(t, password, from))
	body := fmt.Sprintf("Ini email uji dari Zyad Cloud untuk memastikan server SMTP %q dapat mengirim email.", t.Name)
	return s.send(ctx, t.ID, password, mailer, mail.Message{To: rcpt, Subject: testSubject, Body: body}), nil
}

// SendCategoryTest mengirim email uji memakai pengirim efektif kategori (DB atau env).
func (s *Service) SendCategoryTest(ctx context.Context, category, to, userEmail string) (TestResult, error) {
	cat := Category(category)
	if !cat.Valid() {
		return TestResult{}, errCategoryInvalid()
	}
	rcpt, err := s.resolveRecipient(to, userEmail)
	if err != nil {
		return TestResult{}, err
	}
	res := s.resolver.Resolve(ctx, cat)
	if res.Mailer == nil {
		return TestResult{Status: TestStatusFailed, Error: "Mailer tidak tersedia"}, nil
	}
	body := fmt.Sprintf("Ini email uji dari Zyad Cloud untuk kategori %s. Jika Anda menerima email ini, pengaturan pengirim sudah benar.", categoryLabels[cat])
	msg := mail.Message{
		To: rcpt, Subject: testSubject, Body: body,
		From: res.From, FromName: res.FromName, ReplyTo: res.ReplyTo, ReplyToName: res.ReplyToName,
	}
	transportID := ""
	if res.Source == SourceDB {
		transportID = res.TransportID
	}
	return s.send(ctx, transportID, "", res.Mailer, msg), nil
}

func (s *Service) send(ctx context.Context, transportID, password string, mailer mail.Mailer, msg mail.Message) TestResult {
	sctx, cancel := context.WithTimeout(ctx, testSendTimeout)
	defer cancel()
	result, err := mailer.Send(sctx, msg)
	if err != nil {
		text := sanitizeSMTPError(err, password)
		s.record(ctx, transportID, TestStatusFailed, text)
		return TestResult{Status: TestStatusFailed, Error: text}
	}
	s.record(ctx, transportID, TestStatusOK, "")
	return TestResult{Status: TestStatusOK, MessageID: result.MessageID}
}

func (s *Service) record(ctx context.Context, transportID, status, errMsg string) {
	if transportID == "" {
		return
	}
	if err := s.store.RecordTransportTest(ctx, transportID, status, errMsg, s.now().UTC()); err != nil {
		slog.Error("mail sender: gagal menyimpan hasil uji transport", "transport_id", transportID, "error", err)
	}
}

func (s *Service) smtpConfig(t Transport, password, from string) mail.SMTPConfig {
	cfg := mail.SMTPConfig{
		Host: t.Host, Port: t.Port, User: t.Username, Password: password, From: from,
		DialControl: mail.PublicDialControl(s.allowPrivate),
	}
	switch t.Security {
	case "ssl":
		cfg.Secure = true
	case "starttls":
		cfg.TLS = true
		cfg.RequireTLS = true
	}
	return cfg
}

// sanitizeSMTPError menghasilkan teks aman untuk klien dan kolom last_test_error:
// tanpa password, tanpa karakter kontrol, dan dipotong.
func sanitizeSMTPError(err error, password string) string {
	if errors.Is(err, mail.ErrHostNotAllowed) {
		return "Host SMTP ditolak karena bukan alamat publik"
	}
	text := err.Error()
	if password != "" {
		text = strings.ReplaceAll(text, password, "***")
	}
	text = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, text)
	text = strings.Join(strings.Fields(text), " ")
	if r := []rune(text); len(r) > maxTestErrorRunes {
		text = string(r[:maxTestErrorRunes]) + "..."
	}
	if text == "" {
		text = "Gagal mengirim email uji"
	}
	return text
}

// firstActiveSenderEmail memilih pengirim aktif pertama menurut urutan kategori baku.
func firstActiveSenderEmail(senders []Sender) string {
	for _, c := range AllCategories() {
		for _, sd := range senders {
			if sd.Category == c && sd.IsActive {
				return sd.FromEmail
			}
		}
	}
	return ""
}
