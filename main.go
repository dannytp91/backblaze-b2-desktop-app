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
	"b2desktop/internal/tagging"

	"github.com/wailsapp/wails/v3/pkg/application"
)

//go:embed all:frontend/dist
var assets embed.FS

func init() {
	application.RegisterEvent[b2svc.DbStatusDTO]("db:status")
	application.RegisterEvent[b2svc.TransferDTO]("transfer:updated")
	application.RegisterEvent[b2svc.EditSessionDTO]("edit:changed")
	application.RegisterEvent[b2svc.DeepIndexStatusDTO]("search:deepindex")
}

type wailsDialogPicker struct {
	getApp func() *application.App
}

func (p *wailsDialogPicker) PickUploadFile() (string, error) {
	app := p.getApp()
	if app == nil {
		return "", nil
	}
	return app.Dialog.OpenFile().
		SetTitle("Select File to Upload").
		CanChooseFiles(true).
		CanChooseDirectories(false).
		PromptForSingleSelection()
}

func (p *wailsDialogPicker) PickDownloadPath(defaultName string) (string, error) {
	app := p.getApp()
	if app == nil {
		return "", nil
	}
	return app.Dialog.SaveFile().
		SetMessage("Save Downloaded File").
		SetFilename(defaultName).
		CanCreateDirectories(true).
		PromptForSingleSelection()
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

	dbService := b2svc.NewDbService(store, "")
	authService := b2svc.NewAuthService(store.Accounts(), creds.NewKeyringStore(), b2client.NewBlazerFactory())
	bucketService := b2svc.NewBucketService(authService)
	keyService := b2svc.NewKeyService(authService)
	fileService := b2svc.NewFileService(authService)
	searchService := b2svc.NewSearchService(store.Search(), authService, tagging.NewRuleTagger(), func(dto b2svc.DeepIndexStatusDTO) {
		if app != nil {
			app.Event.Emit("search:deepindex", dto)
		}
	})
	defer searchService.Shutdown()
	diagnosticsService := b2svc.NewDiagnosticsService(authService)
	editService := b2svc.NewEditService(authService, nil, func(dto b2svc.EditSessionDTO) {
		if app != nil {
			app.Event.Emit("edit:changed", dto)
		}
	})
	defer editService.Shutdown()
	editService.CleanupOrphanedTempDirs()
	editService.SetIndexer(searchService)
	transferService := b2svc.NewTransferService(
		store.Transfers(),
		authService,
		&wailsDialogPicker{getApp: func() *application.App { return app }},
		func(dto b2svc.TransferDTO) {
			if app != nil {
				app.Event.Emit("transfer:updated", dto)
			}
		},
		cfg.MaxConcurrentTransfers,
	)
	defer transferService.Shutdown()

	fileService.SetIndexer(searchService)
	transferService.SetIndexer(searchService)
	authService.SetTransferChecker(transferService)
	store.OnConnected(transferService.ReconcileStale)

	// Attempt initial DB connection; if unreachable, start in degraded mode (DbSetupView).
	connectCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	if err := store.Connect(connectCtx, cfg.DatabaseURL); err != nil {
		slog.Warn("PostgreSQL unreachable at startup; starting in degraded mode", "err", err)
	}
	cancel()

	app = application.New(application.Options{
		Name:        "B2 Desktop",
		Description: "Backblaze B2 Cloud Storage Client",
		Services: []application.Service{
			application.NewService(dbService),
			application.NewService(authService),
			application.NewService(bucketService),
			application.NewService(keyService),
			application.NewService(fileService),
			application.NewService(transferService),
			application.NewService(searchService),
			application.NewService(editService),
			application.NewService(diagnosticsService),
		},
		Assets: application.AssetOptions{
			Handler:    application.AssetFileServerFS(assets),
			Middleware: b2svc.NewPreviewMiddleware(authService),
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
