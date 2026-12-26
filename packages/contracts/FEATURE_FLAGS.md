# Feature Flag Contract

The optional `feature` starter owns runtime feature flags: code-defined booleans with a default
rule, percentage rollout, and stored overrides. It depends on the default `user` and `audit`
starters and on the optional `organization` starter.

A **feature flag** is defined in code: name, description, and default rule. A **feature flag
override** is one stored boolean for the app, one organization, or one user. Flags are never
created through HTTP, and an override carries no value other than on or off.

Feature flags are not settings (typed values a user or organization chooses; see
[`SETTINGS.md`](SETTINGS.md)), entitlements, permissions, or the restart-scoped
`OPTIONAL_STARTERS` selection.

## Activation

```dotenv
OPTIONAL_STARTERS=organization,feature
```

Use the same value for the API, migration, and seeder processes. Selecting `feature` without
`organization` fails startup. This release ships no Web or Admin Console screen and no flag
definitions; a project adds its own definitions in code.

## Resolution

A check resolves one flag for one subject (a user and an organization, either of which may be
unknown) in this order; the first match decides:

1. the user's override;
2. the organization's override;
3. the app override;
4. the default rule.

| Default rule | Meaning |
|---|---|
| `off` | Off unless an override says otherwise |
| `on` | On unless an override says otherwise |
| `percentage` N (0–100) | On for a stable N% of subjects |

A percentage places the subject in one of 100 buckets computed from the flag name and the user ID,
or the organization ID when no user is known, and is on when the bucket is below N. The bucket
never changes, so raising N only adds subjects and lowering it only removes them. Nothing is stored
for it. `0` is off for everyone and `100` is on for everyone; a subject with neither ID is off
below `100`.

## Organization Routes

Every route requires a bearer session and the `Organization-Id` header of an organization the
caller belongs to. Responses are `Cache-Control: private, no-store`.

| Operation | Method and path | Who | Request | Success |
|---|---|---|---|---|
| List flags | `GET /v1/feature-flags` | any member | — | `200` every flag |
| Set organization override | `PUT /v1/feature-flags/:name/override` | owner, admin | `If-Match`, `{ "enabled": true }` | `200` override + `ETag` |
| Delete organization override | `DELETE /v1/feature-flags/:name/override` | owner, admin | `If-Match` | `204` |

The list is not paginated; the catalog holds at most 128 definitions. Each item carries `name`,
`description`, `default` (`kind` and, for a percentage, `percentage`), `enabled` (the resolved
value for the caller in the active organization), and `overrides`: the caller's own override, the
active organization's, and the app's, most specific first. Another organization's or another
user's override is never returned. An override carries `flag`, `scope`, `enabled`, `version`,
`updated_by`, and `updated_at`.

App-wide and per-user overrides are written only through the operator routes in
[`OPERATORS.md`](OPERATORS.md#feature-flags).

## Version Precondition

Every write requires exactly one strong `If-Match: "feature-override-v<version>"`:

- `"feature-override-v0"` states that no override is stored, and creates one at version 1;
- any other version must equal the stored version; the write stores version + 1;
- a delete names the stored version and removes the row, so the next create starts at version 1
  again.

A successful `PUT` returns the new validator in `ETag`.

## Errors

| Status | `error_code` | When |
|---|---|---|
| 400 | `COMMON.INVALID_INPUT` | `If-Match` is repeated, lists several values, or is not a `feature-override-v` validator; malformed JSON; `enabled` is not a boolean |
| 403 | `PERMISSION.DENIED` | A member who is not an owner or admin writes an override |
| 404 | `FEATURE.FLAG_NOT_FOUND` | The flag is not in the catalog |
| 404 | `FEATURE.OVERRIDE_NOT_FOUND` | A delete finds no override for this owner |
| 412 | `FEATURE.OVERRIDE_VERSION_CONFLICT` | The stored override is not at the `If-Match` version, or a create finds one already stored |
| 422 | `COMMON.VALIDATION_FAILED` | `enabled` is missing |
| 428 | `FEATURE.PRECONDITION_REQUIRED` | `If-Match` is absent |
| 503 | `COMMON.SERVICE_UNAVAILABLE` | The database is disabled |

## Audit

Each successful write adds `feature_override` metadata to the request's audit record: operation,
flag, scope, scope ID, the versions before and after, and the boolean value.

## Deliberate Limits

- Boolean flags only: no variants, payloads, or targeting rules beyond the three override scopes.
- No public or unauthenticated endpoint evaluates flags for a browser.
- Overrides are read from PostgreSQL once per request; nothing is cached across requests.
