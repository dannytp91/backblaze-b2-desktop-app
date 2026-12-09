package tagging

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestRuleTagger_Tag(t *testing.T) {
	tagger := NewRuleTagger()

	got := tagger.Tag("Reports/2026/Q1-Budget.PDF", "application/octet-stream", 150*1024*1024)
	want := []string{"folder:reports", "large-file", "pdf", "year:2026"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Tag() = %v, want %v", got, want)
	}

	// MIME fallback when extension is absent.
	gotMIME := tagger.Tag("camera-upload", "image/webp", 500)
	wantMIME := []string{"image"}
	if !reflect.DeepEqual(gotMIME, wantMIME) {
		t.Fatalf("Tag(MIME) = %v, want %v", gotMIME, wantMIME)
	}
}

func TestExtractTextIfSmall(t *testing.T) {
	dir := t.TempDir()

	mdPath := filepath.Join(dir, "notes.md")
	if err := os.WriteFile(mdPath, []byte("Backblaze B2 Stage 2 search"), 0o600); err != nil {
		t.Fatalf("write md: %v", err)
	}
	if got := ExtractTextIfSmall(mdPath, MaxExtractBytes); got != "Backblaze B2 Stage 2 search" {
		t.Fatalf("ExtractTextIfSmall(md) = %q", got)
	}

	// Binary extensions are skipped.
	binPath := filepath.Join(dir, "photo.png")
	if err := os.WriteFile(binPath, []byte("not really png"), 0o600); err != nil {
		t.Fatalf("write png: %v", err)
	}
	if got := ExtractTextIfSmall(binPath, MaxExtractBytes); got != "" {
		t.Fatalf("expected empty text for .png, got %q", got)
	}
}
