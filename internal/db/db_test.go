package db

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/google/uuid"
)

const envTestDatabaseURL = "B2DESKTOP_TEST_DATABASE_URL"

func openTestStore(t *testing.T) *Store {
	t.Helper()
	dsn := os.Getenv(envTestDatabaseURL)
	if dsn == "" {
		t.Skipf("skipping integration test: %s is unset", envTestDatabaseURL)
	}
	s := NewStore(nil)
	ctx := context.Background()
	if err := s.Connect(ctx, dsn); err != nil {
		t.Fatalf("Connect failed: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestStore_DisconnectedReturnsErrNotConnected(t *testing.T) {
	s := NewStore(nil)
	ctx := context.Background()

	if _, err := s.Accounts().List(ctx); !errors.Is(err, ErrNotConnected) {
		t.Fatalf("Accounts().List err = %v, want ErrNotConnected", err)
	}
	if _, err := s.Transfers().ListByAccount(ctx, uuid.New(), 10); !errors.Is(err, ErrNotConnected) {
		t.Fatalf("Transfers().ListByAccount err = %v, want ErrNotConnected", err)
	}
	if st := s.Status(); st.Connected || st.Status != "disconnected" {
		t.Fatalf("Status() = %+v, want disconnected", st)
	}
}

func TestMigrate_Idempotent(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()

	// Connect already ran Migrate once; calling it again must be a no-op.
	if err := s.Migrate(ctx); err != nil {
		t.Fatalf("second Migrate returned error: %v", err)
	}
}

func TestAccountRepo_CRUDAndRestrictedConstraint(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	accounts := s.Accounts()

	// Restricted account without default_bucket must violate CHECK constraint.
	_, err := accounts.Insert(ctx, Account{
		Label:        "bad-restricted-" + uuid.NewString(),
		KeyIDHint:    "abcd",
		IsRestricted: true,
	})
	if err == nil {
		t.Fatal("expected CHECK constraint error for restricted account without default_bucket")
	}

	// Valid standard account CRUD.
	created, err := accounts.Insert(ctx, Account{
		Label:     "std-" + uuid.NewString(),
		KeyIDHint: "1234",
	})
	if err != nil {
		t.Fatalf("Insert failed: %v", err)
	}
	t.Cleanup(func() { _ = accounts.Delete(ctx, created.ID) })

	got, err := accounts.Get(ctx, created.ID)
	if err != nil {
		t.Fatalf("Get failed: %v", err)
	}
	if got.Label != created.Label || got.KeyIDHint != "1234" {
		t.Fatalf("Get returned %+v, want label=%q hint=1234", got, created.Label)
	}

	got.DefaultBucket = "my-bucket"
	got.IsRestricted = true
	got.KeyIDHint = "5678"
	updated, err := accounts.Update(ctx, got)
	if err != nil {
		t.Fatalf("Update failed: %v", err)
	}
	if !updated.IsRestricted || updated.DefaultBucket != "my-bucket" || updated.KeyIDHint != "5678" {
		t.Fatalf("Update returned unexpected account: %+v", updated)
	}

	list, err := accounts.List(ctx)
	if err != nil {
		t.Fatalf("List failed: %v", err)
	}
	found := false
	for _, a := range list {
		if a.ID == created.ID {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("created account %s not found in List", created.ID)
	}

	if err := accounts.Delete(ctx, created.ID); err != nil {
		t.Fatalf("Delete failed: %v", err)
	}
	if _, err := accounts.Get(ctx, created.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get after Delete err = %v, want ErrNotFound", err)
	}
}

func TestTransferRepo_CascadeAndMarkStaleFailed(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	accounts := s.Accounts()
	transfers := s.Transfers()

	acct, err := accounts.Insert(ctx, Account{
		Label:     "xfer-acct-" + uuid.NewString(),
		KeyIDHint: "9999",
	})
	if err != nil {
		t.Fatalf("Insert account failed: %v", err)
	}
	t.Cleanup(func() { _ = accounts.Delete(ctx, acct.ID) })

	insertWithStatus := func(status string) Transfer {
		t.Helper()
		tr, err := transfers.Insert(ctx, Transfer{
			AccountID:  acct.ID,
			Direction:  "upload",
			BucketName: "bucket-a",
			ObjectKey:  "file-" + status,
			LocalPath:  "/tmp/file-" + status,
			SizeBytes:  1024,
			Status:     status,
		})
		if err != nil {
			t.Fatalf("Insert transfer (%s) failed: %v", status, err)
		}
		return tr
	}

	pendingTr := insertWithStatus("pending")
	activeTr := insertWithStatus("active")
	completedTr := insertWithStatus("completed")
	canceledTr := insertWithStatus("canceled")

	// MarkStaleFailed must update pending and active, leaving completed and canceled untouched.
	affected, err := transfers.MarkStaleFailed(ctx, "interrupted by application shutdown")
	if err != nil {
		t.Fatalf("MarkStaleFailed failed: %v", err)
	}
	if affected < 2 {
		t.Fatalf("MarkStaleFailed affected = %d, want >= 2", affected)
	}

	rows, err := transfers.ListByAccount(ctx, acct.ID, 20)
	if err != nil {
		t.Fatalf("ListByAccount failed: %v", err)
	}
	byID := make(map[uuid.UUID]Transfer, len(rows))
	for _, r := range rows {
		byID[r.ID] = r
	}

	for _, id := range []uuid.UUID{pendingTr.ID, activeTr.ID} {
		if byID[id].Status != "failed" || byID[id].FinishedAt == nil {
			t.Fatalf("stale transfer %s = %+v, want status=failed with finished_at", id, byID[id])
		}
	}
	if byID[completedTr.ID].Status != "completed" {
		t.Fatalf("completed transfer mutated to %q", byID[completedTr.ID].Status)
	}
	if byID[canceledTr.ID].Status != "canceled" {
		t.Fatalf("canceled transfer mutated to %q", byID[canceledTr.ID].Status)
	}

	// Deleting the account must cascade-delete all transfers.
	if err := accounts.Delete(ctx, acct.ID); err != nil {
		t.Fatalf("Delete account failed: %v", err)
	}
	remaining, err := transfers.ListByAccount(ctx, acct.ID, 20)
	if err != nil {
		t.Fatalf("ListByAccount after cascade failed: %v", err)
	}
	if len(remaining) != 0 {
		t.Fatalf("expected 0 transfers after ON DELETE CASCADE, got %d", len(remaining))
	}
}
