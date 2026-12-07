# B2 Desktop: Backblaze B2 Client & SDK Evaluation App

* **Author:** Danny Trujillo
* **Date:** 2026-12-07

## Overview

B2 Desktop is an open-source desktop application built with Wails v3 (Go backend, Vue 3 + TypeScript + Naive UI frontend) that wraps the official Backblaze B2 Go SDK (`github.com/Backblaze/blazer/b2`).

It serves two linked purposes:
1. Give desktop users a practical, friendly interface for managing Backblaze B2 buckets, browsing and filtering files by format, running tracked uploads and downloads, and later searching local tags/content and performing basic photo edits.
2. Evaluate `github.com/Backblaze/blazer/b2` directly in a real application to understand how it works, where it performs well, and where its API or maintenance limits show up.

Platform rollout is staged: **macOS first**, then **Linux**, then **Windows**.

## Analysis

### Key Risks & Blind Spots Identified

* **Upload progress buffering trap (`blazer/b2`):** `b2.Writer` buffers full upload chunks in memory (100 MB default) before transmitting over HTTP. Measuring bytes read from the source `io.Reader` reports RAM copy speed rather than actual network progress, causing a 50 MB upload to jump to 100% immediately and stall while transmitting.
* **Orphaned multipart uploads:** Canceling a context or crashing mid-transfer on a large file can leave unfinished large-file parts in B2 that incur storage charges unless cleanup (`b2_cancel_large_file`) is explicitly verified.
* **Restricted application keys:** Scoped keys without `listBuckets` permission fail on `ListBuckets`. The auth flow must allow connecting with a bucket-scoped key via a manual bucket-name fallback.
* **Plan vs. SDK drift:** `docs/initial-set-up-environment.md` currently lists `KeyService`, CORS management, and Rename (copy+delete), even though `blazer/b2` does not expose full app-key CRUD or CORS endpoints and has no raw auth-token escape hatch.
* **macOS Keychain prompt fatigue:** `zalando/go-keyring` invokes `/usr/bin/security`. Every rebuild of an unsigned binary during `wails3 dev` changes the binary hash, triggering repeated macOS Keychain prompts. Additionally, because `go-keyring` has no `List()` method, the local non-secret account index (`os.UserConfigDir()`) can drift if a user deletes an entry in Keychain Access.
* **Hidden B2 API & egress costs:** B2 has no server-side extension filter, tag index, or full-text search. Bucket-wide listing burns Class C transactions (per 1,000 files), and Stage 2 full-content indexing requires downloading objects from B2 (Class B transactions + egress bandwidth beyond free tiers).
* **State ownership ambiguity:** Transfer queues, cancellation, and a Stage 2 SQLite index are stateful Go subsystems; Pinia should act strictly as a reactive UI projection rather than the source of truth.
* **Image IPC bottleneck & overwrite risk (Stage 2):** Sending multi-MB images over Wails JSON IPC as base64 will stall the UI; Wails v3 custom `AssetHandler` HTTP streaming is needed. Re-uploading an edited photo creates a new B2 file version (billing both versions unless lifecycle rules exist) and risks silent overwrite without checking `FileID`/`SHA1`.

### Inventive Contradictions & Transforms

1. **Good desktop UX vs. `blazer/b2` limitations**
   * *Transform (Turn Harm into Benefit):* Treat SDK evaluation as a visible artifact. Keep a structured `docs/blazer-evaluation.md` (and optional diagnostics view) documenting every `blazer` quirk, latency profile, and unsupported endpoint, with direct links to the Backblaze Web Console for unsupported admin tasks.
2. **Fast tag/content search vs. zero unexpected egress cost**
   * *Transform (Separate in Time / Progressive Indexing):*
     * **Tier 1 (Zero egress):** Index file names, paths, extensions, sizes, timestamps, and B2 `fileInfo` metadata from normal browse listings.
     * **Tier 2 (Zero extra egress):** Extract tags, EXIF, and PDF/Word text automatically when files are uploaded or downloaded through the app.
     * **Tier 3 (Explicit opt-in):** Deep-index an existing bucket/folder only after a pre-flight confirmation showing file count, total download size, and estimated Class B/egress impact.
3. **Accurate upload progress vs. `blazer` chunk buffering**
   * *Transform (Instrument the Boundary Below):* Check if `blazer` accepts a custom `http.RoundTripper` to count actual wire bytes sent; otherwise report explicit transfer phases (`Buffering -> Uploading -> Finalizing`) plus per-chunk completion so the UI never displays fake 100% progress.
4. **Safe photo editing vs. B2 object immutability**
   * *Transform (Use Native Versioning):* Default edited photo saves to either "Save as Copy" or a new B2 version (turning B2 versioning into edit history), while warning when the target bucket has no lifecycle rule to clean up old versions.

### Ideal Final Result

A single-binary, macOS-first B2 desktop app where every B2 data-plane call goes cleanly through `blazer/b2`, every SDK capability and limitation is measured and documented without silent S3 fallbacks, transfers and browsing never trigger surprise B2 bills or fake progress bars, and Stage 2 search and photo editing reuse local caches and B2 metadata/versioning without unnecessary egress.

## Goals vs. Non-Goals

* **In-Scope Goals:**
  * **Stage 1A (Read Path — macOS):** Multi-account auth via OS keyring (`zalando/go-keyring`) + local non-secret account index with missing-credential recovery and restricted-key fallback; bucket list/create/delete/type; prefix/delimiter file browser with current-view format filters (PDF, images, videos, docs).
  * **Stage 1B (Transfers — macOS):** Upload and download queue with concurrency control, cancellation via `context.Context`, accurate progress/phase reporting, file delete, and verified large-file cancel cleanup.
  * **SDK Evaluation Record:** Document `blazer/b2` behavior, performance, and API gaps as each milestone is built.
  * **Stage 2 (Organizer & Media):** Local SQLite (`modernc.org/sqlite` + FTS5) index for tag and full-text content search using deterministic rules + progressive indexing; lightweight photo editing (or external-editor watch-and-reupload); Linux then Windows builds.
* **Out-of-Scope Non-Goals:**
  * Replacing `blazer/b2` with Backblaze's S3-compatible API (`aws-sdk-go-v2`).
  * B2 control-plane admin features missing from `blazer` in Stage 1 (application key CRUD, CORS management).
  * Non-atomic server-side Rename (copy + delete) and File Versions UI in Stage 1.
  * AI/LLM auto-tagging in Stage 1 or early Stage 2 (keep a `Tagger` interface for optional future use).
  * Folder sync/mirroring, auto-update, code signing/notarization for Windows/Linux during macOS MVP, and 3-OS CI matrix in Stage 1.

## Alternatives Weighed

* **Backblaze S3-compatible API (`aws-sdk-go-v2`) vs. `github.com/Backblaze/blazer/b2`:** Rejected by author for this project because a primary goal is learning how `blazer/b2` works, including its advantages and limitations.
* **Raw B2 Native REST API vs. `blazer/b2`:** Rejected for core data-plane operations for the same learning goal; may only be considered later if an explicit unsupported endpoint is needed after documenting the `blazer` gap.
* **AI auto-tagging vs. Deterministic Rules + SQLite FTS5:** AI deferred by author/analysis due to external API key/privacy friction (cloud AI) or multi-GB model/RAM overhead (local AI). Deterministic rules + local FTS5 cover format filtering, tags, and content search offline at zero cost.
* **Embedded Canvas photo editor vs. "Open in External Editor + Watch & Re-upload" (Stage 2):** Open trade-off to decide before Stage 2. Embedded Canvas limits edits to basic crop/rotate/resize; external-editor watch supports any file type (images, PDFs, Word docs) with far less custom UI code.
* **`modernc.org/sqlite` (pure Go) vs. `mattn/go-sqlite3` (CGO) for Stage 2:** Prefer `modernc.org/sqlite` to avoid CGO cross-compilation friction across macOS, Linux, and Windows while still getting FTS5.
* **3-OS CI matrix on day one vs. macOS-first CI:** Deferred Linux and Windows runners until macOS MVP works end-to-end, matching the staged platform rollout.

## Key Decisions & Staging for Next Steps

Resolved decisions to carry into `/egm:egm-draft`:
1. **Stage 1 scope locked:** Drop `KeyService`, CORS, Rename, and File Versions from Stage 1. Stage 1 covers Auth (multi-account + restricted-key fallback), Buckets (list/create/delete/type), Browse (prefix/delimiter + current-view format filter), and Transfers (upload/download/cancel/progress + delete).
2. **SDK evaluation artifact:** Maintain `docs/blazer-evaluation.md` alongside implementation to record `blazer/b2` capabilities, quirks, and missing endpoints.
3. **Upload progress approach:** Check `blazer/b2` for custom `http.RoundTripper` support for wire-byte progress; fall back to explicit phase (`Buffering -> Uploading -> Finalizing`) plus chunk completion if unavailable.
4. **Platform & CI staging:** Ship macOS first with macOS-only CI in Stage 1; add Linux then Windows in later stages. Use a local self-signed `codesign` cert in macOS dev to avoid repeated Keychain prompts.
5. **Stage 2 indexing & SQLite:** Use `modernc.org/sqlite` (pure Go, FTS5). Default to metadata-first + index-as-you-go (on upload/download); full-bucket content downloads remain strictly opt-in behind a size/cost confirmation. Keep deterministic rules as the default `Tagger` (AI deferred).
6. **Stage 2 photo/document editing (deferred to Stage 2 design):** Prefer "open in external editor + watch & re-upload" over a custom in-app editor unless a specific in-app transform proves necessary after Stage 1 ships.
