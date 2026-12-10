package b2svc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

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
// using server-side B2 copy (automatically switches to B2 Compose for files >= 5 GB).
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
	versions, err := b.ListVersions(ctx, key)
	if err != nil {
		return b2client.ObjectItem{}, err
	}
	src, found := findVersion(versions, fileID)
	if !found {
		return b2client.ObjectItem{}, fmt.Errorf("version %s not found for %q", fileID, key)
	}
	if src.Action != "upload" {
		return b2client.ObjectItem{}, fmt.Errorf("cannot restore %s version %s", src.Action, fileID)
	}
	item, err := b.CopyObject(ctx, src, key)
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
// Supports files >= 5 GB via B2 Compose. Rejects overwriting an existing active object at newKey.
// When deleteOldVersions is true, older versions of oldKey are also deleted after the copy succeeds.
func (s *FileService) RenameObject(bucket, oldKey, sourceFileID, newKey string, deleteOldVersions bool) (b2client.ObjectItem, error) {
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

	oldVersions, err := b.ListVersions(ctx, oldKey)
	if err != nil {
		return b2client.ObjectItem{}, fmt.Errorf("list source versions %q: %w", oldKey, err)
	}
	src, found := findVersion(oldVersions, sourceFileID)
	if !found {
		return b2client.ObjectItem{}, fmt.Errorf("source version %s not found for %q", sourceFileID, oldKey)
	}
	if src.Action != "upload" {
		return b2client.ObjectItem{}, fmt.Errorf("cannot rename %s version %s", src.Action, sourceFileID)
	}

	copied, err := b.CopyObject(ctx, src, newKey)
	if err != nil {
		return b2client.ObjectItem{}, fmt.Errorf("copy to %q failed (original untouched): %w", newKey, err)
	}

	if delErr := deleteWithRetry(ctx, b, oldKey, sourceFileID); delErr != nil {
		if s.indexer != nil {
			s.indexer.IndexListedItems(ctx, acct.ID, bucket, []b2client.ObjectItem{copied})
		}
		return copied, fmt.Errorf("copied to %q (fileID %s), but deleting original %q failed: %w", newKey, copied.FileID, oldKey, delErr)
	}

	var failedIDs []string
	var deleteErrs []error
	if deleteOldVersions {
		for _, v := range oldVersions {
			if v.FileID == sourceFileID {
				continue
			}
			if err := deleteWithRetry(ctx, b, oldKey, v.FileID); err != nil {
				failedIDs = append(failedIDs, v.FileID)
				deleteErrs = append(deleteErrs, err)
			}
		}
	}

	if s.indexer != nil {
		s.indexer.IndexListedItems(ctx, acct.ID, bucket, []b2client.ObjectItem{copied})
		remaining, listErr := b.ListVersions(ctx, oldKey)
		if listErr != nil || len(remaining) == 0 || remaining[0].Action != "upload" {
			s.indexer.RemoveIndexedFile(ctx, acct.ID, bucket, oldKey)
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
	if len(failedIDs) > 0 {
		return copied, fmt.Errorf("renamed to %q, but failed deleting %d older version(s) [%s] of %q: %w",
			newKey, len(failedIDs), strings.Join(failedIDs, ", "), oldKey, errors.Join(deleteErrs...))
	}
	return copied, nil
}

func findVersion(versions []b2client.ObjectVersion, fileID string) (b2client.ObjectVersion, bool) {
	for _, v := range versions {
		if v.FileID == fileID {
			return v, true
		}
	}
	return b2client.ObjectVersion{}, false
}

// deleteWithRetry retries transient B2 delete failures up to 2 times with short backoff.
func deleteWithRetry(ctx context.Context, b b2client.Bucket, key, fileID string) error {
	var err error
	for attempt := 0; attempt < 3; attempt++ {
		err = b.DeleteObject(ctx, key, fileID)
		if err == nil || b2client.IsPermissionDenied(err) || ctx.Err() != nil {
			return err
		}
		if attempt < 2 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Duration(attempt+1) * 150 * time.Millisecond):
			}
		}
	}
	return err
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

// GetDownloadURL generates a signed (presigned) or public B2 download URL for key.
// Pass validSeconds=0 for an unsigned public URL (allPublic buckets only), or 1..604800 (7 days) for a signed URL.
func (s *FileService) GetDownloadURL(bucket, key string, validSeconds int64, asAttachment bool) (b2client.DownloadURLResult, error) {
	bucket = strings.TrimSpace(bucket)
	key = strings.TrimSpace(key)
	if bucket == "" {
		return b2client.DownloadURLResult{}, errors.New("bucket name is required")
	}
	if key == "" {
		return b2client.DownloadURLResult{}, errors.New("object key is required")
	}

	ctx := context.Background()
	_, client, err := s.auth.ActiveSession(ctx)
	if err != nil {
		return b2client.DownloadURLResult{}, err
	}
	b, err := client.Bucket(ctx, bucket)
	if err != nil {
		return b2client.DownloadURLResult{}, err
	}
	return b.GetDownloadURL(ctx, key, validSeconds, asAttachment)
}

// ListUnfinishedUploads lists in-progress or orphaned large-file uploads in bucket under optional prefix.
func (s *FileService) ListUnfinishedUploads(bucket, prefix string) ([]b2client.UnfinishedUpload, error) {
	bucket = strings.TrimSpace(bucket)
	if bucket == "" {
		return nil, errors.New("bucket name is required")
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
	return b.ListUnfinished(ctx, prefix)
}

// CancelUnfinishedUpload cancels an unfinished large-file upload (b2_cancel_large_file) to stop storage billing.
func (s *FileService) CancelUnfinishedUpload(bucket, key, fileID string) error {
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
		return errors.New("fileID is required to cancel an unfinished upload")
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
	return b.CancelUnfinished(ctx, key, fileID)
}
