package b2svc

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"b2desktop/internal/b2client"
	"b2desktop/internal/creds"
)

func TestPreviewMiddleware_StreamsAndGuards(t *testing.T) {
	repo := newMemAccountRepo()
	credStore := creds.NewMemoryStore()
	factory := b2client.NewFakeFactory()
	fc := b2client.NewFakeClient()
	bkt := fc.AddBucket("media", "allPrivate")
	bkt.PutObject(b2client.FakeObject{
		Name:        "photos/cat.png",
		FileID:      "fid-cat",
		ContentType: "image/png",
		Data:        []byte("\x89PNG\r\n\x1a\nfake-png-bytes"),
	})
	bkt.PutObject(b2client.FakeObject{
		Name:        "pages/evil.html",
		FileID:      "fid-html",
		ContentType: "text/html",
		Data:        []byte("<script>alert(1)</script>"),
	})
	factory.Register("k1", "s1", fc)

	auth := NewAuthService(repo, credStore, factory)
	if _, err := auth.AddAccount(AddAccountRequest{Label: "Std", KeyID: "k1", AppKey: "s1"}); err != nil {
		t.Fatalf("AddAccount: %v", err)
	}

	nextCalled := false
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		nextCalled = true
		w.WriteHeader(http.StatusTeapot)
	})
	handler := NewPreviewMiddleware(auth)(next)

	// Non-preview paths pass through to next handler.
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/index.html", nil))
	if !nextCalled || rec.Code != http.StatusTeapot {
		t.Fatalf("expected passthrough, nextCalled=%v code=%d", nextCalled, rec.Code)
	}

	// Missing params rejected with 400.
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/_preview?bucket=media", nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("missing key status=%d, want 400", rec.Code)
	}

	// Non-GET rejected with 405.
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/_preview?bucket=media&key=photos/cat.png", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST status=%d, want 405", rec.Code)
	}

	// Valid image streams with correct Content-Type and security headers.
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/_preview?bucket=media&key=photos/cat.png&fileId=fid-cat&contentType=image/png", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("image preview status=%d, want 200", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "image/png" {
		t.Fatalf("Content-Type=%q, want image/png", ct)
	}
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("missing nosniff header")
	}
	body, _ := io.ReadAll(rec.Body)
	if !strings.HasSuffix(string(body), "fake-png-bytes") {
		t.Fatalf("unexpected body: %q", string(body))
	}

	// HTML files are downgraded to text/plain to prevent script execution.
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/_preview?bucket=media&key=pages/evil.html&contentType=text/html", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("html preview status=%d, want 200", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/plain") {
		t.Fatalf("html Content-Type=%q, want text/plain", ct)
	}
}

func TestPreviewMiddleware_RangeRequests(t *testing.T) {
	repo := newMemAccountRepo()
	credStore := creds.NewMemoryStore()
	factory := b2client.NewFakeFactory()
	fc := b2client.NewFakeClient()
	bkt := fc.AddBucket("media", "allPrivate")
	bkt.PutObject(b2client.FakeObject{
		Name:        "clips/demo.mp4",
		FileID:      "fid-mp4",
		ContentType: "video/mp4",
		Data:        []byte("0123456789abcdef"), // 16 bytes
	})
	factory.Register("k1", "s1", fc)

	auth := NewAuthService(repo, credStore, factory)
	if _, err := auth.AddAccount(AddAccountRequest{Label: "Std", KeyID: "k1", AppKey: "s1"}); err != nil {
		t.Fatalf("AddAccount: %v", err)
	}
	handler := NewPreviewMiddleware(auth)(http.NotFoundHandler())

	// Bounded range: bytes=0-3 -> "0123"
	req := httptest.NewRequest(http.MethodGet, "/_preview?bucket=media&key=clips/demo.mp4&contentType=video/mp4", nil)
	req.Header.Set("Range", "bytes=0-3")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusPartialContent {
		t.Fatalf("bounded range status=%d, want 206", rec.Code)
	}
	if cr := rec.Header().Get("Content-Range"); cr != "bytes 0-3/16" {
		t.Fatalf("Content-Range=%q, want bytes 0-3/16", cr)
	}
	if cl := rec.Header().Get("Content-Length"); cl != "4" {
		t.Fatalf("Content-Length=%q, want 4", cl)
	}
	if rec.Body.String() != "0123" {
		t.Fatalf("body=%q, want 0123", rec.Body.String())
	}

	// Open-ended range: bytes=12- -> "cdef"
	req = httptest.NewRequest(http.MethodGet, "/_preview?bucket=media&key=clips/demo.mp4&contentType=video/mp4", nil)
	req.Header.Set("Range", "bytes=12-")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusPartialContent || rec.Body.String() != "cdef" {
		t.Fatalf("open range code=%d body=%q, want 206 cdef", rec.Code, rec.Body.String())
	}

	// Suffix range: bytes=-4 -> "cdef"
	req = httptest.NewRequest(http.MethodGet, "/_preview?bucket=media&key=clips/demo.mp4&contentType=video/mp4", nil)
	req.Header.Set("Range", "bytes=-4")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusPartialContent || rec.Body.String() != "cdef" {
		t.Fatalf("suffix range code=%d body=%q, want 206 cdef", rec.Code, rec.Body.String())
	}

	// Out-of-bounds range: bytes=99- -> 416
	req = httptest.NewRequest(http.MethodGet, "/_preview?bucket=media&key=clips/demo.mp4&contentType=video/mp4", nil)
	req.Header.Set("Range", "bytes=99-")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusRequestedRangeNotSatisfiable || rec.Header().Get("Content-Range") != "bytes */16" {
		t.Fatalf("oob range code=%d cr=%q, want 416 bytes */16", rec.Code, rec.Header().Get("Content-Range"))
	}
}
