# B2 Desktop

Open-source macOS desktop client for Backblaze B2 cloud storage built with Wails v3 (Go + Vue 3 + TypeScript + Naive UI), PostgreSQL 19 (`pgx/v5`), OS Keychain (`zalando/go-keyring`), and the official Backblaze B2 Go SDK (`github.com/Backblaze/blazer/b2`).

## Prerequisites

- **Go** `1.26+` (matches `go.mod`)
- **Node.js** `22+` and **pnpm** `10+`
- **Docker** (for local PostgreSQL 19 via `docker-compose.yml`) or a PostgreSQL 16+ DSN
- **Wails v3 CLI** (`v3.1.0`):
  ```bash
  go install github.com/wailsapp/wails/v3/cmd/wails3@v3.1.0
  wails3 doctor
  ```

## Quickstart

1. Start local PostgreSQL 19:
   ```bash
   docker compose up -d
   ```
2. Install frontend dependencies:
   ```bash
   pnpm --dir frontend install
   ```
3. Run in development mode:
   ```bash
   wails3 dev
   ```
   If PostgreSQL is not running at launch, the app starts in degraded mode on **Database Setup**, where you can test and connect to a local or remote DSN without restarting.

## Configuration & PostgreSQL TLS

PostgreSQL DSN resolution order:
1. `B2DESKTOP_DATABASE_URL` environment variable
2. `~/Library/Application Support/b2desktop/config.json` (written with `0600` permissions)
3. Default local Docker DSN: `postgres://b2desktop:b2desktop@localhost:5432/b2desktop?sslmode=disable`

For any **non-localhost** PostgreSQL instance, always enforce TLS (`?sslmode=require` or `?sslmode=verify-full`) and prefer `B2DESKTOP_DATABASE_URL` if you want to avoid storing database credentials on disk.

B2 `keyID` and `appKey` credentials are stored exclusively in the macOS Keychain (`com.b2desktop.app`) and are never written to PostgreSQL, `config.json`, or logs.

## Avoiding Repeated macOS Keychain Prompts in Dev

Because `zalando/go-keyring` invokes `/usr/bin/security`, rebuilding an unsigned binary during `wails3 dev` changes its code signature and can trigger repeated macOS Keychain prompts. To let macOS remember **Always Allow** across rebuilds:

1. Open **Keychain Access** → **Certificate Assistant** → **Create a Certificate…**
2. Name it `b2desktop-dev`, set **Identity Type** to *Self Signed Root*, **Certificate Type** to *Code Signing*, and click **Create**.
3. Sign local dev binaries with:
   ```bash
   codesign --force --deep --sign "b2desktop-dev" bin/b2desktop.app
   ```

## B2 Lifecycle Rule for Unfinished Large Files

`TransferService` attaches `b2.WithCancelOnError` to cancel large uploads on error or user cancellation, but a force-quit or crash mid-upload can still leave unfinished multipart parts billed in B2. Configure a B2 bucket lifecycle rule (`daysFromUploadingToHiding` / `LifecycleRule.DaysUnfinishedUntilCanceled`, e.g. 1–7 days) on buckets you upload large files to.

## Testing & Packaging

```bash
# Backend unit tests
go vet ./...
go test -race ./...

# PostgreSQL 19 integration tests (requires `docker compose up -d`)
B2DESKTOP_TEST_DATABASE_URL="postgres://b2desktop:b2desktop@localhost:5432/b2desktop?sslmode=disable" \
  go test -v -race ./internal/db/...

# Frontend typecheck, unit tests, and production build
pnpm --dir frontend exec vue-tsc --noEmit
pnpm --dir frontend test
pnpm --dir frontend build

# Package macOS .app bundle
wails3 package
```

## Documentation

- Stage 1 Design Spec: [docs/designs/b2-desktop-stage1.md](docs/designs/b2-desktop-stage1.md)
- `blazer/b2` SDK Evaluation Log: [docs/blazer-evaluation.md](docs/blazer-evaluation.md)
