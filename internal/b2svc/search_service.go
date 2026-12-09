package b2svc

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"b2desktop/internal/b2client"
	"b2desktop/internal/db"
	"b2desktop/internal/tagging"

	"github.com/google/uuid"
)

// SearchRepository is the persistence subset SearchService needs (satisfied by *db.SearchRepo).
type SearchRepository interface {
	UpsertFile(ctx context.Context, f db.IndexedFile, ruleTags []string) (db.IndexedFile, error)
	DeleteFile(ctx context.Context, accountID uuid.UUID, bucketName, objectKey string) error
	AddManualTag(ctx context.Context, fileIndexID uuid.UUID, tag string) error
	RemoveTag(ctx context.Context, fileIndexID uuid.UUID, tag string) error
	ListTags(ctx context.Context, accountID uuid.UUID) ([]db.TagCount, error)
	Search(ctx context.Context, q db.SearchQuery) ([]db.IndexedFile, error)
}

// FileIndexer hooks Tier 1 (browse) and Tier 2 (upload/download) events into files_index.
type FileIndexer interface {
	IndexListedItems(ctx context.Context, accountID uuid.UUID, bucket string, items []b2client.ObjectItem)
	IndexTransferFile(ctx context.Context, accountID uuid.UUID, bucket, key, localPath string, sizeBytes int64)
	RemoveIndexedFile(ctx context.Context, accountID uuid.UUID, bucket, key string)
}

// IndexedFileDTO is returned by SearchService.Search to the frontend.
type IndexedFileDTO struct {
	ID              string   `json:"id"`
	BucketName      string   `json:"bucketName"`
	ObjectKey       string   `json:"objectKey"`
	FileID          string   `json:"fileId"`
	ContentType     string   `json:"contentType"`
	SizeBytes       int64    `json:"sizeBytes"`
	UploadTimestamp int64    `json:"uploadTimestamp"`
	Tags            []string `json:"tags"`
	IndexedAt       int64    `json:"indexedAt"`
}

// TagCountDTO summarizes an available tag and how many indexed files match it.
type TagCountDTO struct {
	Tag   string `json:"tag"`
	Count int    `json:"count"`
}

// SearchService exposes PostgreSQL full-text search and tag management to the frontend.
type SearchService struct {
	repo    SearchRepository
	session SessionProvider
	tagger  tagging.Tagger
}

func NewSearchService(repo SearchRepository, session SessionProvider, tagger tagging.Tagger) *SearchService {
	if tagger == nil {
		tagger = tagging.NewRuleTagger()
	}
	return &SearchService{
		repo:    repo,
		session: session,
		tagger:  tagger,
	}
}

// Search executes a full-text and/or tag-filtered query for the active account.
func (s *SearchService) Search(query, bucket string, tags []string, limit int) ([]IndexedFileDTO, error) {
	ctx := context.Background()
	acct, _, err := s.session.ActiveSession(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := s.repo.Search(ctx, db.SearchQuery{
		AccountID:  acct.ID,
		Query:      query,
		BucketName: bucket,
		Tags:       tags,
		Limit:      limit,
	})
	if err != nil {
		return nil, err
	}
	out := make([]IndexedFileDTO, 0, len(rows))
	for _, r := range rows {
		var uploadTS int64
		if r.UploadTimestamp != nil {
			uploadTS = r.UploadTimestamp.UnixMilli()
		}
		tagList := r.Tags
		if tagList == nil {
			tagList = []string{}
		}
		out = append(out, IndexedFileDTO{
			ID:              r.ID.String(),
			BucketName:      r.BucketName,
			ObjectKey:       r.ObjectKey,
			FileID:          r.FileID,
			ContentType:     r.ContentType,
			SizeBytes:       r.SizeBytes,
			UploadTimestamp: uploadTS,
			Tags:            tagList,
			IndexedAt:       r.IndexedAt.UnixMilli(),
		})
	}
	return out, nil
}

// ListTags returns all tags and file counts for the active account.
func (s *SearchService) ListTags() ([]TagCountDTO, error) {
	ctx := context.Background()
	acct, _, err := s.session.ActiveSession(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := s.repo.ListTags(ctx, acct.ID)
	if err != nil {
		return nil, err
	}
	out := make([]TagCountDTO, 0, len(rows))
	for _, r := range rows {
		out = append(out, TagCountDTO{Tag: r.Tag, Count: r.Count})
	}
	return out, nil
}

// AddTag attaches a manual tag to an indexed file.
func (s *SearchService) AddTag(fileIndexID, tag string) error {
	uid, err := uuid.Parse(strings.TrimSpace(fileIndexID))
	if err != nil {
		return fmt.Errorf("invalid file index id: %w", err)
	}
	tag = strings.TrimSpace(tag)
	if tag == "" {
		return errors.New("tag is required")
	}
	return s.repo.AddManualTag(context.Background(), uid, tag)
}

// RemoveTag deletes a tag from an indexed file.
func (s *SearchService) RemoveTag(fileIndexID, tag string) error {
	uid, err := uuid.Parse(strings.TrimSpace(fileIndexID))
	if err != nil {
		return fmt.Errorf("invalid file index id: %w", err)
	}
	return s.repo.RemoveTag(context.Background(), uid, tag)
}

// IndexListedItems performs best-effort Tier 1 metadata indexing during normal browsing (zero extra egress).
func (s *SearchService) IndexListedItems(ctx context.Context, accountID uuid.UUID, bucket string, items []b2client.ObjectItem) {
	for _, item := range items {
		if item.IsFolder {
			continue
		}
		var ts *time.Time
		if item.UploadTimestamp > 0 {
			t := time.UnixMilli(item.UploadTimestamp).UTC()
			ts = &t
		}
		ruleTags := s.tagger.Tag(item.Name, item.ContentType, item.Size)
		if _, err := s.repo.UpsertFile(ctx, db.IndexedFile{
			AccountID:       accountID,
			BucketName:      bucket,
			ObjectKey:       item.Name,
			FileID:          item.FileID,
			ContentType:     item.ContentType,
			SizeBytes:       item.Size,
			UploadTimestamp: ts,
		}, ruleTags); err != nil {
			slog.Warn("tier1 index upsert failed", "bucket", bucket, "key", item.Name, "err", err)
		}
	}
}

// IndexTransferFile performs best-effort Tier 2 text extraction + indexing after upload/download (zero extra egress).
func (s *SearchService) IndexTransferFile(ctx context.Context, accountID uuid.UUID, bucket, key, localPath string, sizeBytes int64) {
	extracted := tagging.ExtractTextIfSmall(localPath, tagging.MaxExtractBytes)
	ruleTags := s.tagger.Tag(key, "", sizeBytes)
	if _, err := s.repo.UpsertFile(ctx, db.IndexedFile{
		AccountID:     accountID,
		BucketName:    bucket,
		ObjectKey:     key,
		SizeBytes:     sizeBytes,
		ExtractedText: extracted,
	}, ruleTags); err != nil {
		slog.Warn("tier2 index upsert failed", "bucket", bucket, "key", key, "err", err)
	}
}

// RemoveIndexedFile removes a deleted object from files_index.
func (s *SearchService) RemoveIndexedFile(ctx context.Context, accountID uuid.UUID, bucket, key string) {
	if err := s.repo.DeleteFile(ctx, accountID, bucket, key); err != nil {
		slog.Warn("index delete failed", "bucket", bucket, "key", key, "err", err)
	}
}
