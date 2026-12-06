package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/fastagi/fastbuild/api/internal/infra/console"
	"github.com/fastagi/fastbuild/api/internal/infra/mcp"
	"github.com/fastagi/fastbuild/api/internal/infra/projectdocs"
)

// routeCatalogTimeout bounds one route:list run started by the route_catalog tool.
const routeCatalogTimeout = 2 * time.Minute

// routeCatalogRunner returns the output of `route:list --format=json` for the project at root.
// Tests replace it; the default starts this binary again so that assembling the application never
// writes to the protocol stream or keeps resources in the long-lived server.
var routeCatalogRunner = runRouteCatalogProcess

func runRouteCatalogProcess(ctx context.Context, root string, optionalStarters *string) ([]byte, error) {
	executable, err := os.Executable()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, routeCatalogTimeout)
	defer cancel()
	command := exec.CommandContext(ctx, executable, "route:list", "--format=json")
	// The API directory is where the project's environment files live, so the starter selection is
	// the project's own. Routes do not depend on a database or an AI provider being reachable.
	command.Dir = filepath.Join(root, "api")
	command.Env = append(os.Environ(), "DB_ENABLED=false", "AI_ENABLED=false")
	if optionalStarters != nil {
		command.Env = append(command.Env, "OPTIONAL_STARTERS="+*optionalStarters)
	}
	var stderr bytes.Buffer
	command.Stderr = &stderr
	output, err := command.Output()
	if err != nil {
		detail := strings.TrimSpace(stderr.String())
		if len(detail) > 2000 {
			detail = detail[len(detail)-2000:]
		}
		return nil, fmt.Errorf("route:list failed: %w\n%s", err, detail)
	}
	return output, nil
}

// projectTools are the read-only tools that answer "what does this project have": its documents,
// its registered routes, and its commands. app may be nil outside the CLI.
func projectTools(app *console.Application) []mcp.Tool {
	return []mcp.Tool{
		{
			Name: "docs_list", Title: "Find documentation", ReadOnly: true,
			Description: "Where this project's rules and guides are: the authority maps from its AGENTS.md files " +
				"(concern to authoritative file) and every readable document, contract, and skill on disk. " +
				"The files belong to the checkout, so they match the project's FastBuild version.",
			InputSchema: object(map[string]any{
				"query": map[string]any{"type": "string", "description": "Optional words; keeps entries whose concern, path, or title contains every word."},
			}),
			Handle: func(_ context.Context, raw json.RawMessage) (any, error) {
				var args struct{ Query string }
				if err := mcp.DecodeArguments(raw, &args); err != nil {
					return nil, err
				}
				root, err := findProjectRoot()
				if err != nil {
					return nil, err
				}
				authority, err := projectdocs.AuthorityMap(root)
				if err != nil {
					return nil, err
				}
				documents, err := projectdocs.List(root)
				if err != nil {
					return nil, err
				}
				words := strings.Fields(strings.ToLower(args.Query))
				matches := func(fields ...string) bool {
					text := strings.ToLower(strings.Join(fields, " "))
					for _, word := range words {
						if !strings.Contains(text, word) {
							return false
						}
					}
					return true
				}
				keptAuthority := []projectdocs.Entry{}
				for _, entry := range authority {
					if matches(entry.Concern, entry.Read, strings.Join(entry.Paths, " ")) {
						keptAuthority = append(keptAuthority, entry)
					}
				}
				keptDocuments := []projectdocs.Document{}
				for _, document := range documents {
					if matches(document.Path, document.Title) {
						keptDocuments = append(keptDocuments, document)
					}
				}
				result := map[string]any{
					"fastbuild_version": currentScaffoldVersion(), "initialized": projectInitialized(root),
					"authority": keptAuthority, "documents": keptDocuments,
				}
				if fileExists(filepath.Join(root, filepath.FromSlash(projectdocs.IndexPath))) {
					result["index"] = projectdocs.IndexPath
				}
				return result, nil
			},
		},
		{
			Name: "docs_read", Title: "Read documentation", ReadOnly: true,
			Description: "Read a document, contract, or skill by the project-relative path docs_list returned. " +
				"Only documentation is readable; source code, configuration, and environment files are not.",
			InputSchema: object(map[string]any{
				"path":       map[string]any{"type": "string", "description": "Project-relative path, such as api/docs/DATABASE.md."},
				"start_line": map[string]any{"type": "integer", "minimum": 1, "description": "First line to return; defaults to 1."},
				"max_lines": map[string]any{"type": "integer", "minimum": 1, "maximum": projectdocs.MaxLines,
					"description": fmt.Sprintf("Lines to return; defaults to %d.", projectdocs.DefaultLines)},
			}, "path"),
			Handle: func(_ context.Context, raw json.RawMessage) (any, error) {
				var args struct {
					Path      string `json:"path"`
					StartLine int    `json:"start_line"`
					MaxLines  int    `json:"max_lines"`
				}
				if err := mcp.DecodeArguments(raw, &args); err != nil {
					return nil, err
				}
				if strings.TrimSpace(args.Path) == "" {
					return nil, errors.New("path is required; call docs_list")
				}
				root, err := findProjectRoot()
				if err != nil {
					return nil, err
				}
				return projectdocs.Read(root, args.Path, args.StartLine, args.MaxLines)
			},
		},
		{
			Name: "route_catalog", Title: "Registered routes", ReadOnly: true,
			Description: "The HTTP routes the API registers for this project's starter selection: the route:list JSON " +
				"catalog (method and path only). Request, response, and error behavior is in packages/contracts/; " +
				"see api/docs/ROUTE_DISCOVERY.md.",
			InputSchema: object(map[string]any{
				"optional_starters": map[string]any{"type": "array", "items": map[string]any{"type": "string"},
					"description": "Optional starters to assemble instead of the project's configured selection; empty for none."},
			}),
			Handle: func(ctx context.Context, raw json.RawMessage) (any, error) {
				var args struct {
					OptionalStarters *[]string `json:"optional_starters"`
				}
				if err := mcp.DecodeArguments(raw, &args); err != nil {
					return nil, err
				}
				var selection *string
				if args.OptionalStarters != nil {
					for _, name := range *args.OptionalStarters {
						if !routeCatalogStarterPattern.MatchString(name) {
							return nil, fmt.Errorf("optional starter %q is not a starter name; call project_info", name)
						}
					}
					joined := strings.Join(*args.OptionalStarters, ",")
					selection = &joined
				}
				root, err := findProjectRoot()
				if err != nil {
					return nil, err
				}
				output, err := routeCatalogRunner(ctx, root, selection)
				if err != nil {
					return nil, err
				}
				var catalog registeredRouteCatalog
				decoder := json.NewDecoder(bytes.NewReader(output))
				decoder.DisallowUnknownFields()
				if err := decoder.Decode(&catalog); err != nil || catalog.Kind != routeCatalogKind {
					return nil, errors.New("route:list did not return a route catalog")
				}
				return catalog, nil
			},
		},
		{
			Name: "command_list", Title: "CLI commands", ReadOnly: true,
			Description: "Every fastbuild CLI command with its description and usage. Run one from api/ with " +
				"go run ./cmd/fastbuild <name>.",
			InputSchema: object(map[string]any{
				"group": map[string]any{"type": "string", "description": "Optional prefix before the colon, such as make, plugin, or migrate."},
			}),
			Handle: func(_ context.Context, raw json.RawMessage) (any, error) {
				var args struct{ Group string }
				if err := mcp.DecodeArguments(raw, &args); err != nil {
					return nil, err
				}
				if app == nil {
					return nil, errors.New("the command list is available only from the fastbuild CLI")
				}
				commands := []console.CommandInfo{}
				for _, info := range app.Commands() {
					if args.Group == "" || info.Group == args.Group {
						commands = append(commands, info)
					}
				}
				return map[string]any{"run": "cd api && go run ./cmd/fastbuild <name>", "commands": commands}, nil
			},
		},
	}
}

// projectInitialized reports whether project:init has run in the project at root.
func projectInitialized(root string) bool {
	return fileExists(filepath.Join(root, projectMarkerFile))
}
