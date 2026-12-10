# `github.com/Backblaze/blazer/b2` Evaluation Log

*   **SDK Version:** `github.com/Backblaze/blazer v0.11.0`
*   **Wails CLI / SDK Version:** `github.com/wailsapp/wails/v3 v3.1.0`
*   **Go Toolchain:** `go1.26.10` (`darwin`, `linux`, `windows`)
*   **Last Updated:** 2026-12-09 (Stage 3 Complete — Versions, Control Plane, Presigned URLs & Unfinished Uploads)

## Open Question Verification

### OQ1 — Custom `http.RoundTripper` & Upload Progress Support

*   **Status:** Resolved (static `go doc` inspection).
*   **Findings:**
    *   `b2.Transport(rt http.RoundTripper) ClientOption` is exported and supported by `b2.NewClient`.
    *   `b2.WithProgress(cb func(bytesComplete, bytesTotal int64)) WriterOption` is also exported on `b2.Object.NewWriter`.
    *   Per `go doc b2.WithProgress`: counts cumulative upload payload bytes as they are read (retried bytes are not double-counted; total is known when `ReadFrom` receives an `io.Seeker`, otherwise `-1`). `bytesComplete == bytesTotal` does **not** guarantee B2 acceptance—callers must still wait for `Writer.Close()` and check its error.
*   **Impact on Stage 1:** Use `b2.Transport` (context-tagged wire byte counter) or `b2.WithProgress` combined with explicit `finalizing` state before `Writer.Close()` returns so the UI never shows premature completion.

### OQ2 — `b2.Writer` Large-File Cancellation Cleanup

*   **Status:** Resolved (static `go doc` + live B2 smoke test `TestLiveB2_OQ2_LargeFileCancelCleanup`).
*   **Findings:**
    *   `b2.WithCancelOnError(ctxf func() context.Context, errf func(error)) WriterOption` is exported in `v0.11.0`.
    *   Per `go doc b2.WithCancelOnError`: when a large-file upload encounters a permanent error (including context cancellation), the writer obtains a fresh context from `ctxf` (which should have a bounded deadline) and invokes `b2_cancel_large_file`. `Writer.Close()` waits for `errf` to finish.
    *   `b2.Object.Cancel(ctx)` is also exported for explicit cancellation of unfinished large files.
    *   `blazer` documentation explicitly warns that unfinished large files remain billed until finished or canceled and recommends configuring `LifecycleRule.DaysUnfinishedUntilCanceled` on buckets.
    *   **Live B2 verification (2026-12-09):** `TestLiveB2_OQ2_LargeFileCancelCleanup` wrote 10 MiB (`2 × 5 MiB` chunks) and canceled mid-upload (`writeErr=context canceled`, `closeErr=context canceled`); subsequent `b2.ListUnfinished()` confirmed **0 unfinished large-file parts** remained. Notably, `b2.WithProgress` reported `maxProgress=0` at `written=10 MiB`, empirically confirming that `b2.Writer` buffers full chunks in memory before wire transmission begins and validating our explicit `buffering -> uploading -> finalizing` UI phases.

### OQ3 — Restricted-Key `Bucket()` & Pagination Cursor Serialization

*   **Status:** Resolved (static `go doc` + live B2 smoke test `TestLiveB2_OQ3_RestrictedKeyBucketAccess`).
*   **Findings:**
    *   **No `b2.Cursor` type exists** in `github.com/Backblaze/blazer/b2 v0.11.0`.
    *   `Bucket.List(ctx, opts ...ListOption)` returns `*b2.ObjectIterator` exposing only `Next() bool`, `Object() *b2.Object`, and `Err() error`.
    *   Supported `ListOption` values are `ListDelimiter`, `ListPrefix`, `ListPageSize`, `ListHidden`, `ListUnfinished`, and `ListLocker`.
    *   **Impact on Stage 1:** Because `ObjectIterator` does not expose an exportable B2 pagination token (`startFileName`/`nextFileName`), stateless cursor serialization of a `b2.Cursor` struct is not possible directly through `blazer/b2`. In Phase 2, `internal/b2client` wraps `Bucket.List` with `ListPageSize(limit)` and maintains a short-lived server-side iterator cache keyed by opaque cursor tokens (evicted on completion, error, or TTL) to preserve bounded-page IPC calls without scanning the full bucket.
    *   **Live B2 + source verification (2026-12-09):** `TestLiveB2_OQ3_RestrictedKeyBucketAccess` verified `Client.Bucket(ctx, bucket)`, `Bucket.Info`, `Bucket.ListObjects`, and `AuthService.AddAccount(IsRestricted=true)` against a live `allPrivate` bucket (`1.69s` total). Source inspection of `blazer@v0.11.0` (`b2/b2.go:522-541`, `base/base.go:1238-1276`) confirms two important behaviors:
        1. `base.(*B2).ListBuckets` automatically injects `bucketId` from `b2_authorize_account` (`state.buckets`) for single-bucket keys and fans out per-bucket requests for multi-bucket keys, so bucket-scoped keys created in the B2 Web Console (which retain `listBuckets`) work cleanly with both `ListBuckets` and `Bucket`.
        2. `Client.Bucket(ctx, name)` unconditionally calls `b2_list_buckets` and `blazer v0.11.0` exposes no bucket constructor that bypasses `b2_list_buckets`. Consequently, an API-created key stripped of the `listBuckets` capability entirely cannot construct a `*b2.Bucket` in `blazer v0.11.0` (both `ListBuckets` and `Bucket` will fail with 401 `unauthorized`).

## Notable API Coverage Observed in `v0.11.0`

*   **Data plane:** `Bucket.List`, `Object.NewWriter` (with `ChunkSize`, `ConcurrentUploads`, `UseFileBuffer`, `Resume`, `WithProgress`, `WithCancelOnError`), `Object.NewReader`, `Object.NewRangeReader`, `Bucket.DownloadFileByID`, `Object.Delete`, `Object.Hide`, `Bucket.Copy`, `Bucket.Compose`.
*   **Control plane (present in `v0.11.0`, out of Stage 1 scope per NG2):** `Client.CreateKey`, `Client.ListKeys`, `Bucket.CreateKey`, `CORSRule` via `BucketAttrs`, `LifecycleRule`, `ReplicationConfiguration`, `NotificationRules`.
*   **Gaps / Caveats:**
    *   No public pagination cursor export on `b2.ObjectIterator` (requires server-side iterator handle for paged RPC APIs).
    *   `b2.Writer` buffers `ChunkSize` (default 100 MB, minimum 5 MB) per `ConcurrentUploads` worker in memory unless `UseFileBuffer` is enabled.

## Stage 1 Implementation Notes (Phases 2–3)

*   **Upload Progress & Cancellation:** `internal/b2client.blazerBucket.NewWriter` wires both `b2.WithProgress` (bound via context callback) and `b2.WithCancelOnError` (with a 30-second bounded cancel context) alongside `ChunkSize = 50 MB` and `ConcurrentUploads = 1`. `TransferService` emits explicit `queued -> buffering -> uploading -> finalizing -> completed` phases so the UI never displays 100% before `Writer.Close()` returns.
*   **Pagination Cache:** `internal/b2client.blazerBucket` caches `*b2.ObjectIterator` handles under a 5-minute TTL keyed by opaque UUID tokens, and `blazerClient` caches bucket handles per bucket name so "Load More" calls advance the existing iterator without rescanning.
*   **Live Real-Bucket Smoke Tests (Verified 2026-12-09 via `go test -v -count=1 ./internal/b2svc -run TestLiveB2` — `PASS`, `6.08s`):**
    1. **`TestLiveB2_OQ3_RestrictedKeyBucketAccess` (`PASS`, `1.69s`):** Verified `Client.Bucket`, `Bucket.Info`, `Bucket.ListObjects`, and `AuthService.AddAccount(IsRestricted=true)` against a live `allPrivate` bucket.
    2. **`TestLiveB2_OQ2_LargeFileCancelCleanup` (`PASS`, `1.14s`):** Canceled a 5 MiB-chunk large-file upload after 10 MiB written; `b2.ListUnfinished()` confirmed 0 unfinished large-file parts remained.
    3. **`TestLiveB2_Tier3PreflightAndDeepIndex` (`PASS`, `2.58s`):** Pre-flighted and deep-indexed a live bucket object (`3,234,207` bytes, `estCost=$0.0000`, `processed=1 indexed=1`).
    4. **Observed live latencies (`blazer/b2 v0.11.0`):** `b2.NewClient` `618 ms` cold / `189–237 ms` warm; `b2.ListBuckets` `352 ms`; `b2.Bucket` `88–149 ms`; `b2.ListObjects` `87–103 ms`.
    5. Re-run anytime against a test bucket with:
       ```bash
       B2DESKTOP_LIVE_KEY_ID="..." B2DESKTOP_LIVE_APP_KEY="..." B2DESKTOP_LIVE_BUCKET="..." \
         go test -v -count=1 ./internal/b2svc -run TestLiveB2
       ```

## Stage 2 Implementation Notes (2A–2D & Wrap-up)

*   **Progressive Search & Tagging (Stage 2A + 2D):** Because Backblaze B2 has no server-side full-text search or tag index, `SearchService` pairs PostgreSQL `tsvector`/GIN indexing with three progressive tiers:
    *   **Tier 1 (Zero extra egress):** Indexes object names, paths, MIME types, sizes, and deterministic rule tags (`RuleTagger`) during normal `FileService.ListObjects` browsing.
    *   **Tier 2 (Zero extra egress):** Extracts searchable text/metadata from local files during uploads/downloads (`TransferService`) and external edits (`EditService`).
    *   **Tier 3 (Explicit opt-in):** `PreflightDeepIndex` walks prefix metadata via `Bucket.ListObjects` (capped at 2,000 objects, 10 MB/file limit) and displays estimated Class B transactions and egress cost before `StartDeepIndex` streams eligible files via `Bucket.NewReader` with context cancellation.
*   **Pure-Go Content Extractors (Stage 2D):** `internal/tagging/extract.go` extracts plain text, DOCX (`word/document.xml`), PDF (uncompressed + FlateDecode streams, literal strings, ToUnicode CMap `beginbfchar`/`beginbfrange` hex decoding, `/Encrypt` guard), and JPEG EXIF (`Make`, `Model`, `Date`, `DateTaken`, `Description`, `Artist`) using only the Go standard library.
*   **External Editor & Conflict Guard (Stage 2B):** `EditService` downloads objects into PID-tagged temp directories (`b2desktop-edit-pid<PID>-...`), watches local SHA1 changes, and re-lists the remote object's current `FileID` before re-uploading so concurrent remote edits surface a conflict prompt instead of silently overwriting. Orphaned temp directories from dead PIDs are cleaned up cross-platform (`proc_unix.go` / `proc_windows.go`) at startup.
*   **Cross-Platform Packaging & CI (Stage 2C):** Wails v3.1.0 builds and packages cleanly across macOS (`.app`), Linux (`.deb`/`.rpm` via GTK4 + WebKitGTK 6.0), and Windows (NSIS installer with `CGO_ENABLED=0`) in `.github/workflows/build.yml`.
*   **In-App SDK Diagnostics:** `DiagnosticsService` + `DiagnosticsView.vue` expose live runtime/SDK version metadata, OS keyring backend, capability notes, and a direct link to the Backblaze Web Console.

## Stage 3 Implementation Notes (3A–3C)

*   **File Versions & Server-Side Rename (Stage 3A):**
    *   `Bucket.List(ctx, b2.ListPrefix(key), b2.ListHidden())` enumerates uploaded versions and hide markers; exact-key filtering stops early once `obj.Name() > key`.
    *   Server-side copy uses `Bucket.Copy` for objects `< 5 GB` and automatically switches to `Bucket.Compose` (`4 GB` `b2.PartFromCopy` slices with `b2.ComposeWithAttrs` to preserve `ContentType` and `Info`) for objects `>= 5 GB` (up to B2's 10 TB Compose limit). `SSE-C` objects `>= 5 GB` are explicitly rejected because B2 Compose does not support SSE-C.
    *   Because B2 has no atomic rename, `RenameObject` performs Copy + version-targeted Delete (with transient retry and permission-denied bailout) and optional cleanup of older versions.
*   **B2 Control Plane (Stage 3B):**
    *   `Client.ListKeys` returns `io.EOF` alongside the final non-empty page of keys; `b2client` normalizes `io.EOF` to `next = ""` with `err = nil`.
    *   `Client.CreateKey` returns the one-time `Key.Secret()` immediately; `Key.Delete` requires a `*b2.Key` handle (no `DeleteKeyByID` method exists in `blazer v0.11.0`), so `b2client.DeleteKey` scans `ListKeys` to locate the target key before calling `k.Delete(ctx)`.
    *   `Bucket.Update` with `BucketAttrs{LifecycleRules: ...}` and `BucketAttrs{CORSRules: ...}` manages lifecycle and CORS rules in-app, including a 7-day unfinished-upload cleanup preset.
*   **Presigned Download URLs & Unfinished Uploads Cleanup (Stage 3C):**
    *   `Object.AuthURL(ctx, valid, b2cd)` generates signed download URLs for private or public buckets (enforcing B2's `1s..7d` validity window and optional `b2ContentDisposition=attachment`); `Object.URL()` returns non-expiring URLs for `allPublic` buckets.
    *   `Bucket.List(ctx, b2.ListUnfinished(), ...)` lists orphaned or in-progress large-file uploads and `Object.Cancel(ctx)` invokes `b2_cancel_large_file` directly on the listed object handle to stop storage billing. `b2client` caches listed `*b2.Object` handles by `fileID` so canceling from the drawer avoids a second list call.
    *   **Live B2 verification (2026-12-09):** `TestLiveB2_Stage3C_DownloadURLAndUnfinished` (`PASS`, `0.88s`) verified `b2.ListUnfinished` (`86 ms`, `count=0`) and `b2.Object.AuthURL` (`170 ms`, `valid_seconds=300`, `attachment=true`, key with spaces) returning `HTTP 200` on a live `allPrivate` bucket.

## Stage 4 Implementation Notes (4A)

*   **Streaming In-App Media Preview (Stage 4A):** `NewPreviewMiddleware` hooks into Wails v3 `AssetOptions.Middleware` at `GET /_preview?bucket=...&key=...&fileId=...`, streaming `b2.Bucket.DownloadFileByID`, `b2.Object.NewReader`, and `b2.Object.NewRangeReader` (HTTP `206 Partial Content` / `416` with `Accept-Ranges: bytes` for media seeking) directly over HTTP with `io.Copy`, `X-Content-Type-Options: nosniff`, `Cache-Control: private, no-store`, CSP `sandbox`, and `text/plain` downgrade for HTML.
*   **Live B2 verification (2026-12-09):** `TestLiveB2_Stage4A_PreviewRange` (`PASS`, `2.33s`) verified `NewPreviewMiddleware` with `Range: bytes=0-63` returning `HTTP 206` (`Content-Range: bytes 0-63/12613938`, `Content-Type: image/jpeg`) against a live `allPrivate` bucket.
