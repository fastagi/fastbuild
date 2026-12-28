# Architecture Decision Records

Accepted API decisions, oldest first. An ADR records why a boundary exists; update its status or add a
dated update section instead of rewriting history.

| ADR | Decision |
|---|---|
| [0001](0001-layer-vocabulary.md) | Layer Vocabulary |
| [0002](0002-default-starters.md) | Default Starters |
| [0003](0003-starter-registry.md) | Starter Registry |
| [0004](0004-command-manifests.md) | Command Manifests |
| [0005](0005-package-boundaries.md) | Package Boundaries — `pkg/`, `internal/domain/`, `internal/capabilities/`, `internal/infra/` |
| [0006](0006-asset-object-boundary.md) | Asset Lifecycle And Object-Storage Boundary |
| [0007](0007-typed-setting-boundary.md) | Typed Setting Boundary |
| [0008](0008-usage-metering-and-quota-boundary.md) | Usage Metering And Quota Boundary |
| [0009](0009-outbound-webhook-delivery-boundary.md) | Outbound Webhook Delivery Boundary |
| [0010](0010-opaque-authentication-session-boundary.md) | Opaque Authentication Session Boundary |
| [0011](0011-rate-limit-runtime-boundary.md) | Rate-Limit Runtime Boundary |
| [0012](0012-cache-capability-boundary.md) | Cache Capability Boundary |
| [0013](0013-database-runtime-and-query-baseline.md) | Database Runtime And Query Baseline |
| [0014](0014-wire-maintenance-posture.md) | Wire Maintenance Posture |
| [0015](0015-shared-postgresql-rate-limit-store.md) | Shared PostgreSQL Rate-Limit Store |
| [0016](0016-lease-lock-capability.md) | Lease Lock Capability |
| [0017](0017-feature-flag-boundary.md) | Feature Flag Boundary |
