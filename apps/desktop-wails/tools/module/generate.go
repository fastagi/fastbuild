package main

import (
	"bytes"
	"fmt"
	"go/format"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"text/template"
)

var moduleName = regexp.MustCompile(`^[a-z][a-z0-9]{1,30}$`)

// taken are identifiers the assembly files already use.
var taken = map[string]bool{
	"bootstrap": true, "cfg": true, "config": true, "context": true, "database": true, "db": true,
	"desktop": true, "domain": true, "err": true, "fmt": true, "io": true, "localserver": true,
	"log": true, "logging": true, "secrets": true, "server": true, "settings": true, "slog": true,
	"sql": true, "time": true,
}

var moduleFiles = map[string]string{
	"service.go": `// Package {{.Package}} owns TODO: say what this module is responsible for.
package {{.Package}}

import "context"

// Service holds the business rules. It imports no Wails and no interface types.
type Service struct{}

// NewService returns a service.
func NewService() *Service { return &Service{} }

// Status is a placeholder. Replace it with the module's first use case.
func (s *Service) Status(_ context.Context) (string, error) { return "ready", nil }
`,
	"handler.go": `package {{.Package}}

import "context"

// Handler exposes this module to the interface. Every exported method is
// callable from TypeScript.
type Handler struct{ service *Service }

// NewHandler returns a handler for service.
func NewHandler(service *Service) *Handler { return &Handler{service: service} }

// Status reports the module's state.
func (h *Handler) Status(ctx context.Context) (string, error) { return h.service.Status(ctx) }
`,
	"service_test.go": `package {{.Package}}

import (
	"context"
	"testing"
)

func TestStatus(t *testing.T) {
	if got, err := NewService().Status(context.Background()); err != nil || got != "ready" {
		t.Fatalf("got %q, %v", got, err)
	}
}
`,
}

func addModule(root, name string) error {
	if !moduleName.MatchString(name) || token.IsKeyword(name) || taken[name] {
		return fmt.Errorf("%q cannot be a module name: use 2-31 lowercase letters and digits that are not already an identifier", name)
	}
	dir := filepath.Join(root, "internal", "modules", name)
	if _, err := os.Stat(dir); err == nil {
		return fmt.Errorf("%s already exists", dir)
	}
	gomod, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		return err
	}
	match := regexp.MustCompile(`(?m)^module (\S+)`).FindSubmatch(gomod)
	if match == nil {
		return fmt.Errorf("go.mod has no module line")
	}
	field := strings.ToUpper(name[:1]) + name[1:]

	// Render everything before writing, so a missing marker leaves no half-added module.
	output := map[string][]byte{}
	for file, text := range moduleFiles {
		var body bytes.Buffer
		if err := template.Must(template.New(file).Parse(text)).Execute(&body, struct{ Package string }{name}); err != nil {
			return err
		}
		output[filepath.Join(dir, file)] = body.Bytes()
	}
	app := filepath.Join(root, "internal", "bootstrap", "app.go")
	services := filepath.Join(root, "internal", "desktop", "services.go")
	for path, lines := range map[string][][2]string{
		app: {
			{"import", fmt.Sprintf("%q", string(match[1])+"/internal/modules/"+name)},
			{"field", fmt.Sprintf("%s *%s.Handler", field, name)},
			{"handler", fmt.Sprintf("%s: %s.NewHandler(%s.NewService()),", field, name, name)},
		},
		services: {{"service", fmt.Sprintf("application.NewServiceWithOptions(core.Handlers.%s, options),", field)}},
	} {
		body, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		text := string(body)
		for _, line := range lines {
			mark := "// scaffold:" + line[0]
			if strings.Count(text, mark) != 1 {
				return fmt.Errorf("%s must contain %q exactly once", path, mark)
			}
			text = strings.Replace(text, mark, line[1]+"\n"+mark, 1)
		}
		if output[path], err = format.Source([]byte(text)); err != nil {
			return fmt.Errorf("format %s: %w", path, err)
		}
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	for path, body := range output {
		if err := os.WriteFile(path, body, 0o644); err != nil {
			return err
		}
	}
	fmt.Printf("Added internal/modules/%s. Export it to pages in frontend/src/lib/api.ts.\n", name)
	return nil
}
