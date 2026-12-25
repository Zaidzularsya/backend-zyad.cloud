package repository

import (
	"context"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"

	coretenant "zyad.cloud/internal/core/tenant"
	"zyad.cloud/internal/modules/landing/domain"
	"zyad.cloud/internal/platform/database"
)

type submissionRepository struct {
	db *database.Pool
}

func NewSubmissionRepository(db *database.Pool) SubmissionRepository {
	return &submissionRepository{db: db}
}

// withTx executes a function within a tenant-scoped transaction
func (r *submissionRepository) withTx(ctx context.Context, scope coretenant.Scope, fn func(pgx.Tx) error) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)

	_, err = tx.Exec(ctx, "SELECT set_config('app.organization_id', $1, true)", scope.OrganizationID())
	if err != nil {
		return err
	}

	if err := fn(tx); err != nil {
		return err
	}

	return tx.Commit(ctx)
}

// submissionColumns lists the columns scanned by scanSubmission, in order.
const submissionColumns = `
	id, landing_page_id, form_id, reference, status,
	submitted_data, source_url, referrer, utm_source, utm_medium,
	utm_campaign, utm_term, utm_content, ip_address_hash, user_agent,
	idempotency_key, COALESCE(crm_lead_id::text, ''), crm_sync_status,
	COALESCE(crm_sync_error, ''), submitted_at, updated_at
`

func scanSubmission(row pgx.Row, organizationID string) (domain.LandingSubmission, error) {
	var submission domain.LandingSubmission
	var sourceURL, referrer, utmSource, utmMedium, utmCampaign, utmTerm, utmContent, ipAddressHash, userAgent, idempotencyKey *string

	err := row.Scan(
		&submission.ID, &submission.LandingPageID, &submission.FormID, &submission.Reference, &submission.Status,
		&submission.SubmittedData, &sourceURL, &referrer, &utmSource, &utmMedium,
		&utmCampaign, &utmTerm, &utmContent, &ipAddressHash, &userAgent,
		&idempotencyKey, &submission.CRMLeadID, &submission.CRMSyncStatus,
		&submission.CRMSyncError, &submission.SubmittedAt, &submission.UpdatedAt,
	)
	if err != nil {
		return domain.LandingSubmission{}, err
	}
	submission.OrganizationID = organizationID
	if sourceURL != nil {
		submission.SourceURL = *sourceURL
	}
	if referrer != nil {
		submission.Referrer = *referrer
	}
	if utmSource != nil {
		submission.UTMSource = *utmSource
	}
	if utmMedium != nil {
		submission.UTMMedium = *utmMedium
	}
	if utmCampaign != nil {
		submission.UTMCampaign = *utmCampaign
	}
	if utmTerm != nil {
		submission.UTMTerm = *utmTerm
	}
	if utmContent != nil {
		submission.UTMContent = *utmContent
	}
	if ipAddressHash != nil {
		submission.IPAddressHash = *ipAddressHash
	}
	if userAgent != nil {
		submission.UserAgent = *userAgent
	}
	if idempotencyKey != nil {
		submission.IdempotencyKey = *idempotencyKey
	}
	return submission, nil
}

func (r *submissionRepository) Create(ctx context.Context, scope coretenant.Scope, params CreateSubmissionParams) (domain.LandingSubmission, error) {
	if !scope.IsValid() {
		return domain.LandingSubmission{}, coretenant.ErrInvalidScope
	}

	query := `
		INSERT INTO landing_submissions (
			organization_id, landing_page_id, form_id, reference, status,
			submitted_data, source_url, referrer, utm_source, utm_medium,
			utm_campaign, utm_term, utm_content, ip_address_hash, user_agent,
			idempotency_key
		) VALUES (
			$1, $2, $3, $4, $5, $6, $7, $8, $9, $10,
			$11, $12, $13, $14, $15, $16
		) RETURNING` + submissionColumns

	submittedData := params.SubmittedData
	if submittedData == nil {
		submittedData = map[string]any{}
	}

	var idempotencyKeyInput interface{} = nil
	if params.IdempotencyKey != "" {
		idempotencyKeyInput = params.IdempotencyKey
	}

	var submission domain.LandingSubmission
	err := r.withTx(ctx, scope, func(tx pgx.Tx) error {
		var err error
		submission, err = scanSubmission(tx.QueryRow(ctx, query,
			scope.OrganizationID(),
			params.LandingPageID,
			params.FormID,
			params.Reference,
			params.Status,
			submittedData,
			params.SourceURL,
			params.Referrer,
			params.UTMSource,
			params.UTMMedium,
			params.UTMCampaign,
			params.UTMTerm,
			params.UTMContent,
			params.IPAddressHash,
			params.UserAgent,
			idempotencyKeyInput,
		), scope.OrganizationID())
		return err
	})
	if err != nil {
		return domain.LandingSubmission{}, err
	}
	return submission, nil
}

func (r *submissionRepository) FindByID(ctx context.Context, scope coretenant.Scope, id string) (domain.LandingSubmission, error) {
	if !scope.IsValid() {
		return domain.LandingSubmission{}, coretenant.ErrInvalidScope
	}

	query := `SELECT` + submissionColumns + `
		FROM landing_submissions
		WHERE id = $1 AND organization_id = $2 AND deleted_at IS NULL`

	var submission domain.LandingSubmission
	err := r.withTx(ctx, scope, func(tx pgx.Tx) error {
		var err error
		submission, err = scanSubmission(tx.QueryRow(ctx, query, id, scope.OrganizationID()), scope.OrganizationID())
		return err
	})
	if err != nil {
		return domain.LandingSubmission{}, err
	}
	return submission, nil
}

func (r *submissionRepository) FindByIdempotencyKey(ctx context.Context, scope coretenant.Scope, key string) (domain.LandingSubmission, error) {
	if !scope.IsValid() {
		return domain.LandingSubmission{}, coretenant.ErrInvalidScope
	}

	query := `SELECT` + submissionColumns + `
		FROM landing_submissions
		WHERE idempotency_key = $1 AND organization_id = $2 AND deleted_at IS NULL`

	var submission domain.LandingSubmission
	err := r.withTx(ctx, scope, func(tx pgx.Tx) error {
		var err error
		submission, err = scanSubmission(tx.QueryRow(ctx, query, key, scope.OrganizationID()), scope.OrganizationID())
		return err
	})
	if err != nil {
		return domain.LandingSubmission{}, err
	}
	return submission, nil
}

func buildSubmissionWhere(orgID string, filter SubmissionFilter) (string, []interface{}) {
	where := `WHERE organization_id = $1 AND deleted_at IS NULL`
	args := []interface{}{orgID}
	argCount := 2

	if filter.LandingPageID != "" {
		where += fmt.Sprintf(" AND landing_page_id = $%d", argCount)
		args = append(args, filter.LandingPageID)
		argCount++
	}
	if filter.FormID != "" {
		where += fmt.Sprintf(" AND form_id = $%d", argCount)
		args = append(args, filter.FormID)
		argCount++
	}
	if filter.Status != "" {
		where += fmt.Sprintf(" AND status = $%d", argCount)
		args = append(args, filter.Status)
		argCount++
	}
	if filter.CRMSyncStatus != "" {
		where += fmt.Sprintf(" AND crm_sync_status = $%d", argCount)
		args = append(args, filter.CRMSyncStatus)
		argCount++
	}
	if search := strings.TrimSpace(filter.Search); search != "" {
		pattern := "%" + search + "%"
		where += fmt.Sprintf(
			" AND (COALESCE(reference, '') ILIKE $%d OR submitted_data::text ILIKE $%d OR COALESCE(source_url, '') ILIKE $%d OR COALESCE(utm_source, '') ILIKE $%d OR COALESCE(utm_campaign, '') ILIKE $%d)",
			argCount, argCount, argCount, argCount, argCount,
		)
		args = append(args, pattern)
	}
	return where, args
}

func (r *submissionRepository) List(ctx context.Context, scope coretenant.Scope, filter SubmissionFilter) ([]domain.LandingSubmission, error) {
	if !scope.IsValid() {
		return nil, coretenant.ErrInvalidScope
	}

	where, args := buildSubmissionWhere(scope.OrganizationID(), filter)
	query := `SELECT` + submissionColumns + ` FROM landing_submissions ` + where + ` ORDER BY submitted_at DESC`
	argCount := len(args) + 1

	if filter.Limit > 0 {
		query += fmt.Sprintf(" LIMIT $%d", argCount)
		args = append(args, filter.Limit)
		argCount++
	}
	if filter.Offset > 0 {
		query += fmt.Sprintf(" OFFSET $%d", argCount)
		args = append(args, filter.Offset)
	}

	submissions := []domain.LandingSubmission{}

	err := r.withTx(ctx, scope, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, query, args...)
		if err != nil {
			return err
		}
		defer rows.Close()

		for rows.Next() {
			submission, err := scanSubmission(rows, scope.OrganizationID())
			if err != nil {
				return err
			}
			submissions = append(submissions, submission)
		}
		return rows.Err()
	})

	if err != nil {
		return nil, err
	}

	return submissions, nil
}

func (r *submissionRepository) Count(ctx context.Context, scope coretenant.Scope, filter SubmissionFilter) (int64, error) {
	if !scope.IsValid() {
		return 0, coretenant.ErrInvalidScope
	}

	where, args := buildSubmissionWhere(scope.OrganizationID(), filter)
	query := `SELECT COUNT(*) FROM landing_submissions ` + where

	var total int64
	err := r.withTx(ctx, scope, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, query, args...).Scan(&total)
	})
	if err != nil {
		return 0, err
	}
	return total, nil
}

func (r *submissionRepository) Update(ctx context.Context, scope coretenant.Scope, id string, params UpdateSubmissionParams) (domain.LandingSubmission, error) {
	if !scope.IsValid() {
		return domain.LandingSubmission{}, coretenant.ErrInvalidScope
	}

	query := `UPDATE landing_submissions SET updated_at = NOW()`
	var args []interface{}
	argCount := 1

	if params.Status != nil {
		args = append(args, *params.Status)
		query += fmt.Sprintf(", status = $%d", argCount)
		argCount++
	}

	args = append(args, id, scope.OrganizationID())
	query += fmt.Sprintf(" WHERE id = $%d AND organization_id = $%d AND deleted_at IS NULL RETURNING ", argCount, argCount+1)
	query += submissionColumns

	var submission domain.LandingSubmission
	err := r.withTx(ctx, scope, func(tx pgx.Tx) error {
		var err error
		submission, err = scanSubmission(tx.QueryRow(ctx, query, args...), scope.OrganizationID())
		return err
	})
	if err != nil {
		return domain.LandingSubmission{}, err
	}
	return submission, nil
}

func (r *submissionRepository) UpdateCRMSync(ctx context.Context, scope coretenant.Scope, id string, p UpdateCRMSyncParams) (domain.LandingSubmission, error) {
	if !scope.IsValid() {
		return domain.LandingSubmission{}, coretenant.ErrInvalidScope
	}

	var leadID interface{} = nil
	if p.LeadID != "" {
		leadID = p.LeadID
	}
	var syncErr interface{} = nil
	if p.Error != "" {
		syncErr = p.Error
	}

	query := `
		UPDATE landing_submissions
		SET crm_lead_id = $1, crm_sync_status = $2, crm_sync_error = $3, updated_at = NOW()
		WHERE id = $4 AND organization_id = $5 AND deleted_at IS NULL
		RETURNING` + submissionColumns
	args := []interface{}{leadID, p.Status, syncErr, id, scope.OrganizationID()}

	if p.SubmissionStatus != nil {
		query = `
			UPDATE landing_submissions
			SET crm_lead_id = $1,
				crm_sync_status = $2,
				crm_sync_error = $3,
				status = CASE WHEN status = 'new' THEN $4 ELSE status END,
				updated_at = NOW()
			WHERE id = $5 AND organization_id = $6 AND deleted_at IS NULL
			RETURNING` + submissionColumns
		args = []interface{}{leadID, p.Status, syncErr, *p.SubmissionStatus, id, scope.OrganizationID()}
	}

	var submission domain.LandingSubmission
	err := r.withTx(ctx, scope, func(tx pgx.Tx) error {
		var err error
		submission, err = scanSubmission(tx.QueryRow(ctx, query, args...), scope.OrganizationID())
		return err
	})
	if err != nil {
		return domain.LandingSubmission{}, err
	}
	return submission, nil
}

func (r *submissionRepository) Delete(ctx context.Context, scope coretenant.Scope, id string) error {
	if !scope.IsValid() {
		return coretenant.ErrInvalidScope
	}

	query := `
		UPDATE landing_submissions
		SET deleted_at = NOW()
		WHERE id = $1 AND organization_id = $2 AND deleted_at IS NULL
	`

	return r.withTx(ctx, scope, func(tx pgx.Tx) error {
		cmdTag, err := tx.Exec(ctx, query, id, scope.OrganizationID())
		if err != nil {
			return err
		}
		if cmdTag.RowsAffected() == 0 {
			return pgx.ErrNoRows
		}
		return nil
	})
}

func (r *submissionRepository) CreateNote(ctx context.Context, scope coretenant.Scope, params CreateSubmissionNoteParams) error {
	if !scope.IsValid() {
		return coretenant.ErrInvalidScope
	}

	query := `
		INSERT INTO landing_submission_notes (
			organization_id, submission_id, note, created_by
		) VALUES (
			$1, $2, $3, $4
		)
	`

	var createdBy interface{} = nil
	if params.CreatedBy != "" {
		createdBy = params.CreatedBy
	}

	return r.withTx(ctx, scope, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, query,
			scope.OrganizationID(),
			params.SubmissionID,
			params.Note,
			createdBy,
		)
		return err
	})
}

func (r *submissionRepository) ListNotes(ctx context.Context, scope coretenant.Scope, submissionID string) ([]domain.LandingSubmissionNote, error) {
	if !scope.IsValid() {
		return nil, coretenant.ErrInvalidScope
	}

	query := `
		SELECT id, organization_id, submission_id, note, COALESCE(created_by::text, ''), created_at, updated_at
		FROM landing_submission_notes
		WHERE organization_id = $1 AND submission_id = $2
		ORDER BY created_at DESC
	`

	notes := []domain.LandingSubmissionNote{}
	err := r.withTx(ctx, scope, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, query, scope.OrganizationID(), submissionID)
		if err != nil {
			return err
		}
		defer rows.Close()

		for rows.Next() {
			var n domain.LandingSubmissionNote
			if err := rows.Scan(&n.ID, &n.OrganizationID, &n.SubmissionID, &n.Note, &n.CreatedBy, &n.CreatedAt, &n.UpdatedAt); err != nil {
				return err
			}
			notes = append(notes, n)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return notes, nil
}
