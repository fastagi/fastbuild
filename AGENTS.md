# AGENTS.md - FastBuild

Instructions for coding agents working in this monorepo.

## Repository Shape

FastBuild is an AI-era scaffold, not a product application:

- `api/`: Go backend (`github.com/fastagi/fastbuild/api`) using Gin, Wire, GORM, and
  DDD-flavored starter modules.
- `apps/web/`: customer-facing Next.js 16 application with React 19, TypeScript,
  Tailwind 4, shadcn, SSR, and server-owned browser adapters.
- `apps/admin/`: project management console built with Vite 8, React 19, TanStack
  Router, TanStack Query, TypeScript, Tailwind 4, and shadcn/ui. It ships as
  static OSS/CDN assets.
- `apps/desktop/`: Electron + Vite 8 + React 19 desktop client reusing
  `@fastbuild/ui`, `@fastbuild/tokens`, `@fastbuild/core`, and
  `@fastbuild/api-client` with OS keychain native auth.
- `apps/desktop-wails/`: Go + Wails v3 + React 19 desktop app that works offline. It reuses
  `@fastbuild/ui`, `@fastbuild/tokens`, and `@fastbuild/core`, keeps its data in local SQLite and
  secrets in the OS credential store, and has its own Go module. A project keeps one desktop
  client; `make init-project DESKTOP=` selects it.
- `apps/mobile/`: Expo Router + React Native + NativeWind mobile client reusing
  `@fastbuild/tokens`, `@fastbuild/core`, and `@fastbuild/api-client` with
  `expo-secure-store` native auth.
- `packages/`: shared workspace packages — `contracts/` (OpenAPI + fragments),
  `contract-types/` (TypeScript types generated from the contract),
  `config/` (tsconfig/prettier), `tokens/` (Soft Neutral token contract: neutral surfaces, Rhine blue brand, tone pairs; CSS +
  RN theme + Modular Stack F brand mark), `core/` (errors, validation, i18n),
  `api-client/` (cookie + native rotating refresh client), and `ui/` (shared
  React 19 + Tailwind 4 web primitives).

Apps under `apps/` are independently deployable and never import each other's
source; they integrate over HTTP contracts. Shared code lives under `packages/`
and follows the package rules below (`tools/guards/check-import-direction.py`).
Downstream applications may deploy any subset of `apps/`.

## Fast Task Routing

Start with the smallest context that can answer the task:

1. Inspect the current diff/status and the nearest implementation and tests.
2. Read the nearest `api/AGENTS.md`, `apps/web/AGENTS.md`, or
   `apps/admin/AGENTS.md` only when editing that deployable unit.
3. Open `CONTEXT.md` for global vocabulary or ownership decisions, not for
   routine local edits.
4. Open the owning contract or architecture document only when that boundary
   is active.
5. For a new material business capability or cross-boundary workflow, complete
   [docs/BUSINESS_IMPLEMENTATION_PLAN_STANDARD.md](docs/BUSINESS_IMPLEMENTATION_PLAN_STANDARD.md)
   before implementation. Small local changes may use its reduced-plan rule, and one
   generated CRUD resource may use [docs/CRUD_PLAN_CHECKLIST.md](docs/CRUD_PLAN_CHECKLIST.md).
6. Load at most one primary skill when its trigger clearly matches. Routine
   local work already covered by the nearest `AGENTS.md` and code may load none.
   A skill's `Pair With` section is navigation, not automatic chaining.

Do not preload document catalogs, all ADRs, both half guides, or all skills.
Expand context only when the current evidence leaves a real decision open.

### Skill Selection

Root skills are layered under `.agents/skills/`: `core/` (runtime workflows),
`scaffold/` (maintainer-only, stripped by `project:init`), plus `org/` and
`domain/` templates for downstream projects. API, Web, and Admin add local
skills under `<unit>/.agents/skills/`.
Codex loads skill metadata at discovery time and reads a full `SKILL.md` only
after selecting it.

- Use `fastbuild-framework-review` only for an explicit framework-wide audit.
- Use `code-review` for an explicit diff/PR review, not as an automatic
  post-edit ritual.
- Use `security-and-tenant-review` for explicit multi-tenant isolation, RBAC,
  audit, and sensitive telemetry audits.
- Use `plugin-integration` when a requested capability may already exist in the
  plugin registry (`fastbuild plugin:search`); install it instead of rebuilding it.
- Use `upgrading-fastbuild` to move an initialized project to a newer FastBuild
  release (`project:upgrade`, `UPGRADING.md`, the plugin lock file).
- Use `business-implementation-planning` before building a new material
  business capability or cross-module workflow that lacks a complete plan.
- Use `domain-modeling` only for global vocabulary or ownership boundaries,
  not ordinary symbol naming.
- Use `grill-before-build` only when a high-impact decision remains unresolved
  after local discovery.
- Use `verification-before-completion` only when the appropriate proof is
  genuinely unclear; routine tasks use the verification matrix below.

The complete skill index and helper catalog are in
[.agents/skills/README.md](.agents/skills/README.md).

## Authority Map

| Concern | Authority |
|---|---|
| Documentation entry point and agent tools | [docs/README.md](docs/README.md) |
| Global vocabulary and surface ownership | [CONTEXT.md](CONTEXT.md) |
| Stable architecture and vertical flow | [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) |
| Business implementation readiness | [docs/BUSINESS_IMPLEMENTATION_PLAN_STANDARD.md](docs/BUSINESS_IMPLEMENTATION_PLAN_STANDARD.md) |
| Upgrading a project to a newer release | [UPGRADING.md](UPGRADING.md), [docs/README.md](docs/README.md#what-a-downstream-project-receives) |
| Branch and release behavior | [docs/scaffold/BRANCHING_AND_RELEASES.md](docs/scaffold/BRANCHING_AND_RELEASES.md) |
| CI and supply-chain policy | [docs/CI.md](docs/CI.md), [docs/DEPENDENCY_SECURITY.md](docs/DEPENDENCY_SECURITY.md), [docs/CONTAINER_SECURITY.md](docs/CONTAINER_SECURITY.md) |
| Shared HTTP envelope and compatibility | [packages/contracts/README.md](packages/contracts/README.md) |
| Capability-specific HTTP behavior | The owning file under `packages/contracts/` |
| API implementation rules | [api/AGENTS.md](api/AGENTS.md) |
| Web implementation rules | [apps/web/AGENTS.md](apps/web/AGENTS.md) |
| Admin Console implementation rules | [apps/admin/AGENTS.md](apps/admin/AGENTS.md) |
| Long-running priorities | [docs/scaffold/ROADMAP.md](docs/scaffold/ROADMAP.md), [docs/scaffold/FRAMEWORK_QUALITY_ROADMAP.md](docs/scaffold/FRAMEWORK_QUALITY_ROADMAP.md), [docs/scaffold/STARTER_BUSINESS_ROADMAP.md](docs/scaffold/STARTER_BUSINESS_ROADMAP.md) |

`CONTEXT.md` wins when terminology conflicts. The owning contract wins for
public HTTP behavior. The nearest `AGENTS.md` wins for local implementation.

## Repository Rules

1. Apps never import each other's source. Every client talks to API behavior
   over HTTP as described in `packages/contracts/`.
2. Apps may depend on `packages/*`; packages never depend on apps, and package
   dependencies never form a cycle. A shared package imports no DOM, Next.js,
   or other platform API unless its name states its platform.
3. The Go API consumes only `packages/contracts/`; it never imports a
   TypeScript package.
4. Every app stays removable: deleting one app, plus packages only it uses,
   leaves the other apps and `make check` green.
5. Keep API imports under `github.com/fastagi/fastbuild/api/...`; Web uses `@/...`.
6. Use `FastBuild` for the user-facing brand and `fastbuild` for identifiers.
7. Never reintroduce the retired `LlamaFront`, `Hypership`, or `ZGO` brands.
8. Keep starter behavior product-neutral. Downstream product behavior belongs
   outside this scaffold.
9. Preserve the subtree-derived Git history; do not rewrite it.
10. Do not revert unrelated worktree changes.
11. PostgreSQL is the only relational database compatibility target. SQLite
   runtime code, drivers, dependencies, fixtures, migrations, and tests must
   remain absent. Unit tests use existing seams and test doubles; SQL behavior
   is verified against disposable PostgreSQL. The one exception is
   `apps/desktop-wails/`, whose local data on a user's computer lives in SQLite;
   it is never a stand-in for API data or API tests.

## Verification Budget

After editing providers, routes, contracts, migrations, or starters, run `make sync` once; it
regenerates every derived artifact. Then `make verify-changed` selects and runs the narrowest
checks for the changed files (`ARGS=--list` prints them, `ARGS=--json` reports them). The list
below is what it selects, for when a single check is enough:

- Agent guidance or skill-only change: `make agent-check-changed` while
  iterating, then `make agent-check` once before merge
- API package change: targeted `go test`, then the relevant API tier
- Web feature change: targeted Vitest, type check, or lint for that surface
- Admin Console change: targeted Vitest, type check, lint, or static production build
- Contract change: owning contract guard plus tests on each changed side
- Release or genuinely cross-cutting change: `make check`

`make check` already includes `make governance`; never run both back-to-back.
Run the full gate once after focused checks pass, immediately before an
explicit release. An ordinary commit or push is not a release boundary. Do not
rerun an unchanged successful gate in the same turn.

## Common Commands

```bash
# Generators
cd api && go run ./cmd/fastbuild make:module <name> --scope=organization
cd api && go run ./cmd/fastbuild make:feature <name> --web

# Inner loop
make sync
make sync-check
make verify-changed

# Agent guidance & context
make agent-check-changed
make agent-check
make governance
cd api && go run ./cmd/fastbuild agent:sync
cd api && go run ./cmd/fastbuild context --changed --format=agent

# API
cd api && make wire
cd api && go test ./internal/modules/<module>/...
cd api && bash ../.agents/skills/core/verification-before-completion/scripts/run-tiers.sh 1 ./internal/modules/<module>/...
cd api && make route-catalog-check

# Web
cd apps/web && corepack pnpm type-check
cd apps/web && corepack pnpm lint
cd apps/web && corepack pnpm vitest run <test-file>
cd apps/web && corepack pnpm build

# Admin Console
cd apps/admin && corepack pnpm type-check
cd apps/admin && corepack pnpm lint
cd apps/admin && corepack pnpm vitest run <test-file>
cd apps/admin && corepack pnpm build

# Release gate
make check
```

Use the relevant half's docs for benchmarks, containers, migrations, security,
and operational checks rather than running every optional command by default.
