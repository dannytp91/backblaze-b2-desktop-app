package b2svc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"strings"
	"sync"
	"time"

	"b2desktop/internal/b2client"
	"b2desktop/internal/db"
	"b2desktop/internal/tagging"

	"github.com/google/uuid"
)

const (
	maxDeepIndexScanFiles = 2000
	b2EgressRatePerGB     = 0.01
)

// DeepIndexEventEmitter publishes Tier 3 deep-index progress updates to the frontend.
type DeepIndexEventEmitter func(DeepIndexStatusDTO)

// DeepIndexPreflightDTO summarizes the estimated B2 Class B and egress impact before a Tier 3 scan.
type DeepIndexPreflightDTO struct {
	Bucket                      string  `json:"bucket"`
	Prefix                      string  `json:"prefix"`
	TotalObjects                int     `json:"totalObjects"`
	EligibleFiles               int     `json:"eligibleFiles"`
	SkippedFiles                int     `json:"skippedFiles"`
	TotalDownloadBytes          int64   `json:"totalDownloadBytes"`
	EstimatedClassBTransactions int     `json:"estimatedClassBTransactions"`
	EstimatedEgressCostUSD      float64 `json:"estimatedEgressCostUsd"`
	MaxFileSizeBytes            int64   `json:"maxFileSizeBytes"`
	Truncated                   bool    `json:"truncated"`
}

// DeepIndexStatusDTO reports live progress of an opt-in Tier 3 deep-index run.
type DeepIndexStatusDTO struct {
	Active          bool   `json:"active"`
	Bucket          string `json:"bucket"`
	Prefix          string `json:"prefix"`
	Status          string `json:"status"`
	ProcessedFiles  int    `json:"processedFiles"`
	TotalFiles      int    `json:"totalFiles"`
	IndexedFiles    int    `json:"indexedFiles"`
	DownloadedBytes int64  `json:"downloadedBytes"`
	TotalBytes      int64  `json:"totalBytes"`
	CurrentFile     string `json:"currentFile"`
	Error           string `json:"error"`
}

// SearchRepository is the persistence subset SearchService needs (satisfied by *db.SearchRepo).
type SearchRepository interface {
	UpsertFile(ctx context.Context, f db.IndexedFile, ruleTags []string) (db.IndexedFile, error)
	DeleteFile(ctx context.Context, accountID uuid.UUID, bucketName, objectKey string) error
	AddManualTag(ctx context.Context, fileIndexID uuid.UUID, tag string) error
	RemoveTag(ctx context.Context, fileIndexID uuid.UUID, tag string) error
	ListTags(ctx context.Context, accountID uuid.UUID) ([]db.TagCount, error)
	Search(ctx context.Context, q db.SearchQuery) ([]db.IndexedFile, error)
}

// FileIndexer hooks Tier 1 (browse) and Tier 2 (upload/download) events into files_index.
type FileIndexer interface {
	IndexListedItems(ctx context.Context, accountID uuid.UUID, bucket string, items []b2client.ObjectItem)
	IndexTransferFile(ctx context.Context, accountID uuid.UUID, bucket, key, localPath string, sizeBytes int64)
	RemoveIndexedFile(ctx context.Context, accountID uuid.UUID, bucket, key string)
}

// IndexedFileDTO is returned by SearchService.Search to the frontend.
type IndexedFileDTO struct {
	ID              string   `json:"id"`
	BucketName      string   `json:"bucketName"`
	ObjectKey       string   `json:"objectKey"`
	FileID          string   `json:"fileId"`
	ContentType     string   `json:"contentType"`
	SizeBytes       int64    `json:"sizeBytes"`
	UploadTimestamp int64    `json:"uploadTimestamp"`
	Tags            []string `json:"tags"`
	IndexedAt       int64    `json:"indexedAt"`
}

// TagCountDTO summarizes an available tag and how many indexed files match it.
type TagCountDTO struct {
	Tag   string `json:"tag"`
	Count int    `json:"count"`
}

// SearchService exposes PostgreSQL full-text search, tag management, and opt-in Tier 3 deep indexing.
type SearchService struct {
	repo    SearchRepository
	session SessionProvider
	tagger  tagging.Tagger
	emit    DeepIndexEventEmitter

	deepMu     sync.Mutex
	deepCancel context.CancelFunc
	deepStatus DeepIndexStatusDTO
	deepWg     sync.WaitGroup
}

func NewSearchService(repo SearchRepository, session SessionProvider, tagger tagging.Tagger, emit DeepIndexEventEmitter) *SearchService {
	if tagger == nil {
		tagger = tagging.NewRuleTagger()
	}
	return &SearchService{
		repo:       repo,
		session:    session,
		tagger:     tagger,
		emit:       emit,
		deepStatus: DeepIndexStatusDTO{Status: "idle"},
	}
}

// Search executes a full-text and/or tag-filtered query for the active account.
func (s *SearchService) Search(query, bucket string, tags []string, limit int) ([]IndexedFileDTO, error) {
	ctx := context.Background()
	acct, _, err := s.session.ActiveSession(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := s.repo.Search(ctx, db.SearchQuery{
		AccountID:  acct.ID,
		Query:      query,
		BucketName: bucket,
		Tags:       tags,
		Limit:      limit,
	})
	if err != nil {
		return nil, err
	}
	out := make([]IndexedFileDTO, 0, len(rows))
	for _, r := range rows {
		var uploadTS int64
		if r.UploadTimestamp != nil {
			uploadTS = r.UploadTimestamp.UnixMilli()
		}
		tagList := r.Tags
		if tagList == nil {
			tagList = []string{}
		}
		out = append(out, IndexedFileDTO{
			ID:              r.ID.String(),
			BucketName:      r.BucketName,
			ObjectKey:       r.ObjectKey,
			FileID:          r.FileID,
			ContentType:     r.ContentType,
			SizeBytes:       r.SizeBytes,
			UploadTimestamp: uploadTS,
			Tags:            tagList,
			IndexedAt:       r.IndexedAt.UnixMilli(),
		})
	}
	return out, nil
}

// ListTags returns all tags and file counts for the active account.
func (s *SearchService) ListTags() ([]TagCountDTO, error) {
	ctx := context.Background()
	acct, _, err := s.session.ActiveSession(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := s.repo.ListTags(ctx, acct.ID)
	if err != nil {
		return nil, err
	}
	out := make([]TagCountDTO, 0, len(rows))
	for _, r := range rows {
		out = append(out, TagCountDTO{Tag: r.Tag, Count: r.Count})
	}
	return out, nil
}

// AddTag attaches a manual tag to an indexed file.
func (s *SearchService) AddTag(fileIndexID, tag string) error {
	uid, err := uuid.Parse(strings.TrimSpace(fileIndexID))
	if err != nil {
		return fmt.Errorf("invalid file index id: %w", err)
	}
	tag = strings.TrimSpace(tag)
	if tag == "" {
		return errors.New("tag is required")
	}
	return s.repo.AddManualTag(context.Background(), uid, tag)
}

// RemoveTag deletes a tag from an indexed file.
func (s *SearchService) RemoveTag(fileIndexID, tag string) error {
	uid, err := uuid.Parse(strings.TrimSpace(fileIndexID))
	if err != nil {
		return fmt.Errorf("invalid file index id: %w", err)
	}
	return s.repo.RemoveTag(context.Background(), uid, tag)
}

// IndexListedItems performs best-effort Tier 1 metadata indexing during normal browsing (zero extra egress).
func (s *SearchService) IndexListedItems(ctx context.Context, accountID uuid.UUID, bucket string, items []b2client.ObjectItem) {
	for _, item := range items {
		if item.IsFolder {
			continue
		}
		var ts *time.Time
		if item.UploadTimestamp > 0 {
			t := time.UnixMilli(item.UploadTimestamp).UTC()
			ts = &t
		}
		ruleTags := s.tagger.Tag(item.Name, item.ContentType, item.Size)
		if _, err := s.repo.UpsertFile(ctx, db.IndexedFile{
			AccountID:       accountID,
			BucketName:      bucket,
			ObjectKey:       item.Name,
			FileID:          item.FileID,
			ContentType:     item.ContentType,
			SizeBytes:       item.Size,
			UploadTimestamp: ts,
		}, ruleTags); err != nil {
			slog.Warn("tier1 index upsert failed", "bucket", bucket, "key", item.Name, "err", err)
		}
	}
}

// IndexTransferFile performs best-effort Tier 2 text extraction + indexing after upload/download (zero extra egress).
func (s *SearchService) IndexTransferFile(ctx context.Context, accountID uuid.UUID, bucket, key, localPath string, sizeBytes int64) {
	extracted := tagging.ExtractTextIfSmall(localPath, tagging.MaxExtractBytes)
	ruleTags := s.tagger.Tag(key, "", sizeBytes)
	if _, err := s.repo.UpsertFile(ctx, db.IndexedFile{
		AccountID:     accountID,
		BucketName:    bucket,
		ObjectKey:     key,
		SizeBytes:     sizeBytes,
		ExtractedText: extracted,
	}, ruleTags); err != nil {
		slog.Warn("tier2 index upsert failed", "bucket", bucket, "key", key, "err", err)
	}
}

// RemoveIndexedFile removes a deleted object from files_index.
func (s *SearchService) RemoveIndexedFile(ctx context.Context, accountID uuid.UUID, bucket, key string) {
	if err := s.repo.DeleteFile(ctx, accountID, bucket, key); err != nil {
		slog.Warn("index delete failed", "bucket", bucket, "key", key, "err", err)
	}
}

// PreflightDeepIndex scans bucket/prefix metadata (zero object downloads) and estimates
// the B2 Class B transactions and egress cost for an opt-in Tier 3 deep-index run.
func (s *SearchService) PreflightDeepIndex(bucket, prefix string) (DeepIndexPreflightDTO, error) {
	bucket = strings.TrimSpace(bucket)
	prefix = strings.TrimSpace(prefix)
	if bucket == "" {
		return DeepIndexPreflightDTO{}, errors.New("bucket name is required")
	}
	ctx := context.Background()
	_, client, err := s.session.ActiveSession(ctx)
	if err != nil {
		return DeepIndexPreflightDTO{}, err
	}
	bkt, err := client.Bucket(ctx, bucket)
	if err != nil {
		return DeepIndexPreflightDTO{}, err
	}
	scan, err := scanPrefixObjects(ctx, bkt, prefix)
	if err != nil {
		return DeepIndexPreflightDTO{}, err
	}
	costUSD := (float64(scan.eligibleBytes) / 1e9) * b2EgressRatePerGB
	costUSD = math.Round(costUSD*10000) / 10000
	return DeepIndexPreflightDTO{
		Bucket:                      bucket,
		Prefix:                      prefix,
		TotalObjects:                scan.totalObjects,
		EligibleFiles:               len(scan.eligible),
		SkippedFiles:                scan.skipped,
		TotalDownloadBytes:          scan.eligibleBytes,
		EstimatedClassBTransactions: len(scan.eligible),
		EstimatedEgressCostUSD:      costUSD,
		MaxFileSizeBytes:            tagging.MaxDeepIndexFileSize,
		Truncated:                   scan.truncated,
	}, nil
}

// StartDeepIndex begins an opt-in, cancellable Tier 3 content indexing job for bucket/prefix.
func (s *SearchService) StartDeepIndex(bucket, prefix string) (DeepIndexStatusDTO, error) {
	bucket = strings.TrimSpace(bucket)
	prefix = strings.TrimSpace(prefix)
	if bucket == "" {
		return DeepIndexStatusDTO{}, errors.New("bucket name is required")
	}

	s.deepMu.Lock()
	if s.deepStatus.Active {
		s.deepMu.Unlock()
		return DeepIndexStatusDTO{}, errors.New("deep index is already running")
	}
	s.deepMu.Unlock()

	ctx := context.Background()
	acct, client, err := s.session.ActiveSession(ctx)
	if err != nil {
		return DeepIndexStatusDTO{}, err
	}
	bkt, err := client.Bucket(ctx, bucket)
	if err != nil {
		return DeepIndexStatusDTO{}, err
	}
	scan, err := scanPrefixObjects(ctx, bkt, prefix)
	if err != nil {
		return DeepIndexStatusDTO{}, err
	}

	if len(scan.eligible) == 0 {
		done := DeepIndexStatusDTO{
			Active:     false,
			Bucket:     bucket,
			Prefix:     prefix,
			Status:     "completed",
			TotalFiles: 0,
		}
		s.deepMu.Lock()
		s.deepStatus = done
		s.deepMu.Unlock()
		s.emitDeepStatus(done)
		return done, nil
	}

	runCtx, cancel := context.WithCancel(context.Background())
	initial := DeepIndexStatusDTO{
		Active:     true,
		Bucket:     bucket,
		Prefix:     prefix,
		Status:     "running",
		TotalFiles: len(scan.eligible),
		TotalBytes: scan.eligibleBytes,
	}
	s.deepMu.Lock()
	if s.deepStatus.Active {
		s.deepMu.Unlock()
		cancel()
		return DeepIndexStatusDTO{}, errors.New("deep index is already running")
	}
	s.deepCancel = cancel
	s.deepStatus = initial
	s.deepWg.Add(1)
	s.deepMu.Unlock()

	s.emitDeepStatus(initial)

	go s.runDeepIndex(runCtx, acct.ID, bucket, bkt, scan.eligible)
	return initial, nil
}

// CancelDeepIndex cancels an active Tier 3 deep-index run.
func (s *SearchService) CancelDeepIndex() error {
	s.deepMu.Lock()
	cancel := s.deepCancel
	s.deepMu.Unlock()
	if cancel != nil {
		cancel()
	}
	return nil
}

// GetDeepIndexStatus returns the latest Tier 3 deep-index status snapshot.
func (s *SearchService) GetDeepIndexStatus() DeepIndexStatusDTO {
	s.deepMu.Lock()
	defer s.deepMu.Unlock()
	return s.deepStatus
}

// Shutdown cancels any active deep-index worker and waits for it to exit.
func (s *SearchService) Shutdown() {
	_ = s.CancelDeepIndex()
	s.deepWg.Wait()
}

func (s *SearchService) runDeepIndex(ctx context.Context, accountID uuid.UUID, bucket string, bkt b2client.Bucket, items []b2client.ObjectItem) {
	defer s.deepWg.Done()

	lastEmit := time.Now()
	var processed, indexed int
	var downloaded int64

	for _, item := range items {
		if ctx.Err() != nil {
			s.finishDeepIndex("canceled", processed, indexed, downloaded, "", "")
			return
		}

		s.updateDeepProgress(processed, indexed, downloaded, item.Name, &lastEmit, false)

		rc, err := bkt.NewReader(ctx, item.Name)
		if err != nil {
			if ctx.Err() != nil {
				s.finishDeepIndex("canceled", processed, indexed, downloaded, "", "")
				return
			}
			slog.Warn("tier3 deep index download failed", "bucket", bucket, "key", item.Name, "err", err)
			processed++
			continue
		}
		data, readErr := io.ReadAll(io.LimitReader(rc, tagging.MaxDeepIndexFileSize))
		_ = rc.Close()
		if readErr != nil {
			if ctx.Err() != nil {
				s.finishDeepIndex("canceled", processed, indexed, downloaded, "", "")
				return
			}
			slog.Warn("tier3 deep index read failed", "bucket", bucket, "key", item.Name, "err", readErr)
			processed++
			continue
		}

		downloaded += int64(len(data))
		extracted := tagging.ExtractContentFromBytes(item.Name, data, tagging.MaxExtractBytes)
		ruleTags := s.tagger.Tag(item.Name, item.ContentType, item.Size)
		var ts *time.Time
		if item.UploadTimestamp > 0 {
			t := time.UnixMilli(item.UploadTimestamp).UTC()
			ts = &t
		}
		if _, err := s.repo.UpsertFile(ctx, db.IndexedFile{
			AccountID:       accountID,
			BucketName:      bucket,
			ObjectKey:       item.Name,
			FileID:          item.FileID,
			ContentType:     item.ContentType,
			SizeBytes:       item.Size,
			UploadTimestamp: ts,
			ExtractedText:   extracted,
		}, ruleTags); err != nil {
			slog.Warn("tier3 deep index upsert failed", "bucket", bucket, "key", item.Name, "err", err)
		} else {
			indexed++
		}
		processed++
		s.updateDeepProgress(processed, indexed, downloaded, item.Name, &lastEmit, false)
	}

	s.finishDeepIndex("completed", processed, indexed, downloaded, "", "")
}

func (s *SearchService) updateDeepProgress(processed, indexed int, downloaded int64, currentFile string, lastEmit *time.Time, force bool) {
	s.deepMu.Lock()
	s.deepStatus.ProcessedFiles = processed
	s.deepStatus.IndexedFiles = indexed
	s.deepStatus.DownloadedBytes = downloaded
	s.deepStatus.CurrentFile = currentFile
	snap := s.deepStatus
	s.deepMu.Unlock()

	if force || time.Since(*lastEmit) >= 250*time.Millisecond {
		*lastEmit = time.Now()
		s.emitDeepStatus(snap)
	}
}

func (s *SearchService) finishDeepIndex(status string, processed, indexed int, downloaded int64, currentFile, errMsg string) {
	s.deepMu.Lock()
	s.deepCancel = nil
	s.deepStatus.Active = false
	s.deepStatus.Status = status
	s.deepStatus.ProcessedFiles = processed
	s.deepStatus.IndexedFiles = indexed
	s.deepStatus.DownloadedBytes = downloaded
	s.deepStatus.CurrentFile = currentFile
	s.deepStatus.Error = errMsg
	snap := s.deepStatus
	s.deepMu.Unlock()
	s.emitDeepStatus(snap)
}

func (s *SearchService) emitDeepStatus(dto DeepIndexStatusDTO) {
	if s.emit != nil {
		s.emit(dto)
	}
}

type prefixScanResult struct {
	totalObjects  int
	eligible      []b2client.ObjectItem
	eligibleBytes int64
	skipped       int
	truncated     bool
}

func scanPrefixObjects(ctx context.Context, bkt b2client.Bucket, prefix string) (prefixScanResult, error) {
	var res prefixScanResult
	queue := []string{prefix}
	visited := map[string]bool{prefix: true}

	for len(queue) > 0 {
		curPrefix := queue[0]
		queue = queue[1:]

		cursor := ""
		for {
			page, err := bkt.ListObjects(ctx, curPrefix, cursor, 1000)
			if err != nil {
				return prefixScanResult{}, err
			}
			for _, item := range page.Items {
				if item.IsFolder {
					if !visited[item.Name] {
						visited[item.Name] = true
						queue = append(queue, item.Name)
					}
					continue
				}
				res.totalObjects++
				if tagging.IsDeepIndexable(item.Name) && item.Size >= 0 && item.Size <= tagging.MaxDeepIndexFileSize {
					res.eligible = append(res.eligible, item)
					res.eligibleBytes += item.Size
				} else {
					res.skipped++
				}
				if res.totalObjects >= maxDeepIndexScanFiles {
					res.truncated = true
					return res, nil
				}
			}
			if page.NextCursor == "" {
				break
			}
			cursor = page.NextCursor
		}
	}
	return res, nil
}
