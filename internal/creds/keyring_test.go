package creds

import (
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/zalando/go-keyring"
)

func testStoreContract(t *testing.T, s Store) {
	t.Helper()
	id := uuid.New()

	// Missing entry maps to ErrCredentialMissing.
	if _, err := s.Get(id); !errors.Is(err, ErrCredentialMissing) {
		t.Fatalf("Get(missing) err = %v, want ErrCredentialMissing", err)
	}

	// JSON round-trip preserves key_id and app_key.
	want := Credentials{
		KeyID:  "005abc1234567890000000001",
		AppKey: "K005secretAppKeyValue+=/",
	}
	if err := s.Set(id, want); err != nil {
		t.Fatalf("Set failed: %v", err)
	}

	got, err := s.Get(id)
	if err != nil {
		t.Fatalf("Get failed: %v", err)
	}
	if got != want {
		t.Fatalf("Get = %+v, want %+v", got, want)
	}

	// Delete removes entry and is idempotent.
	if err := s.Delete(id); err != nil {
		t.Fatalf("Delete failed: %v", err)
	}
	if err := s.Delete(id); err != nil {
		t.Fatalf("second Delete failed: %v", err)
	}
	if _, err := s.Get(id); !errors.Is(err, ErrCredentialMissing) {
		t.Fatalf("Get(after delete) err = %v, want ErrCredentialMissing", err)
	}
}

func TestMemoryStore(t *testing.T) {
	testStoreContract(t, NewMemoryStore())
}

func TestKeyringStore_WithMockBackend(t *testing.T) {
	keyring.MockInit()
	testStoreContract(t, NewKeyringStore())
}
