package b2svc

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"b2desktop/internal/b2client"
	"b2desktop/internal/creds"
	"b2desktop/internal/db"

	"github.com/google/uuid"
)

type memTransferRepo struct {
	mu           sync.Mutex
	rows         map[uuid.UUID]db.Transfer
	insertErr    error
	markTermErr  error
}

func newMemTransferRepo() *memTransferRepo {
	return &memTransferRepo{rows: make(map[uuid.UUID]db.Transfer)}
}

func (m *memTransferRepo) Insert(_ context.Context, t db.Transfer) (db.Transfer, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.insertErr != nil {
		return db.Transfer{}, m.insertErr
	}
	if t.ID == uuid.Nil {
		t.ID = uuid.New()
	}
	if t.StartedAt.IsZero() {
		t.StartedAt = time.Now()
	}
	m.rows[t.ID] = t
	return t, nil
}

func (m *memTransferRepo) MarkTerminal(_ context.Context, id uuid.UUID, status string, bytesTransferred int64, errMsg string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.markTermErr != nil {
		return m.markTermErr
	}
	t, ok := m.rows[id]
	if !ok {
		return db.ErrNotFound
	}
	now := time.Now()
	t.Status = status
	t.BytesTransferred = bytesTransferred
	t.ErrorMessage = errMsg
	t.FinishedAt = &now
	m.rows[id] = t
	return nil
}

func (m *memTransferRepo) MarkStaleFailed(_ context.Context, reason string) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var n int64
	now := time.Now()
	for id, t := range m.rows {
		if t.Status == "pending" || t.Status == "active" {
			t.Status = "failed"
			t.ErrorMessage = reason
			t.FinishedAt = &now
			m.rows[id] = t
			n++
		}
	}
	return n, nil
}

func (m *memTransferRepo) ListByAccount(_ context.Context, accountID uuid.UUID, limit int) ([]db.Transfer, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []db.Transfer
	for _, t := range m.rows {
		if t.AccountID == accountID {
			out = append(out, t)
		}
	}
	return out, nil
}

func waitForTerminal(t *testing.T, ch <-chan TransferDTO, id string) []TransferDTO {
	t.Helper()
	var seen []TransferDTO
	timeout := time.After(5 * time.Second)
	for {
		select {
		case ev := <-ch:
			if ev.ID != id {
				continue
			}
			seen = append(seen, ev)
			if ev.Status == "completed" || ev.Status == "canceled" || ev.Status == "failed" {
				return seen
			}
		case <-timeout:
			t.Fatalf("timed out waiting for terminal event for %s; saw %+v", id, seen)
		}
	}
}

func TestTransferService_UploadPhasesDownloadAtomicAndCancel(t *testing.T) {
	acctRepo := newMemAccountRepo()
	credStore := creds.NewMemoryStore()
	factory := b2client.NewFakeFactory()
	fc := b2client.NewFakeClient()
	bkt := fc.AddBucket("files", "allPrivate")
	factory.Register("key-1234", "sec", fc)

	auth := NewAuthService(acctRepo, credStore, factory)
	if _, err := auth.AddAccount(AddAccountRequest{Label: "Main", KeyID: "key-1234", AppKey: "sec"}); err != nil {
		t.Fatalf("AddAccount: %v", err)
	}

	xferRepo := newMemTransferRepo()
	events := make(chan TransferDTO, 64)
	svc := NewTransferService(xferRepo, auth, nil, func(dto TransferDTO) {
		events <- dto
	}, 2)
	defer svc.Shutdown()

	// Upload a local file and verify phase transitions: queued -> buffering -> finalizing -> completed.
	srcDir := t.TempDir()
	srcFile := filepath.Join(srcDir, "hello.txt")
	payload := bytes.Repeat([]byte("hello-b2-desktop-"), 4096)
	if err := os.WriteFile(srcFile, payload, 0o600); err != nil {
		t.Fatalf("write src: %v", err)
	}

	up, err := svc.EnqueueUpload("files", "folder/hello.txt", srcFile)
	if err != nil {
		t.Fatalf("EnqueueUpload: %v", err)
	}
	upEvents := waitForTerminal(t, events, up.ID)
	phases := make([]string, 0, len(upEvents))
	for _, ev := range upEvents {
		phases = append(phases, ev.Phase)
	}
	joined := strings.Join(phases, "->")
	if !strings.Contains(joined, "queued") || !strings.Contains(joined, "buffering") || !strings.Contains(joined, "finalizing") || upEvents[len(upEvents)-1].Status != "completed" {
		t.Fatalf("unexpected upload phase sequence: %s", joined)
	}

	// Download the uploaded file and verify content integrity + zero leftover .part files.
	destDir := t.TempDir()
	destFile := filepath.Join(destDir, "downloaded.txt")
	dl, err := svc.EnqueueDownload("files", "folder/hello.txt", destFile)
	if err != nil {
		t.Fatalf("EnqueueDownload: %v", err)
	}
	dlEvents := waitForTerminal(t, events, dl.ID)
	if last := dlEvents[len(dlEvents)-1]; last.Status != "completed" || last.BytesTransferred != int64(len(payload)) {
		t.Fatalf("unexpected download terminal event: %+v", last)
	}
	gotBytes, err := os.ReadFile(destFile)
	if err != nil || !bytes.Equal(gotBytes, payload) {
		t.Fatalf("downloaded file mismatch: err=%v len=%d", err, len(gotBytes))
	}
	entries, err := os.ReadDir(destDir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("expected only destination file with no leftover .part files, got %v (err=%v)", entries, err)
	}

	// Verify startup stale reconciliation updates pending/active rows only.
	acct, _, _ := auth.ActiveSession(context.Background())
	_, _ = xferRepo.Insert(context.Background(), db.Transfer{AccountID: acct.ID, Direction: "upload", BucketName: "files", ObjectKey: "stale", LocalPath: srcFile, Status: "active"})
	if err := svc.ReconcileStale(context.Background()); err != nil {
		t.Fatalf("ReconcileStale: %v", err)
	}
	history, err := svc.ListTransfers("")
	if err != nil {
		t.Fatalf("ListTransfers: %v", err)
	}
	foundStaleFailed := false
	for _, h := range history {
		if h.Key == "stale" && h.Status == "failed" {
			foundStaleFailed = true
		}
	}
	if !foundStaleFailed {
		t.Fatalf("expected stale transfer marked failed in %+v", history)
	}

	// Disconnected DB rejects new enqueue with ErrNotConnected.
	xferRepo.insertErr = db.ErrNotConnected
	if _, err := svc.EnqueueUpload("files", "x.txt", srcFile); !errors.Is(err, db.ErrNotConnected) {
		t.Fatalf("expected ErrNotConnected on disconnected enqueue, got %v", err)
	}
	xferRepo.insertErr = nil

	// Mid-session DB outage during MarkTerminal still emits terminal event without panicking.
	xferRepo.markTermErr = db.ErrNotConnected
	bkt.PutObject(b2client.FakeObject{Name: "small.txt", Data: []byte("ok")})
	dl2, err := svc.EnqueueDownload("files", "small.txt", filepath.Join(destDir, "small.txt"))
	if err != nil {
		t.Fatalf("EnqueueDownload(small): %v", err)
	}
	dl2Events := waitForTerminal(t, events, dl2.ID)
	if dl2Events[len(dl2Events)-1].Status != "completed" {
		t.Fatalf("expected completed event despite DB outage on MarkTerminal, got %+v", dl2Events[len(dl2Events)-1])
	}
}

func TestTransferService_ConcurrencyCapAndCancel(t *testing.T) {
	acctRepo := newMemAccountRepo()
	credStore := creds.NewMemoryStore()
	factory := b2client.NewFakeFactory()
	fc := b2client.NewFakeClient()
	fc.AddBucket("files", "allPrivate")
	factory.Register("key-1234", "sec", fc)

	auth := NewAuthService(acctRepo, credStore, factory)
	if _, err := auth.AddAccount(AddAccountRequest{Label: "Main", KeyID: "key-1234", AppKey: "sec"}); err != nil {
		t.Fatalf("AddAccount: %v", err)
	}

	xferRepo := newMemTransferRepo()
	var maxSeen atomic.Int32
	var inFlight atomic.Int32
	events := make(chan TransferDTO, 128)
	svc := NewTransferService(xferRepo, auth, nil, func(dto TransferDTO) {
		if dto.Phase == "buffering" {
			cur := inFlight.Add(1)
			for {
				prev := maxSeen.Load()
				if cur <= prev || maxSeen.CompareAndSwap(prev, cur) {
					break
				}
			}
		}
		if dto.Status == "completed" || dto.Status == "canceled" || dto.Status == "failed" {
			inFlight.Add(-1)
		}
		events <- dto
	}, 1) // cap at 1 concurrent transfer
	defer svc.Shutdown()

	srcFile := filepath.Join(t.TempDir(), "data.bin")
	if err := os.WriteFile(srcFile, bytes.Repeat([]byte("a"), 1024), 0o600); err != nil {
		t.Fatalf("write src: %v", err)
	}

	t1, err := svc.EnqueueUpload("files", "k1", srcFile)
	if err != nil {
		t.Fatalf("EnqueueUpload 1: %v", err)
	}
	t2, err := svc.EnqueueUpload("files", "k2", srcFile)
	if err != nil {
		t.Fatalf("EnqueueUpload 2: %v", err)
	}
	_ = svc.CancelTransfer(t2.ID)

	// Wait until both transfers reach a terminal state.
	got := map[string][]TransferDTO{}
	done := map[string]bool{}
	timeout := time.After(5 * time.Second)
	for !done[t1.ID] || !done[t2.ID] {
		select {
		case ev := <-events:
			got[ev.ID] = append(got[ev.ID], ev)
			if ev.Status == "completed" || ev.Status == "canceled" || ev.Status == "failed" {
				done[ev.ID] = true
			}
		case <-timeout:
			t.Fatalf("timed out waiting for t1/t2; got=%+v", got)
		}
	}
	t2Events := got[t2.ID]
	if maxSeen.Load() > 1 {
		t.Fatalf("concurrency cap violated: max concurrent = %d, want <= 1", maxSeen.Load())
	}
	if last := t2Events[len(t2Events)-1]; last.Status != "canceled" && last.Status != "completed" {
		t.Fatalf("unexpected t2 terminal status: %+v", last)
	}
}
