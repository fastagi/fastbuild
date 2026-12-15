package bootstrap

import (
	"context"
	"net/http"
	"testing"

	"github.com/fastagi/fastbuild/apps/desktop-wails/internal/domain"
	"github.com/fastagi/fastbuild/apps/desktop-wails/internal/infra/config"
)

type noSecrets struct{}

func (noSecrets) Get(string) (string, error) { return "", domain.ErrSecretAbsent }
func (noSecrets) Set(string, string) error   { return nil }
func (noSecrets) Delete(string) error        { return nil }

func TestAppRunsWithoutAWindow(t *testing.T) {
	app, err := New(config.Config{DataDir: t.TempDir()}, noSecrets{})
	if err != nil {
		t.Fatal(err)
	}
	app.Start()
	info := app.Handlers.System.Info()
	response, err := http.Get("http://" + info.ServerAddress + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("got %d", response.StatusCode)
	}
	if settings, err := app.Handlers.Setting.Get(context.Background()); err != nil || !settings.KeepRunning {
		t.Fatalf("got %+v, %v", settings, err)
	}
	app.Close()
	if address := app.Handlers.System.Info().ServerAddress; address != "" {
		t.Fatalf("the server still reports %q after Close", address)
	}
}
