package commands

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/fastagi/fastbuild/api/internal/infra/mcp"
	"github.com/fastagi/fastbuild/api/internal/infra/pluginregistry"
)

func callTool(t *testing.T, name string, arguments map[string]any) map[string]any {
	t.Helper()
	for _, tool := range pluginTools() {
		if tool.Name != name {
			continue
		}
		assert.True(t, tool.ReadOnly, "%s must be read-only", name)
		raw, err := json.Marshal(arguments)
		require.NoError(t, err)
		value, err := tool.Handle(context.Background(), raw)
		require.NoError(t, err)
		encoded, err := json.Marshal(value)
		require.NoError(t, err)
		var decoded map[string]any
		require.NoError(t, json.Unmarshal(encoded, &decoded))
		return decoded
	}
	t.Fatalf("no tool %s", name)
	return nil
}

func TestMCPToolsSearchPreviewAndCheckAProject(t *testing.T) {
	registry := fixtureRegistry(t)
	root := downstreamProject(t)
	t.Chdir(root)

	found := callTool(t, "plugin_search", map[string]any{"query": "我们需要笔记", "source": registry})
	plugins := found["plugins"].([]any)
	require.Len(t, plugins, 1)
	assert.Equal(t, "demo-notes", plugins[0].(map[string]any)["name"])

	preview := callTool(t, "plugin_preview", map[string]any{"name": "demo-notes", "source": registry})
	assert.Len(t, preview["writes"], 2)
	assert.Len(t, preview["wiring"], 6)
	assert.NoFileExists(t, root+"/api/internal/modules/demonotes/doc.go", "a preview writes nothing")

	info := callTool(t, "project_info", nil)
	assert.Equal(t, "github.com/example-demo/platform/api", info["module"])
	assert.Empty(t, callTool(t, "plugin_doctor", nil)["problems"])
	assert.NotEmpty(t, callTool(t, "plugin_slots", nil)["slots"])
}

// invokeTool calls one tool of the whole server and returns its result as decoded JSON.
func invokeTool(t *testing.T, name string, arguments map[string]any) (map[string]any, error) {
	t.Helper()
	for _, tool := range mcpTools() {
		if tool.Name != name {
			continue
		}
		raw, err := json.Marshal(arguments)
		require.NoError(t, err)
		value, callErr := tool.Handle(context.Background(), raw)
		if callErr != nil {
			return nil, callErr
		}
		encoded, err := json.Marshal(value)
		require.NoError(t, err)
		var decoded map[string]any
		require.NoError(t, json.Unmarshal(encoded, &decoded))
		return decoded, nil
	}
	t.Fatalf("no tool %s", name)
	return nil, nil
}

func mustInvokeTool(t *testing.T, name string, arguments map[string]any) map[string]any {
	t.Helper()
	result, err := invokeTool(t, name, arguments)
	require.NoError(t, err)
	return result
}

func requireToolError(t *testing.T, err error, code string) *mcp.ToolError {
	t.Helper()
	var toolErr *mcp.ToolError
	require.ErrorAs(t, err, &toolErr)
	require.Equal(t, code, toolErr.Code, toolErr.Message)
	return toolErr
}

func writeProjectFile(t *testing.T, root, relative, content string) {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(relative))
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
}

// stubProcess replaces the process seam and records the processes the tools ask for.
func stubProcess(t *testing.T, outcome processOutcome) *[]boundedProcess {
	t.Helper()
	var calls []boundedProcess
	previous := mcpRunProcess
	mcpRunProcess = func(_ context.Context, spec boundedProcess) (processOutcome, error) {
		calls = append(calls, spec)
		return outcome, nil
	}
	t.Cleanup(func() { mcpRunProcess = previous })
	return &calls
}

func TestMCPServerListsEveryToolAndMarksTheOnesThatWrite(t *testing.T) {
	writes := map[string]bool{"sync": true, "make_module": true, "make_feature": true}
	var names []string
	for _, tool := range mcpTools() {
		names = append(names, tool.Name)
		assert.Equal(t, !writes[tool.Name], tool.ReadOnly, "%s read-only annotation", tool.Name)
		assert.NotEmpty(t, tool.Description, tool.Name)
		assert.Equal(t, "object", tool.InputSchema["type"], tool.Name)
		assert.Equal(t, false, tool.InputSchema["additionalProperties"], tool.Name)
	}
	assert.Equal(t, []string{
		"project_info", "plugin_search", "plugin_info", "plugin_preview", "plugin_status", "plugin_doctor", "plugin_slots",
		"context", "route_list", "sync_check", "sync", "verify_changed", "make_module", "make_feature",
	}, names)

	// The annotations reach the client through tools/list.
	var out strings.Builder
	server := mcp.NewServer("fastbuild", "test", mcpInstructions, mcpTools()...)
	require.NoError(t, server.Serve(context.Background(), strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`+"\n"), &out))
	var listed struct {
		Result struct {
			Tools []struct {
				Name        string `json:"name"`
				Annotations struct {
					ReadOnlyHint bool `json:"readOnlyHint"`
				} `json:"annotations"`
			} `json:"tools"`
		} `json:"result"`
	}
	require.NoError(t, json.Unmarshal([]byte(out.String()), &listed))
	require.Len(t, listed.Result.Tools, len(names))
	for _, tool := range listed.Result.Tools {
		assert.Equal(t, !writes[tool.Name], tool.Annotations.ReadOnlyHint, tool.Name)
	}
}

func TestMCPLoopToolsRejectInvalidArgumentsBeforeDoingAnything(t *testing.T) {
	root := downstreamProject(t)
	writeProjectFile(t, root, mcpSyncScript, "exit 0\n")
	writeProjectFile(t, root, mcpVerifyScript, "")
	t.Chdir(root)
	calls := stubProcess(t, processOutcome{})

	for _, test := range []struct {
		tool      string
		arguments map[string]any
	}{
		{"context", map[string]any{"base": "main"}},
		{"route_list", map[string]any{"format": "table"}},
		{"sync_check", map[string]any{"check": true}},
		{"sync", map[string]any{"timeout_seconds": 0}},
		{"sync", map[string]any{"timeout_seconds": mcpMaxTimeoutSeconds + 1}},
		{"sync", map[string]any{"timeout_seconds": "60"}},
		{"verify_changed", map[string]any{"list_only": "yes"}},
		{"verify_changed", map[string]any{"base": "main"}},
		{"verify_changed", map[string]any{"timeout_seconds": 1.5}},
		{"make_module", map[string]any{}},
		{"make_module", map[string]any{"name": "--scope=organization"}},
		{"make_module", map[string]any{"name": "../escape"}},
		{"make_module", map[string]any{"name": "invoice; rm -rf ."}},
		{"make_module", map[string]any{"name": "invoice item"}},
		{"make_module", map[string]any{"name": "2fa"}},
		{"make_module", map[string]any{"name": "config"}},
		{"make_module", map[string]any{"name": strings.Repeat("a", mcpGeneratorNameLimit+1)}},
		{"make_module", map[string]any{"name": "invoice", "scope": "user"}},
		{"make_module", map[string]any{"name": "invoice", "force": true}},
		{"make_feature", map[string]any{"name": "invoice"}},
		{"make_feature", map[string]any{"name": "invoice", "client": "admin"}},
		{"make_feature", map[string]any{"name": "Invoice", "client": "web"}},
		{"make_feature", map[string]any{"name": "--web", "client": "web"}},
		{"make_feature", map[string]any{"name": "settings", "client": "web"}},
		{"make_feature", map[string]any{"name": "in/voice", "client": "web"}},
	} {
		_, err := invokeTool(t, test.tool, test.arguments)
		requireToolError(t, err, mcpCodeInvalidArguments)
	}

	assert.Empty(t, *calls, "no process runs for invalid arguments")
	assert.NoDirExists(t, filepath.Join(root, "api", "internal", "modules"), "no generator runs for invalid arguments")
}

func TestMCPContextReturnsTheChangeReport(t *testing.T) {
	root := downstreamProject(t)
	t.Chdir(root)
	previous := mcpContextGit
	mcpContextGit = stubContextGitRunner{responses: map[string]string{
		"rev-parse --abbrev-ref HEAD": "feat/invoices\n",
		"status --porcelain=v1 -uall": " M api/internal/modules/user/routes.go\n?? packages/contracts/fragments/invoice.yaml\n",
	}}
	t.Cleanup(func() { mcpContextGit = previous })

	report := mustInvokeTool(t, "context", nil)
	assert.Equal(t, contextReportKind, report["kind"])
	assert.Equal(t, "feat/invoices", report["branch"])
	assert.Equal(t, []any{"api/internal/modules/user/routes.go", "packages/contracts/fragments/invoice.yaml"}, report["changed_files"])
	assert.Contains(t, report["impacted_units"], "api")
	assert.NotEmpty(t, report["verify_commands"])
}

func TestMCPRouteListBuildsTheCatalogFromTheCurrentSource(t *testing.T) {
	root := downstreamProject(t)
	t.Chdir(root)
	catalog := `{"kind":"fastbuild.route_catalog","schema_version":1,"active_starters":["user"],"routes":[{"method":"GET","path":"/health"}]}`
	calls := stubProcess(t, processOutcome{Stdout: []byte(catalog)})

	result := mustInvokeTool(t, "route_list", nil)
	assert.Equal(t, routeCatalogKind, result["kind"])
	assert.Equal(t, []any{map[string]any{"method": "GET", "path": "/health"}}, result["routes"])

	require.Len(t, *calls, 1)
	call := (*calls)[0]
	assert.Equal(t, []string{"go", "run", "./cmd/fastbuild", "route:list", "--format=json"}, call.Argv)
	assert.Equal(t, "api", filepath.Base(call.Dir))
	assert.Equal(t, []string{"DB_ENABLED=false"}, call.Env)
	assert.Equal(t, mcpRouteListTimeout, call.Timeout)

	stubProcess(t, processOutcome{ExitCode: 1, Stderr: []byte("internal/modules/invoice/routes.go:9:2: undefined: handler\n")})
	_, err := invokeTool(t, "route_list", nil)
	failure := requireToolError(t, err, mcpCodeFailed)
	assert.Equal(t, []string{"internal/modules/invoice/routes.go:9:2: undefined: handler"}, failure.Details["output_tail"])
}

func TestMCPRouteListCompilesThisCheckout(t *testing.T) {
	if testing.Short() {
		t.Skip("compiles the whole API")
	}
	result := mustInvokeTool(t, "route_list", nil)
	assert.Equal(t, routeCatalogKind, result["kind"])
	assert.Contains(t, result["routes"], map[string]any{"method": "GET", "path": "/health"})
}

// fakeSyncScript reports like tools/dev/sync.sh: one line per step, a failed step's log beneath it.
const fakeSyncScript = `#!/usr/bin/env bash
if [ "${1:-}" = --check ]; then
    echo "Sync check: derived artifacts must match their sources"
    echo "  ok    wire graph"
    echo "  FAIL  contract types"
    echo "        generated types are stale"
    echo "        run: pnpm generate"
    echo "  skip  golden schema (FASTBUILD_TEST_POSTGRES_DSN is unset)"
    echo "Derived artifacts are stale: run 'make sync' and commit the result." >&2
    exit 1
fi
echo "Sync: regenerating derived artifacts"
echo "  ok    wire graph"
echo "  ok    contract types"
echo generated >generated.txt
echo "Sync passed."
`

func TestMCPSyncToolsRunTheRootScriptAndReportEachStep(t *testing.T) {
	root := downstreamProject(t)
	writeProjectFile(t, root, mcpSyncScript, fakeSyncScript)
	t.Chdir(filepath.Join(root, "api"))

	check := mustInvokeTool(t, "sync_check", nil)
	assert.Equal(t, "check", check["mode"])
	assert.Equal(t, false, check["passed"])
	assert.Equal(t, []any{
		map[string]any{"name": "wire graph", "status": "ok"},
		map[string]any{"name": "contract types", "status": "failed", "output": []any{"generated types are stale", "run: pnpm generate"}},
		map[string]any{"name": "golden schema (FASTBUILD_TEST_POSTGRES_DSN is unset)", "status": "skipped"},
	}, check["steps"])
	assert.Contains(t, check["next"], "call sync")
	assert.NoFileExists(t, filepath.Join(root, "generated.txt"), "the check writes nothing")

	written := mustInvokeTool(t, "sync", map[string]any{"timeout_seconds": 60})
	assert.Equal(t, "write", written["mode"])
	assert.Equal(t, true, written["passed"])
	assert.Len(t, written["steps"], 2)
	assert.FileExists(t, filepath.Join(root, "generated.txt"), "the script runs from the project root")
}

func TestMCPSyncReportsAScriptThatFailsOutsideItsSteps(t *testing.T) {
	root := downstreamProject(t)
	writeProjectFile(t, root, mcpSyncScript, "echo 'usage: sync.sh [--check]' >&2\nexit 2\n")
	t.Chdir(root)

	_, err := invokeTool(t, "sync", nil)
	failure := requireToolError(t, err, mcpCodeFailed)
	assert.Equal(t, 2, failure.Details["exit_code"])
	assert.Equal(t, []string{"usage: sync.sh [--check]"}, failure.Details["output_tail"])
}

func TestMCPScriptToolsStopAHungRun(t *testing.T) {
	root := downstreamProject(t)
	writeProjectFile(t, root, mcpSyncScript, "echo '  ok    wire graph'\nsleep 60 &\nwait\n")
	t.Chdir(root)

	started := time.Now()
	_, err := invokeTool(t, "sync_check", map[string]any{"timeout_seconds": 1})
	failure := requireToolError(t, err, mcpCodeTimeout)
	assert.InDelta(t, 1, failure.Details["timeout_seconds"], 0)
	assert.Equal(t, []string{"  ok    wire graph"}, failure.Details["output_tail"])
	assert.Less(t, time.Since(started), 10*time.Second, "the run and its children are stopped at the limit")
}

func TestMCPScriptToolsAreUnavailableWithoutToolsDev(t *testing.T) {
	root := downstreamProject(t)
	t.Chdir(root)
	calls := stubProcess(t, processOutcome{})

	for tool, script := range map[string]string{"sync_check": mcpSyncScript, "sync": mcpSyncScript, "verify_changed": mcpVerifyScript} {
		_, err := invokeTool(t, tool, nil)
		failure := requireToolError(t, err, mcpCodeNotAvailable)
		assert.Contains(t, failure.Message, tool+" is not available in this project")
		assert.Equal(t, script, failure.Details["missing"])
	}
	assert.Empty(t, *calls)
}

// fakeVerifyScript prints a summary shaped like tools/dev/verify_changed.py --json.
const fakeVerifyScript = `import json, sys
arguments = sys.argv[1:]
if "--json" not in arguments:
    sys.exit(2)
list_only = "--list" in arguments
failed = "--list" not in arguments and __import__("os").path.exists("fail")
print("progress goes to stderr", file=sys.stderr)
print(json.dumps({
    "base": "main",
    "changed_files": ["api/internal/modules/invoice/routes.go"],
    "passed": not list_only and not failed,
    "checks": [{"label": "go vet", "cwd": "api", "command": ["go", "vet", "./..."],
                "status": "pending" if list_only else ("failed" if failed else "passed")}],
}))
sys.exit(1 if failed else 0)
`

func TestMCPVerifyChangedReturnsTheScriptSummary(t *testing.T) {
	root := downstreamProject(t)
	writeProjectFile(t, root, mcpVerifyScript, fakeVerifyScript)
	t.Chdir(root)

	passed := mustInvokeTool(t, "verify_changed", nil)
	assert.Equal(t, true, passed["passed"])
	assert.Equal(t, "passed", passed["checks"].([]any)[0].(map[string]any)["status"])

	listed := mustInvokeTool(t, "verify_changed", map[string]any{"list_only": true})
	assert.Equal(t, false, listed["passed"])
	assert.Equal(t, "pending", listed["checks"].([]any)[0].(map[string]any)["status"])

	writeProjectFile(t, root, "fail", "")
	failed := mustInvokeTool(t, "verify_changed", nil)
	assert.Equal(t, false, failed["passed"], "a failed check is a result, not a tool error")
	assert.Equal(t, "failed", failed["checks"].([]any)[0].(map[string]any)["status"])

	writeProjectFile(t, root, mcpVerifyScript, "import sys\nsys.exit('unknown base ref: main')\n")
	_, err := invokeTool(t, "verify_changed", nil)
	failure := requireToolError(t, err, mcpCodeFailed)
	assert.Equal(t, []string{"unknown base ref: main"}, failure.Details["output_tail"])
}

func TestMCPToolsRejectOversizedOutput(t *testing.T) {
	root := downstreamProject(t)
	writeProjectFile(t, root, mcpVerifyScript, "")
	t.Chdir(root)
	stubProcess(t, processOutcome{Stdout: []byte(`{"passed":`), Truncated: true})

	for _, tool := range []string{"verify_changed", "route_list"} {
		_, err := invokeTool(t, tool, nil)
		requireToolError(t, err, mcpCodeOutputTooLarge)
	}
}

func TestBoundedProcessCapsOutputAndReportsAMissingProgram(t *testing.T) {
	outcome, err := runBoundedProcess(context.Background(), boundedProcess{
		Dir: t.TempDir(), Timeout: 30 * time.Second,
		Argv: []string{"bash", "-c", "head -c 2000000 /dev/zero | tr '\\0' x; exit 3"},
	})
	require.NoError(t, err)
	assert.Len(t, outcome.Stdout, mcpMaxProcessOutput)
	assert.True(t, outcome.Truncated)
	assert.Equal(t, 3, outcome.ExitCode)

	_, err = runBoundedProcess(context.Background(), boundedProcess{
		Dir: t.TempDir(), Timeout: time.Second, Argv: []string{"fastbuild-no-such-program"},
	})
	requireToolError(t, err, mcpCodeNotAvailable)
}

func TestMCPGeneratorsCreateAStarterAndItsWebFeature(t *testing.T) {
	root := downstreamProject(t)
	// The Web feature is wired at the slots of the Web app; a checkout without apps/web skips that half.
	hasWeb := true
	for _, slot := range pluginregistry.ProjectSlots {
		if !strings.HasPrefix(slot.File, "apps/web/") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "..", filepath.FromSlash(slot.File)))
		if errors.Is(err, os.ErrNotExist) {
			hasWeb = false
			break
		}
		require.NoError(t, err)
		writeProjectFile(t, root, slot.File, string(raw))
	}
	t.Chdir(root)
	stdout := os.Stdout

	module := mustInvokeTool(t, "make_module", map[string]any{"name": "invoice", "scope": "organization"})
	assert.Equal(t, "invoice", module["name"])
	assert.Equal(t, "organization", module["scope"])
	assert.Empty(t, module["warnings"])
	for _, file := range []string{
		"api/internal/domain/invoice.go", "api/internal/modules/invoice/routes.go",
		"api/internal/modules/invoice/repository_postgres_test.go", "packages/contracts/fragments/invoice.yaml",
	} {
		assert.Contains(t, module["created"], file)
	}
	for _, file := range module["created"].([]any) {
		assert.FileExists(t, filepath.Join(root, filepath.FromSlash(file.(string))))
	}
	assert.ElementsMatch(t, []any{"api/internal/infra/config/starters.go", "api/internal/starter/defaults.go"}, module["updated"])
	starters, err := os.ReadFile(filepath.Join(root, "api", "internal", "infra", "config", "starters.go"))
	require.NoError(t, err)
	assert.Contains(t, string(starters), "StarterInvoice")

	wd, err := os.Getwd()
	require.NoError(t, err)
	assert.Equal(t, filepath.Base(root), filepath.Base(wd), "the working directory is restored")
	assert.Same(t, stdout, os.Stdout, "stdout, which carries the protocol, is restored")

	_, err = invokeTool(t, "make_module", map[string]any{"name": "invoice"})
	failure := requireToolError(t, err, mcpCodeFailed)
	assert.Contains(t, failure.Message, "already exists")

	if !hasWeb {
		_, err = invokeTool(t, "make_feature", map[string]any{"name": "invoice", "client": "web"})
		assert.Contains(t, requireToolError(t, err, mcpCodeFailed).Message, "no apps/web")
		return
	}
	_, err = invokeTool(t, "make_feature", map[string]any{"name": "order", "client": "web"})
	assert.Contains(t, requireToolError(t, err, mcpCodeFailed).Message, "make:module order --scope=organization")

	feature := mustInvokeTool(t, "make_feature", map[string]any{"name": "invoice", "client": "web"})
	assert.Equal(t, "web", feature["client"])
	assert.Contains(t, feature["created"], "apps/web/src/features/invoice/index.ts")
	for _, file := range feature["created"].([]any) {
		assert.FileExists(t, filepath.Join(root, filepath.FromSlash(file.(string))))
	}
	assert.Contains(t, feature["updated"], "apps/web/src/config/optional-features.ts")
	features, err := os.ReadFile(filepath.Join(root, "apps", "web", "src", "config", "optional-features.ts"))
	require.NoError(t, err)
	assert.Contains(t, string(features), "'invoice',")
}
