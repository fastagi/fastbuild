# Feature Flags

The optional `feature` starter gives the API runtime feature flags. The HTTP behavior is in
[`../../packages/contracts/FEATURE_FLAGS.md`](../../packages/contracts/FEATURE_FLAGS.md) and the
decision record is [`adr/0016-feature-flag-boundary.md`](adr/0016-feature-flag-boundary.md).

```dotenv
OPTIONAL_STARTERS=organization,feature
```

## Define A Flag

Flags are defined in code, in `NewDefaultCatalog` in `internal/modules/feature/catalog.go`. The
scaffold ships none.

```go
func NewDefaultCatalog() (*Catalog, error) {
	return NewCatalog(
		Definition{Name: "billing.new_checkout", Description: "New checkout flow.", Default: Percentage(10)},
		Definition{Name: "search.semantic", Description: "Semantic search.", Default: Off()},
	)
}
```

A name is lowercase dotted segments (`billing.new_checkout`), at most 96 bytes, and is permanent:
it is part of the rollout hash and of every stored override. The default rule is `Off()`, `On()`,
or `Percentage(n)` with n from 0 to 100. An invalid catalog fails startup.

## Check A Flag

Depend on the interface in `internal/domain`, not on this module:

```go
type Service struct {
	features domain.FeatureReader
}

func (s *Service) Checkout(ctx context.Context) error {
	if s.features.Enabled(ctx, "billing.new_checkout") {
		return s.newCheckout(ctx)
	}
	return s.oldCheckout(ctx)
}
```

Add `features domain.FeatureReader` to the constructor and run `make wire`; the starter already
binds the interface.

- `Enabled(ctx, name) bool` never fails. An unknown flag or an unreadable store is logged as a
  warning and reads as `false`.
- `Evaluate(ctx, name) (bool, error)` returns `domain.ErrFeatureFlagNotFound` for an unknown flag
  and the store error when overrides cannot be read.

The subject is read from the context. A route behind `organization_context` needs nothing more:
the verified membership supplies the user and the organization. Anywhere else, bind the subject:

```go
ctx = domain.WithFeatureSubject(ctx, domain.FeatureSubject{UserID: userID})
```

With no subject, only the app override and the default rule apply, and a percentage below 100 is
off.

When the `feature` starter is not selected its table does not exist: flags resolve from their code
rules alone and no query runs. A consumer does not need to check the selection.

## Resolution

User override, then organization override, then app override, then the default rule. A percentage
is bucketed on the user ID, or on the organization ID when no user is known:

```text
bucket = first 8 bytes of SHA-256(name + ":" + id) mod 100
on when bucket < percentage
```

The bucket is fixed for a flag and an ID, so raising a percentage only adds subjects. Lowering it
removes subjects; give those who must keep the feature an override first.

## Cost

One check costs at most one query per request. The starter installs an evaluation scope on every
request; the first check loads the app, organization, and user overrides of the subject in one
indexed statement, and every later check in that request reuses it. A write in the same request
discards the loaded overrides.

There is no cache across requests in this version: an override takes effect on the next request,
on every replica, with no invalidation. A worker or command has no request scope and pays one
query per check unless it wraps its unit of work:

```go
ctx = feature.WithEvaluationScope(ctx)
```

## Manage Overrides

| Scope | Who | Route |
|---|---|---|
| organization | owner, admin of that organization | `PUT`/`DELETE /v1/feature-flags/:name/override` |
| app | platform operator | `PUT`/`DELETE /v1/operator/feature-flags/:name/override` |
| user | platform operator | `PUT`/`DELETE /v1/operator/feature-flags/:name/user-overrides/:user_id` |

Every write sends `If-Match: "feature-override-v<version>"`; version 0 creates. Trusted code can
write through `domain.FeatureOverrideWriter` with the same version rule. Every write is added to
the request's audit record.

## Storage

`feature_overrides` holds one row per (flag, scope type, scope ID). Organization rows reference
`organizations` and are removed with the organization. User rows reference `users` and are removed
by the account deletion policy. Removing a definition from the catalog leaves its rows unused;
they are ignored by resolution and by the list.

## Not In This Version

Variants and payloads, runtime-editable percentages, targeting rules, a cross-request cache, a
public evaluation endpoint, and Web or Admin Console screens.
