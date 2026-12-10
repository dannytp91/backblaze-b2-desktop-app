package b2client

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// FakeFactory is an in-memory Factory for unit tests.
type FakeFactory struct {
	mu      sync.Mutex
	Clients map[string]*FakeClient // keyed by keyID + ":" + appKey
	AuthErr error
}

func NewFakeFactory() *FakeFactory {
	return &FakeFactory{
		Clients: make(map[string]*FakeClient),
	}
}

func (f *FakeFactory) Register(keyID, appKey string, c *FakeClient) {
	f.mu.Lock()
	f.Clients[keyID+":"+appKey] = c
	f.mu.Unlock()
}

func (f *FakeFactory) NewClient(ctx context.Context, keyID, appKey string) (Client, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.AuthErr != nil {
		return nil, f.AuthErr
	}
	if c, ok := f.Clients[keyID+":"+appKey]; ok {
		return c, nil
	}
	return nil, errors.New("invalid B2 credentials")
}

// FakeObject represents an object stored in a FakeBucket.
type FakeObject struct {
	Name            string
	FileID          string
	ContentType     string
	UploadTimestamp int64
	Action          string // defaults to "upload"
	Data            []byte
}

// FakeClient is an in-memory B2 Client supporting restricted-key errors and bucket/key ops.
type FakeClient struct {
	mu             sync.RWMutex
	Buckets        map[string]*FakeBucket
	Keys           []AppKeyInfo
	keySeq         int
	ListBucketsErr error
	BucketErr      error
}

func NewFakeClient() *FakeClient {
	return &FakeClient{
		Buckets: make(map[string]*FakeBucket),
	}
}

func (c *FakeClient) AddBucket(name, bucketType string) *FakeBucket {
	c.mu.Lock()
	defer c.mu.Unlock()
	b := &FakeBucket{
		name:    name,
		id:      "bkt-" + name,
		bType:   bucketType,
		objects: make(map[string][]FakeObject),
		client:  c,
	}
	c.Buckets[name] = b
	return b
}

func (c *FakeClient) ListBuckets(ctx context.Context) ([]BucketInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.ListBucketsErr != nil {
		return nil, c.ListBucketsErr
	}
	names := make([]string, 0, len(c.Buckets))
	for name := range c.Buckets {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]BucketInfo, 0, len(names))
	for _, name := range names {
		b := c.Buckets[name]
		out = append(out, BucketInfo{Name: b.name, ID: b.id, Type: b.bType})
	}
	return out, nil
}

func (c *FakeClient) Bucket(ctx context.Context, name string) (Bucket, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.BucketErr != nil {
		return nil, c.BucketErr
	}
	b, ok := c.Buckets[name]
	if !ok {
		return nil, fmt.Errorf("bucket %q not found", name)
	}
	return b, nil
}

func (c *FakeClient) CreateBucket(ctx context.Context, name, bucketType string) (BucketInfo, error) {
	if err := ctx.Err(); err != nil {
		return BucketInfo{}, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, exists := c.Buckets[name]; exists {
		return BucketInfo{}, fmt.Errorf("bucket %q already exists", name)
	}
	b := &FakeBucket{
		name:    name,
		id:      "bkt-" + name,
		bType:   bucketType,
		objects: make(map[string][]FakeObject),
		client:  c,
	}
	c.Buckets[name] = b
	return BucketInfo{Name: b.name, ID: b.id, Type: b.bType}, nil
}

func (c *FakeClient) ListKeys(ctx context.Context, limit int, cursor string) ([]AppKeyInfo, string, error) {
	if err := ctx.Err(); err != nil {
		return nil, "", err
	}
	if limit <= 0 {
		limit = 100
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	offset := 0
	if cursor != "" {
		parsed, err := strconv.Atoi(cursor)
		if err != nil || parsed < 0 {
			return nil, "", errors.New("invalid cursor")
		}
		offset = parsed
	}
	if offset >= len(c.Keys) {
		return []AppKeyInfo{}, "", nil
	}
	end := offset + limit
	next := ""
	if end < len(c.Keys) {
		next = strconv.Itoa(end)
	} else {
		end = len(c.Keys)
	}
	out := make([]AppKeyInfo, 0, end-offset)
	for _, k := range c.Keys[offset:end] {
		cp := k
		cp.Secret = ""
		out = append(out, cp)
	}
	return out, next, nil
}

func (c *FakeClient) CreateKey(ctx context.Context, opts CreateKeyOptions) (AppKeyInfo, error) {
	if err := ctx.Err(); err != nil {
		return AppKeyInfo{}, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.keySeq++
	var expires int64
	if opts.ValidSeconds > 0 {
		expires = time.Now().Add(time.Duration(opts.ValidSeconds) * time.Second).UnixMilli()
	}
	key := AppKeyInfo{
		ID:           fmt.Sprintf("key-%04d", c.keySeq),
		Name:         opts.Name,
		Capabilities: append([]string(nil), opts.Capabilities...),
		BucketIDs:    append([]string(nil), opts.BucketIDs...),
		Prefix:       opts.Prefix,
		Expires:      expires,
		Secret:       fmt.Sprintf("secret-%04d", c.keySeq),
	}
	stored := key
	stored.Secret = ""
	c.Keys = append(c.Keys, stored)
	return key, nil
}

func (c *FakeClient) DeleteKey(ctx context.Context, keyID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for i, k := range c.Keys {
		if k.ID == keyID {
			c.Keys = append(c.Keys[:i], c.Keys[i+1:]...)
			return nil
		}
	}
	return fmt.Errorf("application key %q not found", keyID)
}

// FakeBucket is an in-memory Bucket supporting prefix/delimiter pagination, rules, and cancelable I/O.
type FakeBucket struct {
	mu             sync.RWMutex
	name           string
	id             string
	bType          string
	lifecycleRules []LifecycleRule
	corsRules      []CORSRule
	objects        map[string][]FakeObject
	unfinished     []UnfinishedUpload
	client         *FakeClient
}

func (b *FakeBucket) PutUnfinished(u UnfinishedUpload) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if u.FileID == "" {
		u.FileID = fmt.Sprintf("unfin-%s-%d", u.Name, len(b.unfinished)+1)
	}
	if u.UploadTimestamp == 0 {
		u.UploadTimestamp = time.Now().UnixMilli()
	}
	b.unfinished = append(b.unfinished, u)
}

func (b *FakeBucket) PutObject(obj FakeObject) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if obj.FileID == "" {
		obj.FileID = fmt.Sprintf("fid-%s-%d", obj.Name, len(b.objects[obj.Name])+1)
	}
	if obj.ContentType == "" {
		obj.ContentType = "application/octet-stream"
	}
	if obj.UploadTimestamp == 0 {
		obj.UploadTimestamp = time.Now().UnixMilli()
	}
	b.objects[obj.Name] = append(b.objects[obj.Name], obj)
}

func (b *FakeBucket) Name() string {
	return b.name
}

func (b *FakeBucket) Info(ctx context.Context) (BucketInfo, error) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return BucketInfo{Name: b.name, ID: b.id, Type: b.bType}, nil
}

func (b *FakeBucket) Delete(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	b.client.mu.Lock()
	delete(b.client.Buckets, b.name)
	b.client.mu.Unlock()
	return nil
}

func (b *FakeBucket) UpdateType(ctx context.Context, bucketType string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	b.mu.Lock()
	b.bType = bucketType
	b.mu.Unlock()
	return nil
}

func (b *FakeBucket) GetRules(ctx context.Context) (BucketRules, error) {
	if err := ctx.Err(); err != nil {
		return BucketRules{}, err
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	return BucketRules{
		LifecycleRules: append([]LifecycleRule{}, b.lifecycleRules...),
		CORSRules:      append([]CORSRule{}, b.corsRules...),
	}, nil
}

func (b *FakeBucket) UpdateLifecycleRules(ctx context.Context, rules []LifecycleRule) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	b.mu.Lock()
	b.lifecycleRules = append([]LifecycleRule{}, rules...)
	b.mu.Unlock()
	return nil
}

func (b *FakeBucket) UpdateCORSRules(ctx context.Context, rules []CORSRule) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	b.mu.Lock()
	b.corsRules = append([]CORSRule{}, rules...)
	b.mu.Unlock()
	return nil
}

func (b *FakeBucket) ListObjects(ctx context.Context, prefix, cursor string, limit int) (ListResult, error) {
	if err := ctx.Err(); err != nil {
		return ListResult{}, err
	}
	if limit <= 0 {
		limit = 200
	}

	b.mu.RLock()
	folders := make(map[string]bool)
	var all []ObjectItem
	for name, versions := range b.objects {
		if len(versions) == 0 || !strings.HasPrefix(name, prefix) {
			continue
		}
		rest := strings.TrimPrefix(name, prefix)
		if idx := strings.Index(rest, "/"); idx >= 0 {
			folderName := prefix + rest[:idx+1]
			if !folders[folderName] {
				folders[folderName] = true
				all = append(all, ObjectItem{
					Name:     folderName,
					IsFolder: true,
				})
			}
			continue
		}
		latest := versions[len(versions)-1]
		all = append(all, ObjectItem{
			Name:            latest.Name,
			FileID:          latest.FileID,
			ContentType:     latest.ContentType,
			Size:            int64(len(latest.Data)),
			UploadTimestamp: latest.UploadTimestamp,
			IsFolder:        false,
		})
	}
	b.mu.RUnlock()

	sort.Slice(all, func(i, j int) bool { return all[i].Name < all[j].Name })

	offset := 0
	if cursor != "" {
		parsed, err := strconv.Atoi(cursor)
		if err != nil || parsed < 0 {
			return ListResult{}, errors.New("invalid cursor")
		}
		offset = parsed
	}
	if offset >= len(all) {
		return ListResult{Items: []ObjectItem{}, NextCursor: ""}, nil
	}
	end := offset + limit
	nextCursor := ""
	if end < len(all) {
		nextCursor = strconv.Itoa(end)
	} else {
		end = len(all)
	}

	return ListResult{
		Items:      all[offset:end],
		NextCursor: nextCursor,
	}, nil
}

func (b *FakeBucket) NewWriter(ctx context.Context, key string, chunkSize, concurrentUploads int) Writer {
	return &fakeWriter{
		ctx: ctx,
		b:   b,
		key: key,
		cb:  progressFromContext(ctx),
	}
}

func (b *FakeBucket) NewReader(ctx context.Context, key string) (Reader, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	b.mu.RLock()
	versions := b.objects[key]
	b.mu.RUnlock()
	if len(versions) == 0 {
		return nil, fmt.Errorf("object %q not found", key)
	}
	data := append([]byte(nil), versions[len(versions)-1].Data...)
	return &fakeReader{ctx: ctx, r: bytes.NewReader(data)}, nil
}

func (b *FakeBucket) GetObjectSize(ctx context.Context, key string) (int64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	b.mu.RLock()
	versions := b.objects[key]
	b.mu.RUnlock()
	if len(versions) == 0 {
		return 0, fmt.Errorf("object %q not found", key)
	}
	return int64(len(versions[len(versions)-1].Data)), nil
}

func (b *FakeBucket) NewRangeReader(ctx context.Context, key string, offset, length int64) (Reader, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	b.mu.RLock()
	versions := b.objects[key]
	b.mu.RUnlock()
	if len(versions) == 0 {
		return nil, fmt.Errorf("object %q not found", key)
	}
	full := versions[len(versions)-1].Data
	total := int64(len(full))
	if offset < 0 || offset >= total {
		return &fakeReader{ctx: ctx, r: bytes.NewReader(nil)}, nil
	}
	end := total
	if length >= 0 && offset+length < end {
		end = offset + length
	}
	slice := append([]byte(nil), full[offset:end]...)
	return &fakeReader{ctx: ctx, r: bytes.NewReader(slice)}, nil
}

func (b *FakeBucket) NewReaderByID(ctx context.Context, fileID string) (Reader, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	for _, versions := range b.objects {
		for _, v := range versions {
			if v.FileID == fileID {
				data := append([]byte(nil), v.Data...)
				return &fakeReader{ctx: ctx, r: bytes.NewReader(data)}, nil
			}
		}
	}
	return nil, fmt.Errorf("fileID %q not found", fileID)
}

func (b *FakeBucket) ListVersions(ctx context.Context, key string) ([]ObjectVersion, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	b.mu.RLock()
	versions := b.objects[key]
	b.mu.RUnlock()

	out := make([]ObjectVersion, 0, len(versions))
	for i := len(versions) - 1; i >= 0; i-- {
		v := versions[i]
		action := v.Action
		if action == "" {
			action = "upload"
		}
		out = append(out, ObjectVersion{
			Name:            v.Name,
			FileID:          v.FileID,
			ContentType:     v.ContentType,
			Size:            int64(len(v.Data)),
			UploadTimestamp: v.UploadTimestamp,
			Action:          action,
			IsLatest:        i == len(versions)-1,
		})
	}
	return out, nil
}

func (b *FakeBucket) CopyObject(ctx context.Context, srcVer ObjectVersion, destKey string) (ObjectItem, error) {
	if err := ctx.Err(); err != nil {
		return ObjectItem{}, err
	}
	if srcVer.Size >= maxSingleCopySize && strings.EqualFold(srcVer.SSEMode, "SSE-C") {
		return ObjectItem{}, fmt.Errorf("cannot server-side copy >= 5 GB SSE-C encrypted object %q: B2 Compose does not support SSE-C", srcVer.Name)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	var src *FakeObject
	for _, versions := range b.objects {
		for i := range versions {
			if versions[i].FileID == srcVer.FileID {
				cp := versions[i]
				src = &cp
				break
			}
		}
		if src != nil {
			break
		}
	}
	if src == nil {
		return ObjectItem{}, fmt.Errorf("source fileID %q not found", srcVer.FileID)
	}
	now := time.Now().UnixMilli()
	newObj := FakeObject{
		Name:            destKey,
		FileID:          fmt.Sprintf("fid-%s-%d", destKey, len(b.objects[destKey])+1),
		ContentType:     src.ContentType,
		UploadTimestamp: now,
		Action:          "upload",
		Data:            append([]byte(nil), src.Data...),
	}
	b.objects[destKey] = append(b.objects[destKey], newObj)
	return ObjectItem{
		Name:            newObj.Name,
		FileID:          newObj.FileID,
		ContentType:     newObj.ContentType,
		Size:            int64(len(newObj.Data)),
		UploadTimestamp: newObj.UploadTimestamp,
		IsFolder:        false,
	}, nil
}

func (b *FakeBucket) DeleteObject(ctx context.Context, key, fileID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	versions := b.objects[key]
	if len(versions) == 0 {
		return fmt.Errorf("object %q not found", key)
	}
	if fileID == "" {
		delete(b.objects, key)
		return nil
	}
	kept := versions[:0]
	found := false
	for _, v := range versions {
		if v.FileID == fileID {
			found = true
			continue
		}
		kept = append(kept, v)
	}
	if !found {
		return fmt.Errorf("object %q (fileID %s) not found", key, fileID)
	}
	if len(kept) == 0 {
		delete(b.objects, key)
	} else {
		b.objects[key] = kept
	}
	return nil
}

func (b *FakeBucket) GetDownloadURL(ctx context.Context, key string, validSeconds int64, asAttachment bool) (DownloadURLResult, error) {
	if err := ctx.Err(); err != nil {
		return DownloadURLResult{}, err
	}
	if validSeconds < 0 {
		return DownloadURLResult{}, errors.New("expiration duration must not be negative")
	}
	if validSeconds > maxDownloadAuthSeconds {
		return DownloadURLResult{}, fmt.Errorf("expiration duration exceeds B2 maximum of 7 days (%d seconds)", maxDownloadAuthSeconds)
	}
	b.mu.RLock()
	bType := b.bType
	b.mu.RUnlock()

	baseURL := fmt.Sprintf("https://f000.backblazeb2.com/file/%s/%s", b.name, key)
	if validSeconds == 0 {
		if bType != "allPublic" {
			return DownloadURLResult{}, errors.New("private buckets require an expiration duration (1 second to 7 days)")
		}
		return DownloadURLResult{
			URL:        baseURL,
			ExpiresAt:  0,
			IsSigned:   false,
			BucketType: bType,
		}, nil
	}
	q := "?Authorization=fake-token"
	if asAttachment {
		q += "&b2ContentDisposition=attachment"
	}
	return DownloadURLResult{
		URL:        baseURL + q,
		ExpiresAt:  time.Now().Add(time.Duration(validSeconds) * time.Second).UnixMilli(),
		IsSigned:   true,
		BucketType: bType,
	}, nil
}

func (b *FakeBucket) ListUnfinished(ctx context.Context, prefix string) ([]UnfinishedUpload, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	out := make([]UnfinishedUpload, 0)
	for _, u := range b.unfinished {
		if prefix == "" || strings.HasPrefix(u.Name, prefix) {
			out = append(out, u)
		}
	}
	return out, nil
}

func (b *FakeBucket) CancelUnfinished(ctx context.Context, key, fileID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for i, u := range b.unfinished {
		if u.Name == key && u.FileID == fileID {
			b.unfinished = append(b.unfinished[:i], b.unfinished[i+1:]...)
			return nil
		}
	}
	return fmt.Errorf("unfinished upload %q (fileID %s) not found", key, fileID)
}

type fakeWriter struct {
	ctx context.Context
	b   *FakeBucket
	key string
	buf bytes.Buffer
	cb  ProgressCallback
}

func (w *fakeWriter) Write(p []byte) (int, error) {
	if err := w.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := w.buf.Write(p)
	if w.cb != nil {
		w.cb(int64(w.buf.Len()), -1)
	}
	return n, err
}

func (w *fakeWriter) Close() error {
	if err := w.ctx.Err(); err != nil {
		return err
	}
	w.b.PutObject(FakeObject{
		Name: w.key,
		Data: append([]byte(nil), w.buf.Bytes()...),
	})
	return nil
}

type fakeReader struct {
	ctx context.Context
	r   *bytes.Reader
}

func (r *fakeReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}

func (r *fakeReader) Close() error {
	return nil
}

var (
	_ Factory = (*BlazerFactory)(nil)
	_ Factory = (*FakeFactory)(nil)
	_ io.ReadCloser  = (*fakeReader)(nil)
	_ io.WriteCloser = (*fakeWriter)(nil)
)
