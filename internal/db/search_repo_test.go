package db

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestSearchRepo_FullTextTagsAndCascade(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	accounts := s.Accounts()
	search := s.Search()

	acct, err := accounts.Insert(ctx, Account{
		Label:     "search-acct-" + uuid.NewString(),
		KeyIDHint: "4321",
	})
	if err != nil {
		t.Fatalf("Insert account: %v", err)
	}
	t.Cleanup(func() { _ = accounts.Delete(ctx, acct.ID) })

	now := time.Now().UTC()
	doc, err := search.UpsertFile(ctx, IndexedFile{
		AccountID:       acct.ID,
		BucketName:      "work-docs",
		ObjectKey:       "reports/2026/q1-budget.md",
		FileID:          "fid-1",
		ContentType:     "text/markdown",
		SizeBytes:       512,
		UploadTimestamp: &now,
		ExtractedText:   "Quarterly revenue forecast for Backblaze cloud archive",
	}, []string{"document", "year:2026"})
	if err != nil {
		t.Fatalf("UpsertFile doc: %v", err)
	}

	if _, err := search.UpsertFile(ctx, IndexedFile{
		AccountID:   acct.ID,
		BucketName:  "photos",
		ObjectKey:   "vacation/beach.jpg",
		FileID:      "fid-2",
		ContentType: "image/jpeg",
		SizeBytes:   2048,
	}, []string{"image"}); err != nil {
		t.Fatalf("UpsertFile photo: %v", err)
	}

	// Add a manual tag and verify re-indexing rule tags preserves it.
	if err := search.AddManualTag(ctx, doc.ID, "Finance"); err != nil {
		t.Fatalf("AddManualTag: %v", err)
	}
	if _, err := search.UpsertFile(ctx, IndexedFile{
		AccountID:  acct.ID,
		BucketName: "work-docs",
		ObjectKey:  "reports/2026/q1-budget.md",
		FileID:     "fid-1b",
	}, []string{"document", "year:2026"}); err != nil {
		t.Fatalf("re-UpsertFile: %v", err)
	}

	// Full-text search matches extracted_text AND preserves extracted_text across Tier 1 re-index.
	res, err := search.Search(ctx, SearchQuery{
		AccountID: acct.ID,
		Query:     "Backblaze forecast",
		Tags:      []string{"finance", "document"},
	})
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(res) != 1 || res[0].ObjectKey != "reports/2026/q1-budget.md" {
		t.Fatalf("unexpected search results: %+v", res)
	}

	// ListTags includes both manual and rule tags.
	tags, err := search.ListTags(ctx, acct.ID)
	if err != nil {
		t.Fatalf("ListTags: %v", err)
	}
	if len(tags) < 3 {
		t.Fatalf("expected >= 3 tags, got %+v", tags)
	}

	// DeleteFile removes only the targeted entry.
	if err := search.DeleteFile(ctx, acct.ID, "photos", "vacation/beach.jpg"); err != nil {
		t.Fatalf("DeleteFile: %v", err)
	}
	all, err := search.Search(ctx, SearchQuery{AccountID: acct.ID})
	if err != nil || len(all) != 1 {
		t.Fatalf("expected 1 remaining indexed file, got %+v (err=%v)", all, err)
	}
}
