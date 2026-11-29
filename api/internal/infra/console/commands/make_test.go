package commands

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"text/template"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

func TestMakeModuleCommandCreatesDDDScaffold(t *testing.T) {
	wd, err := os.Getwd()
	require.NoError(t, err)

	tmp := t.TempDir()
	require.NoError(t, os.Chdir(tmp))
	defer func() {
		_ = os.Chdir(wd)
	}()

	cmd := NewMakeModuleCommand()
	require.NoError(t, cmd.Run([]string{"BlogPost"}))

	domainPath := filepath.Join(tmp, "internal", "domain", "blog_post.go")
	moduleDir := filepath.Join(tmp, "internal", "modules", "blog_post")

	requiredFiles := []string{
		domainPath,
		filepath.Join(moduleDir, "model.go"),
		filepath.Join(moduleDir, "service.go"),
		filepath.Join(moduleDir, "handler.go"),
		filepath.Join(moduleDir, "repository.go"),
		filepath.Join(moduleDir, "dto.go"),
		filepath.Join(moduleDir, "routes.go"),
		filepath.Join(moduleDir, "service_test.go"),
		filepath.Join(moduleDir, "provider.go"),
		filepath.Join(moduleDir, "error_mappings.go"),
	}

	for _, path := range requiredFiles {
		_, statErr := os.Stat(path)
		assert.NoError(t, statErr, path)
	}

	handlerContent, err := os.ReadFile(filepath.Join(moduleDir, "handler.go"))
	require.NoError(t, err)
	assert.Contains(t, string(handlerContent), "assembly.RouteModule")
	assert.Contains(t, string(handlerContent), "Failed to list blog_posts")

	routesContent, err := os.ReadFile(filepath.Join(moduleDir, "routes.go"))
	require.NoError(t, err)
	assert.Contains(t, string(routesContent), "func (h *Handler) RegisterRoutes")
	assert.Contains(t, string(routesContent), "/blog_posts")
}

func TestMakeServiceCommandUsesExistingModuleScaffold(t *testing.T) {
	wd, err := os.Getwd()
	require.NoError(t, err)

	tmp := t.TempDir()
	require.NoError(t, os.Chdir(tmp))
	defer func() {
		_ = os.Chdir(wd)
	}()

	require.NoError(t, os.MkdirAll(filepath.Join("internal", "modules", "order_item"), 0755))

	cmd := NewMakeServiceCommand()
	require.NoError(t, cmd.Run([]string{"OrderItem"}))

	servicePath := filepath.Join(tmp, "internal", "modules", "order_item", "service.go")
	domainPath := filepath.Join(tmp, "internal", "domain", "order_item.go")

	_, err = os.Stat(servicePath)
	require.NoError(t, err)
	_, err = os.Stat(domainPath)
	require.NoError(t, err)

	_, err = os.Stat(filepath.Join(tmp, "app", "order_item", "service.go"))
	assert.Error(t, err)
	assert.True(t, os.IsNotExist(err))

	serviceContent, err := os.ReadFile(servicePath)
	require.NoError(t, err)
	assert.Contains(t, string(serviceContent), "domain.OrderItemRepository")
	assert.Contains(t, string(serviceContent), "CreateOrderItemRequest")
}

func TestMakeServiceCommandRequiresExistingModule(t *testing.T) {
	wd, err := os.Getwd()
	require.NoError(t, err)

	tmp := t.TempDir()
	require.NoError(t, os.Chdir(tmp))
	defer func() {
		_ = os.Chdir(wd)
	}()

	cmd := NewMakeServiceCommand()
	err = cmd.Run([]string{"Invoice"})
	require.Error(t, err)
	assert.True(t, strings.Contains(err.Error(), "make:module Invoice"))
}

// TestMakeModuleGeneratesAWiredStarterThatBuilds generates a starter against copies of the wiring
// files, then compiles and tests it inside the real module through a Go build overlay, so the
// generator's output is proven to build, pass its own tests, and satisfy the starter catalog.
func TestMakeModuleGeneratesAWiredStarterThatBuilds(t *testing.T) {
	assertGeneratedStarterBuildsAndPasses(t, []string{"BlogPost"})
}

// TestMakeModuleGeneratesAnOrganizationScopedStarter proves the --scope=organization output without
// edits: its service tests reject another organization, and its repository test proves the same in
// SQL when FASTBUILD_TEST_POSTGRES_DSN is set.
func TestMakeModuleGeneratesAnOrganizationScopedStarter(t *testing.T) {
	tmp := assertGeneratedStarterBuildsAndPasses(t, []string{"BlogPost", "--scope=organization"})

	module := filepath.Join(tmp, "internal", "modules", "blog_post")
	routes, err := os.ReadFile(filepath.Join(module, "routes.go"))
	require.NoError(t, err)
	assert.Contains(t, string(routes), `group.WithMiddleware("auth", "organization_context")`)
	provider, err := os.ReadFile(filepath.Join(module, "provider.go"))
	require.NoError(t, err)
	assert.Contains(t, string(provider), "config.StarterOrganization")
	repository, err := os.ReadFile(filepath.Join(module, "repository.go"))
	require.NoError(t, err)
	assert.NotContains(t, string(repository), ".Save(", "Save writes by primary key alone")
	assert.FileExists(t, filepath.Join(module, "repository_postgres_test.go"))
}

// TestMakeModuleGeneratesAUserScopedStarter proves the --scope=user output without edits: its
// service tests reject another user, and its repository test proves the same in SQL when
// FASTBUILD_TEST_POSTGRES_DSN is set.
func TestMakeModuleGeneratesAUserScopedStarter(t *testing.T) {
	tmp := assertGeneratedStarterBuildsAndPasses(t, []string{"BlogPost", "--scope=user"})

	read := func(parts ...string) string {
		raw, err := os.ReadFile(filepath.Join(append([]string{tmp}, parts...)...))
		require.NoError(t, err)
		return string(raw)
	}
	module := []string{"internal", "modules", "blog_post"}
	file := func(name string) string { return read(append(module, name)...) }

	routes := file("routes.go")
	assert.Contains(t, routes, `group.WithMiddleware("auth")`)
	assert.NotContains(t, routes, "organization_context")
	assert.NotContains(t, routes, "user_id", "no route names a user in its path")

	handler := file("handler.go")
	assert.Equal(t, 5, strings.Count(handler, "httphandler.GetUserID(c)"), "every handler takes the signed-in user")
	assert.NotContains(t, handler, "OrganizationContext")
	assert.NotContains(t, file("dto.go"), "UserID", "a request body never names the owner")

	assert.NotContains(t, file("provider.go"), "config.StarterOrganization")
	assert.Contains(t, read("internal", "domain", "blog_post.go"), "UserID")
	assert.Contains(t, file("model.go"), "UserID")

	repository := file("repository.go")
	assert.NotContains(t, repository, ".Save(", "Save writes by primary key alone")
	assert.Equal(t, 3, strings.Count(repository, `"user_id = ? AND id = ?"`), "read, update, and delete name the owner")
	assert.Contains(t, repository, `Where("user_id = ?", userID)`)
	assert.Contains(t, file("repository_postgres_test.go"), "testplatform.OpenPostgres")

	migrations, err := filepath.Glob(filepath.Join(tmp, "database", "migrations", "*_create_blog_posts_table.go"))
	require.NoError(t, err)
	require.Len(t, migrations, 1)
	migration, err := os.ReadFile(migrations[0])
	require.NoError(t, err)
	assert.Contains(t, string(migration), "user_id bigint NOT NULL")
	assert.Contains(t, string(migration), "REFERENCES users (id)")
	assert.Contains(t, string(migration), "CREATE INDEX idx_blog_posts_user_id ON blog_posts (user_id, id)")
}

func TestMakeModuleParsesScope(t *testing.T) {
	for _, scope := range []string{moduleScopeOrganization, moduleScopeUser} {
		name, parsed, err := parseMakeModuleArgs([]string{"BlogPost", "--scope=" + scope})
		require.NoError(t, err)
		assert.Equal(t, "BlogPost", name)
		assert.Equal(t, scope, parsed)
	}
	_, parsed, err := parseMakeModuleArgs([]string{"BlogPost"})
	require.NoError(t, err)
	assert.Empty(t, parsed)
}

func TestMakeModuleRejectsUnknownScope(t *testing.T) {
	for _, scope := range []string{"team", ""} {
		_, _, err := parseMakeModuleArgs([]string{"BlogPost", "--scope=" + scope})
		require.ErrorContains(t, err, "--scope=organization")
		require.ErrorContains(t, err, "--scope=user")
	}
	_, _, err := parseMakeModuleArgs([]string{"--scope=organization"})
	require.ErrorContains(t, err, "module name is required")
	_, _, err = parseMakeModuleArgs([]string{"--scope=user"})
	require.ErrorContains(t, err, "module name is required")
}

func TestUserScopedOpenAPIFragmentOnlyStatesTheOwnership(t *testing.T) {
	assert.NotContains(t, userScopedOpenAPIFragmentTemplate, unownedFragmentDescription)
	assert.Contains(t, userScopedOpenAPIFragmentTemplate, "owned by the signed-in user")
	assert.NotContains(t, userScopedOpenAPIFragmentTemplate, "OrganizationContext")
	assert.Equal(t,
		strings.Replace(openAPIFragmentTemplate, unownedFragmentDescription, "", 1),
		strings.Replace(userScopedOpenAPIFragmentTemplate,
			"resources owned by the signed-in user; another user's record is reported as not found.", "", 1),
		"the user scope changes nothing but the ownership description")

	var rendered bytes.Buffer
	require.NoError(t, template.Must(template.New("").Parse(userScopedOpenAPIFragmentTemplate)).
		Execute(&rendered, moduleScaffoldData("BlogPost")))
	var fragment map[string]any
	require.NoError(t, yaml.Unmarshal(rendered.Bytes(), &fragment), "the fragment must stay valid YAML")
}

func TestScopedOpenAPIFragmentRequiresTheOrganizationHeaderOnEveryOperation(t *testing.T) {
	const header = "#/components/parameters/OrganizationContext"
	assert.Equal(t, 5, strings.Count(openAPIFragmentTemplate, "operationId:"))
	assert.Equal(t, 5, strings.Count(scopedOpenAPIFragmentTemplate, header))
	assert.Equal(t, 5, strings.Count(scopedOpenAPIFragmentTemplate, "#/components/responses/Forbidden"))
	assert.Equal(t, 5, strings.Count(scopedOpenAPIFragmentTemplate, "#/components/responses/OrganizationContextInvalid"))
	assert.NotContains(t, scopedOpenAPIFragmentTemplate, "#/components/responses/InvalidInput")

	var rendered bytes.Buffer
	require.NoError(t, template.Must(template.New("").Parse(scopedOpenAPIFragmentTemplate)).
		Execute(&rendered, moduleScaffoldData("BlogPost")))
	var fragment map[string]any
	require.NoError(t, yaml.Unmarshal(rendered.Bytes(), &fragment), "the fragment must stay valid YAML")
}

// assertGeneratedStarterBuildsAndPasses runs make:module with args and returns the generated api
// directory.
func assertGeneratedStarterBuildsAndPasses(t *testing.T, args []string) string {
	t.Helper()
	if testing.Short() {
		t.Skip("compiles generated code against the whole API module")
	}
	wd, err := os.Getwd()
	require.NoError(t, err)
	apiRoot, err := filepath.Abs(filepath.Join(wd, "..", "..", "..", ".."))
	require.NoError(t, err)

	// make:module runs in the api directory of a checkout and wires the starter at its slots.
	tmp := filepath.Join(t.TempDir(), "api")
	wiringFiles := []string{
		filepath.Join("internal", "infra", "config", "starters.go"),
		filepath.Join("internal", "starter", "defaults.go"),
		"go.mod",
	}
	for _, rel := range wiringFiles {
		raw, readErr := os.ReadFile(filepath.Join(apiRoot, rel))
		require.NoError(t, readErr)
		require.NoError(t, os.MkdirAll(filepath.Dir(filepath.Join(tmp, rel)), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(tmp, rel), raw, 0o644))
	}

	require.NoError(t, os.Chdir(tmp))
	runErr := NewMakeModuleCommand().Run(args)
	require.NoError(t, os.Chdir(wd))
	require.NoError(t, runErr)

	starters, err := os.ReadFile(filepath.Join(tmp, wiringFiles[0]))
	require.NoError(t, err)
	assert.Contains(t, string(starters), `StarterBlogPost     = "blogpost"`)
	defaults, err := os.ReadFile(filepath.Join(tmp, wiringFiles[1]))
	require.NoError(t, err)
	assert.Contains(t, string(defaults), "blogpost.NewStarterManifest(h.BlogPost)")

	replace := map[string]string{}
	require.NoError(t, filepath.WalkDir(tmp, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil || entry.IsDir() {
			return walkErr
		}
		rel, relErr := filepath.Rel(tmp, path)
		if relErr != nil {
			return relErr
		}
		replace[filepath.Join(apiRoot, rel)] = path
		return nil
	}))
	overlay, err := json.Marshal(map[string]any{"Replace": replace})
	require.NoError(t, err)
	overlayPath := filepath.Join(t.TempDir(), "overlay.json")
	require.NoError(t, os.WriteFile(overlayPath, overlay, 0o644))

	for _, args := range [][]string{
		// go vet cannot enter a package directory that exists only in the overlay, so compile with
		// go build and run tests with vet disabled; golangci-lint covers generated code in CI.
		{"build", "-overlay=" + overlayPath, "./internal/modules/blog_post", "./internal/starter", "./internal/infra/config", "./database/migrations", "./internal/wiring"},
		{"test", "-count=1", "-vet=off", "-overlay=" + overlayPath, "./internal/starter"},
		{"test", "-c", "-vet=off", "-overlay=" + overlayPath, "-o", filepath.Join(tmp, "blogpost.test"), "./internal/modules/blog_post"},
	} {
		command := exec.Command("go", args...)
		command.Dir = apiRoot
		output, cmdErr := command.CombinedOutput()
		require.NoError(t, cmdErr, "go %s\n%s", strings.Join(args[:1], " "), output)
	}

	// The generated package exists only in the overlay, so run its compiled tests from the copy.
	generatedTests := exec.Command(filepath.Join(tmp, "blogpost.test"), "-test.count=1")
	generatedTests.Dir = filepath.Join(tmp, "internal", "modules", "blog_post")
	output, err := generatedTests.CombinedOutput()
	require.NoError(t, err, "generated starter tests\n%s", output)
	return tmp
}
