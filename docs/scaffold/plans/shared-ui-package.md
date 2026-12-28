# Shared UI Package and Soft Neutral Restyle

Status: Proposed (2026-12-16); phase 0 (token contract, shared theme, budget recovery) implemented. Answers section 1 of
[frontend-shared-code-decisions.md](frontend-shared-code-decisions.md) with "yes", and adds the
visual redesign that motivated it. Visual reference: the FastBuild UI redesign preview canvas (claude.ai artifact 6dkq6R3719KCFdPZwyPGRY)
(components, Web pages, Admin pages, light and dark).

## Intent

FastBuild is a scaffold: every downstream project inherits its UI. Today that UI exists three
times and a style change has to be made three times. The goal is one component library that Web,
Admin, Desktop, and Desktop (Wails) all consume, restyled once in the new Soft Neutral look:
layered gray surfaces, 18/14/10 px radii, pill buttons, a tactile dark primary button, soft
shadows, Inter with tight display tracking, and six soft status tones.

## Facts This Design Rests On

- `apps/web/src/components/ui` (34 files) and `apps/admin/src/components/ui` (31 files) share 21
  names and have diverged; about 8,200 lines in total. Neither app imports `@fastbuild/ui`.
- `packages/ui` (22 files) is used only by `apps/desktop` and `apps/desktop-wails`, which wire it
  with `@source` into their Tailwind build.
- Web and Admin both build their primitives on `@ui-sdk/react` `0.1.0-beta.14`; `packages/ui`
  uses no headless library yet.
- Tokens exist three ways: `packages/tokens/css/tokens.css`, a near-copy in
  `apps/admin/src/styles/tokens.css`, and Web's own theme files (`apps/web/src/themes/*`) with
  different names (`bg-canvas`, `text-main`, `primary-deeper`, `surface-1..3`, …), used 181 times
  in 18 Web files outside `components/ui`.
- Theme plugins override tokens through the `web.theme` slot (registered in
  `api/internal/infra/pluginregistry/slots.go` at `apps/web/src/themes/index.css`) and the
  `admin.theme` slot (`apps/admin/src/styles/globals.css`). The registry ships three theme plugins
  (`registry/plugins/theme-{midnight,enterprise,warm}`) that install presets under
  `apps/web/src/themes/presets/` and set both shadcn and Web-legacy names such as `--bg-canvas`.
- `packages/tokens/src/tokens.ts` and `rn-theme.ts` mirror `tokens.css`; `tokens.test.ts` enforces
  matching keys and zero-chroma neutrals.
- Each app is its own pnpm workspace; it lists shared packages in `pnpm-workspace.yaml`, and its
  Dockerfile copies exactly that list (`check-container-supply-chain.py` enforces it).
- Admin's static bundle sits at about 297.8 of a 300 KiB gzip budget
  (`apps/admin/scripts/check-bundle-budget.mjs`).
- The Web feature generator templates import `@/components/ui/*`.

## Goals

- One implementation of every generic component, in `packages/ui`, consumed by all web-runtime
  apps through subpath imports (`@fastbuild/ui/button`).
- One token contract in `packages/tokens`, expressed in the Soft Neutral values, light and dark.
- Apps keep only business composition (page layouts, the contents of their sidebars, feature
  components).
- Every phase lands green and can be bisected; no route or bundle budget grows.
- The three registry theme plugins cover the full Soft Neutral token set, light and dark.
- Web and Admin pages are rebuilt to the canvas layouts (home, auth, console settings, Admin
  overview, users, audit, sign-in, error pages), not only re-tokened.

## Non-Goals

- React Native components for `apps/mobile` (it keeps consuming tokens only).
- A root pnpm workspace or task cache (section 2 of the decisions document stands).
- New product behavior, or AI-agent-specific components.
- A second package for patterns. The internal folder split below allows one later.

## Anti-Goals

- Admin exceeding its bundle budget, or Web's largest route losing its headroom.
- `packages/ui` importing `next/*`, `@tanstack/react-router`, `electron`, or app source.
- Breaking the `web.theme` / `admin.theme` plugin slots.
- One large change that cannot be reviewed or bisected.

## Approaches Considered

1. **One unified `@fastbuild/ui` package** (chosen). Every generic component once, with internal
   layers. Fixes the triplication; one place to restyle.
2. Two packages, `@fastbuild/ui` for primitives and `@fastbuild/ui-patterns` for compositions.
   Cleaner boundary, but one more package for every app workspace, Dockerfile, and guard to list.
   Rejected for now; option 1's `patterns/` folder can be lifted out later.
3. shadcn-style copying from a registry. Keeps per-app freedom but keeps the duplication that
   causes the problem. Rejected.

## Design

### Package layout

```
packages/ui/src/
  primitives/   button, input, textarea, label, checkbox, switch, toggle, toggle-group,
                badge, avatar, separator, skeleton, kbd, alert, card, tooltip, popover,
                dialog, sheet, drawer, dropdown-menu, select, tabs, breadcrumb,
                pagination, table, sonner (toast), command, slot
  patterns/     data-table, filter-panel, empty-state, query-error, status-badge,
                stat-card, section-card, account-identity, sidebar, mfa-code-input,
                recovery-codes-grid, calendar, date-picker, chart
  styles/       theme.css (Tailwind @theme inline mapping), base.css
  cn.ts
```

- `package.json` `exports` keeps one subpath per component (as today), so an app pulls in only
  what it imports. Apps import subpaths, never the root barrel; the barrel stays for Desktop
  compatibility until Desktop is moved to subpaths.
- `@ui-sdk/react` and `@ui-sdk/core` become **peer dependencies** of `packages/ui`, so each app's
  own lockfile keeps pinning the version. Heavy libraries are **optional peers** used only by
  their subpath: `sonner` (toast), `vaul` (drawer), `react-day-picker` (calendar, date-picker),
  `recharts` (chart). An app that never imports that subpath does not install the library.
- `lucide-react` stays out of the package: components that need an icon take it as a child or
  prop, so the package has no icon dependency.

### Framework seams

- Anything that renders a link or navigates (breadcrumb items, sidebar items, pagination
  links) uses the existing `asChild`/`render` slot, so Web passes `next/link` and Admin passes
  the router `Link`.
- `Toaster` takes `theme` as a prop; Web passes the `next-themes` value, Admin its own store.
- Web's lazy loading of the date picker (`next/dynamic`) moves to a thin Web wrapper.
- Locale-dependent pieces (calendar labels) take strings and locale as props; the package owns no
  translations.

### Tokens and theme

- `packages/tokens/css/tokens.css` takes the Soft Neutral values: `background`, `panel`, `card`,
  `sunken` surfaces; `muted`, `hover`, `stroke`; text levels; `brand`; status colors and the six
  soft tones (`gray`, `blue`, `green`, `amber`, `pink`, `violet`, plus `red` for errors) as
  `-bg`/`-fg` pairs; `--radius-panel` 18px, `--radius-card` 14px, `--radius-control` 10px,
  `--radius-pill`; `--shadow-card`, `--shadow-pop`, `--shadow-sheet`; primary-button gradient
  stops. The existing shadcn names (`--primary`, `--muted-foreground`, …) remain as aliases so
  Desktop and plugins keep working.
- `packages/ui/src/styles/theme.css` holds the single `@theme inline` block that maps tokens to
  Tailwind utilities. Each app's `globals.css` becomes: `tailwindcss`, `tw-animate-css`,
  `@fastbuild/tokens/tokens.css`, `@fastbuild/ui/theme.css`, the plugin slot comment, then
  `@source` for `packages/ui/src` and its own app-only rules.
- Admin's `styles/tokens.css` copy is deleted. Web's `themes/primitives.css`, `light.css`, and
  `dark.css` are deleted after its 181 legacy class usages are rewritten to the shared names (a
  mechanical rename table goes in the implementation plan).
- *Call made in design:* `apps/web/src/themes/index.css` stays, reduced to the `web.theme` slot
  comment and the `presets/` it imports, and is imported by `globals.css` after the shared tokens.
  The slot path in `slots.go` therefore does not change, no Go or registry-manifest change is
  needed, and projects that already installed a theme keep their file layout.
- The plugin slots stay after the shared imports, so a theme plugin still overrides the shared
  tokens.
- *Call made in design:* the TypeScript mirrors (`tokens.ts`, `rn-theme.ts`) are updated with the
  CSS so the contract stays single; Mobile receives the new color values but no component work.
  `tokens.test.ts` keeps zero chroma for the neutral surfaces and allows chroma only for brand,
  status, and tone tokens.

### Soft Neutral values (from the canvas)

| Token | Light | Dark |
|---|---|---|
| background | `#f5f5f5` | `#0c0c0d` |
| panel | `#fcfcfc` | `#121213` |
| card / popover | `#ffffff` | `#19191b` |
| sunken | `#fafafa` | `#1f1f21` |
| muted / hover | `#0000000a` / `#0000000d` | `#ffffff0d` / `#ffffff14` |
| foreground / muted-fg / subtle | `#0a0a0a` / `#737373` / `#0000008a` | `#ededed` / `#9a9a9a` / `#ffffff8a` |
| border / stroke | `#e5e5e5` / `#0a0a0a0f` | `#2a2a2d` / `#ffffff12` |
| ring | `#a1a1a6` | `#6b6b70` |
| brand | `#1f6feb` | `#5b9cff` |
| primary button gradient | `#323137` → `#201e25`, ring `#0d0d0d`, text `#fafafa` | `#fafafa` → `#dedee2`, ring `#ffffff`, text `#111113` |
| switch off | `#e4e4e7` | `#2e2e32` |
| tones `-bg` / `-fg` | gray `#f1f1f1`/`#525252`, blue `#e8f1fd`/`#1d5fbf`, green `#e6f5eb`/`#1d7339`, amber `#fdf2de`/`#8f5300`, pink `#fdebf3`/`#b01f66`, violet `#efebfd`/`#5537c9`, red `#fdecec`/`#b42328` | same hues at 14–16% alpha over the surface, foregrounds lightened (canvas `fb.css`) |
| shadow-card | `0 1px 1.5px #0000000a, inset 0 -1px 0 #0000000f` | `inset 0 1px 0 #ffffff0a, 0 1px 2px #00000080` |
| shadow-pop | `0 4px 42px #0000000f, 0 2px 6px #0000000d, 0 0 0 1px #0000000f` | `0 8px 40px #00000099, 0 0 0 1px #ffffff14` |

Radii: panel 18px, card 14px, control 10px, pill 999px. Type: Inter (CJK falls back to
PingFang SC / Microsoft YaHei), display 52/500/-1.6px, title 20/600, body 14/400, caption 12/500.
Motion: `cubic-bezier(.22, 1, .36, 1)`, 180–240 ms; button press scales to 0.97.

### Wiring per app

- Add `../../packages/ui` to `apps/web/pnpm-workspace.yaml` and `apps/admin/pnpm-workspace.yaml`,
  add `"@fastbuild/ui": "workspace:*"` to both `package.json` files, and add the package to both
  Dockerfiles' copy lists.
- Replace imports `@/components/ui/<name>` with `@fastbuild/ui/<name>` as each component moves.
- Update the Web feature generator templates, both apps' `AGENTS.md`, `packages/ui/AGENTS.md`,
  `docs/scaffold/SCAFFOLD_SURFACES.md`, and `tools/guards/check-web-ui-primitive-boundary.py`
  in the phase that moves what they describe.

### API merge rule

For each component the shared API is the union of the two app versions, with the existing
`packages/ui` naming as the tie-breaker. *Call made in design:* a variant no call site in any app
uses is dropped rather than carried, to keep bundle size down. Example: Button keeps `default | destructive | outline |
secondary | ghost | link` and sizes `xs | sm | default | lg | xl | icon`; Web's `2xl` maps to
`xl` at its call sites. Each merge is recorded in the phase's commit message. A component whose
two behaviors cannot be reconciled stays in its app, with the reason recorded in this document.

### Phases

Each phase is one reviewable change that ends with both apps' tests, type-check, lint, and build
passing and no budget growth.

- **Budget recovery (before phase 0).** Reduce Admin's application JavaScript below its 300 KiB
  gzip budget with enough headroom for the restyle (target: at least 10 KiB free), using route
  splitting, removing dead code, and lazy-loading rarely used screens. From phase 0 on, no phase
  may grow Admin's or Web's measured bundles; the budget numbers themselves do not change.

0. **Foundation.** Soft Neutral tokens, `theme.css`, package folders, peer dependencies, the
   workspace and Dockerfile wiring, `@source` in Web and Admin, Web's legacy-token rename, the
   TypeScript token mirrors, and the three registry theme plugins (`midnight`, `enterprise`,
   `warm`) rewritten to set every new token in light and dark, keeping each plugin's character.
   After this phase every app already wears the new look through tokens, with no component moved.
1. **Leaf primitives.** separator, skeleton, label, badge, kbd, button, input, textarea, card,
   alert, avatar, switch, checkbox, toggle, toggle-group, tooltip.
2. **Overlays and menus.** popover, dialog, sheet, drawer, dropdown-menu, select, toast, command.
3. **Navigation.** breadcrumb, tabs, pagination; sidebar last.
4. **Patterns.** data-table, filter-panel, empty-state, query-error, status-badge, stat-card,
   section-card, account-identity, mfa-code-input, recovery-codes-grid, calendar, date-picker,
   chart.
5. **Cleanup.** Delete the remaining app copies, move Desktop to subpath imports, and refresh the
   Web styleguide page to show the shared library.
6. **Page rebuilds.** One change per page group, each built from shared components only:
   Web home; Web login, register, and MFA challenge; Web console shell and settings (profile,
   MFA setup, sessions, danger zone); Admin console shell and overview; Admin users with detail
   sheet; Admin audit, notification deliveries, and webhook diagnostics; Admin sign-in, 404, and
   route error. Existing behavior, routes, i18n keys, and tests stay; only structure and styling
   change. Then `make check` once.

## Verification

- Per phase: `make sync`, then `make verify-changed` (selects Web and Admin Vitest, type-check,
  lint, and build), plus `apps/desktop` and `apps/desktop-wails` frontend builds when
  `packages/ui` changes.
- Admin's `check-bundle-budget.mjs` and Web's route budget must pass with no growth; a phase that
  grows either is reworked before it lands.
- Visual check of the Web styleguide and the Admin console against the canvas, light and dark.
- *Call made in design:* Desktop and Desktop (Wails) get a build check every phase that touches
  `packages/ui` or tokens, and one visual check after phase 0 and after phase 5.
- `make check` once at the end of phase 6.
- Each page rebuild in phase 6 keeps its existing tests passing and is compared with its canvas
  artboard in light and dark.

## Decisions Recorded

- Approach 1, one unified package (maintainer choice, 2026-12-16).
- Theme plugins are rewritten in this project, in phase 0 (maintainer choice).
- Admin budget: recover headroom before phase 0, then zero growth per phase (maintainer choice).
- Pages are rebuilt to the canvas, in phase 6 (maintainer choice).
- Calls made in design, open to revision: `themes/index.css` kept as the slot file; TypeScript
  token mirrors updated with the CSS; unused variants dropped during merges; Desktop gets build
  checks per phase and visual checks after phases 0 and 5.

## Left to the Builder

- Exact Soft Neutral token values beyond those shown on the canvas (for example chart colors).
- Whether `kbd` and `section-card` need their own files or fold into existing ones.
- The order of components inside a phase.
