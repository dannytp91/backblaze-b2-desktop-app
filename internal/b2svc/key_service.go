package b2svc

import (
	"context"
	"errors"
	"strings"

	"b2desktop/internal/b2client"
)

// KeyListResult holds one page of Backblaze B2 application keys.
type KeyListResult struct {
	Keys       []b2client.AppKeyInfo `json:"keys"`
	NextCursor string                `json:"nextCursor"`
}

// KeyService exposes Backblaze B2 application key CRUD to the frontend.
type KeyService struct {
	auth *AuthService
}

func NewKeyService(auth *AuthService) *KeyService {
	return &KeyService{auth: auth}
}

// ListKeys lists application keys for the active account.
func (s *KeyService) ListKeys(cursor string, limit int) (KeyListResult, error) {
	if limit <= 0 {
		limit = 100
	} else if limit > 1000 {
		limit = 1000
	}
	ctx := context.Background()
	_, client, err := s.auth.ActiveSession(ctx)
	if err != nil {
		return KeyListResult{}, err
	}
	keys, next, err := client.ListKeys(ctx, limit, strings.TrimSpace(cursor))
	if err != nil {
		return KeyListResult{}, err
	}
	return KeyListResult{Keys: keys, NextCursor: next}, nil
}

// CreateKey creates a new B2 application key. The returned Secret is only available once.
func (s *KeyService) CreateKey(opts b2client.CreateKeyOptions) (b2client.AppKeyInfo, error) {
	opts.Name = strings.TrimSpace(opts.Name)
	opts.Prefix = strings.TrimSpace(opts.Prefix)
	opts.Capabilities = compactStrings(opts.Capabilities)
	opts.BucketIDs = compactStrings(opts.BucketIDs)

	if opts.Name == "" {
		return b2client.AppKeyInfo{}, errors.New("key name is required")
	}
	if len(opts.Capabilities) == 0 {
		return b2client.AppKeyInfo{}, errors.New("at least one capability is required")
	}
	if opts.ValidSeconds < 0 {
		return b2client.AppKeyInfo{}, errors.New("validSeconds must be >= 0")
	}
	if opts.Prefix != "" && len(opts.BucketIDs) == 0 {
		return b2client.AppKeyInfo{}, errors.New("prefix restriction requires scoping the key to at least one bucket")
	}

	ctx := context.Background()
	_, client, err := s.auth.ActiveSession(ctx)
	if err != nil {
		return b2client.AppKeyInfo{}, err
	}
	return client.CreateKey(ctx, opts)
}

// DeleteKey permanently deletes a B2 application key by ID.
func (s *KeyService) DeleteKey(keyID string) error {
	keyID = strings.TrimSpace(keyID)
	if keyID == "" {
		return errors.New("key ID is required")
	}
	ctx := context.Background()
	_, client, err := s.auth.ActiveSession(ctx)
	if err != nil {
		return err
	}
	return client.DeleteKey(ctx, keyID)
}
