package b2svc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"b2desktop/internal/b2client"
	"b2desktop/internal/config"
	"b2desktop/internal/db"

	"github.com/google/uuid"
)

const (
	UploadChunkSize               = 50 * 1024 * 1024 // 50 MB
	UploadConcurrentParts         = 1
	DefaultMaxConcurrentTransfers = config.DefaultMaxConcurrent
	EventThrottleInterval         = 250 * time.Millisecond
)

// TransferRepository is the persistence subset TransferService needs (satisfied by *db.TransferRepo).
type TransferRepository interface {
	Insert(ctx context.Context, t db.Transfer) (db.Transfer, error)
	MarkTerminal(ctx context.Context, id uuid.UUID, status string, bytesTransferred int64, errMsg string) error
	MarkStaleFailed(ctx context.Context, reason string) (int64, error)
	ListByAccount(ctx context.Context, accountID uuid.UUID, limit int) ([]db.Transfer, error)
}

// SessionProvider supplies the active account and per-account B2 clients (satisfied by *AuthService).
type SessionProvider interface {
	ClientProvider
	ActiveSession(ctx context.Context) (db.Account, b2client.Client, error)
}

// DialogPicker abstracts native macOS open/save file dialogs for testability.
type DialogPicker interface {
	PickUploadFile() (string, error)
	PickDownloadPath(defaultName string) (string, error)
}

// TransferEventEmitter emits transfer:updated events to the Wails frontend.
type TransferEventEmitter func(TransferDTO)

// TransferDTO matches the transfer:updated Wails event payload and ListTransfers response.
type TransferDTO struct {
	ID               string `json:"id"`
	AccountID        string `json:"accountId"`
	Direction        string `json:"direction"`
	Bucket           string `json:"bucket"`
	Key              string `json:"key"`
	LocalPath        string `json:"localPath"`
	Phase            string `json:"phase"`
	Status           string `json:"status"`
	BytesTransferred int64  `json:"bytesTransferred"`
	SizeBytes        int64  `json:"sizeBytes"`
	Error            string `json:"error"`
	StartedAt        int64  `json:"startedAt"`
	FinishedAt       int64  `json:"finishedAt"`
}

type activeTransfer struct {
	accountID uuid.UUID
	cancel    context.CancelFunc
	lastEmit  time.Time
	dto       TransferDTO
}

// TransferService manages a bounded upload/download worker pool with cancellation and progress throttling.
type TransferService struct {
	repo    TransferRepository
	session SessionProvider
	dialogs DialogPicker
	emit    TransferEventEmitter
	indexer FileIndexer

	sem          chan struct{}
	throttle     time.Duration
	chunkSize    int
	wg           sync.WaitGroup
	mu           sync.Mutex
	active       map[uuid.UUID]*activeTransfer
}

// NewTransferService constructs a TransferService with maxConcurrent clamped to 1..5.
func NewTransferService(
	repo TransferRepository,
	session SessionProvider,
	dialogs DialogPicker,
	emit TransferEventEmitter,
	maxConcurrent int,
) *TransferService {
	if maxConcurrent <= 0 {
		maxConcurrent = DefaultMaxConcurrentTransfers
	}
	if maxConcurrent < config.MinMaxConcurrentTransfers {
		maxConcurrent = config.MinMaxConcurrentTransfers
	}
	if maxConcurrent > config.MaxMaxConcurrentTransfers {
		maxConcurrent = config.MaxMaxConcurrentTransfers
	}
	return &TransferService{
		repo:      repo,
		session:   session,
		dialogs:   dialogs,
		emit:      emit,
		sem:       make(chan struct{}, maxConcurrent),
		throttle:  EventThrottleInterval,
		chunkSize: UploadChunkSize,
		active:    make(map[uuid.UUID]*activeTransfer),
	}
}

// SetIndexer attaches an optional Tier 2 indexer invoked on completed uploads/downloads.
func (s *TransferService) SetIndexer(indexer FileIndexer) {
	s.indexer = indexer
}

// ReconcileStale marks any leftover pending/active transfers as failed on startup or late DB connect.
func (s *TransferService) ReconcileStale(ctx context.Context) error {
	affected, err := s.repo.MarkStaleFailed(ctx, "interrupted by application shutdown")
	if err != nil {
		return err
	}
	if affected > 0 {
		slog.Info("reconciled stale transfers", "count", affected)
	}
	return nil
}

// HasActiveTransfers implements ActiveTransferChecker for AuthService.RemoveAccount.
func (s *TransferService) HasActiveTransfers(accountID uuid.UUID) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, tr := range s.active {
		if tr.accountID == accountID {
			return true
		}
	}
	return false
}

// PickUploadFile opens a native macOS file-open dialog.
func (s *TransferService) PickUploadFile() (string, error) {
	if s.dialogs == nil {
		return "", errors.New("file dialog unavailable")
	}
	return s.dialogs.PickUploadFile()
}

// PickDownloadPath opens a native macOS save dialog pre-populated with defaultName.
func (s *TransferService) PickDownloadPath(defaultName string) (string, error) {
	if s.dialogs == nil {
		return "", errors.New("file dialog unavailable")
	}
	return s.dialogs.PickDownloadPath(defaultName)
}

// EnqueueUpload validates the local file, captures the originating account's B2 client,
// persists a pending transfer row, and schedules the upload on the bounded worker pool.
func (s *TransferService) EnqueueUpload(bucket, key, localPath string) (TransferDTO, error) {
	bucket = strings.TrimSpace(bucket)
	key = strings.TrimSpace(key)
	localPath = strings.TrimSpace(localPath)
	if bucket == "" || key == "" || localPath == "" {
		return TransferDTO{}, errors.New("bucket, key, and localPath are required")
	}

	stat, err := os.Stat(localPath)
	if err != nil {
		return TransferDTO{}, fmt.Errorf("stat local file: %w", err)
	}
	if stat.IsDir() {
		return TransferDTO{}, errors.New("cannot upload a directory")
	}

	ctx := context.Background()
	acct, _, err := s.session.ActiveSession(ctx)
	if err != nil {
		return TransferDTO{}, err
	}
	client, err := s.session.ClientForAccount(ctx, acct.ID)
	if err != nil {
		return TransferDTO{}, err
	}

	inserted, err := s.repo.Insert(ctx, db.Transfer{
		ID:         uuid.New(),
		AccountID:  acct.ID,
		Direction:  "upload",
		BucketName: bucket,
		ObjectKey:  key,
		LocalPath:  localPath,
		SizeBytes:  stat.Size(),
		Status:     "pending",
	})
	if err != nil {
		return TransferDTO{}, err
	}

	jobCtx, cancel := context.WithCancel(context.Background())
	dto := transferFromDB(inserted, "queued")

	s.mu.Lock()
	s.active[inserted.ID] = &activeTransfer{
		accountID: acct.ID,
		cancel:    cancel,
		dto:       dto,
	}
	s.mu.Unlock()

	s.emitNow(inserted.ID, dto)

	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		s.runUpload(jobCtx, inserted.ID, client, dto)
	}()

	return dto, nil
}

// EnqueueDownload captures the originating account's B2 client, persists a pending transfer row,
// and schedules the atomic .part download on the bounded worker pool.
func (s *TransferService) EnqueueDownload(bucket, key, destPath string) (TransferDTO, error) {
	bucket = strings.TrimSpace(bucket)
	key = strings.TrimSpace(key)
	destPath = strings.TrimSpace(destPath)
	if bucket == "" || key == "" || destPath == "" {
		return TransferDTO{}, errors.New("bucket, key, and destPath are required")
	}

	ctx := context.Background()
	acct, _, err := s.session.ActiveSession(ctx)
	if err != nil {
		return TransferDTO{}, err
	}
	client, err := s.session.ClientForAccount(ctx, acct.ID)
	if err != nil {
		return TransferDTO{}, err
	}

	inserted, err := s.repo.Insert(ctx, db.Transfer{
		ID:         uuid.New(),
		AccountID:  acct.ID,
		Direction:  "download",
		BucketName: bucket,
		ObjectKey:  key,
		LocalPath:  destPath,
		Status:     "pending",
	})
	if err != nil {
		return TransferDTO{}, err
	}

	jobCtx, cancel := context.WithCancel(context.Background())
	dto := transferFromDB(inserted, "queued")

	s.mu.Lock()
	s.active[inserted.ID] = &activeTransfer{
		accountID: acct.ID,
		cancel:    cancel,
		dto:       dto,
	}
	s.mu.Unlock()

	s.emitNow(inserted.ID, dto)

	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		s.runDownload(jobCtx, inserted.ID, client, dto)
	}()

	return dto, nil
}

// CancelTransfer cancels a queued or in-flight transfer by UUID.
func (s *TransferService) CancelTransfer(id string) error {
	uid, err := uuid.Parse(id)
	if err != nil {
		return fmt.Errorf("invalid transfer id: %w", err)
	}
	s.mu.Lock()
	tr, ok := s.active[uid]
	s.mu.Unlock()
	if !ok {
		return errors.New("transfer is not active")
	}
	tr.cancel()
	return nil
}

// ListTransfers returns persisted transfer history for accountID (or active account if empty).
func (s *TransferService) ListTransfers(accountID string) ([]TransferDTO, error) {
	ctx := context.Background()
	var uid uuid.UUID
	if strings.TrimSpace(accountID) != "" {
		parsed, err := uuid.Parse(accountID)
		if err != nil {
			return nil, fmt.Errorf("invalid account id: %w", err)
		}
		uid = parsed
	} else {
		acct, _, err := s.session.ActiveSession(ctx)
		if err != nil {
			return nil, err
		}
		uid = acct.ID
	}

	rows, err := s.repo.ListByAccount(ctx, uid, 100)
	if err != nil {
		return nil, err
	}

	s.mu.Lock()
	activeSnapshot := make(map[uuid.UUID]TransferDTO, len(s.active))
	for id, tr := range s.active {
		activeSnapshot[id] = tr.dto
	}
	s.mu.Unlock()

	out := make([]TransferDTO, 0, len(rows))
	for _, r := range rows {
		if live, ok := activeSnapshot[r.ID]; ok {
			out = append(out, live)
		} else {
			out = append(out, transferFromDB(r, r.Status))
		}
	}
	return out, nil
}

// Shutdown cancels all active transfers and waits for worker goroutines to exit.
func (s *TransferService) Shutdown() {
	s.mu.Lock()
	for _, tr := range s.active {
		tr.cancel()
	}
	s.mu.Unlock()
	s.wg.Wait()
}

func (s *TransferService) acquireSlot(ctx context.Context) bool {
	select {
	case s.sem <- struct{}{}:
		return true
	case <-ctx.Done():
		return false
	}
}

func (s *TransferService) runUpload(ctx context.Context, id uuid.UUID, client b2client.Client, dto TransferDTO) {
	if !s.acquireSlot(ctx) {
		s.finish(id, dto, "canceled", "canceled", dto.BytesTransferred, "canceled by user")
		return
	}
	defer func() { <-s.sem }()

	dto.Status = "active"
	dto.Phase = "buffering"
	s.emitNow(id, dto)

	f, err := os.Open(dto.LocalPath)
	if err != nil {
		s.finish(id, dto, "failed", "failed", dto.BytesTransferred, err.Error())
		return
	}
	defer f.Close()

	bkt, err := client.Bucket(ctx, dto.Bucket)
	if err != nil {
		s.finishFromErr(ctx, id, dto, dto.BytesTransferred, err)
		return
	}

	var bytesSent int64
	progressCtx := b2client.WithProgress(ctx, func(bytesComplete, bytesTotal int64) {
		bytesSent = bytesComplete
		snap := dto
		snap.Status = "active"
		snap.Phase = "uploading"
		snap.BytesTransferred = bytesComplete
		if bytesTotal > 0 {
			snap.SizeBytes = bytesTotal
		}
		s.emitThrottled(id, snap)
	})

	w := bkt.NewWriter(progressCtx, dto.Key, s.chunkSize, UploadConcurrentParts)

	copied, copyErr := io.Copy(w, &ctxReader{ctx: ctx, r: f})
	if copied > bytesSent {
		bytesSent = copied
	}
	if copyErr != nil {
		_ = w.Close()
		s.finishFromErr(ctx, id, dto, bytesSent, copyErr)
		return
	}

	dto.Phase = "finalizing"
	dto.BytesTransferred = bytesSent
	s.emitNow(id, dto)

	if err := w.Close(); err != nil {
		s.finishFromErr(ctx, id, dto, bytesSent, err)
		return
	}

	s.finish(id, dto, "completed", "completed", bytesSent, "")
}

func (s *TransferService) runDownload(ctx context.Context, id uuid.UUID, client b2client.Client, dto TransferDTO) {
	if !s.acquireSlot(ctx) {
		s.finish(id, dto, "canceled", "canceled", 0, "canceled by user")
		return
	}
	defer func() { <-s.sem }()

	dto.Status = "active"
	dto.Phase = "downloading"
	s.emitNow(id, dto)

	bkt, err := client.Bucket(ctx, dto.Bucket)
	if err != nil {
		s.finishFromErr(ctx, id, dto, 0, err)
		return
	}

	reader, err := bkt.NewReader(ctx, dto.Key)
	if err != nil {
		s.finishFromErr(ctx, id, dto, 0, err)
		return
	}

	destDir := filepath.Dir(dto.LocalPath)
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		_ = reader.Close()
		s.finish(id, dto, "failed", "failed", 0, err.Error())
		return
	}

	tmpFile, err := os.CreateTemp(destDir, ".b2desktop-*.part")
	if err != nil {
		_ = reader.Close()
		s.finish(id, dto, "failed", "failed", 0, err.Error())
		return
	}
	tmpPath := tmpFile.Name()
	cleanupTemp := true
	defer func() {
		if cleanupTemp {
			_ = os.Remove(tmpPath)
		}
	}()

	var downloaded int64
	counting := &countingCtxReader{
		ctx: ctx,
		r:   reader,
		onRead: func(n int64) {
			downloaded += n
			snap := dto
			snap.BytesTransferred = downloaded
			s.emitThrottled(id, snap)
		},
	}

	if _, err := io.Copy(tmpFile, counting); err != nil {
		_ = reader.Close()
		_ = tmpFile.Close()
		s.finishFromErr(ctx, id, dto, downloaded, err)
		return
	}
	if err := reader.Close(); err != nil {
		_ = tmpFile.Close()
		s.finishFromErr(ctx, id, dto, downloaded, err)
		return
	}
	if err := tmpFile.Sync(); err != nil {
		_ = tmpFile.Close()
		s.finish(id, dto, "failed", "failed", downloaded, err.Error())
		return
	}
	if err := tmpFile.Close(); err != nil {
		s.finish(id, dto, "failed", "failed", downloaded, err.Error())
		return
	}
	if err := os.Rename(tmpPath, dto.LocalPath); err != nil {
		s.finish(id, dto, "failed", "failed", downloaded, err.Error())
		return
	}
	cleanupTemp = false

	dto.SizeBytes = downloaded
	s.finish(id, dto, "completed", "completed", downloaded, "")
}

func (s *TransferService) finishFromErr(ctx context.Context, id uuid.UUID, dto TransferDTO, bytesTransferred int64, err error) {
	if ctx.Err() != nil || errors.Is(err, context.Canceled) {
		s.finish(id, dto, "canceled", "canceled", bytesTransferred, "canceled by user")
		return
	}
	s.finish(id, dto, "failed", "failed", bytesTransferred, err.Error())
}

func (s *TransferService) finish(id uuid.UUID, dto TransferDTO, status, phase string, bytesTransferred int64, errMsg string) {
	dto.Status = status
	dto.Phase = phase
	dto.BytesTransferred = bytesTransferred
	dto.Error = errMsg
	dto.FinishedAt = time.Now().UnixMilli()

	// Persist terminal state; log and continue emitting event if DB went offline mid-session.
	if err := s.repo.MarkTerminal(context.Background(), id, status, bytesTransferred, errMsg); err != nil {
		slog.Warn("failed to persist terminal transfer state", "transfer_id", id, "status", status, "err", err)
	}

	if status == "completed" && s.indexer != nil {
		if acctID, err := uuid.Parse(dto.AccountID); err == nil {
			s.indexer.IndexTransferFile(context.Background(), acctID, dto.Bucket, dto.Key, dto.LocalPath, bytesTransferred)
		}
	}

	s.mu.Lock()
	delete(s.active, id)
	s.mu.Unlock()

	if s.emit != nil {
		s.emit(dto)
	}
}

func (s *TransferService) emitNow(id uuid.UUID, dto TransferDTO) {
	s.mu.Lock()
	if tr, ok := s.active[id]; ok {
		tr.dto = dto
		tr.lastEmit = time.Now()
	}
	s.mu.Unlock()
	if s.emit != nil {
		s.emit(dto)
	}
}

func (s *TransferService) emitThrottled(id uuid.UUID, dto TransferDTO) {
	now := time.Now()
	shouldEmit := false
	s.mu.Lock()
	if tr, ok := s.active[id]; ok {
		tr.dto = dto
		if now.Sub(tr.lastEmit) >= s.throttle {
			tr.lastEmit = now
			shouldEmit = true
		}
	}
	s.mu.Unlock()
	if shouldEmit && s.emit != nil {
		s.emit(dto)
	}
}

func transferFromDB(t db.Transfer, phase string) TransferDTO {
	var finishedAt int64
	if t.FinishedAt != nil {
		finishedAt = t.FinishedAt.UnixMilli()
	}
	return TransferDTO{
		ID:               t.ID.String(),
		AccountID:        t.AccountID.String(),
		Direction:        t.Direction,
		Bucket:           t.BucketName,
		Key:              t.ObjectKey,
		LocalPath:        t.LocalPath,
		Phase:            phase,
		Status:           t.Status,
		BytesTransferred: t.BytesTransferred,
		SizeBytes:        t.SizeBytes,
		Error:            t.ErrorMessage,
		StartedAt:        t.StartedAt.UnixMilli(),
		FinishedAt:       finishedAt,
	}
}

type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c *ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}

type countingCtxReader struct {
	ctx    context.Context
	r      io.Reader
	onRead func(int64)
}

func (c *countingCtxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := c.r.Read(p)
	if n > 0 && c.onRead != nil {
		c.onRead(int64(n))
	}
	return n, err
}
