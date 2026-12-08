package b2svc

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"b2desktop/internal/b2client"
)

// BucketService exposes Backblaze B2 bucket administration operations to the frontend.
type BucketService struct {
	auth *AuthService
}

func NewBucketService(auth *AuthService) *BucketService {
	return &BucketService{auth: auth}
}

// ListBuckets returns buckets for the active account, falling back to default_bucket
// when a restricted key lacks listBuckets permission.
func (s *BucketService) ListBuckets() ([]b2client.BucketInfo, error) {
	ctx := context.Background()
	acct, client, err := s.auth.ActiveSession(ctx)
	if err != nil {
		return nil, err
	}

	buckets, err := client.ListBuckets(ctx)
	if err == nil {
		return buckets, nil
	}

	if acct.IsRestricted && acct.DefaultBucket != "" && b2client.IsPermissionDenied(err) {
		b, bErr := client.Bucket(ctx, acct.DefaultBucket)
		if bErr != nil {
			return nil, bErr
		}
		info, infoErr := b.Info(ctx)
		if infoErr != nil {
			return nil, infoErr
		}
		return []b2client.BucketInfo{info}, nil
	}

	return nil, err
}

// CreateBucket creates a new B2 bucket with type "allPublic" or "allPrivate".
func (s *BucketService) CreateBucket(name, bucketType string) (b2client.BucketInfo, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return b2client.BucketInfo{}, errors.New("bucket name is required")
	}
	if err := validateBucketType(bucketType); err != nil {
		return b2client.BucketInfo{}, err
	}

	ctx := context.Background()
	_, client, err := s.auth.ActiveSession(ctx)
	if err != nil {
		return b2client.BucketInfo{}, err
	}
	return client.CreateBucket(ctx, name, bucketType)
}

// DeleteBucket deletes an empty B2 bucket by name.
func (s *BucketService) DeleteBucket(name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return errors.New("bucket name is required")
	}
	ctx := context.Background()
	_, client, err := s.auth.ActiveSession(ctx)
	if err != nil {
		return err
	}
	b, err := client.Bucket(ctx, name)
	if err != nil {
		return err
	}
	return b.Delete(ctx)
}

// UpdateBucketType changes a bucket's visibility ("allPublic" or "allPrivate").
func (s *BucketService) UpdateBucketType(name, bucketType string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return errors.New("bucket name is required")
	}
	if err := validateBucketType(bucketType); err != nil {
		return err
	}
	ctx := context.Background()
	_, client, err := s.auth.ActiveSession(ctx)
	if err != nil {
		return err
	}
	b, err := client.Bucket(ctx, name)
	if err != nil {
		return err
	}
	return b.UpdateType(ctx, bucketType)
}

func validateBucketType(bucketType string) error {
	if bucketType != "allPublic" && bucketType != "allPrivate" {
		return fmt.Errorf("invalid bucket type %q: must be allPublic or allPrivate", bucketType)
	}
	return nil
}
