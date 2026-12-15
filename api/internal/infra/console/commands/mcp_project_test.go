package commands

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/fastagi/fastbuild/api/internal/infra/console"
	"github.com/fastagi/fastbuild/api/internal/infra/mcp"
)

func projectTool(t *testing.T, app *console.Application, name string) mcp.Tool {
	t.Helper()
	for _, tool := range projectTools(app) {
		if tool.Name == name {
			assert.True(t, tool.ReadOnly, "%s must be read-only", name)
			return tool
		}
	}
	t.Fatalf("no tool %s", name)
	return mcp.Tool{}
}

func callProjectTool(t *testing.T, app *console.Application, name string, arguments map[string]any) (map[string]any, error) {
	t.Helper()
	raw, err := json.Marshal(arguments)
	require.NoError(t, err)
	value, err := projectTool(t, app, name).Handle(context.Background(), raw)
	if err != nil {
		return nil, err
	}
	encoded, err := json.Marshal(value)
	require.NoError(t, err)
	var decoded map[string]any
	require.NoError(t, json.Unmarshal(encoded, &decoded))
	return decoded, nil
}

func writeProjectFile(t *testing.T, root, relative, content string) {
	t.Helper()
	file := filepath.Join(root, filepath.FromSlash(relative))
	require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o755))
	require.NoError(t, os.WriteFile(file, []byte(content), 0o644))
}

func documentedProject(t *testing.T) string {
	t.Helper()
	root := downstreamProject(t)
	writeProjectFile(t, root, "AGENTS.md", "# Project\n\n## Authority Map\n\n| Concern | Authority |\n|---|---|\n"+
		"| Stable architecture | [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) |\n"+
		"| Release behavior | [docs/scaffold/RELEASES.md](docs/scaffold/RELEASES.md) |\n")
	writeProjectFile(t, root, "docs/README.md", "# Documentation Index\n")
	writeProjectFile(t, root, "docs/ARCHITECTURE.md", "# Architecture\nlayers\nflows\n")
	writeProjectFile(t, root, "api/AGENTS.md", "# API\n\n## Authority Map\n\n| Concern | Read |\n|---|---|\n"+
		"| Database and profiling | [docs/DATABASE.md](docs/DATABASE.md) |\n")
	writeProjectFile(t, root, "api/docs/DATABASE.md", "# Database\n")
	writeProjectFile(t, root, "api/.env", "DB_PASSWORD=do-not-read\n")
	return root
}

func TestMCPToolNamesAreUniqueAndReadOnly(t *testing.T) {
	seen := map[string]bool{}
	for _, tool := range append(projectTools(nil), pluginTools()...) {
		assert.False(t, seen[tool.Name], "duplicate tool %s", tool.Name)
		seen[tool.Name] = true
		assert.True(t, tool.ReadOnly, "%s must be read-only", tool.Name)
		assert.NotEmpty(t, tool.Description, tool.Name)
		assert.Equal(t, false, tool.InputSchema["additionalProperties"], tool.Name)
	}
	for _, name := range []string{"docs_list", "docs_read", "route_catalog", "command_list", "project_info", "plugin_search"} {
		assert.True(t, seen[name], name)
	}
}

func TestDocsToolsListAndReadAnInitializedProject(t *testing.T) {
	root := documentedProject(t)
	writeProjectFile(t, root, projectMarkerFile, `{"name":"Demo","scaffold_version":"v0.26.0"}`+"\n")
	t.Chdir(filepath.Join(root, "api"))

	listed, err := callProjectTool(t, nil, "docs_list", nil)
	require.NoError(t, err)
	assert.Equal(t, "v0.26.0", listed["fastbuild_version"])
	assert.Equal(t, true, listed["initialized"])
	assert.Equal(t, "docs/README.md", listed["index"])
	authority := listed["authority"].([]any)
	require.Len(t, authority, 3)
	assert.Equal(t, []any{"docs/ARCHITECTURE.md"}, authority[0].(map[string]any)["paths"])
	assert.Equal(t, []any{"docs/scaffold/RELEASES.md"}, authority[1].(map[string]any)["missing"], "scaffold-only guides are reported, not invented")
	assert.Equal(t, []any{"api/docs/DATABASE.md"}, authority[2].(map[string]any)["paths"])
	var paths []string
	for _, document := range listed["documents"].([]any) {
		paths = append(paths, document.(map[string]any)["path"].(string))
	}
	assert.Equal(t, []string{"AGENTS.md", "api/AGENTS.md", "api/docs/DATABASE.md", "docs/ARCHITECTURE.md", "docs/README.md",
		"packages/contracts/openapi.yaml"}, paths)

	filtered, err := callProjectTool(t, nil, "docs_list", map[string]any{"query": "DATABASE profiling"})
	require.NoError(t, err)
	assert.Len(t, filtered["authority"], 1)
	assert.Empty(t, filtered["documents"])

	read, err := callProjectTool(t, nil, "docs_read", map[string]any{"path": "docs/ARCHITECTURE.md", "start_line": 2, "max_lines": 1})
	require.NoError(t, err)
	assert.Equal(t, "layers", read["text"])
	assert.Equal(t, true, read["truncated"])
	assert.EqualValues(t, 3, read["total_lines"])
}

func TestDocsReadRefusesEverythingOutsideTheDocumentationRoots(t *testing.T) {
	root := documentedProject(t)
	outside := filepath.Join(t.TempDir(), "outside.md")
	require.NoError(t, os.WriteFile(outside, []byte("do-not-read"), 0o644))
	require.NoError(t, os.Symlink(outside, filepath.Join(root, "docs", "link.md")))
	require.NoError(t, os.Symlink(filepath.Join(root, "api", ".env"), filepath.Join(root, "docs", "env.md")))
	t.Chdir(root)

	for _, path := range []string{
		"", "../outside.md", "docs/../api/.env", "docs/../../outside.md", "api/.env", "api/go.mod", outside,
		"/etc/passwd", "docs/link.md", "docs/env.md", `docs\..\api\.env`, "api/internal/infra/config/starters.go",
	} {
		_, err := callProjectTool(t, nil, "docs_read", map[string]any{"path": path})
		require.Error(t, err, path)
		assert.NotContains(t, err.Error(), "do-not-read", path)
	}
	_, err := callProjectTool(t, nil, "docs_read", map[string]any{"path": "docs/README.md", "follow": true})
	assert.ErrorContains(t, err, "invalid arguments")
}

func TestProjectToolsWorkBeforeProjectInitAndExplainAMissingProject(t *testing.T) {
	root := documentedProject(t) // no .fastbuild-project.json: a scaffold copy before project:init
	t.Chdir(root)

	listed, err := callProjectTool(t, nil, "docs_list", nil)
	require.NoError(t, err)
	assert.Equal(t, false, listed["initialized"])
	assert.Equal(t, "unknown", listed["fastbuild_version"], "no marker and no Git history")
	assert.NotEmpty(t, listed["documents"])
	_, err = callProjectTool(t, nil, "docs_read", map[string]any{"path": "docs/README.md"})
	require.NoError(t, err)

	t.Chdir(t.TempDir())
	for name, arguments := range map[string]map[string]any{
		"docs_list": nil, "docs_read": {"path": "docs/README.md"}, "route_catalog": nil,
	} {
		_, err := callProjectTool(t, nil, name, arguments)
		assert.ErrorContains(t, err, "not inside a FastBuild checkout", name)
	}
}

func TestRouteCatalogToolReturnsTheRouteListDocument(t *testing.T) {
	root := documentedProject(t)
	t.Chdir(root)
	realRoot, err := filepath.EvalSymlinks(root)
	require.NoError(t, err)

	var gotRoot string
	var gotStarters *string
	output := `{"kind":"fastbuild.route_catalog","schema_version":1,"active_starters":["audit","user"],` +
		`"routes":[{"method":"GET","path":"/health"},{"method":"POST","path":"/v1/login"}]}`
	var runErr error
	previous := routeCatalogRunner
	routeCatalogRunner = func(_ context.Context, root string, optionalStarters *string) ([]byte, error) {
		gotRoot, gotStarters = root, optionalStarters
		return []byte(output), runErr
	}
	t.Cleanup(func() { routeCatalogRunner = previous })

	catalog, err := callProjectTool(t, nil, "route_catalog", nil)
	require.NoError(t, err)
	resolved, err := filepath.EvalSymlinks(gotRoot)
	require.NoError(t, err)
	assert.Equal(t, realRoot, resolved)
	assert.Nil(t, gotStarters, "the project's configured selection is used by default")
	assert.Equal(t, routeCatalogKind, catalog["kind"])
	assert.Equal(t, []any{"audit", "user"}, catalog["active_starters"])
	assert.Len(t, catalog["routes"], 2)

	_, err = callProjectTool(t, nil, "route_catalog", map[string]any{"optional_starters": []string{"organization", "permission"}})
	require.NoError(t, err)
	require.NotNil(t, gotStarters)
	assert.Equal(t, "organization,permission", *gotStarters)

	_, err = callProjectTool(t, nil, "route_catalog", map[string]any{"optional_starters": []string{}})
	require.NoError(t, err)
	require.NotNil(t, gotStarters)
	assert.Empty(t, *gotStarters, "an empty list selects no optional starter")

	gotStarters = nil
	_, err = callProjectTool(t, nil, "route_catalog", map[string]any{"optional_starters": []string{"organization\nDB_ENABLED=true"}})
	assert.ErrorContains(t, err, "not a starter name")
	assert.Nil(t, gotStarters, "an invalid name never reaches the process environment")

	output = "Server listening\n"
	_, err = callProjectTool(t, nil, "route_catalog", nil)
	assert.ErrorContains(t, err, "did not return a route catalog")

	runErr = errors.New("route:list failed: exit status 1")
	_, err = callProjectTool(t, nil, "route_catalog", nil)
	assert.ErrorContains(t, err, "route:list failed")
}

func TestCommandListToolDescribesTheRegisteredCommands(t *testing.T) {
	app := console.New("fastbuild", "test")
	RegisterManifests(app, DefaultManifests("test")...)

	listed, err := callProjectTool(t, app, "command_list", nil)
	require.NoError(t, err)
	byName := map[string]map[string]any{}
	for _, command := range listed["commands"].([]any) {
		entry := command.(map[string]any)
		byName[entry["name"].(string)] = entry
	}
	for _, name := range []string{"mcp", "route:list", "make:module", "project:init", "project:upgrade", "plugin:add", "agent:sync"} {
		require.Contains(t, byName, name)
		assert.NotEmpty(t, byName[name]["description"], name)
		assert.NotEmpty(t, byName[name]["usage"], name)
	}
	assert.Equal(t, "route", byName["route:list"]["group"])
	assert.Equal(t, "command:list", byName["plugin:list"]["alias_of"])

	grouped, err := callProjectTool(t, app, "command_list", map[string]any{"group": "plugin"})
	require.NoError(t, err)
	require.NotEmpty(t, grouped["commands"])
	for _, command := range grouped["commands"].([]any) {
		assert.True(t, strings.HasPrefix(command.(map[string]any)["name"].(string), "plugin:"))
	}

	_, err = callProjectTool(t, nil, "command_list", nil)
	assert.ErrorContains(t, err, "only from the fastbuild CLI")
}

func TestMCPCommandReceivesTheApplicationItIsRegisteredIn(t *testing.T) {
	app := console.New("fastbuild", "test")
	command := NewMCPCommand()
	app.Register(command)
	assert.Same(t, app, command.app)
}
