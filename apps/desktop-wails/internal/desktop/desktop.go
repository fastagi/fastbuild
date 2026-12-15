// Package desktop is the Wails shell: window, tray, and lifecycle. It is the
// only package that imports Wails.
package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"runtime"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"

	"github.com/fastagi/fastbuild/apps/desktop-wails/internal/bootstrap"
	"github.com/fastagi/fastbuild/apps/desktop-wails/internal/domain"
	"github.com/fastagi/fastbuild/apps/desktop-wails/internal/infra/config"
)

// Resources are the files embedded by package main.
type Resources struct {
	Assets   fs.FS
	Icon     []byte
	TrayIcon []byte
}

// Run shows the application and blocks until the user quits.
func Run(core *bootstrap.App, resources Resources) error {
	var window *application.WebviewWindow
	show := func() {
		if window != nil {
			window.Show()
			window.Restore()
			window.Focus()
		}
	}

	app := application.New(application.Options{
		Name:     config.AppName,
		Icon:     resources.Icon,
		Logger:   core.Log,
		Services: services(core),
		Assets:   application.AssetOptions{Handler: application.AssetFileServerFS(resources.Assets)},
		SingleInstance: &application.SingleInstanceOptions{
			UniqueID:               config.Identifier,
			OnSecondInstanceLaunch: func(application.SecondInstanceData) { show() },
		},
	})

	window = app.Window.NewWithOptions(application.WebviewWindowOptions{
		Title: config.AppName, URL: "/",
		Width: 960, Height: 640, MinWidth: 720, MinHeight: 480,
	})
	window.RegisterHook(events.Common.WindowClosing, func(event *application.WindowEvent) {
		settings, err := core.Settings.Get(context.Background())
		if err != nil {
			core.Log.Error("read settings on close", "error", err)
		}
		event.Cancel()
		if settings.KeepRunning {
			window.Hide()
			return
		}
		app.Quit()
	})
	app.Event.OnApplicationEvent(events.Mac.ApplicationShouldHandleReopen, func(*application.ApplicationEvent) { show() })

	menu := app.NewMenu()
	menu.Add("Open " + config.AppName).OnClick(func(*application.Context) { show() })
	menu.AddSeparator()
	menu.Add("Quit").OnClick(func(*application.Context) { app.Quit() })
	tray := app.SystemTray.New()
	tray.SetTooltip(config.AppName)
	tray.SetMenu(menu)
	if runtime.GOOS == "darwin" {
		tray.SetTemplateIcon(resources.TrayIcon)
	} else {
		tray.SetIcon(resources.Icon)
		tray.OnClick(show)
	}

	core.Start()
	return app.Run()
}

// marshalError sends a stable code to the interface and keeps details in the log.
func marshalError(log *slog.Logger) func(error) []byte {
	return func(err error) []byte {
		var known *domain.Error
		if !errors.As(err, &known) {
			log.Error("call failed", "error", err)
		}
		public := domain.PublicError(err)
		body, _ := json.Marshal(map[string]string{"error_code": public.Code, "message": public.Message})
		return body
	}
}
