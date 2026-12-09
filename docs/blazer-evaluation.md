# `github.com/Backblaze/blazer/b2` Evaluation Log

*   **SDK Version:** `github.com/Backblaze/blazer v0.11.0`
*   **Wails CLI / SDK Version:** `github.com/wailsapp/wails/v3 v3.1.0`
*   **Go Toolchain:** `go1.27.4` (`darwin/arm64`)
*   **Last Updated:** 2026-12-08 (Phase 3 / Stage 1B)

## Open Question Verification

### OQ1 — Custom `http.RoundTripper` & Upload Progress Support

*   **Status:** Resolved (static `go doc` inspection).
*   **Findings:**
    *   `b2.Transport(rt http.RoundTripper) ClientOption` is exported and supported by `b2.NewClient`.
    *   `b2.WithProgress(cb func(bytesComplete, bytesTotal int64)) WriterOption` is also exported on `b2.Object.NewWriter`.
    *   Per `go doc b2.WithProgress`: counts cumulative upload payload bytes as they are read (retried bytes are not double-counted; total is known when `ReadFrom` receives an `io.Seeker`, otherwise `-1`). `bytesComplete == bytesTotal` does **not** guarantee B2 acceptance—callers must still wait for `Writer.Close()` and check its error.
*   **Impact on Stage 1:** Use `b2.Transport` (context-tagged wire byte counter) or `b2.WithProgress` combined with explicit `finalizing` state before `Writer.Close()` returns so the UI never shows premature completion.

### OQ2 — `b2.Writer` Large-File Cancellation Cleanup

*   **Status:** Partially resolved (static `go doc`; runtime verification against a real B2 bucket pending Phase 3).
*   **Findings:**
    *   `b2.WithCancelOnError(ctxf func() context.Context, errf func(error)) WriterOption` is exported in `v0.11.0`.
    *   Per `go doc b2.WithCancelOnError`: when a large-file upload encounters a permanent error (including context cancellation), the writer obtains a fresh context from `ctxf` (which should have a bounded deadline) and invokes `b2_cancel_large_file`. `Writer.Close()` waits for `errf` to finish.
    *   `b2.Object.Cancel(ctx)` is also exported for explicit cancellation of unfinished large files.
    *   `blazer` documentation explicitly warns that unfinished large files remain billed until finished or canceled and recommends configuring `LifecycleRule.DaysUnfinishedUntilCanceled` on buckets.

### OQ3 — Restricted-Key `Bucket()` & Pagination Cursor Serialization

*   **Status:** Cursor findings resolved (static `go doc`); restricted-key `Client.Bucket()` runtime behavior pending Phase 2 / real B2 bucket smoke test.
*   **Findings:**
    *   **No `b2.Cursor` type exists** in `github.com/Backblaze/blazer/b2 v0.11.0`.
    *   `Bucket.List(ctx, opts ...ListOption)` returns `*b2.ObjectIterator` exposing only `Next() bool`, `Object() *b2.Object`, and `Err() error`.
    *   Supported `ListOption` values are `ListDelimiter`, `ListPrefix`, `ListPageSize`, `ListHidden`, `ListUnfinished`, and `ListLocker`.
    *   **Impact on Stage 1:** Because `ObjectIterator` does not expose an exportable B2 pagination token (`startFileName`/`nextFileName`), stateless cursor serialization of a `b2.Cursor` struct is not possible directly through `blazer/b2`. In Phase 2, `internal/b2client` will wrap `Bucket.List` with `ListPageSize(limit)` and maintain a short-lived server-side iterator cache keyed by opaque cursor tokens (evicted on completion, error, or TTL) to preserve bounded-page IPC calls without scanning the full bucket.
    *   `Client.Bucket(ctx, name)` is exported; whether it succeeds for a bucket-scoped application key lacking `listBuckets` capability will be verified in Phase 2 against a real restricted key.

## Notable API Coverage Observed in `v0.11.0`

*   **Data plane:** `Bucket.List`, `Object.NewWriter` (with `ChunkSize`, `ConcurrentUploads`, `UseFileBuffer`, `Resume`, `WithProgress`, `WithCancelOnError`), `Object.NewReader`, `Object.NewRangeReader`, `Bucket.DownloadFileByID`, `Object.Delete`, `Object.Hide`, `Bucket.Copy`, `Bucket.Compose`.
*   **Control plane (present in `v0.11.0`, out of Stage 1 scope per NG2):** `Client.CreateKey`, `Client.ListKeys`, `Bucket.CreateKey`, `CORSRule` via `BucketAttrs`, `LifecycleRule`, `ReplicationConfiguration`, `NotificationRules`.
*   **Gaps / Caveats:**
    *   No public pagination cursor export on `b2.ObjectIterator` (requires server-side iterator handle for paged RPC APIs).
    *   `b2.Writer` buffers `ChunkSize` (default 100 MB, minimum 5 MB) per `ConcurrentUploads` worker in memory unless `UseFileBuffer` is enabled.

## Stage 1 Implementation Notes (Phases 2–3)

*   **Upload Progress & Cancellation:** `internal/b2client.blazerBucket.NewWriter` wires both `b2.WithProgress` (bound via context callback) and `b2.WithCancelOnError` (with a 30-second bounded cancel context) alongside `ChunkSize = 50 MB` and `ConcurrentUploads = 1`. `TransferService` emits explicit `queued -> buffering -> uploading -> finalizing -> completed` phases so the UI never displays 100% before `Writer.Close()` returns.
*   **Pagination Cache:** `internal/b2client.blazerBucket` caches `*b2.ObjectIterator` handles under a 5-minute TTL keyed by opaque UUID tokens, and `blazerClient` caches bucket handles per bucket name so "Load More" calls advance the existing iterator without rescanning.
*   **Pending Manual Real-Bucket Smoke Tests:**
    1. Verify `Client.Bucket(ctx, default_bucket)` with a real bucket-scoped B2 key lacking `listBuckets` (OQ3 runtime check).
    2. Cancel a >100 MB upload mid-flight and confirm zero unfinished large-file parts remain in the Backblaze Web Console (OQ2 runtime check).
