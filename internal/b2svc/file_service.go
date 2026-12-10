package b2svc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"b2desktop/internal/b2client"
)

const (
	DefaultListLimit = 200
	MaxListLimit     = 1000
)

// FileService exposes paginated prefix browsing, version management, delete, and rename to the frontend.
type FileService struct {
	auth    *AuthService
	indexer FileIndexer
}

func NewFileService(auth *AuthService) *FileService {
	return &FileService{auth: auth}
}

// SetIndexer attaches an optional Tier 1 indexer for browse/delete/rename events.
func (s *FileService) SetIndexer(indexer FileIndexer) {
	s.indexer = indexer
}

// ListObjects lists one bounded page of synthetic folders and objects under prefix.
func (s *FileService) ListObjects(bucket, prefix, cursor string, limit int) (b2client.ListResult, error) {
	bucket = strings.TrimSpace(bucket)
	if bucket == "" {
		return b2client.ListResult{}, errors.New("bucket name is required")
	}
	if limit <= 0 {
		limit = DefaultListLimit
	} else if limit > MaxListLimit {
		limit = MaxListLimit
	}

	ctx := context.Background()
	acct, client, err := s.auth.ActiveSession(ctx)
	if err != nil {
		return b2client.ListResult{}, err
	}
	b, err := client.Bucket(ctx, bucket)
	if err != nil {
		return b2client.ListResult{}, err
	}
	res, err := b.ListObjects(ctx, prefix, cursor, limit)
	if err == nil && s.indexer != nil && len(res.Items) > 0 {
		s.indexer.IndexListedItems(ctx, acct.ID, bucket, res.Items)
	}
	return res, err
}

// ListVersions returns all versions (including hide markers) for an exact object key, newest first.
func (s *FileService) ListVersions(bucket, key string) ([]b2client.ObjectVersion, error) {
	bucket = strings.TrimSpace(bucket)
	key = strings.TrimSpace(key)
	if bucket == "" {
		return nil, errors.New("bucket name is required")
	}
	if key == "" {
		return nil, errors.New("object key is required")
	}

	ctx := context.Background()
	_, client, err := s.auth.ActiveSession(ctx)
	if err != nil {
		return nil, err
	}
	b, err := client.Bucket(ctx, bucket)
	if err != nil {
		return nil, err
	}
	return b.ListVersions(ctx, key)
}

// RestoreVersion promotes a historical version (fileID) to become the latest version of key
// using server-side B2 copy (zero egress; files must be < 5 GB).
func (s *FileService) RestoreVersion(bucket, key, fileID string) (b2client.ObjectItem, error) {
	bucket = strings.TrimSpace(bucket)
	key = strings.TrimSpace(key)
	fileID = strings.TrimSpace(fileID)
	if bucket == "" {
		return b2client.ObjectItem{}, errors.New("bucket name is required")
	}
	if key == "" {
		return b2client.ObjectItem{}, errors.New("object key is required")
	}
	if fileID == "" {
		return b2client.ObjectItem{}, errors.New("fileID is required to restore a version")
	}

	ctx := context.Background()
	acct, client, err := s.auth.ActiveSession(ctx)
	if err != nil {
		return b2client.ObjectItem{}, err
	}
	b, err := client.Bucket(ctx, bucket)
	if err != nil {
		return b2client.ObjectItem{}, err
	}
	item, err := b.CopyObject(ctx, fileID, key)
	if err != nil {
		return b2client.ObjectItem{}, err
	}
	if s.indexer != nil {
		s.indexer.IndexListedItems(ctx, acct.ID, bucket, []b2client.ObjectItem{item})
	}
	return item, nil
}

// DownloadVersion streams a specific object version (fileID) to destPath via an atomic temp file.
func (s *FileService) DownloadVersion(bucket, fileID, destPath string) error {
	bucket = strings.TrimSpace(bucket)
	fileID = strings.TrimSpace(fileID)
	destPath = strings.TrimSpace(destPath)
	if bucket == "" {
		return errors.New("bucket name is required")
	}
	if fileID == "" {
		return errors.New("fileID is required")
	}
	if destPath == "" {
		return errors.New("destination path is required")
	}

	ctx := context.Background()
	_, client, err := s.auth.ActiveSession(ctx)
	if err != nil {
		return err
	}
	b, err := client.Bucket(ctx, bucket)
	if err != nil {
		return err
	}
	reader, err := b.NewReaderByID(ctx, fileID)
	if err != nil {
		return err
	}
	defer reader.Close()

	dir := filepath.Dir(destPath)
	tmp, err := os.CreateTemp(dir, ".b2desktop-ver-*")
	if err != nil {
		return fmt.Errorf("create temp file: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
	}

	if _, err := io.Copy(tmp, reader); err != nil {
		cleanup()
		return fmt.Errorf("download version: %w", err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("close downloaded file: %w", err)
	}
	if err := os.Rename(tmpPath, destPath); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("save downloaded file: %w", err)
	}
	return nil
}

// RenameObject performs a non-atomic server-side rename (Copy + Delete of sourceFileID).
// Rejects overwriting an existing active object at newKey. Files must be < 5 GB.
func (s *FileService) RenameObject(bucket, oldKey, sourceFileID, newKey string) (b2client.ObjectItem, error) {
	bucket = strings.TrimSpace(bucket)
	oldKey = strings.TrimSpace(oldKey)
	sourceFileID = strings.TrimSpace(sourceFileID)
	newKey = strings.TrimSpace(newKey)
	if bucket == "" {
		return b2client.ObjectItem{}, errors.New("bucket name is required")
	}
	if oldKey == "" || newKey == "" {
		return b2client.ObjectItem{}, errors.New("source and destination keys are required")
	}
	if sourceFileID == "" {
		return b2client.ObjectItem{}, errors.New("source fileID is required")
	}
	if oldKey == newKey {
		return b2client.ObjectItem{}, errors.New("new name must differ from current name")
	}
	if strings.HasPrefix(newKey, "/") || strings.HasSuffix(newKey, "/") {
		return b2client.ObjectItem{}, errors.New("destination key must not start or end with '/'")
	}

	ctx := context.Background()
	acct, client, err := s.auth.ActiveSession(ctx)
	if err != nil {
		return b2client.ObjectItem{}, err
	}
	b, err := client.Bucket(ctx, bucket)
	if err != nil {
		return b2client.ObjectItem{}, err
	}

	existing, err := b.ListVersions(ctx, newKey)
	if err != nil {
		return b2client.ObjectItem{}, fmt.Errorf("check destination %q: %w", newKey, err)
	}
	if len(existing) > 0 && existing[0].Action == "upload" {
		return b2client.ObjectItem{}, fmt.Errorf("destination %q already exists", newKey)
	}

	copied, err := b.CopyObject(ctx, sourceFileID, newKey)
	if err != nil {
		return b2client.ObjectItem{}, fmt.Errorf("copy to %q failed (original untouched): %w", newKey, err)
	}

	if delErr := b.DeleteObject(ctx, oldKey, sourceFileID); delErr != nil {
		if s.indexer != nil {
			s.indexer.IndexListedItems(ctx, acct.ID, bucket, []b2client.ObjectItem{copied})
		}
		return copied, fmt.Errorf("copied to %q (fileID %s), but deleting original %q failed: %w", newKey, copied.FileID, oldKey, delErr)
	}

	if s.indexer != nil {
		s.indexer.RemoveIndexedFile(ctx, acct.ID, bucket, oldKey)
		s.indexer.IndexListedItems(ctx, acct.ID, bucket, []b2client.ObjectItem{copied})
	}
	return copied, nil
}

// DeleteObject deletes the specific listed object version (fileID) in bucket.
func (s *FileService) DeleteObject(bucket, key, fileID string) error {
	bucket = strings.TrimSpace(bucket)
	key = strings.TrimSpace(key)
	fileID = strings.TrimSpace(fileID)
	if bucket == "" {
		return errors.New("bucket name is required")
	}
	if key == "" {
		return errors.New("object key is required")
	}
	if fileID == "" {
		return errors.New("fileID is required for version-targeted delete")
	}

	ctx := context.Background()
	acct, client, err := s.auth.ActiveSession(ctx)
	if err != nil {
		return err
	}
	b, err := client.Bucket(ctx, bucket)
	if err != nil {
		return err
	}
	if err := b.DeleteObject(ctx, key, fileID); err != nil {
		return err
	}
	if s.indexer != nil {
		remaining, listErr := b.ListVersions(ctx, key)
		if listErr != nil || len(remaining) == 0 || remaining[0].Action != "upload" {
			s.indexer.RemoveIndexedFile(ctx, acct.ID, bucket, key)
		} else {
			latest := remaining[0]
			s.indexer.IndexListedItems(ctx, acct.ID, bucket, []b2client.ObjectItem{{
				Name:            latest.Name,
				FileID:          latest.FileID,
				ContentType:     latest.ContentType,
				Size:            latest.Size,
				UploadTimestamp: latest.UploadTimestamp,
			}})
		}
	}
	return nil
}
