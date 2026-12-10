package b2svc

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Backblaze/blazer/b2"

	"b2desktop/internal/b2client"
	"b2desktop/internal/creds"
	"b2desktop/internal/tagging"
)

func liveB2Env(t *testing.T, restricted bool) (keyID, appKey, bucket, prefix string) {
	t.Helper()
	if restricted {
		keyID = os.Getenv("B2DESKTOP_LIVE_RESTRICTED_KEY_ID")
		appKey = os.Getenv("B2DESKTOP_LIVE_RESTRICTED_APP_KEY")
	}
	if keyID == "" {
		keyID = os.Getenv("B2DESKTOP_LIVE_KEY_ID")
	}
	if appKey == "" {
		appKey = os.Getenv("B2DESKTOP_LIVE_APP_KEY")
	}
	bucket = os.Getenv("B2DESKTOP_LIVE_BUCKET")
	prefix = os.Getenv("B2DESKTOP_LIVE_PREFIX")
	if keyID == "" || appKey == "" || bucket == "" {
		t.Skip("set B2DESKTOP_LIVE_KEY_ID, B2DESKTOP_LIVE_APP_KEY, and B2DESKTOP_LIVE_BUCKET to run live B2 smoke test")
	}
	return keyID, appKey, bucket, prefix
}

// TestLiveB2_OQ3_RestrictedKeyBucketAccess verifies OQ3 against a real B2 bucket:
// Client.Bucket(ctx, default_bucket) and ListObjects succeed even when the key lacks listBuckets.
func TestLiveB2_OQ3_RestrictedKeyBucketAccess(t *testing.T) {
	keyID, appKey, bucket, prefix := liveB2Env(t, true)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	factory := b2client.NewBlazerFactory()
	client, err := factory.NewClient(ctx, keyID, appKey)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	buckets, listErr := client.ListBuckets(ctx)
	if listErr != nil {
		t.Logf("ListBuckets failed as expected for restricted key: err=%v isPermissionDenied=%v",
			listErr, b2client.IsPermissionDenied(listErr))
	} else {
		t.Logf("ListBuckets succeeded (key has listBuckets capability; count=%d) — set B2DESKTOP_LIVE_RESTRICTED_KEY_ID/APP_KEY to test a key without listBuckets", len(buckets))
	}

	bkt, err := client.Bucket(ctx, bucket)
	if err != nil {
		t.Fatalf("Client.Bucket(%q): %v", bucket, err)
	}
	info, err := bkt.Info(ctx)
	if err != nil {
		t.Fatalf("Bucket.Info(%q): %v", bucket, err)
	}
	res, err := bkt.ListObjects(ctx, prefix, "", 5)
	if err != nil {
		t.Fatalf("Bucket.ListObjects(%q, %q): %v", bucket, prefix, err)
	}
	t.Logf("OQ3 bucket=%q id=%q type=%q items=%d hasMore=%v",
		info.Name, info.ID, info.Type, len(res.Items), res.NextCursor != "")

	auth := NewAuthService(newMemAccountRepo(), creds.NewMemoryStore(), factory)
	dto, err := auth.AddAccount(AddAccountRequest{
		Label:         "LiveOQ3",
		KeyID:         keyID,
		AppKey:        appKey,
		IsRestricted:  true,
		DefaultBucket: bucket,
	})
	if err != nil {
		t.Fatalf("AuthService.AddAccount(IsRestricted=true): %v", err)
	}
	t.Logf("AuthService restricted login OK: id=%s bucket=%q", dto.ID, dto.DefaultBucket)
}

// TestLiveB2_OQ2_LargeFileCancelCleanup verifies OQ2 against a real B2 bucket:
// canceling a multi-part upload mid-flight triggers b2.WithCancelOnError and leaves
// zero unfinished large-file parts behind on B2.
func TestLiveB2_OQ2_LargeFileCancelCleanup(t *testing.T) {
	keyID, appKey, bucket, prefix := liveB2Env(t, false)
	const chunkSize = 5 * 1024 * 1024 // 5 MiB (B2 minimum large-file part size)
	key := fmt.Sprintf("%sb2desktop-smoke-cancel-%d.bin", prefix, time.Now().UnixNano())

	baseCtx, baseCancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer baseCancel()

	factory := b2client.NewBlazerFactory()
	client, err := factory.NewClient(baseCtx, keyID, appKey)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	bkt, err := client.Bucket(baseCtx, bucket)
	if err != nil {
		t.Fatalf("Bucket(%q): %v", bucket, err)
	}

	uploadCtx, cancelUpload := context.WithCancel(baseCtx)
	var maxProgress atomic.Int64
	var canceled atomic.Bool
	uploadCtx = b2client.WithProgress(uploadCtx, func(done, _ int64) {
		if done > maxProgress.Load() {
			maxProgress.Store(done)
		}
		// Cancel once part 1 (5 MiB) has started transmitting so B2 has an active large file.
		if done >= chunkSize && canceled.CompareAndSwap(false, true) {
			cancelUpload()
		}
	})

	w := bkt.NewWriter(uploadCtx, key, chunkSize, 1)
	block := make([]byte, 256*1024)
	var written int64
	var writeErr error
	// Write up to 15 MiB (3 parts) so blazer switches to the large-file API and flushes part 1.
	for written < 3*chunkSize {
		n, err := w.Write(block)
		written += int64(n)
		if err != nil {
			writeErr = err
			break
		}
		if written >= 2*chunkSize && canceled.CompareAndSwap(false, true) {
			cancelUpload()
		}
	}
	closeErr := w.Close()
	t.Logf("OQ2 cancel test key=%q written=%d maxProgress=%d writeErr=%v closeErr=%v",
		key, written, maxProgress.Load(), writeErr, closeErr)
	if writeErr == nil && closeErr == nil {
		// Cleanup if upload unexpectedly completed before cancel took effect.
		_ = bkt.DeleteObject(baseCtx, key, "")
		t.Fatal("upload completed instead of canceling")
	}

	// Verify via raw blazer client that zero unfinished large files remain for key.
	rawClient, err := b2.NewClient(baseCtx, keyID, appKey)
	if err != nil {
		t.Fatalf("raw b2.NewClient: %v", err)
	}
	rawBucket, err := rawClient.Bucket(baseCtx, bucket)
	if err != nil {
		t.Fatalf("raw Bucket: %v", err)
	}
	iter := rawBucket.List(baseCtx, b2.ListPrefix(key), b2.ListUnfinished())
	var unfinished int
	for iter.Next() {
		obj := iter.Object()
		if obj.Name() == key {
			unfinished++
			_ = obj.Cancel(baseCtx)
		}
	}
	if err := iter.Err(); err != nil {
		t.Fatalf("ListUnfinished: %v", err)
	}
	if unfinished > 0 {
		t.Fatalf("found %d unfinished large-file part(s) after cancel for %q", unfinished, key)
	}
	t.Logf("OQ2 verified: 0 unfinished large-file parts remain for %q", key)
}

// TestLiveB2_Tier3PreflightAndDeepIndex smoke-tests Tier 3 pre-flight and opt-in deep indexing
// against a real Backblaze B2 bucket when B2DESKTOP_LIVE_KEY_ID, B2DESKTOP_LIVE_APP_KEY, and
// B2DESKTOP_LIVE_BUCKET are set (optional B2DESKTOP_LIVE_PREFIX narrows the scan).
func TestLiveB2_Tier3PreflightAndDeepIndex(t *testing.T) {
	keyID, appKey, bucket, prefix := liveB2Env(t, false)

	acctRepo := newMemAccountRepo()
	credStore := creds.NewMemoryStore()
	auth := NewAuthService(acctRepo, credStore, b2client.NewBlazerFactory())
	if _, err := auth.AddAccount(AddAccountRequest{
		Label:          "LiveSmoke",
		KeyID:          keyID,
		AppKey:         appKey,
		IsRestricted:   true,
		DefaultBucket:  bucket,
	}); err != nil {
		t.Fatalf("AddAccount (live B2): %v", err)
	}

	doneCh := make(chan DeepIndexStatusDTO, 1)
	searchSvc := NewSearchService(newMemSearchRepo(), auth, tagging.NewRuleTagger(), func(dto DeepIndexStatusDTO) {
		if !dto.Active && dto.Status != "idle" {
			select {
			case doneCh <- dto:
			default:
			}
		}
	})
	defer searchSvc.Shutdown()

	pre, err := searchSvc.PreflightDeepIndex(bucket, prefix)
	if err != nil {
		t.Fatalf("PreflightDeepIndex: %v", err)
	}
	t.Logf("live preflight: total=%d eligible=%d skipped=%d bytes=%d estCost=$%.4f",
		pre.TotalObjects, pre.EligibleFiles, pre.SkippedFiles, pre.TotalDownloadBytes, pre.EstimatedEgressCostUSD)

	if pre.EligibleFiles == 0 {
		return
	}
	if _, err := searchSvc.StartDeepIndex(bucket, prefix); err != nil {
		t.Fatalf("StartDeepIndex: %v", err)
	}
	select {
	case res := <-doneCh:
		if res.Status != "completed" {
			t.Fatalf("live deep index ended with status %q (err=%q)", res.Status, res.Error)
		}
		t.Logf("live deep index complete: processed=%d indexed=%d downloaded=%d",
			res.ProcessedFiles, res.IndexedFiles, res.DownloadedBytes)
	case <-time.After(2 * time.Minute):
		_ = searchSvc.CancelDeepIndex()
		t.Fatal("live deep index timed out after 2m")
	}
}

// TestLiveB2_Stage3C_DownloadURLAndUnfinished verifies signed download URL generation (with HTTP HEAD)
// and ListUnfinishedUploads against a real Backblaze B2 bucket.
func TestLiveB2_Stage3C_DownloadURLAndUnfinished(t *testing.T) {
	keyID, appKey, bucket, prefix := liveB2Env(t, false)

	auth := NewAuthService(newMemAccountRepo(), creds.NewMemoryStore(), b2client.NewBlazerFactory())
	if _, err := auth.AddAccount(AddAccountRequest{
		Label:         "LiveStage3C",
		KeyID:         keyID,
		AppKey:        appKey,
		IsRestricted:  true,
		DefaultBucket: bucket,
	}); err != nil {
		t.Fatalf("AddAccount: %v", err)
	}
	fileSvc := NewFileService(auth)

	unfinished, err := fileSvc.ListUnfinishedUploads(bucket, prefix)
	if err != nil {
		t.Fatalf("ListUnfinishedUploads: %v", err)
	}
	t.Logf("live unfinished uploads in %q (prefix=%q): count=%d", bucket, prefix, len(unfinished))

	listed, err := fileSvc.ListObjects(bucket, prefix, "", 10)
	if err != nil {
		t.Fatalf("ListObjects: %v", err)
	}
	var targetKey string
	for _, it := range listed.Items {
		if !it.IsFolder {
			targetKey = it.Name
			break
		}
	}
	if targetKey == "" {
		t.Log("no non-folder object found under prefix; skipping AuthURL HTTP check")
		return
	}

	urlRes, err := fileSvc.GetDownloadURL(bucket, targetKey, 300, true)
	if err != nil {
		t.Fatalf("GetDownloadURL(%q): %v", targetKey, err)
	}
	if !urlRes.IsSigned || urlRes.URL == "" {
		t.Fatalf("expected signed URL, got %+v", urlRes)
	}

	httpClient := &http.Client{Timeout: 15 * time.Second}
	resp, err := httpClient.Head(urlRes.URL)
	if err != nil {
		t.Fatalf("HEAD signed URL: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("HEAD signed URL status=%d, want 200", resp.StatusCode)
	}
	t.Logf("Stage 3C live signed URL verified (HTTP 200) for %q", targetKey)
}

// TestLiveB2_Stage4A_PreviewRange verifies NewPreviewMiddleware HTTP Range (206 Partial Content)
// streaming via blazer's Object.NewRangeReader against a real Backblaze B2 bucket.
func TestLiveB2_Stage4A_PreviewRange(t *testing.T) {
	keyID, appKey, bucket, prefix := liveB2Env(t, false)

	auth := NewAuthService(newMemAccountRepo(), creds.NewMemoryStore(), b2client.NewBlazerFactory())
	if _, err := auth.AddAccount(AddAccountRequest{
		Label:         "LiveStage4A",
		KeyID:         keyID,
		AppKey:        appKey,
		IsRestricted:  true,
		DefaultBucket: bucket,
	}); err != nil {
		t.Fatalf("AddAccount: %v", err)
	}
	fileSvc := NewFileService(auth)
	listed, err := fileSvc.ListObjects(bucket, prefix, "", 10)
	if err != nil {
		t.Fatalf("ListObjects: %v", err)
	}
	var target *b2client.ObjectItem
	for i := range listed.Items {
		if !listed.Items[i].IsFolder && listed.Items[i].Size >= 64 {
			target = &listed.Items[i]
			break
		}
	}
	if target == nil {
		t.Skip("no non-folder object >= 64 bytes found under prefix")
	}

	handler := NewPreviewMiddleware(auth)(http.NotFoundHandler())
	req := httptest.NewRequest(http.MethodGet, "/_preview", nil)
	q := req.URL.Query()
	q.Set("bucket", bucket)
	q.Set("key", target.Name)
	q.Set("contentType", target.ContentType)
	req.URL.RawQuery = q.Encode()
	req.Header.Set("Range", "bytes=0-63")

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusPartialContent {
		t.Fatalf("live preview range status=%d body=%q, want 206", rec.Code, rec.Body.String())
	}
	if rec.Body.Len() != 64 {
		t.Fatalf("live preview range len=%d, want 64", rec.Body.Len())
	}
	t.Logf("Stage 4A live preview range OK: key=%q status=206 contentRange=%q contentType=%q",
		target.Name, rec.Header().Get("Content-Range"), rec.Header().Get("Content-Type"))
}
