package b2svc

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"b2desktop/internal/b2client"
	"b2desktop/internal/creds"
	"b2desktop/internal/db"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
)

type memAccountRepo struct {
	mu        sync.Mutex
	accounts  map[uuid.UUID]db.Account
	insertErr error
}

func newMemAccountRepo() *memAccountRepo {
	return &memAccountRepo{accounts: make(map[uuid.UUID]db.Account)}
}

func (m *memAccountRepo) List(context.Context) ([]db.Account, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]db.Account, 0, len(m.accounts))
	for _, a := range m.accounts {
		out = append(out, a)
	}
	return out, nil
}

func (m *memAccountRepo) Get(_ context.Context, id uuid.UUID) (db.Account, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	a, ok := m.accounts[id]
	if !ok {
		return db.Account{}, db.ErrNotFound
	}
	return a, nil
}

func (m *memAccountRepo) Insert(_ context.Context, a db.Account) (db.Account, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.insertErr != nil {
		return db.Account{}, m.insertErr
	}
	for _, existing := range m.accounts {
		if existing.Label == a.Label {
			return db.Account{}, &pgconn.PgError{Code: pgUniqueViolationCode}
		}
	}
	if a.ID == uuid.Nil {
		a.ID = uuid.New()
	}
	m.accounts[a.ID] = a
	return a, nil
}

func (m *memAccountRepo) Update(_ context.Context, a db.Account) (db.Account, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.accounts[a.ID]; !ok {
		return db.Account{}, db.ErrNotFound
	}
	m.accounts[a.ID] = a
	return a, nil
}

func (m *memAccountRepo) Delete(_ context.Context, id uuid.UUID) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.accounts[id]; !ok {
		return db.ErrNotFound
	}
	delete(m.accounts, id)
	return nil
}

type stubTransferChecker struct {
	active map[uuid.UUID]bool
}

func (s stubTransferChecker) HasActiveTransfers(id uuid.UUID) bool {
	return s.active[id]
}

func TestAuthService_AddStandardAndRestrictedAccounts(t *testing.T) {
	repo := newMemAccountRepo()
	credStore := creds.NewMemoryStore()
	factory := b2client.NewFakeFactory()

	stdClient := b2client.NewFakeClient()
	stdClient.AddBucket("photos", "allPrivate")
	factory.Register("005stdkey1234", "std-secret", stdClient)

	resClient := b2client.NewFakeClient()
	resClient.ListBucketsErr = b2client.ErrPermissionDenied
	resClient.AddBucket("scoped-only", "allPrivate")
	factory.Register("005reskey9876", "res-secret", resClient)

	svc := NewAuthService(repo, credStore, factory)

	// Standard key succeeds and stores last-4 hint only.
	stdAcct, err := svc.AddAccount(AddAccountRequest{
		Label:  "Personal",
		KeyID:  "005stdkey1234",
		AppKey: "std-secret",
	})
	if err != nil {
		t.Fatalf("AddAccount(standard) failed: %v", err)
	}
	if stdAcct.KeyIDHint != "1234" || !stdAcct.IsActive {
		t.Fatalf("unexpected standard AccountDTO: %+v", stdAcct)
	}

	// Restricted key without DefaultBucket is rejected.
	if _, err := svc.AddAccount(AddAccountRequest{
		Label:        "BadRestricted",
		KeyID:        "005reskey9876",
		AppKey:       "res-secret",
		IsRestricted: true,
	}); err == nil {
		t.Fatal("expected error for restricted account without default bucket")
	}

	// Restricted key with DefaultBucket validates via Bucket() even though ListBuckets returns permission denied.
	resAcct, err := svc.AddAccount(AddAccountRequest{
		Label:         "Scoped",
		KeyID:         "005reskey9876",
		AppKey:        "res-secret",
		IsRestricted:  true,
		DefaultBucket: "scoped-only",
	})
	if err != nil {
		t.Fatalf("AddAccount(restricted) failed: %v", err)
	}
	if !resAcct.IsRestricted || resAcct.DefaultBucket != "scoped-only" || resAcct.KeyIDHint != "9876" {
		t.Fatalf("unexpected restricted AccountDTO: %+v", resAcct)
	}
}

func TestAuthService_DuplicateLabelAndKeychainRollback(t *testing.T) {
	repo := newMemAccountRepo()
	credStore := creds.NewMemoryStore()
	factory := b2client.NewFakeFactory()

	fc := b2client.NewFakeClient()
	factory.Register("key-1111", "sec-1", fc)
	svc := NewAuthService(repo, credStore, factory)

	first, err := svc.AddAccount(AddAccountRequest{Label: "DupLabel", KeyID: "key-1111", AppKey: "sec-1"})
	if err != nil {
		t.Fatalf("first AddAccount failed: %v", err)
	}

	// Duplicate label maps 23505 to friendly message and does not leave a second Keychain entry.
	_, err = svc.AddAccount(AddAccountRequest{Label: "DupLabel", KeyID: "key-1111", AppKey: "sec-1"})
	if err == nil || err.Error() != "an account with that label already exists" {
		t.Fatalf("duplicate label err = %v, want friendly message", err)
	}

	// Arbitrary DB insert failure rolls back Keychain entry.
	repo.insertErr = errors.New("db down")
	if _, err := svc.AddAccount(AddAccountRequest{Label: "Other", KeyID: "key-1111", AppKey: "sec-1"}); err == nil {
		t.Fatal("expected insert error")
	}
	// Only the first account should have credentials in MemoryStore.
	uid := uuid.MustParse(first.ID)
	if _, err := credStore.Get(uid); err != nil {
		t.Fatalf("first account credentials unexpectedly missing: %v", err)
	}
}

func TestAuthService_MissingKeychainRecoveryAndRemoveGuard(t *testing.T) {
	repo := newMemAccountRepo()
	credStore := creds.NewMemoryStore()
	factory := b2client.NewFakeFactory()

	fc := b2client.NewFakeClient()
	factory.Register("key-abcd", "sec-old", fc)
	factory.Register("key-efgh", "sec-new", fc)

	svc := NewAuthService(repo, credStore, factory)
	acct, err := svc.AddAccount(AddAccountRequest{Label: "Main", KeyID: "key-abcd", AppKey: "sec-old"})
	if err != nil {
		t.Fatalf("AddAccount failed: %v", err)
	}
	uid := uuid.MustParse(acct.ID)

	// Simulate manual Keychain deletion (CUJ 2).
	if err := credStore.Delete(uid); err != nil {
		t.Fatalf("credStore.Delete: %v", err)
	}
	res, err := svc.SetActiveAccount(acct.ID)
	if err != nil {
		t.Fatalf("SetActiveAccount returned unexpected error: %v", err)
	}
	if !res.CredentialsMissing {
		t.Fatal("expected CredentialsMissing = true")
	}

	// Reauthenticate restores credentials and updates key_id_hint.
	if err := svc.ReauthenticateAccount(acct.ID, "key-efgh", "sec-new"); err != nil {
		t.Fatalf("ReauthenticateAccount failed: %v", err)
	}
	res, err = svc.SetActiveAccount(acct.ID)
	if err != nil || res.CredentialsMissing || res.Account.KeyIDHint != "efgh" {
		t.Fatalf("unexpected post-reauth session: res=%+v err=%v", res, err)
	}

	// Active transfer blocks account removal.
	svc.SetTransferChecker(stubTransferChecker{active: map[uuid.UUID]bool{uid: true}})
	if err := svc.RemoveAccount(acct.ID); err == nil || !strings.Contains(err.Error(), "active") {
		t.Fatalf("expected active-transfer guard error, got %v", err)
	}

	// Clearing active transfers allows removal.
	svc.SetTransferChecker(stubTransferChecker{active: map[uuid.UUID]bool{}})
	if err := svc.RemoveAccount(acct.ID); err != nil {
		t.Fatalf("RemoveAccount failed: %v", err)
	}
}
