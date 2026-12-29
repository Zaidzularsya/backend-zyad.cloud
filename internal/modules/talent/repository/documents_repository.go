package repository

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"zyad.cloud/internal/modules/talent/domain"
)

func (r *PostgresRepository) ListDocumentsByUser(ctx context.Context, userID string) ([]domain.Document, error) {
	const q = `
		SELECT id, user_id, doc_type, title, file_name, content_type, file_size, object_key, created_at
		FROM talent_documents
		WHERE user_id = $1
		ORDER BY created_at DESC`
	rows, err := r.db.Query(ctx, q, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var items []domain.Document
	for rows.Next() {
		var d domain.Document
		var docType string
		if err := rows.Scan(
			&d.ID, &d.UserID, &docType, &d.Title, &d.FileName,
			&d.ContentType, &d.FileSize, &d.ObjectKey, &d.CreatedAt,
		); err != nil {
			return nil, err
		}
		d.DocType = domain.DocumentType(docType)
		items = append(items, d)
	}
	return items, rows.Err()
}

func (r *PostgresRepository) CreateDocument(ctx context.Context, d domain.Document) (domain.Document, error) {
	const q = `
		INSERT INTO talent_documents (user_id, doc_type, title, file_name, content_type, file_size, object_key)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		RETURNING id, user_id, doc_type, title, file_name, content_type, file_size, object_key, created_at`
	var out domain.Document
	var docType string
	err := r.db.QueryRow(ctx, q,
		d.UserID, string(d.DocType), d.Title, d.FileName, d.ContentType, d.FileSize, d.ObjectKey,
	).Scan(
		&out.ID, &out.UserID, &docType, &out.Title, &out.FileName,
		&out.ContentType, &out.FileSize, &out.ObjectKey, &out.CreatedAt,
	)
	if err != nil {
		return domain.Document{}, err
	}
	out.DocType = domain.DocumentType(docType)
	return out, nil
}

func (r *PostgresRepository) FindDocumentByIDAndUser(ctx context.Context, id, userID string) (domain.Document, error) {
	const q = `
		SELECT id, user_id, doc_type, title, file_name, content_type, file_size, object_key, created_at
		FROM talent_documents
		WHERE id = $1 AND user_id = $2`
	var d domain.Document
	var docType string
	err := r.db.QueryRow(ctx, q, id, userID).Scan(
		&d.ID, &d.UserID, &docType, &d.Title, &d.FileName,
		&d.ContentType, &d.FileSize, &d.ObjectKey, &d.CreatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Document{}, ErrNotFound
	}
	if err != nil {
		return domain.Document{}, err
	}
	d.DocType = domain.DocumentType(docType)
	return d, nil
}

func (r *PostgresRepository) DeleteDocument(ctx context.Context, id, userID string) (domain.Document, error) {
	const q = `
		DELETE FROM talent_documents
		WHERE id = $1 AND user_id = $2
		RETURNING id, user_id, doc_type, title, file_name, content_type, file_size, object_key, created_at`
	var d domain.Document
	var docType string
	err := r.db.QueryRow(ctx, q, id, userID).Scan(
		&d.ID, &d.UserID, &docType, &d.Title, &d.FileName,
		&d.ContentType, &d.FileSize, &d.ObjectKey, &d.CreatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Document{}, ErrNotFound
	}
	if err != nil {
		return domain.Document{}, err
	}
	d.DocType = domain.DocumentType(docType)
	return d, nil
}
