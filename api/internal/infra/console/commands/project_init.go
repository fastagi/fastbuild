package commands

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/fastagi/fastbuild/api/internal/infra/config"
	"github.com/fastagi/fastbuild/api/internal/infra/console"
	"github.com/fastagi/fastbuild/api/internal/infra/pluginregistry"
	"github.com/fastagi/fastbuild/api/internal/starter"
)

// The scaffold identity is assembled from parts so project:init never rewrites its own search
// strings, which keeps this command and its tests valid in an initialized project.
const (
	scaffoldSlug       = "fast" + "build"
	scaffoldModulePath = "github.com/fastagi/" + scaffoldSlug + "/api"
	scaffoldRepository = "https://github.com/fastagi/" + scaffoldSlug
	projectMarkerFile  = ".fastbuild-project.json"
	scaffoldIdentifier = "dev.fastagi." + scaffoldSlug
)

// Desktop clients a project can start with. The scaffold holds both; a project keeps at most one.
const (
	desktopElectron = "electron"
	desktopWails    = "wails"
	desktopNone     = "none"

	electronDir = "apps/desktop"
	wailsDir    = "apps/desktop-wails"
)

var (
	projectSlugPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{1,30}[a-z0-9]$`)
	// desktopNamePattern keeps a name valid in every format the Wails build files use: XML, YAML,
	// JSON, NSIS, and Go.
	desktopNamePattern   = regexp.MustCompile(`^[\p{L}\p{N}][\p{L}\p{N} ._-]*$`)
	identifierUnsafe     = regexp.MustCompile(`[^a-z0-9-]+`)
	projectModulePattern = regexp.MustCompile(`^[a-z0-9.-]+\.[a-z]{2,}(/[A-Za-z0-9._~-]+)+$`)
)

// ProjectOptions describes the downstream identity written by project:init.
type ProjectOptions struct {
	Name       string
	Slug       string
	Module     string
	Repository string
	Starters   []string
	// Template installs a registry template's plugins and selects the starters they need.
	Template string
	// Desktop is the desktop client to keep: electron (the default), wails, or none.
	Desktop string
	// pluginStarters are the starters the template's plugins install; they are selected in the
	// environment files but do not exist until the plugins are installed.
	pluginStarters []string
}

// ProjectMarker records where a downstream project came from, so upgrades can be compared against
// the scaffold version it started from.
type ProjectMarker struct {
	Name            string    `json:"name"`
	Slug            string    `json:"slug"`
	Module          string    `json:"module"`
	Repository      string    `json:"repository"`
	Starters        []string  `json:"starters"`
	Template        string    `json:"template,omitempty"`
	Desktop         string    `json:"desktop,omitempty"`
	ScaffoldVersion string    `json:"scaffold_version"`
	InitializedAt   time.Time `json:"initialized_at"`
}

// ProjectInitCommand turns a fresh copy of the scaffold into a named downstream project.
type ProjectInitCommand struct {
	output *console.Output
}

func NewProjectInitCommand() *ProjectInitCommand {
	return &ProjectInitCommand{output: console.NewOutput()}
}

func (c *ProjectInitCommand) Name() string { return "project:init" }
func (c *ProjectInitCommand) Description() string {
	return "Rename a fresh scaffold copy into a downstream project and select its starters"
}
func (c *ProjectInitCommand) Usage() string {
	return `project:init --name="Acme Platform" --slug=acme --module=github.com/acme/platform/api ` +
		`[--repository=https://github.com/acme/platform] [--starters=organization,permission] [--template=<name>] ` +
		`[--desktop=electron|wails|none]`
}

func (c *ProjectInitCommand) Run(args []string) error {
	options := ProjectOptions{}
	options.Name, _ = flagValue(args, "name")
	options.Slug, _ = flagValue(args, "slug")
	options.Module, _ = flagValue(args, "module")
	options.Repository, _ = flagValue(args, "repository")
	if raw, ok := flagValue(args, "starters"); ok {
		options.Starters = splitList(raw)
	}
	options.Template, _ = flagValue(args, "template")
	options.Desktop, _ = flagValue(args, "desktop")
	root, err := repositoryRoot()
	if err != nil {
		return err
	}
	marker, changed, err := InitProject(root, options, scaffoldVersion(root), time.Now().UTC())
	if err != nil {
		return err
	}
	c.output.Success("Initialized %s (%s) from FastBuild %s", marker.Name, marker.Module, marker.ScaffoldVersion)
	c.output.Line("Rewrote %d files.", changed)
	if marker.Template != "" {
		c.output.Line("Installed template %s; finish each plugin's INTEGRATION.md steps, then plugin:doctor.", marker.Template)
	}
	if marker.Desktop == desktopWails {
		c.output.Line("Desktop bundle identifier: %s. Change it before the first release, never after.", desktopIdentifier(*marker))
	}
	c.output.Line("Next:")
	c.output.Line("  1. cd api && go mod tidy && go build ./... && cd .. && make check")
	c.output.Line("  2. make dev, then sign in with the seeded accounts")
	c.output.Line("  3. Add product skills under .agents/skills/domain/ and run: cd api && go run ./cmd/fastbuild agent:sync")
	c.output.Line("  4. Add capabilities from the plugin registry: cd api && go run ./cmd/fastbuild plugin:search <words>")
	return nil
}

// InitProject rewrites the scaffold identity in every tracked text file under root and writes the
// project marker. It refuses to run twice or on invalid input, and returns the rewritten file count.
func InitProject(root string, options ProjectOptions, version string, now time.Time) (*ProjectMarker, int, error) {
	template, err := resolveTemplate(root, &options)
	if err != nil {
		return nil, 0, err
	}
	options, err = normalizeProjectOptions(options)
	if err != nil {
		return nil, 0, err
	}
	if _, statErr := os.Stat(filepath.Join(root, projectMarkerFile)); statErr == nil {
		return nil, 0, fmt.Errorf("%s exists: this project is already initialized", projectMarkerFile)
	}
	files, err := trackedFiles(root)
	if err != nil {
		return nil, 0, err
	}

	rewrite := projectRewriter(options)
	changed := 0
	for _, relative := range files {
		path := filepath.Join(root, relative)
		content, readErr := os.ReadFile(path)
		if readErr != nil {
			return nil, changed, readErr
		}
		if bytes.IndexByte(content, 0) >= 0 {
			continue // binary
		}
		updated := string(rewrite(filepath.ToSlash(relative), content))
		if updated == string(content) {
			continue
		}
		info, statErr := os.Stat(path)
		if statErr != nil {
			return nil, changed, statErr
		}
		if writeErr := os.WriteFile(path, []byte(updated), info.Mode().Perm()); writeErr != nil {
			return nil, changed, writeErr
		}
		changed++
	}

	if template != nil {
		if installErr := installTemplate(root, template.Name, version); installErr != nil {
			return nil, changed, installErr
		}
	}

	// A new project installs plugins from the release it started from and strips scaffold-only
	// maintainer directories (registry, tools/scaffold, .agents/skills/scaffold, docs/scaffold),
	// along with the desktop clients it did not select.
	scaffoldOnly := []string{registryDir, "tools/scaffold", ".agents/skills/scaffold", "docs/scaffold"}
	for _, dir := range append(scaffoldOnly, unselectedDesktopDirs(options.Desktop)...) {
		if removeErr := os.RemoveAll(filepath.Join(root, filepath.FromSlash(dir))); removeErr != nil {
			return nil, changed, removeErr
		}
	}
	if dropErr := dropDocsIndexRows(root, unselectedDesktopDirs(options.Desktop)); dropErr != nil {
		return nil, changed, dropErr
	}

	marker := &ProjectMarker{
		Name:            options.Name,
		Slug:            options.Slug,
		Module:          options.Module,
		Repository:      options.Repository,
		Starters:        append(append([]string{}, options.Starters...), options.pluginStarters...),
		Template:        options.Template,
		Desktop:         options.Desktop,
		ScaffoldVersion: version,
		InitializedAt:   now,
	}
	encoded, err := json.MarshalIndent(marker, "", "  ")
	if err != nil {
		return nil, changed, err
	}
	if err := os.WriteFile(filepath.Join(root, projectMarkerFile), append(encoded, '\n'), 0o644); err != nil {
		return nil, changed, err
	}
	return marker, changed, nil
}

// resolveTemplate reads the template from the scaffold registry and adds the starters it needs to
// the options: core starters to Starters, the starters its plugins install to pluginStarters.
func resolveTemplate(root string, options *ProjectOptions) (*pluginregistry.IndexEntry, error) {
	if options.Template == "" {
		return nil, nil
	}
	index, err := pluginregistry.NewLocalSource(filepath.Join(root, registryDir), "local:registry").Index()
	if err != nil {
		return nil, fmt.Errorf("--template needs the scaffold registry: %w", err)
	}
	template, ok := index.Find(options.Template)
	if !ok || template.PluginKind() != pluginregistry.KindTemplate {
		return nil, fmt.Errorf("--template: %q is not a template in registry/; list them with plugin:search --kind=template", options.Template)
	}
	for _, starter := range template.Requires.Starters {
		if !slices.Contains(options.Starters, starter) {
			options.Starters = append(options.Starters, starter)
		}
	}
	for _, include := range template.Includes {
		if member, found := index.Find(include); found && member.Starter != nil {
			options.pluginStarters = append(options.pluginStarters, member.Starter.Name)
		}
	}
	return template, nil
}

// installTemplate installs a template's plugins from the scaffold registry. The lock records the
// release the files came from, so plugin:update can later merge against it.
func installTemplate(root, name, version string) error {
	label := "local:registry"
	if parsed, err := pluginregistry.ParseVersion(version); err == nil && version == "v"+parsed.String() {
		label = "github:" + scaffoldGitHubRepository + "@" + version
	}
	installer, err := newProjectInstaller(root, pluginregistry.NewLocalSource(filepath.Join(root, registryDir), label))
	if err != nil {
		return err
	}
	_, err = installer.InstallTemplate(name)
	return err
}

// projectRewriter returns the identity rewrite project:init applies to each scaffold file: module
// path, repository, package names, application name, and starter selection. project:upgrade
// applies the same rewrite to both releases so they compare with the project's files.
func projectRewriter(options ProjectOptions) func(relative string, content []byte) []byte {
	rewriteDesktop := desktopRewriter(options)
	replacer := strings.NewReplacer(
		scaffoldModulePath, options.Module,
		scaffoldRepository, options.Repository,
		`"name": "`+scaffoldSlug+`-web"`, `"name": "`+options.Slug+`-web"`,
		`"name": "`+scaffoldSlug+`-admin"`, `"name": "`+options.Slug+`-admin"`,
		`"name": "@`+scaffoldSlug+`/contracts"`, `"name": "@`+options.Slug+`/contracts"`,
	)
	fileRewrites := map[string]func(string) string{
		"api/.env.example":        setLine("APP_NAME=", options.Name),
		"apps/admin/.env.example": setLine("VITE_APP_NAME=", options.Name),
		"compose.dev.yaml":        setLine("name: ", options.Slug+"-dev"),
	}
	if options.Starters != nil {
		starters := append(append([]string{}, options.Starters...), options.pluginStarters...)
		web, admin := browserFeatures(starters)
		fileRewrites["api/.env.example"] = chain(fileRewrites["api/.env.example"],
			setLine("OPTIONAL_STARTERS=", strings.Join(starters, ",")))
		fileRewrites["apps/web/.env.example"] = setLine("NEXT_PUBLIC_OPTIONAL_FEATURES=", strings.Join(web, ","))
		fileRewrites["apps/admin/.env.example"] = chain(fileRewrites["apps/admin/.env.example"],
			setLine("VITE_OPTIONAL_FEATURES=", strings.Join(admin, ",")))
		fileRewrites["tools/dev/dev.sh"] = chain(
			setShellDefault("FASTBUILD_DEV_STARTERS", strings.Join(starters, ",")),
			setShellDefault("FASTBUILD_DEV_WEB_FEATURES", strings.Join(web, ",")),
			setShellDefault("FASTBUILD_DEV_ADMIN_FEATURES", strings.Join(admin, ",")),
		)
	}
	return func(relative string, content []byte) []byte {
		if bytes.IndexByte(content, 0) >= 0 {
			return content // binary
		}
		if strings.HasPrefix(relative, wailsDir+"/") {
			return []byte(rewriteDesktop(relative, string(content)))
		}
		updated := replacer.Replace(string(content))
		if rewrite := fileRewrites[relative]; rewrite != nil {
			updated = rewrite(updated)
		}
		return []byte(updated)
	}
}

// desktopRewriter names the Wails client. It owns its whole directory, because the client has its own
// Go module and puts the product name and identifier in build files.
func desktopRewriter(options ProjectOptions) func(relative, content string) string {
	identity := strings.NewReplacer(
		strings.TrimSuffix(scaffoldModulePath, "/api")+"/"+wailsDir, desktopModule(options.Module),
		scaffoldIdentifier, desktopIdentifier(ProjectMarker{Module: options.Module, Slug: options.Slug}),
		scaffoldSlug+"-desktop", options.Slug+"-desktop",
	)
	display := strings.NewReplacer("FastBuild", options.Name, "FastAGI", options.Name)
	return func(relative, content string) string {
		content = identity.Replace(content)
		path := strings.TrimPrefix(relative, wailsDir+"/")
		if strings.HasPrefix(path, "build/") || path == "internal/infra/config/config.go" || path == "frontend/index.html" {
			content = display.Replace(content)
		}
		return content
	}
}

func desktopModule(module string) string {
	return strings.TrimSuffix(module, "/api") + "/" + wailsDir
}

// desktopIdentifier derives a reverse-DNS identifier from the module path: github.com/acme/platform
// with the slug acme-app becomes io.github.acme.acme-app.
func desktopIdentifier(marker ProjectMarker) string {
	parts := strings.Split(strings.ToLower(marker.Module), "/")
	host := strings.Split(parts[0], ".")
	slices.Reverse(host)
	if parts[0] == "github.com" && len(parts) > 1 {
		host = []string{"io", "github", strings.Trim(identifierUnsafe.ReplaceAllString(parts[1], "-"), "-")}
	}
	return strings.Join(append(host, marker.Slug), ".")
}

// docsIndex links each unit's guidance; it must not point at a client the project removed.
const docsIndex = "docs/README.md"

// dropDocsIndexRows removes the docs index lines that link into a removed directory.
func dropDocsIndexRows(root string, removed []string) error {
	path := filepath.Join(root, filepath.FromSlash(docsIndex))
	content, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) || len(removed) == 0 {
		return nil
	}
	if err != nil {
		return err
	}
	lines := strings.SplitAfter(string(content), "\n")
	kept := lines[:0]
	for _, line := range lines {
		if !linksInto(line, removed) {
			kept = append(kept, line)
		}
	}
	updated := strings.Join(kept, "")
	if updated == string(content) {
		return nil
	}
	return os.WriteFile(path, []byte(updated), 0o644)
}

func linksInto(line string, dirs []string) bool {
	for _, dir := range dirs {
		if strings.Contains(line, "(../"+dir+"/") {
			return true
		}
	}
	return false
}

// unselectedDesktopDirs lists the desktop clients a project does not keep. A project created before
// the choice existed records nothing, which means Electron.
func unselectedDesktopDirs(selected string) []string {
	switch selected {
	case desktopWails:
		return []string{electronDir}
	case desktopNone:
		return []string{electronDir, wailsDir}
	default:
		return []string{wailsDir}
	}
}

func normalizeProjectOptions(options ProjectOptions) (ProjectOptions, error) {
	options.Name = strings.TrimSpace(options.Name)
	options.Slug = strings.TrimSpace(options.Slug)
	options.Module = strings.TrimSuffix(strings.TrimSpace(options.Module), "/")
	options.Repository = strings.TrimSuffix(strings.TrimSpace(options.Repository), "/")
	var problems []string
	if options.Name == "" || len([]rune(options.Name)) > 60 || strings.ContainsAny(options.Name, "\n\r=\"") {
		problems = append(problems, "--name must be 1-60 characters without quotes, '=' or newlines")
	}
	if !projectSlugPattern.MatchString(options.Slug) {
		problems = append(problems, "--slug must be 3-32 lowercase letters, digits, or hyphens and start with a letter")
	}
	if !projectModulePattern.MatchString(options.Module) || options.Module == scaffoldModulePath {
		problems = append(problems, "--module must be a new Go module path such as github.com/acme/platform/api")
	}
	if options.Repository == "" && strings.HasPrefix(options.Module, "github.com/") {
		options.Repository = "https://" + strings.TrimSuffix(options.Module, "/api")
	}
	if options.Repository != "" && !strings.HasPrefix(options.Repository, "https://") {
		problems = append(problems, "--repository must be an https URL")
	}
	if options.Repository == "" {
		problems = append(problems, "--repository is required when --module is not on github.com")
	}
	if options.Starters != nil {
		cfg := &config.Config{Starters: config.StarterConfig{Optional: options.Starters}}
		if _, err := starter.ConfiguredManifests(cfg, nil); err != nil {
			problems = append(problems, "--starters: "+err.Error())
		}
	}
	switch options.Desktop = strings.TrimSpace(options.Desktop); options.Desktop {
	case "":
		options.Desktop = desktopElectron
	case desktopElectron, desktopNone:
	case desktopWails:
		if !desktopNamePattern.MatchString(options.Name) {
			problems = append(problems, "--name may contain only letters, digits, spaces, '.', '_', and '-' with --desktop=wails")
		}
	default:
		problems = append(problems, "--desktop must be electron, wails, or none")
	}
	if len(problems) > 0 {
		return options, errors.New(strings.Join(problems, "; "))
	}
	return options, nil
}

// browserFeatures derives the Web and Admin feature selections that match the API starters.
func browserFeatures(starters []string) (web, admin []string) {
	for _, name := range starters {
		if name != config.StarterOperator {
			web = append(web, name)
		}
	}
	if slices.Contains(starters, config.StarterOperator) {
		admin = append(admin, config.StarterOperator)
		for _, name := range []string{config.StarterOrganization, config.StarterWebhook, config.StarterNotification} {
			if slices.Contains(starters, name) {
				admin = append(admin, name)
			}
		}
	}
	return web, admin
}

func setLine(prefix, value string) func(string) string {
	return func(content string) string {
		lines := strings.Split(content, "\n")
		for index, line := range lines {
			if strings.HasPrefix(line, prefix) {
				lines[index] = prefix + value
			}
		}
		return strings.Join(lines, "\n")
	}
}

// setShellDefault rewrites `NAME="${NAME:-default}"`-style defaults in tools/dev/dev.sh.
func setShellDefault(variable, value string) func(string) string {
	pattern := regexp.MustCompile(`\$\{` + variable + `:-[^}]*\}`)
	return func(content string) string {
		return pattern.ReplaceAllLiteralString(content, "${"+variable+":-"+value+"}")
	}
}

func chain(rewrites ...func(string) string) func(string) string {
	return func(content string) string {
		for _, rewrite := range rewrites {
			if rewrite != nil {
				content = rewrite(content)
			}
		}
		return content
	}
}

func splitList(raw string) []string {
	values := []string{}
	for _, value := range strings.Split(raw, ",") {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			values = append(values, trimmed)
		}
	}
	return values
}

func repositoryRoot() (string, error) {
	output, err := exec.Command("git", "rev-parse", "--show-toplevel").Output()
	if err != nil {
		return "", fmt.Errorf("project:init must run inside the project's git repository: %w", err)
	}
	root := strings.TrimSpace(string(output))
	for _, required := range []string{"api/go.mod", "packages/contracts/openapi.yaml"} {
		if _, err := os.Stat(filepath.Join(root, required)); err != nil {
			return "", fmt.Errorf("%s is not a FastBuild repository: %s is missing", root, required)
		}
	}
	return root, nil
}

func trackedFiles(root string) ([]string, error) {
	command := exec.Command("git", "ls-files", "-z")
	command.Dir = root
	output, err := command.Output()
	if err != nil {
		return nil, fmt.Errorf("list tracked files: %w", err)
	}
	var files []string
	for _, file := range strings.Split(string(output), "\x00") {
		if file != "" {
			files = append(files, file)
		}
	}
	return files, nil
}

func scaffoldVersion(root string) string {
	command := exec.Command("git", "describe", "--tags", "--always")
	command.Dir = root
	output, err := command.Output()
	if err != nil {
		return "unknown"
	}
	return strings.TrimSpace(string(output))
}
