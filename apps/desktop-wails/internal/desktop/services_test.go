package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/fastagi/fastbuild/apps/desktop-wails/internal/bootstrap"
	"github.com/fastagi/fastbuild/apps/desktop-wails/internal/domain"
	"github.com/fastagi/fastbuild/apps/desktop-wails/internal/infra/config"
)

type noSecrets struct{}

func (noSecrets) Get(string) (string, error) { return "", domain.ErrSecretAbsent }
func (noSecrets) Set(string, string) error   { return errors.New("store is locked") }
func (noSecrets) Delete(string) error        { return nil }

// This goes through Wails' own binding layer, because that layer decides
// whether our error codes reach TypeScript.
func TestErrorCodesReachTheInterface(t *testing.T) {
	core, err := bootstrap.New(config.Config{DataDir: t.TempDir()}, noSecrets{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(core.Close)
	application.New(application.Options{Logger: core.Log})
	bindings := application.NewBindings(nil, nil)
	for _, service := range services(core) {
		if err := bindings.Add(service); err != nil {
			t.Fatal(err)
		}
	}
	save := bindings.Get(&application.CallOptions{
		MethodName: "github.com/fastagi/fastbuild/apps/desktop-wails/internal/modules/secret.Handler.Save",
	})
	if save == nil {
		t.Fatal("Save is not bound")
	}
	for name, want := range map[string]string{
		`"../bad"`: domain.ErrSecretInvalidName.Code,
		`"good"`:   domain.CodeInternal,
	} {
		_, err := save.Call(context.Background(), []json.RawMessage{json.RawMessage(name), json.RawMessage(`"v"`)})
		var failure *application.CallError
		if !errors.As(err, &failure) {
			t.Fatalf("got %v, want a CallError", err)
		}
		raw, err := json.Marshal(failure.Cause)
		if err != nil {
			t.Fatal(err)
		}
		var cause struct {
			Code string `json:"error_code"`
		}
		if err := json.Unmarshal(raw, &cause); err != nil || cause.Code != want {
			t.Errorf("Save(%s): got cause %s, want %s", name, raw, want)
		}
	}
}
