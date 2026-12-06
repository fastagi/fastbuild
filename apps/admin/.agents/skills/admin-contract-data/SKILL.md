---
name: admin-contract-data
description: Bind an Admin Console service to the HTTP contract: Zod schemas, assertContract, pagination, and error_code copy; use admin-feature-development for routes, guards, and page flow.
---

# Admin Contract Data

## Purpose

Make an Admin Console feature read and write API data exactly as
`packages/contracts/openapi.yaml` declares it: one service per feature, schemas the type checker
holds against the contract, and failures shown from `error_code`, never from upstream text.

## When to Use

Use this skill when adding or changing a feature service under
`apps/admin/src/features/<feature>/services/`, its Zod schemas in `types.ts`, a list or form that
depends on the response shape, or the mapping from a new backend `error_code` to Admin copy.

Skip it for route files, permission gates, confirmation dialogs, and page composition
(`admin-feature-development`), and for changing the contract itself (`contract-evolution`).

## Workflow

1. **Find the operation.** Read the owning file under `packages/contracts/` and the operation in
   `openapi.yaml`. Note its `operationId`, success status, envelope, pagination style, and the
   error codes it documents. Confirm the route exists with `route:list --format=json` or MCP
   `route_catalog`. If the operation is missing or wrong, stop and use `contract-evolution`.
2. **Schemas in `types.ts`.** Write a Zod schema for each body the feature renders or branches on,
   and export the inferred type. Validate exactly the fields the UI uses; ignore the rest rather
   than rejecting unknown fields, so a newer API does not break the console.
3. **Service.** Add methods to the feature's service object. Each uses `http` from
   `@/http/client` with a fixed root-relative path, builds query strings with `URLSearchParams`,
   passes `schema`, and forwards `signal` for reads. Use `responseMode: 'json'` only when the
   schema covers the whole body, such as a page with `meta`; the default unwraps `data`.
4. **Bind to the contract.** After the service, add one assertion per operation:
   `assertContract<Accepts<z.input<typeof schema>, ContractData<'<operationId>', 200>>>()`, with
   `ContractResponse` for whole-body schemas and `Sends<Body, ContractRequest<'<operationId>'>>`
   for request bodies, all from `@/http/contract`. When `type-check` fails here, fix whichever
   side is wrong; never delete or cast around the assertion.
5. **Pagination.** Offset lists wrap the item schema with `pageSchema` from `@/http/pagination`.
   Keyset lists (audit history) validate `meta.per_page`, `meta.has_more`, and
   `meta.next_cursor`, send `cursor`, and offer next/previous only, with no totals.
6. **Query hooks.** Export one query key per resource and include the search object in it. Reads
   pass `signal`; lists use `keepPreviousData`. Mutations invalidate the resource key in
   `onSettled` and are never retried automatically.
7. **Errors.** Add a new code to `ApiErrorCode` in `@/http/codes` (it must exist in the contract's
   `ErrorCode` enum). Write a `<feature>-errors.ts` function that takes `unknown`, returns an i18n
   key, switches on `ApiError.errorCode`, and has a default. Show `fieldErrors` from a `422`
   beside their fields and keep `requestId` in diagnostics. Add the keys to `en-US` and every
   other locale with the same structure.
8. **Test.** Cover the error mapper and any schema with branching, and the service or hook at the
   narrowest seam. Assert on i18n keys and parsed values, not on upstream messages.

## Rules

- Components and routes never call `fetch` or `http` directly, and never build endpoint paths.
- No caller-controlled path, host, or upstream URL reaches the client.
- Do not hand-write types that duplicate `@fastbuild/contract-types`; infer from Zod and assert.
- Security- or state-sensitive data (sessions, roles, status flags) is always schema-validated
  before it enters the Query cache.
- Tokens, operator records, and server-owned collections are never persisted in browser storage.

## Verification

```bash
cd apps/admin && corepack pnpm type-check          # contract assertions
cd apps/admin && corepack pnpm vitest run <test-file>
cd apps/admin && corepack pnpm lint
python3 tools/guards/check-error-contracts.py      # from the repository root, after a new code
```

## Related Skills

- `admin-feature-development` for the route, guard, audit, and confirmation around this data.
- `contract-evolution` when the operation, envelope, or error code must change.
