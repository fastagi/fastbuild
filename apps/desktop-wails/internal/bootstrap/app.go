// Package bootstrap assembles the application. It knows nothing about Wails, so
// the same core can back a command-line tool or a server.
package bootstrap

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"log/slog"
	"time"

	"github.com/fastagi/fastbuild/apps/desktop-wails/internal/domain"
	"github.com/fastagi/fastbuild/apps/desktop-wails/internal/infra/config"
	"github.com/fastagi/fastbuild/apps/desktop-wails/internal/infra/database"
	"github.com/fastagi/fastbuild/apps/desktop-wails/internal/infra/localserver"
	"github.com/fastagi/fastbuild/apps/desktop-wails/internal/infra/logging"
	"github.com/fastagi/fastbuild/apps/desktop-wails/internal/modules/secret"
	"github.com/fastagi/fastbuild/apps/desktop-wails/internal/modules/setting"
	"github.com/fastagi/fastbuild/apps/desktop-wails/internal/modules/system"
	// scaffold:import
)

// Handlers are the modules' entry points for the interface.
type Handlers struct {
	Secret  *secret.Handler
	Setting *setting.Handler
	System  *system.Handler
	// scaffold:field
}

// App is the assembled application.
type App struct {
	Handlers Handlers
	Settings *setting.Service
	Log      *slog.Logger

	db      *sql.DB
	server  *localserver.Server
	logFile io.Closer
}

// New opens storage and builds every module. Nothing runs until Start.
func New(cfg config.Config, secrets domain.SecretStore) (*App, error) {
	log, logFile, err := logging.Open(cfg.DataDir)
	if err != nil {
		return nil, err
	}
	db, err := database.Open(context.Background(), cfg.DataDir)
	if err != nil {
		_ = logFile.Close()
		return nil, fmt.Errorf("open application data: %w", err)
	}
	server := localserver.New(cfg.Port, nil, log)
	settings := setting.NewService(db)
	return &App{
		Handlers: Handlers{
			Secret:  secret.NewHandler(secret.NewService(db, secrets)),
			Setting: setting.NewHandler(settings),
			System:  system.NewHandler(cfg, server),
			// scaffold:handler
		},
		Settings: settings, Log: log, db: db, server: server, logFile: logFile,
	}, nil
}

// Start runs background work. A busy port is logged and shown in the interface
// instead of stopping the app, because the user can still fix it from there.
func (a *App) Start() {
	if err := a.server.Start(); err != nil {
		a.Log.Error("local server unavailable", "error", err)
	}
}

// Close stops background work, then releases storage.
func (a *App) Close() {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := a.server.Stop(ctx); err != nil {
		a.Log.Error("stop the local server", "error", err)
	}
	if err := a.db.Close(); err != nil {
		a.Log.Error("close the database", "error", err)
	}
	_ = a.logFile.Close()
}
