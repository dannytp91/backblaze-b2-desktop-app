package creds

import (
	"encoding/json"
	"errors"
	"fmt"
	"sync"

	"github.com/google/uuid"
	"github.com/zalando/go-keyring"
)

const ServiceName = "com.b2desktop.app"

// ErrCredentialMissing indicates no Keychain entry exists for the requested account.
var ErrCredentialMissing = errors.New("credentials missing from keychain")

// Credentials holds the B2 application key pair stored exclusively in the OS keychain.
type Credentials struct {
	KeyID  string `json:"key_id"`
	AppKey string `json:"app_key"`
}

// Store persists B2 credentials keyed by account UUID.
type Store interface {
	Set(accountID uuid.UUID, creds Credentials) error
	Get(accountID uuid.UUID) (Credentials, error)
	Delete(accountID uuid.UUID) error
}

func accountKey(id uuid.UUID) string {
	return "account:" + id.String()
}

// KeyringStore stores B2 credentials in the OS keychain via zalando/go-keyring.
type KeyringStore struct {
	service string
}

// NewKeyringStore returns a KeyringStore bound to ServiceName.
func NewKeyringStore() *KeyringStore {
	return &KeyringStore{service: ServiceName}
}

func (k *KeyringStore) Set(accountID uuid.UUID, creds Credentials) error {
	payload, err := json.Marshal(creds)
	if err != nil {
		return fmt.Errorf("marshal credentials: %w", err)
	}
	if err := keyring.Set(k.service, accountKey(accountID), string(payload)); err != nil {
		return fmt.Errorf("keychain set: %w", err)
	}
	return nil
}

func (k *KeyringStore) Get(accountID uuid.UUID) (Credentials, error) {
	raw, err := keyring.Get(k.service, accountKey(accountID))
	if errors.Is(err, keyring.ErrNotFound) {
		return Credentials{}, ErrCredentialMissing
	}
	if err != nil {
		return Credentials{}, fmt.Errorf("keychain get: %w", err)
	}
	var c Credentials
	if err := json.Unmarshal([]byte(raw), &c); err != nil {
		return Credentials{}, fmt.Errorf("unmarshal credentials: %w", err)
	}
	return c, nil
}

func (k *KeyringStore) Delete(accountID uuid.UUID) error {
	err := keyring.Delete(k.service, accountKey(accountID))
	if errors.Is(err, keyring.ErrNotFound) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("keychain delete: %w", err)
	}
	return nil
}

// MemoryStore is an in-memory Store implementation for unit tests.
type MemoryStore struct {
	mu      sync.RWMutex
	entries map[string][]byte
}

// NewMemoryStore creates an empty MemoryStore.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{
		entries: make(map[string][]byte),
	}
}

func (m *MemoryStore) Set(accountID uuid.UUID, creds Credentials) error {
	payload, err := json.Marshal(creds)
	if err != nil {
		return fmt.Errorf("marshal credentials: %w", err)
	}
	m.mu.Lock()
	m.entries[accountKey(accountID)] = payload
	m.mu.Unlock()
	return nil
}

func (m *MemoryStore) Get(accountID uuid.UUID) (Credentials, error) {
	m.mu.RLock()
	raw, ok := m.entries[accountKey(accountID)]
	m.mu.RUnlock()
	if !ok {
		return Credentials{}, ErrCredentialMissing
	}
	var c Credentials
	if err := json.Unmarshal(raw, &c); err != nil {
		return Credentials{}, fmt.Errorf("unmarshal credentials: %w", err)
	}
	return c, nil
}

func (m *MemoryStore) Delete(accountID uuid.UUID) error {
	m.mu.Lock()
	delete(m.entries, accountKey(accountID))
	m.mu.Unlock()
	return nil
}
