package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/fatih/color"

	"github.com/fastagi/fastbuild/api/internal/infra/mcp"
)

// The inner-loop tools let an agent orient, generate, regenerate derived artifacts, and verify
// without leaving MCP. Each one calls the command or root script a builder would run; none
// reimplements it.

const (
	mcpSyncScript   = "tools/dev/sync.sh"
	mcpVerifyScript = "tools/dev/verify_changed.py"

	mcpMaxTimeoutSeconds = 3600

	mcpContextTimeout     = time.Minute
	mcpRouteListTimeout   = 5 * time.Minute
	mcpSyncCheckTimeout   = 10 * time.Minute
	mcpSyncTimeout        = 15 * time.Minute
	mcpVerifyListTimeout  = 2 * time.Minute
	mcpVerifyTimeout      = 30 * time.Minute
	mcpGeneratorNameLimit = 64
)

// mcpModuleNamePattern is the outer bound on a make_module name: one identifier, so it can never be
// read as an option or a path. validateModuleName then applies the generator's own rule.
var mcpModuleNamePattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*$`)

// mcpContextGit is the git seam of the context tool; tests replace it.
var mcpContextGit contextGitRunner = execContextGitRunner{}

// mcpGeneratorMu serializes generators: they change the process working directory and stdout.
var mcpGeneratorMu sync.Mutex

var timeoutProperty = map[string]any{
	"type": "integer", "minimum": 1, "maximum": mcpMaxTimeoutSeconds,
	"description": "Stop the run after this many seconds. Defaults to the tool's own limit.",
}

func loopTools() []mcp.Tool {
	return []mcp.Tool{
		{
			Name: "context", Title: "Change context", ReadOnly: true,
			Description: "Changed files, impacted units, documents to read first, active contracts, and the " +
				"verification commands for the working tree (context --changed --format=json).",
			InputSchema: object(map[string]any{}),
			Handle: func(ctx context.Context, raw json.RawMessage) (any, error) {
				if err := decodeToolArguments(raw, &struct{}{}); err != nil {
					return nil, err
				}
				return withDeadline(ctx, "context", mcpContextTimeout, func() (any, error) {
					var report bytes.Buffer
					command := &ContextCommand{writer: &report, findRoot: findProjectRoot, git: mcpContextGit}
					if err := command.Run([]string{"--changed", "--format=json"}); err != nil {
						return nil, err
					}
					return json.RawMessage(report.Bytes()), nil
				})
			},
		},
		{
			Name: "route_list", Title: "Route catalog", ReadOnly: true,
			Description: "Routes the API registers with the active starters, built from the current source " +
				"(route:list --format=json). Compiles the API, so the first call takes longer.",
			InputSchema: object(map[string]any{}),
			Handle: func(ctx context.Context, raw json.RawMessage) (any, error) {
				if err := decodeToolArguments(raw, &struct{}{}); err != nil {
					return nil, err
				}
				return routeCatalogFromSource(ctx)
			},
		},
		{
			Name: "sync_check", Title: "Check derived artifacts", ReadOnly: true,
			Description: "Whether the Wire graph, OpenAPI fragments, contract types, starter catalog, and golden " +
				"schema match their sources (make sync-check). Writes nothing; a failed step means: call sync.",
			InputSchema: object(map[string]any{"timeout_seconds": timeoutProperty}),
			Handle: func(ctx context.Context, raw json.RawMessage) (any, error) {
				return runSyncTool(ctx, raw, true)
			},
		},
		{
			Name: "sync", Title: "Regenerate derived artifacts",
			Description: "Regenerate the Wire graph, merge pending OpenAPI fragments, and regenerate contract types, " +
				"the starter catalog, and the golden schema (make sync). Writes generated files in the project. " +
				"Call it after make_module or after editing providers, routes, contracts, or migrations.",
			InputSchema: object(map[string]any{"timeout_seconds": timeoutProperty}),
			Handle: func(ctx context.Context, raw json.RawMessage) (any, error) {
				return runSyncTool(ctx, raw, false)
			},
		},
		{
			Name: "verify_changed", Title: "Verify changed files", ReadOnly: true,
			Description: "Run the narrowest checks that cover the changed files and return each check's status and " +
				"failure output (make verify-changed ARGS=--json). With list_only, select the checks without running them.",
			InputSchema: object(map[string]any{
				"list_only":       map[string]any{"type": "boolean", "description": "Return the selected checks without running them."},
				"timeout_seconds": timeoutProperty,
			}),
			Handle: verifyChanged,
		},
		{
			Name: "make_module", Title: "Generate an API starter",
			Description: "Generate an optional API starter (domain, model, service, handler, repository, routes, " +
				"migration, OpenAPI fragment) and wire it (make:module). Writes files in the project. Call sync next.",
			InputSchema: object(map[string]any{
				"name": map[string]any{
					"type": "string", "pattern": mcpModuleNamePattern.String(), "maxLength": mcpGeneratorNameLimit,
					"description": "Singular resource name such as invoice or BlogPost.",
				},
				"scope": map[string]any{
					"type": "string", "enum": []string{moduleScopeOrganization},
					"description": "organization confines every route to the active organization. Omit for user-authenticated routes without ownership.",
				},
			}, "name"),
			Handle: makeModule,
		},
		{
			Name: "make_feature", Title: "Generate a client feature",
			Description: "Generate the client feature for a starter created with make_module scope=organization and " +
				"wire it (make:feature). Writes files in the project. Call sync before it and verify_changed after it.",
			InputSchema: object(map[string]any{
				"name": map[string]any{
					"type": "string", "pattern": webFeatureNamePattern.String(), "maxLength": mcpGeneratorNameLimit,
					"description": "The starter's name: one lowercase word such as invoice.",
				},
				"client": map[string]any{"type": "string", "enum": []string{mcpFeatureClientWeb}, "description": "The client to generate for."},
			}, "name", "client"),
			Handle: makeFeature,
		},
	}
}

const mcpFeatureClientWeb = "web"

func invalidArguments(format string, args ...any) *mcp.ToolError {
	return &mcp.ToolError{Code: mcpCodeInvalidArguments, Message: fmt.Sprintf(format, args...)}
}

func decodeToolArguments(raw json.RawMessage, target any) error {
	if err := mcp.DecodeArguments(raw, target); err != nil {
		return invalidArguments("%v", err)
	}
	return nil
}

// toolTimeout returns the requested timeout, or fallback when none was requested.
func toolTimeout(requested *int, fallback time.Duration) (time.Duration, error) {
	if requested == nil {
		return fallback, nil
	}
	if *requested < 1 || *requested > mcpMaxTimeoutSeconds {
		return 0, invalidArguments("timeout_seconds must be between 1 and %d", mcpMaxTimeoutSeconds)
	}
	return time.Duration(*requested) * time.Second, nil
}

// withDeadline bounds an in-process read. On timeout the read is abandoned, not interrupted.
func withDeadline(ctx context.Context, tool string, limit time.Duration, run func() (any, error)) (any, error) {
	type result struct {
		value any
		err   error
	}
	done := make(chan result, 1)
	go func() {
		value, err := run()
		done <- result{value, err}
	}()
	timer := time.NewTimer(limit)
	defer timer.Stop()
	select {
	case finished := <-done:
		return finished.value, finished.err
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-timer.C:
		return nil, &mcp.ToolError{
			Code:    mcpCodeTimeout,
			Message: fmt.Sprintf("%s did not finish within %s", tool, limit),
			Details: map[string]any{"timeout_seconds": limit.Seconds()},
		}
	}
}

// devScript resolves a root script, or reports that this project does not ship it: project:init
// keeps tools/dev, but a downstream tree may have stripped it.
func devScript(tool, script string) (root string, err error) {
	root, err = findProjectRoot()
	if err != nil {
		return "", err
	}
	if !fileExists(filepath.Join(root, filepath.FromSlash(script))) {
		return "", &mcp.ToolError{
			Code:    mcpCodeNotAvailable,
			Message: fmt.Sprintf("%s is not available in this project: %s does not exist", tool, script),
			Details: map[string]any{"missing": script},
		}
	}
	return root, nil
}

func routeCatalogFromSource(ctx context.Context) (any, error) {
	root, err := findProjectRoot()
	if err != nil {
		return nil, err
	}
	// The server's own binary knows only the routes it was built with, so the catalog comes from a
	// fresh build of the current source. Listing routes needs no database.
	outcome, err := mcpRunProcess(ctx, boundedProcess{
		Dir:     filepath.Join(root, "api"),
		Argv:    []string{"go", "run", "./cmd/fastbuild", "route:list", "--format=json"},
		Env:     []string{"DB_ENABLED=false"},
		Timeout: mcpRouteListTimeout,
	})
	if err != nil {
		return nil, err
	}
	if outcome.Truncated {
		return nil, &mcp.ToolError{Code: mcpCodeOutputTooLarge, Message: "the route catalog exceeds the output limit"}
	}
	var catalog registeredRouteCatalog
	if outcome.ExitCode != 0 || json.Unmarshal(outcome.Stdout, &catalog) != nil || catalog.Kind != routeCatalogKind {
		return nil, &mcp.ToolError{
			Code:    mcpCodeFailed,
			Message: "route:list did not produce a route catalog; the API may not compile or its configuration may be invalid",
			Details: map[string]any{"exit_code": outcome.ExitCode, "output_tail": outputTail(outcome.Stderr)},
		}
	}
	return catalog, nil
}

type syncStep struct {
	Name   string   `json:"name"`
	Status string   `json:"status"`
	Output []string `json:"output,omitempty"`
}

func runSyncTool(ctx context.Context, raw json.RawMessage, check bool) (any, error) {
	var args struct {
		TimeoutSeconds *int `json:"timeout_seconds"`
	}
	if err := decodeToolArguments(raw, &args); err != nil {
		return nil, err
	}
	tool, mode, fallback, argv := "sync", "write", mcpSyncTimeout, []string{"bash", mcpSyncScript}
	if check {
		tool, mode, fallback, argv = "sync_check", "check", mcpSyncCheckTimeout, append(argv, "--check")
	}
	timeout, err := toolTimeout(args.TimeoutSeconds, fallback)
	if err != nil {
		return nil, err
	}
	root, err := devScript(tool, mcpSyncScript)
	if err != nil {
		return nil, err
	}
	outcome, err := mcpRunProcess(ctx, boundedProcess{Dir: root, Argv: argv, Timeout: timeout})
	if err != nil {
		return nil, err
	}
	steps := parseSyncSteps(string(outcome.Stdout))
	failed := 0
	for _, step := range steps {
		if step.Status == "failed" {
			failed++
		}
	}
	if outcome.ExitCode != 0 && failed == 0 {
		// The script stopped before or outside its steps, so there is no per-step status to return.
		return nil, &mcp.ToolError{
			Code:    mcpCodeFailed,
			Message: fmt.Sprintf("%s exited with status %d without reporting a failed step", mcpSyncScript, outcome.ExitCode),
			Details: map[string]any{"exit_code": outcome.ExitCode, "output_tail": outputTail(outcome.Stdout, outcome.Stderr)},
		}
	}
	result := map[string]any{
		"mode": mode, "passed": outcome.ExitCode == 0, "steps": steps,
		"seconds": outcome.Seconds, "output_truncated": outcome.Truncated,
	}
	switch {
	case outcome.ExitCode == 0:
	case check:
		result["next"] = "Read each failed step's output. When an artifact is stale, call sync and keep the regenerated files."
	default:
		result["next"] = "Fix the failed steps from their output, then call sync again."
	}
	return result, nil
}

// parseSyncSteps reads sync.sh's report: one "ok", "FAIL", or "skip" line per step, with a failed
// step's log indented beneath it.
func parseSyncSteps(report string) []syncStep {
	statuses := []struct{ prefix, status string }{
		{"  ok    ", "ok"}, {"  FAIL  ", "failed"}, {"  skip  ", "skipped"},
	}
	steps := []syncStep{}
lines:
	for _, line := range strings.Split(report, "\n") {
		line = strings.ToValidUTF8(strings.TrimRight(line, "\r"), "?")
		for _, candidate := range statuses {
			if name, ok := strings.CutPrefix(line, candidate.prefix); ok {
				steps = append(steps, syncStep{Name: strings.TrimSpace(name), Status: candidate.status})
				continue lines
			}
		}
		if detail, ok := strings.CutPrefix(line, "        "); ok && len(steps) > 0 && steps[len(steps)-1].Status == "failed" {
			steps[len(steps)-1].Output = append(steps[len(steps)-1].Output, detail)
		}
	}
	return steps
}

func verifyChanged(ctx context.Context, raw json.RawMessage) (any, error) {
	var args struct {
		ListOnly       bool `json:"list_only"`
		TimeoutSeconds *int `json:"timeout_seconds"`
	}
	if err := decodeToolArguments(raw, &args); err != nil {
		return nil, err
	}
	fallback, argv := mcpVerifyTimeout, []string{"python3", mcpVerifyScript, "--json"}
	if args.ListOnly {
		fallback, argv = mcpVerifyListTimeout, append(argv, "--list")
	}
	timeout, err := toolTimeout(args.TimeoutSeconds, fallback)
	if err != nil {
		return nil, err
	}
	root, err := devScript("verify_changed", mcpVerifyScript)
	if err != nil {
		return nil, err
	}
	outcome, err := mcpRunProcess(ctx, boundedProcess{Dir: root, Argv: argv, Timeout: timeout})
	if err != nil {
		return nil, err
	}
	if outcome.Truncated {
		return nil, &mcp.ToolError{Code: mcpCodeOutputTooLarge, Message: "the verification summary exceeds the output limit"}
	}
	// The script exits 1 when a check fails and still prints its summary; that is a result.
	var summary map[string]json.RawMessage
	if outcome.ExitCode > 1 || json.Unmarshal(outcome.Stdout, &summary) != nil {
		return nil, &mcp.ToolError{
			Code:    mcpCodeFailed,
			Message: fmt.Sprintf("%s exited with status %d without a JSON summary", mcpVerifyScript, outcome.ExitCode),
			Details: map[string]any{"exit_code": outcome.ExitCode, "output_tail": outputTail(outcome.Stderr)},
		}
	}
	return json.RawMessage(bytes.TrimSpace(outcome.Stdout)), nil
}

func makeModule(_ context.Context, raw json.RawMessage) (any, error) {
	var args struct {
		Name  string `json:"name"`
		Scope string `json:"scope"`
	}
	if err := decodeToolArguments(raw, &args); err != nil {
		return nil, err
	}
	if len(args.Name) > mcpGeneratorNameLimit || !mcpModuleNamePattern.MatchString(args.Name) {
		return nil, invalidArguments("name must be one identifier of letters, digits, and underscores, starting with a letter")
	}
	data := moduleScaffoldData(args.Name)
	if err := validateModuleName(data); err != nil {
		return nil, invalidArguments("%v", err)
	}
	argv := []string{args.Name}
	switch args.Scope {
	case "":
	case moduleScopeOrganization:
		argv = append(argv, "--scope="+moduleScopeOrganization)
	default:
		return nil, invalidArguments("scope must be %q or omitted", moduleScopeOrganization)
	}
	root, err := findProjectRoot()
	if err != nil {
		return nil, err
	}

	// make:module reports what it wrote on its console output, relative to the api directory for
	// created files and to the project root for wired ones.
	report, runErr := runGenerator(root, func() error { return NewMakeModuleCommand().Run(argv) })
	created, updated, warnings := []string{}, []string{}, []string{}
	for _, line := range strings.Split(report, "\n") {
		if _, file, ok := strings.Cut(line, "Created: "); ok {
			created = append(created, path.Clean(path.Join("api", filepath.ToSlash(strings.TrimSpace(file)))))
		} else if _, file, ok := strings.Cut(line, "Updated: "); ok {
			updated = append(updated, filepath.ToSlash(strings.TrimSpace(file)))
		} else if _, warning, ok := strings.Cut(line, "⚠ "); ok {
			warnings = append(warnings, strings.TrimSpace(warning))
		}
	}
	if runErr != nil {
		return nil, generatorFailure("make_module", runErr, created, updated)
	}
	return map[string]any{
		"name": data["PackageName"], "scope": args.Scope,
		"created": created, "updated": updated, "warnings": warnings,
		"next": []string{
			"Set the starter summary in api/internal/modules/" + data["Package"] + "/provider.go and review its OpenAPI fragment.",
			"Call sync.",
			"Enable it with OPTIONAL_STARTERS, then call verify_changed.",
		},
	}, nil
}

func makeFeature(_ context.Context, raw json.RawMessage) (any, error) {
	var args struct {
		Name   string `json:"name"`
		Client string `json:"client"`
	}
	if err := decodeToolArguments(raw, &args); err != nil {
		return nil, err
	}
	if args.Client != mcpFeatureClientWeb {
		return nil, invalidArguments("client must be %q", mcpFeatureClientWeb)
	}
	if len(args.Name) > mcpGeneratorNameLimit || !webFeatureNamePattern.MatchString(args.Name) {
		return nil, invalidArguments("name must be one lowercase word such as project or invoice")
	}
	name, err := parseMakeFeatureArgs([]string{args.Name, "--" + mcpFeatureClientWeb})
	if err != nil {
		return nil, invalidArguments("%v", err)
	}
	root, err := findProjectRoot()
	if err != nil {
		return nil, err
	}

	var created, updated []string
	if _, runErr := runGenerator(root, func() (generateErr error) {
		created, updated, generateErr = generateWebFeature(name)
		return generateErr
	}); runErr != nil {
		return nil, generatorFailure("make_feature", runErr, created, updated)
	}
	return map[string]any{
		"name": name, "client": mcpFeatureClientWeb,
		"created": append([]string{}, created...), "updated": append([]string{}, updated...),
		"next": []string{
			"Select it with NEXT_PUBLIC_OPTIONAL_FEATURES=organization," + name + ".",
			"Call verify_changed.",
		},
	}, nil
}

func generatorFailure(tool string, err error, created, updated []string) error {
	var toolErr *mcp.ToolError
	if errors.As(err, &toolErr) {
		return toolErr
	}
	return &mcp.ToolError{
		Code:    mcpCodeFailed,
		Message: tool + ": " + err.Error(),
		Details: map[string]any{"created": append([]string{}, created...), "updated": append([]string{}, updated...)},
	}
}

// runGenerator runs a generator as the CLI does: from the api directory, with its console output
// captured instead of written to stdout, which carries the protocol. It returns that output.
func runGenerator(root string, run func() error) (report string, err error) {
	mcpGeneratorMu.Lock()
	defer mcpGeneratorMu.Unlock()

	previousDir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	if err = os.Chdir(filepath.Join(root, "api")); err != nil {
		return "", err
	}
	defer func() {
		if restoreErr := os.Chdir(previousDir); restoreErr != nil && err == nil {
			err = restoreErr
		}
	}()

	reader, writer, err := os.Pipe()
	if err != nil {
		return "", err
	}
	type capture struct {
		data []byte
		err  error
	}
	captured := make(chan capture, 1)
	go func() {
		data, readErr := io.ReadAll(io.LimitReader(reader, mcpMaxProcessOutput))
		if readErr == nil {
			// Keep draining so a generator that prints more than the limit never blocks.
			_, readErr = io.Copy(io.Discard, reader)
		}
		captured <- capture{data, readErr}
	}()

	previousStdout, previousColorOutput, previousNoColor := os.Stdout, color.Output, color.NoColor
	os.Stdout, color.Output, color.NoColor = writer, writer, true
	runErr := func() error {
		defer func() {
			os.Stdout, color.Output, color.NoColor = previousStdout, previousColorOutput, previousNoColor
			_ = writer.Close()
		}()
		return run()
	}()
	output := <-captured
	_ = reader.Close()
	if runErr == nil {
		runErr = output.err
	}
	return string(output.data), runErr
}
