package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func write(t *testing.T, root, name, body string) {
	t.Helper()
	path := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, root, name string) string {
	t.Helper()
	body, err := os.ReadFile(filepath.Join(root, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

func TestAddModuleWiresEveryMarker(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"go.mod", "internal/bootstrap/app.go", "internal/desktop/services.go"} {
		write(t, root, name, read(t, "../..", name))
	}
	if err := addModule(root, "project"); err != nil {
		t.Fatal(err)
	}
	app := read(t, root, "internal/bootstrap/app.go")
	for _, want := range []string{"/internal/modules/project\"", "*project.Handler", "project.NewHandler(project.NewService())"} {
		if !strings.Contains(app, want) {
			t.Errorf("app.go lacks %s", want)
		}
	}
	if !strings.Contains(read(t, root, "internal/desktop/services.go"), "core.Handlers.Project, options") {
		t.Error("services.go does not bind the module")
	}
	for _, name := range []string{"project", "type", "server", "Bad", "a/b", ""} {
		if err := addModule(root, name); err == nil {
			t.Errorf("addModule(%q) must fail", name)
		}
	}
}
