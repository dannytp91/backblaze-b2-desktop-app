package b2svc

import (
	"errors"
	"testing"

	"b2desktop/internal/b2client"
	"b2desktop/internal/creds"
)

func TestBucketService_StandardCRUD(t *testing.T) {
	repo := newMemAccountRepo()
	credStore := creds.NewMemoryStore()
	factory := b2client.NewFakeFactory()
	fc := b2client.NewFakeClient()
	fc.AddBucket("existing", "allPrivate")
	factory.Register("key-1234", "sec", fc)

	auth := NewAuthService(repo, credStore, factory)
	if _, err := auth.AddAccount(AddAccountRequest{Label: "Std", KeyID: "key-1234", AppKey: "sec"}); err != nil {
		t.Fatalf("AddAccount: %v", err)
	}
	svc := NewBucketService(auth)

	list, err := svc.ListBuckets()
	if err != nil || len(list) != 1 || list[0].Name != "existing" {
		t.Fatalf("ListBuckets = %+v, err=%v", list, err)
	}

	created, err := svc.CreateBucket("media", "allPublic")
	if err != nil || created.Name != "media" || created.Type != "allPublic" {
		t.Fatalf("CreateBucket = %+v, err=%v", created, err)
	}

	if err := svc.UpdateBucketType("media", "allPrivate"); err != nil {
		t.Fatalf("UpdateBucketType: %v", err)
	}

	if err := svc.DeleteBucket("media"); err != nil {
		t.Fatalf("DeleteBucket: %v", err)
	}
}

func TestBucketService_RestrictedKeyFallback(t *testing.T) {
	repo := newMemAccountRepo()
	credStore := creds.NewMemoryStore()
	factory := b2client.NewFakeFactory()

	fc := b2client.NewFakeClient()
	fc.ListBucketsErr = b2client.ErrPermissionDenied
	fc.AddBucket("scoped-bucket", "allPrivate")
	factory.Register("key-9999", "sec", fc)

	auth := NewAuthService(repo, credStore, factory)
	if _, err := auth.AddAccount(AddAccountRequest{
		Label:         "Restricted",
		KeyID:         "key-9999",
		AppKey:        "sec",
		IsRestricted:  true,
		DefaultBucket: "scoped-bucket",
	}); err != nil {
		t.Fatalf("AddAccount: %v", err)
	}
	svc := NewBucketService(auth)

	list, err := svc.ListBuckets()
	if err != nil {
		t.Fatalf("ListBuckets fallback failed: %v", err)
	}
	if len(list) != 1 || list[0].Name != "scoped-bucket" {
		t.Fatalf("ListBuckets = %+v, want [scoped-bucket]", list)
	}

	// If Bucket() also fails, propagate verbatim error.
	fc.BucketErr = errors.New("403 unauthorized_bucket")
	if _, err := svc.ListBuckets(); err == nil || err.Error() != "403 unauthorized_bucket" {
		t.Fatalf("expected verbatim BucketErr, got %v", err)
	}
}
