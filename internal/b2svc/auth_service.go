package b2svc

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"b2desktop/internal/b2client"
	"b2desktop/internal/creds"
	"b2desktop/internal/db"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
)

const pgUniqueViolationCode = "23505"

// AccountRepository is the persistence subset AuthService needs (satisfied by *db.AccountRepo).
type AccountRepository interface {
	List(ctx context.Context) ([]db.Account, error)
	Get(ctx context.Context, id uuid.UUID) (db.Account, error)
	Insert(ctx context.Context, a db.Account) (db.Account, error)
	Update(ctx context.Context, a db.Account) (db.Account, error)
	Delete(ctx context.Context, id uuid.UUID) error
}

// ClientProvider returns an authenticated B2 client for an account (injected into TransferService).
type ClientProvider interface {
	ClientForAccount(ctx context.Context, accountID uuid.UUID) (b2client.Client, error)
}

// ActiveTransferChecker reports whether an account has in-flight transfers.
type ActiveTransferChecker interface {
	HasActiveTransfers(accountID uuid.UUID) bool
}

type noopTransferChecker struct{}

func (noopTransferChecker) HasActiveTransfers(uuid.UUID) bool { return false }

// AccountDTO is the non-secret account representation exposed to the frontend.
type AccountDTO struct {
	ID            string `json:"id"`
	Label         string `json:"label"`
	KeyIDHint     string `json:"keyIdHint"`
	DefaultBucket string `json:"defaultBucket"`
	IsRestricted  bool   `json:"isRestricted"`
	IsActive      bool   `json:"isActive"`
}

// AddAccountRequest carries user input for connecting a new B2 account.
type AddAccountRequest struct {
	Label         string `json:"label"`
	KeyID         string `json:"keyId"`
	AppKey        string `json:"appKey"`
	DefaultBucket string `json:"defaultBucket"`
	IsRestricted  bool   `json:"isRestricted"`
}

// AccountSessionResult is returned by SetActiveAccount so the UI can deterministically
// open the CUJ 2 missing-Keychain recovery modal without string-matching errors.
type AccountSessionResult struct {
	Account            AccountDTO `json:"account"`
	CredentialsMissing bool       `json:"credentialsMissing"`
}

// AuthService manages B2 accounts, OS Keychain credentials, and per-account B2 clients.
type AuthService struct {
	accounts        AccountRepository
	creds           creds.Store
	factory         b2client.Factory
	transferChecker ActiveTransferChecker

	mu       sync.RWMutex
	activeID uuid.UUID
	clients  map[uuid.UUID]b2client.Client
}

// NewAuthService creates an AuthService with a no-op ActiveTransferChecker.
func NewAuthService(accounts AccountRepository, credsStore creds.Store, factory b2client.Factory) *AuthService {
	return &AuthService{
		accounts:        accounts,
		creds:           credsStore,
		factory:         factory,
		transferChecker: noopTransferChecker{},
		clients:         make(map[uuid.UUID]b2client.Client),
	}
}

// SetTransferChecker wires TransferService's active-transfer check without circular deps.
func (s *AuthService) SetTransferChecker(checker ActiveTransferChecker) {
	if checker == nil {
		checker = noopTransferChecker{}
	}
	s.mu.Lock()
	s.transferChecker = checker
	s.mu.Unlock()
}

// ListAccounts returns all stored non-secret accounts with active status.
func (s *AuthService) ListAccounts() ([]AccountDTO, error) {
	rows, err := s.accounts.List(context.Background())
	if err != nil {
		return nil, err
	}
	s.mu.RLock()
	active := s.activeID
	s.mu.RUnlock()

	out := make([]AccountDTO, 0, len(rows))
	for _, a := range rows {
		out = append(out, toAccountDTO(a, a.ID == active))
	}
	return out, nil
}

// AddAccount validates credentials against B2, writes Keychain first then PostgreSQL
// (rolling back Keychain on DB failure), and activates the account if none is active.
func (s *AuthService) AddAccount(req AddAccountRequest) (AccountDTO, error) {
	req.Label = strings.TrimSpace(req.Label)
	req.KeyID = strings.TrimSpace(req.KeyID)
	req.AppKey = strings.TrimSpace(req.AppKey)
	req.DefaultBucket = strings.TrimSpace(req.DefaultBucket)

	if req.Label == "" {
		return AccountDTO{}, errors.New("account label is required")
	}
	if req.KeyID == "" || req.AppKey == "" {
		return AccountDTO{}, errors.New("keyID and appKey are required")
	}
	if req.IsRestricted && req.DefaultBucket == "" {
		return AccountDTO{}, errors.New("default bucket is required for restricted keys")
	}

	ctx := context.Background()
	client, err := s.validateCredentials(ctx, req.KeyID, req.AppKey, req.IsRestricted, req.DefaultBucket)
	if err != nil {
		return AccountDTO{}, err
	}

	accountID := uuid.New()
	if err := s.creds.Set(accountID, creds.Credentials{KeyID: req.KeyID, AppKey: req.AppKey}); err != nil {
		return AccountDTO{}, fmt.Errorf("store credentials in keychain: %w", err)
	}

	inserted, err := s.accounts.Insert(ctx, db.Account{
		ID:            accountID,
		Label:         req.Label,
		KeyIDHint:     keyIDHint(req.KeyID),
		DefaultBucket: req.DefaultBucket,
		IsRestricted:  req.IsRestricted,
	})
	if err != nil {
		// Roll back Keychain entry so no orphan secret remains.
		_ = s.creds.Delete(accountID)
		return AccountDTO{}, mapAccountDBError(err)
	}

	s.mu.Lock()
	s.clients[inserted.ID] = client
	if s.activeID == uuid.Nil {
		s.activeID = inserted.ID
	}
	isActive := s.activeID == inserted.ID
	s.mu.Unlock()

	return toAccountDTO(inserted, isActive), nil
}

// SetActiveAccount loads credentials from Keychain and switches the active B2 session.
// If Keychain credentials are missing, returns CredentialsMissing: true without error (CUJ 2).
func (s *AuthService) SetActiveAccount(id string) (AccountSessionResult, error) {
	uid, err := uuid.Parse(id)
	if err != nil {
		return AccountSessionResult{}, fmt.Errorf("invalid account id: %w", err)
	}
	ctx := context.Background()
	acct, err := s.accounts.Get(ctx, uid)
	if err != nil {
		return AccountSessionResult{}, err
	}

	c, err := s.creds.Get(uid)
	if errors.Is(err, creds.ErrCredentialMissing) {
		s.mu.Lock()
		delete(s.clients, uid)
		s.mu.Unlock()
		return AccountSessionResult{
			Account:            toAccountDTO(acct, false),
			CredentialsMissing: true,
		}, nil
	}
	if err != nil {
		return AccountSessionResult{}, err
	}

	s.mu.RLock()
	client := s.clients[uid]
	s.mu.RUnlock()

	if client == nil {
		client, err = s.factory.NewClient(ctx, c.KeyID, c.AppKey)
		if err != nil {
			return AccountSessionResult{}, fmt.Errorf("authenticate with B2: %w", err)
		}
	}

	s.mu.Lock()
	s.clients[uid] = client
	s.activeID = uid
	s.mu.Unlock()

	return AccountSessionResult{
		Account:            toAccountDTO(acct, true),
		CredentialsMissing: false,
	}, nil
}

// ReauthenticateAccount replaces missing or rotated credentials for an existing account.
func (s *AuthService) ReauthenticateAccount(id, keyID, appKey string) error {
	uid, err := uuid.Parse(id)
	if err != nil {
		return fmt.Errorf("invalid account id: %w", err)
	}
	keyID = strings.TrimSpace(keyID)
	appKey = strings.TrimSpace(appKey)
	if keyID == "" || appKey == "" {
		return errors.New("keyID and appKey are required")
	}

	ctx := context.Background()
	acct, err := s.accounts.Get(ctx, uid)
	if err != nil {
		return err
	}

	client, err := s.validateCredentials(ctx, keyID, appKey, acct.IsRestricted, acct.DefaultBucket)
	if err != nil {
		return err
	}

	if err := s.creds.Set(uid, creds.Credentials{KeyID: keyID, AppKey: appKey}); err != nil {
		return fmt.Errorf("store credentials in keychain: %w", err)
	}

	acct.KeyIDHint = keyIDHint(keyID)
	if _, err := s.accounts.Update(ctx, acct); err != nil {
		return err
	}

	s.mu.Lock()
	s.clients[uid] = client
	s.activeID = uid
	s.mu.Unlock()
	return nil
}

// RemoveAccount deletes an account from Keychain and PostgreSQL unless it has active transfers.
func (s *AuthService) RemoveAccount(id string) error {
	uid, err := uuid.Parse(id)
	if err != nil {
		return fmt.Errorf("invalid account id: %w", err)
	}

	s.mu.RLock()
	checker := s.transferChecker
	s.mu.RUnlock()

	if checker.HasActiveTransfers(uid) {
		return errors.New("cannot remove account while transfers are active")
	}

	if err := s.accounts.Delete(context.Background(), uid); err != nil {
		return err
	}
	_ = s.creds.Delete(uid)

	s.mu.Lock()
	delete(s.clients, uid)
	if s.activeID == uid {
		s.activeID = uuid.Nil
	}
	s.mu.Unlock()
	return nil
}

// ClientForAccount returns a cached or newly authenticated B2 client for accountID.
func (s *AuthService) ClientForAccount(ctx context.Context, accountID uuid.UUID) (b2client.Client, error) {
	s.mu.RLock()
	if client, ok := s.clients[accountID]; ok {
		s.mu.RUnlock()
		return client, nil
	}
	s.mu.RUnlock()

	c, err := s.creds.Get(accountID)
	if err != nil {
		return nil, err
	}
	client, err := s.factory.NewClient(ctx, c.KeyID, c.AppKey)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.clients[accountID] = client
	s.mu.Unlock()
	return client, nil
}

// ActiveSession returns the active account record and its authenticated B2 client.
func (s *AuthService) ActiveSession(ctx context.Context) (db.Account, b2client.Client, error) {
	s.mu.RLock()
	activeID := s.activeID
	s.mu.RUnlock()
	if activeID == uuid.Nil {
		return db.Account{}, nil, errors.New("no active B2 account selected")
	}
	acct, err := s.accounts.Get(ctx, activeID)
	if err != nil {
		return db.Account{}, nil, err
	}
	client, err := s.ClientForAccount(ctx, activeID)
	if err != nil {
		return db.Account{}, nil, err
	}
	return acct, client, nil
}

func (s *AuthService) validateCredentials(ctx context.Context, keyID, appKey string, isRestricted bool, defaultBucket string) (b2client.Client, error) {
	client, err := s.factory.NewClient(ctx, keyID, appKey)
	if err != nil {
		return nil, fmt.Errorf("B2 authentication failed: %w", err)
	}
	if isRestricted {
		if _, err := client.Bucket(ctx, defaultBucket); err != nil {
			return nil, fmt.Errorf("restricted key bucket check failed for %q: %w", defaultBucket, err)
		}
		return client, nil
	}
	if _, err := client.ListBuckets(ctx); err != nil {
		return nil, fmt.Errorf("B2 bucket list check failed: %w", err)
	}
	return client, nil
}

func keyIDHint(keyID string) string {
	if len(keyID) <= 4 {
		return keyID
	}
	return keyID[len(keyID)-4:]
}

func mapAccountDBError(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == pgUniqueViolationCode {
		return errors.New("an account with that label already exists")
	}
	return err
}

func toAccountDTO(a db.Account, active bool) AccountDTO {
	return AccountDTO{
		ID:            a.ID.String(),
		Label:         a.Label,
		KeyIDHint:     a.KeyIDHint,
		DefaultBucket: a.DefaultBucket,
		IsRestricted:  a.IsRestricted,
		IsActive:      active,
	}
}
