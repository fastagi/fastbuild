# Adding an API Module

Use this path for starter-style, route-owning backend behavior.

## Generate A Wired Starter

```bash
go run ./cmd/fastbuild make:module BlogPost
```

The generator creates `internal/modules/blog_post/` (package `blogpost`) with the domain entity,
persistence, service, handler, `auth`-protected CRUD routes, error-mapping hook, provider set, starter
manifest, and a service test; a frozen SQL migration; and it registers `config.StarterBlogPost` and the
optional starter in `internal/starter/defaults.go`. A generator test compiles this output against the
real module and runs its tests. Then:

1. Write the HTTP contract in the generated OpenAPI fragment, replace the placeholder `name` field
   with real business fields, and add record ownership: generated routes only require a signed-in
   user. Pass `--scope=user` or `--scope=organization` to generate the ownership instead; see
   [User-Scoped Product Modules](#user-scoped-product-modules) and
   [Organization-Scoped Product Modules](#organization-scoped-product-modules).
2. Run `make sync` from the repository root. It regenerates the Wire graph, merges the fragment
   into `openapi.yaml`, regenerates the contract types and the starter catalog, and regenerates
   the golden schema when `FASTBUILD_TEST_POSTGRES_DSN` points at a disposable database. Review
   the diff.
3. Enable it with `OPTIONAL_STARTERS=blogpost` and run `make verify-changed` from the repository
   root.

The steps below describe the same structure for a starter written by hand.

## Steps

1. Name the module after the domain concept, not the transport action.
2. Add or update the HTTP contract in `../../packages/contracts/` before exposing a route, even when Web does not consume it yet.
3. Create `internal/modules/<name>/`.
4. Keep the starter-style files local to the module:

```text
model.go
dto.go
repository.go
service.go
handler.go
routes.go
provider.go
service_test.go
```

5. Add a `config.Starter<Name>` constant and its entry in `StarterNames()` in `internal/infra/config/starters.go`. Use the constant everywhere the starter is named: its manifest, its handler's `Name()`, dependency lists, and selection checks (`cfg.Starters.Selected(config.Starter<Name>)`). Never compare starter names as string literals.
6. Add one `NewStarterManifest` that owns the module, dependency names, migration names, seeder names, and any optional runtime hook.
   Map the starter's domain errors in `error_mappings.go` with `(h *Handler) RegisterErrorMappings`; the registry installs them when the starter is active. Only errors shared by several starters or core code belong in `internal/bootstrap/domain_error_mappings.go`.
7. In `internal/starter/defaults.go`, add the module `ProviderSet`, one `Handlers` field, and one manifest line in `DefaultManifests` (default starter) or `OptionalManifests` (optional starter). Do not edit `routes/api.go` or add positional parameters.
8. Generate Wire with `make wire` and commit `wire_gen.go`; CI runs `make wire-check`. Routes register through the selected manifest's module.
9. Write versioned migrations as frozen SQL or migration-local snapshot structs, never `AutoMigrate` on the module's live persistence structs. Regenerate `database/migrations/testdata/schema.golden.sql` with `FASTBUILD_UPDATE_GOLDEN_SCHEMA=1` only when adding a migration, and review the diff.
10. Verify both disabled and enabled assembly, including route and migration parity.
11. Run `make test` in `api/`, or `make check` from the repo root.

## Design Rules

- Keep handler code transport-focused: bind DTOs, call service, return responses.
- Keep business rules in `service.go`.
- Keep persistence details in `repository.go`.
- Return domain values from repositories when practical; avoid leaking GORM models upward.
- Add a test at the service seam before broad handler tests.
- Use the shared doubles in `internal/infra/testing` before writing new ones: `FakeMailer` records email for
  any starter mail seam, `EventRecorder`/`TestEventBus` capture events, and `OpenPostgres` gives an isolated
  schema for SQL behavior.
- Keep optional activation additive. Never use the optional list to subtract defaults.
- Declare starter prerequisites with `WithStarterDependencies`; do not infer dependencies from
  import order or silently auto-enable them.
- Ensure account/resource lifecycle hooks activate only with their owning starter.
- Pass the same `OPTIONAL_STARTERS` value to HTTP, migration, and seeder processes.

## Handler Styles

`pkg/handler` supports two handler shapes. Both produce the same envelope, status and `error_code`
for the same outcome, and they can be mixed in one module, route by route.

| Style | Shape | Use it when |
|---|---|---|
| Writing | `func (h *Handler) Get(c *gin.Context)` with `handler.GetUserID`, `handler.ParseID`, `handler.BindJSON`, then `response.Success` / `response.HandleError` | The module already uses it (every generated starter does), or the handler streams, redirects, sets headers or cookies, or writes a cursor page. |
| Returning | `func (h *Handler) Get(c *gin.Context) (any, error)` registered with `handler.Wrap(h.Get)` | A JSON endpoint that binds input, calls one service operation and answers with the shared envelope. A forgotten `return` after an error cannot fall through to a second write. |

A returning handler uses the helpers that return errors instead of writing:

```go
func (h *Handler) UpdateRole(c *gin.Context) (any, error) {
	id, err := handler.PathID(c, "id")           // 400 COMMON.INVALID_INPUT
	if err != nil {
		return nil, err
	}
	var request UpdateAccessRoleRequest
	if err = handler.DecodeJSON(c, &request); err != nil { // 400 / 413 / 422, as BindJSON
		return nil, err
	}
	role, err := h.service.UpdateRole(c.Request.Context(), id, &request)
	return role, handler.Fail("Failed to update access role", err)
}
```

- `handler.UserID`, `handler.PathID`, `handler.DecodeJSON`, `handler.DecodeQuery` and
  `handler.DecodeURI` mirror `GetUserID`, `ParseID`, `BindJSON`, `BindQuery` and `BindURI`.
- `handler.Fail(message, err)` keeps the client-facing message and returns `nil` for a `nil` error;
  status and `error_code` still come from `RegisterErrorMappings`. An error returned without `Fail`
  is written with the HTTP status text as its message.
- `handler.Invalid(fields)` is the 422 with per-field messages for validation that tags cannot express.
- `handler.StatusError(status, message, cause)` is for a transport-level rejection that has no
  domain sentinel.
- Return a value for `200` (a paginator becomes the paginated envelope), `handler.Created(value)`
  for `201`, `handler.Accepted(value)` for `202`, and `handler.NoContent()` for `204`.
- A handler that has already written the response returns `nil, nil`.
- Declare `err` once and assign later helpers with `err =`; the `shadow` linter rejects a second
  `if err := ...` in the same function.

`internal/modules/permission` is the reference module for the returning style; its
`handler_test.go` compares every route against responses recorded from the writing style. The
generators still emit the writing style. Do not convert a module only to change its style.

## Optional Starter Verification

```bash
DB_ENABLED=false go run ./cmd/fastbuild route:list

DB_ENABLED=false OPTIONAL_STARTERS=<name> go run ./cmd/fastbuild route:list

go test ./internal/starter/... ./internal/modules/<name>/...
```

The first command must show no optional routes. The second must show exactly the selected routes,
and `ConfiguredMigrations` tests must prove the matching migration set. Unknown, duplicate, default,
non-canonical, missing-dependency, or cyclic selections must fail rather than being ignored.

## User-Scoped Product Modules

`go run ./cmd/fastbuild make:module <name> --scope=user` generates a starter whose every record
belongs to the signed-in user:

- routes use only the `auth` middleware, and no route names a user in its path;
- the handler takes the owner from `handler.GetUserID(c)`, never from the path, the query, or the
  body, and the request DTOs carry no user ID;
- the domain entity and the persistent object carry `UserID`, and every repository read, update,
  and delete names `user_id` in its predicate. Updates use `Updates` with that predicate, never
  `Save`, which writes by primary key alone;
- a record of another user is `domain.ErrNotFound` (404), so its existence is not disclosed;
- the migration adds `user_id bigint NOT NULL`, a foreign key to `users (id)`, and an index on
  `(user_id, id)`;
- `service_test.go` proves with an in-memory repository that another user cannot read, change, or
  delete, and `repository_postgres_test.go` proves the same in SQL when
  `FASTBUILD_TEST_POSTGRES_DSN` points at a disposable database.

The OpenAPI fragment is the unscoped one with the ownership stated: no extra header or parameter.
The starter depends only on the `user` and `audit` starters. Keep the rule when you add queries:
start each one from the `user_id` predicate. No analyzer checks it yet; `make archlint` covers
`organization_id` only.

Use `--scope=organization` instead when members of an organization share the records.

## Organization-Scoped Product Modules

`go run ./cmd/fastbuild make:module <name> --scope=organization` generates everything this section
describes: scoped routes, a repository whose every query names `organization_id`, the foreign key,
the `Organization-Id` contract parameter, and tests that refuse another organization. `make archlint`
then fails any query on an organization-owned model that drops the predicate.

When a downstream module stores organization-owned resources, make the dependency explicit: enable
the optional `organization` starter for the API, migrations, and seeders, then apply its named
middleware after authentication.

```go
r.Group("", func(scoped *router.Router) {
	scoped.WithMiddleware("auth", "organization_context")
	scoped.GET("/projects", h.List)
	scoped.POST("/projects", h.Create)
})
```

Read `domain.OrganizationContextFromContext(c.Request.Context())` in the handler or service and use
its verified `OrganizationID`, `MembershipID`, `UserID`, and `Role`. Never authorize from the raw
`Organization-Id` header or a body/query organization ID. If a route also has an organization path
parameter, reject any mismatch instead of allowing two competing scopes. Context-protected
mutations automatically make the verified organization identifiers available to the audit change
collector. Named middleware must be registered before route assembly; an unknown name stops startup
instead of silently leaving a route unprotected. Startup reports it together with every other
assembly problem (duplicate routes or route names, undeclared error codes, unknown permission keys,
unowned migrations); see [Assembly Validation](CONFIGURATION.md#assembly-validation) and run
`go run ./cmd/fastbuild doctor` after adding a module.

Test at least missing selection, malformed selection, non-member non-disclosure, current role, and
membership removal. The public behavior is defined in
[`../../packages/contracts/ORGANIZATIONS.md`](../../packages/contracts/ORGANIZATIONS.md).

## When Not To Add a Module

Use `internal/capabilities/` for technical adapters that do not own application routes, such as ID generation, crypto, AI clients, queues, or storage.
