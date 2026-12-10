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

// GetBucketRules returns the lifecycle and CORS rules configured on bucket name.
func (s *BucketService) GetBucketRules(name string) (b2client.BucketRules, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return b2client.BucketRules{}, errors.New("bucket name is required")
	}
	ctx := context.Background()
	_, client, err := s.auth.ActiveSession(ctx)
	if err != nil {
		return b2client.BucketRules{}, err
	}
	b, err := client.Bucket(ctx, name)
	if err != nil {
		return b2client.BucketRules{}, err
	}
	return b.GetRules(ctx)
}

// UpdateLifecycleRules validates and replaces the lifecycle rules on bucket name.
func (s *BucketService) UpdateLifecycleRules(name string, rules []b2client.LifecycleRule) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return errors.New("bucket name is required")
	}
	seenPrefixes := make(map[string]bool, len(rules))
	cleaned := make([]b2client.LifecycleRule, 0, len(rules))
	for i, r := range rules {
		r.Prefix = strings.TrimSpace(r.Prefix)
		if r.DaysNewUntilHidden < 0 || r.DaysHiddenUntilDeleted < 0 || r.DaysUnfinishedUntilCanceled < 0 {
			return fmt.Errorf("lifecycle rule %d: day counts must be >= 0", i+1)
		}
		if r.DaysNewUntilHidden == 0 && r.DaysHiddenUntilDeleted == 0 && r.DaysUnfinishedUntilCanceled == 0 {
			return fmt.Errorf("lifecycle rule %d: at least one day threshold must be > 0", i+1)
		}
		if seenPrefixes[r.Prefix] {
			return fmt.Errorf("duplicate lifecycle rule prefix %q", r.Prefix)
		}
		seenPrefixes[r.Prefix] = true
		cleaned = append(cleaned, r)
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
	return b.UpdateLifecycleRules(ctx, cleaned)
}

// UpdateCORSRules validates and replaces the CORS rules on bucket name.
func (s *BucketService) UpdateCORSRules(name string, rules []b2client.CORSRule) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return errors.New("bucket name is required")
	}
	cleaned := make([]b2client.CORSRule, 0, len(rules))
	for i, r := range rules {
		r.Name = strings.TrimSpace(r.Name)
		if r.Name == "" {
			return fmt.Errorf("CORS rule %d: name is required", i+1)
		}
		r.AllowedOrigins = compactStrings(r.AllowedOrigins)
		r.AllowedOperations = compactStrings(r.AllowedOperations)
		r.AllowedHeaders = compactStrings(r.AllowedHeaders)
		r.ExposeHeaders = compactStrings(r.ExposeHeaders)
		if len(r.AllowedOrigins) == 0 {
			return fmt.Errorf("CORS rule %q: at least one allowed origin is required", r.Name)
		}
		if len(r.AllowedOperations) == 0 {
			return fmt.Errorf("CORS rule %q: at least one allowed operation is required", r.Name)
		}
		if r.MaxAgeSeconds < 0 {
			return fmt.Errorf("CORS rule %q: maxAgeSeconds must be >= 0", r.Name)
		}
		cleaned = append(cleaned, r)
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
	return b.UpdateCORSRules(ctx, cleaned)
}

func compactStrings(in []string) []string {
	out := make([]string, 0, len(in))
	for _, s := range in {
		if trimmed := strings.TrimSpace(s); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func validateBucketType(bucketType string) error {
	if bucketType != "allPublic" && bucketType != "allPrivate" {
		return fmt.Errorf("invalid bucket type %q: must be allPublic or allPrivate", bucketType)
	}
	return nil
}
