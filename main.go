package main

import (
	"context"
	"embed"
	"log"
	"log/slog"
	"time"

	"b2desktop/internal/b2client"
	"b2desktop/internal/b2svc"
	"b2desktop/internal/config"
	"b2desktop/internal/creds"
	"b2desktop/internal/db"

	"github.com/wailsapp/wails/v3/pkg/application"
)

//go:embed all:frontend/dist
var assets embed.FS

func init() {
	application.RegisterEvent[b2svc.DbStatusDTO]("db:status")
}

func main() {
	cfg, err := config.Load()
	if err != nil {
		slog.Warn("failed to load config, falling back to defaults", "err", err)
		cfg = config.Config{
			DatabaseURL:            config.DefaultDatabaseURL,
			MaxConcurrentTransfers: config.DefaultMaxConcurrent,
		}
	}

	var app *application.App
	store := db.NewStore(func(st db.StatusInfo) {
		if app == nil {
			return
		}
		app.Event.Emit("db:status", b2svc.DbStatusDTO{
			Connected: st.Connected,
			Status:    st.Status,
			Error:     st.Error,
		})
	})
	defer store.Close()

	// Attempt initial DB connection; if unreachable, start in degraded mode (DbSetupView).
	connectCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	if err := store.Connect(connectCtx, cfg.DatabaseURL); err != nil {
		slog.Warn("PostgreSQL unreachable at startup; starting in degraded mode", "err", err)
	}
	cancel()

	dbService := b2svc.NewDbService(store, "")
	authService := b2svc.NewAuthService(store.Accounts(), creds.NewKeyringStore(), b2client.NewBlazerFactory())
	bucketService := b2svc.NewBucketService(authService)
	fileService := b2svc.NewFileService(authService)

	app = application.New(application.Options{
		Name:        "B2 Desktop",
		Description: "Backblaze B2 Cloud Storage Client",
		Services: []application.Service{
			application.NewService(dbService),
			application.NewService(authService),
			application.NewService(bucketService),
			application.NewService(fileService),
		},
		Assets: application.AssetOptions{
			Handler: application.AssetFileServerFS(assets),
		},
		Mac: application.MacOptions{
			ApplicationShouldTerminateAfterLastWindowClosed: true,
		},
	})

	app.Window.NewWithOptions(application.WebviewWindowOptions{
		Title:  "B2 Desktop",
		Width:  1200,
		Height: 760,
		Mac: application.MacWindow{
			Backdrop: application.MacBackdropNormal,
		},
		URL: "/",
	})

	if err := app.Run(); err != nil {
		log.Fatal(err)
	}
}
