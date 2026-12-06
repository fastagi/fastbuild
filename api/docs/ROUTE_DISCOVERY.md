# Registered Route Discovery

This document defines how humans, automation, and AI agents discover the HTTP routes assembled by
one FastBuild API configuration. It separates active topology from HTTP semantics so a list of paths is
not mistaken for a complete API contract.

## Authority

| Surface | Authority |
|---|---|
| [`../../packages/contracts/`](../../packages/contracts/) | Canonical request, response, status, `error_code`, `request_id`, pagination, authentication, and compatibility behavior. |
| `bootstrap.AssembleHTTPRoutes` | One runtime registration seam shared by the HTTP server, `doctor`, and route discovery. It owns core operational routes plus active starter routes and returns every assembly problem. |
| `fastbuild route:list` | Human-readable inventory for the currently resolved configuration. |
| `fastbuild route:list --format=json` | Deterministic machine-readable inventory described by [`route-catalog.schema.json`](route-catalog.schema.json). |

The registered route catalog is not an OpenAPI Description. It deliberately contains no inferred
request bodies, response schemas, status codes, authentication rules, or middleware claims. The one
authorization fact it carries is `required_permission`: the exact key a route declared with
`RequirePermission`, read from the router rather than inferred. A route without the field declared
no key; it may still be authenticated, role-checked, or checked inside its service. Those semantics remain in the owning Markdown and OpenAPI contracts plus
implementation tests. FastBuild does not expose a runtime `/swagger` or `/openapi.json` endpoint.

## Commands

From `api/`:

```bash
DB_ENABLED=false AI_ENABLED=false go run ./cmd/fastbuild route:list
DB_ENABLED=false AI_ENABLED=false go run ./cmd/fastbuild route:list --format=json | jq
DB_ENABLED=false AI_ENABLED=false OPTIONAL_STARTERS=organization go run ./cmd/fastbuild route:list --format=json | jq
make route-catalog-check
```

The JSON document is written alone to stdout. Startup diagnostics use stderr, and the CLI suppresses
its interactive completion line in JSON mode, so the command can be piped directly into `jq`, a
JSON Schema validator, an inventory diff, or an agent tool.

`route:list` runs the same [assembly validation](CONFIGURATION.md#assembly-validation) as `serve`
and fails with the complete problem list instead of printing a catalog for a defective assembly.

Configuration remains authoritative. Development enables metrics by default, while production does
not unless `METRICS_ENABLED=true`; `/metrics` therefore appears only in catalogs whose resolved
configuration registers it. `active_starters` contains the exact registry assembly order, including
default starters and selected optional starters.

## JSON Contract

```json
{
  "kind": "fastbuild.route_catalog",
  "schema_version": 2,
  "active_starters": ["audit", "apikey", "user", "organization", "permission"],
  "routes": [
    { "method": "GET", "path": "/" },
    { "method": "GET", "path": "/health/ready" },
    { "method": "GET", "path": "/v1/access-roles", "required_permission": "permission.roles.read" },
    { "method": "POST", "path": "/v1/login" }
  ]
}
```

The top-level and route objects are closed. Starter names are canonical lowercase identifiers;
method/path pairs are unique; paths are absolute; and routes are sorted by path then method. The
document omits timestamps, handlers, hostnames, and process IDs so identical assembly produces
stable JSON. `required_permission` is optional, is omitted rather than empty, and is always a
canonical permission key. Version 2 added it. A structural change increments `schema_version` and updates the JSON Schema, validator,
tests, docs, and consumers together.

[`../scripts/validate-route-catalog.py`](../scripts/validate-route-catalog.py) provides a dependency-
free strict validator. [`../scripts/verify-route-catalog.sh`](../scripts/verify-route-catalog.sh)
builds the real CLI, runs it from a clean temporary directory so local `.env` files cannot affect
the result, and requires the default starters plus core health, metrics, login, and profile routes.
It then assembles the `organization` and `permission` starters and requires the key each permission
route declares.
CI executes that verifier after the API test tier.

## Change Workflow

1. Update the owning file under [`../../packages/contracts/`](../../packages/contracts/) before changing public HTTP behavior.
2. Register the route through core bootstrap or the owning starter manifest, never a parallel documentation registry.
3. Run the relevant handler/contract tests and `make route-catalog-check`.
4. Compare default and affected optional-starter catalogs when activation changes.
5. Update the JSON schema only when the machine output shape changes, not when routes are merely added.

Do not regenerate route truth by parsing Go source with regular expressions. Conditional starter
selection, shared groups, core health routes, metrics policy, and fluent wrappers make source guesses
incomplete. The previous `cmd/tools/routes` and `cmd/tools/apidoc` programs used deleted paths,
omitted runtime-only routes, and have been removed.

## OpenAPI Boundary

[`../../packages/contracts/openapi.yaml`](../../packages/contracts/openapi.yaml) is the OpenAPI 3.1 machine contract
for reviewed operations. Its coverage is intentionally incremental and explicit: included paths own
schemas and generated types, while omitted paths remain governed by their Markdown contracts. The
contract route check normalizes path parameters and requires every included operation to exist in
this runtime catalog. It also requires each operation's `x-required-permission` to equal the
route's `required_permission`.

The two machine surfaces remain distinct. OpenAPI owns reviewed HTTP shapes and compatibility;
`route:list` owns the exact topology assembled by one configuration, including operational and
optional routes that may not yet have an OpenAPI schema. Neither surface may infer the other's
missing information. See [`../../packages/contracts/OPENAPI.md`](../../packages/contracts/OPENAPI.md) for generation
and breaking-change policy.

## Measured Baseline

Before this boundary, the canonical `route:list` showed 15 application routes and omitted four core
development routes: `/health`, `/health/live`, `/health/ready`, and `/metrics`. The separate legacy
route tool printed a missing-file error but exited successfully, while the documentation generator
failed against the same deleted `routes/v1/register.go` path. Together those tools carried 1,509
lines of inactive parser/generator code.

The shared runtime assembly now reports 19 routes in the default development configuration, 18 in
the production-safe metrics-off configuration, and 32 with the `organization` optional starter in
development. These counts describe the measured configurations, not permanent route budgets.
