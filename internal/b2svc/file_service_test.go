package b2svc

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"b2desktop/internal/b2client"
	"b2desktop/internal/creds"
)

func TestFileService_PrefixPaginationAndLimitClamping(t *testing.T) {
	repo := newMemAccountRepo()
	credStore := creds.NewMemoryStore()
	factory := b2client.NewFakeFactory()

	fc := b2client.NewFakeClient()
	bkt := fc.AddBucket("docs", "allPrivate")
	bkt.PutObject(b2client.FakeObject{Name: "a.pdf", ContentType: "application/pdf", Data: []byte("pdf")})
	bkt.PutObject(b2client.FakeObject{Name: "b.png", ContentType: "image/png", Data: []byte("png")})
	bkt.PutObject(b2client.FakeObject{Name: "c.txt", ContentType: "text/plain", Data: []byte("txt")})
	bkt.PutObject(b2client.FakeObject{Name: "reports/2026/q1.pdf", ContentType: "application/pdf", Data: []byte("q1")})
	bkt.PutObject(b2client.FakeObject{Name: "reports/2026/q2.pdf", ContentType: "application/pdf", Data: []byte("q2")})
	factory.Register("key-1234", "sec", fc)

	auth := NewAuthService(repo, credStore, factory)
	if _, err := auth.AddAccount(AddAccountRequest{Label: "Std", KeyID: "key-1234", AppKey: "sec"}); err != nil {
		t.Fatalf("AddAccount: %v", err)
	}
	svc := NewFileService(auth)

	// Paginate root prefix with limit=2 (items: a.pdf, b.png, c.txt, reports/).
	page1, err := svc.ListObjects("docs", "", "", 2)
	if err != nil {
		t.Fatalf("page1 failed: %v", err)
	}
	if len(page1.Items) != 2 || page1.NextCursor == "" {
		t.Fatalf("unexpected page1: %+v", page1)
	}

	page2, err := svc.ListObjects("docs", "", page1.NextCursor, 2)
	if err != nil {
		t.Fatalf("page2 failed: %v", err)
	}
	if len(page2.Items) != 2 || page2.NextCursor != "" {
		t.Fatalf("unexpected page2: %+v", page2)
	}
	if !page2.Items[1].IsFolder || page2.Items[1].Name != "reports/" {
		t.Fatalf("expected synthetic folder reports/, got %+v", page2.Items[1])
	}

	// Navigate into prefix reports/2026/.
	sub, err := svc.ListObjects("docs", "reports/2026/", "", 0) // limit <= 0 clamps to 200
	if err != nil {
		t.Fatalf("prefix browse failed: %v", err)
	}
	if len(sub.Items) != 2 || sub.Items[0].Name != "reports/2026/q1.pdf" {
		t.Fatalf("unexpected prefix items: %+v", sub.Items)
	}

	// Limit > 1000 clamps to 1000.
	bigBkt := fc.AddBucket("many", "allPrivate")
	for i := 0; i < 1005; i++ {
		bigBkt.PutObject(b2client.FakeObject{Name: fmt.Sprintf("f-%04d.txt", i)})
	}
	clamped, err := svc.ListObjects("many", "", "", 5000)
	if err != nil {
		t.Fatalf("clamped ListObjects failed: %v", err)
	}
	if len(clamped.Items) != MaxListLimit || clamped.NextCursor == "" {
		t.Fatalf("clamped len=%d nextCursor=%q, want %d with non-empty cursor", len(clamped.Items), clamped.NextCursor, MaxListLimit)
	}
}

func TestFileService_DeleteObjectVersionTargeted(t *testing.T) {
	repo := newMemAccountRepo()
	credStore := creds.NewMemoryStore()
	factory := b2client.NewFakeFactory()

	fc := b2client.NewFakeClient()
	bkt := fc.AddBucket("docs", "allPrivate")
	bkt.PutObject(b2client.FakeObject{Name: "report.pdf", FileID: "v1", Data: []byte("old")})
	bkt.PutObject(b2client.FakeObject{Name: "report.pdf", FileID: "v2", Data: []byte("new")})
	factory.Register("key-1234", "sec", fc)

	auth := NewAuthService(repo, credStore, factory)
	if _, err := auth.AddAccount(AddAccountRequest{Label: "Std", KeyID: "key-1234", AppKey: "sec"}); err != nil {
		t.Fatalf("AddAccount: %v", err)
	}
	svc := NewFileService(auth)

	// Missing fileID is rejected.
	if err := svc.DeleteObject("docs", "report.pdf", ""); err == nil {
		t.Fatal("expected error when fileID is empty")
	}

	// Deleting v2 leaves v1 intact.
	if err := svc.DeleteObject("docs", "report.pdf", "v2"); err != nil {
		t.Fatalf("DeleteObject(v2) failed: %v", err)
	}
	res, err := svc.ListObjects("docs", "", "", 10)
	if err != nil {
		t.Fatalf("ListObjects after delete: %v", err)
	}
	if len(res.Items) != 1 || res.Items[0].FileID != "v1" {
		t.Fatalf("expected v1 to remain after deleting v2, got %+v", res.Items)
	}

	// Deleting unknown fileID propagates error.
	if err := svc.DeleteObject("docs", "report.pdf", "nonexistent"); err == nil {
		t.Fatal("expected error deleting nonexistent fileID")
	}
}

func TestFileService_VersionsRestoreAndDownload(t *testing.T) {
	repo := newMemAccountRepo()
	credStore := creds.NewMemoryStore()
	factory := b2client.NewFakeFactory()

	fc := b2client.NewFakeClient()
	bkt := fc.AddBucket("docs", "allPrivate")
	bkt.PutObject(b2client.FakeObject{Name: "notes.txt", FileID: "v1", ContentType: "text/plain", Data: []byte("version one")})
	bkt.PutObject(b2client.FakeObject{Name: "notes.txt", FileID: "v2", ContentType: "text/plain", Data: []byte("version two")})
	bkt.PutObject(b2client.FakeObject{Name: "notes.txt", FileID: "v3-hide", Action: "hide"})
	factory.Register("key-1234", "sec", fc)

	auth := NewAuthService(repo, credStore, factory)
	if _, err := auth.AddAccount(AddAccountRequest{Label: "Std", KeyID: "key-1234", AppKey: "sec"}); err != nil {
		t.Fatalf("AddAccount: %v", err)
	}
	svc := NewFileService(auth)

	versions, err := svc.ListVersions("docs", "notes.txt")
	if err != nil {
		t.Fatalf("ListVersions: %v", err)
	}
	if len(versions) != 3 {
		t.Fatalf("expected 3 versions, got %d", len(versions))
	}
	if versions[0].FileID != "v3-hide" || versions[0].Action != "hide" || !versions[0].IsLatest {
		t.Fatalf("unexpected newest version: %+v", versions[0])
	}
	if versions[2].FileID != "v1" || versions[2].IsLatest {
		t.Fatalf("unexpected oldest version: %+v", versions[2])
	}

	// Download historical version v1 to disk.
	dest := filepath.Join(t.TempDir(), "notes-v1.txt")
	if err := svc.DownloadVersion("docs", "v1", dest); err != nil {
		t.Fatalf("DownloadVersion: %v", err)
	}
	got, err := os.ReadFile(dest)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if string(got) != "version one" {
		t.Fatalf("downloaded %q, want %q", string(got), "version one")
	}

	// Restore v1 as the new latest version.
	restored, err := svc.RestoreVersion("docs", "notes.txt", "v1")
	if err != nil {
		t.Fatalf("RestoreVersion: %v", err)
	}
	if restored.Name != "notes.txt" || restored.Size != int64(len("version one")) {
		t.Fatalf("unexpected restored item: %+v", restored)
	}
	after, err := svc.ListVersions("docs", "notes.txt")
	if err != nil {
		t.Fatalf("ListVersions after restore: %v", err)
	}
	if len(after) != 4 || after[0].FileID != restored.FileID || after[0].Action != "upload" {
		t.Fatalf("expected 4 versions with restored latest, got %+v", after)
	}
}

func TestFileService_RenameObject(t *testing.T) {
	repo := newMemAccountRepo()
	credStore := creds.NewMemoryStore()
	factory := b2client.NewFakeFactory()

	fc := b2client.NewFakeClient()
	bkt := fc.AddBucket("docs", "allPrivate")
	bkt.PutObject(b2client.FakeObject{Name: "draft.txt", FileID: "v1", ContentType: "text/plain", Data: []byte("hello")})
	bkt.PutObject(b2client.FakeObject{Name: "existing.txt", FileID: "e1", ContentType: "text/plain", Data: []byte("keep")})
	factory.Register("key-1234", "sec", fc)

	auth := NewAuthService(repo, credStore, factory)
	if _, err := auth.AddAccount(AddAccountRequest{Label: "Std", KeyID: "key-1234", AppKey: "sec"}); err != nil {
		t.Fatalf("AddAccount: %v", err)
	}
	svc := NewFileService(auth)

	// Reject same name, invalid slashes, and overwriting existing active object.
	if _, err := svc.RenameObject("docs", "draft.txt", "v1", "draft.txt", false); err == nil {
		t.Fatal("expected error renaming to same key")
	}
	if _, err := svc.RenameObject("docs", "draft.txt", "v1", "/bad.txt", false); err == nil {
		t.Fatal("expected error for leading slash")
	}
	if _, err := svc.RenameObject("docs", "draft.txt", "v1", "folder/", false); err == nil {
		t.Fatal("expected error for trailing slash")
	}
	if _, err := svc.RenameObject("docs", "draft.txt", "v1", "existing.txt", false); err == nil {
		t.Fatal("expected error overwriting existing destination")
	}

	// Valid rename copies to new key and removes original version.
	renamed, err := svc.RenameObject("docs", "draft.txt", "v1", "archive/final.txt", false)
	if err != nil {
		t.Fatalf("RenameObject: %v", err)
	}
	if renamed.Name != "archive/final.txt" || renamed.Size != 5 {
		t.Fatalf("unexpected renamed item: %+v", renamed)
	}

	oldVersions, err := svc.ListVersions("docs", "draft.txt")
	if err != nil {
		t.Fatalf("ListVersions old: %v", err)
	}
	if len(oldVersions) != 0 {
		t.Fatalf("expected original version deleted, got %+v", oldVersions)
	}

	newVersions, err := svc.ListVersions("docs", "archive/final.txt")
	if err != nil {
		t.Fatalf("ListVersions new: %v", err)
	}
	if len(newVersions) != 1 || newVersions[0].FileID != renamed.FileID {
		t.Fatalf("expected renamed version at destination, got %+v", newVersions)
	}

	// Rename with deleteOldVersions=true removes older versions of the original key too.
	bkt.PutObject(b2client.FakeObject{Name: "multi.txt", FileID: "m1", ContentType: "text/plain", Data: []byte("old")})
	bkt.PutObject(b2client.FakeObject{Name: "multi.txt", FileID: "m2", ContentType: "text/plain", Data: []byte("new")})
	if _, err := svc.RenameObject("docs", "multi.txt", "m2", "multi-moved.txt", true); err != nil {
		t.Fatalf("RenameObject(deleteOldVersions=true): %v", err)
	}
	rem, err := svc.ListVersions("docs", "multi.txt")
	if err != nil {
		t.Fatalf("ListVersions multi.txt: %v", err)
	}
	if len(rem) != 0 {
		t.Fatalf("expected all old versions deleted, got %+v", rem)
	}
}

type flakyDeleteBucket struct {
	b2client.Bucket
	errs     []error
	attempts int
}

func (f *flakyDeleteBucket) DeleteObject(_ context.Context, _, _ string) error {
	idx := f.attempts
	f.attempts++
	if idx < len(f.errs) {
		return f.errs[idx]
	}
	return nil
}

func TestDeleteWithRetry(t *testing.T) {
	// Recovers after two transient errors on the third attempt.
	flaky := &flakyDeleteBucket{errs: []error{errors.New("timeout"), errors.New("503")}}
	if err := deleteWithRetry(context.Background(), flaky, "a.txt", "v1"); err != nil {
		t.Fatalf("expected retry recovery, got %v", err)
	}
	if flaky.attempts != 3 {
		t.Fatalf("attempts=%d, want 3", flaky.attempts)
	}

	// Bails immediately on permission denied without retrying.
	denied := &flakyDeleteBucket{errs: []error{b2client.ErrPermissionDenied}}
	if err := deleteWithRetry(context.Background(), denied, "a.txt", "v1"); !errors.Is(err, b2client.ErrPermissionDenied) {
		t.Fatalf("expected ErrPermissionDenied, got %v", err)
	}
	if denied.attempts != 1 {
		t.Fatalf("permission denied attempts=%d, want 1", denied.attempts)
	}
}

func TestFileService_GetDownloadURL(t *testing.T) {
	repo := newMemAccountRepo()
	credStore := creds.NewMemoryStore()
	factory := b2client.NewFakeFactory()
	fc := b2client.NewFakeClient()
	fc.AddBucket("priv", "allPrivate")
	fc.AddBucket("pub", "allPublic")
	factory.Register("k1", "s1", fc)

	auth := NewAuthService(repo, credStore, factory)
	if _, err := auth.AddAccount(AddAccountRequest{Label: "Std", KeyID: "k1", AppKey: "s1"}); err != nil {
		t.Fatalf("AddAccount: %v", err)
	}
	svc := NewFileService(auth)

	// Signed URL on private bucket with attachment.
	res, err := svc.GetDownloadURL("priv", "docs/a.pdf", 3600, true)
	if err != nil {
		t.Fatalf("signed private url: %v", err)
	}
	if !res.IsSigned || res.ExpiresAt == 0 || !strings.Contains(res.URL, "Authorization=") || !strings.Contains(res.URL, "b2ContentDisposition=attachment") {
		t.Fatalf("unexpected signed url result: %+v", res)
	}

	// Zero expiry rejected on private bucket.
	if _, err := svc.GetDownloadURL("priv", "docs/a.pdf", 0, false); err == nil {
		t.Fatal("expected error for zero expiry on private bucket")
	}

	// Zero expiry returns unsigned public URL on allPublic bucket.
	pubRes, err := svc.GetDownloadURL("pub", "img/logo.png", 0, false)
	if err != nil {
		t.Fatalf("public url: %v", err)
	}
	if pubRes.IsSigned || pubRes.ExpiresAt != 0 || strings.Contains(pubRes.URL, "Authorization=") {
		t.Fatalf("unexpected public url result: %+v", pubRes)
	}

	// Over-7-day expiry rejected.
	if _, err := svc.GetDownloadURL("priv", "docs/a.pdf", 7*24*3600+1, false); err == nil {
		t.Fatal("expected error for duration > 7 days")
	}
	// Negative expiry rejected.
	if _, err := svc.GetDownloadURL("priv", "docs/a.pdf", -10, false); err == nil {
		t.Fatal("expected error for negative duration")
	}
}

func TestFileService_UnfinishedUploads(t *testing.T) {
	repo := newMemAccountRepo()
	credStore := creds.NewMemoryStore()
	factory := b2client.NewFakeFactory()
	fc := b2client.NewFakeClient()
	bkt := fc.AddBucket("media", "allPrivate")
	bkt.PutUnfinished(b2client.UnfinishedUpload{Name: "videos/a.mp4", FileID: "u-1", ContentType: "video/mp4"})
	bkt.PutUnfinished(b2client.UnfinishedUpload{Name: "archives/b.tar", FileID: "u-2", ContentType: "application/x-tar"})
	factory.Register("k1", "s1", fc)

	auth := NewAuthService(repo, credStore, factory)
	if _, err := auth.AddAccount(AddAccountRequest{Label: "Std", KeyID: "k1", AppKey: "s1"}); err != nil {
		t.Fatalf("AddAccount: %v", err)
	}
	svc := NewFileService(auth)

	all, err := svc.ListUnfinishedUploads("media", "")
	if err != nil || len(all) != 2 {
		t.Fatalf("ListUnfinishedUploads all: len=%d err=%v", len(all), err)
	}
	vids, err := svc.ListUnfinishedUploads("media", "videos/")
	if err != nil || len(vids) != 1 || vids[0].FileID != "u-1" {
		t.Fatalf("ListUnfinishedUploads prefix: %+v err=%v", vids, err)
	}

	if err := svc.CancelUnfinishedUpload("media", "videos/a.mp4", "u-1"); err != nil {
		t.Fatalf("CancelUnfinishedUpload: %v", err)
	}
	if err := svc.CancelUnfinishedUpload("media", "videos/a.mp4", "u-1"); err == nil {
		t.Fatal("expected error canceling already-canceled upload")
	}
	rem, err := svc.ListUnfinishedUploads("media", "")
	if err != nil || len(rem) != 1 || rem[0].FileID != "u-2" {
		t.Fatalf("remaining unfinished: %+v err=%v", rem, err)
	}
}
