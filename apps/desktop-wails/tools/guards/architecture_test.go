// Package guards keeps the boundaries in docs/ARCHITECTURE.md true. It runs with
// `go test ./...`, so it needs no extra tool on any platform.
package guards

import (
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

const root = "../.."

func modulePath(t *testing.T) string {
	t.Helper()
	body, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	match := regexp.MustCompile(`(?m)^module (\S+)`).FindSubmatch(body)
	if match == nil {
		t.Fatal("go.mod has no module line")
	}
	return string(match[1])
}

func TestGoImportDirection(t *testing.T) {
	module := modulePath(t)
	within := func(path, dir string) bool { return path == dir || strings.HasPrefix(path, dir+"/") }
	seen := 0
	err := filepath.WalkDir(filepath.Join(root, "internal"), func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || !strings.HasSuffix(path, ".go") {
			return err
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		seen++
		relative, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		dir := filepath.ToSlash(filepath.Dir(relative))
		for _, spec := range file.Imports {
			imported, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				return err
			}
			local, isLocal := strings.CutPrefix(imported, module+"/")
			external := !isLocal && strings.Contains(strings.Split(imported, "/")[0], ".")
			switch {
			case strings.HasPrefix(imported, "github.com/wailsapp/") && !within(dir, "internal/desktop"):
				t.Errorf("%s imports Wails; only internal/desktop may", relative)
			case within(dir, "internal/domain") && (external || isLocal):
				t.Errorf("%s imports %s; domain uses the standard library only", relative, imported)
			case within(dir, "internal/infra") && isLocal && !within(local, "internal/infra") && !within(local, "internal/domain"):
				t.Errorf("%s imports %s; infra may use only infra and domain", relative, local)
			case within(dir, "internal/modules") && (within(local, "internal/bootstrap") || within(local, "internal/desktop")):
				t.Errorf("%s imports %s; modules never import the assembly", relative, local)
			case within(dir, "internal/modules") && within(local, "internal/modules"):
				t.Errorf("%s imports %s; modules meet in bootstrap, not in each other", relative, local)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if seen == 0 {
		t.Fatal("no Go files were checked")
	}
}

func TestModulesStayFlat(t *testing.T) {
	nested, err := filepath.Glob(filepath.Join(root, "internal/modules/*/*/"))
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range nested {
		if info, err := os.Stat(path); err == nil && info.IsDir() && info.Name() != "testdata" {
			t.Errorf("%s: a module is one flat package; add a sibling module instead", path)
		}
	}
}

func TestBindingsHaveOneImporter(t *testing.T) {
	source := filepath.Join(root, "frontend/src")
	importer := filepath.Join(source, "lib/api.ts")
	err := filepath.WalkDir(source, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		body, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if uses := strings.Contains(string(body), "bindings/"); uses != (path == importer) {
			t.Errorf("%s: only src/lib/api.ts imports generated bindings", path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
