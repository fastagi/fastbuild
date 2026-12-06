# FastBuild

**The enterprise application framework for the AI era.** Build complete business applications as
fast as FastAPI builds APIs: a Go API, a Next.js application, and an Admin Console, with
authentication, permissions, audit, deployment, and CI already working.

FastBuild is an open-source full-stack starter kit for building secure web applications with Go and
React. It combines a modular PostgreSQL API, production-ready business starters,
a customer-facing Next.js application, and a lightweight Admin Console in one
coherent architecture.

Start with authentication, API keys, audit history, typed configuration, migrations, testing,
containers, and CI already working. Enable organizations, permissions, notifications, private
assets, settings, usage limits, and webhooks when the product needs them.

## What You Can Build

FastBuild works well for SaaS products, internal platforms, developer tools, AI applications, operations
consoles, and API-first services. The included foundations remove common setup work without forcing
product-specific business rules.

| Capability | What is ready to use |
|---|---|
| Accounts and sessions | Registration, login, profile, password change and reset, account deletion, revocable opaque sessions, idle and absolute expiry, and abuse controls |
| API access | User-owned API keys, one-time plaintext display, hash-only storage, exact scopes, listing, usage tracking, and revocation |
| Audit history | Write-request auditing, user-facing history, structured change metadata, privacy controls, and bounded retention |
| Organizations | Tenant creation, membership, invitations, active organization context, roles, member management, ownership transfer, and account-integrity guards |
| Permissions | Organization-scoped access roles, code-owned permission catalogs, exact grants, default-deny checks, and transactional assignment |
| Notifications | In-app notifications, read state, user preferences, durable email delivery, idempotent publication, leasing, and retries |
| Private assets | Upload intents, metadata, bounded validation, short-lived transfer grants, R2 support, lifecycle cleanup, and private downloads |
| Settings | Typed app, organization, and user settings with defaults, optimistic concurrency, ETags, and operator commands |
| Usage and quotas | Trusted idempotent events, UTC counters, atomic quota decisions, overrides, retention, and private usage summaries |
| Outbound webhooks | Encrypted rotating secrets, Standard Webhooks signatures, SSRF-resistant destinations, durable delivery, retries, replay, and auto-disable |

The `user`, `apikey`, and `audit` starters are enabled by default. Other business starters are
optional, so a small application does not inherit tenancy, RBAC, storage, or integration complexity
until it needs those capabilities.

## Why FastBuild Is Convenient

- **One architecture from API to UI.** Contracts, error codes, request IDs, pagination, feature
  names, and ownership boundaries stay consistent across deployable units.
- **Schema-backed HTTP contracts.** OpenAPI 3.1 generates independent TypeScript types for both
  browser shells, verifies Go route coverage, and blocks accidental breaking changes in CI.
- **PostgreSQL everywhere.** Runtime, migrations, repositories, integration tests, and CI use
  PostgreSQL semantics. SQLite is not used as a compatibility substitute.
- **Durable tasks without extra infrastructure.** PostgreSQL-backed jobs include idempotency,
  delayed execution, fenced leases, retries, cancellation, dead-letter state, trace propagation,
  queue lag metrics, and multi-replica worker safety without requiring Redis.
- **Separate customer and management applications.** Use Next.js for customer
  journeys, SSR, and secure server adapters; deploy the Vite Admin Console
  through OSS/S3-compatible storage and a CDN. Projects may run either or both.
- **A working console.** Authentication, account settings, API keys, audit history, and optional
  starter workflows already have feature-first UI foundations.
- **Secure defaults.** Typed startup validation, HttpOnly session custody, stable public errors,
  bounded requests, rate limits, trusted-proxy policy, private assets, and secret-safe telemetry are
  built into the foundation.
- **Replaceable providers.** Email, cache, storage, tracing, error reporting, workflows, and AI
  execution are explicit infrastructure seams rather than business-layer dependencies.
- **Operational tooling included.** Migrations, seeders, workers, pruning commands, route discovery,
  health checks, readiness, metrics, graceful shutdown, and production containers are available
  from the start.
- **Fast collaboration.** Local architecture instructions, focused verification commands, and
  maintained agent context help human and AI contributors make changes with the same vocabulary.

## Technology

| Deployable unit | Stack |
|---|---|
| `api/` | Go 1.25, Gin, Wire, GORM, PostgreSQL, typed configuration, versioned migrations, structured logging, OpenTelemetry, and operator CLI |
| `apps/web/` | Customer-facing Next.js 16 application with React 19, TypeScript, Tailwind CSS 4, shadcn/ui, TanStack Query, Zustand, next-intl, and a secure same-origin API adapter |
| `apps/admin/` | Project management console built with Vite 8, React 19, TanStack Router, TanStack Query, Zustand, Zod, Tailwind CSS 4, shadcn/ui, and i18next |
| Delivery | Docker Compose, non-root production images, GitHub Actions, SBOM generation, dependency scanning, container scanning, and bundle budgets |

Each deployable unit is independent. Browser applications communicate with the API through
documented HTTP contracts and never import backend source code.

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

The applications are independent and can run together. `apps/web/` serves customers;
`apps/admin/` serves platform operators. With the optional `operator` starter it has
operator sign-in, user management, the global audit log, app settings, system
status, and read-mostly organization, webhook, and notification-delivery views.
Tenant self-service stays in `apps/web/`.

## Quick Start

### Requirements

- Docker with Compose v2 (only PostgreSQL runs in a container)
- Go 1.26.10 or newer
- Node.js 22.12 or newer with Corepack

Or open the repository in a dev container or GitHub Codespaces; [`.devcontainer`](.devcontainer)
installs every tool.

### Start A New Project

Copy the scaffold into your own repository, then rename it once before the first commit:

```bash
make init-project NAME="Acme Platform" SLUG=acme MODULE=github.com/acme/platform/api \
  STARTERS=organization,permission,operator
```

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
admin the platform-operator role, and runs the API, the customer Web application, and the Admin
Console with every optional starter enabled. Ctrl-C stops the processes; `make dev-down` stops the
database and `make dev-reset` also deletes its data.

| Surface | URL | Sign in |
|---|---|---|
| Web | `http://localhost:3000` | `user@example.com` / `secret` |
| Admin Console | `http://127.0.0.1:4173` | `admin@example.com` / `secret` (operator) |
| API | `http://127.0.0.1:8025` | `POST /v1/login` |

Ports and the starter selection are environment variables, for example
`FASTBUILD_API_PORT=18025 make dev`; run `tools/dev/dev.sh help` for the full list. The seeded accounts and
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
Customer Web                    Admin Console
Next.js + server adapters        Vite SPA + browser gateway
         \                       /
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

Run focused checks while editing and the complete gate before a release:

```bash
make agent-check
make check
```

`make check` validates governance, the Go API, both browser shells, production builds, HTTP
boundaries, and bundle budgets. Each deployable unit also provides narrower test, lint, type-check,
benchmark, container, and security commands.

## Project Layout

```text
fastbuild/
|-- api/          # Go API, starters, workers, migrations, and CLI
|-- apps/web/          # Customer-facing Next.js application
|-- apps/admin/        # Vite and TanStack project management console
|-- packages/contracts/    # Shared HTTP and starter contracts
|-- docs/         # Architecture, security, delivery, and extension guides
`-- Makefile      # Workspace verification commands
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
