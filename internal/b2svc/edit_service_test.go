package b2svc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"testing"
	"time"

	"b2desktop/internal/b2client"
	"b2desktop/internal/creds"
)

type stubOpener struct {
	mu     sync.Mutex
	opened []string
}

func (o *stubOpener) Open(p string) error {
	o.mu.Lock()
	o.opened = append(o.opened, p)
	o.mu.Unlock()
	return nil
}

func TestEditService_WatchDetectConflictAndReupload(t *testing.T) {
	acctRepo := newMemAccountRepo()
	credStore := creds.NewMemoryStore()
	factory := b2client.NewFakeFactory()
	fc := b2client.NewFakeClient()
	bkt := fc.AddBucket("docs", "allPrivate")
	bkt.PutObject(b2client.FakeObject{Name: "notes.md", FileID: "fid-v1", Data: []byte("original text")})
	factory.Register("key-1234", "sec", fc)

	auth := NewAuthService(acctRepo, credStore, factory)
	if _, err := auth.AddAccount(AddAccountRequest{Label: "Std", KeyID: "key-1234", AppKey: "sec"}); err != nil {
		t.Fatalf("AddAccount: %v", err)
	}

	opener := &stubOpener{}
	events := make(chan EditSessionDTO, 32)
	svc := NewEditService(auth, opener, func(dto EditSessionDTO) {
		events <- dto
	})
	svc.pollInterval = 20 * time.Millisecond
	defer svc.Shutdown()

	sess, err := svc.OpenForEdit("docs", "notes.md", "fid-v1")
	if err != nil {
		t.Fatalf("OpenForEdit: %v", err)
	}
	if sess.Dirty || sess.Status != "editing" {
		t.Fatalf("unexpected initial session: %+v", sess)
	}

	// Simulate external editor saving modified contents.
	if err := os.WriteFile(sess.LocalPath, []byte("updated content v2"), 0o600); err != nil {
		t.Fatalf("write modified: %v", err)
	}

	// Wait for watcher to emit dirty/modified event.
	timeout := time.After(2 * time.Second)
	sawDirty := false
	for !sawDirty {
		select {
		case ev := <-events:
			if ev.ID == sess.ID && ev.Dirty && ev.Status == "modified" {
				sawDirty = true
			}
		case <-timeout:
			t.Fatal("timed out waiting for edit:changed dirty event")
		}
	}

	// Simulate concurrent remote change on B2 -> ReuploadEdited(force=false) must fail with ErrRemoteConflict.
	bkt.PutObject(b2client.FakeObject{Name: "notes.md", FileID: "fid-remote-v2", Data: []byte("remote edit")})
	if _, err := svc.ReuploadEdited(sess.ID, false); !errors.Is(err, ErrRemoteConflict) {
		t.Fatalf("expected ErrRemoteConflict, got %v", err)
	}

	// Force re-upload succeeds and clears dirty state.
	synced, err := svc.ReuploadEdited(sess.ID, true)
	if err != nil {
		t.Fatalf("ReuploadEdited(force=true) failed: %v", err)
	}
	if synced.Dirty || synced.Status != "synced" {
		t.Fatalf("unexpected synced session: %+v", synced)
	}

	// Verify B2 now holds updated content.
	r, err := bkt.NewReader(context.Background(), "notes.md")
	if err != nil {
		t.Fatalf("NewReader: %v", err)
	}
	got, _ := io.ReadAll(r)
	_ = r.Close()
	if string(got) != "updated content v2" {
		t.Fatalf("B2 content = %q, want %q", string(got), "updated content v2")
	}

	// CloseEditSession cleans up temp file.
	if err := svc.CloseEditSession(sess.ID); err != nil {
		t.Fatalf("CloseEditSession: %v", err)
	}
	if _, err := os.Stat(sess.LocalPath); !os.IsNotExist(err) {
		t.Fatalf("expected temp file removed on CloseEditSession, stat err=%v", err)
	}
}

func TestEditService_CleanupOrphanedTempDirs(t *testing.T) {
	root := t.TempDir()
	orphanDeadPID, err := os.MkdirTemp(root, editTempDirPrefix+"pid99999999-orphan-")
	if err != nil {
		t.Fatalf("create dead-pid dir: %v", err)
	}
	livePIDDir, err := os.MkdirTemp(root, fmt.Sprintf("%spid%d-live-", editTempDirPrefix, os.Getpid()))
	if err != nil {
		t.Fatalf("create live-pid dir: %v", err)
	}
	unrelatedDir, err := os.MkdirTemp(root, "other-app-")
	if err != nil {
		t.Fatalf("create unrelated dir: %v", err)
	}

	svc := NewEditService(nil, &stubOpener{}, nil)
	svc.tempRoot = root
	svc.CleanupOrphanedTempDirs()

	if _, err := os.Stat(orphanDeadPID); !os.IsNotExist(err) {
		t.Fatalf("expected dead-PID orphan dir removed, stat err=%v", err)
	}
	if _, err := os.Stat(livePIDDir); err != nil {
		t.Fatalf("live-PID edit dir must be preserved, err=%v", err)
	}
	if _, err := os.Stat(unrelatedDir); err != nil {
		t.Fatalf("unrelated temp dir should remain untouched, err=%v", err)
	}
}
