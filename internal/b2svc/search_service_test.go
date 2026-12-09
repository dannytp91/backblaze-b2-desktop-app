package b2svc

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"b2desktop/internal/b2client"
	"b2desktop/internal/creds"
	"b2desktop/internal/db"
	"b2desktop/internal/tagging"

	"github.com/google/uuid"
)

type memSearchRepo struct {
	mu    sync.Mutex
	files map[string]db.IndexedFile
	tags  map[uuid.UUID]map[string]string // fileID -> tag -> source
}

func newMemSearchRepo() *memSearchRepo {
	return &memSearchRepo{
		files: make(map[string]db.IndexedFile),
		tags:  make(map[uuid.UUID]map[string]string),
	}
}

func (m *memSearchRepo) key(accountID uuid.UUID, bucket, objectKey string) string {
	return accountID.String() + "|" + bucket + "|" + objectKey
}

func (m *memSearchRepo) UpsertFile(_ context.Context, f db.IndexedFile, ruleTags []string) (db.IndexedFile, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := m.key(f.AccountID, f.BucketName, f.ObjectKey)
	if existing, ok := m.files[k]; ok {
		f.ID = existing.ID
		if f.ExtractedText == "" {
			f.ExtractedText = existing.ExtractedText
		}
	} else if f.ID == uuid.Nil {
		f.ID = uuid.New()
	}
	m.files[k] = f

	if m.tags[f.ID] == nil {
		m.tags[f.ID] = make(map[string]string)
	}
	for tag, src := range m.tags[f.ID] {
		if src == "rule" {
			delete(m.tags[f.ID], tag)
		}
	}
	for _, t := range ruleTags {
		if _, exists := m.tags[f.ID][t]; !exists {
			m.tags[f.ID][t] = "rule"
		}
	}
	return f, nil
}

func (m *memSearchRepo) DeleteFile(_ context.Context, accountID uuid.UUID, bucketName, objectKey string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := m.key(accountID, bucketName, objectKey)
	if existing, ok := m.files[k]; ok {
		delete(m.tags, existing.ID)
		delete(m.files, k)
	}
	return nil
}

func (m *memSearchRepo) AddManualTag(_ context.Context, fileIndexID uuid.UUID, tag string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.tags[fileIndexID] == nil {
		m.tags[fileIndexID] = make(map[string]string)
	}
	m.tags[fileIndexID][strings.ToLower(strings.TrimSpace(tag))] = "manual"
	return nil
}

func (m *memSearchRepo) RemoveTag(_ context.Context, fileIndexID uuid.UUID, tag string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.tags[fileIndexID], strings.ToLower(strings.TrimSpace(tag)))
	return nil
}

func (m *memSearchRepo) ListTags(_ context.Context, accountID uuid.UUID) ([]db.TagCount, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	counts := make(map[string]int)
	for _, f := range m.files {
		if f.AccountID != accountID {
			continue
		}
		for tag := range m.tags[f.ID] {
			counts[tag]++
		}
	}
	var out []db.TagCount
	for tag, cnt := range counts {
		out = append(out, db.TagCount{Tag: tag, Count: cnt})
	}
	return out, nil
}

func (m *memSearchRepo) Search(_ context.Context, q db.SearchQuery) ([]db.IndexedFile, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []db.IndexedFile
	ql := strings.ToLower(strings.TrimSpace(q.Query))
	for _, f := range m.files {
		if f.AccountID != q.AccountID {
			continue
		}
		if q.BucketName != "" && f.BucketName != q.BucketName {
			continue
		}
		if ql != "" && !strings.Contains(strings.ToLower(f.ObjectKey+" "+f.ExtractedText), ql) {
			continue
		}
		matchedAllTags := true
		for _, wantTag := range q.Tags {
			if _, ok := m.tags[f.ID][strings.ToLower(wantTag)]; !ok {
				matchedAllTags = false
				break
			}
		}
		if !matchedAllTags {
			continue
		}
		var tagSlice []string
		for tag := range m.tags[f.ID] {
			tagSlice = append(tagSlice, tag)
		}
		f.Tags = tagSlice
		out = append(out, f)
	}
	return out, nil
}

func TestSearchService_Tier1Tier2AndManualTags(t *testing.T) {
	acctRepo := newMemAccountRepo()
	credStore := creds.NewMemoryStore()
	factory := b2client.NewFakeFactory()
	fc := b2client.NewFakeClient()
	bkt := fc.AddBucket("docs", "allPrivate")
	bkt.PutObject(b2client.FakeObject{Name: "2026/notes.md", FileID: "fid-1", ContentType: "text/markdown", Data: []byte("hi")})
	factory.Register("key-1234", "sec", fc)

	auth := NewAuthService(acctRepo, credStore, factory)
	if _, err := auth.AddAccount(AddAccountRequest{Label: "Std", KeyID: "key-1234", AppKey: "sec"}); err != nil {
		t.Fatalf("AddAccount: %v", err)
	}

	searchRepo := newMemSearchRepo()
	searchSvc := NewSearchService(searchRepo, auth, tagging.NewRuleTagger(), nil)

	// Tier 1 indexing via FileService.ListObjects.
	fileSvc := NewFileService(auth)
	fileSvc.SetIndexer(searchSvc)
	if _, err := fileSvc.ListObjects("docs", "", "", 50); err != nil {
		t.Fatalf("ListObjects: %v", err)
	}
	if _, err := fileSvc.ListObjects("docs", "2026/", "", 50); err != nil {
		t.Fatalf("ListObjects(2026/): %v", err)
	}

	results, err := searchSvc.Search("notes", "", []string{"document"}, 50)
	if err != nil || len(results) != 1 {
		t.Fatalf("Search after Tier 1 = %+v, err=%v", results, err)
	}

	// Tier 2 indexing extracts text from local file.
	tmpFile := filepath.Join(t.TempDir(), "notes.md")
	if err := os.WriteFile(tmpFile, []byte("secret quarterly roadmap"), 0o600); err != nil {
		t.Fatalf("write tmp: %v", err)
	}
	acct, _, _ := auth.ActiveSession(context.Background())
	searchSvc.IndexTransferFile(context.Background(), acct.ID, "docs", "2026/notes.md", tmpFile, 24)

	byText, err := searchSvc.Search("roadmap", "", nil, 50)
	if err != nil || len(byText) != 1 {
		t.Fatalf("Search after Tier 2 = %+v, err=%v", byText, err)
	}

	// Manual tag add/remove.
	if err := searchSvc.AddTag(byText[0].ID, "priority"); err != nil {
		t.Fatalf("AddTag: %v", err)
	}
	byTag, err := searchSvc.Search("", "", []string{"priority"}, 50)
	if err != nil || len(byTag) != 1 {
		t.Fatalf("Search by manual tag = %+v, err=%v", byTag, err)
	}
	if err := searchSvc.RemoveTag(byText[0].ID, "priority"); err != nil {
		t.Fatalf("RemoveTag: %v", err)
	}
	afterRemove, _ := searchSvc.Search("", "", []string{"priority"}, 50)
	if len(afterRemove) != 0 {
		t.Fatalf("expected 0 results after RemoveTag, got %d", len(afterRemove))
	}
}

func TestSearchService_Tier3DeepIndexPreflightAndRun(t *testing.T) {
	acctRepo := newMemAccountRepo()
	credStore := creds.NewMemoryStore()
	factory := b2client.NewFakeFactory()
	fc := b2client.NewFakeClient()
	bkt := fc.AddBucket("archive", "allPrivate")
	bkt.PutObject(b2client.FakeObject{
		Name:        "2026/finance/q1.txt",
		FileID:      "fid-txt",
		ContentType: "text/plain",
		Data:        []byte("backblaze deep index verification phrase"),
	})
	bkt.PutObject(b2client.FakeObject{
		Name:        "2026/media/movie.mp4",
		FileID:      "fid-mp4",
		ContentType: "video/mp4",
		Data:        []byte("binary-video-bytes"),
	})
	factory.Register("key-tier3", "sec", fc)

	auth := NewAuthService(acctRepo, credStore, factory)
	if _, err := auth.AddAccount(AddAccountRequest{Label: "T3", KeyID: "key-tier3", AppKey: "sec"}); err != nil {
		t.Fatalf("AddAccount: %v", err)
	}

	var mu sync.Mutex
	var events []DeepIndexStatusDTO
	doneCh := make(chan DeepIndexStatusDTO, 1)

	searchRepo := newMemSearchRepo()
	searchSvc := NewSearchService(searchRepo, auth, tagging.NewRuleTagger(), func(dto DeepIndexStatusDTO) {
		mu.Lock()
		events = append(events, dto)
		mu.Unlock()
		if !dto.Active && dto.Status == "completed" {
			select {
			case doneCh <- dto:
			default:
			}
		}
	})
	defer searchSvc.Shutdown()

	pre, err := searchSvc.PreflightDeepIndex("archive", "2026/")
	if err != nil {
		t.Fatalf("PreflightDeepIndex: %v", err)
	}
	if pre.TotalObjects != 2 || pre.EligibleFiles != 1 || pre.SkippedFiles != 1 {
		t.Fatalf("unexpected preflight counts: %+v", pre)
	}
	if pre.EstimatedClassBTransactions != 1 || pre.TotalDownloadBytes != int64(len("backblaze deep index verification phrase")) {
		t.Fatalf("unexpected preflight cost/bytes: %+v", pre)
	}

	started, err := searchSvc.StartDeepIndex("archive", "2026/")
	if err != nil {
		t.Fatalf("StartDeepIndex: %v", err)
	}
	if !started.Active || started.TotalFiles != 1 {
		t.Fatalf("unexpected start status: %+v", started)
	}

	final := <-doneCh
	if final.IndexedFiles != 1 || final.ProcessedFiles != 1 {
		t.Fatalf("unexpected final status: %+v", final)
	}

	// Verify extracted text is now searchable.
	hits, err := searchSvc.Search("verification phrase", "archive", nil, 50)
	if err != nil || len(hits) != 1 || hits[0].ObjectKey != "2026/finance/q1.txt" {
		t.Fatalf("Search after Tier 3 = %+v, err=%v", hits, err)
	}
}
