# OpenAPI Contract

[`openapi.yaml`](openapi.yaml) is the OpenAPI 3.1 machine contract for every FastBuild HTTP operation,
including every optional starter. Only `GET /` (service banner) and `GET /metrics` (Prometheus text)
are intentionally undocumented. The owning Markdown contract continues to define authorization,
privacy, idempotency, retention, and other semantics that OpenAPI cannot express precisely.

## Toolchain

- Redocly CLI validates OpenAPI structure and repository rules.
- `openapi-typescript` generates deterministic TypeScript types independently into `apps/web/` and
  `apps/admin/`; neither browser shell imports source from the other.
- The route check assembles the real Go route catalog with every optional starter selected and
  infrastructure disabled. It fails when a described operation has no route and when a route has
  no described operation, so a new endpoint cannot ship without its contract.
- The same check compares each operation's `x-required-permission` with the permission key the Go
  route declares, in both directions.
- `oasdiff` compares a pull request against its target commit and rejects unreviewed breaking
  changes.

Install and run from the repository root:

```bash
cd packages/contracts
corepack pnpm install --frozen-lockfile
corepack pnpm check
corepack pnpm check:routes
corepack pnpm generate
```

`generate` writes one file, `packages/contract-types/src/openapi.ts`. Web and Admin import it as
`@fastbuild/contract-types/openapi`, a types-only workspace package. It is committed so downstream
projects and editors receive types without running a generator during installation. CI fails when
it is stale.

## Required Permission Extension

`x-required-permission` is an operation-level specification extension holding one exact permission
key, for example `x-required-permission: permission.roles.read`. It states that the Go route
declares that key with `RequirePermission` and rejects a caller without it with
`403 PERMISSION.DENIED` before the handler runs. It is a single string: no lists, wildcards, or
expressions. Omit it when the route declares no key; absence does not mean the operation is public.
Dominance, ownership, and other rules stay in the owning Markdown contract. The extension does not
change generated TypeScript types. See [`PERMISSIONS.md`](PERMISSIONS.md).

## Change Workflow

1. Update the owning Markdown contract and `openapi.yaml` together. A new route fails
   `corepack pnpm check:routes` until it is described.
2. Add only behavior that the API actually implements.
3. Run `cd packages/contracts && corepack pnpm generate`.
4. Bind browser request, response, and error types to generated schemas at the owning feature seam.
5. Keep runtime validation for untrusted JSON; generated TypeScript types are not validators.
6. Run contract, API, mock BFF, and browser tests for the changed operation.

Breaking changes require an explicit versioning and migration decision. Do not weaken the CI diff
gate to make a breaking change pass. Additive endpoints and optional response fields are normally
compatible, while removing operations, narrowing accepted input, or adding required fields may not
be.
