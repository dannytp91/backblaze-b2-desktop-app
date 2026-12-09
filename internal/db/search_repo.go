package db

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
)

// IndexedFile represents a B2 object indexed in PostgreSQL for full-text and tag search.
type IndexedFile struct {
	ID              uuid.UUID
	AccountID       uuid.UUID
	BucketName      string
	ObjectKey       string
	FileID          string
	ContentType     string
	SizeBytes       int64
	UploadTimestamp *time.Time
	ExtractedText   string
	Tags            []string
	IndexedAt       time.Time
}

// SearchQuery filters indexed files by full-text query, bucket, and tags.
type SearchQuery struct {
	AccountID  uuid.UUID
	Query      string
	BucketName string
	Tags       []string
	Limit      int
}

// TagCount summarizes how many indexed files carry a tag for an account.
type TagCount struct {
	Tag   string
	Count int
}

// SearchRepo manages files_index and file_tags in PostgreSQL.
type SearchRepo struct {
	store *Store
}

// UpsertFile inserts or updates a file index record and replaces its deterministic ('rule') tags
// while preserving any user-added ('manual') tags.
func (r *SearchRepo) UpsertFile(ctx context.Context, f IndexedFile, ruleTags []string) (IndexedFile, error) {
	pool, err := r.store.getPool()
	if err != nil {
		return IndexedFile{}, err
	}
	if f.ID == uuid.Nil {
		f.ID = uuid.New()
	}

	tx, err := pool.Begin(ctx)
	if err != nil {
		r.store.noteQueryError(err)
		return IndexedFile{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	err = tx.QueryRow(ctx, `
		INSERT INTO files_index (
			id, account_id, bucket_name, object_key, file_id,
			content_type, size_bytes, upload_timestamp, extracted_text, indexed_at
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, NOW())
		ON CONFLICT (account_id, bucket_name, object_key) DO UPDATE SET
			file_id = CASE WHEN EXCLUDED.file_id <> '' THEN EXCLUDED.file_id ELSE files_index.file_id END,
			content_type = CASE WHEN EXCLUDED.content_type <> '' THEN EXCLUDED.content_type ELSE files_index.content_type END,
			size_bytes = CASE WHEN EXCLUDED.size_bytes > 0 THEN EXCLUDED.size_bytes ELSE files_index.size_bytes END,
			upload_timestamp = COALESCE(EXCLUDED.upload_timestamp, files_index.upload_timestamp),
			extracted_text = CASE WHEN EXCLUDED.extracted_text <> '' THEN EXCLUDED.extracted_text ELSE files_index.extracted_text END,
			indexed_at = NOW()
		RETURNING id, account_id, bucket_name, object_key, file_id, content_type, size_bytes, upload_timestamp, extracted_text, indexed_at
	`, f.ID, f.AccountID, f.BucketName, f.ObjectKey, f.FileID,
		f.ContentType, f.SizeBytes, f.UploadTimestamp, f.ExtractedText,
	).Scan(
		&f.ID, &f.AccountID, &f.BucketName, &f.ObjectKey, &f.FileID,
		&f.ContentType, &f.SizeBytes, &f.UploadTimestamp, &f.ExtractedText, &f.IndexedAt,
	)
	if err != nil {
		r.store.noteQueryError(err)
		return IndexedFile{}, err
	}

	if _, err := tx.Exec(ctx, `DELETE FROM file_tags WHERE file_index_id = $1 AND source = 'rule'`, f.ID); err != nil {
		r.store.noteQueryError(err)
		return IndexedFile{}, err
	}

	for _, rawTag := range ruleTags {
		tag := normalizeTag(rawTag)
		if tag == "" {
			continue
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO file_tags (file_index_id, tag, source)
			VALUES ($1, $2, 'rule')
			ON CONFLICT (file_index_id, tag) DO NOTHING
		`, f.ID, tag); err != nil {
			r.store.noteQueryError(err)
			return IndexedFile{}, err
		}
	}

	if err := tx.Commit(ctx); err != nil {
		r.store.noteQueryError(err)
		return IndexedFile{}, err
	}
	return f, nil
}

// DeleteFile removes an indexed object when it is deleted from B2.
func (r *SearchRepo) DeleteFile(ctx context.Context, accountID uuid.UUID, bucketName, objectKey string) error {
	pool, err := r.store.getPool()
	if err != nil {
		return err
	}
	_, err = pool.Exec(ctx, `
		DELETE FROM files_index
		WHERE account_id = $1 AND bucket_name = $2 AND object_key = $3
	`, accountID, bucketName, objectKey)
	if err != nil {
		r.store.noteQueryError(err)
		return err
	}
	return nil
}

// AddManualTag attaches a user-supplied tag to an indexed file.
func (r *SearchRepo) AddManualTag(ctx context.Context, fileIndexID uuid.UUID, rawTag string) error {
	pool, err := r.store.getPool()
	if err != nil {
		return err
	}
	tag := normalizeTag(rawTag)
	if tag == "" {
		return fmt.Errorf("tag cannot be empty")
	}
	_, err = pool.Exec(ctx, `
		INSERT INTO file_tags (file_index_id, tag, source)
		VALUES ($1, $2, 'manual')
		ON CONFLICT (file_index_id, tag) DO UPDATE SET source = 'manual'
	`, fileIndexID, tag)
	if err != nil {
		r.store.noteQueryError(err)
		return err
	}
	return nil
}

// RemoveTag deletes a tag (manual or rule) from an indexed file.
func (r *SearchRepo) RemoveTag(ctx context.Context, fileIndexID uuid.UUID, rawTag string) error {
	pool, err := r.store.getPool()
	if err != nil {
		return err
	}
	tag := normalizeTag(rawTag)
	if tag == "" {
		return nil
	}
	_, err = pool.Exec(ctx, `
		DELETE FROM file_tags WHERE file_index_id = $1 AND tag = $2
	`, fileIndexID, tag)
	if err != nil {
		r.store.noteQueryError(err)
		return err
	}
	return nil
}

// ListTags returns all tags and their file counts for accountID.
func (r *SearchRepo) ListTags(ctx context.Context, accountID uuid.UUID) ([]TagCount, error) {
	pool, err := r.store.getPool()
	if err != nil {
		return nil, err
	}
	rows, err := pool.Query(ctx, `
		SELECT ft.tag, COUNT(*)::int AS cnt
		FROM file_tags ft
		JOIN files_index fi ON fi.id = ft.file_index_id
		WHERE fi.account_id = $1
		GROUP BY ft.tag
		ORDER BY cnt DESC, ft.tag ASC
	`, accountID)
	if err != nil {
		r.store.noteQueryError(err)
		return nil, err
	}
	defer rows.Close()

	var out []TagCount
	for rows.Next() {
		var tc TagCount
		if err := rows.Scan(&tc.Tag, &tc.Count); err != nil {
			return nil, err
		}
		out = append(out, tc)
	}
	if err := rows.Err(); err != nil {
		r.store.noteQueryError(err)
		return nil, err
	}
	return out, nil
}

// Search queries files_index using PostgreSQL tsvector/GIN full-text search and optional bucket/tag filters.
func (r *SearchRepo) Search(ctx context.Context, q SearchQuery) ([]IndexedFile, error) {
	pool, err := r.store.getPool()
	if err != nil {
		return nil, err
	}
	if q.Limit <= 0 {
		q.Limit = 100
	} else if q.Limit > 500 {
		q.Limit = 500
	}

	queryText := strings.TrimSpace(q.Query)
	bucketName := strings.TrimSpace(q.BucketName)
	var cleanTags []string
	for _, t := range q.Tags {
		if nt := normalizeTag(t); nt != "" {
			cleanTags = append(cleanTags, nt)
		}
	}

	args := []any{q.AccountID}
	where := []string{"fi.account_id = $1"}
	orderBy := "fi.indexed_at DESC"

	if bucketName != "" {
		args = append(args, bucketName)
		where = append(where, fmt.Sprintf("fi.bucket_name = $%d", len(args)))
	}

	if queryText != "" {
		args = append(args, queryText)
		qIdx := len(args)
		where = append(where, fmt.Sprintf(
			"(fi.search_vector @@ websearch_to_tsquery('simple', $%d) OR fi.object_key ILIKE '%%' || $%d || '%%')",
			qIdx, qIdx,
		))
		orderBy = fmt.Sprintf(
			"ts_rank(fi.search_vector, websearch_to_tsquery('simple', $%d)) DESC, fi.indexed_at DESC",
			qIdx,
		)
	}

	if len(cleanTags) > 0 {
		args = append(args, cleanTags)
		tagIdx := len(args)
		args = append(args, len(cleanTags))
		cntIdx := len(args)
		where = append(where, fmt.Sprintf(`
			(SELECT COUNT(DISTINCT ft_f.tag)
			 FROM file_tags ft_f
			 WHERE ft_f.file_index_id = fi.id AND ft_f.tag = ANY($%d)) = $%d
		`, tagIdx, cntIdx))
	}

	args = append(args, q.Limit)
	limitIdx := len(args)

	sql := fmt.Sprintf(`
		SELECT
			fi.id, fi.account_id, fi.bucket_name, fi.object_key, fi.file_id,
			fi.content_type, fi.size_bytes, fi.upload_timestamp, fi.indexed_at,
			COALESCE(ARRAY_AGG(ft.tag ORDER BY ft.tag) FILTER (WHERE ft.tag IS NOT NULL), ARRAY[]::TEXT[])
		FROM files_index fi
		LEFT JOIN file_tags ft ON ft.file_index_id = fi.id
		WHERE %s
		GROUP BY fi.id
		ORDER BY %s
		LIMIT $%d
	`, strings.Join(where, " AND "), orderBy, limitIdx)

	rows, err := pool.Query(ctx, sql, args...)
	if err != nil {
		r.store.noteQueryError(err)
		return nil, err
	}
	defer rows.Close()

	var out []IndexedFile
	for rows.Next() {
		var f IndexedFile
		if err := rows.Scan(
			&f.ID, &f.AccountID, &f.BucketName, &f.ObjectKey, &f.FileID,
			&f.ContentType, &f.SizeBytes, &f.UploadTimestamp, &f.IndexedAt, &f.Tags,
		); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	if err := rows.Err(); err != nil {
		r.store.noteQueryError(err)
		return nil, err
	}
	return out, nil
}

func normalizeTag(raw string) string {
	return strings.ToLower(strings.TrimSpace(raw))
}
