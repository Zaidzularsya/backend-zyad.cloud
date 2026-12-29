package repository

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"zyad.cloud/internal/modules/talent/domain"
	pgdatabase "zyad.cloud/internal/platform/database"
)

var (
	ErrNotFound     = errors.New("talent record not found")
	ErrSlugConflict = errors.New("talent batch slug already exists")
)

type ListApplicationsFilter struct {
	BatchID    string
	Status     string
	Background string
	RateUnit   string
	Search     string
	Page       int
	PerPage    int
}

type PostgresRepository struct {
	db *pgdatabase.Pool
}

func NewPostgresRepository(db *pgdatabase.Pool) *PostgresRepository {
	return &PostgresRepository{db: db}
}

func (r *PostgresRepository) FindActiveBatch(ctx context.Context) (domain.Batch, error) {
	const q = `
		SELECT id, slug, title, description, status, capacity,
		       registration_opens_at, registration_closes_at, starts_at, ends_at,
		       created_by, created_at, updated_at
		FROM talent_batches
		WHERE status = 'open'
		ORDER BY created_at DESC
		LIMIT 1`
	var b domain.Batch
	var status string
	err := r.db.QueryRow(ctx, q).Scan(
		&b.ID, &b.Slug, &b.Title, &b.Description, &status, &b.Capacity,
		&b.RegistrationOpensAt, &b.RegistrationClosesAt, &b.StartsAt, &b.EndsAt,
		&b.CreatedBy, &b.CreatedAt, &b.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Batch{}, ErrNotFound
	}
	if err != nil {
		return domain.Batch{}, err
	}
	b.Status = domain.BatchStatus(status)
	return b, nil
}

func (r *PostgresRepository) FindBatchByID(ctx context.Context, id string) (domain.Batch, error) {
	const q = `
		SELECT id, slug, title, description, status, capacity,
		       registration_opens_at, registration_closes_at, starts_at, ends_at,
		       created_by, created_at, updated_at
		FROM talent_batches
		WHERE id = $1`
	var b domain.Batch
	var status string
	err := r.db.QueryRow(ctx, q, id).Scan(
		&b.ID, &b.Slug, &b.Title, &b.Description, &status, &b.Capacity,
		&b.RegistrationOpensAt, &b.RegistrationClosesAt, &b.StartsAt, &b.EndsAt,
		&b.CreatedBy, &b.CreatedAt, &b.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Batch{}, ErrNotFound
	}
	if err != nil {
		return domain.Batch{}, err
	}
	b.Status = domain.BatchStatus(status)
	return b, nil
}

func (r *PostgresRepository) ListBatches(ctx context.Context) ([]domain.Batch, error) {
	const q = `
		SELECT b.id, b.slug, b.title, b.description, b.status, b.capacity,
		       b.registration_opens_at, b.registration_closes_at, b.starts_at, b.ends_at,
		       b.created_by, b.created_at, b.updated_at,
		       COUNT(a.id)::int AS app_count,
		       COUNT(a.id) FILTER (WHERE a.status = 'registered')::int AS registered_count,
		       COUNT(a.id) FILTER (WHERE a.status = 'invited')::int AS invited_count,
		       COUNT(a.id) FILTER (WHERE a.status = 'accepted')::int AS accepted_count,
		       COUNT(a.id) FILTER (WHERE a.status = 'waitlisted')::int AS waitlisted_count,
		       COUNT(a.id) FILTER (WHERE a.status = 'rejected')::int AS rejected_count,
		       (SELECT COUNT(*)::int FROM talent_batch_materials m WHERE m.batch_id = b.id) AS material_count,
		       (SELECT COUNT(*)::int FROM talent_batch_tasks t WHERE t.batch_id = b.id) AS task_count,
		       (SELECT COUNT(*)::int FROM talent_batch_announcements n WHERE n.batch_id = b.id) AS announcement_count,
		       (SELECT COUNT(*)::int FROM talent_batch_schedules s WHERE s.batch_id = b.id) AS schedule_count
		FROM talent_batches b
		LEFT JOIN talent_applications a ON a.batch_id = b.id
		GROUP BY b.id
		ORDER BY b.created_at DESC`
	rows, err := r.db.Query(ctx, q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var items []domain.Batch
	for rows.Next() {
		var b domain.Batch
		var status string
		var reg, inv, acc, wl, rej int
		if err := rows.Scan(
			&b.ID, &b.Slug, &b.Title, &b.Description, &status, &b.Capacity,
			&b.RegistrationOpensAt, &b.RegistrationClosesAt, &b.StartsAt, &b.EndsAt,
			&b.CreatedBy, &b.CreatedAt, &b.UpdatedAt,
			&b.ApplicationCount, &reg, &inv, &acc, &wl, &rej,
			&b.MaterialCount, &b.TaskCount, &b.AnnouncementCount, &b.ScheduleCount,
		); err != nil {
			return nil, err
		}
		b.Status = domain.BatchStatus(status)
		b.StatusCounts = map[domain.ApplicationStatus]int{
			domain.StatusRegistered: reg,
			domain.StatusInvited:    inv,
			domain.StatusAccepted:   acc,
			domain.StatusWaitlisted: wl,
			domain.StatusRejected:   rej,
		}
		items = append(items, b)
	}
	return items, rows.Err()
}

func (r *PostgresRepository) CreateBatch(ctx context.Context, b domain.Batch) (domain.Batch, error) {
	const q = `
		INSERT INTO talent_batches (
			slug, title, description, status, capacity,
			registration_opens_at, registration_closes_at, starts_at, ends_at, created_by
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, NULLIF($10, '')::uuid)
		RETURNING id, slug, title, description, status, capacity,
		          registration_opens_at, registration_closes_at, starts_at, ends_at,
		          created_by, created_at, updated_at`
	createdBy := ""
	if b.CreatedBy != nil {
		createdBy = *b.CreatedBy
	}
	var out domain.Batch
	var status string
	err := r.db.QueryRow(ctx, q,
		b.Slug, b.Title, b.Description, string(b.Status), b.Capacity,
		b.RegistrationOpensAt, b.RegistrationClosesAt, b.StartsAt, b.EndsAt, createdBy,
	).Scan(
		&out.ID, &out.Slug, &out.Title, &out.Description, &status, &out.Capacity,
		&out.RegistrationOpensAt, &out.RegistrationClosesAt, &out.StartsAt, &out.EndsAt,
		&out.CreatedBy, &out.CreatedAt, &out.UpdatedAt,
	)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return domain.Batch{}, ErrSlugConflict
		}
		return domain.Batch{}, err
	}
	out.Status = domain.BatchStatus(status)
	return out, nil
}

func (r *PostgresRepository) UpdateBatch(ctx context.Context, b domain.Batch) (domain.Batch, error) {
	const q = `
		UPDATE talent_batches
		SET title = $2,
		    description = $3,
		    status = $4,
		    capacity = $5,
		    registration_opens_at = $6,
		    registration_closes_at = $7,
		    starts_at = $8,
		    ends_at = $9,
		    updated_at = now()
		WHERE id = $1
		RETURNING id, slug, title, description, status, capacity,
		          registration_opens_at, registration_closes_at, starts_at, ends_at,
		          created_by, created_at, updated_at`
	var out domain.Batch
	var status string
	err := r.db.QueryRow(ctx, q,
		b.ID, b.Title, b.Description, string(b.Status), b.Capacity,
		b.RegistrationOpensAt, b.RegistrationClosesAt, b.StartsAt, b.EndsAt,
	).Scan(
		&out.ID, &out.Slug, &out.Title, &out.Description, &status, &out.Capacity,
		&out.RegistrationOpensAt, &out.RegistrationClosesAt, &out.StartsAt, &out.EndsAt,
		&out.CreatedBy, &out.CreatedAt, &out.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Batch{}, ErrNotFound
	}
	if err != nil {
		return domain.Batch{}, err
	}
	out.Status = domain.BatchStatus(status)
	return out, nil
}

const applicationSelectCols = `
	a.id, a.batch_id, b.slug, b.title, a.user_id,
	a.full_name, a.email, a.whatsapp, a.city,
	a.background, a.experience_summary, a.role_interest,
	a.device_specs, a.weekly_hours, a.motivation, a.portfolio_url,
	a.expected_rate_amount, a.expected_rate_unit, a.rate_notes,
	a.is_age_18_plus, a.consent_selection_data, a.consent_selection_at,
	a.consent_client_sharing, a.consent_client_sharing_at,
	a.status, a.admin_notes, a.reviewed_by, a.reviewed_at,
	a.data_deletion_requested_at, a.created_at, a.updated_at`

func scanApplication(row pgx.Row) (domain.Application, error) {
	var a domain.Application
	var bg, role, unit, status string
	err := row.Scan(
		&a.ID, &a.BatchID, &a.BatchSlug, &a.BatchTitle, &a.UserID,
		&a.FullName, &a.Email, &a.WhatsApp, &a.City,
		&bg, &a.ExperienceSummary, &role,
		&a.DeviceSpecs, &a.WeeklyHours, &a.Motivation, &a.PortfolioURL,
		&a.ExpectedRateAmount, &unit, &a.RateNotes,
		&a.IsAge18Plus, &a.ConsentSelectionData, &a.ConsentSelectionAt,
		&a.ConsentClientSharing, &a.ConsentClientSharingAt,
		&status, &a.AdminNotes, &a.ReviewedBy, &a.ReviewedAt,
		&a.DataDeletionRequestedAt, &a.CreatedAt, &a.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Application{}, ErrNotFound
	}
	if err != nil {
		return domain.Application{}, err
	}
	a.Background = domain.Background(bg)
	a.RoleInterest = domain.RoleInterest(role)
	a.ExpectedRateUnit = domain.RateUnit(unit)
	a.Status = domain.ApplicationStatus(status)
	return a, nil
}

func (r *PostgresRepository) FindApplicationByUserAndBatch(ctx context.Context, userID, batchID string) (domain.Application, error) {
	q := `SELECT ` + applicationSelectCols + `
		FROM talent_applications a
		JOIN talent_batches b ON b.id = a.batch_id
		WHERE a.user_id = $1 AND a.batch_id = $2`
	return scanApplication(r.db.QueryRow(ctx, q, userID, batchID))
}

func (r *PostgresRepository) FindLatestApplicationByUser(ctx context.Context, userID string) (domain.Application, error) {
	q := `SELECT ` + applicationSelectCols + `
		FROM talent_applications a
		JOIN talent_batches b ON b.id = a.batch_id
		WHERE a.user_id = $1
		ORDER BY a.created_at DESC
		LIMIT 1`
	return scanApplication(r.db.QueryRow(ctx, q, userID))
}

func (r *PostgresRepository) ListApplicationsByUser(ctx context.Context, userID string) ([]domain.Application, error) {
	q := `SELECT ` + applicationSelectCols + `
		FROM talent_applications a
		JOIN talent_batches b ON b.id = a.batch_id
		WHERE a.user_id = $1
		ORDER BY a.created_at DESC`
	rows, err := r.db.Query(ctx, q, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var items []domain.Application
	for rows.Next() {
		a, err := scanApplication(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, a)
	}
	return items, rows.Err()
}

func (r *PostgresRepository) FindApplicationByID(ctx context.Context, id string) (domain.Application, error) {
	q := `SELECT ` + applicationSelectCols + `
		FROM talent_applications a
		JOIN talent_batches b ON b.id = a.batch_id
		WHERE a.id = $1`
	return scanApplication(r.db.QueryRow(ctx, q, id))
}

// UpsertApplication inserts a new application or idempotently updates an existing
// registration for the same (batch_id, user_id), guaranteeing duplicate submits
// never create two rows in the same batch.
func (r *PostgresRepository) UpsertApplication(ctx context.Context, a domain.Application) (domain.Application, error) {
	const q = `
		WITH upserted AS (
			INSERT INTO talent_applications (
				batch_id, user_id, full_name, email, whatsapp, city,
				background, experience_summary, role_interest,
				device_specs, weekly_hours, motivation, portfolio_url,
				expected_rate_amount, expected_rate_unit, rate_notes,
				is_age_18_plus, consent_selection_data, consent_selection_at,
				consent_client_sharing, consent_client_sharing_at, status
			)
			VALUES (
				$1, $2, $3, $4, $5, $6,
				$7, $8, $9,
				$10, $11, $12, $13,
				$14, $15, $16,
				$17, $18, $19,
				$20, $21, 'registered'
			)
			ON CONFLICT (batch_id, user_id)
			DO UPDATE SET
				full_name = EXCLUDED.full_name,
				email = EXCLUDED.email,
				whatsapp = EXCLUDED.whatsapp,
				city = EXCLUDED.city,
				background = EXCLUDED.background,
				experience_summary = EXCLUDED.experience_summary,
				role_interest = EXCLUDED.role_interest,
				device_specs = EXCLUDED.device_specs,
				weekly_hours = EXCLUDED.weekly_hours,
				motivation = EXCLUDED.motivation,
				portfolio_url = EXCLUDED.portfolio_url,
				expected_rate_amount = EXCLUDED.expected_rate_amount,
				expected_rate_unit = EXCLUDED.expected_rate_unit,
				rate_notes = EXCLUDED.rate_notes,
				consent_client_sharing = EXCLUDED.consent_client_sharing,
				consent_client_sharing_at = CASE
					WHEN EXCLUDED.consent_client_sharing AND talent_applications.consent_client_sharing_at IS NULL THEN EXCLUDED.consent_client_sharing_at
					WHEN NOT EXCLUDED.consent_client_sharing THEN NULL
					ELSE talent_applications.consent_client_sharing_at
				END,
				updated_at = now()
			RETURNING *
		)
		SELECT ` + applicationSelectCols + `
		FROM upserted a
		JOIN talent_batches b ON b.id = a.batch_id`

	return scanApplication(r.db.QueryRow(ctx, q,
		a.BatchID, a.UserID, a.FullName, a.Email, a.WhatsApp, a.City,
		string(a.Background), a.ExperienceSummary, string(a.RoleInterest),
		a.DeviceSpecs, a.WeeklyHours, a.Motivation, a.PortfolioURL,
		a.ExpectedRateAmount, string(a.ExpectedRateUnit), a.RateNotes,
		a.IsAge18Plus, a.ConsentSelectionData, a.ConsentSelectionAt.UTC(),
		a.ConsentClientSharing, a.ConsentClientSharingAt,
	))
}

func (r *PostgresRepository) UpdateMyApplication(ctx context.Context, a domain.Application) (domain.Application, error) {
	const q = `
		WITH updated AS (
			UPDATE talent_applications
			SET full_name = $3,
			    whatsapp = $4,
			    city = $5,
			    background = $6,
			    experience_summary = $7,
			    role_interest = $8,
			    device_specs = $9,
			    weekly_hours = $10,
			    motivation = $11,
			    portfolio_url = $12,
			    expected_rate_amount = $13,
			    expected_rate_unit = $14,
			    rate_notes = $15,
			    consent_client_sharing = $16,
			    consent_client_sharing_at = $17,
			    updated_at = now()
			WHERE id = $1 AND user_id = $2
			RETURNING *
		)
		SELECT ` + applicationSelectCols + `
		FROM updated a
		JOIN talent_batches b ON b.id = a.batch_id`

	return scanApplication(r.db.QueryRow(ctx, q,
		a.ID, a.UserID, a.FullName, a.WhatsApp, a.City,
		string(a.Background), a.ExperienceSummary, string(a.RoleInterest),
		a.DeviceSpecs, a.WeeklyHours, a.Motivation, a.PortfolioURL,
		a.ExpectedRateAmount, string(a.ExpectedRateUnit), a.RateNotes,
		a.ConsentClientSharing, a.ConsentClientSharingAt,
	))
}

func (r *PostgresRepository) RequestDataDeletion(ctx context.Context, applicationID, userID string, requestedAt time.Time, audit domain.AuditContext) (domain.Application, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return domain.Application{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	const q = `
		WITH updated AS (
			UPDATE talent_applications
			SET data_deletion_requested_at = COALESCE(data_deletion_requested_at, $3),
			    updated_at = now()
			WHERE id = $1 AND user_id = $2
			RETURNING *
		)
		SELECT ` + applicationSelectCols + `
		FROM updated a
		JOIN talent_batches b ON b.id = a.batch_id`
	app, err := scanApplication(tx.QueryRow(ctx, q, applicationID, userID, requestedAt.UTC()))
	if err != nil {
		return domain.Application{}, err
	}
	if err := insertAuditTx(ctx, tx, "talent_deletion_requested", userID, "talent_application", app.ID, map[string]any{
		"batch_id":     app.BatchID,
		"requested_at": requestedAt.UTC().Format(time.RFC3339),
	}, audit); err != nil {
		return domain.Application{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return domain.Application{}, err
	}
	return app, nil
}

func (r *PostgresRepository) UpdateApplicationStatus(
	ctx context.Context,
	id string,
	status domain.ApplicationStatus,
	adminNotes string,
	reviewerID string,
	reviewedAt time.Time,
	audit domain.AuditContext,
) (domain.Application, domain.ApplicationStatus, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return domain.Application{}, "", err
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	var prevStatus string
	var targetUserID string
	if err := tx.QueryRow(ctx, `SELECT status, user_id FROM talent_applications WHERE id = $1 FOR UPDATE`, id).
		Scan(&prevStatus, &targetUserID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.Application{}, "", ErrNotFound
		}
		return domain.Application{}, "", err
	}

	const q = `
		WITH updated AS (
			UPDATE talent_applications
			SET status = $2,
			    admin_notes = $3,
			    reviewed_by = NULLIF($4, '')::uuid,
			    reviewed_at = $5,
			    updated_at = now()
			WHERE id = $1
			RETURNING *
		)
		SELECT ` + applicationSelectCols + `
		FROM updated a
		JOIN talent_batches b ON b.id = a.batch_id`
	app, err := scanApplication(tx.QueryRow(ctx, q, id, string(status), adminNotes, reviewerID, reviewedAt.UTC()))
	if err != nil {
		return domain.Application{}, "", err
	}

	if err := insertAuditTx(ctx, tx, "talent_status_updated", targetUserID, "talent_application", app.ID, map[string]any{
		"batch_id":      app.BatchID,
		"before_status": prevStatus,
		"after_status":  string(status),
		"has_notes":     strings.TrimSpace(adminNotes) != "",
	}, audit); err != nil {
		return domain.Application{}, "", err
	}

	if err := tx.Commit(ctx); err != nil {
		return domain.Application{}, "", err
	}
	return app, domain.ApplicationStatus(prevStatus), nil
}

func buildApplicationWhere(f ListApplicationsFilter) (string, []any) {
	var clauses []string
	var args []any
	add := func(clause string, val any) {
		args = append(args, val)
		clauses = append(clauses, fmt.Sprintf(clause, len(args)))
	}
	if strings.TrimSpace(f.BatchID) != "" {
		add("a.batch_id = $%d::uuid", strings.TrimSpace(f.BatchID))
	}
	if strings.TrimSpace(f.Status) != "" {
		add("a.status = $%d", strings.TrimSpace(f.Status))
	}
	if strings.TrimSpace(f.Background) != "" {
		add("a.background = $%d", strings.TrimSpace(f.Background))
	}
	if strings.TrimSpace(f.RateUnit) != "" {
		add("a.expected_rate_unit = $%d", strings.TrimSpace(f.RateUnit))
	}
	if s := strings.TrimSpace(f.Search); s != "" {
		pattern := "%" + s + "%"
		args = append(args, pattern)
		p := len(args)
		clauses = append(clauses, fmt.Sprintf("(a.full_name ILIKE $%d OR a.email ILIKE $%d OR a.whatsapp ILIKE $%d OR a.city ILIKE $%d)", p, p, p, p))
	}
	if len(clauses) == 0 {
		return "", args
	}
	return " WHERE " + strings.Join(clauses, " AND "), args
}

func (r *PostgresRepository) ListApplications(ctx context.Context, f ListApplicationsFilter) ([]domain.Application, int, domain.ApplicationSummary, error) {
	where, args := buildApplicationWhere(f)

	var total int
	if err := r.db.QueryRow(ctx, `SELECT COUNT(*)::int FROM talent_applications a`+where, args...).Scan(&total); err != nil {
		return nil, 0, domain.ApplicationSummary{}, err
	}

	// Summary counts respect batch_id (when filtered) so status pills stay meaningful while switching tabs.
	var summary domain.ApplicationSummary
	summaryWhere := ""
	var summaryArgs []any
	if strings.TrimSpace(f.BatchID) != "" {
		summaryWhere = " WHERE batch_id = $1::uuid"
		summaryArgs = append(summaryArgs, strings.TrimSpace(f.BatchID))
	}
	const summarySQL = `
		SELECT
			COUNT(*)::int,
			COUNT(*) FILTER (WHERE status = 'registered')::int,
			COUNT(*) FILTER (WHERE status = 'invited')::int,
			COUNT(*) FILTER (WHERE status = 'accepted')::int,
			COUNT(*) FILTER (WHERE status = 'waitlisted')::int,
			COUNT(*) FILTER (WHERE status = 'rejected')::int
		FROM talent_applications`
	if err := r.db.QueryRow(ctx, summarySQL+summaryWhere, summaryArgs...).Scan(
		&summary.Total, &summary.Registered, &summary.Invited, &summary.Accepted, &summary.Waitlisted, &summary.Rejected,
	); err != nil {
		return nil, 0, domain.ApplicationSummary{}, err
	}

	limit := f.PerPage
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	page := f.Page
	if page <= 0 {
		page = 1
	}
	offset := (page - 1) * limit

	listArgs := append(append([]any{}, args...), limit, offset)
	q := `SELECT ` + applicationSelectCols + `
		FROM talent_applications a
		JOIN talent_batches b ON b.id = a.batch_id` + where +
		fmt.Sprintf(` ORDER BY a.created_at DESC LIMIT $%d OFFSET $%d`, len(args)+1, len(args)+2)

	rows, err := r.db.Query(ctx, q, listArgs...)
	if err != nil {
		return nil, 0, domain.ApplicationSummary{}, err
	}
	defer rows.Close()

	items := make([]domain.Application, 0)
	for rows.Next() {
		a, err := scanApplication(rows)
		if err != nil {
			return nil, 0, domain.ApplicationSummary{}, err
		}
		items = append(items, a)
	}
	return items, total, summary, rows.Err()
}

func (r *PostgresRepository) ExportApplications(ctx context.Context, f ListApplicationsFilter, audit domain.AuditContext) ([]domain.Application, error) {
	where, args := buildApplicationWhere(f)
	q := `SELECT ` + applicationSelectCols + `
		FROM talent_applications a
		JOIN talent_batches b ON b.id = a.batch_id` + where + ` ORDER BY a.created_at DESC LIMIT 5000`

	rows, err := r.db.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	items := make([]domain.Application, 0)
	for rows.Next() {
		a, err := scanApplication(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, a)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	if err := insertAuditTx(ctx, tx, "talent_applications_exported", "", "talent_application_export", "", map[string]any{
		"batch_id":   strings.TrimSpace(f.BatchID),
		"status":     strings.TrimSpace(f.Status),
		"background": strings.TrimSpace(f.Background),
		"rate_unit":  strings.TrimSpace(f.RateUnit),
		"row_count":  len(items),
	}, audit); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return items, nil
}

func insertAuditTx(ctx context.Context, tx pgx.Tx, event, targetUserID, targetType, targetID string, metadata map[string]any, audit domain.AuditContext) error {
	raw, err := json.Marshal(metadata)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO audit_logs (
			module, event, actor_user_id, target_user_id, target_type, target_id,
			metadata, ip_address, user_agent
		)
		VALUES (
			'talent', $1, NULLIF($2, '')::uuid, NULLIF($3, '')::uuid, $4, NULLIF($5, '')::uuid,
			$6, NULLIF($7, '')::inet, NULLIF($8, '')
		)`,
		event, audit.ActorUserID, targetUserID, targetType, targetID, raw, audit.IPAddress, audit.UserAgent,
	)
	return err
}
