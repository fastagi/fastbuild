# FastBuild

[![CI](https://github.com/fastagi/fastbuild/actions/workflows/ci.yml/badge.svg)](https://github.com/fastagi/fastbuild/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/fastagi/fastbuild)](https://github.com/fastagi/fastbuild/releases)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

**Write the product. The platform is already here.**

FastBuild is an open-source full-stack scaffold: a Go API, a Next.js application, an Admin Console,
and desktop and mobile clients that share one HTTP contract. Accounts, tenants, permissions, audit
history, background work, containers, and CI work on the first day, and the repository is laid out
so that a coding agent can change it safely.

```bash
make init-project NAME="Acme" SLUG=acme MODULE=github.com/acme/platform/api   # name the project once
make dev                                                                       # PostgreSQL, API, Web, and Admin
cd api && go run ./cmd/fastbuild make:module invoices --scope=organization     # scaffold a tenant-scoped module
make sync && make verify-changed                                               # regenerate, then run only the checks the change needs
```

## Contents

- [What is in the box](#what-is-in-the-box)
- [Starters](#starters)
- [Runtime](#runtime)
- [One contract](#one-contract)
- [Built for coding agents](#built-for-coding-agents)
- [Security defaults](#security-defaults)
- [Quick Start](#quick-start)
- [Documentation](#documentation)

## What is in the box

Five apps deploy on their own and never import each other's source. Deploy any subset.

| App | Path | Stack | Role |
|---|---|---|---|
| API | `api/` | Go 1.26, Gin, Wire, GORM, PostgreSQL | Modular monolith with starters you switch on, versioned migrations, a worker, and the `fastbuild` CLI |
| Web | `apps/web/` | Next.js 16, React 19, Tailwind CSS 4, TanStack Query, next-intl | Customer-facing application with server rendering and a same-origin HttpOnly session adapter |
| Admin Console | `apps/admin/` | Vite 8, React 19, TanStack Router, i18next | Operator console that ships as static files to object storage and a CDN |
| Desktop | `apps/desktop/` | Electron, Vite 8, React 19 | Native client that keeps its tokens in the OS keychain |
| Mobile | `apps/mobile/` | Expo Router, React Native, NativeWind | iOS and Android client that keeps its tokens in `expo-secure-store` |
| Desktop (Wails) | `apps/desktop-wails/` | Go, Wails v3, React 19, SQLite | Offline desktop app that keeps its data on the user's computer; a project keeps one desktop client |

Shared code lives in `packages/`: the OpenAPI contract and its generated TypeScript types, design
tokens, error and validation helpers, an API client with rotating refresh, and web UI primitives.
A guard keeps apps from importing each other and packages from importing apps.

## Starters

A starter is a complete capability: routes, persistence, migrations, tests, and UI. `user`,
`apikey`, and `audit` are on by default. The other eight are optional, so a small application does
not carry tenancy or integration code it does not use.

| Starter | Default | What is ready to use |
|---|:---:|---|
| `user` | Yes | Registration, login, profile, password change and reset, account deletion; revocable opaque sessions with idle and absolute expiry; TOTP with one-time recovery codes; OIDC single sign-on with PKCE; rotating token pairs for native clients; sign-in abuse limits |
| `apikey` | Yes | User-owned keys shown once and stored only as hashes, exact scopes, usage tracking, revocation |
| `audit` | Yes | An audit record for every write request, structured change details, user-facing history, privacy controls, bounded retention |
| `organization` | | Tenants, membership, invitations, active-organization context, roles, ownership transfer |
| `permission` | | Organization-scoped access roles and a code-owned permission catalog; a route declares the permission it needs, and startup fails if it names a key outside the catalog |
| `operator` | | A separate sign-in for platform staff with an HttpOnly session, CSRF protection, and a second factor; user management, the global audit log, app settings, system status |
| `notification` | | In-app notifications, read state, preferences, durable email delivery with leasing and retries |
| `webhook` | | Outbound webhooks with encrypted rotating secrets, Standard Webhooks signatures, SSRF-resistant destinations, retries, replay, auto-disable |
| `asset` | | Private uploads with upload intents, short-lived transfer grants, R2 support, lifecycle cleanup |
| `setting` | | Typed app, organization, and user settings with defaults, optimistic concurrency, and ETags |
| `usage` | | Idempotent usage events, UTC counters, atomic quota decisions, overrides, retention |

Switch one on with `fastbuild starter:enable <name>`; see
[Enable Business Starters](#enable-business-starters). More capabilities install as source from the
[plugin registry](#add-capabilities-from-the-plugin-registry).

## Runtime

Background work runs on the PostgreSQL you already have. Redis is optional.

- **Durable workflows.** Multi-step workflows record each step and resume after a restart. Tasks
  have idempotency keys, delayed execution, fenced leases, retries, cancellation, and a dead-letter
  state, so two replicas never run the same task. See
  [api/docs/DURABLE_WORKFLOWS.md](api/docs/DURABLE_WORKFLOWS.md).
- **Side effects wait for the commit.** Events and jobs raised inside `database.RunInTransaction`
  run only after the outermost commit, and a rollback discards them. See
  [api/docs/DATABASE.md](api/docs/DATABASE.md).
- **One worker process.** `fastbuild work` runs the queue worker, webhook and notification
  delivery, and the scheduled maintenance commands. Each loop can still run on its own. See
  [api/docs/DEPLOYMENT.md](api/docs/DEPLOYMENT.md).
- **Startup stops on a bad assembly.** Duplicate routes, unknown middleware names, conflicting
  error mappings, and permission keys outside the catalog are listed together before the server
  listens. `fastbuild doctor` prints the same list. See
  [api/docs/CONFIGURATION.md](api/docs/CONFIGURATION.md#assembly-validation).
- **Handlers that return.** A handler may be `func(*gin.Context) (any, error)` registered with
  `handler.Wrap`; the shared envelope and error mapping are written for it.
- **Operations included.** Migrations, seeders, pruning commands, health and readiness probes,
  metrics, OpenTelemetry tracing, graceful shutdown, and non-root production images.

## One contract

Every client talks to the API through `packages/contracts/openapi.yaml` (OpenAPI 3.1).

- TypeScript types for every client are generated from it, and `make sync-check` fails when they
  are stale.
- CI compares the contract with the routes the Go API registers, so neither can drift from the
  other.
- CI compares each pull request with its target branch and rejects breaking changes.
- Responses share one envelope, stable dotted error codes such as `AUTH.INVALID_CREDENTIALS`, and a
  request ID on success and failure.

See [HTTP Contracts](#http-contracts) and
[packages/contracts/README.md](packages/contracts/README.md).

## Built for coding agents

The repository tells an agent where to look, what to generate, and which checks prove a change.

- **Task routing.** A root `AGENTS.md` and one per deployable unit name the authoritative file for
  each concern. Skills under `.agents/skills/` load only for the task that needs them.
- **Generators.** `make:module` scaffolds an API module and `make:feature --web` scaffolds a
  feature across the API and the Web application in the house style.
- **Change-scoped context.** `fastbuild context --changed --format=agent` returns what a diff
  touches, and `fastbuild mcp` gives an agent read-only tools for documents, routes, and commands.
- **One sync, narrow checks.** `make sync` regenerates every derived artifact, and
  `make verify-changed` runs only the checks the changed files need.
- **Guards.** Import direction, architecture layers, route coverage, vocabulary, and contract
  drift fail in CI.

See [Work With A Coding Agent](#work-with-a-coding-agent).

## Security defaults

- Sessions and API keys are stored only as hashes; sessions are opaque and revocable.
- Browser credentials stay in HttpOnly cookies: same-origin in the Next.js adapter, and with
  Origin and CSRF checks in the Admin Console.
- TOTP secrets are encrypted at rest, and operator sign-in requires the second factor when one is
  enabled.
- Requests are bounded: body, header, timeout, pagination, and separate sign-in abuse budgets.
- Configuration is typed and validated at startup; production requires TLS to PostgreSQL.
- Webhook destinations are checked against internal address ranges.
- Images run as non-root, with SBOM generation and dependency and container scanning in CI.

Details are in [Security And Production](#security-and-production).

## Design choices

- **PostgreSQL only.** Runtime, migrations, repositories, tests, and CI use PostgreSQL semantics.
  CI runs the compatibility suite on PostgreSQL 15 through 18. SQLite is not a substitute; only
  the offline Wails desktop app uses it, for a user's local data.
- **Replaceable providers.** Email, cache, storage, tracing, error reporting, and AI execution sit
  behind explicit seams.
- **Product-neutral.** The scaffold ships foundations and no product rules. Yours go in your
  project.
- **Upgradable.** `project:upgrade` and [UPGRADING.md](UPGRADING.md) move an initialized project
  to a newer release.

## Frontend Roles

| Need | `apps/web/` | `apps/admin/` |
|---|---:|---:|
| Server rendering and Server Components | Yes | No |
| Same-origin HttpOnly auth adapter | Included | Requires a reviewed gateway or browser adapter |
| Development mock BFF | Included | No |
| Customer account and workspace journeys | Included | No |
| Project operations and administration | Limited scaffold surfaces | Primary responsibility |
| Static OSS/CDN deployment | No | Yes |
| Frontend Node.js runtime in production | Yes | No |
| TanStack type-safe file routing | No | Yes |

`apps/web/` serves customers and `apps/admin/` serves platform operators. With the optional
`operator` starter the Admin Console has operator sign-in, user management, the global audit log,
app settings, system status, and read-mostly organization, webhook, and notification-delivery
views. Tenant self-service stays in `apps/web/`.

## Quick Start

### Requirements

- Docker with Compose v2 (only PostgreSQL runs in a container)
- Go 1.26.11 or newer
- Node.js 22.12 or newer with Corepack

Or open the repository in a dev container or GitHub Codespaces; [`.devcontainer`](.devcontainer)
installs every tool.

### Start A New Project

Copy the scaffold into your own repository, then rename it once before the first commit:

```bash
make init-project NAME="Acme Platform" SLUG=acme MODULE=github.com/acme/platform/api \
  STARTERS=organization,permission,operator DESKTOP=electron
```

`DESKTOP` selects the desktop client to keep, and the others are removed:

| Value | Client | Choose it when |
|---|---|---|
| `electron` (default) | `apps/desktop/` | Users sign in to your API |
| `wails` | `apps/desktop-wails/` | The app works offline, is written in Go, and should stay small |
| `none` | — | There is no desktop app |

`project:init` rewrites the Go module path, package and container-project names, display name,
repository URL, and the default starter selection for the API, Web, Admin, and `make dev`. It
records the scaffold version in `.fastbuild-project.json` and refuses to run twice. Then remove the
examples and starters you do not need with the
[downstream extraction guide](.agents/skills/scaffold/downstream-app-extraction/SKILL.md).

### Add Capabilities From The Plugin Registry

Plugins are reviewed capabilities installed as source: the code lands in your project and you own
it. A coding agent can find and install them with the `plugin-integration` skill.

```bash
cd api
go run ./cmd/fastbuild plugin:search knowledge
go run ./cmd/fastbuild plugin:add knowledge-base
```

`plugin:add` verifies every file against the registry checksums, adapts imports to your module,
wires the starter, merges the contract, and records the install in `fastbuild.plugins.lock`; the
plugin's `INTEGRATION.md` lists the remaining steps. `plugin:doctor`, `plugin:update`, and
`plugin:remove` manage installed plugins. See [docs/scaffold/VISION.md](docs/scaffold/VISION.md); plugin authors start
with `registry/README.md` in the FastBuild repository.

### Work With A Coding Agent

Guidance ships in the checkout, so it always matches the project's FastBuild version.
[docs/README.md](docs/README.md) is the entry point: it maps each scope to the `AGENTS.md`
authority map that names the authoritative file for a concern, and it states what a project keeps
after `project:init` and `project:upgrade`.

`fastbuild mcp` gives an agent read-only tools so it asks the project instead of guessing:

| Tools | Answer |
|---|---|
| `docs_list`, `docs_read` | Which document owns a concern, and its text. Reads documentation only and never leaves the project. |
| `route_catalog` | The routes the API registers for the selected starters (`route:list --format=json`). |
| `command_list` | Every CLI command with its usage. |
| `project_info`, `plugin_*` | Module, version, starters, and the plugin registry. |

```bash
claude mcp add fastbuild -- sh -c 'cd api && go run ./cmd/fastbuild mcp'   # Claude Code
codex mcp add fastbuild -- sh -c 'cd api && go run ./cmd/fastbuild mcp'    # Codex
```

Task workflows are skills, indexed in [.agents/skills/README.md](.agents/skills/README.md): root
skills such as `plugin-integration` and `upgrading-fastbuild` (move a project to a newer release
with `project:upgrade`, `UPGRADING.md`, and the plugin lock file), plus API, Web, and Admin skills
such as `admin-feature-development` and `admin-contract-data`.

### Start Everything

```bash
make dev
```

`make dev` starts PostgreSQL, builds the API, applies migrations and seed data, grants the seeded
admin the platform-operator role, and runs the API, the background worker (`fastbuild work`: queue,
schedules, webhook and notification deliveries), the customer Web application, and the Admin
Console with every optional starter enabled. Ctrl-C stops the processes; `make dev-down` stops the
database and `make dev-reset` also deletes its data.

| Surface | URL | Sign in |
|---|---|---|
| Web | `http://localhost:3000` | `user@example.com` / `secret` |
| Admin Console | `http://127.0.0.1:4173` | `admin@example.com` / `secret` (operator) |
| API | `http://127.0.0.1:8025` | `POST /v1/login` |

The URLs above are the defaults. When a default port is taken, `make dev` uses the next free one and
prints the URLs it chose. Ports and the starter selection are environment variables, for example
`FASTBUILD_API_PORT=18025 make dev`; a port set this way must be free. Run `tools/dev/dev.sh help`
for the full list. MFA is enabled with a local-only encryption key. Node.js 25 and later ship
without Corepack; `make dev` then uses the `pnpm` on `PATH`. The seeded accounts and
local secrets are for development only.

With the stack running, `cd apps/admin && corepack pnpm e2e` drives the Admin Console against the API in
a browser, and `cd apps/web && corepack pnpm e2e` signs in to the Web application through its API
adapter.

### Run One Surface

```bash
cd api && docker compose up --build --wait     # API image with PostgreSQL
cd apps/web && corepack pnpm install && corepack pnpm dev    # Web with the development mock BFF
cd apps/admin && corepack pnpm install && corepack pnpm dev  # Admin Console shell
```

The Web mock BFF makes the customer console explorable without the API; production requires the
same-origin API adapter. Build static Admin assets with `corepack pnpm build`, or the Admin
container with `cd apps/admin && docker buildx build --build-context packages=../../packages .`;
both hosting options are in
[apps/admin/docs/DEPLOYMENT.md](apps/admin/docs/DEPLOYMENT.md).

## Enable Business Starters

Inspect and configure optional API starters with the CLI:

```bash
cd api
go run ./cmd/fastbuild starter:list
go run ./cmd/fastbuild starter:enable permission
go run ./cmd/fastbuild starter:check
```

`starter:enable` adds required dependencies, so enabling `permission` writes
`OPTIONAL_STARTERS=organization,permission` to `.env`. Use `--dry-run` to preview a change and
`starter:list --format=json` for tooling. Deployments may still inject the additive selection
directly:

```bash
OPTIONAL_STARTERS=organization,permission,notification docker compose up --build --wait
```

Enable their matching Next.js features:

```env
NEXT_PUBLIC_OPTIONAL_FEATURES=organization,permission,notification
```

Dependencies are explicit:

- `permission`, `setting`, `usage`, and `webhook` require `organization`.
- `notification`, `asset`, and `operator` can be enabled independently. `operator` is the Admin
  Console's sign-in and administration starter; see [`packages/contracts/OPERATORS.md`](packages/contracts/OPERATORS.md).
- API servers, migrations, workers, and browser features should use a compatible starter selection.

Disabling a dependency is rejected while another selected starter needs it. Use an explicit
`starter:disable organization --cascade` when removing the dependency and all selected dependents
is intended.

The [starter readiness matrix](docs/scaffold/STARTER_BUSINESS_ROADMAP.md) describes every starter's workflow,
dependencies, security properties, and intentional limits.

## Architecture

```text
Customer Web        Admin Console       Desktop        Mobile
Next.js + server    Vite SPA +          Electron +     Expo +
adapters            browser gateway     OS keychain    secure store
        \                 |                 |             /
                  documented HTTP contracts
                             |
                    Go API and workers
                             |
                         PostgreSQL
                             |
               email, R2, Redis, AI, telemetry
```

- `api/` owns domain rules, persistence, migrations, routes, workers, and provider integrations.
- `apps/web/` owns customer-facing Next.js routes, account/workspace journeys, UI
  state, server adapters, and development mocks.
- `apps/admin/` owns project management routes, operator-facing state, validated
  HTTP clients, and static CDN output.
- `apps/desktop/` and `apps/mobile/` own the native clients and their token storage.
- `packages/contracts/` owns stable request, response, `error_code`, `request_id`, pagination, and
  compatibility semantics.
- `docs/` owns architecture, security, deployment, CI, and extension guidance.

The API uses a simple vertical flow:

```text
route -> handler -> service -> repository -> PostgreSQL
```

Handlers own transport concerns, services own business rules, repositories own persistence
translation, and shared domain code remains independent of Gin and GORM.

## API And Operator Tools

The API includes a `fastbuild` operator command:

```bash
cd api
go run ./cmd/fastbuild version
go run ./cmd/fastbuild starter:list
go run ./cmd/fastbuild starter:check
DB_ENABLED=false go run ./cmd/fastbuild route:list
DB_ENABLED=false go run ./cmd/fastbuild route:list --format=json
go run ./cmd/fastbuild migrate
go run ./cmd/fastbuild seed
go run ./cmd/fastbuild auth-session:prune --batch=500
go run ./cmd/fastbuild audit:prune --before=2026-04-01T00:00:00Z --batch=500
```

Starter-specific commands manage notification workers, asset cleanup, setting overrides, usage
retention, webhook delivery, and other operational workflows. See [api/README.md](api/README.md)
for the complete command reference.

## HTTP Contracts

Public API behavior uses a consistent envelope, stable dotted error codes such as
`COMMON.NOT_FOUND` and `AUTH.INVALID_CREDENTIALS`, and a request ID on success and failure.
Contracts under `packages/contracts/` document the shared semantics and each starter workflow.

Reviewed OpenAPI surfaces are validated and generated with:

```bash
cd packages/contracts && corepack pnpm install --frozen-lockfile
make contract-check
make contract-generate
```

Runtime route discovery is deterministic and machine-readable:

```bash
cd api
DB_ENABLED=false AI_ENABLED=false go run ./cmd/fastbuild route:list --format=json
```

This makes active routes inspectable in local development, CI, and deployment tooling without
maintaining a second handwritten route inventory.

## Security And Production

FastBuild includes practical application-security foundations:

- hash-only authentication sessions and API keys;
- same-origin HttpOnly credential custody in the Next.js adapter;
- strict input validation and bounded response parsing;
- body, header, timeout, pagination, queue, cache, and provider limits;
- production rate limits and separate authentication abuse budgets;
- explicit trusted-proxy and CORS configuration;
- TLS-required production PostgreSQL configuration;
- SSRF-resistant webhook destinations and secret-safe delivery records;
- non-root containers, health probes, graceful shutdown, SBOMs, and vulnerability gates.

Deployments still own secrets, TLS termination, ingress policy, PostgreSQL backups, provider
credentials, scaling, monitoring, and release approvals. Start with
[api/docs/DEPLOYMENT.md](api/docs/DEPLOYMENT.md),
[apps/admin/docs/DEPLOYMENT.md](apps/admin/docs/DEPLOYMENT.md),
[apps/web/docs/SECURITY.md](apps/web/docs/SECURITY.md), and
[docs/CONTAINER_SECURITY.md](docs/CONTAINER_SECURITY.md).

## Development Workflow

Regenerate derived artifacts after an edit, run the narrow checks while iterating, and run the
complete gate before a release:

```bash
make sync             # Wire graph, OpenAPI fragments, contract types, starter catalog
make verify-changed   # only the checks the changed files need
make check            # the full gate
```

`make check` validates governance, the HTTP contract, the Go API, the Web application, and the
Admin Console, including production builds and bundle budgets. `make desktop-check` and
`make mobile-check` cover the native clients. Each deployable unit also provides narrower test,
lint, type-check, benchmark, container, and security commands.

## Project Layout

```text
fastbuild/
|-- api/                 # Go API, starters, workers, migrations, and CLI
|-- apps/web/            # Customer-facing Next.js application
|-- apps/admin/          # Vite and TanStack operator console
|-- apps/desktop/        # Electron desktop client
|-- apps/desktop-wails/  # Offline Go + Wails v3 desktop app (local SQLite)
|-- apps/mobile/         # Expo mobile client
|-- packages/contracts/  # OpenAPI contract and starter contracts
|-- packages/            # Generated contract types, tokens, core, API client, UI
|-- tools/               # Guards, sync, and development scripts
|-- docs/                # Architecture, security, delivery, and extension guides
`-- Makefile             # Workspace commands
```

## Documentation

| Topic | Start here |
|---|---|
| API development and commands | [api/README.md](api/README.md) |
| Customer Web application | [apps/web/README.md](apps/web/README.md) |
| Admin Console, container, and CDN deployment | [apps/admin/README.md](apps/admin/README.md), [apps/admin/docs/DEPLOYMENT.md](apps/admin/docs/DEPLOYMENT.md) |
| Architecture and ownership | [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) |
| HTTP contracts | [packages/contracts/README.md](packages/contracts/README.md) |
| Add an API starter or module | [api/docs/ADDING_MODULE.md](api/docs/ADDING_MODULE.md) |
| Add a Next.js feature | [apps/web/docs/ADDING_FEATURE.md](apps/web/docs/ADDING_FEATURE.md) |
| Add an Admin Console feature | [apps/admin/docs/ADDING_FEATURE.md](apps/admin/docs/ADDING_FEATURE.md) |
| Long-term roadmap | [docs/scaffold/ROADMAP.md](docs/scaffold/ROADMAP.md) |
| Starter capability matrix | [docs/scaffold/STARTER_BUSINESS_ROADMAP.md](docs/scaffold/STARTER_BUSINESS_ROADMAP.md) |
| CI and releases | [docs/CI.md](docs/CI.md) and [docs/scaffold/BRANCHING_AND_RELEASES.md](docs/scaffold/BRANCHING_AND_RELEASES.md) |
| Release notes | [CHANGELOG.md](CHANGELOG.md) |
| Upgrading a downstream fork | [UPGRADING.md](UPGRADING.md) |
| Dependency and container security | [docs/DEPENDENCY_SECURITY.md](docs/DEPENDENCY_SECURITY.md) and [docs/CONTAINER_SECURITY.md](docs/CONTAINER_SECURITY.md) |
| AI-assisted development | [docs/scaffold/AGENT_SKILL_PERFORMANCE_GUIDE.md](docs/scaffold/AGENT_SKILL_PERFORMANCE_GUIDE.md) |

## Contributing

Read [CONTRIBUTING.md](CONTRIBUTING.md), keep public behavior documented under `packages/contracts/`, and run
the relevant verification tier before opening a pull request.

## Security

Report suspected vulnerabilities privately according to [SECURITY.md](SECURITY.md). Do not include
sensitive details in a public issue.

## License

FastBuild is available under the [MIT License](LICENSE).
