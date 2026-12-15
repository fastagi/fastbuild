package commands

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type stubContextGitRunner struct {
	responses map[string]string
	errors    map[string]error
}

func (s stubContextGitRunner) Run(_ string, args ...string) (string, error) {
	key := strings.Join(args, " ")
	if err, ok := s.errors[key]; ok {
		return "", err
	}
	return s.responses[key], nil
}

func TestParseContextOptions(t *testing.T) {
	tests := []struct {
		name      string
		args      []string
		want      contextOptions
		wantError string
	}{
		{
			name: "defaults",
			args: nil,
			want: contextOptions{changed: true, format: contextFormatAgent},
		},
		{
			name: "changed with json equals",
			args: []string{"--changed", "--format=json", "--base=main"},
			want: contextOptions{changed: true, format: contextFormatJSON, base: "main"},
		},
		{
			name: "space separated format and base",
			args: []string{"--format", "agent", "--base", "origin/main"},
			want: contextOptions{changed: true, format: contextFormatAgent, base: "origin/main"},
		},
		{
			name: "global env flags accepted",
			args: []string{"--env=dev", "--env-file", ".env", "--changed"},
			want: contextOptions{changed: true, format: contextFormatAgent},
		},
		{
			name:      "invalid format",
			args:      []string{"--format=yaml"},
			wantError: "--format must be agent or json",
		},
		{
			name:      "duplicate format",
			args:      []string{"--format=agent", "--format=json"},
			wantError: "--format may be provided only once",
		},
		{
			name:      "empty base",
			args:      []string{"--base="},
			wantError: "--base requires a non-empty ref",
		},
		{
			name:      "unknown option",
			args:      []string{"--unknown"},
			wantError: `unknown context option "--unknown"`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseContextOptions(tt.args)
			if tt.wantError != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.wantError)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestContextCommandCleanWorkingTree(t *testing.T) {
	var out bytes.Buffer
	cmd := &ContextCommand{
		writer:   &out,
		findRoot: func() (string, error) { return t.TempDir(), nil },
		git: stubContextGitRunner{
			responses: map[string]string{
				"rev-parse --abbrev-ref HEAD": "main\n",
				"status --porcelain=v1 -uall": "",
			},
		},
	}

	assert.True(t, cmd.SuppressCompletionOutput())

	require.NoError(t, cmd.Run([]string{"--changed", "--format=agent"}))
	assert.Contains(t, out.String(), "FastBuild Context (branch: main)")
	assert.Contains(t, out.String(), "Units: none")
	assert.Contains(t, out.String(), "Files (0): none")
	assert.Contains(t, out.String(), "Verify: none")

	out.Reset()
	require.NoError(t, cmd.Run([]string{"--changed", "--format=json"}))
	var report contextReport
	require.NoError(t, json.Unmarshal(out.Bytes(), &report))
	assert.Equal(t, "fastbuild.context", report.Kind)
	assert.Equal(t, 1, report.SchemaVersion)
	assert.Equal(t, "main", report.Branch)
	assert.Empty(t, report.ChangedFiles)
	assert.Empty(t, report.ImpactedUnits)
	assert.Empty(t, report.ReadFirst)
	assert.Empty(t, report.ActiveContracts)
	assert.Empty(t, report.SyncReasons)
	assert.Empty(t, report.VerifyCommands)
	assert.Contains(t, out.String(), `"sync_reasons": []`)
}

func TestContextCommandSingleAPIModuleAndRoutes(t *testing.T) {
	var out bytes.Buffer
	cmd := &ContextCommand{
		writer:   &out,
		findRoot: func() (string, error) { return t.TempDir(), nil },
		git: stubContextGitRunner{
			responses: map[string]string{
				"rev-parse --abbrev-ref HEAD": "feat/user-profile\n",
				"status --porcelain=v1 -uall": " M api/internal/modules/user/handler.go\n?? api/internal/modules/user/routes.go\n",
			},
		},
	}

	require.NoError(t, cmd.Run([]string{"--changed", "--format=json"}))

	var report contextReport
	require.NoError(t, json.Unmarshal(out.Bytes(), &report))
	assert.Equal(t, []string{"api"}, report.ImpactedUnits)
	assert.Equal(t, []string{"api/AGENTS.md"}, report.ReadFirst)
	assert.Equal(t, []string{"packages/contracts/AUTHENTICATION.md"}, report.ActiveContracts)
	assert.Equal(t, []string{"routes"}, report.SyncReasons)
	assert.Equal(t, []string{
		"make verify-changed",
		"cd api && go test ./internal/modules/user/...",
		"cd api && make route-catalog-check",
	}, report.VerifyCommands)

	out.Reset()
	require.NoError(t, cmd.Run([]string{"--format=agent"}))
	assert.Contains(t, out.String(), "Sync first: make sync (routes changed)")
	assert.Contains(t, out.String(), "Verify (the first is the default; the rest are single checks):\n  - make verify-changed\n")
}

func TestContextCommandMultiUnitWithBaseDiffAndRenames(t *testing.T) {
	var out bytes.Buffer
	cmd := &ContextCommand{
		writer:   &out,
		findRoot: func() (string, error) { return t.TempDir(), nil },
		git: stubContextGitRunner{
			responses: map[string]string{
				"rev-parse --abbrev-ref HEAD": "feat/webhooks-ui\n",
				"status --porcelain=v1 -uall": strings.Join([]string{
					"R  apps/web/src/old.ts -> apps/web/src/features/webhooks/page.tsx",
					" M packages/contracts/openapi.yaml",
					"?? .agents/config.yaml",
				}, "\n") + "\n",
				"diff --name-only main...HEAD": "api/internal/modules/webhook/service.go\napps/admin/src/routes/webhooks.tsx\n",
			},
		},
	}

	require.NoError(t, cmd.Run([]string{"--changed", "--base=main", "--format=json"}))

	var report contextReport
	require.NoError(t, json.Unmarshal(out.Bytes(), &report))
	assert.Equal(t, "main", report.Base)
	assert.Equal(t, []string{"api", "apps/web", "apps/admin", "packages/contracts", ".agents"}, report.ImpactedUnits)
	assert.Equal(t, []string{
		"api/AGENTS.md",
		"apps/web/AGENTS.md",
		"apps/admin/AGENTS.md",
		"packages/contracts/README.md",
		"AGENTS.md",
	}, report.ReadFirst)
	assert.Equal(t, []string{
		"packages/contracts/OPENAPI.md",
		"packages/contracts/WEBHOOKS.md",
	}, report.ActiveContracts)
	assert.Equal(t, []string{"contracts"}, report.SyncReasons)
	assert.Equal(t, "make verify-changed", report.VerifyCommands[0])
	assert.Contains(t, report.VerifyCommands, "cd api && go test ./internal/modules/webhook/...")
	assert.Contains(t, report.VerifyCommands, "cd apps/web && corepack pnpm type-check && corepack pnpm lint")
	assert.Contains(t, report.VerifyCommands, "cd apps/admin && corepack pnpm type-check && corepack pnpm lint")
	assert.Contains(t, report.VerifyCommands, "make contract-check")
	assert.Contains(t, report.VerifyCommands, "make agent-check-changed")
	assert.Contains(t, report.VerifyCommands, "make check # before release")
}

func contextReportFor(t *testing.T, status ...string) contextReport {
	t.Helper()
	var out bytes.Buffer
	cmd := &ContextCommand{
		writer:   &out,
		findRoot: func() (string, error) { return t.TempDir(), nil },
		git: stubContextGitRunner{responses: map[string]string{
			"rev-parse --abbrev-ref HEAD": "feat/units\n",
			"status --porcelain=v1 -uall": strings.Join(status, "\n") + "\n",
		}},
	}
	require.NoError(t, cmd.Run([]string{"--format=json"}))
	var report contextReport
	require.NoError(t, json.Unmarshal(out.Bytes(), &report))
	return report
}

func TestContextKnowsEveryUnit(t *testing.T) {
	tests := []struct {
		file      string
		unit      string
		readFirst string
		verify    []string
	}{
		{
			"apps/desktop/src/app.tsx", "apps/desktop", "apps/desktop/AGENTS.md",
			[]string{"cd apps/desktop && corepack pnpm type-check && corepack pnpm lint && corepack pnpm test"},
		},
		{
			"apps/desktop-wails/internal/app/app.go", "apps/desktop-wails", "apps/desktop-wails/AGENTS.md",
			[]string{"make -C apps/desktop-wails check"},
		},
		{
			"apps/mobile/app/index.tsx", "apps/mobile", "apps/mobile/AGENTS.md",
			[]string{"cd apps/mobile && corepack pnpm type-check && corepack pnpm test"},
		},
		{
			"packages/contract-types/src/openapi.ts", "packages/contract-types", "packages/contract-types/AGENTS.md",
			[]string{"make contract-check", "cd apps/web && corepack pnpm type-check", "cd apps/admin && corepack pnpm type-check"},
		},
		{
			"packages/tokens/src/tokens.ts", "packages/tokens", "packages/tokens/AGENTS.md",
			[]string{"cd packages/tokens && corepack pnpm test"},
		},
		{
			"packages/core/src/errors.ts", "packages/core", "packages/core/AGENTS.md",
			[]string{"cd packages/core && corepack pnpm test"},
		},
		{
			"packages/api-client/src/client.ts", "packages/api-client", "packages/api-client/AGENTS.md",
			[]string{"cd packages/api-client && corepack pnpm test"},
		},
		{
			"packages/ui/src/button.tsx", "packages/ui", "packages/ui/AGENTS.md",
			[]string{"make desktop-check"},
		},
		{
			"packages/config/tsconfig.base.json", "packages/config", "packages/config/AGENTS.md",
			[]string{"make governance"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.unit, func(t *testing.T) {
			report := contextReportFor(t, " M "+tt.file)
			assert.Equal(t, []string{tt.unit}, report.ImpactedUnits)
			assert.Equal(t, []string{tt.readFirst}, report.ReadFirst)
			assert.Empty(t, report.SyncReasons)
			assert.Equal(t, append([]string{"make verify-changed"}, tt.verify...), report.VerifyCommands)
		})
	}
}

// Every unit names documents and directories that exist, and scripts its package.json defines. Apps
// are removable, and project:init keeps at most one desktop client, so an absent app is skipped; an
// app or package on disk without a unit fails.
func TestContextUnitsMatchTheRepository(t *testing.T) {
	root := filepath.Join("..", "..", "..", "..", "..")
	script := regexp.MustCompile(`cd (\S+) && (.+)`)
	pnpm := regexp.MustCompile(`corepack pnpm (\S+)`)
	makeTarget := regexp.MustCompile(`^make (?:-C (\S+) )?(\S+)`)
	removed := func(dir string) bool {
		_, statErr := os.Stat(filepath.Join(root, dir))
		return strings.HasPrefix(dir, "apps/") && os.IsNotExist(statErr)
	}

	names := make(map[string]bool)
	for _, unit := range contextUnits {
		require.False(t, names[unit.name], "duplicate unit %s", unit.name)
		names[unit.name] = true
		if removed(unit.name) {
			continue
		}
		if unit.name != "root" {
			assert.DirExists(t, filepath.Join(root, unit.name))
		}
		if unit.readFirst != "" {
			assert.FileExists(t, filepath.Join(root, unit.readFirst))
		}
		for _, command := range unit.verify {
			if target := makeTarget.FindStringSubmatch(command); target != nil {
				makefile, readErr := os.ReadFile(filepath.Join(root, target[1], "Makefile"))
				require.NoError(t, readErr, command)
				assert.Regexp(t, `(?m)^`+regexp.QuoteMeta(target[2])+`:`, string(makefile), command)
				continue
			}
			parts := script.FindStringSubmatch(command)
			require.NotNil(t, parts, command)
			if removed(parts[1]) {
				continue
			}
			raw, readErr := os.ReadFile(filepath.Join(root, parts[1], "package.json"))
			require.NoError(t, readErr, command)
			var manifest struct {
				Scripts map[string]string `json:"scripts"`
			}
			require.NoError(t, json.Unmarshal(raw, &manifest))
			for _, name := range pnpm.FindAllStringSubmatch(parts[2], -1) {
				assert.Contains(t, manifest.Scripts, name[1], command)
			}
		}
	}
	for _, parent := range []string{"apps", "packages"} {
		entries, readErr := os.ReadDir(filepath.Join(root, parent))
		require.NoError(t, readErr)
		for _, entry := range entries {
			if entry.IsDir() {
				assert.True(t, names[parent+"/"+entry.Name()], "%s/%s has no context unit", parent, entry.Name())
			}
		}
	}
	assert.True(t, names["api"], "api")
}

func TestContextSuggestsSyncForDerivedArtifactSources(t *testing.T) {
	tests := []struct {
		file   string
		reason string
	}{
		{"api/internal/modules/user/provider.go", "providers"},
		{"api/internal/wiring/wire.go", "providers"},
		{"api/internal/modules/user/routes.go", "routes"},
		{"packages/contracts/openapi.yaml", "contracts"},
		{"packages/contracts/fragments/blog_post.yaml", "contracts"},
		{"api/database/migrations/2026_11_29_000000_create_blog_posts_table.go", "migrations"},
		{"api/internal/starter/defaults.go", "starters"},
		{"api/internal/infra/config/starters.go", "starters"},
	}
	for _, tt := range tests {
		t.Run(tt.file, func(t *testing.T) {
			report := contextReportFor(t, " M "+tt.file)
			assert.Equal(t, []string{tt.reason}, report.SyncReasons)
		})
	}

	for _, file := range []string{
		"api/internal/modules/user/service.go",
		"api/internal/modules/user/provider_test.go",
		"api/internal/starter/README.md",
		"packages/contracts/WEBHOOKS.md",
		"apps/web/src/routes.go",
		"apps/desktop/src/app.tsx",
	} {
		assert.Empty(t, contextReportFor(t, " M "+file).SyncReasons, file)
	}

	all := contextReportFor(t,
		" M api/internal/starter/defaults.go",
		" M api/database/migrations/2026_11_29_000000_create_blog_posts_table.go",
		" M packages/contracts/openapi.yaml",
		" M api/internal/modules/user/routes.go",
		" M api/internal/modules/user/provider.go",
	)
	assert.Equal(t, []string{"providers", "routes", "contracts", "migrations", "starters"}, all.SyncReasons)
}

func TestContextAgentOutputStaysWithin40LinesWith100Files(t *testing.T) {
	var statusLines []string
	for i := 0; i < 100; i++ {
		statusLines = append(statusLines, fmt.Sprintf("?? api/internal/modules/user/file_%03d.go", i))
	}
	statusLines = append(statusLines,
		" M apps/web/src/features/apikey/index.ts",
		" M apps/admin/src/routes/audit.tsx",
		" M apps/desktop/src/app.tsx",
		" M apps/mobile/app/index.tsx",
		" M packages/contract-types/src/openapi.ts",
		" M packages/tokens/src/tokens.ts",
		" M packages/core/src/errors.ts",
		" M packages/api-client/src/client.ts",
		" M packages/ui/src/button.tsx",
		" M packages/config/tsconfig.base.json",
		" M api/internal/modules/user/routes.go",
		" M packages/contracts/openapi.yaml",
		" M Makefile",
		" M .agents/config.yaml",
	)

	var out bytes.Buffer
	cmd := &ContextCommand{
		writer:   &out,
		findRoot: func() (string, error) { return t.TempDir(), nil },
		git: stubContextGitRunner{
			responses: map[string]string{
				"rev-parse --abbrev-ref HEAD": "feat/large-change\n",
				"status --porcelain=v1 -uall": strings.Join(statusLines, "\n") + "\n",
			},
		},
	}

	require.NoError(t, cmd.Run([]string{"--changed", "--format=agent"}))
	rendered := strings.TrimSuffix(out.String(), "\n")
	lines := strings.Split(rendered, "\n")

	assert.LessOrEqual(t, len(lines), 40, "agent output must stay <= 40 lines, got %d:\n%s", len(lines), rendered)
	assert.Contains(t, rendered, "Files (114):")
	assert.Contains(t, rendered, "(+104 more)")
}
