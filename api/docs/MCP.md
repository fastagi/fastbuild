# MCP Server

`fastbuild mcp` serves project tools to coding agents over the Model Context Protocol on stdin and
stdout. An agent can run the whole inner loop through it: orient, generate, regenerate derived
artifacts, and verify. The server is `internal/infra/mcp`; the tools are registered in
`internal/infra/console/commands/mcp.go` (plugins) and `mcp_loop.go` (inner loop).

```bash
claude mcp add fastbuild -- sh -c 'cd api && go run ./cmd/fastbuild mcp'   # Claude Code
codex mcp add fastbuild -- sh -c 'cd api && go run ./cmd/fastbuild mcp'    # Codex
```

## Tools

Every tool calls the command or root script a builder would run; none reimplements it. A tool that
writes to the project carries `readOnlyHint: false`, so a client can ask the builder first.

| Tool | Writes | Runs | Returns |
|---|---|---|---|
| `project_info` | no | in process | Go module, FastBuild version, starters, installed plugins |
| `plugin_search`, `plugin_info`, `plugin_preview`, `plugin_status`, `plugin_doctor`, `plugin_slots` | no | in process | See [`registry/README.md`](../../registry/README.md) |
| `context` | no | `context --changed --format=json`, in process | Changed files, impacted units, documents to read first, active contracts, verification commands |
| `route_list` | no | `go run ./cmd/fastbuild route:list --format=json` | The route catalog of [ROUTE_DISCOVERY.md](ROUTE_DISCOVERY.md) |
| `sync_check` | no | `tools/dev/sync.sh --check` | `mode`, `passed`, and each step's `name`, `status` (`ok`, `failed`, `skipped`), and failure `output` |
| `sync` | **yes** | `tools/dev/sync.sh` | The same shape as `sync_check` |
| `verify_changed` | no | `tools/dev/verify_changed.py --json` | The script's summary: `base`, `changed_files`, `passed`, and each check's command, status, and output tail |
| `make_module` | **yes** | `make:module`, in process | `created` and `updated` files relative to the project root, `warnings`, and `next` steps |
| `make_feature` | **yes** | `make:feature`, in process | `created` and `updated` files relative to the project root, and `next` steps |

`verify_changed` runs the project's own checks, which may write caches and build output but never
source files.

### Arguments

Unknown arguments are rejected.

| Tool | Argument | Rule |
|---|---|---|
| `sync_check`, `sync`, `verify_changed` | `timeout_seconds` (optional) | Integer from 1 to 3600 |
| `verify_changed` | `list_only` (optional) | Boolean; selects the checks without running them (`--list`) |
| `make_module` | `name` | One identifier that passes the generator's own name rule, such as `invoice` or `BlogPost` |
| `make_module` | `scope` (optional) | `organization` only |
| `make_feature` | `name` | One lowercase word that is not reserved, such as `invoice` |
| `make_feature` | `client` | `web` only |

Arguments never reach a shell: each process runs a fixed argument vector, and a generator name is
validated before the generator is called.

## The Loop

1. `context` shows what the working tree touches and what to read.
2. `make_module` with `scope: organization`, then `sync`, then `make_feature` with `client: web`
   generate an organization-scoped resource end to end.
3. `sync` again after editing providers, routes, contracts, or migrations; `sync_check` confirms
   nothing is stale without writing.
4. `route_list` confirms the new routes are registered.
5. `verify_changed` runs the narrowest checks; `list_only` previews them.

## Limits And Errors

A run is stopped, with every process it started, when it exceeds its limit. Each output stream is
capped at 1 MiB.

| Tool | Default limit |
|---|---|
| `context` | 1 minute |
| `route_list` | 5 minutes |
| `sync_check` | 10 minutes |
| `sync` | 15 minutes |
| `verify_changed` | 30 minutes, or 2 minutes with `list_only` |

Failures of the inner-loop tools are error results (`isError: true`) whose text and
`structuredContent` are `{"error": {"code", "message", "details"}}`:

| Code | Meaning |
|---|---|
| `invalid_arguments` | An argument is missing, unknown, or outside its rule. Nothing ran. |
| `not_available` | The project has no `tools/dev/` script for this tool (a stripped downstream tree), or a required program such as `bash`, `python3`, or `go` is not installed. |
| `timeout` | The run exceeded its limit and was stopped. `details.output_tail` holds its last output. |
| `output_too_large` | A JSON result exceeded the output cap. |
| `failed` | The command could not produce a result. `details` holds the exit code and output tail, or the files a generator wrote before it failed. |

A stale artifact in `sync_check`, a failed `sync` step, and a failed check in `verify_changed` are
ordinary results with `passed: false`, not errors: the agent reads the step or check output and
continues.

## Notes

- `route_list` compiles the current source instead of asking the running server, because a server
  started before `make_module` does not contain the new starter. It sets `DB_ENABLED=false`; listing
  routes needs no database.
- `sync` regenerates the golden schema only when `FASTBUILD_TEST_POSTGRES_DSN` is set in the
  server's environment; otherwise that step is reported as `skipped`.
- The server answers one request at a time, so a long `verify_changed` delays the next call. Clients
  with a shorter tool timeout should pass `timeout_seconds` or use `list_only` and run the listed
  commands themselves.
- Tool names and result fields follow the compatibility rule in
  [`docs/scaffold/VERSIONING.md`](../../docs/scaffold/VERSIONING.md).
