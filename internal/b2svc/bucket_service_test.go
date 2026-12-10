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

func TestBucketService_LifecycleAndCORSRules(t *testing.T) {
	repo := newMemAccountRepo()
	credStore := creds.NewMemoryStore()
	factory := b2client.NewFakeFactory()
	fc := b2client.NewFakeClient()
	fc.AddBucket("assets", "allPrivate")
	factory.Register("key-1234", "sec", fc)

	auth := NewAuthService(repo, credStore, factory)
	if _, err := auth.AddAccount(AddAccountRequest{Label: "Std", KeyID: "key-1234", AppKey: "sec"}); err != nil {
		t.Fatalf("AddAccount: %v", err)
	}
	svc := NewBucketService(auth)

	// Reject invalid lifecycle rules (all zeros, negative days, duplicate prefix).
	if err := svc.UpdateLifecycleRules("assets", []b2client.LifecycleRule{{Prefix: ""}}); err == nil {
		t.Fatal("expected error for all-zero lifecycle rule")
	}
	if err := svc.UpdateLifecycleRules("assets", []b2client.LifecycleRule{{DaysUnfinishedUntilCanceled: -1}}); err == nil {
		t.Fatal("expected error for negative days")
	}
	if err := svc.UpdateLifecycleRules("assets", []b2client.LifecycleRule{
		{Prefix: "logs/", DaysNewUntilHidden: 30},
		{Prefix: "logs/", DaysHiddenUntilDeleted: 7},
	}); err == nil {
		t.Fatal("expected error for duplicate lifecycle prefix")
	}

	// Save valid lifecycle rules.
	if err := svc.UpdateLifecycleRules("assets", []b2client.LifecycleRule{
		{Prefix: "", DaysUnfinishedUntilCanceled: 7},
		{Prefix: "tmp/", DaysNewUntilHidden: 14, DaysHiddenUntilDeleted: 30},
	}); err != nil {
		t.Fatalf("UpdateLifecycleRules: %v", err)
	}

	// Reject invalid CORS rules (missing name, origins, operations).
	if err := svc.UpdateCORSRules("assets", []b2client.CORSRule{{Name: "", AllowedOrigins: []string{"*"}, AllowedOperations: []string{"b2_download_file_by_name"}}}); err == nil {
		t.Fatal("expected error for empty CORS name")
	}
	if err := svc.UpdateCORSRules("assets", []b2client.CORSRule{{Name: "web", AllowedOrigins: nil, AllowedOperations: []string{"b2_download_file_by_name"}}}); err == nil {
		t.Fatal("expected error for empty CORS origins")
	}

	// Save valid CORS rule.
	if err := svc.UpdateCORSRules("assets", []b2client.CORSRule{{
		Name:              "web-read",
		AllowedOrigins:    []string{"https://example.com"},
		AllowedOperations: []string{"b2_download_file_by_name", "b2_download_file_by_id"},
		AllowedHeaders:    []string{"*"},
		MaxAgeSeconds:     3600,
	}}); err != nil {
		t.Fatalf("UpdateCORSRules: %v", err)
	}

	rules, err := svc.GetBucketRules("assets")
	if err != nil {
		t.Fatalf("GetBucketRules: %v", err)
	}
	if len(rules.LifecycleRules) != 2 || rules.LifecycleRules[0].DaysUnfinishedUntilCanceled != 7 {
		t.Fatalf("unexpected lifecycle rules: %+v", rules.LifecycleRules)
	}
	if len(rules.CORSRules) != 1 || rules.CORSRules[0].Name != "web-read" {
		t.Fatalf("unexpected CORS rules: %+v", rules.CORSRules)
	}
}
