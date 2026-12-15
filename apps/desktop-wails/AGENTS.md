# AGENTS.md - FastBuild Desktop (Wails)

Rules for the Go + Wails v3 + React 19 app under `apps/desktop-wails/`. See `README.md` for commands
and structure.

## Boundaries

`tools/guards` checks these with `go test`.

1. Only `internal/desktop` imports Wails.
2. `internal/domain` imports the standard library only.
3. `internal/infra` imports only `domain` and other `infra` packages.
4. A module is one flat package. Modules never import each other or the assembly. When one needs
   another, declare an interface where it is used and connect both in `internal/bootstrap`.
5. Only `frontend/src/lib/api.ts` imports generated bindings.

Never import source from `api/` or another app. Reach the API over HTTP.

## Data

- SQLite holds only this user's local data. The API stays PostgreSQL-only.
- Never edit a released migration in `internal/infra/database/migrations/`; add the next number.
- Never return a secret value from a handler, log it, put it in an error, or store it in SQLite.

## Interface

- Use `@fastbuild/ui`, `@fastbuild/tokens`, and `@fastbuild/core` before writing a local component.
- Add every string to both files in `frontend/src/i18n/`. A new `domain.Error` code needs an
  `error.<CODE>` message there.

## Verification

Add a module with `make make-module NAME=<name>` and keep the `// scaffold:` markers. Run `make sync`
after changing an exported handler method or its structs, and `make check` before finishing.
