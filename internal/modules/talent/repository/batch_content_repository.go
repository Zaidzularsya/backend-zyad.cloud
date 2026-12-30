package repository

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"zyad.cloud/internal/modules/talent/domain"
)

func (r *PostgresRepository) ListBatchMaterials(ctx context.Context, batchID string, onlyPublished bool) ([]domain.BatchMaterial, error) {
	q := `
		SELECT id, batch_id, week_label, title, description, role_scope, duration_label,
		       video_url, pdf_file_name, pdf_object_key, pdf_file_size,
		       thumbnail_object_key, thumbnail_content_type, sort_order, is_published,
		       created_by, created_at, updated_at
		FROM talent_batch_materials
		WHERE batch_id = $1`
	if onlyPublished {
		q += ` AND is_published = true`
	}
	q += ` ORDER BY sort_order ASC, created_at ASC`

	rows, err := r.db.Query(ctx, q, batchID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var items []domain.BatchMaterial
	for rows.Next() {
		m, err := scanBatchMaterial(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, m)
	}
	return items, rows.Err()
}

func scanBatchMaterial(row pgx.Row) (domain.BatchMaterial, error) {
	var m domain.BatchMaterial
	var role string
	err := row.Scan(
		&m.ID, &m.BatchID, &m.WeekLabel, &m.Title, &m.Description, &role, &m.DurationLabel,
		&m.VideoURL, &m.PDFFileName, &m.PDFObjectKey, &m.PDFFileSize,
		&m.ThumbnailObjectKey, &m.ThumbnailContentType, &m.SortOrder, &m.IsPublished,
		&m.CreatedBy, &m.CreatedAt, &m.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.BatchMaterial{}, ErrNotFound
	}
	if err != nil {
		return domain.BatchMaterial{}, err
	}
	m.RoleScope = domain.BatchRoleScope(role)
	return m, nil
}

func (r *PostgresRepository) FindBatchMaterialByID(ctx context.Context, id string) (domain.BatchMaterial, error) {
	const q = `
		SELECT id, batch_id, week_label, title, description, role_scope, duration_label,
		       video_url, pdf_file_name, pdf_object_key, pdf_file_size,
		       thumbnail_object_key, thumbnail_content_type, sort_order, is_published,
		       created_by, created_at, updated_at
		FROM talent_batch_materials
		WHERE id = $1`
	return scanBatchMaterial(r.db.QueryRow(ctx, q, id))
}

func (r *PostgresRepository) CreateBatchMaterial(ctx context.Context, m domain.BatchMaterial) (domain.BatchMaterial, error) {
	const q = `
		INSERT INTO talent_batch_materials (
			batch_id, week_label, title, description, role_scope, duration_label,
			video_url, pdf_file_name, pdf_object_key, pdf_file_size,
			thumbnail_object_key, thumbnail_content_type, sort_order, is_published, created_by
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, NULLIF($15, '')::uuid)
		RETURNING id, batch_id, week_label, title, description, role_scope, duration_label,
		          video_url, pdf_file_name, pdf_object_key, pdf_file_size,
		          thumbnail_object_key, thumbnail_content_type, sort_order, is_published,
		          created_by, created_at, updated_at`
	createdBy := ""
	if m.CreatedBy != nil {
		createdBy = *m.CreatedBy
	}
	return scanBatchMaterial(r.db.QueryRow(ctx, q,
		m.BatchID, m.WeekLabel, m.Title, m.Description, string(m.RoleScope), m.DurationLabel,
		m.VideoURL, m.PDFFileName, m.PDFObjectKey, m.PDFFileSize,
		m.ThumbnailObjectKey, m.ThumbnailContentType, m.SortOrder, m.IsPublished, createdBy,
	))
}

func (r *PostgresRepository) UpdateBatchMaterial(ctx context.Context, m domain.BatchMaterial) (domain.BatchMaterial, error) {
	const q = `
		UPDATE talent_batch_materials
		SET week_label = $2,
		    title = $3,
		    description = $4,
		    role_scope = $5,
		    duration_label = $6,
		    video_url = $7,
		    pdf_file_name = $8,
		    pdf_object_key = $9,
		    pdf_file_size = $10,
		    thumbnail_object_key = $11,
		    thumbnail_content_type = $12,
		    sort_order = $13,
		    is_published = $14,
		    updated_at = now()
		WHERE id = $1
		RETURNING id, batch_id, week_label, title, description, role_scope, duration_label,
		          video_url, pdf_file_name, pdf_object_key, pdf_file_size,
		          thumbnail_object_key, thumbnail_content_type, sort_order, is_published,
		          created_by, created_at, updated_at`
	return scanBatchMaterial(r.db.QueryRow(ctx, q,
		m.ID, m.WeekLabel, m.Title, m.Description, string(m.RoleScope), m.DurationLabel,
		m.VideoURL, m.PDFFileName, m.PDFObjectKey, m.PDFFileSize,
		m.ThumbnailObjectKey, m.ThumbnailContentType, m.SortOrder, m.IsPublished,
	))
}

func (r *PostgresRepository) DeleteBatchMaterial(ctx context.Context, id string) (domain.BatchMaterial, error) {
	const q = `
		DELETE FROM talent_batch_materials
		WHERE id = $1
		RETURNING id, batch_id, week_label, title, description, role_scope, duration_label,
		          video_url, pdf_file_name, pdf_object_key, pdf_file_size,
		          thumbnail_object_key, thumbnail_content_type, sort_order, is_published,
		          created_by, created_at, updated_at`
	return scanBatchMaterial(r.db.QueryRow(ctx, q, id))
}

// --- Batch Tasks (Assignments, Questionnaires, Project Requirements) ---

func scanBatchTask(row pgx.Row) (domain.BatchTask, error) {
	var t domain.BatchTask
	var kind, role string
	var rawQuestions []byte
	err := row.Scan(
		&t.ID, &t.BatchID, &kind, &t.StageLabel, &t.Title, &t.Description, &role,
		&t.Deliverable, &t.QACriteria, &rawQuestions, &t.WeightPercent, &t.DueAt,
		&t.SortOrder, &t.IsPublished, &t.CreatedBy, &t.CreatedAt, &t.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.BatchTask{}, ErrNotFound
	}
	if err != nil {
		return domain.BatchTask{}, err
	}
	t.Kind = domain.BatchTaskKind(kind)
	t.RoleScope = domain.BatchRoleScope(role)
	if len(rawQuestions) > 0 {
		_ = json.Unmarshal(rawQuestions, &t.Questions)
	}
	if t.Questions == nil {
		t.Questions = make([]domain.QuestionnaireQuestion, 0)
	}
	return t, nil
}

func (r *PostgresRepository) ListBatchTasks(ctx context.Context, batchID string, onlyPublished bool) ([]domain.BatchTask, error) {
	q := `
		SELECT id, batch_id, kind, stage_label, title, description, role_scope,
		       deliverable, qa_criteria, questions, weight_percent, due_at,
		       sort_order, is_published, created_by, created_at, updated_at
		FROM talent_batch_tasks
		WHERE batch_id = $1`
	if onlyPublished {
		q += ` AND is_published = true`
	}
	q += ` ORDER BY sort_order ASC, created_at ASC`

	rows, err := r.db.Query(ctx, q, batchID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var items []domain.BatchTask
	for rows.Next() {
		t, err := scanBatchTask(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, t)
	}
	return items, rows.Err()
}

func (r *PostgresRepository) FindBatchTaskByID(ctx context.Context, id string) (domain.BatchTask, error) {
	const q = `
		SELECT id, batch_id, kind, stage_label, title, description, role_scope,
		       deliverable, qa_criteria, questions, weight_percent, due_at,
		       sort_order, is_published, created_by, created_at, updated_at
		FROM talent_batch_tasks
		WHERE id = $1`
	return scanBatchTask(r.db.QueryRow(ctx, q, id))
}

func (r *PostgresRepository) CreateBatchTask(ctx context.Context, t domain.BatchTask) (domain.BatchTask, error) {
	const q = `
		INSERT INTO talent_batch_tasks (
			batch_id, kind, stage_label, title, description, role_scope,
			deliverable, qa_criteria, questions, weight_percent, due_at,
			sort_order, is_published, created_by
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9::jsonb, $10, $11, $12, $13, NULLIF($14, '')::uuid)
		RETURNING id, batch_id, kind, stage_label, title, description, role_scope,
		          deliverable, qa_criteria, questions, weight_percent, due_at,
		          sort_order, is_published, created_by, created_at, updated_at`
	qJSON, _ := json.Marshal(t.Questions)
	if len(qJSON) == 0 || string(qJSON) == "null" {
		qJSON = []byte("[]")
	}
	createdBy := ""
	if t.CreatedBy != nil {
		createdBy = *t.CreatedBy
	}
	return scanBatchTask(r.db.QueryRow(ctx, q,
		t.BatchID, string(t.Kind), t.StageLabel, t.Title, t.Description, string(t.RoleScope),
		t.Deliverable, t.QACriteria, string(qJSON), t.WeightPercent, t.DueAt,
		t.SortOrder, t.IsPublished, createdBy,
	))
}

func (r *PostgresRepository) UpdateBatchTask(ctx context.Context, t domain.BatchTask) (domain.BatchTask, error) {
	const q = `
		UPDATE talent_batch_tasks
		SET kind = $2,
		    stage_label = $3,
		    title = $4,
		    description = $5,
		    role_scope = $6,
		    deliverable = $7,
		    qa_criteria = $8,
		    questions = $9::jsonb,
		    weight_percent = $10,
		    due_at = $11,
		    sort_order = $12,
		    is_published = $13,
		    updated_at = now()
		WHERE id = $1
		RETURNING id, batch_id, kind, stage_label, title, description, role_scope,
		          deliverable, qa_criteria, questions, weight_percent, due_at,
		          sort_order, is_published, created_by, created_at, updated_at`
	qJSON, _ := json.Marshal(t.Questions)
	if len(qJSON) == 0 || string(qJSON) == "null" {
		qJSON = []byte("[]")
	}
	return scanBatchTask(r.db.QueryRow(ctx, q,
		t.ID, string(t.Kind), t.StageLabel, t.Title, t.Description, string(t.RoleScope),
		t.Deliverable, t.QACriteria, string(qJSON), t.WeightPercent, t.DueAt,
		t.SortOrder, t.IsPublished,
	))
}

func (r *PostgresRepository) DeleteBatchTask(ctx context.Context, id string) error {
	cmd, err := r.db.Exec(ctx, `DELETE FROM talent_batch_tasks WHERE id = $1`, id)
	if err != nil {
		return err
	}
	if cmd.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// --- Batch Announcements & Social Forum ---

func (r *PostgresRepository) FindUserDisplayName(ctx context.Context, userID string) (string, error) {
	if userID == "" {
		return "", nil
	}
	var name string
	err := r.db.QueryRow(ctx, `SELECT COALESCE(NULLIF(BTRIM(name), ''), email, '') FROM users WHERE id = $1`, userID).Scan(&name)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return name, err
}

func scanBatchAnnouncement(row pgx.Row) (domain.BatchAnnouncement, error) {
	var a domain.BatchAnnouncement
	var category string
	var rawTags []byte
	err := row.Scan(
		&a.ID, &a.BatchID, &category, &a.AuthorName, &a.AuthorRole, &a.IsMentor,
		&a.Title, &a.Body, &a.CodeSnippet, &a.CodeLang, &rawTags,
		&a.IsPinned, &a.IsPublished,
		&a.LikesCount, &a.LikedByMe, &a.BookmarkedByMe,
		&a.CreatedBy, &a.CreatedAt, &a.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.BatchAnnouncement{}, ErrNotFound
	}
	if err != nil {
		return domain.BatchAnnouncement{}, err
	}
	a.Category = domain.ForumPostCategory(category)
	if len(rawTags) > 0 {
		_ = json.Unmarshal(rawTags, &a.Tags)
	}
	if a.Tags == nil {
		a.Tags = make([]string, 0)
	}
	a.Comments = make([]domain.BatchAnnouncementComment, 0)
	return a, nil
}

func scanBatchAnnouncementComment(row pgx.Row) (domain.BatchAnnouncementComment, error) {
	var c domain.BatchAnnouncementComment
	err := row.Scan(
		&c.ID, &c.AnnouncementID, &c.BatchID, &c.UserID,
		&c.AuthorName, &c.AuthorRole, &c.IsMentor, &c.Body,
		&c.LikesCount, &c.LikedByMe,
		&c.CreatedAt, &c.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.BatchAnnouncementComment{}, ErrNotFound
	}
	if err != nil {
		return domain.BatchAnnouncementComment{}, err
	}
	return c, nil
}

func (r *PostgresRepository) ListBatchAnnouncements(ctx context.Context, batchID string, onlyPublished bool, viewerUserID string) ([]domain.BatchAnnouncement, error) {
	q := `
		SELECT a.id, a.batch_id, a.category, a.author_name, a.author_role, a.is_mentor,
		       a.title, a.body, a.code_snippet, a.code_lang, a.tags,
		       a.is_pinned, a.is_published,
		       (SELECT COUNT(*)::int FROM talent_batch_announcement_likes l WHERE l.announcement_id = a.id) AS likes_count,
		       CASE WHEN NULLIF($2, '') IS NULL THEN false
		            ELSE EXISTS (SELECT 1 FROM talent_batch_announcement_likes l WHERE l.announcement_id = a.id AND l.user_id = $2::uuid)
		       END AS liked_by_me,
		       CASE WHEN NULLIF($2, '') IS NULL THEN false
		            ELSE EXISTS (SELECT 1 FROM talent_batch_announcement_bookmarks b WHERE b.announcement_id = a.id AND b.user_id = $2::uuid)
		       END AS bookmarked_by_me,
		       a.created_by, a.created_at, a.updated_at
		FROM talent_batch_announcements a
		WHERE a.batch_id = $1`
	if onlyPublished {
		q += ` AND a.is_published = true`
	}
	q += ` ORDER BY a.is_pinned DESC, a.created_at DESC`

	rows, err := r.db.Query(ctx, q, batchID, viewerUserID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var items []domain.BatchAnnouncement
	idxByID := make(map[string]int)
	for rows.Next() {
		a, err := scanBatchAnnouncement(rows)
		if err != nil {
			return nil, err
		}
		idxByID[a.ID] = len(items)
		items = append(items, a)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(items) == 0 {
		return items, nil
	}

	const cq = `
		SELECT c.id, c.announcement_id, c.batch_id, c.user_id,
		       c.author_name, c.author_role, c.is_mentor, c.body,
		       (SELECT COUNT(*)::int FROM talent_batch_comment_likes cl WHERE cl.comment_id = c.id) AS likes_count,
		       CASE WHEN NULLIF($2, '') IS NULL THEN false
		            ELSE EXISTS (SELECT 1 FROM talent_batch_comment_likes cl WHERE cl.comment_id = c.id AND cl.user_id = $2::uuid)
		       END AS liked_by_me,
		       c.created_at, c.updated_at
		FROM talent_batch_announcement_comments c
		WHERE c.batch_id = $1
		ORDER BY c.created_at ASC`
	cRows, err := r.db.Query(ctx, cq, batchID, viewerUserID)
	if err != nil {
		return nil, err
	}
	defer cRows.Close()

	for cRows.Next() {
		cm, err := scanBatchAnnouncementComment(cRows)
		if err != nil {
			return nil, err
		}
		if idx, ok := idxByID[cm.AnnouncementID]; ok {
			items[idx].Comments = append(items[idx].Comments, cm)
		}
	}
	return items, cRows.Err()
}

func (r *PostgresRepository) FindBatchAnnouncementByID(ctx context.Context, id, viewerUserID string) (domain.BatchAnnouncement, error) {
	const q = `
		SELECT a.id, a.batch_id, a.category, a.author_name, a.author_role, a.is_mentor,
		       a.title, a.body, a.code_snippet, a.code_lang, a.tags,
		       a.is_pinned, a.is_published,
		       (SELECT COUNT(*)::int FROM talent_batch_announcement_likes l WHERE l.announcement_id = a.id) AS likes_count,
		       CASE WHEN NULLIF($2, '') IS NULL THEN false
		            ELSE EXISTS (SELECT 1 FROM talent_batch_announcement_likes l WHERE l.announcement_id = a.id AND l.user_id = $2::uuid)
		       END AS liked_by_me,
		       CASE WHEN NULLIF($2, '') IS NULL THEN false
		            ELSE EXISTS (SELECT 1 FROM talent_batch_announcement_bookmarks b WHERE b.announcement_id = a.id AND b.user_id = $2::uuid)
		       END AS bookmarked_by_me,
		       a.created_by, a.created_at, a.updated_at
		FROM talent_batch_announcements a
		WHERE a.id = $1`
	return scanBatchAnnouncement(r.db.QueryRow(ctx, q, id, viewerUserID))
}

func (r *PostgresRepository) CreateBatchAnnouncement(ctx context.Context, a domain.BatchAnnouncement) (domain.BatchAnnouncement, error) {
	const q = `
		INSERT INTO talent_batch_announcements (
			batch_id, category, author_name, author_role, is_mentor,
			title, body, code_snippet, code_lang, tags,
			is_pinned, is_published, created_by
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10::jsonb, $11, $12, NULLIF($13, '')::uuid)
		RETURNING id, batch_id, category, author_name, author_role, is_mentor,
		          title, body, code_snippet, code_lang, tags,
		          is_pinned, is_published,
		          0::int AS likes_count, false AS liked_by_me, false AS bookmarked_by_me,
		          created_by, created_at, updated_at`
	createdBy := ""
	if a.CreatedBy != nil {
		createdBy = *a.CreatedBy
	}
	tagsJSON, _ := json.Marshal(a.Tags)
	if len(tagsJSON) == 0 || string(tagsJSON) == "null" {
		tagsJSON = []byte("[]")
	}
	cat := string(a.Category)
	if cat == "" {
		cat = string(domain.ForumCategoryPengumuman)
	}
	return scanBatchAnnouncement(r.db.QueryRow(ctx, q,
		a.BatchID, cat, a.AuthorName, a.AuthorRole, a.IsMentor,
		a.Title, a.Body, a.CodeSnippet, a.CodeLang, string(tagsJSON),
		a.IsPinned, a.IsPublished, createdBy,
	))
}

func (r *PostgresRepository) UpdateBatchAnnouncement(ctx context.Context, a domain.BatchAnnouncement) (domain.BatchAnnouncement, error) {
	const q = `
		UPDATE talent_batch_announcements
		SET category = $2,
		    title = $3,
		    body = $4,
		    code_snippet = $5,
		    code_lang = $6,
		    tags = $7::jsonb,
		    is_pinned = $8,
		    is_published = $9,
		    updated_at = now()
		WHERE id = $1
		RETURNING id, batch_id, category, author_name, author_role, is_mentor,
		          title, body, code_snippet, code_lang, tags,
		          is_pinned, is_published,
		          (SELECT COUNT(*)::int FROM talent_batch_announcement_likes l WHERE l.announcement_id = talent_batch_announcements.id) AS likes_count,
		          false AS liked_by_me,
		          false AS bookmarked_by_me,
		          created_by, created_at, updated_at`
	tagsJSON, _ := json.Marshal(a.Tags)
	if len(tagsJSON) == 0 || string(tagsJSON) == "null" {
		tagsJSON = []byte("[]")
	}
	cat := string(a.Category)
	if cat == "" {
		cat = string(domain.ForumCategoryPengumuman)
	}
	return scanBatchAnnouncement(r.db.QueryRow(ctx, q,
		a.ID, cat, a.Title, a.Body, a.CodeSnippet, a.CodeLang, string(tagsJSON),
		a.IsPinned, a.IsPublished,
	))
}

func (r *PostgresRepository) DeleteBatchAnnouncement(ctx context.Context, id string) error {
	cmd, err := r.db.Exec(ctx, `DELETE FROM talent_batch_announcements WHERE id = $1`, id)
	if err != nil {
		return err
	}
	if cmd.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (r *PostgresRepository) CreateBatchAnnouncementComment(ctx context.Context, c domain.BatchAnnouncementComment) (domain.BatchAnnouncementComment, error) {
	const q = `
		INSERT INTO talent_batch_announcement_comments (
			announcement_id, batch_id, user_id, author_name, author_role, is_mentor, body
		)
		VALUES ($1, $2, NULLIF($3, '')::uuid, $4, $5, $6, $7)
		RETURNING id, announcement_id, batch_id, user_id,
		          author_name, author_role, is_mentor, body,
		          0::int AS likes_count, false AS liked_by_me,
		          created_at, updated_at`
	uid := ""
	if c.UserID != nil {
		uid = *c.UserID
	}
	return scanBatchAnnouncementComment(r.db.QueryRow(ctx, q,
		c.AnnouncementID, c.BatchID, uid, c.AuthorName, c.AuthorRole, c.IsMentor, c.Body,
	))
}

func (r *PostgresRepository) FindBatchAnnouncementCommentByID(ctx context.Context, id string) (domain.BatchAnnouncementComment, error) {
	const q = `
		SELECT id, announcement_id, batch_id, user_id,
		       author_name, author_role, is_mentor, body,
		       0::int AS likes_count, false AS liked_by_me,
		       created_at, updated_at
		FROM talent_batch_announcement_comments
		WHERE id = $1`
	return scanBatchAnnouncementComment(r.db.QueryRow(ctx, q, id))
}

func (r *PostgresRepository) DeleteBatchAnnouncementComment(ctx context.Context, id string) error {
	cmd, err := r.db.Exec(ctx, `DELETE FROM talent_batch_announcement_comments WHERE id = $1`, id)
	if err != nil {
		return err
	}
	if cmd.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (r *PostgresRepository) ToggleBatchAnnouncementLike(ctx context.Context, announcementID, userID string) (bool, int, error) {
	cmd, err := r.db.Exec(ctx, `DELETE FROM talent_batch_announcement_likes WHERE announcement_id = $1 AND user_id = $2`, announcementID, userID)
	if err != nil {
		return false, 0, err
	}
	liked := false
	if cmd.RowsAffected() == 0 {
		_, err = r.db.Exec(ctx, `INSERT INTO talent_batch_announcement_likes (announcement_id, user_id) VALUES ($1, $2) ON CONFLICT DO NOTHING`, announcementID, userID)
		if err != nil {
			return false, 0, err
		}
		liked = true
	}
	var count int
	if err := r.db.QueryRow(ctx, `SELECT COUNT(*)::int FROM talent_batch_announcement_likes WHERE announcement_id = $1`, announcementID).Scan(&count); err != nil {
		return liked, 0, err
	}
	return liked, count, nil
}

func (r *PostgresRepository) ToggleBatchAnnouncementBookmark(ctx context.Context, announcementID, userID string) (bool, error) {
	cmd, err := r.db.Exec(ctx, `DELETE FROM talent_batch_announcement_bookmarks WHERE announcement_id = $1 AND user_id = $2`, announcementID, userID)
	if err != nil {
		return false, err
	}
	if cmd.RowsAffected() == 0 {
		_, err = r.db.Exec(ctx, `INSERT INTO talent_batch_announcement_bookmarks (announcement_id, user_id) VALUES ($1, $2) ON CONFLICT DO NOTHING`, announcementID, userID)
		if err != nil {
			return false, err
		}
		return true, nil
	}
	return false, nil
}

func (r *PostgresRepository) ToggleBatchCommentLike(ctx context.Context, commentID, userID string) (bool, int, error) {
	cmd, err := r.db.Exec(ctx, `DELETE FROM talent_batch_comment_likes WHERE comment_id = $1 AND user_id = $2`, commentID, userID)
	if err != nil {
		return false, 0, err
	}
	liked := false
	if cmd.RowsAffected() == 0 {
		_, err = r.db.Exec(ctx, `INSERT INTO talent_batch_comment_likes (comment_id, user_id) VALUES ($1, $2) ON CONFLICT DO NOTHING`, commentID, userID)
		if err != nil {
			return false, 0, err
		}
		liked = true
	}
	var count int
	if err := r.db.QueryRow(ctx, `SELECT COUNT(*)::int FROM talent_batch_comment_likes WHERE comment_id = $1`, commentID).Scan(&count); err != nil {
		return liked, 0, err
	}
	return liked, count, nil
}

// --- Batch Schedules (Timeline & Gantt) ---

func scanBatchSchedule(row pgx.Row) (domain.BatchSchedule, error) {
	var s domain.BatchSchedule
	var phase string
	err := row.Scan(
		&s.ID, &s.BatchID, &phase, &s.CustomLabel, &s.Title, &s.Description,
		&s.StartsAt, &s.EndsAt, &s.SortOrder, &s.IsPublished,
		&s.CreatedBy, &s.CreatedAt, &s.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.BatchSchedule{}, ErrNotFound
	}
	if err != nil {
		return domain.BatchSchedule{}, err
	}
	s.PhaseKind = domain.BatchSchedulePhaseKind(phase)
	return s, nil
}

func (r *PostgresRepository) ListBatchSchedules(ctx context.Context, batchID string, onlyPublished bool) ([]domain.BatchSchedule, error) {
	q := `
		SELECT id, batch_id, phase_kind, custom_label, title, description,
		       starts_at, ends_at, sort_order, is_published,
		       created_by, created_at, updated_at
		FROM talent_batch_schedules
		WHERE batch_id = $1`
	if onlyPublished {
		q += ` AND is_published = true`
	}
	q += ` ORDER BY starts_at ASC, sort_order ASC, created_at ASC`

	rows, err := r.db.Query(ctx, q, batchID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var items []domain.BatchSchedule
	for rows.Next() {
		s, err := scanBatchSchedule(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, s)
	}
	return items, rows.Err()
}

func (r *PostgresRepository) FindBatchScheduleByID(ctx context.Context, id string) (domain.BatchSchedule, error) {
	const q = `
		SELECT id, batch_id, phase_kind, custom_label, title, description,
		       starts_at, ends_at, sort_order, is_published,
		       created_by, created_at, updated_at
		FROM talent_batch_schedules
		WHERE id = $1`
	return scanBatchSchedule(r.db.QueryRow(ctx, q, id))
}

func (r *PostgresRepository) CreateBatchSchedule(ctx context.Context, s domain.BatchSchedule) (domain.BatchSchedule, error) {
	const q = `
		INSERT INTO talent_batch_schedules (
			batch_id, phase_kind, custom_label, title, description,
			starts_at, ends_at, sort_order, is_published, created_by
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, NULLIF($10, '')::uuid)
		RETURNING id, batch_id, phase_kind, custom_label, title, description,
		          starts_at, ends_at, sort_order, is_published,
		          created_by, created_at, updated_at`
	createdBy := ""
	if s.CreatedBy != nil {
		createdBy = *s.CreatedBy
	}
	return scanBatchSchedule(r.db.QueryRow(ctx, q,
		s.BatchID, string(s.PhaseKind), s.CustomLabel, s.Title, s.Description,
		s.StartsAt, s.EndsAt, s.SortOrder, s.IsPublished, createdBy,
	))
}

func (r *PostgresRepository) UpdateBatchSchedule(ctx context.Context, s domain.BatchSchedule) (domain.BatchSchedule, error) {
	const q = `
		UPDATE talent_batch_schedules
		SET phase_kind = $2,
		    custom_label = $3,
		    title = $4,
		    description = $5,
		    starts_at = $6,
		    ends_at = $7,
		    sort_order = $8,
		    is_published = $9,
		    updated_at = now()
		WHERE id = $1
		RETURNING id, batch_id, phase_kind, custom_label, title, description,
		          starts_at, ends_at, sort_order, is_published,
		          created_by, created_at, updated_at`
	return scanBatchSchedule(r.db.QueryRow(ctx, q,
		s.ID, string(s.PhaseKind), s.CustomLabel, s.Title, s.Description,
		s.StartsAt, s.EndsAt, s.SortOrder, s.IsPublished,
	))
}

func (r *PostgresRepository) DeleteBatchSchedule(ctx context.Context, id string) (domain.BatchSchedule, error) {
	const q = `
		DELETE FROM talent_batch_schedules
		WHERE id = $1
		RETURNING id, batch_id, phase_kind, custom_label, title, description,
		          starts_at, ends_at, sort_order, is_published,
		          created_by, created_at, updated_at`
	return scanBatchSchedule(r.db.QueryRow(ctx, q, id))
}

func (r *PostgresRepository) SyncBatchWindowDates(ctx context.Context, batchID string, regOpens, regCloses, startsAt, endsAt *time.Time) error {
	const q = `
		UPDATE talent_batches
		SET registration_opens_at = $2,
		    registration_closes_at = $3,
		    starts_at = COALESCE($4, starts_at),
		    ends_at = COALESCE($5, ends_at),
		    updated_at = now()
		WHERE id = $1`
	_, err := r.db.Exec(ctx, q, batchID, regOpens, regCloses, startsAt, endsAt)
	return err
}

// --- Talent Task Submissions ---

func scanTaskSubmission(row pgx.Row) (domain.TaskSubmission, error) {
	var s domain.TaskSubmission
	var status string
	var rawAnswers, rawChecks []byte
	err := row.Scan(
		&s.ID, &s.TaskID, &s.BatchID, &s.UserID, &status,
		&s.SubmissionURL, &s.DemoURL, &s.Notes, &rawAnswers, &rawChecks,
		&s.Score, &s.MentorFeedback, &s.SubmittedAt, &s.GradedAt,
		&s.CreatedAt, &s.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.TaskSubmission{}, ErrNotFound
	}
	if err != nil {
		return domain.TaskSubmission{}, err
	}
	s.Status = domain.TaskSubmissionStatus(status)
	if len(rawAnswers) > 0 {
		_ = json.Unmarshal(rawAnswers, &s.Answers)
	}
	if s.Answers == nil {
		s.Answers = make([]string, 0)
	}
	if len(rawChecks) > 0 {
		_ = json.Unmarshal(rawChecks, &s.QAChecks)
	}
	if s.QAChecks == nil {
		s.QAChecks = make([]bool, 0)
	}
	return s, nil
}

func (r *PostgresRepository) ListTaskSubmissionsByBatchAndUser(ctx context.Context, batchID, userID string) ([]domain.TaskSubmission, error) {
	const q = `
		SELECT id, task_id, batch_id, user_id, status,
		       submission_url, demo_url, notes, answers, qa_checks,
		       score, mentor_feedback, submitted_at, graded_at,
		       created_at, updated_at
		FROM talent_task_submissions
		WHERE batch_id = $1 AND user_id = $2
		ORDER BY updated_at DESC`
	rows, err := r.db.Query(ctx, q, batchID, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var items []domain.TaskSubmission
	for rows.Next() {
		item, err := scanTaskSubmission(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (r *PostgresRepository) FindTaskSubmissionByTaskAndUser(ctx context.Context, taskID, userID string) (domain.TaskSubmission, error) {
	const q = `
		SELECT id, task_id, batch_id, user_id, status,
		       submission_url, demo_url, notes, answers, qa_checks,
		       score, mentor_feedback, submitted_at, graded_at,
		       created_at, updated_at
		FROM talent_task_submissions
		WHERE task_id = $1 AND user_id = $2`
	return scanTaskSubmission(r.db.QueryRow(ctx, q, taskID, userID))
}

func (r *PostgresRepository) UpsertTaskSubmission(ctx context.Context, s domain.TaskSubmission) (domain.TaskSubmission, error) {
	const q = `
		INSERT INTO talent_task_submissions (
			task_id, batch_id, user_id, status,
			submission_url, demo_url, notes, answers, qa_checks, submitted_at
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8::jsonb, $9::jsonb, $10)
		ON CONFLICT (task_id, user_id) DO UPDATE SET
			status = EXCLUDED.status,
			submission_url = EXCLUDED.submission_url,
			demo_url = EXCLUDED.demo_url,
			notes = EXCLUDED.notes,
			answers = EXCLUDED.answers,
			qa_checks = EXCLUDED.qa_checks,
			submitted_at = COALESCE(EXCLUDED.submitted_at, talent_task_submissions.submitted_at),
			updated_at = now()
		RETURNING id, task_id, batch_id, user_id, status,
		          submission_url, demo_url, notes, answers, qa_checks,
		          score, mentor_feedback, submitted_at, graded_at,
		          created_at, updated_at`
	ansJSON, _ := json.Marshal(s.Answers)
	if len(ansJSON) == 0 || string(ansJSON) == "null" {
		ansJSON = []byte("[]")
	}
	chkJSON, _ := json.Marshal(s.QAChecks)
	if len(chkJSON) == 0 || string(chkJSON) == "null" {
		chkJSON = []byte("[]")
	}
	return scanTaskSubmission(r.db.QueryRow(ctx, q,
		s.TaskID, s.BatchID, s.UserID, string(s.Status),
		s.SubmissionURL, s.DemoURL, s.Notes, string(ansJSON), string(chkJSON), s.SubmittedAt,
	))
}
