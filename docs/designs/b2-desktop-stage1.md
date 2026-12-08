# B2 Desktop: Backblaze B2 Client & SDK Evaluation App (Stage 1 — macOS MVP)

*   **Author:** Danny Trujillo
*   **Status:** Proposed
*   **Date:** 2026-12-07

--------------------------------------------------------------------------------

## Overview

B2 Desktop is an open-source desktop application for managing Backblaze B2 cloud storage, built with Wails v3 (Go backend and Vue 3 + TypeScript frontend), PostgreSQL 19 (with Docker Compose), and the official Backblaze B2 Go SDK (`github.com/Backblaze/blazer/b2`).

This document specifies **Stage 1 (macOS MVP)**: secure multi-account management, bucket administration, prefix-based file browsing with format filtering, and tracked file uploads and downloads. Stage 1 also establishes a structured evaluation record (`docs/blazer-evaluation.md`) to measure `blazer/b2`'s real-world behavior, performance, and API limitations.

Stage 2 features—PostgreSQL full-text and tag search (`tsvector`/GIN) with progressive indexing, local editing/re-upload workflows, and Linux/Windows packaging—are deferred until Stage 1 meets G1–G7 on macOS.

## The Problem

Backblaze B2 users currently choose between two workflows with notable trade-offs:
1. **Backblaze Web Console:** Lacks a persistent transfer queue with cancellation, has high latency for large or frequent transfers, and is not built for daily cross-bucket browsing or filtering.
2. **CLI tools (`b2`, `rclone`) or generic multi-cloud clients (Cyberduck):** Effective for power users, but generic clients hide B2-specific semantics and do not support B2-focused media/document organization (format filtering, tags, content search, and local editing).

At the same time, developers evaluating `github.com/Backblaze/blazer/b2` lack a reference desktop application that exercises the SDK across authentication, restricted keys, bucket operations, and large-file multipart transfers while documenting where `blazer` works well and where it falls short.

**Proposed Solution:** Build a macOS-first desktop application that wraps `blazer/b2` directly for all B2 data-plane operations, stores non-secret application state (accounts, transfer history, and future search indexes) in PostgreSQL 19, isolates B2 credentials in the macOS Keychain, and records every observed SDK behavior and limitation as development progresses.

## Goals

*   **G1 — End-to-End B2 Workflow via `blazer/b2` Only:** Execute all Backblaze B2 operations (auth, bucket list/create/delete/type update, file list, upload, download, delete) exclusively through `github.com/Backblaze/blazer/b2`, with zero S3 API or raw B2 REST fallbacks in Stage 1.
*   **G2 — Secure Multi-Account Auth with Restricted-Key Support:** Allow users to add, switch, and remove multiple B2 accounts. Keep `keyID` and `appKey` exclusively in the macOS Keychain (`zalando/go-keyring`), store non-secret account metadata in PostgreSQL, handle missing Keychain entries without crashing, and support bucket-scoped keys that lack `listBuckets` permission via manual bucket-name entry.
*   **G3 — Paginated, Bounded-Cost File Browsing:** Let users browse buckets by folder prefix (`/`) with pagination and filter currently loaded objects by file format (PDF, images, videos, documents, all) without triggering unrequested bucket-wide scans or extra B2 Class C transactions.
*   **G4 — Phase-Accurate, Cancellable Transfers:** Provide a backend-managed upload and download queue with concurrency limits, cancellation via `context.Context`, accurate progress/phase reporting (avoiding premature 100% progress from `b2.Writer` chunk buffering), and verified cleanup of canceled large-file uploads.
*   **G5 — Persistent State in PostgreSQL 19:** Store non-secret account metadata and transfer history in PostgreSQL 19 (`pgx/v5`), runnable locally via a single `docker-compose.yml` command or a user-supplied PostgreSQL DSN.
*   **G6 — Documented `blazer/b2` Evaluation:** Maintain `docs/blazer-evaluation.md` capturing verified SDK capabilities, performance notes, chunk-buffering behavior, error handling, and missing B2 endpoints.
*   **G7 — Reproducible macOS Build & CI:** Deliver a working macOS desktop build (`wails3 dev` and `wails3 package`) with automated unit tests (`go test ./...`, Vitest) and a passing macOS GitHub Actions workflow.

## Non-Goals

*   **NG1 — Alternative B2 Backends:** Replacing `blazer/b2` with Backblaze's S3-compatible API (`aws-sdk-go-v2`) or hand-written B2 Native REST endpoints in Stage 1.
*   **NG2 — Unsupported Control-Plane Admin Features:** Application key CRUD (`KeyService`), bucket CORS editing, non-atomic server-side Rename (copy + delete), and File Versions UI in Stage 1. Unsupported B2 features link out to the Backblaze Web Console.
*   **NG3 — Stage 2 Search, Indexing & Photo Editing:** Automatic content downloading, PDF/Word text extraction, PostgreSQL `tsvector` full-text search, deterministic tag rules, AI/LLM auto-tagging, and in-app or external photo editing.
*   **NG4 — Linux & Windows Packaging in Stage 1:** Building, signing, or running CI for Linux or Windows installers before macOS MVP is complete.
*   **NG5 — Sync, Auto-Update & Notarization:** Background folder mirroring/sync, in-app auto-updaters, and Apple notarization/Developer ID release pipelines.

## Open Questions

*   **OQ1 — `blazer/b2` Custom Transport Support:** Does the latest `github.com/Backblaze/blazer/b2` release expose a `ClientOption` for injecting a custom `http.RoundTripper` (to measure wire-level upload bytes), or must Stage 1 rely on explicit transfer phases (`Buffering -> Uploading -> Finalizing`) plus chunk-completion events? *(To be verified via `go doc` immediately after `go get`.)*
*   **OQ2 — `b2.Writer` Large-File Cancellation Cleanup:** When `context.Context` is canceled mid-upload on a multi-part file in `blazer/b2`, does `b2.Writer.Close()` automatically invoke `b2_cancel_large_file`, or do unfinished parts remain billed in B2? *(To be verified against a real test bucket during Stage 1B.)*
*   **OQ3 — `blazer/b2` Restricted-Key Bucket Lookup & Cursor Serialization:** Does `b2.Client.Bucket(ctx, name)` succeed for bucket-scoped keys lacking `listBuckets` permission (or does it call `b2_list_buckets`), and how does `b2.Cursor` serialize cleanly across stateless Wails IPC pagination calls? *(To be verified via `go doc` and a restricted test key during Stage 1A.)*

## Critical User Journeys (CUJs)

### CUJ 1: Connect a B2 Account (Standard or Bucket-Scoped Key)

*   **Given:** PostgreSQL 19 is running (local Docker Compose or configured DSN) and the user launches B2 Desktop on macOS with no accounts configured.
*   **When:** The user opens the Accounts view, enters an account label, `keyID`, `appKey` (and optional bucket name for a restricted key), and clicks "Add Account".
*   **Then:** The backend validates credentials against Backblaze B2 via `blazer/b2`, stores `keyID`/`appKey` in the macOS Keychain, saves non-secret account metadata (ID, label, key scope, optional bucket name) in PostgreSQL, and displays the account as active without writing any B2 secret to PostgreSQL or disk files.

### CUJ 2: Recover from a Missing Keychain Credential

*   **Given:** An account exists in PostgreSQL, but its secret was manually deleted from macOS Keychain Access.
*   **When:** The user selects that account to browse buckets.
*   **Then:** The app does not crash or silently hide the account; it displays a "Credentials missing from Keychain — re-authenticate" prompt that lets the user re-enter `keyID`/`appKey` or remove the stale account record.

### CUJ 3: Browse Buckets and Filter Loaded Files by Format

*   **Given:** The user has an active B2 account connected.
*   **When:** The user selects a bucket, navigates into a folder prefix (`/` delimiter), paginates through results via "Load More", and selects a format filter (e.g., "PDF" or "Images").
*   **Then:** The Browser view filters the currently loaded prefix items client-side by file extension/content type in-memory without issuing extra B2 list requests, displays a count of matching items versus total loaded items, and indicates when additional unfiltered pages remain on B2 (e.g., `"0 PDFs in first 200 items — Load more"`).

### CUJ 4: Upload a Large File with Phase-Accurate Progress and Cancel Support

*   **Given:** The user is viewing a bucket prefix in the Browser view.
*   **When:** The user selects a file (including a large file exceeding one chunk) to upload, watches the Transfers view, and optionally clicks "Cancel" mid-transfer.
*   **Then:** The backend enqueues the upload, emits progress/phase updates (`Queued -> Buffering -> Uploading -> Finalizing -> Done` or wire bytes if supported), persists the final transfer record in PostgreSQL, and on cancellation cancels the transfer `context.Context` and transitions the transfer to `canceled` without leaving a silently failed state in the UI.

### CUJ 5: Download or Delete a File

*   **Given:** The user sees an object in the Browser view.
*   **When:** The user triggers a download (choosing a destination via native macOS save dialog) or deletes the file after a confirmation dialog.
*   **Then:** Downloads stream to disk via `blazer/b2` with byte-level progress and a recorded entry in PostgreSQL transfer history; deletions remove the selected object version (`fileID`) via `blazer/b2`, refresh the current prefix listing, and report any B2 error verbatim.

## Technical Plan (Architecture)

### High-Level Architecture

The Go backend is the single source of truth for B2 sessions, credential access, transfer execution, and PostgreSQL persistence. The Vue 3 frontend holds only reactive UI projections (Pinia) hydrated from Wails v3 generated bindings and updated by throttled backend events.

```text
+-----------------------------------------------------------------------------+
| Frontend: Vue 3 + TypeScript + Naive UI + Pinia + Vue Router                |
| Views: DbSetup | Accounts | Buckets | Browser | Transfers (+ App.vue banner)|
+--------------------------------------+--------------------------------------+
                                       | Wails v3 RPC Bindings (async TS)
                                       | Wails v3 Events (transfer:updated, db:status)
+--------------------------------------v--------------------------------------+
| Go Backend (Wails v3 App — main.go)                                         |
| +---------+ +-----------+ +-------------+ +-----------+ +-----------------+ |
| |DbService| |AuthService| |BucketService| |FileService| | TransferService | |
| +----+----+ +-----+-----+ +------+------+ +-----+-----+ +--------+--------+ |
|      |            |              |              |                |          |
|      |      +-----v-----+  +-----v--------------v----------------v--------+ |
|      |      |internal/  |  | internal/b2client (adapter + log/slog)       | |
|      |      |creds      |  |   wraps github.com/Backblaze/blazer/b2       | |
|      |      |(keyring)  |  +----------------------+-----------------------+ |
|      |      +-----+-----+                         |                         |
| +----v------------v----------+                    |                         |
| | internal/config +          |                    |                         |
| | internal/db (pgxpool/v5)   |                    |                         |
| | embedded SQL migrations    |                    |                         |
| +-------------+--------------+                    |                         |
+---------------|-----------------------------------|-------------------------+
                | TCP (DSN / Docker)                | HTTPS (B2 Native API)
      +---------v---------+                +--------v--------+
      | PostgreSQL 19     |                | Backblaze B2    |
      | (Docker / Remote) |                | Cloud Storage   |
      +-------------------+                +-----------------+
```

### Component Responsibilities

#### 1. `internal/b2client` — `blazer/b2` Adapter
*   Defines a narrow Go interface (`Factory`, `Client`, `Bucket`, `Writer`, `Reader`) covering only the operations used in Stage 1.
*   Provides two implementations: a real implementation backed directly by `github.com/Backblaze/blazer/b2`, and an in-memory fake for `go test ./...`.
*   Records operation latency and raw SDK error strings via `log/slog` to feed `docs/blazer-evaluation.md`.
*   Handles restricted-key auth: when `ListBuckets` fails with a permission error on an account marked `is_restricted`, `BucketService` opens the configured `default_bucket` directly via `b2.Client.Bucket(ctx, name)` (behavior subject to OQ3 verification).

#### 2. `internal/creds` — OS Keychain Store
*   Wraps `github.com/zalando/go-keyring` behind a `Store` interface (`Set`, `Get`, `Delete`).
*   Stores secrets under service name `com.b2desktop.app` and key `account:<uuid>` as a JSON payload containing `key_id` and `app_key`.
*   Maps missing keychain entries to a typed `ErrCredentialMissing` error so the UI prompts for re-authentication (CUJ 2) rather than failing silently.
*   Never logs, prints, or writes `key_id` or `app_key` to PostgreSQL or config files.

#### 3. `internal/db` — PostgreSQL Persistence & Bootstrap
*   Uses `github.com/jackc/pgx/v5/pgxpool` for connection pooling. Stage 1 targets single-user, single-machine PostgreSQL usage (local Docker Compose defaulting to PostgreSQL 19, or a personal PostgreSQL 16+ DSN); multi-machine or team sharing requires per-client/user scoping in Stage 2.
*   Reads the PostgreSQL DSN in priority order: `B2DESKTOP_DATABASE_URL` env var -> local config file (`os.UserConfigDir()/b2desktop/config.json`, which may contain a PostgreSQL DSN with credentials) -> default local Docker Compose DSN (`postgres://b2desktop:b2desktop@localhost:5432/b2desktop?sslmode=disable`).
*   **Startup Resilience & Reconnection:** If PostgreSQL is unreachable at launch, the app starts in degraded mode (`db:status = disconnected`) and routes to `DbSetupView`, showing the exact `docker compose up -d` command and a DSN form + "Test & Connect" button. Clicking "Test & Connect" connects the pool, runs embedded migrations, initializes services, and emits `db:status = connected` without requiring an app restart. If PostgreSQL becomes unreachable mid-session, the app emits `db:status = disconnected`, surfaces a non-blocking reconnect banner, and avoids panicking in-flight transfers. The app does not shell out to `docker`.
*   **Embedded Migrations:** Numbered SQL files embedded via `embed.FS` run inside a transaction on startup, tracked in a `schema_migrations` table.

**Stage 1 PostgreSQL Schema:**

```sql
CREATE TABLE schema_migrations (
    version INT PRIMARY KEY,
    applied_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE accounts (
    id UUID PRIMARY KEY,
    label TEXT NOT NULL UNIQUE,
    key_id_hint TEXT NOT NULL,          -- last 4 chars only, never full keyID
    default_bucket TEXT,                -- required when is_restricted = TRUE
    is_restricted BOOLEAN NOT NULL DEFAULT FALSE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CHECK (NOT is_restricted OR (default_bucket IS NOT NULL AND default_bucket <> ''))
);

CREATE TABLE transfers (
    id UUID PRIMARY KEY,
    account_id UUID NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    direction TEXT NOT NULL CHECK (direction IN ('upload', 'download')),
    bucket_name TEXT NOT NULL,
    object_key TEXT NOT NULL,
    local_path TEXT NOT NULL,
    size_bytes BIGINT NOT NULL DEFAULT 0,
    bytes_transferred BIGINT NOT NULL DEFAULT 0,
    status TEXT NOT NULL CHECK (status IN ('pending', 'active', 'completed', 'canceled', 'failed')), -- transient phases (buffering, uploading, downloading, finalizing) live in memory and transfer:updated events
    error_message TEXT,
    started_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    finished_at TIMESTAMPTZ
);

CREATE INDEX idx_transfers_account_started ON transfers (account_id, started_at DESC);
```

#### 4. `internal/b2svc` — Wails v3 Services
*   **`DbService`**: `Status`, `TestConnection`, `ConnectAndSave` (manages degraded-mode connection, embedded migration execution, and `db:status` event emission).
*   **`AuthService`**: `ListAccounts`, `AddAccount` (validates credentials against B2 via `b2client`, writes Keychain first then inserts into `accounts`, rolling back Keychain if DB insert fails), `SetActiveAccount`, `ReauthenticateAccount`, `RemoveAccount` (checks `HasActiveTransfers(accountID)` via `ActiveTransferChecker` and rejects removal while transfers are active for that account; otherwise removes Keychain and `accounts` records).
*   **`BucketService`**: `ListBuckets`, `CreateBucket`, `DeleteBucket`, `UpdateBucketType` (`allPublic`/`allPrivate`).
*   **`FileService`**: `ListObjects(bucket, prefix, cursor, limit)` returning synthetic folder prefixes (`/` delimiter) and file items (`name`, `size`, `contentType`, `uploadTimestamp`, `fileID`, `nextCursor`); `DeleteObject(bucket, key, fileID)` (deletes the specific listed `fileID`; older B2 versions remain untouched unless deleted separately).
*   **`TransferService`**:
    *   Manages a bounded worker pool (default 2 concurrent transfers, configurable 1–5 via `config.json`) with static `b2.Writer` tuning (`ChunkSize = 50 MB`, `ConcurrentUploads = 1` per upload) so worst-case upload buffer RAM stays bounded at <= 250 MB.
    *   Captures the originating per-account `b2.Client` at enqueue time so account switches do not disrupt in-flight transfers, supports per-transfer cancellation via `context.Context`, and reconciles any stale `pending`/`active` PostgreSQL rows to `failed` (`"interrupted by application shutdown"`) on startup.
    *   Persists transfer rows to PostgreSQL on enqueue and on terminal state (`completed`, `canceled`, `failed`); emits throttled `transfer:updated` Wails events (at most once every 250ms per transfer) for live UI progress.
    *   **Upload progress:** Counts wire bytes via a custom `http.RoundTripper` if supported by `blazer/b2` (see OQ1); otherwise reports explicit phases (`queued -> buffering -> uploading -> finalizing`) plus chunk progress so the UI never displays premature 100% completion while `b2.Writer` flushes buffered chunks.
    *   **Download safety:** Streams `b2.Reader` through a byte-counting reader to a unique temp file in the destination directory, atomically renames to `<dest>` only after full read and flush/close verification, and deletes the temp file on error or cancellation.

#### 5. `frontend/` — Vue 3 + TypeScript UI
*   **Views:** `DbSetupView`, `AccountsView`, `BucketsView`, `BrowserView` (virtualized Naive UI `NDataTable`, prefix breadcrumbs, client-side format filter pills: `All`, `PDF`, `Images`, `Videos`, `Documents`), `TransfersView` (active queue + PostgreSQL history).
*   **Native Dialogs:** Uses Wails v3 native macOS file-open and save dialogs for upload selection and download destinations.
*   **Unsupported Feature Links:** Where users might expect App Keys or CORS management, displays a short note explaining `blazer/b2` scope limits with a link opening the Backblaze Web Console in the system browser.

#### 6. `docker-compose.yml` — Local PostgreSQL 19
*   Provides a single-command local PostgreSQL 19 (`postgres:19-alpine`) service with a persistent named volume (`b2desktop_pgdata`), port `5432`, and `pg_isready` healthcheck.

## Alternatives Considered

### Alternative A: Backblaze S3-Compatible API (`aws-sdk-go-v2`) Instead of `blazer/b2`

*   **Pros:** Actively maintained AWS SDK; broader community examples; native support for multipart upload progress hooks and standard S3 tooling.
*   **Cons:** Bypasses Backblaze's native B2 Go SDK entirely, defeating the project's learning and SDK-evaluation goal; omits B2-native concepts.
*   **Reason for Rejection:** A primary goal of this project is to directly use and evaluate `github.com/Backblaze/blazer/b2` to understand its capabilities, quirks, and limitations.

### Alternative B: Raw B2 Native REST API Calls Instead of `blazer/b2`

*   **Pros:** Complete coverage of every B2 endpoint (including application key CRUD and bucket CORS) and full control over HTTP upload streaming and progress tracking.
*   **Cons:** Requires hand-writing token refresh, upload-URL pooling, retries, and large-file part management; bypasses evaluating `blazer/b2`.
*   **Reason for Rejection:** Core data-plane operations must use `blazer/b2` directly. Unsupported control-plane endpoints are documented as SDK gaps rather than worked around with raw HTTP in Stage 1.

### Alternative C: Embedded Local Storage (JSON in Stage 1, `modernc.org/sqlite` in Stage 2) Instead of PostgreSQL

*   **Pros:** Zero external database or Docker requirement for desktop users; single-binary startup with no connection setup screen.
*   **Cons:** Does not exercise Go PostgreSQL drivers (`pgx/v5`) or PostgreSQL `tsvector`/GIN full-text search planned for Stage 2, and cannot later scale to multi-machine/shared indexes without a database migration.
*   **Reason for Rejection:** Standardizing on PostgreSQL 19 (`pgx/v5`) with Docker Compose provides one relational and full-text engine across Stage 1 and Stage 2, with a direct path to multi-machine scoping in Stage 2.

### Alternative D: Dual Storage Backends (SQLite Default + Optional PostgreSQL)

*   **Pros:** Preserves zero-setup desktop launch while still supporting PostgreSQL for dev or team setups.
*   **Cons:** Requires maintaining two SQL dialects, two migration tracks, and two full-text search implementations (SQLite FTS5 vs. PostgreSQL `tsvector`/GIN).
*   **Reason for Rejection:** Maintaining parallel SQL dialects, migration tracks, and full-text search engines across Stage 1 and Stage 2 adds ongoing maintenance cost compared to standardizing on PostgreSQL.

### Alternative E: AI/LLM Auto-Tagging in Stage 1 or Early Stage 2

*   **Pros:** Semantic categorization of documents and photos without writing manual rules.
*   **Cons:** Cloud AI requires user API keys and sends private files to third-party servers; local AI requires multi-GB models and high local RAM/CPU overhead.
*   **Reason for Rejection:** Stage 1 focuses on core B2 operations, and Stage 2 starts with offline, zero-cost deterministic rules plus PostgreSQL full-text indexing.

### Alternative F: Three-OS CI Matrix (`macos`, `linux`, `windows`) in Stage 1

*   **Pros:** Catches platform packaging issues across all three operating systems early.
*   **Cons:** Adds Linux (WebKitGTK, `libsecret`) and Windows (WebView2, NSIS) build/debug overhead before the core macOS application works end-to-end.
*   **Reason for Rejection:** Platform rollout is macOS first, then Linux, then Windows; CI expands as each OS enters scope.

## Non-Functional Requirements

*   **Security & Privacy:**
    *   `keyID` and `appKey` are stored exclusively in the macOS Keychain via `zalando/go-keyring` and never written to PostgreSQL, `config.json`, or logs.
    *   `accounts.key_id_hint` stores at most the last 4 characters of `keyID` for UI identification.
    *   PostgreSQL credentials stored in `config.json` must use `0600` file permissions; `B2DESKTOP_DATABASE_URL` is supported for environments that avoid storing DSNs on disk. Document TLS (`sslmode=require` or `verify-full`) in `README.md` as the recommended setting for non-localhost PostgreSQL DSNs.
*   **macOS Dev Ergonomics (Keychain Prompt Fatigue):**
    *   Because `zalando/go-keyring` invokes `/usr/bin/security`, rebuilding an unsigned binary during `wails3 dev` changes its signature and causes repeated macOS Keychain password prompts.
    *   Document a one-time local self-signed `codesign` certificate setup in `README.md` so macOS remembers "Always Allow" across dev builds.
*   **Performance & B2 API Cost Safety:**
    *   `BrowserView` uses a virtualized table (`NDataTable`) and paginated `ListObjects` calls (default page size 200, max 1000, appended via "Load More"), bounding each browse request to one page rather than scanning the full bucket.
    *   Format filtering in Stage 1 runs strictly on the currently loaded items in memory, never triggers extra B2 requests, and indicates when more unfiltered pages remain on B2.
    *   `TransferService` throttles `transfer:updated` IPC events to at most 4 updates/second per transfer, caps concurrent transfers (default 2, max 5), and statically sets `b2.Writer` `ChunkSize = 50 MB` and `ConcurrentUploads = 1` to keep worst-case upload buffer RAM <= 250 MB.
*   **Rollout & Reproducibility:**
    *   Pin exact `wails3` CLI version and Go module versions in `go.mod` and `.github/workflows/build.yml`.
    *   Run `wails3 doctor` and `go doc github.com/Backblaze/blazer/b2` as the first verification gate before writing service code.

## Risks & Mitigations

*   **Orphaned Multipart Uploads on Cancel or Crash:** Canceling a large upload (OQ2) or crashing/force-quitting mid-upload can leave unfinished large-file parts in B2 incurring ongoing storage charges. *Mitigation:* Verify `b2.Writer.Close()` cancellation behavior against a real test bucket, call `CancelLargeFile` if exposed, and document B2 bucket lifecycle rules (auto-hide/delete unfinished large files after N days) in `README.md` and `docs/blazer-evaluation.md`.
*   **Wails v3 Pre-Release API Instability:** Wails v3 is under active development and bindings/dialog APIs can shift between alpha releases. *Mitigation:* Pin exact `wails3` CLI and `github.com/wailsapp/wails/v3` versions in `go.mod` and `.github/workflows/build.yml`.
*   **`blazer/b2` API Coverage & Maintenance Gaps:** Control-plane endpoints (App Keys, CORS) or custom transport hooks (OQ1) may be absent or unmaintained in `blazer/b2`. *Mitigation:* Keep all Stage 1 scope within verified `blazer/b2` capabilities, link out to the Backblaze Web Console for unsupported admin features, and record every gap in `docs/blazer-evaluation.md`.
*   **PostgreSQL / Docker Local Onboarding Friction:** Requiring PostgreSQL adds a local dependency before first use. *Mitigation:* Start in degraded mode (`DbSetupView`) with a single `docker compose up -d` command and live "Test & Connect" flow without restarting.
*   **Page-Scoped Filter UX Gaps:** Filtering only loaded items can show zero matches on page 1 when matching files exist on later pages. *Mitigation:* Display an explicit indicator with a "Load More" action whenever `nextCursor` is present.

## Additional Resources

*   Predecessor RFC (SQLite storage choice superseded by PostgreSQL 19 in this design): [b2-desktop-rfc.md](./b2-desktop-rfc.md)
*   Initial environment notes (superseded by this design for Stage 1 scope and PostgreSQL storage): [initial-set-up-environment.md](../initial-set-up-environment.md)
*   Backblaze B2 Go SDK: [github.com/Backblaze/blazer](https://github.com/Backblaze/blazer)

## Future Improvements

*   **Stage 2 — Progressive PostgreSQL Search & Tagging:** Add `files_index` and `file_tags` tables with PostgreSQL `tsvector` + GIN indexes (plus multi-machine `client_instance_id`/user scoping if shared databases are enabled). Populate Tier 1 metadata from normal browse listings (zero egress), Tier 2 text/EXIF extraction on upload/download (zero extra egress), and Tier 3 deep bucket scans only after an explicit pre-flight size/cost confirmation dialog. Use deterministic tagging rules behind a `Tagger` interface (optional AI later).
*   **Stage 2 — File & Photo Editing Workflow:** Prefer an "open in external editor + watch temp file & prompt to re-upload" workflow (works for photos, PDFs, and Word docs without building an in-app editor, using B2 file versioning + `FileID`/`SHA1` overwrite checks) unless a specific in-app image transform proves necessary.
*   **Stage 2/3 — Platform Expansion:** Add Linux (`ubuntu-latest`, WebKitGTK + `libsecret`) and then Windows (`windows-latest`, WebView2 + NSIS) builds and CI runners.
*   **Stage 2/3 — Deferred B2 Features:** Evaluate file versions UI, checksum-verified copy-then-delete multipart rename, and whether any missing `blazer` control-plane endpoints justify an opt-in raw B2 REST module.

--------------------------------------------------------------------------------

## Detailed Implementation Plan

Implementation proceeds in three ordered phases: **Phase 1 (Foundation & SDK Gate)**, **Phase 2 (Stage 1A — Auth, Buckets, Read-Only Browse & Format Filter)**, and **Phase 3 (Stage 1B — Transfers, Delete, CI & SDK Evaluation)**. Each phase ends with a mandatory build and test checkpoint.

### Service Contracts, DTOs & Runtime Wiring

*   **Degraded-Mode DB Holder (`internal/db.Store`):** All Wails services receive a shared `*db.Store` at startup in `main.go`. `Store` guards `*pgxpool.Pool` with `sync.RWMutex`; every repository method returns `db.ErrNotConnected` when the pool is `nil`. `Store.SwapPool(ctx, pool)` atomically installs a connected pool, runs `Migrate(ctx)` (bootstrapping `CREATE TABLE IF NOT EXISTS schema_migrations (version INT PRIMARY KEY, applied_at TIMESTAMPTZ NOT NULL DEFAULT NOW())` before checking versions), invokes registered `OnConnected` hooks (including `TransferRepo.MarkStaleFailed(ctx)`), and starts a 15-second background `Ping` monitor (plus query-error hook) that emits `db:status` only on connected/disconnected state transitions.
*   **Acyclic Auth ↔ Transfer Wiring:** `AuthService` implements `ClientProvider` (`ClientForAccount(ctx context.Context, accountID uuid.UUID) (b2client.Client, error)`), injected into `TransferService`. `AuthService` accepts a narrow `ActiveTransferChecker` (`HasActiveTransfers(accountID uuid.UUID) bool`) via `SetTransferChecker`, defaulting to a no-op stub in Phase 2 (Stage 1A) and wired to `TransferService` in Phase 3 (Stage 1B).
*   **Core Go Interfaces & DTOs (`internal/b2client` & `internal/b2svc`):**
    *   `b2client.Factory`: `NewClient(ctx context.Context, keyID, appKey string) (Client, error)`
    *   `b2client.Client`: `ListBuckets(ctx context.Context) ([]BucketInfo, error)`, `Bucket(ctx context.Context, name string) (Bucket, error)`, `CreateBucket(ctx context.Context, name, bucketType string) (BucketInfo, error)`
    *   `b2client.Bucket`: `Name() string`, `Delete(ctx context.Context) error`, `UpdateType(ctx context.Context, bucketType string) error`, `ListObjects(ctx context.Context, prefix, cursor string, limit int) (ListResult, error)`, `NewWriter(ctx context.Context, key string, chunkSize, concurrentUploads int) Writer`, `NewReader(ctx context.Context, key string) (Reader, error)`, `DeleteObject(ctx context.Context, key, fileID string) error`
    *   `BucketInfo`: `{ Name, ID, Type string }` where `Type` is `"allPublic"` or `"allPrivate"`.
    *   `ObjectItem`: `{ Name, FileID, ContentType string; Size int64; UploadTimestamp int64; IsFolder bool }`.
    *   `ListResult`: `{ Items []ObjectItem; NextCursor string }` (`NextCursor` is base64url-encoded JSON of `b2.Cursor`, or `""` when exhausted).
    *   `AddAccountRequest`: `{ Label, KeyID, AppKey, DefaultBucket string; IsRestricted bool }`.
    *   `AccountSessionResult` (returned by `SetActiveAccount`): `{ Account AccountDTO; CredentialsMissing bool }` so `AccountsView.vue` opens the CUJ 2 re-authentication modal deterministically without string-matching Go errors.
*   **Wails Event Payloads (JSON):**
    *   `db:status`: `{ "status": "connected" | "disconnected", "error": string }`
    *   `transfer:updated`: `{ "id": string, "accountId": string, "direction": "upload" | "download", "bucket": string, "key": string, "phase": string, "status": string, "bytesTransferred": number, "sizeBytes": number, "error": string }`
*   **Transfer Constants:** `UploadChunkSize = 50 * 1024 * 1024` (50 MB), `UploadConcurrentParts = 1`, `DefaultMaxConcurrentTransfers = 2` (clamped `1..5` from `config.json`).

### Target Files & Write Allowlist

Generated / scaffolded output globs permitted during `wails3 init`, `wails3 generate bindings`, and `wails3 package`: `build/**`, `frontend/bindings/**`.

---

#### Phase 1: Foundation, Config, PostgreSQL, Keychain & SDK Gate

#### 1. `docker-compose.yml` (Create)
*   **Type / Scope:** Local PostgreSQL container configuration.
*   **Proposed Changes:** Define a `postgres` service pinned to `postgres:19-alpine`, exposing port `5432`, using a named volume `b2desktop_pgdata`, default dev credentials (`b2desktop`/`b2desktop`, database `b2desktop`), and a `pg_isready` healthcheck.

#### 2. `go.mod`, `go.sum`, `.gitignore` (Create via `wails3 init` + `go get`)
*   **Type / Scope:** Go module manifest and repository ignore rules.
*   **Proposed Changes:** Initialize module `b2desktop` via `wails3 init -n b2desktop -t vue-ts` on Go `1.24`; pin exact versions of `github.com/wailsapp/wails/v3` (recording the installed v3 alpha tag), `github.com/Backblaze/blazer`, `github.com/zalando/go-keyring`, `github.com/jackc/pgx/v5`, and `github.com/google/uuid`. Run `go doc github.com/Backblaze/blazer/b2` to inspect OQ1 (`ClientOption` / `http.RoundTripper` support) and OQ3 (`b2.Cursor` exported fields/serialization) and record findings in `docs/blazer-evaluation.md`.

#### 3. `internal/config/config.go` (Create) and `internal/config/config_test.go` (Create)
*   **Type / Scope:** Local configuration package + unit tests.
*   **Proposed Changes:** Define `Config { DatabaseURL string; MaxConcurrentTransfers int }`. Implement `Load()` and `Save(cfg Config)` targeting `os.UserConfigDir()/b2desktop/config.json` with `0600` permissions. Resolve `DatabaseURL` in priority order: `B2DESKTOP_DATABASE_URL` env var -> `config.json` -> default local Docker DSN. Clamp `MaxConcurrentTransfers` to `1..5` (default `2`). Unit tests verify precedence, missing-file fallback, concurrency clamping, and `0600` file permissions.

#### 4. `internal/db/migrations/001_init.sql` (Create)
*   **Type / Scope:** Embedded PostgreSQL schema migration.
*   **Proposed Changes:** Create `accounts` (with `is_restricted`/`default_bucket` `CHECK` constraint), `transfers` (with `direction` and `status` `CHECK` constraints), and `idx_transfers_account_started` matching the schema in Technical Plan.

#### 5. `internal/db/db.go` (Create) and `internal/db/db_test.go` (Create)
*   **Type / Scope:** Thread-safe PostgreSQL `Store` holder, migration runner, and repositories + integration tests.
*   **Proposed Changes:** Implement `Store` (`Connect`, `SwapPool`, `Status`, `Close`, `OnConnected`, 15s `Ping` monitor emitting `db:status` on state transitions) and `Migrate(ctx)` (bootstrapping `CREATE TABLE IF NOT EXISTS schema_migrations` before applying embedded SQL files inside a transaction). Expose `AccountRepo` (`List`, `Get`, `Insert`, `Update`, `Delete`) and `TransferRepo` (`Insert`, `MarkTerminal`, `MarkStaleFailed`, `ListByAccount`). Integration tests (skipped via `t.Skip` when `B2DESKTOP_TEST_DATABASE_URL` is unset) verify migration idempotency, `is_restricted` `CHECK` constraint violation, `ON DELETE CASCADE`, `AccountRepo` CRUD, and `MarkStaleFailed` updating only `pending`/`active` rows.

#### 6. `internal/creds/keyring.go` (Create) and `internal/creds/keyring_test.go` (Create)
*   **Type / Scope:** OS Keychain credential adapter + unit tests.
*   **Proposed Changes:** Define `Credentials { KeyID string \`json:"key_id"\`; AppKey string \`json:"app_key"\` }`, `ErrCredentialMissing`, and `Store` interface (`Set`, `Get`, `Delete`). Implement `KeyringStore` over `zalando/go-keyring` (service `com.b2desktop.app`, key `account:<uuid>`) and `MemoryStore` for tests. Unit tests verify missing-entry mapping to `ErrCredentialMissing` and JSON round-trip.

*   **Phase 1 Checkpoint:** `wails3 doctor` exits with status 0; `go vet ./...` and `go test -race ./internal/config/... ./internal/creds/...` pass; `docker compose up -d && B2DESKTOP_TEST_DATABASE_URL=postgres://b2desktop:b2desktop@localhost:5432/b2desktop?sslmode=disable go test -race ./internal/db/...` passes.

---

#### Phase 2: Stage 1A — Auth, Buckets, Read-Only Browse & Format Filter

#### 7. `internal/b2client/client.go` (Create) and `internal/b2client/fake.go` (Create)
*   **Type / Scope:** `blazer/b2` adapter + in-memory test fake.
*   **Proposed Changes:** Implement `BlazerFactory` calling `b2.NewClient`, logging per-call latency and errors via `log/slog`. For OQ1: if `blazer/b2` exposes a custom `http.RoundTripper` option, install a context-aware transport reading a per-transfer progress sink from `req.Context()`; otherwise leave default transport and use phase transitions in `TransferService`. For OQ3: serialize `b2.Cursor` as base64url JSON in `ListResult.NextCursor`. Implement `FakeFactory` in `fake.go` supporting restricted-key `ListBuckets` permission errors, prefix/delimiter pagination, and cancelable readers/writers.

#### 8. `internal/b2svc/db_service.go` (Create) and `internal/b2svc/db_service_test.go` (Create)
*   **Type / Scope:** Wails service for database connection setup + unit tests.
*   **Proposed Changes:** Expose `Status() DbStatusDTO`, `TestConnection(dsn string) error`, and `ConnectAndSave(dsn string) error` (validates connection to Docker or personal PostgreSQL 16+, calls `Store.SwapPool` to run migrations and `OnConnected` hooks without app restart, saves `config.json` with `0600` permissions, and emits `db:status`). Unit tests verify failed `TestConnection`/`ConnectAndSave` preserves existing `config.json` and emits expected `db:status` transitions.

#### 9. `internal/b2svc/auth_service.go` (Create) and `internal/b2svc/auth_service_test.go` (Create)
*   **Type / Scope:** Wails authentication and session service + unit tests.
*   **Proposed Changes:**
    *   Maintain a per-account `b2client.Client` cache (keyed by `accountID`) plus active `accountID` under `sync.RWMutex`, implementing `ClientProvider` and accepting `ActiveTransferChecker` via `SetTransferChecker` (no-op default in Phase 2).
    *   `ListAccounts() ([]AccountDTO, error)` and `AddAccount(req AddAccountRequest) (AccountDTO, error)`: validates via `b2.NewClient` plus `ListBuckets` (standard key) or `Bucket(ctx, req.DefaultBucket)` (restricted key); writes Keychain first then PostgreSQL, rolling back Keychain on DB failure; stores only last-4 `key_id_hint`; maps PostgreSQL unique violation (`23505`) on `accounts.label` to `"an account with that label already exists"`.
    *   `SetActiveAccount(id string) (AccountSessionResult, error)`: loads credentials from Keychain and returns `CredentialsMissing: true` when `ErrCredentialMissing` occurs (CUJ 2).
    *   `ReauthenticateAccount(id, keyID, appKey string) error` and `RemoveAccount(id string) error` (rejects removal when `ActiveTransferChecker.HasActiveTransfers(id)` is true).
    *   Unit tests cover standard/restricted validation, duplicate-label error mapping, Keychain rollback, active-transfer removal guard, and missing-credential recovery.

#### 10. `internal/b2svc/bucket_service.go` (Create) and `internal/b2svc/bucket_service_test.go` (Create)
*   **Type / Scope:** Wails bucket management service + unit tests.
*   **Proposed Changes:** Expose `ListBuckets() ([]BucketInfo, error)`, `CreateBucket(name, bucketType string) (BucketInfo, error)`, `DeleteBucket(name string) error`, and `UpdateBucketType(name, bucketType string) error`. When active account has `is_restricted = true` and `ListBuckets` returns permission denied, call `Bucket(ctx, default_bucket)` directly (if `Bucket()` also fails for restricted keys per OQ3, return the verbatim B2 error and record the SDK gap in `docs/blazer-evaluation.md`). Unit tests verify normal and restricted-key flows.

#### 11. `internal/b2svc/file_service.go` (Create) and `internal/b2svc/file_service_test.go` (Create)
*   **Type / Scope:** Wails object browsing service (Phase 2) + deletion method (Phase 3) + unit tests.
*   **Proposed Changes:** Expose `ListObjects(bucket, prefix, cursor string, limit int) (ListResult, error)` returning synthetic `/` folders (`IsFolder: true`) and file entries with `NextCursor`. Clamp `limit` to `1..1000` (default `200` when `limit <= 0`). In Phase 3, add `DeleteObject(bucket, key, fileID string) error` deleting the specific `fileID`. Unit tests cover prefix navigation, cursor pagination, limit clamping, and version-targeted delete error propagation.

#### 12. `main.go` (Create)
*   **Type / Scope:** Wails v3 application entrypoint.
*   **Proposed Changes:** Load config via `internal/config`; initialize `*db.Store` and attempt `Connect` + `Migrate` (starting in degraded mode without exiting if unreachable); wire `KeyringStore`, `BlazerFactory`, `DbService`, `AuthService`, `BucketService`, `FileService` (and in Phase 3: `TransferService` with Wails app/window handle for native dialogs, `AuthService.SetTransferChecker(transferService)`, and `Store.OnConnected(transferService.ReconcileStale)`). Configure embedded `frontend/dist` assets and native macOS window menu.

#### 13. Frontend Core: `frontend/package.json` (Modify), `frontend/vite.config.ts` (Modify), `frontend/index.html` (Modify), `frontend/tsconfig.json` (Modify), `frontend/pnpm-lock.yaml` (Create), `frontend/src/main.ts` (Modify), `frontend/src/App.vue` (Modify), `frontend/src/router/index.ts` (Create)
*   **Type / Scope:** Frontend project setup, app shell, and routing (Node `22`, pnpm `10`).
*   **Proposed Changes:** Add `naive-ui`, `pinia`, `vue-router`, `vitest`, and `@vue/test-utils`. In `App.vue`, display a non-blocking reconnect banner whenever `db:status` transitions to `disconnected` mid-session. Configure routes `/db-setup`, `/accounts`, `/buckets`, `/browser/:bucket`, and `/transfers` with a startup route guard redirecting to `/db-setup` only when PostgreSQL has not connected at launch.

#### 14. `frontend/src/stores/app.ts` (Create), `frontend/src/stores/accounts.ts` (Create), `frontend/src/stores/browser.ts` (Create), `frontend/src/stores/browser.test.ts` (Create)
*   **Type / Scope:** Stage 1A Pinia UI projection stores + unit tests.
*   **Proposed Changes:** Call generated Wails bindings in `frontend/bindings/` and subscribe to `db:status`. `browser.test.ts` verifies cursor append ("Load More"), prefix reset, and client-side format filter counts.

#### 15. `frontend/src/utils/formatFilter.ts` (Create) and `frontend/src/utils/formatFilter.test.ts` (Create)
*   **Type / Scope:** Client-side format filter utility + Vitest unit tests.
*   **Proposed Changes:** Pure function filtering loaded `ObjectItem[]` into `All`, `PDF`, `Images`, `Videos`, and `Documents` (never triggers B2 network calls). Rules: folders (`isFolder === true`) are always retained across all filters; match lowercase file extension first, falling back to `contentType`:
    *   `PDF`: `.pdf` | `application/pdf`
    *   `Images`: `.png`, `.jpg`, `.jpeg`, `.gif`, `.webp`, `.heic`, `.svg` | `image/*`
    *   `Videos`: `.mp4`, `.mov`, `.mkv`, `.webm`, `.avi` | `video/*`
    *   `Documents`: `.doc`, `.docx`, `.txt`, `.md`, `.rtf`, `.csv`, `.xls`, `.xlsx`, `.ppt`, `.pptx` | `text/*`, `application/vnd.openxmlformats-*`, `application/msword`
    Vitest tests cover mixed-case extensions, MIME fallbacks, and folder retention.

#### 16. Stage 1A Views: `frontend/src/views/DbSetupView.vue` (Create), `frontend/src/views/AccountsView.vue` (Create), `frontend/src/views/BucketsView.vue` (Create), `frontend/src/views/BrowserView.vue` (Create)
*   **Type / Scope:** Stage 1A Naive UI views.
*   **Proposed Changes:**
    *   `DbSetupView.vue`: Shows `docker compose up -d` instructions, DSN input, and "Test & Connect".
    *   `AccountsView.vue`: Add/switch/remove accounts, restricted-key bucket field, and missing-Keychain re-authentication modal (CUJ 2).
    *   `BucketsView.vue`: Bucket list, create/delete/type-toggle dialogs, plus Web Console link note for App Keys and CORS.
    *   `BrowserView.vue`: Virtualized `NDataTable`, prefix breadcrumbs, "Load More" pagination, format filter pills with match count and remaining-pages indicator (`"0 <format> in first N items — Load more"`). In Phase 3, wire Upload, Download, and Delete (with confirmation dialog per CUJ 5) actions.

*   **Phase 2 (Stage 1A) Checkpoint:** `go vet ./...`, `go test -race ./...`, `pnpm --dir frontend exec vue-tsc --noEmit`, `pnpm --dir frontend test`, and `pnpm --dir frontend build` all pass; `wails3 dev` connects to local PostgreSQL, authenticates a B2 account, lists buckets, and browses/filters objects.

---

#### Phase 3: Stage 1B — Transfers, Delete, CI & SDK Evaluation

#### 17. `internal/b2svc/transfer_service.go` (Create) and `internal/b2svc/transfer_service_test.go` (Create)
*   **Type / Scope:** Wails upload/download queue service + unit tests.
*   **Proposed Changes:**
    *   Manage bounded worker pool (configured via `config.MaxConcurrentTransfers`, default `2`, clamped `1..5`), `map[uuid.UUID]context.CancelFunc`, and static `b2.Writer` tuning (`UploadChunkSize = 50 MB`, `UploadConcurrentParts = 1`).
    *   Capture originating per-account `b2client.Client` via `ClientProvider.ClientForAccount` at enqueue time; run `ReconcileStale(ctx)` (`TransferRepo.MarkStaleFailed`) on startup and on late DB connect.
    *   Expose `EnqueueUpload(bucket, key, localPath string) (TransferDTO, error)`, `EnqueueDownload(bucket, key, destPath string) (TransferDTO, error)`, `CancelTransfer(id string) error`, `HasActiveTransfers(accountID uuid.UUID) bool`, `ListTransfers(accountID string) ([]TransferDTO, error)`, and `PickUploadFile() (string, error)` / `PickDownloadPath(defaultName string) (string, error)` using the injected Wails app/window dialog API.
    *   Reject new `EnqueueUpload`/`EnqueueDownload` calls with `db.ErrNotConnected` while DB is disconnected; if `MarkTerminal` fails during a mid-session DB outage, log via `log/slog` and still emit the terminal `transfer:updated` event without panicking.
    *   Emit throttled `transfer:updated` events (at most once every 250ms per transfer). For upload progress (OQ1): use context-tagged `RoundTripper` wire bytes if supported; otherwise emit `queued -> buffering` before `io.Copy`, `uploading` during chunk flush, and `finalizing` before `b2.Writer.Close()`. On upload cancel (OQ2): cancel `context.Context`, call `b2.Writer.Close()`, and call `CancelLargeFile` if exposed by `blazer/b2`.
    *   Stream downloads to `os.CreateTemp(filepath.Dir(dest), ".b2desktop-*.part")`, verify `io.Copy`, `b2.Reader.Close()`, and `tempFile.Sync()`/`Close()` before atomic `os.Rename`, and remove the temp file on cancel/error.
    *   Unit tests verify concurrency cap (`1..5`), per-account isolation, startup reconciliation, `transfer:updated` throttling (`<= 4/sec`), cancel propagation, disconnected-DB behavior, unique `.part` atomic rename & cleanup, and phase-accurate upload transitions.

#### 18. `frontend/src/stores/transfers.ts` (Create), `frontend/src/stores/transfers.test.ts` (Create), and `frontend/src/views/TransfersView.vue` (Create)
*   **Type / Scope:** Transfers Pinia store, unit tests, and Transfers Naive UI view.
*   **Proposed Changes:** Subscribe to `transfer:updated` events and bind `TransferService` RPC methods. `transfers.test.ts` verifies active-queue upserts, terminal-state transitions to history, and cancel actions. `TransfersView.vue` displays live active queue with phase/progress bars and Cancel button, plus PostgreSQL transfer history table.

#### 19. `.github/workflows/build.yml` (Create)
*   **Type / Scope:** macOS-only Stage 1 CI workflow.
*   **Proposed Changes:** Run on `macos-latest` with pinned Go `1.24`, Node `22`, pnpm `10`, and exact `wails3` CLI version from `go.mod`: execute `go vet ./...`, `go test -race ./...`, `pnpm --dir frontend exec vue-tsc --noEmit`, `pnpm --dir frontend test`, `pnpm --dir frontend build`, and `wails3 package`.

#### 20. `docs/blazer-evaluation.md` (Create)
*   **Type / Scope:** SDK evaluation record.
*   **Proposed Changes:** Document verified `blazer/b2` findings as milestones complete: `ClientOption`/`RoundTripper` result (OQ1), large-file cancel cleanup behavior (OQ2), restricted-key `Bucket()` & `b2.Cursor` serialization (OQ3), chunk buffering latency, and missing control-plane endpoints.

#### 21. `README.md` (Create)
*   **Type / Scope:** Developer setup and usage documentation.
*   **Proposed Changes:** Document prerequisites (Go `1.24`, Node `22`, pnpm `10`, Docker, `wails3`), quickstart (`docker compose up -d`, `wails3 doctor`, `wails3 dev`), one-time local self-signed `codesign` cert setup to prevent repeated macOS Keychain prompts during local builds, TLS (`sslmode=require`/`verify-full`) recommendation for non-localhost PostgreSQL DSNs, B2 bucket lifecycle rules for unfinished large files, and test commands.

*   **Phase 3 (Stage 1B) Checkpoint:** Full Verification Plan below passes, including `wails3 package` on macOS and `.github/workflows/build.yml` on `macos-latest`.

### Verification Plan

*   **Toolchain & SDK Check:** `wails3 doctor` exits with status 0; `go doc github.com/Backblaze/blazer/b2` inspects OQ1 (`ClientOption`/`RoundTripper`) and OQ3 (`b2.Cursor` fields) and logs findings in `docs/blazer-evaluation.md`.
*   **Compilation/Build:** `go build ./...`, `pnpm --dir frontend build`, and `wails3 package` succeed on macOS (`darwin/arm64`).
*   **Unit Tests:**
    *   Backend: `go test -race ./...` passes across `internal/config`, `internal/creds`, and `internal/b2svc` (using `FakeFactory` and `MemoryStore`).
    *   Database integration: `docker compose up -d && B2DESKTOP_TEST_DATABASE_URL=... go test -race ./internal/db/...` verifies migrations and all CRUD repos against PostgreSQL 19.
    *   Frontend: `pnpm --dir frontend test` (Vitest) passes for `formatFilter.test.ts`, `browser.test.ts`, and `transfers.test.ts`.
*   **Static Analysis & Linting:** `go vet ./...` and `pnpm --dir frontend exec vue-tsc --noEmit` report zero errors.
*   **Manual E2E Smoke Test (Real B2 Test Bucket):**
    1. Start PostgreSQL (`docker compose up -d`), launch `wails3 dev`, verify DB connects and migrations apply.
    2. Add a restricted test B2 key -> verify Keychain entry exists in macOS Keychain Access, zero secrets exist in PostgreSQL `accounts` table, and verify restricted-key `Bucket(ctx, default_bucket)` behavior (resolving OQ3 runtime check).
    3. Delete the Keychain entry manually -> verify CUJ 2 recovery prompt appears without crash, then re-authenticate.
    4. Browse a prefix, apply format filters -> verify zero extra B2 list calls on filter toggle.
    5. Upload a >100 MB test file -> verify phase-accurate progress updates; cancel a second large upload mid-flight and check B2 Web Console for unfinished large-file parts (resolving OQ2).
    6. Download and delete a test file -> verify downloaded file integrity, zero leftover `.part` files, delete confirmation dialog, and recorded PostgreSQL `transfers` rows.
*   **CI Verification:** `.github/workflows/build.yml` passes on `macos-latest`.

--------------------------------------------------------------------------------

*Drafted with EGM*
