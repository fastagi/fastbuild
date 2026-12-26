# AGENTS.md - FastBuild API

Rules for the Go backend under `api/`.

## Scope

The API uses Gin, Wire, GORM, and DDD-flavored starter modules. Preserve the
module identity `github.com/fastagi/fastbuild/api`.

For a routine change, inspect the owning package and tests first. Read only the
document or skill that owns the active concern; do not load this entire
architecture catalog plus every linked skill.

## Skill Routing

Root skills remain available. API-specific skills are:

| Skill | Select when |
|---|---|
| `architecture-principles` | Deciding an API seam, layer, or starter/capability boundary |
| `module-creation` | Creating a route-owning default or optional starter |
| `api-development` | Adding or changing HTTP handlers, routes, validation, pagination, or response behavior |
| `database-design` | Designing persistence, indexes, query shape, or table lifecycle |
| `logging-standards` | Changing structured events, request correlation, or redaction |
| `testing-strategy` | Choosing test boundaries, doubles, or integration coverage |
| `kest-flow` | Writing Markdown API flow scenarios |
| `deployment` | Building or verifying the API runtime image and deployment |
| `sql-migration-review` | Writing or reviewing a SQL/GORM migration |

Choose at most one primary skill when its trigger clearly matches; routine
local work may need none. Add another only when the change genuinely crosses
its owning boundary. Root `code-review` is the review workflow; API rules
below and the owning docs supply the backend-specific standard.

## Architecture

```text
cmd/                  CLI and server entry points
internal/bootstrap/   startup and lifecycle
internal/domain/      framework-free entities, errors, and seams
internal/modules/     route-owning default and optional starters
internal/capabilities technical capabilities without product ownership
internal/infra/       provider implementations
internal/starter/     starter registry and assembly
internal/wiring/      Wire provider composition
pkg/                  deliberately public libraries
routes/               global route assembly
tests/                cross-package and integration tests
```

Default route-owning starter flow:

```text
handler DTO -> service domain -> repository PO -> database
```

A starter module normally has `model.go`, `dto.go`, `repository.go`,
`service.go`, `handler.go`, `routes.go`, `provider.go`, and focused tests.
Capabilities should not gain HTTP files merely to match that template.

### Flat Module Layout

- Keep `internal/modules/` strictly flat: **one domain = one sibling package**
  at `internal/modules/<name>/`.
- Never create nested layer or sub-domain folders inside a module
  (`handler/`, `service/`, `repository/`, `dto/`, `model/`, `utils/`, etc.;
  only `testdata/` is allowed for test fixtures).
- Never pile unrelated business domains into one mega-module (such as dumping
  billing or orders into `user/` or `organization/`) and never create grab-bag
  modules (`common`, `shared`, `misc`, `utils`, `helpers`, `base`). Create a
  new sibling module with `go run ./cmd/fastbuild make:module <name>`.
- When a single module has multiple cohesive sub-concerns, split flat files by
  prefix (`<subconcern>_handler.go`, `<subconcern>_service.go`,
  `<subconcern>_repository.go`) in the same package rather than nesting folders
  or stuffing everything into one giant `service.go`.
- `tools/guards/check-api-boundaries.sh` enforces this flat layout.

### Layer Rules

- `internal/domain/` stays framework-free and standard-library-only.
- Handlers own transport concerns; services own business rules; repositories
  own persistence translation.
- Business logic uses domain values, not GORM persistence objects.
- DTO/domain/PO conversion stays explicit, normally beside DTOs or persistence.
- Prefer concrete implementations and constructors. Add interfaces only at
  real replacement or test seams.
- Keep Wire provider sets near the implementation they assemble and regenerate
  Wire output when provider graphs change; CI rejects a stale `wire_gen.go`.
- Dependencies flow through constructors and Wire providers. Do not add global
  service locators, registries, or event dispatchers; publish events through
  the injected `events.EventBus`.
- Name starters with the `config.Starter*` constants and check selection with
  `cfg.Starters.Selected(...)`; never compare starter names as literals.
- Never introduce reverse imports from domain/core layers into modules.
- Own a transaction with `database.RunInTransaction` (or `RunInSavepoint`), not a bare
  `db.Transaction` plus `ContextWithTransaction`. Start anything that leaves the transaction
  (email, outbound HTTP, cache invalidation, goroutines) with `database.AfterCommit`; events and
  queue dispatches made with the transaction context already wait for the commit. See
  [docs/DATABASE.md](docs/DATABASE.md#transactions-and-after-commit-side-effects).

### Database Dialect

- PostgreSQL is the only relational database compatibility target for runtime,
  migrations, repositories, and integration tests.
- SQLite drivers, dependencies, DSNs, dialect branches, fixtures, migrations,
  and tests must remain absent.
- Unit tests that do not need SQL semantics use an existing repository seam or
  test double. Tests that validate SQL, constraints, transactions, locking,
  migrations, or query shape use disposable PostgreSQL.
- Versioned migrations are frozen history: new migrations use SQL or a
  migration-local snapshot struct, never `AutoMigrate` on a live module PO.
  The golden schema test in `database/migrations` guards the result.

## Naming

- Packages: singular lowercase.
- Files and JSON fields: `snake_case`.
- Persistence models: `{Name}PO`.
- Requests/responses: `{Action}{Name}Request`, `{Name}Response`.
- Constructors: `New{Name}`.
- Implementations are unexported unless they are a deliberate public seam.
- Sensitive fields always use `json:"-"`.
- Code and comments are English.

## HTTP Contracts

- Use the response and handler helpers; do not hand-roll envelopes.
- Non-2xx responses expose stable dotted `error_code` values and, when
  available, `request_id`. Clients never branch on message text.
- Wrap sentinel errors with `%w` so central mapping remains reliable.
- Use `handler.BindJSON()` (or `handler.DecodeJSON()` in a result-returning
  handler) and validation tags for request bodies.
- Paginate unbounded lists. A finite code-owned catalog needs the reviewed
  `// fastbuild:bounded-list max=<n> reason=<reason>` marker.
- Resource URLs use plural nouns, not action verbs.
- Use `200` for reads/updates, `201` for creation, and `204` for successful
  bodyless deletion.
- Update the owning file under `../packages/contracts/` before changing a shared public
  shape or behavior.

## Security And Runtime

- Public authentication failures stay enumeration-safe. Unknown identities
  still perform password-hash work.
- Keep independent per-IP and per-subject auth limits; do not combine them
  into one `IP+subject` key.
- `SERVER_TRUSTED_PROXIES` defaults to trust-none; trust-all CIDRs are invalid.
- A disabled database returns `domain.ErrServiceUnavailable`; it must not
  panic or masquerade as not-found/invalid-credentials.
- Read configuration through the typed startup snapshot, not scattered
  environment reads.
- Bound server/provider timeouts, body sizes, response reads, pools, queues,
  caches, and identity cardinality.
- Production images contain no environment files and run with separate
  liveness/readiness semantics.

## Authority Map

| Concern | Read |
|---|---|
| Adding a module | [docs/ADDING_MODULE.md](docs/ADDING_MODULE.md) |
| Configuration | [docs/CONFIGURATION.md](docs/CONFIGURATION.md) |
| Database and profiling | [docs/DATABASE.md](docs/DATABASE.md) |
| Text search predicates | [docs/SEARCH.md](docs/SEARCH.md) |
| Cache capability | [docs/CACHE.md](docs/CACHE.md) |
| Mail templates and delivery | [docs/MAIL.md](docs/MAIL.md) |
| Authentication | [docs/AUTHENTICATION.md](docs/AUTHENTICATION.md) |
| Encryption key rotation | [docs/KEY_ROTATION.md](docs/KEY_ROTATION.md) |
| Observability/privacy | [docs/OBSERVABILITY.md](docs/OBSERVABILITY.md) |
| Benchmarks and k6 load baseline | [docs/PERFORMANCE.md](docs/PERFORMANCE.md) |
| Middleware | [docs/MIDDLEWARE.md](docs/MIDDLEWARE.md) |
| Realtime hints and event streams | [docs/REALTIME.md](docs/REALTIME.md) |
| Workflow lifecycle | [docs/WORKFLOW.md](docs/WORKFLOW.md) |
| Test fakes for queue, AI, storage, outbound HTTP, and time | [docs/TESTING_FAKES.md](docs/TESTING_FAKES.md) |
| Durable multi-step workflows | [docs/DURABLE_WORKFLOWS.md](docs/DURABLE_WORKFLOWS.md) |
| Deployment | [docs/DEPLOYMENT.md](docs/DEPLOYMENT.md) |
| Route discovery | [docs/ROUTE_DISCOVERY.md](docs/ROUTE_DISCOVERY.md) |
| Architecture decisions | [docs/adr/README.md](docs/adr/README.md) |
| Migrations and seeders | [database/README.md](database/README.md) |
| Capability behavior | The matching file under `docs/` and `../packages/contracts/` |

Open the matching capability document only when changing that capability.

## Verification

Start focused, then widen once:

```bash
# Focused package proof
go test ./internal/modules/<module>/...

# Static + focused tests (scope is optional)
bash ../.agents/skills/core/verification-before-completion/scripts/run-tiers.sh 1 ./internal/modules/<module>/...

# Generated dependency graph (regenerate, then prove it is committed)
make wire
make wire-check

# Architecture analyzers: organization scoping and goroutine ownership in starter modules
make archlint

# Runtime route assembly
make route-catalog-check

# Full API tests
make test

# Performance claims only
make benchmark-cache
make benchmark-database

# Wide-impact lifecycle changes
make test-race-critical
```

Run migration, benchmark, vulnerability, Compose, and container checks when
their corresponding boundary changes. Use `cd .. && make check` only for a
cross-cutting change or explicit release, not for every API commit or push.
