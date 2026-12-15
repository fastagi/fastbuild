# Documentation Index

The entry point for finding a rule, guide, or fact in a FastBuild project. It says where each kind
of guidance lives and how to ask the project for it. It does not restate the rules: each concern is
mapped to its authoritative file by the authority map of the owning `AGENTS.md`, and those maps
stay the only place the mapping is written.

Every document here is a file in the checkout, so it describes the FastBuild version this project
is on (`scaffold_version` in `.fastbuild-project.json`), not the latest release.

## Where Guidance Lives

| Scope | Authority map (concern to file) | Documents |
|---|---|---|
| Whole repository | [AGENTS.md](../AGENTS.md#authority-map) | `docs/`, [CONTEXT.md](../CONTEXT.md), [UPGRADING.md](../UPGRADING.md) |
| Go API | [api/AGENTS.md](../api/AGENTS.md#authority-map) | `api/docs/`, `api/docs/adr/` |
| Web application | [apps/web/AGENTS.md](../apps/web/AGENTS.md#authority-map) | `apps/web/docs/` |
| Admin Console | [apps/admin/AGENTS.md](../apps/admin/AGENTS.md#authority-map) | `apps/admin/docs/` |
| Electron desktop client | [apps/desktop/AGENTS.md](../apps/desktop/AGENTS.md) | The unit's `AGENTS.md` |
| Wails desktop client | [apps/desktop-wails/AGENTS.md](../apps/desktop-wails/AGENTS.md) | `apps/desktop-wails/README.md` |
| Mobile client | [apps/mobile/AGENTS.md](../apps/mobile/AGENTS.md) | The unit's `AGENTS.md` |
| Public HTTP behavior | [packages/contracts/README.md](../packages/contracts/README.md) | `packages/contracts/*.md`, `packages/contracts/openapi.yaml` |
| Task workflows (skills) | [.agents/skills/README.md](../.agents/skills/README.md) | `.agents/skills/`, `<unit>/.agents/skills/` |

Start at the map for the unit you are editing. When two files disagree, the precedence in the root
`AGENTS.md` applies: `CONTEXT.md` for vocabulary, the owning contract for public HTTP behavior, the
nearest `AGENTS.md` for local implementation.

## Ask The Project

`fastbuild mcp` serves read-only tools over the Model Context Protocol (stdio). An agent uses them
instead of guessing file names, routes, or commands:

| Tool | Answers |
|---|---|
| `docs_list` | Every authority-map row (concern, linked files, and links this project does not have) and every readable document, contract, and skill. `query` filters by words. |
| `docs_read` | A document by the path `docs_list` returned, in line windows (`start_line`, `max_lines`). |
| `route_catalog` | The routes the API registers for the project's starter selection: the `route:list --format=json` document. `optional_starters` assembles another selection. |
| `command_list` | Every CLI command with its description and usage. `group` filters by prefix, such as `make`. |
| `project_info` | Go module, FastBuild version, available starters, installed plugins. |
| `plugin_search`, `plugin_info`, `plugin_preview`, `plugin_status`, `plugin_doctor`, `plugin_slots` | The plugin registry; see the `plugin-integration` skill. |

```bash
claude mcp add fastbuild -- sh -c 'cd api && go run ./cmd/fastbuild mcp'   # Claude Code
codex mcp add fastbuild -- sh -c 'cd api && go run ./cmd/fastbuild mcp'    # Codex
```

The tools never change the project. `docs_read` reads documentation only: Markdown, YAML, and JSON
under the roots in the table above, plus any `README.md` or `AGENTS.md`. It refuses source code,
environment and hidden files, and any path that leaves the project, including through a symbolic
link. `route_catalog` lists method and path only; request, response, and error behavior is in
`packages/contracts/` ([api/docs/ROUTE_DISCOVERY.md](../api/docs/ROUTE_DISCOVERY.md)).

Without MCP, the same facts come from the files above and the CLI, run from `api/`:

```bash
go run ./cmd/fastbuild list                                                   # commands
DB_ENABLED=false AI_ENABLED=false go run ./cmd/fastbuild route:list --format=json   # routes
go run ./cmd/fastbuild context --changed --format=agent                       # what a diff touches
```

## What A Downstream Project Receives

`make init-project` (`project:init`) keeps every file of the scaffold release it was copied from,
rewritten to the project's name and Go module, except four maintainer-only directories it removes:
`registry/`, `tools/scaffold/`, `.agents/skills/scaffold/`, and `docs/scaffold/`.

| Kept, version-matched | Removed or changed |
|---|---|
| Every `AGENTS.md`, `CONTEXT.md`, `UPGRADING.md`, `CHANGELOG.md`, this index | `docs/scaffold/` (roadmaps, release process): authority-map rows that link there show as `missing` in `docs_list` |
| `docs/`, `api/docs/`, `apps/*/docs/`, `packages/contracts/` | `.agents/skills/scaffold/` (`domain-modeling`, `downstream-app-extraction`, `fastbuild-framework-review`) |
| Core, API, Web, and Admin skills; `.agents/skills/org/` and `domain/` for the project's own skills | `registry/`: plugins install from the release tag recorded in the project marker |
| `fastbuild mcp`, `agent:sync`, `context`, and the guards under `tools/guards/` | The skill index and routing checks are skipped by `make agent-check`, because they describe the scaffold's full skill set |

`project:upgrade --to=<release>` three-way merges every kept file, documents and skills included,
from the project's release to the target one. It skips the four removed directories, the project
marker (rewritten to the new version), and `fastbuild.plugins.lock`; installed plugins move with
`plugin:update`. After an upgrade the documents on disk describe the new release. Follow the
`upgrading-fastbuild` skill for the whole procedure.

A copy taken from an untagged commit records a commit hash as its version; `project:upgrade` needs a
release tag there and says so.
