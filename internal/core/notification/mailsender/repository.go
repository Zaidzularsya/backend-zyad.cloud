package mailsender

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Repository struct {
	db *pgxpool.Pool
}

func NewRepository(db *pgxpool.Pool) *Repository { return &Repository{db: db} }

const transportColumns = `
	id::text, name, host, port, security, username, password_encrypted, is_active,
	last_test_at, COALESCE(last_test_status, ''), COALESCE(last_test_error, ''),
	created_at, updated_at`

const senderColumns = `
	id::text, category, from_email, from_name, COALESCE(reply_to_email, ''),
	COALESCE(reply_to_name, ''), transport_id::text, is_active, created_at, updated_at`

type rowScanner interface{ Scan(dest ...any) error }

func scanTransport(r rowScanner, t *Transport) error {
	return r.Scan(&t.ID, &t.Name, &t.Host, &t.Port, &t.Security, &t.Username, &t.PasswordEncrypted,
		&t.IsActive, &t.LastTestAt, &t.LastTestStatus, &t.LastTestError, &t.CreatedAt, &t.UpdatedAt)
}

func scanSender(r rowScanner, s *Sender) error {
	var cat string
	if err := r.Scan(&s.ID, &cat, &s.FromEmail, &s.FromName, &s.ReplyToEmail, &s.ReplyToName,
		&s.TransportID, &s.IsActive, &s.CreatedAt, &s.UpdatedAt); err != nil {
		return err
	}
	s.Category = Category(cat)
	return nil
}

func (r *Repository) ListTransports(ctx context.Context) ([]Transport, error) {
	rows, err := r.db.Query(ctx, `SELECT `+transportColumns+` FROM platform_mail_transports ORDER BY created_at, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Transport{}
	for rows.Next() {
		var t Transport
		if err := scanTransport(rows, &t); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (r *Repository) FindTransport(ctx context.Context, id string) (Transport, error) {
	var t Transport
	err := scanTransport(r.db.QueryRow(ctx, `SELECT `+transportColumns+` FROM platform_mail_transports WHERE id = $1`, id), &t)
	if errors.Is(err, pgx.ErrNoRows) {
		return Transport{}, ErrNotFound
	}
	return t, err
}

// transportAudit memuat metadata transport tanpa password (plaintext maupun ciphertext).
func transportAudit(t Transport) map[string]any {
	return map[string]any{
		"name": t.Name, "host": t.Host, "port": t.Port, "security": t.Security,
		"username": t.Username, "is_active": t.IsActive, "has_password": t.HasPassword(),
	}
}

func senderAudit(s Sender) map[string]any {
	return map[string]any{
		"category": string(s.Category), "from_email": s.FromEmail, "from_name": s.FromName,
		"reply_to_email": s.ReplyToEmail, "reply_to_name": s.ReplyToName,
		"transport_id": s.TransportID, "is_active": s.IsActive,
	}
}

func writeAudit(ctx context.Context, tx pgx.Tx, event, targetType, targetID string, before, after map[string]any, a AuditContext) error {
	meta := map[string]any{"after": after}
	if before != nil {
		meta["before"] = before
	}
	raw, err := json.Marshal(meta)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO audit_logs (
			module, event, actor_user_id, target_user_id, target_type, target_id,
			metadata, ip_address, user_agent
		)
		VALUES (
			'platform_mail', $1, NULLIF($2, '')::uuid, NULL, $3, $4::uuid,
			$5, NULLIF($6, '')::inet, NULLIF($7, '')
		)`, event, a.ActorUserID, targetType, targetID, raw, a.IPAddress, a.UserAgent)
	return err
}

func (r *Repository) CreateTransport(ctx context.Context, t *Transport, audit AuditContext) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	// Kunci tabel agar dua pembuatan paralel tidak sama-sama lolos hitungan.
	if _, err := tx.Exec(ctx, `LOCK TABLE platform_mail_transports IN SHARE ROW EXCLUSIVE MODE`); err != nil {
		return err
	}
	var n int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM platform_mail_transports`).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return ErrTransportExists
	}
	err = scanTransport(tx.QueryRow(ctx, `
		INSERT INTO platform_mail_transports (
			name, host, port, security, username, password_encrypted, is_active, created_by, updated_by
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, NULLIF($8, '')::uuid, NULLIF($8, '')::uuid)
		RETURNING `+transportColumns,
		t.Name, t.Host, t.Port, t.Security, t.Username, t.PasswordEncrypted, t.IsActive, audit.ActorUserID), t)
	if err != nil {
		return err
	}
	if err := writeAudit(ctx, tx, "transport_created", "platform_mail_transport", t.ID, nil, transportAudit(*t), audit); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// UpdateTransport memperbarui transport; newPasswordEncrypted kosong = password lama dipertahankan.
func (r *Repository) UpdateTransport(ctx context.Context, t Transport, newPasswordEncrypted string, audit AuditContext) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	var before Transport
	err = scanTransport(tx.QueryRow(ctx, `SELECT `+transportColumns+` FROM platform_mail_transports WHERE id = $1 FOR UPDATE`, t.ID), &before)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	// Hasil uji lama tidak berlaku lagi bila koneksi berubah.
	connChanged := before.Host != t.Host || before.Port != t.Port || before.Security != t.Security ||
		before.Username != t.Username || newPasswordEncrypted != ""
	var after Transport
	err = scanTransport(tx.QueryRow(ctx, `
		UPDATE platform_mail_transports
		SET last_test_at = CASE WHEN $10 THEN NULL ELSE last_test_at END,
			last_test_status = CASE WHEN $10 THEN NULL ELSE last_test_status END,
			last_test_error = CASE WHEN $10 THEN NULL ELSE last_test_error END,
			name = $2, host = $3, port = $4, security = $5, username = $6,
			password_encrypted = CASE WHEN $7 = '' THEN password_encrypted ELSE $7 END,
			is_active = $8, updated_by = NULLIF($9, '')::uuid, updated_at = now()
		WHERE id = $1
		RETURNING `+transportColumns,
		t.ID, t.Name, t.Host, t.Port, t.Security, t.Username, newPasswordEncrypted, t.IsActive, audit.ActorUserID, connChanged), &after)
	if err != nil {
		return err
	}
	if err := writeAudit(ctx, tx, "transport_updated", "platform_mail_transport", after.ID,
		transportAudit(before), transportAudit(after), audit); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (r *Repository) RecordTransportTest(ctx context.Context, id, status, errMsg string, at time.Time) error {
	tag, err := r.db.Exec(ctx, `
		UPDATE platform_mail_transports
		SET last_test_at = $2, last_test_status = $3, last_test_error = NULLIF($4, ''), updated_at = now()
		WHERE id = $1`, id, at.UTC(), status, errMsg)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (r *Repository) ListSenders(ctx context.Context) ([]Sender, error) {
	rows, err := r.db.Query(ctx, `SELECT `+senderColumns+` FROM platform_mail_senders ORDER BY category`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Sender{}
	for rows.Next() {
		var s Sender
		if err := scanSender(rows, &s); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// FindActiveSenderWithTransport mengembalikan ErrNotFound bila pengirim atau transport tidak ada/nonaktif.
func (r *Repository) FindActiveSenderWithTransport(ctx context.Context, category Category) (Sender, Transport, error) {
	var s Sender
	var t Transport
	var cat string
	err := r.db.QueryRow(ctx, `
		SELECT s.id::text, s.category, s.from_email, s.from_name, COALESCE(s.reply_to_email, ''),
			COALESCE(s.reply_to_name, ''), s.transport_id::text, s.is_active, s.created_at, s.updated_at,
			t.id::text, t.name, t.host, t.port, t.security, t.username, t.password_encrypted, t.is_active,
			t.last_test_at, COALESCE(t.last_test_status, ''), COALESCE(t.last_test_error, ''),
			t.created_at, t.updated_at
		FROM platform_mail_senders s
		JOIN platform_mail_transports t ON t.id = s.transport_id
		WHERE s.category = $1 AND s.is_active AND t.is_active`, string(category)).Scan(
		&s.ID, &cat, &s.FromEmail, &s.FromName, &s.ReplyToEmail, &s.ReplyToName, &s.TransportID,
		&s.IsActive, &s.CreatedAt, &s.UpdatedAt,
		&t.ID, &t.Name, &t.Host, &t.Port, &t.Security, &t.Username, &t.PasswordEncrypted, &t.IsActive,
		&t.LastTestAt, &t.LastTestStatus, &t.LastTestError, &t.CreatedAt, &t.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Sender{}, Transport{}, ErrNotFound
	}
	if err != nil {
		return Sender{}, Transport{}, err
	}
	s.Category = Category(cat)
	return s, t, nil
}

// UpsertSender menyimpan pengirim per kategori (satu baris per kategori).
func (r *Repository) UpsertSender(ctx context.Context, s *Sender, audit AuditContext) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	var before *map[string]any
	var prev Sender
	err = scanSender(tx.QueryRow(ctx, `SELECT `+senderColumns+` FROM platform_mail_senders WHERE category = $1 FOR UPDATE`, string(s.Category)), &prev)
	switch {
	case err == nil:
		m := senderAudit(prev)
		before = &m
	case errors.Is(err, pgx.ErrNoRows):
	default:
		return err
	}

	err = scanSender(tx.QueryRow(ctx, `
		INSERT INTO platform_mail_senders (
			category, from_email, from_name, reply_to_email, reply_to_name, transport_id,
			is_active, created_by, updated_by
		)
		VALUES ($1, $2, $3, NULLIF($4, ''), NULLIF($5, ''), $6, $7, NULLIF($8, '')::uuid, NULLIF($8, '')::uuid)
		ON CONFLICT (category) DO UPDATE SET
			from_email = EXCLUDED.from_email, from_name = EXCLUDED.from_name,
			reply_to_email = EXCLUDED.reply_to_email, reply_to_name = EXCLUDED.reply_to_name,
			transport_id = EXCLUDED.transport_id, is_active = EXCLUDED.is_active,
			updated_by = EXCLUDED.updated_by, updated_at = now()
		RETURNING `+senderColumns,
		string(s.Category), s.FromEmail, s.FromName, s.ReplyToEmail, s.ReplyToName, s.TransportID,
		s.IsActive, audit.ActorUserID), s)
	if err != nil {
		return err
	}
	var b map[string]any
	if before != nil {
		b = *before
	}
	if err := writeAudit(ctx, tx, "sender_saved", "platform_mail_sender", s.ID, b, senderAudit(*s), audit); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (r *Repository) CountTemplatesByCategory(ctx context.Context) (map[Category]int, error) {
	rows, err := r.db.Query(ctx, `
		SELECT category, count(DISTINCT code) FROM notification_templates
		WHERE channel = 'email' AND deleted_at IS NULL
		  AND is_active = true AND status = 'active'
		GROUP BY category`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[Category]int{}
	for rows.Next() {
		var c string
		var n int
		if err := rows.Scan(&c, &n); err != nil {
			return nil, err
		}
		out[Category(c)] = n
	}
	return out, rows.Err()
}
