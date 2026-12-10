package b2client

import (
	"context"
	"strings"
	"testing"
)

func TestBuildComposeCopyParts(t *testing.T) {
	// Below 5 GB should be rejected (normal Copy is used).
	if _, err := buildComposeCopyParts("fid-1", maxSingleCopySize-1, composeCopyPartSize); err == nil {
		t.Fatal("expected error for size below 5 GB")
	}
	// Above 10 TB should be rejected.
	if _, err := buildComposeCopyParts("fid-1", maxComposeTotalSize+1, composeCopyPartSize); err == nil {
		t.Fatal("expected error for size above 10 TB")
	}

	// Exact 5 GB splits into 2 parts (4 GB + 1 GB).
	parts, err := buildComposeCopyParts("fid-1", maxSingleCopySize, composeCopyPartSize)
	if err != nil {
		t.Fatalf("5 GB split failed: %v", err)
	}
	if len(parts) != 2 {
		t.Fatalf("5 GB parts=%d, want 2", len(parts))
	}

	// 8 GB + 1 byte splits into 3 parts (4 GB + 4 GB + 1 byte).
	parts, err = buildComposeCopyParts("fid-1", 8_000_000_001, composeCopyPartSize)
	if err != nil {
		t.Fatalf("8 GB+1 split failed: %v", err)
	}
	if len(parts) != 3 {
		t.Fatalf("8 GB+1 parts=%d, want 3", len(parts))
	}
}

func TestCopyObject_RejectsLargeSSEC(t *testing.T) {
	fc := NewFakeClient()
	bkt := fc.AddBucket("enc", "allPrivate")
	bkt.PutObject(FakeObject{Name: "big.bin", FileID: "fid-big", Data: []byte("stub")})

	_, err := bkt.CopyObject(context.Background(), ObjectVersion{
		Name:    "big.bin",
		FileID:  "fid-big",
		Size:    maxSingleCopySize,
		SSEMode: "SSE-C",
	}, "big-copy.bin")
	if err == nil || !strings.Contains(err.Error(), "SSE-C") {
		t.Fatalf("expected SSE-C rejection for >=5GB Compose copy, got %v", err)
	}
}
