# Mock BFF Replacement Guide

The Web mock BFF is the development-only behavior behind Next.js route handlers under
`src/app/api/**`. It lets the web shell run before a real backend is available. Auth, default API
key, optional organization, permission, notification, asset, setting, usage, and webhook Route Handlers are
hybrid entry points: they select either this mock
behavior or the shipped production API adapter. A route location under `/api` does not by itself
make behavior mock or production.

Use this guide when turning FastBuild into a downstream app.

## Runtime Modes

| Mode                              | Browser target                                      | Server switches                                  | Use                                                                                                            |
| --------------------------------- | --------------------------------------------------- | ------------------------------------------------ | -------------------------------------------------------------------------------------------------------------- |
| Local scaffold development        | `/api`                                              | adapter off; mock unset/false                    | Uses mock route behavior.                                                                                      |
| Demo deployment without a backend | `/api`                                              | `MOCK_BFF_ENABLED=true`                          | Demo-only. Also set a strong `SESSION_SECRET`.                                                                 |
| Production FastBuild Go API            | `/api`                                              | `API_ADAPTER_ENABLED=true` plus adapter settings | Auth and explicitly enabled starter routes use fixed production handlers; unrelated mock routes stay disabled. |
| Other production backend          | Contract-compatible endpoint or replacement adapter | adapter/mock off                                 | Uses the downstream production contract and keeps FastBuild mock behavior disabled.                                 |

If production uses the same `/api` path, route that path to the real API at the deployment layer.
If production calls a cross-origin API, the API must allow credentialed browser requests from the
web origin because the default HTTP client sends credentials.
Production runtime fails fast when `MOCK_BFF_ENABLED=true` without a strong `SESSION_SECRET`;
normal downstream production runtime and production builds can omit this mock-only secret.

Authentication is an explicit exception to generic base-URL replacement: the default Web
`/auth/*` cookie/session contract and Go `/v1/*` authentication-session contract have different paths, DTOs, and
credential ownership. Use the production adapter documented in
[`../../../packages/contracts/AUTHENTICATION.md`](../../../packages/contracts/AUTHENTICATION.md) instead of pointing the
existing auth service directly at Go.

Authentication mode is derived from adapter ownership, mock availability, and the browser target.
The production adapter selects `api-session`; local/demo mock behavior selects `mock-session`;
external identity systems select `client-session`. Proxy interprets only the signed mock
cookie. See [`AUTHENTICATION.md`](AUTHENTICATION.md).

## Devtools Routes

The `(devtools)` route group (`/styleguide`, `/i18n-test`) follows the same demo-only rule as the
mock BFF: it is available outside production and serves 404 in production builds unless
`NEXT_PUBLIC_DEVTOOLS_ENABLED=true` was set at build time. Proxy rewrites disabled devtools paths to
the not-found page in every auth mode, before any login redirect or render work, because a layout
`notFound()` alone still streams the page payload with HTTP 200. The route group layout repeats the
check as defense in depth, and console navigation hides its devtools links. `src/test/devtools-gate.test.ts` holds the
production configuration tests. Delete the route group in downstream apps that do not need it.

## Replacement Checklist

1. Confirm the real API follows [`../../../packages/contracts/README.md`](../../../packages/contracts/README.md), especially
   response envelopes, `error_code`, `request_id`, and validation error shapes.
2. Set `NEXT_PUBLIC_API_URL` to the production base URL or same-origin adapter path whose browser
   contract is documented.
3. Keep feature services only when their endpoint paths and DTOs match that browser contract. For
   the FastBuild Go auth starter, retain the browser service and configure the shipped adapter.
4. Replace mock server state:
   - `src/app/api/**/route.ts`
   - `src/app/api/_shared/*`
   - `src/features/auth/server/session.ts`
   - `src/features/auth/server/auth-adapter-route.ts`
   - `src/features/auth/server/go-api-auth-adapter.ts`
   - `src/features/api-key/server/mock-api-key-store.ts`
   - `src/features/api-key/server/api-key-route.ts`
   - `src/features/organization/server/mock-organization-store.ts`
   - `src/features/organization/server/organization-route.ts`
   - `src/features/organization/server/organization-lifecycle-route.ts`
   - `src/features/permission/server/mock-permission-store.ts`
   - `src/features/permission/server/permission-route.ts`
   - `src/features/notification/server/mock-notification-store.ts`
   - `src/features/notification/server/mock-notification-events.ts`
   - `src/features/notification/server/notification-route.ts`
   - `src/features/asset/server/mock-asset-store.ts`
   - `src/features/asset/server/asset-route.ts`
   - `src/features/setting/server/mock-setting-store.ts`
   - `src/features/setting/server/setting-route.ts`
   - `src/features/usage/server/mock-usage-store.ts`
   - `src/features/usage/server/usage-route.ts`
   - `src/features/webhook/server/mock-webhook-store.ts`
   - `src/features/webhook/server/webhook-route.ts`
   - `src/features/example/server/mock-example-store.ts`
   - `src/features/auth/server/mock-identity.ts`
   - `src/features/auth/server/mock-account-session.ts`
   - `src/features/auth/server/mock-passkey.ts`
   - `src/config/mock-session.ts`
     Keep `AuthBootstrap` and the provider-owned store. Replace `resolveAuthBootstrap()` only if the
     downstream server can safely and authoritatively resolve the real session.
5. Leave `MOCK_BFF_ENABLED=false` for production unless the deployment is explicitly demo-only.
6. When all mock route handlers are removed, remove or adapt `src/test/mock-bff-route-contract.test.ts`
   and `src/test/mock-bff-service-parity.test.ts` because those tests are scaffold guardrails for
   existing mock routes.

## Keeping a Local Mock

Some downstream apps keep mock routes for local or preview development. In that case:

- Mock-only `src/app/api/**/route.ts` files call `guardMockBffRoute()` before reading request bodies
  or touching mock state. Hybrid auth routes call `resolveAuthRoute()` first and mutate mock state
  only when it selects the mock BFF. The mock lists no sign-in provider and no connected account and
  answers a start or callback with `404`. Hybrid organization routes call `resolveOrganizationRoute()`
  and require `NEXT_PUBLIC_OPTIONAL_FEATURES=organization` before touching their mock store.
  Hybrid permission routes call `resolvePermissionRoute()`, require the explicit
  `organization,permission` dependency selection, and preserve owner bypass plus delegated
  dominance checks in the mock store.
  Hybrid notification routes call `resolveNotificationRoute()`, require the explicit `notification`
  selection, isolate state by authenticated user, and preserve read high-water and preference
  semantics.
  Hybrid asset routes call `resolveAssetRoute()`, require the explicit `asset` selection, isolate
  metadata and bytes by authenticated user, and preserve idempotency, inspection, lifecycle,
  attachment download, and ownership non-disclosure. Transfer grants remain short-lived and are not
  persisted in browser state.
  Hybrid setting routes call `resolveSettingRoute()`, require the explicit
  `organization,setting` dependency selection, isolate user/organization state, preserve strong
  version preconditions and reset history, and expose only the finite shipped definitions. Public
  app settings retain aggregate ETag/cache behavior; private responses remain `no-store`.
  Hybrid usage routes call `resolveUsageRoute()`, require the explicit `organization,usage`
  dependency selection, expose only private finite current-period summaries, and preserve
  owner/admin organization reads. They do not model public event ingestion or quota writes.
  Hybrid webhook routes call `resolveWebhookRoute()`, require the explicit
  `organization,webhook` dependency selection, preserve manager-only ownership, endpoint CAS,
  one-time secret shape, and idempotent test commands. The mock never performs outbound I/O and
  records tests as `WEBHOOK.MOCK_NOT_DELIVERED` instead of fabricated success.
  Hybrid API key routes call `resolveApiKeyRoute()` and follow the one-time secret contract in
  [`API_KEYS.md`](API_KEYS.md).
- Every `POST`, `PUT`, `PATCH`, or `DELETE` handler must then call
  `guardSameOriginMutation(request)` before reading request bodies or touching mock state.
- The guard compares browser `Origin` with validated `NEXT_PUBLIC_APP_URL`, so a public host remains
  authoritative when Next.js receives an internal reverse-proxy URL.
- Mock success responses must use `apiSuccessResponse()` so they emit `{ code: 0, message: "success", data }`.
- JSON request bodies must use `readJsonBody()` and map `too_large` to
  `413 COMMON.REQUEST_TOO_LARGE`; do not call `request.json()` directly in a Route Handler.
- Mock error responses must use `{ code, error_code, message, request_id? }`.
- Use `ApiErrorCode` for mock responses and `ClientErrorCode` only for frontend-only fallback errors.
- Keep demo credentials in a `server-only` module. Do not import them into shared config, client
  hooks, translations, or Client Components. Normal production remains blank; an explicitly
  enabled `mock-session` demo receives the preset from its Login Server Component.
- Run `src/test/mock-bff-route-contract.test.ts` and `src/test/error-code-vocabulary.test.ts` after
  adding or deleting mock route handlers.
- `src/test/mock-bff-service-parity.test.ts` runs each feature's browser service unchanged against
  the mock route handlers, so a mock response that drifts from the service's schema fails. Add a
  case there when a feature gains a service method backed by a new mock route.

## Verification

Run the Web verification tier after replacing or deleting the mock BFF:

```bash
pnpm type-check
pnpm lint
pnpm exec vitest run
pnpm build
```

For production integration, also run a browser or curl check that proves adapter mappings, auth,
CORS, credentials, CSRF protection, and error responses match the owning contracts.
