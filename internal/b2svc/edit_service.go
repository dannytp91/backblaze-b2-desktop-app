package b2svc

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"b2desktop/internal/b2client"

	"github.com/google/uuid"
)

// ErrRemoteConflict is returned by ReuploadEdited when the remote B2 FileID changed since download.
var ErrRemoteConflict = errors.New("remote file changed since download (fileID mismatch); confirm overwrite to proceed")

const (
	defaultEditPollInterval = 1 * time.Second
	editTempDirPrefix       = "b2desktop-edit-"
)

// FileOpener launches a local file in the OS default external application.
type FileOpener interface {
	Open(localPath string) error
}

type osFileOpener struct{}

func (osFileOpener) Open(localPath string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", localPath)
	case "windows":
		cmd = exec.Command("cmd", "/c", "start", "", localPath)
	default:
		cmd = exec.Command("xdg-open", localPath)
	}
	return cmd.Start()
}

// EditEventEmitter emits edit:changed events to the Wails frontend.
type EditEventEmitter func(EditSessionDTO)

// EditSessionDTO describes an active local external-editor session for a B2 object.
type EditSessionDTO struct {
	ID             string `json:"id"`
	AccountID      string `json:"accountId"`
	Bucket         string `json:"bucket"`
	ObjectKey      string `json:"objectKey"`
	OriginalFileID string `json:"originalFileId"`
	OriginalSHA1   string `json:"originalSha1"`
	CurrentSHA1    string `json:"currentSha1"`
	LocalPath      string `json:"localPath"`
	Dirty          bool   `json:"dirty"`
	Status         string `json:"status"` // "editing" | "modified" | "uploading" | "synced" | "closed"
	Error          string `json:"error"`
}

type editSession struct {
	accountID uuid.UUID
	client    b2client.Client
	tempDir   string
	cancel    context.CancelFunc
	lastMod   time.Time
	lastSize  int64
	dto       EditSessionDTO
}

// EditService manages external-editor workflows: download to temp dir, watch SHA1 changes,
// and re-upload with remote FileID conflict protection.
type EditService struct {
	session      SessionProvider
	opener       FileOpener
	emit         EditEventEmitter
	indexer      FileIndexer
	pollInterval time.Duration
	tempRoot     string

	wg       sync.WaitGroup
	mu       sync.Mutex
	sessions map[string]*editSession
}

func NewEditService(session SessionProvider, opener FileOpener, emit EditEventEmitter) *EditService {
	if opener == nil {
		opener = osFileOpener{}
	}
	return &EditService{
		session:      session,
		opener:       opener,
		emit:         emit,
		pollInterval: defaultEditPollInterval,
		tempRoot:     os.TempDir(),
		sessions:     make(map[string]*editSession),
	}
}

// CleanupOrphanedTempDirs removes leftover b2desktop-edit-* directories whose owner process is no longer alive.
func (s *EditService) CleanupOrphanedTempDirs() {
	entries, err := os.ReadDir(s.tempRoot)
	if err != nil {
		return
	}
	s.mu.Lock()
	activeDirs := make(map[string]bool, len(s.sessions))
	for _, sess := range s.sessions {
		activeDirs[sess.tempDir] = true
	}
	s.mu.Unlock()

	for _, entry := range entries {
		if !entry.IsDir() || !strings.HasPrefix(entry.Name(), editTempDirPrefix) {
			continue
		}
		if pid, ok := parseEditTempDirPID(entry.Name()); ok && processAlive(pid) {
			continue
		}
		fullPath := filepath.Join(s.tempRoot, entry.Name())
		if activeDirs[fullPath] {
			continue
		}
		_ = os.RemoveAll(fullPath)
	}
}

func parseEditTempDirPID(name string) (int, bool) {
	rest, ok := strings.CutPrefix(name, editTempDirPrefix+"pid")
	if !ok {
		return 0, false
	}
	pidStr, _, ok := strings.Cut(rest, "-")
	if !ok {
		return 0, false
	}
	pid, err := strconv.Atoi(pidStr)
	if err != nil || pid <= 0 {
		return 0, false
	}
	return pid, true
}

// SetIndexer attaches an optional Tier 2 indexer invoked after a successful re-upload.
func (s *EditService) SetIndexer(indexer FileIndexer) {
	s.indexer = indexer
}

// OpenForEdit downloads bucket/key to a temporary file, launches the external editor,
// and watches the temp file for local modifications.
func (s *EditService) OpenForEdit(bucket, key, fileID string) (EditSessionDTO, error) {
	bucket = strings.TrimSpace(bucket)
	key = strings.TrimSpace(key)
	fileID = strings.TrimSpace(fileID)
	if bucket == "" || key == "" {
		return EditSessionDTO{}, errors.New("bucket and object key are required")
	}

	ctx := context.Background()
	acct, _, err := s.session.ActiveSession(ctx)
	if err != nil {
		return EditSessionDTO{}, err
	}
	client, err := s.session.ClientForAccount(ctx, acct.ID)
	if err != nil {
		return EditSessionDTO{}, err
	}
	bkt, err := client.Bucket(ctx, bucket)
	if err != nil {
		return EditSessionDTO{}, err
	}
	reader, err := bkt.NewReader(ctx, key)
	if err != nil {
		return EditSessionDTO{}, err
	}
	defer reader.Close()

	id := uuid.NewString()
	tempDir, err := os.MkdirTemp(s.tempRoot, fmt.Sprintf("%spid%d-%s-", editTempDirPrefix, os.Getpid(), id))
	if err != nil {
		return EditSessionDTO{}, fmt.Errorf("create temp edit dir: %w", err)
	}
	cleanupDir := true
	defer func() {
		if cleanupDir {
			_ = os.RemoveAll(tempDir)
		}
	}()

	safeName := filepath.Base(path.Base(key))
	if safeName == "" || safeName == "." || safeName == "/" {
		safeName = "object"
	}
	localPath := filepath.Join(tempDir, safeName)

	f, err := os.OpenFile(localPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return EditSessionDTO{}, fmt.Errorf("create temp edit file: %w", err)
	}
	hasher := sha1.New()
	if _, err := io.Copy(io.MultiWriter(f, hasher), reader); err != nil {
		_ = f.Close()
		return EditSessionDTO{}, fmt.Errorf("download for edit: %w", err)
	}
	if err := f.Close(); err != nil {
		return EditSessionDTO{}, fmt.Errorf("close temp edit file: %w", err)
	}

	stat, err := os.Stat(localPath)
	if err != nil {
		return EditSessionDTO{}, err
	}
	initialSHA1 := hex.EncodeToString(hasher.Sum(nil))

	if err := s.opener.Open(localPath); err != nil {
		return EditSessionDTO{}, fmt.Errorf("open external editor: %w", err)
	}

	watchCtx, cancel := context.WithCancel(context.Background())
	dto := EditSessionDTO{
		ID:             id,
		AccountID:      acct.ID.String(),
		Bucket:         bucket,
		ObjectKey:      key,
		OriginalFileID: fileID,
		OriginalSHA1:   initialSHA1,
		CurrentSHA1:    initialSHA1,
		LocalPath:      localPath,
		Dirty:          false,
		Status:         "editing",
	}

	s.mu.Lock()
	s.sessions[id] = &editSession{
		accountID: acct.ID,
		client:    client,
		tempDir:   tempDir,
		cancel:    cancel,
		lastMod:   stat.ModTime(),
		lastSize:  stat.Size(),
		dto:       dto,
	}
	s.mu.Unlock()
	cleanupDir = false

	s.emitDTO(dto)

	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		s.watchLoop(watchCtx, id)
	}()

	return dto, nil
}

// ReuploadEdited uploads the locally modified file back to B2.
// If the remote FileID changed since OpenForEdit and force is false, returns ErrRemoteConflict.
func (s *EditService) ReuploadEdited(sessionID string, force bool) (EditSessionDTO, error) {
	s.mu.Lock()
	sess, ok := s.sessions[sessionID]
	if !ok {
		s.mu.Unlock()
		return EditSessionDTO{}, errors.New("edit session not found")
	}
	client := sess.client
	acctID := sess.accountID
	dto := sess.dto
	s.mu.Unlock()

	ctx := context.Background()
	bkt, err := client.Bucket(ctx, dto.Bucket)
	if err != nil {
		return EditSessionDTO{}, err
	}

	if dto.OriginalFileID != "" && !force {
		remoteID, checkErr := lookupLatestFileID(ctx, bkt, dto.ObjectKey)
		if checkErr == nil && remoteID != "" && remoteID != dto.OriginalFileID {
			return EditSessionDTO{}, ErrRemoteConflict
		}
	}

	newSHA1, sizeBytes, err := hashFileSHA1(dto.LocalPath)
	if err != nil {
		return EditSessionDTO{}, fmt.Errorf("read modified file: %w", err)
	}

	s.updateDTO(sessionID, func(d *EditSessionDTO) {
		d.Status = "uploading"
		d.Error = ""
	})

	f, err := os.Open(dto.LocalPath)
	if err != nil {
		return EditSessionDTO{}, err
	}
	defer f.Close()

	w := bkt.NewWriter(ctx, dto.ObjectKey, UploadChunkSize, UploadConcurrentParts)
	if _, err := io.Copy(w, f); err != nil {
		_ = w.Close()
		s.updateDTO(sessionID, func(d *EditSessionDTO) {
			d.Status = "modified"
			d.Error = err.Error()
		})
		return EditSessionDTO{}, err
	}
	if err := w.Close(); err != nil {
		s.updateDTO(sessionID, func(d *EditSessionDTO) {
			d.Status = "modified"
			d.Error = err.Error()
		})
		return EditSessionDTO{}, err
	}

	// Best-effort refresh of the new remote FileID so subsequent edits track the new version.
	newFileID, _ := lookupLatestFileID(ctx, bkt, dto.ObjectKey)
	if s.indexer != nil {
		s.indexer.IndexTransferFile(ctx, acctID, dto.Bucket, dto.ObjectKey, dto.LocalPath, sizeBytes)
	}

	updated := s.updateDTO(sessionID, func(d *EditSessionDTO) {
		if newFileID != "" {
			d.OriginalFileID = newFileID
		}
		d.OriginalSHA1 = newSHA1
		d.CurrentSHA1 = newSHA1
		d.Dirty = false
		d.Status = "synced"
		d.Error = ""
	})
	return updated, nil
}

// CloseEditSession stops watching the temp file and deletes the temporary directory.
func (s *EditService) CloseEditSession(sessionID string) error {
	s.mu.Lock()
	sess, ok := s.sessions[sessionID]
	if ok {
		delete(s.sessions, sessionID)
	}
	s.mu.Unlock()
	if !ok {
		return nil
	}
	sess.cancel()
	_ = os.RemoveAll(sess.tempDir)
	closed := sess.dto
	closed.Status = "closed"
	closed.Dirty = false
	s.emitDTO(closed)
	return nil
}

// ListEditSessions returns all currently active external edit sessions.
func (s *EditService) ListEditSessions() []EditSessionDTO {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]EditSessionDTO, 0, len(s.sessions))
	for _, sess := range s.sessions {
		out = append(out, sess.dto)
	}
	return out
}

// Shutdown stops all file watchers and removes temporary edit directories.
func (s *EditService) Shutdown() {
	s.mu.Lock()
	dirs := make([]string, 0, len(s.sessions))
	for id, sess := range s.sessions {
		sess.cancel()
		dirs = append(dirs, sess.tempDir)
		delete(s.sessions, id)
	}
	s.mu.Unlock()
	s.wg.Wait()
	for _, dir := range dirs {
		_ = os.RemoveAll(dir)
	}
}

func (s *EditService) watchLoop(ctx context.Context, id string) {
	ticker := time.NewTicker(s.pollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.checkSession(id)
		}
	}
}

func (s *EditService) checkSession(id string) {
	s.mu.Lock()
	sess, ok := s.sessions[id]
	if !ok {
		s.mu.Unlock()
		return
	}
	localPath := sess.dto.LocalPath
	lastMod := sess.lastMod
	lastSize := sess.lastSize
	s.mu.Unlock()

	stat, err := os.Stat(localPath)
	if err != nil {
		return
	}
	if stat.ModTime().Equal(lastMod) && stat.Size() == lastSize {
		return
	}

	sum, _, err := hashFileSHA1(localPath)
	if err != nil {
		return
	}

	var toEmit *EditSessionDTO
	s.mu.Lock()
	if sess, ok := s.sessions[id]; ok {
		sess.lastMod = stat.ModTime()
		sess.lastSize = stat.Size()
		dirty := sum != sess.dto.OriginalSHA1
		if sum != sess.dto.CurrentSHA1 || dirty != sess.dto.Dirty {
			sess.dto.CurrentSHA1 = sum
			sess.dto.Dirty = dirty
			if dirty {
				sess.dto.Status = "modified"
			} else if sess.dto.Status == "modified" {
				sess.dto.Status = "editing"
			}
			cp := sess.dto
			toEmit = &cp
		}
	}
	s.mu.Unlock()

	if toEmit != nil {
		s.emitDTO(*toEmit)
	}
}

func (s *EditService) updateDTO(id string, mutate func(*EditSessionDTO)) EditSessionDTO {
	s.mu.Lock()
	sess, ok := s.sessions[id]
	if !ok {
		s.mu.Unlock()
		return EditSessionDTO{}
	}
	mutate(&sess.dto)
	cp := sess.dto
	s.mu.Unlock()
	s.emitDTO(cp)
	return cp
}

func (s *EditService) emitDTO(dto EditSessionDTO) {
	if s.emit != nil {
		s.emit(dto)
	}
}

func hashFileSHA1(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha1.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

func lookupLatestFileID(ctx context.Context, bkt b2client.Bucket, key string) (string, error) {
	res, err := bkt.ListObjects(ctx, key, "", 10)
	if err != nil {
		return "", err
	}
	for _, item := range res.Items {
		if !item.IsFolder && item.Name == key {
			return item.FileID, nil
		}
	}
	return "", nil
}
