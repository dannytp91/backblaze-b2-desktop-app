package b2svc

import (
	"testing"

	"b2desktop/internal/b2client"
	"b2desktop/internal/creds"
)

func TestKeyService_CRUDAndValidation(t *testing.T) {
	repo := newMemAccountRepo()
	credStore := creds.NewMemoryStore()
	factory := b2client.NewFakeFactory()
	fc := b2client.NewFakeClient()
	bkt := fc.AddBucket("docs", "allPrivate")
	factory.Register("key-1234", "sec", fc)

	auth := NewAuthService(repo, credStore, factory)
	if _, err := auth.AddAccount(AddAccountRequest{Label: "Admin", KeyID: "key-1234", AppKey: "sec"}); err != nil {
		t.Fatalf("AddAccount: %v", err)
	}
	svc := NewKeyService(auth)

	// Validation errors.
	if _, err := svc.CreateKey(b2client.CreateKeyOptions{Capabilities: []string{"readFiles"}}); err == nil {
		t.Fatal("expected error for missing name")
	}
	if _, err := svc.CreateKey(b2client.CreateKeyOptions{Name: "no-caps"}); err == nil {
		t.Fatal("expected error for empty capabilities")
	}
	if _, err := svc.CreateKey(b2client.CreateKeyOptions{Name: "bad-prefix", Capabilities: []string{"readFiles"}, Prefix: "reports/"}); err == nil {
		t.Fatal("expected error for prefix without bucket scope")
	}

	// Create scoped key and verify one-time secret is returned.
	created, err := svc.CreateKey(b2client.CreateKeyOptions{
		Name:         "ci-reader",
		Capabilities: []string{"listBuckets", "listFiles", "readFiles"},
		BucketIDs:    []string{bkt.Name()},
		Prefix:       "reports/",
		ValidSeconds: 86400,
	})
	if err != nil {
		t.Fatalf("CreateKey: %v", err)
	}
	if created.ID == "" || created.Secret == "" || created.Expires == 0 {
		t.Fatalf("unexpected created key: %+v", created)
	}

	// ListKeys must omit Secret.
	listed, err := svc.ListKeys("", 50)
	if err != nil {
		t.Fatalf("ListKeys: %v", err)
	}
	if len(listed.Keys) != 1 || listed.Keys[0].ID != created.ID || listed.Keys[0].Secret != "" {
		t.Fatalf("unexpected listed keys: %+v", listed.Keys)
	}

	// DeleteKey removes key.
	if err := svc.DeleteKey(created.ID); err != nil {
		t.Fatalf("DeleteKey: %v", err)
	}
	after, err := svc.ListKeys("", 50)
	if err != nil {
		t.Fatalf("ListKeys after delete: %v", err)
	}
	if len(after.Keys) != 0 {
		t.Fatalf("expected 0 keys after delete, got %+v", after.Keys)
	}
}
