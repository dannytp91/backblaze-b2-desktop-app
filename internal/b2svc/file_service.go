package b2svc

import (
	"context"
	"errors"
	"strings"

	"b2desktop/internal/b2client"
)

const (
	DefaultListLimit = 200
	MaxListLimit     = 1000
)

// FileService exposes paginated prefix browsing (and Phase 3 object deletion) to the frontend.
type FileService struct {
	auth *AuthService
}

func NewFileService(auth *AuthService) *FileService {
	return &FileService{auth: auth}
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
	_, client, err := s.auth.ActiveSession(ctx)
	if err != nil {
		return b2client.ListResult{}, err
	}
	b, err := client.Bucket(ctx, bucket)
	if err != nil {
		return b2client.ListResult{}, err
	}
	return b.ListObjects(ctx, prefix, cursor, limit)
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
	_, client, err := s.auth.ActiveSession(ctx)
	if err != nil {
		return err
	}
	b, err := client.Bucket(ctx, bucket)
	if err != nil {
		return err
	}
	return b.DeleteObject(ctx, key, fileID)
}
