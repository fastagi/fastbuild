# FastBuild Desktop (Wails)

An offline desktop app: Go and Wails v3 for the core, React 19 and the shared FastBuild UI for the
interface. Use `apps/desktop/` (Electron) instead when the client mainly signs in to the API.

It starts with a window, a tray icon, single-instance handling, a loopback HTTP server that keeps
running after the window closes, SQLite settings, secrets in the OS credential store, and English
and Chinese.

## Run

You need Go 1.26.11, Node.js 22.12 or newer with Corepack, and the system WebView headers: the Xcode
command line tools on macOS, or `libgtk-4-dev` and `libwebkitgtk-6.0-dev` on Linux.

```bash
cd apps/desktop-wails
make dev
```

| Command | Does |
|---|---|
| `make dev` | Runs with hot reload and a separate data folder |
| `make make-module NAME=project` | Adds and wires a module |
| `make sync` | Regenerates the TypeScript bindings after a handler changes |
| `make check` | Formatting, vet, tests, architecture rules, type-check, lint, and build |
| `make build`, `make build-windows` | Builds an executable into `bin/` |
| `make package` | Creates the macOS app bundle or an installer |

| Variable | Default |
|---|---|
| `FASTBUILD_DESKTOP_DATA_DIR` | `fastbuild-desktop` in the user's config folder |
| `FASTBUILD_DESKTOP_PORT` | `47615`; `0` picks a free port |

Pick your own default port in `internal/infra/config/config.go`, because two apps made from this
scaffold cannot share one.

## Structure

```text
frontend/           page -> src/lib/api.ts -> generated bindings
internal/desktop    Wails: window, tray, bound handlers
internal/bootstrap  assembles everything; no Wails
internal/modules    handler -> service -> repository
internal/infra      database, keychain, local server, config, logs
internal/domain     entities, errors, seams; standard library only
```

Each exported handler method becomes a TypeScript function. It takes and returns plain structs with
`snake_case` JSON fields.

Failures a user can act on are `domain.Error` values with a stable code such as
`SECRET.INVALID_NAME`. The interface reads the code from the error's `cause` and shows its own text.
Any other error becomes `COMMON.INTERNAL`, and its details go to `app.log`. Wails also puts the
original text in `Error.message`, so display errors with `errorMessage`.

The local server listens on `127.0.0.1` and rejects any other `Host`, which blocks DNS rebinding from
web pages. Other programs on the computer can still reach it, so an endpoint that spends money or
returns private data needs its own token.

## Before A Release

- Replace `build/appicon.png` and `build/trayicon.png`, then run `.bin/wails3 task common:generate:icons`.
- Review the bundle identifier. Changing it later makes the app a different one to the operating
  system and to stored secrets.
- Set up code signing, notarization, automatic updates, and start at login. They need your own
  accounts and are not configured.
