package b2client

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/Backblaze/blazer/b2"
	"github.com/google/uuid"
)

// ErrPermissionDenied is returned (or matched) when a B2 key lacks capability for an operation.
var ErrPermissionDenied = errors.New("b2 permission denied")

// BucketInfo is the JSON-friendly summary of a Backblaze B2 bucket.
type BucketInfo struct {
	Name string `json:"name"`
	ID   string `json:"id"`
	Type string `json:"type"`
}

// LifecycleRule configures automatic hiding, deletion, or unfinished large-file cancellation.
type LifecycleRule struct {
	Prefix                      string `json:"prefix"`
	DaysNewUntilHidden          int    `json:"daysNewUntilHidden"`
	DaysHiddenUntilDeleted      int    `json:"daysHiddenUntilDeleted"`
	DaysUnfinishedUntilCanceled int    `json:"daysUnfinishedUntilCanceled"`
}

// CORSRule configures cross-origin access for a B2 bucket.
type CORSRule struct {
	Name              string   `json:"name"`
	AllowedOrigins    []string `json:"allowedOrigins"`
	AllowedHeaders    []string `json:"allowedHeaders"`
	AllowedOperations []string `json:"allowedOperations"`
	ExposeHeaders     []string `json:"exposeHeaders"`
	MaxAgeSeconds     int      `json:"maxAgeSeconds"`
}

// BucketRules bundles a bucket's lifecycle and CORS rules.
type BucketRules struct {
	LifecycleRules []LifecycleRule `json:"lifecycleRules"`
	CORSRules      []CORSRule      `json:"corsRules"`
}

// AppKeyInfo is a JSON-friendly representation of a Backblaze B2 application key.
// Secret is only populated immediately upon CreateKey.
type AppKeyInfo struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Capabilities []string `json:"capabilities"`
	BucketIDs    []string `json:"bucketIds"`
	Prefix       string   `json:"prefix"`
	Expires      int64    `json:"expires"`
	Secret       string   `json:"secret,omitempty"`
}

// CreateKeyOptions configures a new B2 application key.
type CreateKeyOptions struct {
	Name         string   `json:"name"`
	Capabilities []string `json:"capabilities"`
	BucketIDs    []string `json:"bucketIds"`
	Prefix       string   `json:"prefix"`
	ValidSeconds int64    `json:"validSeconds"`
}

// ObjectItem represents either a synthetic folder prefix or a file object in a bucket listing.
type ObjectItem struct {
	Name            string `json:"name"`
	FileID          string `json:"fileId"`
	ContentType     string `json:"contentType"`
	Size            int64  `json:"size"`
	UploadTimestamp int64  `json:"uploadTimestamp"`
	IsFolder        bool   `json:"isFolder"`
}

// ObjectVersion represents a single historical or active version (including hide markers) of a key.
type ObjectVersion struct {
	Name            string            `json:"name"`
	FileID          string            `json:"fileId"`
	ContentType     string            `json:"contentType"`
	Size            int64             `json:"size"`
	UploadTimestamp int64             `json:"uploadTimestamp"`
	Action          string            `json:"action"` // "upload", "hide", "start", "unknown"
	IsLatest        bool              `json:"isLatest"`
	FileInfo        map[string]string `json:"fileInfo,omitempty"`
	SSEMode         string            `json:"sseMode,omitempty"`
}

// ListResult holds one page of prefix listing results.
type ListResult struct {
	Items      []ObjectItem `json:"items"`
	NextCursor string       `json:"nextCursor"`
}

// DownloadURLResult holds a public or signed B2 download URL.
type DownloadURLResult struct {
	URL        string `json:"url"`
	ExpiresAt  int64  `json:"expiresAt"` // Unix ms; 0 for non-expiring public URLs
	IsSigned   bool   `json:"isSigned"`
	BucketType string `json:"bucketType"`
}

// UnfinishedUpload represents an in-progress or orphaned B2 large-file upload.
type UnfinishedUpload struct {
	Name            string `json:"name"`
	FileID          string `json:"fileId"`
	ContentType     string `json:"contentType"`
	UploadTimestamp int64  `json:"uploadTimestamp"`
}

// Writer streams uploaded object bytes to B2.
type Writer interface {
	io.WriteCloser
}

// Reader streams downloaded object bytes from B2.
type Reader interface {
	io.ReadCloser
}

// Factory constructs authenticated B2 clients.
type Factory interface {
	NewClient(ctx context.Context, keyID, appKey string) (Client, error)
}

// Client is the narrow B2 client interface.
type Client interface {
	ListBuckets(ctx context.Context) ([]BucketInfo, error)
	Bucket(ctx context.Context, name string) (Bucket, error)
	CreateBucket(ctx context.Context, name, bucketType string) (BucketInfo, error)
	ListKeys(ctx context.Context, limit int, cursor string) ([]AppKeyInfo, string, error)
	CreateKey(ctx context.Context, opts CreateKeyOptions) (AppKeyInfo, error)
	DeleteKey(ctx context.Context, keyID string) error
}

// Bucket is the narrow B2 bucket interface.
type Bucket interface {
	Name() string
	Info(ctx context.Context) (BucketInfo, error)
	Delete(ctx context.Context) error
	UpdateType(ctx context.Context, bucketType string) error
	GetRules(ctx context.Context) (BucketRules, error)
	UpdateLifecycleRules(ctx context.Context, rules []LifecycleRule) error
	UpdateCORSRules(ctx context.Context, rules []CORSRule) error
	ListObjects(ctx context.Context, prefix, cursor string, limit int) (ListResult, error)
	ListVersions(ctx context.Context, key string) ([]ObjectVersion, error)
	ListUnfinished(ctx context.Context, prefix string) ([]UnfinishedUpload, error)
	CancelUnfinished(ctx context.Context, key, fileID string) error
	GetDownloadURL(ctx context.Context, key string, validSeconds int64, asAttachment bool) (DownloadURLResult, error)
	CopyObject(ctx context.Context, src ObjectVersion, destKey string) (ObjectItem, error)
	NewWriter(ctx context.Context, key string, chunkSize, concurrentUploads int) Writer
	NewReader(ctx context.Context, key string) (Reader, error)
	NewRangeReader(ctx context.Context, key string, offset, length int64) (Reader, error)
	GetObjectSize(ctx context.Context, key string) (int64, error)
	NewReaderByID(ctx context.Context, fileID string) (Reader, error)
	DeleteObject(ctx context.Context, key, fileID string) error
}

// ProgressCallback receives cumulative transfer progress updates.
type ProgressCallback func(bytesComplete, bytesTotal int64)

type progressCtxKey struct{}

// WithProgress attaches a ProgressCallback to ctx for NewWriter.
func WithProgress(ctx context.Context, cb ProgressCallback) context.Context {
	if cb == nil {
		return ctx
	}
	return context.WithValue(ctx, progressCtxKey{}, cb)
}

func progressFromContext(ctx context.Context) ProgressCallback {
	cb, _ := ctx.Value(progressCtxKey{}).(ProgressCallback)
	return cb
}

// IsPermissionDenied reports whether err indicates a B2 authorization/capability error.
func IsPermissionDenied(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrPermissionDenied) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "unauthorized") ||
		strings.Contains(msg, "401") ||
		strings.Contains(msg, "403") ||
		strings.Contains(msg, "capabilit")
}

// BlazerFactory creates real clients backed by github.com/Backblaze/blazer/b2.
type BlazerFactory struct{}

func NewBlazerFactory() *BlazerFactory {
	return &BlazerFactory{}
}

func (f *BlazerFactory) NewClient(ctx context.Context, keyID, appKey string) (Client, error) {
	start := time.Now()
	c, err := b2.NewClient(ctx, keyID, appKey)
	slog.Info("b2.NewClient", "duration_ms", time.Since(start).Milliseconds(), "err", err)
	if err != nil {
		return nil, err
	}
	return &blazerClient{
		c:       c,
		buckets: make(map[string]*blazerBucket),
	}, nil
}

type blazerClient struct {
	c       *b2.Client
	mu      sync.Mutex
	buckets map[string]*blazerBucket
}

func (c *blazerClient) ListBuckets(ctx context.Context) ([]BucketInfo, error) {
	start := time.Now()
	buckets, err := c.c.ListBuckets(ctx)
	slog.Info("b2.ListBuckets", "count", len(buckets), "duration_ms", time.Since(start).Milliseconds(), "err", err)
	if err != nil {
		return nil, err
	}
	out := make([]BucketInfo, 0, len(buckets))
	for _, b := range buckets {
		bType := ""
		if attrs, attrErr := b.Attrs(ctx); attrErr == nil && attrs != nil {
			bType = string(attrs.Type)
		}
		out = append(out, BucketInfo{
			Name: b.Name(),
			ID:   b.ID(),
			Type: bType,
		})
	}
	return out, nil
}

func (c *blazerClient) Bucket(ctx context.Context, name string) (Bucket, error) {
	c.mu.Lock()
	if cached, ok := c.buckets[name]; ok {
		c.mu.Unlock()
		return cached, nil
	}
	c.mu.Unlock()

	start := time.Now()
	b, err := c.c.Bucket(ctx, name)
	slog.Info("b2.Bucket", "bucket", name, "duration_ms", time.Since(start).Milliseconds(), "err", err)
	if err != nil {
		return nil, err
	}
	wrapped := &blazerBucket{
		b:          b,
		iters:      make(map[string]*cachedIterator),
		unfinished: make(map[string]*b2.Object),
	}
	c.mu.Lock()
	c.buckets[name] = wrapped
	c.mu.Unlock()
	return wrapped, nil
}

func (c *blazerClient) CreateBucket(ctx context.Context, name, bucketType string) (BucketInfo, error) {
	start := time.Now()
	attrs := &b2.BucketAttrs{Type: b2.BucketType(bucketType)}
	b, err := c.c.NewBucket(ctx, name, attrs)
	slog.Info("b2.NewBucket", "bucket", name, "type", bucketType, "duration_ms", time.Since(start).Milliseconds(), "err", err)
	if err != nil {
		return BucketInfo{}, err
	}
	return BucketInfo{
		Name: b.Name(),
		ID:   b.ID(),
		Type: bucketType,
	}, nil
}

func (c *blazerClient) ListKeys(ctx context.Context, limit int, cursor string) ([]AppKeyInfo, string, error) {
	start := time.Now()
	if limit <= 0 {
		limit = 100
	}
	keys, next, err := c.c.ListKeys(ctx, limit, cursor)
	if errors.Is(err, io.EOF) {
		err = nil
		next = ""
	}
	slog.Info("b2.ListKeys", "count", len(keys), "has_more", next != "", "duration_ms", time.Since(start).Milliseconds(), "err", err)
	if err != nil {
		return nil, "", err
	}
	out := make([]AppKeyInfo, 0, len(keys))
	for _, k := range keys {
		out = append(out, mapBlazerKey(k, false))
	}
	return out, next, nil
}

func (c *blazerClient) CreateKey(ctx context.Context, opts CreateKeyOptions) (AppKeyInfo, error) {
	start := time.Now()
	var b2Opts []b2.KeyOption
	if len(opts.Capabilities) > 0 {
		b2Opts = append(b2Opts, b2.Capabilities(opts.Capabilities...))
	}
	if len(opts.BucketIDs) > 0 {
		b2Opts = append(b2Opts, b2.BucketIDs(opts.BucketIDs...))
	}
	if opts.Prefix != "" {
		b2Opts = append(b2Opts, b2.Prefix(opts.Prefix))
	}
	if opts.ValidSeconds > 0 {
		b2Opts = append(b2Opts, b2.Lifetime(time.Duration(opts.ValidSeconds)*time.Second))
	}
	k, err := c.c.CreateKey(ctx, opts.Name, b2Opts...)
	slog.Info("b2.CreateKey", "name", opts.Name, "duration_ms", time.Since(start).Milliseconds(), "err", err)
	if err != nil {
		return AppKeyInfo{}, err
	}
	return mapBlazerKey(k, true), nil
}

func (c *blazerClient) DeleteKey(ctx context.Context, keyID string) error {
	start := time.Now()
	cursor := ""
	for {
		keys, next, err := c.c.ListKeys(ctx, 100, cursor)
		eof := errors.Is(err, io.EOF)
		if err != nil && !eof {
			slog.Info("b2.DeleteKey", "key_id", keyID, "duration_ms", time.Since(start).Milliseconds(), "err", err)
			return err
		}
		for _, k := range keys {
			if k.ID() == keyID {
				delErr := k.Delete(ctx)
				slog.Info("b2.DeleteKey", "key_id", keyID, "duration_ms", time.Since(start).Milliseconds(), "err", delErr)
				return delErr
			}
		}
		if eof || next == "" {
			break
		}
		cursor = next
	}
	return fmt.Errorf("application key %q not found", keyID)
}

func mapBlazerKey(k *b2.Key, includeSecret bool) AppKeyInfo {
	var expires int64
	if t := k.Expires(); !t.IsZero() {
		expires = t.UnixMilli()
	}
	info := AppKeyInfo{
		ID:           k.ID(),
		Name:         k.Name(),
		Capabilities: k.Capabilities(),
		BucketIDs:    k.BucketIDs(),
		Prefix:       k.Prefix(),
		Expires:      expires,
	}
	if includeSecret {
		info.Secret = k.Secret()
	}
	return info
}

const iterTTL = 5 * time.Minute

type cachedIterator struct {
	iter      *b2.ObjectIterator
	cancel    context.CancelFunc
	expiresAt time.Time
}

type blazerBucket struct {
	b          *b2.Bucket
	mu         sync.Mutex
	iters      map[string]*cachedIterator
	unfinished map[string]*b2.Object // fileID -> *b2.Object from ListUnfinished (avoids extra scan on Cancel)
}

func (b *blazerBucket) Name() string {
	return b.b.Name()
}

func (b *blazerBucket) Info(ctx context.Context) (BucketInfo, error) {
	bType := ""
	if attrs, err := b.b.Attrs(ctx); err == nil && attrs != nil {
		bType = string(attrs.Type)
	}
	return BucketInfo{
		Name: b.b.Name(),
		ID:   b.b.ID(),
		Type: bType,
	}, nil
}

func (b *blazerBucket) Delete(ctx context.Context) error {
	start := time.Now()
	err := b.b.Delete(ctx)
	slog.Info("b2.Bucket.Delete", "bucket", b.b.Name(), "duration_ms", time.Since(start).Milliseconds(), "err", err)
	return err
}

func (b *blazerBucket) UpdateType(ctx context.Context, bucketType string) error {
	start := time.Now()
	err := b.b.Update(ctx, &b2.BucketAttrs{Type: b2.BucketType(bucketType)})
	slog.Info("b2.Bucket.Update", "bucket", b.b.Name(), "type", bucketType, "duration_ms", time.Since(start).Milliseconds(), "err", err)
	return err
}

func (b *blazerBucket) GetRules(ctx context.Context) (BucketRules, error) {
	start := time.Now()
	attrs, err := b.b.Attrs(ctx)
	slog.Info("b2.Bucket.Attrs", "bucket", b.b.Name(), "duration_ms", time.Since(start).Milliseconds(), "err", err)
	if err != nil {
		return BucketRules{}, err
	}
	out := BucketRules{
		LifecycleRules: make([]LifecycleRule, 0),
		CORSRules:      make([]CORSRule, 0),
	}
	if attrs == nil {
		return out, nil
	}
	for _, r := range attrs.LifecycleRules {
		out.LifecycleRules = append(out.LifecycleRules, LifecycleRule{
			Prefix:                      r.Prefix,
			DaysNewUntilHidden:          r.DaysNewUntilHidden,
			DaysHiddenUntilDeleted:      r.DaysHiddenUntilDeleted,
			DaysUnfinishedUntilCanceled: r.DaysUnfinishedUntilCanceled,
		})
	}
	for _, r := range attrs.CORSRules {
		out.CORSRules = append(out.CORSRules, CORSRule{
			Name:              r.Name,
			AllowedOrigins:    r.AllowedOrigins,
			AllowedHeaders:    r.AllowedHeaders,
			AllowedOperations: r.AllowedOperations,
			ExposeHeaders:     r.ExposeHeaders,
			MaxAgeSeconds:     r.MaxAgeSeconds,
		})
	}
	return out, nil
}

func (b *blazerBucket) UpdateLifecycleRules(ctx context.Context, rules []LifecycleRule) error {
	start := time.Now()
	b2Rules := make([]b2.LifecycleRule, 0, len(rules))
	for _, r := range rules {
		b2Rules = append(b2Rules, b2.LifecycleRule{
			Prefix:                      r.Prefix,
			DaysNewUntilHidden:          r.DaysNewUntilHidden,
			DaysHiddenUntilDeleted:      r.DaysHiddenUntilDeleted,
			DaysUnfinishedUntilCanceled: r.DaysUnfinishedUntilCanceled,
		})
	}
	err := b.b.Update(ctx, &b2.BucketAttrs{LifecycleRules: b2Rules})
	slog.Info("b2.Bucket.Update(lifecycle)", "bucket", b.b.Name(), "count", len(b2Rules), "duration_ms", time.Since(start).Milliseconds(), "err", err)
	return err
}

func (b *blazerBucket) UpdateCORSRules(ctx context.Context, rules []CORSRule) error {
	start := time.Now()
	b2Rules := make([]b2.CORSRule, 0, len(rules))
	for _, r := range rules {
		b2Rules = append(b2Rules, b2.CORSRule{
			Name:              r.Name,
			AllowedOrigins:    r.AllowedOrigins,
			AllowedHeaders:    r.AllowedHeaders,
			AllowedOperations: r.AllowedOperations,
			ExposeHeaders:     r.ExposeHeaders,
			MaxAgeSeconds:     r.MaxAgeSeconds,
		})
	}
	err := b.b.Update(ctx, &b2.BucketAttrs{CORSRules: b2Rules})
	slog.Info("b2.Bucket.Update(cors)", "bucket", b.b.Name(), "count", len(b2Rules), "duration_ms", time.Since(start).Milliseconds(), "err", err)
	return err
}

// ListObjects returns up to limit objects/folders for prefix.
// shortcut: blazer v0.11.0 does not expose a serializable b2.Cursor on ObjectIterator, so we hold
// a 5-minute server-side iterator per opaque cursor token; replace if blazer adds cursor export.
func (b *blazerBucket) ListObjects(ctx context.Context, prefix, cursor string, limit int) (ListResult, error) {
	start := time.Now()
	if limit <= 0 {
		limit = 200
	}

	var entry *cachedIterator
	var token string

	b.mu.Lock()
	b.evictExpiredLocked()
	if cursor != "" {
		var ok bool
		entry, ok = b.iters[cursor]
		if !ok {
			b.mu.Unlock()
			return ListResult{}, errors.New("pagination cursor expired; reload folder")
		}
		token = cursor
		entry.expiresAt = time.Now().Add(iterTTL)
	} else {
		iterCtx, cancel := context.WithCancel(context.Background())
		opts := []b2.ListOption{
			b2.ListDelimiter("/"),
			b2.ListPageSize(limit),
		}
		if prefix != "" {
			opts = append(opts, b2.ListPrefix(prefix))
		}
		entry = &cachedIterator{
			iter:      b.b.List(iterCtx, opts...),
			cancel:    cancel,
			expiresAt: time.Now().Add(iterTTL),
		}
		token = uuid.NewString()
		b.iters[token] = entry
	}
	b.mu.Unlock()

	items := make([]ObjectItem, 0, limit)
	exhausted := false

	for len(items) < limit {
		if ctx.Err() != nil {
			return ListResult{}, ctx.Err()
		}
		if !entry.iter.Next() {
			exhausted = true
			break
		}
		obj := entry.iter.Object()
		attrs, err := obj.Attrs(ctx)
		if err != nil {
			b.dropCursor(token)
			slog.Info("b2.ListObjects", "bucket", b.b.Name(), "prefix", prefix, "duration_ms", time.Since(start).Milliseconds(), "err", err)
			return ListResult{}, err
		}
		item := ObjectItem{
			Name:            obj.Name(),
			FileID:          obj.ID(),
			ContentType:     attrs.ContentType,
			Size:            attrs.Size,
			UploadTimestamp: attrs.UploadTimestamp.UnixMilli(),
			IsFolder:        attrs.Status == b2.Folder,
		}
		items = append(items, item)
	}

	if err := entry.iter.Err(); err != nil {
		b.dropCursor(token)
		slog.Info("b2.ListObjects", "bucket", b.b.Name(), "prefix", prefix, "duration_ms", time.Since(start).Milliseconds(), "err", err)
		return ListResult{}, err
	}

	nextCursor := token
	if exhausted {
		b.dropCursor(token)
		nextCursor = ""
	}

	slog.Info("b2.ListObjects", "bucket", b.b.Name(), "prefix", prefix, "count", len(items), "has_more", nextCursor != "", "duration_ms", time.Since(start).Milliseconds())
	return ListResult{
		Items:      items,
		NextCursor: nextCursor,
	}, nil
}

func (b *blazerBucket) evictExpiredLocked() {
	now := time.Now()
	for k, v := range b.iters {
		if now.After(v.expiresAt) {
			v.cancel()
			delete(b.iters, k)
		}
	}
}

func (b *blazerBucket) dropCursor(token string) {
	b.mu.Lock()
	if entry, ok := b.iters[token]; ok {
		entry.cancel()
		delete(b.iters, token)
	}
	b.mu.Unlock()
}

func (b *blazerBucket) NewWriter(ctx context.Context, key string, chunkSize, concurrentUploads int) Writer {
	var opts []b2.WriterOption
	if cb := progressFromContext(ctx); cb != nil {
		opts = append(opts, b2.WithProgress(cb))
	}
	var cancelMu sync.Mutex
	var cancelFn context.CancelFunc
	opts = append(opts, b2.WithCancelOnError(func() context.Context {
		c, fn := context.WithTimeout(context.Background(), 30*time.Second)
		cancelMu.Lock()
		cancelFn = fn
		cancelMu.Unlock()
		return c
	}, func(err error) {
		cancelMu.Lock()
		fn := cancelFn
		cancelMu.Unlock()
		if fn != nil {
			fn()
		}
		if err != nil {
			slog.Warn("b2.CancelLargeFile on error failed", "bucket", b.b.Name(), "key", key, "err", err)
		}
	}))
	w := b.b.Object(key).NewWriter(ctx, opts...)
	if chunkSize > 0 {
		w.ChunkSize = chunkSize
	}
	if concurrentUploads > 0 {
		w.ConcurrentUploads = concurrentUploads
	}
	return w
}

func (b *blazerBucket) NewReader(ctx context.Context, key string) (Reader, error) {
	return b.b.Object(key).NewReader(ctx), nil
}

func (b *blazerBucket) NewRangeReader(ctx context.Context, key string, offset, length int64) (Reader, error) {
	return b.b.Object(key).NewRangeReader(ctx, offset, length), nil
}

func (b *blazerBucket) GetObjectSize(ctx context.Context, key string) (int64, error) {
	attrs, err := b.b.GetFileInfoByName(ctx, key)
	if err != nil {
		return 0, err
	}
	return attrs.Size, nil
}

func (b *blazerBucket) NewReaderByID(ctx context.Context, fileID string) (Reader, error) {
	return b.b.DownloadFileByID(ctx, fileID)
}

func (b *blazerBucket) ListVersions(ctx context.Context, key string) ([]ObjectVersion, error) {
	start := time.Now()
	iter := b.b.List(ctx, b2.ListPrefix(key), b2.ListHidden())
	var versions []ObjectVersion
	for iter.Next() {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		obj := iter.Object()
		if obj.Name() > key {
			break
		}
		if obj.Name() != key {
			continue
		}
		attrs, err := obj.Attrs(ctx)
		if err != nil {
			slog.Info("b2.ListVersions", "bucket", b.b.Name(), "key", key, "duration_ms", time.Since(start).Milliseconds(), "err", err)
			return nil, err
		}
		sseMode := ""
		if attrs.ServerSideEncryption != nil {
			sseMode = attrs.ServerSideEncryption.Mode
		}
		versions = append(versions, ObjectVersion{
			Name:            obj.Name(),
			FileID:          obj.ID(),
			ContentType:     attrs.ContentType,
			Size:            attrs.Size,
			UploadTimestamp: attrs.UploadTimestamp.UnixMilli(),
			Action:          objectStateToAction(attrs.Status),
			IsLatest:        len(versions) == 0,
			FileInfo:        attrs.Info,
			SSEMode:         sseMode,
		})
	}
	if err := iter.Err(); err != nil {
		slog.Info("b2.ListVersions", "bucket", b.b.Name(), "key", key, "duration_ms", time.Since(start).Milliseconds(), "err", err)
		return nil, err
	}
	slog.Info("b2.ListVersions", "bucket", b.b.Name(), "key", key, "count", len(versions), "duration_ms", time.Since(start).Milliseconds())
	return versions, nil
}

func objectStateToAction(state b2.ObjectState) string {
	switch state {
	case b2.Uploaded:
		return "upload"
	case b2.Hider:
		return "hide"
	case b2.Started:
		return "start"
	default:
		return "unknown"
	}
}

const (
	maxSingleCopySize   int64 = 5_000_000_000      // B2 b2_copy_file limit (5 GB)
	composeCopyPartSize int64 = 4_000_000_000      // 4 GB per server-side copied part
	maxComposeTotalSize int64 = 10_000_000_000_000 // B2 Compose limit (10 TB)
)

func buildComposeCopyParts(sourceFileID string, totalSize, partSize int64) ([]b2.ComposePart, error) {
	if totalSize < maxSingleCopySize {
		return nil, fmt.Errorf("compose copy only needed for files >= %d bytes (got %d)", maxSingleCopySize, totalSize)
	}
	if totalSize > maxComposeTotalSize {
		return nil, fmt.Errorf("file size %d exceeds B2 Compose 10 TB limit", totalSize)
	}
	if partSize < 5_000_000 || partSize > maxSingleCopySize {
		return nil, fmt.Errorf("invalid compose part size %d", partSize)
	}
	var parts []b2.ComposePart
	for offset := int64(0); offset < totalSize; offset += partSize {
		end := offset + partSize - 1
		if end >= totalSize {
			end = totalSize - 1
		}
		parts = append(parts, b2.PartFromCopy(sourceFileID, fmt.Sprintf("bytes=%d-%d", offset, end)))
	}
	return parts, nil
}

func (b *blazerBucket) CopyObject(ctx context.Context, src ObjectVersion, destKey string) (ObjectItem, error) {
	start := time.Now()
	var (
		obj *b2.Object
		err error
	)
	if src.Size >= maxSingleCopySize {
		if strings.EqualFold(src.SSEMode, "SSE-C") {
			return ObjectItem{}, fmt.Errorf("cannot server-side copy >= 5 GB SSE-C encrypted object %q: B2 Compose does not support SSE-C", src.Name)
		}
		parts, partErr := buildComposeCopyParts(src.FileID, src.Size, composeCopyPartSize)
		if partErr != nil {
			return ObjectItem{}, partErr
		}
		var opts []b2.ComposeOption
		if src.ContentType != "" || len(src.FileInfo) > 0 {
			opts = append(opts, b2.ComposeWithAttrs(&b2.Attrs{
				ContentType: src.ContentType,
				Info:        src.FileInfo,
			}))
		}
		obj, err = b.b.Compose(ctx, destKey, parts, opts...)
		slog.Info("b2.Bucket.Compose(copy)", "bucket", b.b.Name(), "source_file_id", src.FileID, "dest", destKey, "parts", len(parts), "duration_ms", time.Since(start).Milliseconds(), "err", err)
	} else {
		obj, err = b.b.Copy(ctx, src.FileID, destKey)
		slog.Info("b2.Bucket.Copy", "bucket", b.b.Name(), "source_file_id", src.FileID, "dest", destKey, "duration_ms", time.Since(start).Milliseconds(), "err", err)
	}
	if err != nil {
		return ObjectItem{}, err
	}
	attrs, err := obj.Attrs(ctx)
	if err != nil {
		return ObjectItem{
			Name:        obj.Name(),
			FileID:      obj.ID(),
			ContentType: src.ContentType,
			Size:        src.Size,
		}, nil
	}
	return ObjectItem{
		Name:            obj.Name(),
		FileID:          obj.ID(),
		ContentType:     attrs.ContentType,
		Size:            attrs.Size,
		UploadTimestamp: attrs.UploadTimestamp.UnixMilli(),
		IsFolder:        false,
	}, nil
}

func (b *blazerBucket) DeleteObject(ctx context.Context, key, fileID string) error {
	start := time.Now()
	var err error
	if fileID != "" {
		// Locate the exact listed file version so older versions remain untouched.
		iter := b.b.List(ctx, b2.ListPrefix(key), b2.ListHidden())
		found := false
		for iter.Next() {
			obj := iter.Object()
			if obj.Name() == key && obj.ID() == fileID {
				err = obj.Delete(ctx)
				found = true
				break
			}
		}
		if !found && iter.Err() != nil {
			err = iter.Err()
		} else if !found {
			err = fmt.Errorf("object %q (fileID %s) not found", key, fileID)
		}
	} else {
		err = b.b.Object(key).Delete(ctx)
	}
	slog.Info("b2.Object.Delete", "bucket", b.b.Name(), "key", key, "file_id", fileID, "duration_ms", time.Since(start).Milliseconds(), "err", err)
	return err
}

const maxDownloadAuthSeconds int64 = 7 * 24 * 60 * 60 // B2 b2_get_download_authorization max (7 days)

func (b *blazerBucket) GetDownloadURL(ctx context.Context, key string, validSeconds int64, asAttachment bool) (DownloadURLResult, error) {
	start := time.Now()
	bType := ""
	if attrs, err := b.b.Attrs(ctx); err == nil && attrs != nil {
		bType = string(attrs.Type)
	}
	if validSeconds < 0 {
		return DownloadURLResult{}, errors.New("expiration duration must not be negative")
	}
	if validSeconds > maxDownloadAuthSeconds {
		return DownloadURLResult{}, fmt.Errorf("expiration duration exceeds B2 maximum of 7 days (%d seconds)", maxDownloadAuthSeconds)
	}
	if validSeconds == 0 {
		if bType != "allPublic" {
			return DownloadURLResult{}, errors.New("private buckets require an expiration duration (1 second to 7 days)")
		}
		u := b.b.Object(key).URL()
		slog.Info("b2.Object.URL", "bucket", b.b.Name(), "key", key, "duration_ms", time.Since(start).Milliseconds())
		return DownloadURLResult{
			URL:        u,
			ExpiresAt:  0,
			IsSigned:   false,
			BucketType: bType,
		}, nil
	}

	b2cd := ""
	if asAttachment {
		b2cd = "attachment"
	}
	dur := time.Duration(validSeconds) * time.Second
	u, err := b.b.Object(key).AuthURL(ctx, dur, b2cd)
	slog.Info("b2.Object.AuthURL", "bucket", b.b.Name(), "key", key, "valid_seconds", validSeconds, "attachment", asAttachment, "duration_ms", time.Since(start).Milliseconds(), "err", err)
	if err != nil {
		return DownloadURLResult{}, err
	}
	return DownloadURLResult{
		URL:        u.String(),
		ExpiresAt:  time.Now().Add(dur).UnixMilli(),
		IsSigned:   true,
		BucketType: bType,
	}, nil
}

func (b *blazerBucket) ListUnfinished(ctx context.Context, prefix string) ([]UnfinishedUpload, error) {
	start := time.Now()
	opts := []b2.ListOption{b2.ListUnfinished()}
	if prefix != "" {
		opts = append(opts, b2.ListPrefix(prefix))
	}
	iter := b.b.List(ctx, opts...)
	out := make([]UnfinishedUpload, 0)
	listed := make(map[string]*b2.Object)
	for iter.Next() {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		obj := iter.Object()
		var contentType string
		var ts int64
		if attrs, err := obj.Attrs(ctx); err == nil && attrs != nil {
			contentType = attrs.ContentType
			ts = attrs.UploadTimestamp.UnixMilli()
		}
		listed[obj.ID()] = obj
		out = append(out, UnfinishedUpload{
			Name:            obj.Name(),
			FileID:          obj.ID(),
			ContentType:     contentType,
			UploadTimestamp: ts,
		})
	}
	if err := iter.Err(); err != nil {
		slog.Info("b2.ListUnfinished", "bucket", b.b.Name(), "prefix", prefix, "duration_ms", time.Since(start).Milliseconds(), "err", err)
		return nil, err
	}
	b.mu.Lock()
	if prefix == "" {
		b.unfinished = listed
	} else {
		for id, obj := range listed {
			b.unfinished[id] = obj
		}
	}
	b.mu.Unlock()
	slog.Info("b2.ListUnfinished", "bucket", b.b.Name(), "prefix", prefix, "count", len(out), "duration_ms", time.Since(start).Milliseconds())
	return out, nil
}

func (b *blazerBucket) CancelUnfinished(ctx context.Context, key, fileID string) error {
	start := time.Now()
	b.mu.Lock()
	cached := b.unfinished[fileID]
	b.mu.Unlock()

	if cached != nil && cached.Name() == key {
		err := cached.Cancel(ctx)
		if err == nil {
			b.mu.Lock()
			delete(b.unfinished, fileID)
			b.mu.Unlock()
		}
		slog.Info("b2.Object.Cancel(cached)", "bucket", b.b.Name(), "key", key, "file_id", fileID, "duration_ms", time.Since(start).Milliseconds(), "err", err)
		return err
	}

	iter := b.b.List(ctx, b2.ListUnfinished(), b2.ListPrefix(key))
	var err error
	found := false
	for iter.Next() {
		obj := iter.Object()
		if obj.Name() == key && obj.ID() == fileID {
			err = obj.Cancel(ctx)
			found = true
			break
		}
	}
	if !found && iter.Err() != nil {
		err = iter.Err()
	} else if !found {
		err = fmt.Errorf("unfinished upload %q (fileID %s) not found", key, fileID)
	}
	slog.Info("b2.Object.Cancel", "bucket", b.b.Name(), "key", key, "file_id", fileID, "duration_ms", time.Since(start).Milliseconds(), "err", err)
	return err
}
