package b2svc

import (
	"bytes"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"

	"b2desktop/internal/b2client"
)

const PreviewRoutePath = "/_preview"

// NewPreviewMiddleware returns a Wails v3 AssetServer middleware that streams B2 object bytes
// directly over HTTP at GET /_preview?bucket=...&key=...(&fileId=...&contentType=...)
// with HTTP Range support (206 Partial Content) for video/audio seeking.
func NewPreviewMiddleware(session SessionProvider) func(next http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != PreviewRoutePath {
				next.ServeHTTP(w, r)
				return
			}
			servePreview(w, r, session)
		})
	}
}

func servePreview(w http.ResponseWriter, r *http.Request, session SessionProvider) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	q := r.URL.Query()
	bucket := strings.TrimSpace(q.Get("bucket"))
	key := strings.TrimSpace(q.Get("key"))
	fileID := strings.TrimSpace(q.Get("fileId"))
	hintType := strings.TrimSpace(q.Get("contentType"))

	if bucket == "" || (key == "" && fileID == "") {
		http.Error(w, "bucket and key (or fileId) query parameters are required", http.StatusBadRequest)
		return
	}
	if session == nil {
		http.Error(w, "no active B2 session", http.StatusUnauthorized)
		return
	}

	ctx := r.Context()
	_, client, err := session.ActiveSession(ctx)
	if err != nil {
		http.Error(w, "no active B2 session", http.StatusUnauthorized)
		return
	}
	b, err := client.Bucket(ctx, bucket)
	if err != nil {
		http.Error(w, "bucket unavailable: "+err.Error(), http.StatusNotFound)
		return
	}

	// Handle HTTP Range requests for media seeking when key is provided.
	if rangeHdr := strings.TrimSpace(r.Header.Get("Range")); rangeHdr != "" && key != "" {
		if servePreviewRange(w, r, b, bucket, key, hintType, rangeHdr) {
			return
		}
	}

	var reader io.ReadCloser
	if fileID != "" {
		reader, err = b.NewReaderByID(ctx, fileID)
	} else {
		reader, err = b.NewReader(ctx, key)
	}
	if err != nil {
		http.Error(w, "object unavailable: "+err.Error(), http.StatusNotFound)
		return
	}
	defer reader.Close()

	// Sniff first 512 bytes if no usable content type hint or extension is known.
	var headBuf [512]byte
	n, readErr := io.ReadFull(reader, headBuf[:])
	if readErr != nil && readErr != io.EOF && readErr != io.ErrUnexpectedEOF {
		http.Error(w, "failed to read object: "+readErr.Error(), http.StatusBadGateway)
		return
	}
	head := headBuf[:n]

	setPreviewSecurityHeaders(w, resolvePreviewContentType(key, hintType, head), key != "")
	w.WriteHeader(http.StatusOK)

	if r.Method == http.MethodHead {
		return
	}
	if _, err := io.Copy(w, io.MultiReader(bytes.NewReader(head), reader)); err != nil {
		slog.Debug("preview stream interrupted", "bucket", bucket, "key", key, "err", err)
	}
}

// servePreviewRange handles a single HTTP byte-range request via blazer's NewRangeReader.
// Returns false only if the Range header is syntactically ignored and should fall back to 200.
func servePreviewRange(w http.ResponseWriter, r *http.Request, b b2client.Bucket, bucket, key, hintType, rangeHdr string) bool {
	ctx := r.Context()
	total, err := b.GetObjectSize(ctx, key)
	if err != nil {
		http.Error(w, "object unavailable: "+err.Error(), http.StatusNotFound)
		return true
	}
	start, end, ok, satisfiable := parseByteRange(rangeHdr, total)
	if !ok {
		return false
	}
	if !satisfiable {
		w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", total))
		http.Error(w, "range not satisfiable", http.StatusRequestedRangeNotSatisfiable)
		return true
	}

	length := end - start + 1
	reader, err := b.NewRangeReader(ctx, key, start, length)
	if err != nil {
		http.Error(w, "object range unavailable: "+err.Error(), http.StatusNotFound)
		return true
	}
	defer reader.Close()

	var headBuf [512]byte
	sniffLimit := int64(len(headBuf))
	if length < sniffLimit {
		sniffLimit = length
	}
	n, readErr := io.ReadFull(reader, headBuf[:sniffLimit])
	if readErr != nil && readErr != io.EOF && readErr != io.ErrUnexpectedEOF {
		http.Error(w, "failed to read object range: "+readErr.Error(), http.StatusBadGateway)
		return true
	}
	head := headBuf[:n]

	setPreviewSecurityHeaders(w, resolvePreviewContentType(key, hintType, head), true)
	w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, total))
	w.Header().Set("Content-Length", strconv.FormatInt(length, 10))
	w.WriteHeader(http.StatusPartialContent)

	if r.Method == http.MethodHead {
		return true
	}
	if _, err := io.Copy(w, io.MultiReader(bytes.NewReader(head), reader)); err != nil {
		slog.Debug("preview range stream interrupted", "bucket", bucket, "key", key, "err", err)
	}
	return true
}

func setPreviewSecurityHeaders(w http.ResponseWriter, contentType string, acceptRanges bool) {
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; img-src 'self' data:; media-src 'self'; style-src 'unsafe-inline'; sandbox")
	if acceptRanges {
		w.Header().Set("Accept-Ranges", "bytes")
	}
}

// parseByteRange parses a single RFC 9110 byte range ("bytes=start-end", "bytes=start-", "bytes=-suffix").
func parseByteRange(hdr string, total int64) (start, end int64, valid, satisfiable bool) {
	if !strings.HasPrefix(hdr, "bytes=") {
		return 0, 0, false, false
	}
	spec := strings.TrimSpace(strings.TrimPrefix(hdr, "bytes="))
	if spec == "" || strings.Contains(spec, ",") {
		return 0, 0, false, false
	}
	parts := strings.SplitN(spec, "-", 2)
	if len(parts) != 2 {
		return 0, 0, false, false
	}
	left, right := strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1])
	if left == "" && right == "" {
		return 0, 0, false, false
	}
	if total <= 0 {
		return 0, 0, true, false
	}
	if left == "" {
		// Suffix range: bytes=-N
		suffix, err := strconv.ParseInt(right, 10, 64)
		if err != nil || suffix <= 0 {
			return 0, 0, false, false
		}
		if suffix >= total {
			return 0, total - 1, true, true
		}
		return total - suffix, total - 1, true, true
	}
	s, err := strconv.ParseInt(left, 10, 64)
	if err != nil || s < 0 {
		return 0, 0, false, false
	}
	if s >= total {
		return 0, 0, true, false
	}
	if right == "" {
		return s, total - 1, true, true
	}
	e, err := strconv.ParseInt(right, 10, 64)
	if err != nil || e < s {
		return 0, 0, false, false
	}
	if e >= total {
		e = total - 1
	}
	return s, e, true, true
}

func resolvePreviewContentType(key, hintType string, head []byte) string {
	ct := normalizeMime(hintType)
	if ct == "" || ct == "application/octet-stream" || ct == "b2/x-auto" {
		if ext := filepath.Ext(key); ext != "" {
			ct = normalizeMime(mime.TypeByExtension(ext))
		}
	}
	if ct == "" || ct == "application/octet-stream" {
		if len(head) > 0 {
			ct = http.DetectContentType(head)
		} else {
			ct = "application/octet-stream"
		}
	}
	// Never render raw HTML directly inside the webview preview; serve as plain text.
	if strings.HasPrefix(ct, "text/html") || strings.HasPrefix(ct, "application/xhtml") {
		return "text/plain; charset=utf-8"
	}
	return ct
}

func normalizeMime(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	mediaType, _, err := mime.ParseMediaType(raw)
	if err != nil {
		return ""
	}
	return strings.ToLower(mediaType)
}
