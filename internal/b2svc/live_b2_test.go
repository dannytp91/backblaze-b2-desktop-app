package b2svc

import (
	"os"
	"testing"
	"time"

	"b2desktop/internal/b2client"
	"b2desktop/internal/creds"
	"b2desktop/internal/tagging"
)

// TestLiveB2_Tier3PreflightAndDeepIndex smoke-tests Tier 3 pre-flight and opt-in deep indexing
// against a real Backblaze B2 bucket when B2DESKTOP_LIVE_KEY_ID, B2DESKTOP_LIVE_APP_KEY, and
// B2DESKTOP_LIVE_BUCKET are set (optional B2DESKTOP_LIVE_PREFIX narrows the scan).
func TestLiveB2_Tier3PreflightAndDeepIndex(t *testing.T) {
	keyID := os.Getenv("B2DESKTOP_LIVE_KEY_ID")
	appKey := os.Getenv("B2DESKTOP_LIVE_APP_KEY")
	bucket := os.Getenv("B2DESKTOP_LIVE_BUCKET")
	prefix := os.Getenv("B2DESKTOP_LIVE_PREFIX")
	if keyID == "" || appKey == "" || bucket == "" {
		t.Skip("set B2DESKTOP_LIVE_KEY_ID, B2DESKTOP_LIVE_APP_KEY, and B2DESKTOP_LIVE_BUCKET to run live B2 smoke test")
	}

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
