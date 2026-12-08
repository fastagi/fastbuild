package projectdocs

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func project(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for relative, content := range files {
		file := filepath.Join(root, filepath.FromSlash(relative))
		require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o755))
		require.NoError(t, os.WriteFile(file, []byte(content), 0o644))
	}
	return root
}

func TestAllowedKeepsReadingInsideTheDocumentationRoots(t *testing.T) {
	for _, allowed := range []string{
		"AGENTS.md", "UPGRADING.md", "docs/README.md", "docs/adr/0001.md",
		"api/AGENTS.md", "api/docs/DATABASE.md", "api/docs/route-catalog.schema.json",
		"api/.agents/skills/api-development/SKILL.md",
		"apps/admin/AGENTS.md", "apps/admin/docs/SECURITY.md",
		"apps/admin/.agents/skills/admin-feature-development/agents/openai.yaml",
		"packages/contracts/README.md", "packages/contracts/openapi.yaml",
		".agents/skills/README.md", ".agents/skills/core/code-review/SKILL.md", "api/database/README.md",
	} {
		assert.True(t, Allowed(allowed), allowed)
	}
	for _, refused := range []string{
		"", "/etc/passwd", "../AGENTS.md", "docs/../../secret.md", "docs/../api/.env", "docs//README.md",
		"./docs/README.md", `docs\README.md`, "docs/README.md/",
		".env", "api/.env", "api/.env.example", "docs/.hidden/notes.md", ".git/config", ".claude/CLAUDE.md",
		"api/go.mod", "api/internal/infra/config/config.go", "api/internal/notes.md",
		"apps/web/package.json", "apps/web/src/NOTES.md", "apps/web/node_modules/x/README.md",
		"packages/contracts/package.json", "packages/contracts/pnpm-lock.yaml", "packages/contracts/scripts/lib/NOTES.md",
		".agents/config.yaml", ".agents/skills/scripts/validate-skill.sh", "docs/setup.sh", "Makefile",
	} {
		assert.False(t, Allowed(refused), refused)
	}
}

func TestReadReturnsAWindowOfAnAllowedDocument(t *testing.T) {
	root := project(t, map[string]string{"docs/GUIDE.md": "# Guide\none\ntwo\nthree\n", "docs/EMPTY.md": ""})

	whole, err := Read(root, "docs/GUIDE.md", 0, 0)
	require.NoError(t, err)
	assert.Equal(t, &Content{Path: "docs/GUIDE.md", StartLine: 1, EndLine: 4, TotalLines: 4, Text: "# Guide\none\ntwo\nthree"}, whole)

	window, err := Read(root, "./docs/GUIDE.md", 2, 2)
	require.NoError(t, err)
	assert.Equal(t, "one\ntwo", window.Text)
	assert.Equal(t, 3, window.EndLine)
	assert.True(t, window.Truncated)

	empty, err := Read(root, "docs/EMPTY.md", 0, 0)
	require.NoError(t, err)
	assert.Zero(t, empty.TotalLines)

	_, err = Read(root, "docs/GUIDE.md", 9, 0)
	assert.ErrorContains(t, err, "past the last line")
	_, err = Read(root, "docs/GUIDE.md", -1, 0)
	assert.Error(t, err)
	_, err = Read(root, "docs/MISSING.md", 0, 0)
	assert.ErrorContains(t, err, "docs_list")
}

func TestReadRefusesPathsThatLeaveTheDocumentationRoots(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "secret.md")
	require.NoError(t, os.WriteFile(outside, []byte("secret"), 0o644))
	root := project(t, map[string]string{
		"docs/GUIDE.md": "# Guide\n", "api/.env": "DB_PASSWORD=secret\n", "api/internal/secret.md": "secret",
		"docs/binary.md": "a\x00b",
	})
	require.NoError(t, os.Symlink(outside, filepath.Join(root, "docs", "outside.md")))
	require.NoError(t, os.Symlink(filepath.Join(root, "api", ".env"), filepath.Join(root, "docs", "env.md")))
	require.NoError(t, os.Symlink(filepath.Join(root, "api", "internal"), filepath.Join(root, "docs", "internal")))
	require.NoError(t, os.Mkdir(filepath.Join(root, "docs", "folder.md"), 0o755))

	for _, relative := range []string{
		outside, "../" + filepath.Base(filepath.Dir(outside)) + "/secret.md", "docs/../api/.env", "api/.env",
		"docs/outside.md", "docs/env.md", "docs/internal/secret.md", "docs/folder.md", "docs/binary.md",
		"docs/%2e%2e/api/.env", "docs/GUIDE.md\x00.go",
	} {
		_, err := Read(root, relative, 0, 0)
		require.Error(t, err, relative)
		assert.NotContains(t, err.Error(), "secret\n", relative)
	}
	_, err := Read(root, "docs/outside.md", 0, 0)
	assert.ErrorIs(t, err, ErrNotAllowed)
}

func TestListFindsDocumentsAndSkipsEverythingElse(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "secret.md")
	require.NoError(t, os.WriteFile(outside, []byte("# Secret\n"), 0o644))
	root := project(t, map[string]string{
		"AGENTS.md": "# Project\n", "docs/GUIDE.md": "intro\n# Guide\n", "api/docs/DATABASE.md": "# Database\n",
		"packages/contracts/openapi.yaml": "openapi: 3.1.0\n", "api/main.go": "package main\n",
		"apps/web/node_modules/pkg/README.md": "# Dependency\n", ".git/README.md": "# Git\n", "api/.env": "X=1\n",
	})
	require.NoError(t, os.Symlink(outside, filepath.Join(root, "docs", "outside.md")))

	documents, err := List(root)
	require.NoError(t, err)
	assert.Equal(t, []Document{
		{Path: "AGENTS.md", Title: "Project"},
		{Path: "api/docs/DATABASE.md", Title: "Database"},
		{Path: "docs/GUIDE.md", Title: "Guide"},
		{Path: "packages/contracts/openapi.yaml"},
	}, documents)
}

func TestAuthorityMapReadsTheTablesInAgentsFiles(t *testing.T) {
	root := project(t, map[string]string{
		"AGENTS.md": strings.Join([]string{
			"# Project", "", "## Authority Map", "",
			"| Concern | Authority |", "|---|---|",
			"| Vocabulary | [CONTEXT.md](CONTEXT.md) |",
			"| Releases | [docs/scaffold/RELEASES.md](docs/scaffold/RELEASES.md), [docs/CI.md](docs/CI.md#gates) |",
			"| Capability HTTP behavior | The owning file under `packages/contracts/` |",
			"| Escape | [up](../outside.md), [site](https://example.com/x.md) |",
			"", "Prose after the table.", "", "| Not | Part |", "",
		}, "\n"),
		"CONTEXT.md": "# Context\n", "docs/CI.md": "# CI\n",
		"apps/admin/AGENTS.md": "# Admin\n\n## Authority Map\n\n| Concern | Read |\n| --- | --- |\n" +
			"| Security | [docs/SECURITY.md](docs/SECURITY.md) |\n| HTTP | [contracts](../../packages/contracts/) |\n",
		"apps/admin/docs/SECURITY.md":  "# Security\n",
		"packages/contracts/README.md": "# Contracts\n",
		"apps/web/AGENTS.md":           "# Web\n\nNo map here.\n",
	})

	entries, err := AuthorityMap(root)
	require.NoError(t, err)
	assert.Equal(t, []Entry{
		{Unit: ".", Concern: "Vocabulary", Read: "CONTEXT.md", Paths: []string{"CONTEXT.md"}, Source: "AGENTS.md"},
		{Unit: ".", Concern: "Releases", Read: "docs/scaffold/RELEASES.md, docs/CI.md", Paths: []string{"docs/CI.md"},
			Missing: []string{"docs/scaffold/RELEASES.md"}, Source: "AGENTS.md"},
		{Unit: ".", Concern: "Capability HTTP behavior", Read: "The owning file under `packages/contracts/`", Paths: []string{}, Source: "AGENTS.md"},
		{Unit: ".", Concern: "Escape", Read: "up, site", Paths: []string{}, Source: "AGENTS.md"},
		{Unit: "apps/admin", Concern: "Security", Read: "docs/SECURITY.md", Paths: []string{"apps/admin/docs/SECURITY.md"}, Source: "apps/admin/AGENTS.md"},
		{Unit: "apps/admin", Concern: "HTTP", Read: "contracts", Paths: []string{"packages/contracts/"}, Source: "apps/admin/AGENTS.md"},
	}, entries)
}

func TestAuthorityMapMatchesThisRepository(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", "..", "..", ".."))
	require.NoError(t, err)
	entries, err := AuthorityMap(root)
	require.NoError(t, err)

	units := map[string]bool{}
	for _, entry := range entries {
		units[entry.Unit] = true
		// project:init strips docs/scaffold/, so an initialized project lacks those guides.
		missing := slices.DeleteFunc(slices.Clone(entry.Missing), func(linked string) bool {
			return strings.HasPrefix(linked, "docs/scaffold/")
		})
		assert.Empty(t, missing, "%s: %s", entry.Source, entry.Concern)
		for _, linked := range entry.Paths {
			if strings.HasSuffix(linked, "/") {
				continue
			}
			_, readErr := Read(root, linked, 0, 1)
			assert.NoError(t, readErr, "%s: %s", entry.Source, linked)
		}
	}
	for _, unit := range []string{".", "api", "apps/web", "apps/admin"} {
		assert.True(t, units[unit], "authority map for %s", unit)
	}
	_, err = Read(root, IndexPath, 0, 1)
	assert.NoError(t, err, "the documentation entry point exists")
}
