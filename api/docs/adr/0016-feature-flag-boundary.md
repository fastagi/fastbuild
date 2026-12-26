# ADR 0016: Feature Flag Boundary

- Status: Accepted
- Date: 2026-12-26
- Relates to: [ADR 0007](0007-typed-setting-boundary.md), [ADR 0003](0003-starter-registry.md)

## Context

Downstream projects need to ship code dark, release it to a share of users, and switch it off
without a deploy. FastBuild had two neighbours of that need and neither fits.
[ADR 0007](0007-typed-setting-boundary.md) gives typed app, organization, and user settings and
states that dynamic rollout requires a separate system. `OPTIONAL_STARTERS`
([ADR 0003](0003-starter-registry.md)) is restart-scoped and is explicitly not a runtime flag.

## Decision

`feature` is an optional starter, dependent on `organization`, with a code-defined catalog of
boolean flags and its own `feature_overrides` table.

1. **Separate from settings.** A setting is a value its owner chooses, resolved for exactly one
   scope, with a public/private visibility and a reset tombstone. A flag is a boolean the
   application decides for a subject, resolved across three scopes (user, then organization, then
   app) and then a rule. Putting flags in `settings` would add cross-scope resolution and a
   non-stored default to a table whose contract is "one definition, one scope, one value", and
   would make every flag check pay for setting validation. The two starters share a shape, not a
   table or a package.
2. **Definitions in code.** Name, description, and default rule (`off`, `on`, `percentage` N) are
   reviewed code. HTTP cannot create a flag. The shipped catalog is empty: a flag belongs to the
   product behavior it gates.
3. **Deterministic percentage rollout.** The bucket is the first 8 bytes of
   `SHA-256(flag name + ":" + scope ID)` modulo 100, and the flag is on when the bucket is below N.
   The scope ID is the user's, or the organization's when no user is known. Because the bucket is a
   pure function of the flag and the ID:
   - every replica and release agrees without shared state;
   - raising N only adds subjects, so nobody loses a feature they were given;
   - nothing is stored, so a rollout needs no backfill and no cleanup;
   - a flag name in the hash gives each flag a different slice, so the same users are not the test
     group of every rollout.
   A per-request random draw would flicker; a stored assignment would need a row per subject and a
   write on a read path. Go's map hash is seeded per process and cannot be used.
4. **Overrides are stored booleans** unique on (flag, scope type, scope ID), with a version for
   compare-and-swap. Organization rows carry `organization_id` with `ON DELETE CASCADE`, and every
   query names `organization_id`: equal to the organization for its rows, `IS NULL` for app and
   user rows. User rows are removed by the account deletion policy, because users are soft-deleted.
5. **One query per request, no cross-request cache.** The starter installs a request-scoped
   evaluation scope; the first check loads the app, organization, and user overrides of the subject
   in one statement and later checks reuse it. A cross-request cache is left out on purpose: it
   needs invalidation across replicas, and the point of an override is that it takes effect on the
   next request. The load is one indexed read of a small table.
6. **Failure reads as off.** `Enabled` logs and returns false for an unknown flag or an unreadable
   store. `Evaluate` returns the error. When the starter is not selected, flags resolve from their
   code rules and no query runs, so a consumer does not need to know whether it is selected.
7. **Authorization follows the scope.** Organization owners and admins write their organization's
   override. App and user overrides cross organizations, so only the operator starter mounts them.

## Module Edges

`feature` imports `audit` (business change on the request's audit record) and `user` (the account
deletion policy), the same two edges `asset` and `notification` have. `operator` imports `feature`
to mount its operator handler, as it does for `setting`, `organization`, `webhook`, and
`notification`. All three are listed in `tools/guards/check-api-boundaries.sh`.

## Consequences

Other modules depend on `domain.FeatureReader` and never on this module. Adding a flag is a code
change; changing who has it is an HTTP call with an audit record.

Deleting an override removes the row, unlike a setting reset, which keeps a tombstone. A writer
that read "no override" before an override was created and deleted can therefore still create one
with version 0. The value is a boolean, each write is audited, and the next read shows the result;
a tombstone was judged not worth a nullable value column.

Lowering a percentage removes subjects. Give a subject a user or organization override before
lowering N when they must keep the feature.

## Alternatives Rejected

- **Reuse the `settings` table with a boolean kind:** see decision 1.
- **A remote flag service:** an external dependency and a network call on request paths for a
  scaffold whose only required infrastructure is PostgreSQL. `domain.FeatureReader` is the seam a
  project replaces to adopt one.
- **Environment variables:** restart-scoped, and no per-organization or per-user answer.
- **Stored percentage assignment:** see decision 3.

## Revisit Triggers

| Change | Trigger |
|---|---|
| Cross-request cache with invalidation | The override load shows up in request latency or database profiles |
| Variants or typed payloads | A project needs more than on/off and a setting does not fit |
| Percentage on an override, changeable at runtime | Projects redeploy only to move a rollout percentage |
| Public evaluation endpoint for browsers | A Web or mobile client must gate UI before its first authenticated request |
