// Command fastbuild-desktop is the desktop application entry point.
package main

import (
	"embed"
	"fmt"
	"os"

	"github.com/fastagi/fastbuild/apps/desktop-wails/internal/bootstrap"
	"github.com/fastagi/fastbuild/apps/desktop-wails/internal/desktop"
	"github.com/fastagi/fastbuild/apps/desktop-wails/internal/infra/config"
	"github.com/fastagi/fastbuild/apps/desktop-wails/internal/infra/keychain"
)

//go:embed all:frontend/dist
var assets embed.FS

//go:embed build/appicon.png
var icon []byte

//go:embed build/trayicon.png
var trayIcon []byte

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	app, err := bootstrap.New(cfg, keychain.New(config.Identifier))
	if err != nil {
		return err
	}
	defer app.Close()
	return desktop.Run(app, desktop.Resources{Assets: assets, Icon: icon, TrayIcon: trayIcon})
}
