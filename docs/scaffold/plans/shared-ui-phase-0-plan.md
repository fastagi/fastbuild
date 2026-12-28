# Shared UI: Budget Recovery and Phase 0 Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or
> superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`)
> syntax for tracking.

**Goal:** Free Admin bundle headroom, then give every web-runtime app the Soft Neutral look
through one shared token contract and one shared Tailwind theme, with no component moved yet.

**Architecture:** `packages/tokens` owns the token values (CSS plus TypeScript mirrors);
`packages/ui/src/styles/theme.css` owns the single `@theme inline` mapping; Web, Admin, Desktop,
and Desktop (Wails) import both. Web's legacy token names are renamed away; the three registry
theme plugins are rewritten to the new contract. Later phases (1–6) get their own plans.

**Call made in planning:** Inter is self-hosted per app through `@fontsource-variable/inter`, imported by each app's entry, so `packages/ui` and `packages/tokens` stay dependency-free; Desktop keeps the system fallback until phase 5.

**Tech Stack:** Tailwind CSS 4, React 19, Vite 8 (Admin, Desktop), Next.js 16 (Web), Zod 4
(`zod/mini`), pnpm per-app workspaces, Python guards, Node test runner.

**Spec:** [shared-ui-package.md](shared-ui-package.md)

## Global Constraints

- Admin `applicationJavaScriptGzip` after Task 1: at most 296,960 B (10 KiB under the 307,200 B
  budget). From Task 2 on, no task may grow it, nor Web's measured route sizes.
- The budget limits in `apps/admin/scripts/check-bundle-budget.mjs` do not change.
- Neutral surface tokens stay zero-chroma OKLCH; only brand, status, tone, ring, and the primary
  gradient stops carry chroma.
- `packages/ui` imports no `next/*`, `@tanstack/react-router`, `electron`, `react-native`, or app
  source; `packages/tokens` stays dependency-free.
- The slot files keep their paths: `apps/web/src/themes/index.css` (`web.theme`) and
  `apps/admin/src/styles/globals.css` (`admin.theme`); `slots.go` does not change.
- Every documentation and comment line is English (`make agent-check` enforces it).
- Commit authorship per repository memory: `git -c user.name=wsdo -c user.email=9738969+wsdo@users.noreply.github.com commit …`.

## Review Focus

- A project with a theme plugin installed must look fully themed: every shared token is set by
  each plugin in `:root` and `.dark` (Task 7 guard).
- Toggling dark mode must change every new token, not only the shadcn ones (Task 2 test).
- Chinese text must render in a CJK system font, since Inter has no CJK glyphs (Task 2 test pins
  the font stack).
- Readable pairs must keep WCAG AA 4.5:1 in both modes for the defaults and for each plugin
  (Task 7 guard).
- Admin's static output check and its 50 KiB CSS budget must still pass once font files ship
  (Task 4 build).

---

### Task 1: Admin budget recovery with `zod/mini`

**Files:**
- Modify: `apps/admin/eslint.config.js`
- Modify: the 25 files `grep -rl "from 'zod'" apps/admin/src` lists

**Interfaces:**
- Produces: Admin schemas built with `import * as z from 'zod/mini'`; parsing calls
  (`parse`, `safeParse`) are unchanged, so callers need no change.

- [ ] **Step 1: Add the lint rule that fails today.** `no-restricted-imports` with
  `paths: [{ name: 'zod', message: "Import from 'zod/mini' to stay within the bundle budget." }]`.
- [ ] **Step 2: Run it.** `cd apps/admin && pnpm lint` — expect 25 errors naming `zod`.
- [ ] **Step 3: Migrate each file.** Mapping (Zod 4 docs): `z.number().int()` → `z.int()`;
  `.min(n)` / `.max(n)` on numbers → `.check(z.gte(n))` / `.check(z.lte(n))`, on strings →
  `.check(z.minLength(n))` / `.check(z.maxLength(n))`; `.positive()` → `.check(z.positive())`;
  `.nonnegative()` → `.check(z.nonnegative())`; `.trim()` → `.check(z.trim())`;
  `.optional()` → `z.optional(s)`; `.nullable()` → `z.nullable(s)`; `.catch(v)` → `z.catch(s, v)`;
  `.transform(f)` → `z.pipe(s, z.transform(f))`; `z.preprocess` stays. Keep custom error messages
  by passing them as the check's `{ error }` parameter.
- [ ] **Step 4: Run lint, type-check, and tests.** `pnpm lint && pnpm type-check && pnpm vitest run`
  — all pass.
- [ ] **Step 5: Measure.** `pnpm build` — the budget line must report `application JS gzip`
  ≤ 296,960 B (baseline before this task: 301,662 B). If it is higher, stop and report the number;
  do not trim further without a decision.
- [ ] **Step 6: Commit** `perf(admin): use zod/mini to recover bundle headroom`.

### Task 2: Soft Neutral token contract

**Files:**
- Modify: `packages/tokens/css/tokens.css`, `packages/tokens/src/tokens.ts`,
  `packages/tokens/src/rn-theme.ts`, `packages/tokens/src/tokens.test.ts`

**Interfaces:**
- Produces CSS custom properties on `:root` and `.dark`: existing shadcn names kept, plus
  `--panel`, `--sunken`, `--hover`, `--stroke`, `--subtle` (text), `--switch-off`,
  `--primary-from`, `--primary-to`, `--primary-ring`, `--tone-{gray,blue,green,amber,pink,violet,red}-bg`
  and `-fg`, `--radius` `0.625rem`, `--radius-panel` `18px`, `--radius-card` `14px`,
  `--radius-control` `10px`, `--radius-pill` `999px`, `--shadow-card`, `--shadow-pop`,
  `--shadow-sheet`, `--ease-soft` `cubic-bezier(0.22, 1, 0.36, 1)`, `--font-sans`.
- Produces in `SemanticColorTokens`: `panel`, `sunken`, `hover`, `stroke`, `switchOff`, and
  `tones: Record<'gray'|'blue'|'green'|'amber'|'pink'|'violet'|'red', { bg: string; fg: string }>`;
  `rnLightTheme.colors` / `rnDarkTheme.colors` mirror every key, `tones` included with the same shape, so the existing key-alignment test keeps passing.

- [ ] **Step 1: Write the failing tests** in `tokens.test.ts`:
  - `pins Soft Neutral surfaces`: `lightTokens.background === 'oklch(0.97 0 0)'`,
    `panel 'oklch(0.991 0 0)'`, `card 'oklch(1 0 0)'`, `sunken 'oklch(0.985 0 0)'`;
    `darkTokens.background 'oklch(0.155 0 0)'`, `panel 'oklch(0.183 0 0)'`,
    `card 'oklch(0.214 0 0)'`, `sunken 'oklch(0.24 0 0)'`.
  - Extend the zero-chroma test's key list with `panel`, `sunken`.
  - `defines every CSS token in both modes`: read `css/tokens.css`, collect custom-property names
    in the `:root` block and the `.dark` block, assert every color-valued `:root` name also appears
    in `.dark`.
  - `pins the CJK-safe font stack`: the `:root` block's `--font-sans` starts with
    `"Inter Variable", Inter,` and contains `"PingFang SC"` and `"Microsoft YaHei"`.
  - Tone pairs: `lightTokens.tones.blue` equals
    `{ bg: 'oklch(0.955 0.019 255.5)', fg: 'oklch(0.501 0.165 258.7)' }`.
- [ ] **Step 2: Run.** `cd packages/tokens && node --test src/tokens.test.ts` — the new tests fail.
- [ ] **Step 3: Implement** the values from the spec table, in OKLCH:

  | Token | Light | Dark |
  |---|---|---|
  | background / panel / card / sunken | `0.97 0 0` / `0.991 0 0` / `1 0 0` / `0.985 0 0` | `0.155 0 0` / `0.183 0 0` / `0.214 0 0` / `0.24 0 0` |
  | foreground / muted-foreground | `0.145 0 0` / `0.556 0 0` | `0.946 0 0` / `0.686 0 0` |
  | subtle (text) | `oklch(0 0 0 / 54%)` | `oklch(1 0 0 / 54%)` |
  | muted / hover / stroke | `oklch(0 0 0 / 4%)` / `5%` / `oklch(0.145 0 0 / 6%)` | `oklch(1 0 0 / 5%)` / `8%` / `7%` |
  | border / input | `0.922 0 0` | `0.286 0.005 286.1` |
  | ring | `0.711 0.007 286.2` | `0.529 0.008 286.1` |
  | brand | `0.569 0.202 259.7` | `0.695 0.161 258.6` |
  | primary-from / -to / -ring / primary-foreground | `0.317 0.011 293.4` / `0.24 0.014 298.4` / `0.159 0 0` / `0.985 0 0` | `0.985 0 0` / `0.902 0.005 286.3` / `1 0 0` / `0.179 0 0` |
  | primary (flat, for shadcn classes) | `0.24 0.014 298.4` | `0.985 0 0` |
  | switch-off | `0.92 0 0` | `0.303 0.007 286` |
  | success / warning / danger | `0.641 0.133 157.7` / `0.784 0.159 73` / `0.599 0.194 23.4` | same, danger `0.665 0.184 21.7` |
  | tones light bg/fg | gray `0.958 0 0`/`0.439 0 0`; blue `0.955 0.019 255.5`/`0.501 0.165 258.7`; green `0.956 0.021 156.8`/`0.491 0.121 149.8`; amber `0.964 0.029 82.6`/`0.501 0.113 64.2`; pink `0.957 0.022 348.7`/`0.506 0.186 357.2`; violet `0.948 0.024 296.1`/`0.469 0.211 284.1`; red `0.957 0.018 17.5`/`0.502 0.18 25.3` | |
  | tones dark bg/fg | | bg = the light fg hue at `/ 15%` (gray `oklch(1 0 0 / 7%)`); fg gray `0.82 0 0`, blue `0.811 0.095 258.8`, green `0.822 0.115 154.2`, amber `0.848 0.113 79.9`, pink `0.818 0.119 352.4`, violet `0.799 0.111 293`, red `0.792 0.12 20.1` |

  Shadows exactly as the spec table. Keep `brand-strong/subtle`, `success/warning/danger-strong/
  subtle`, `info`, `sidebar*`, `chart-*` names, re-pointed at the nearest new values. Update the
  file header comments to describe Soft Neutral.
- [ ] **Step 4: Run** the same command — all pass.
- [ ] **Step 5: Commit** `feat(tokens): adopt the Soft Neutral token contract`.

### Task 3: Shared Tailwind theme in `packages/ui`

**Files:**
- Create: `packages/ui/src/styles/theme.css`, `packages/ui/src/styles/theme.test.ts`
- Create (empty markers for later phases): `packages/ui/src/primitives/.gitkeep`,
  `packages/ui/src/patterns/.gitkeep`
- Modify: `packages/ui/package.json`, `packages/ui/AGENTS.md`

**Interfaces:**
- Consumes: Task 2 custom properties.
- Produces: `@fastbuild/ui/theme.css` defining, inside `@theme inline`, `--color-<name>:
  var(--<name>)` for every color token of Task 2 (tones as `--color-tone-blue-bg` etc.),
  `--radius-panel|card|control|pill`, `--radius-sm|md|lg|xl` from `--radius`,
  `--shadow-card|pop|sheet`, `--font-sans`, `--ease-soft`. Utilities later phases use:
  `bg-panel`, `bg-sunken`, `border-stroke`, `rounded-card`, `shadow-pop`,
  `bg-tone-amber-bg text-tone-amber-fg`.

- [ ] **Step 1: Write the failing test** `theme.test.ts` (`node --test`):
  `maps every token`: every color-valued custom property in `packages/tokens/css/tokens.css`
  `:root` has a `--color-<same name>: var(--<same name>)` line in `theme.css`; radii and shadows
  likewise map to `--radius-*` / `--shadow-*`.
- [ ] **Step 2: Run** `cd packages/ui && node --test src/styles/theme.test.ts` — fails (file absent).
- [ ] **Step 3: Write `theme.css`** with the block above and nothing app-specific.
- [ ] **Step 4: Update `package.json`**: add `"test": "node --test src/styles/theme.test.ts"`;
  export `"./theme.css": "./src/styles/theme.css"`; add `peerDependencies`
  `"@ui-sdk/react": "0.1.0-beta.14"`, `"@ui-sdk/core": "0.1.0-beta.14"` and
  `peerDependenciesMeta` marking `sonner`, `vaul`, `react-day-picker`, `recharts` optional (listed
  as optional peers now so later phases only add subpaths).
- [ ] **Step 5: Run** the test — passes. Update `packages/ui/AGENTS.md` ownership with
  `styles/theme.css`, `primitives/`, `patterns/`, and the subpath-import rule.
- [ ] **Step 6: Commit** `feat(ui): add the shared Tailwind theme`.

### Task 4: Wire Admin to the shared contract

**Files:**
- Modify: `apps/admin/pnpm-workspace.yaml`, `apps/admin/package.json`, `apps/admin/Dockerfile`,
  `apps/admin/src/styles/globals.css`, Admin entry (`apps/admin/src/main.tsx`)
- Delete: `apps/admin/src/styles/tokens.css`

**Interfaces:**
- Consumes: `@fastbuild/tokens/tokens.css`, `@fastbuild/ui/theme.css`.

- [ ] **Step 1:** Add `../../packages/ui` to `pnpm-workspace.yaml`; add `"@fastbuild/ui":
  "workspace:*"` and `"@fontsource-variable/inter"` (newest release the workspace's
  `minimumReleaseAge` accepts) to `package.json`; run `pnpm install`.
- [ ] **Step 2:** In the Dockerfile, copy `ui/package.json` and `ui` from the `packages` context next
  to the existing `tokens` lines. Run
  `python3 tools/guards/check-container-supply-chain.py` — passes.
- [ ] **Step 3:** `globals.css` head becomes, in order: `@layer ui-sdk;`, `tailwindcss`,
  `tw-animate-css`, `@fastbuild/tokens/tokens.css`, `@fastbuild/ui/theme.css`, the
  `/* fastbuild:slot admin.theme */` comment, `@source "../../../../packages/ui/src";`,
  `@custom-variant dark`. Remove from Admin's own `@theme inline` every entry `theme.css` now
  provides; keep app-only entries. Delete `styles/tokens.css`; move its theme-color comment for
  `ThemeSync` to `globals.css` if `ThemeSync` reads a variable from it.
- [ ] **Step 4:** Import `@fontsource-variable/inter/wght.css` in `main.tsx`.
- [ ] **Step 5: Verify.** `pnpm lint && pnpm type-check && pnpm vitest run && pnpm build` — the
  static output check and the budget pass; `application JS gzip` not above Task 1's number;
  `CSS total gzip` ≤ 51,200 B.
- [ ] **Step 6: Commit** `feat(admin): consume the shared token contract and theme`.

### Task 5: Wire Web and rename legacy tokens

**Files:**
- Modify: `apps/web/pnpm-workspace.yaml`, `apps/web/package.json`, `apps/web/Dockerfile`,
  `apps/web/src/app/globals.css`, `apps/web/src/themes/index.css`, root layout
  (`apps/web/src/app/layout.tsx`), the 18 files using legacy names
- Delete: `apps/web/src/themes/primitives.css`, `light.css`, `dark.css`
- Create: `tools/guards/check-shared-tokens.py`; Modify: `Makefile` (governance list)

**Interfaces:**
- Consumes: Tasks 2–3. Produces: `check-shared-tokens.py`, extended in Task 7.

- [ ] **Step 1: Write the failing guard** `check-shared-tokens.py`: fails when any file under
  `apps/web/src` contains a legacy utility (regex
  `\b(?:bg|text|border|ring|fill|stroke|from|to|via|outline|divide)-(?:bg-canvas|bg-surface|bg-subtle|surface-[123]|text-main|text-subtle|text-muted|text-on-brand|border-main|border-subtle|border-strong|brand-panel[\w-]*|error(?:-subtle)?|highlight(?:-subtle)?|primary-(?:subtle|strong|deeper)|secondary-(?:subtle|deeper))\b`)
  or `var(--<same names>)`; when `apps/admin/src/styles/tokens.css` exists; or when either app's
  `globals.css` lacks `@fastbuild/ui/theme.css`. Register it in the Makefile beside
  `check-web-ui-primitive-boundary.py`.
- [ ] **Step 2: Run** `python3 tools/guards/check-shared-tokens.py` — fails on Web.
- [ ] **Step 3: Wire** the workspace, `package.json` (`@fastbuild/ui`, `@fontsource-variable/inter`),
  and Dockerfile as in Task 4 Steps 1–2.
- [ ] **Step 4: Rename** with this table (utility prefix kept): `bg-canvas`→`background`,
  `bg-surface`→`card`, `bg-subtle`→`sunken`, `surface-1`→`background`, `surface-2`→`card`,
  `surface-3`→`sunken`, `text-main`→`foreground`, `text-subtle`/`text-muted`→`muted-foreground`,
  `text-on-brand`→`primary-foreground`, `border-main`→`border`, `border-subtle`→`stroke`,
  `border-strong`→`input`, `brand-panel`/`brand-panel-deep`→`primary`,
  `brand-panel-foreground`→`primary-foreground`, `brand-panel-action`→`secondary`,
  `brand-panel-action-foreground`→`secondary-foreground`, `error`→`danger`,
  `error-subtle`→`danger-subtle`, `highlight`→`brand`, `highlight-subtle`→`brand-subtle`,
  `primary-subtle`→`brand-subtle`, `primary-strong`/`primary-deeper`→`brand-strong`,
  `secondary-subtle`→`muted`, `secondary-deeper`→`border`. Example: `text-text-main` →
  `text-foreground`.
- [ ] **Step 5:** `themes/index.css` keeps only `/* fastbuild:slot web.theme */` (and any preset
  import a plugin wrote there). `globals.css` head: `@layer ui-sdk;`, `tailwindcss`,
  `tw-animate-css`, `@fastbuild/tokens/tokens.css`, `@fastbuild/ui/theme.css`,
  `../themes/index.css`, `@source "../../../../packages/ui/src";`, `@custom-variant dark`. Remove
  from Web's `@theme inline` the entries `theme.css` provides and every legacy entry; keep Web's
  custom shadows (`shadow-premium`, `shadow-button*`, `shadow-input*`, `shadow-tooltip`) until
  phase 1 moves their components. Delete the three theme files.
- [ ] **Step 6:** Import `@fontsource-variable/inter/wght.css` in the root layout.
- [ ] **Step 7: Verify.** The guard passes; `cd apps/web && pnpm lint && pnpm type-check &&
  pnpm vitest run && pnpm build` pass with no route growing.
- [ ] **Step 8: Commit** `feat(web): consume the shared token contract and drop legacy tokens`.

### Task 6: Desktop and Desktop (Wails) on the shared theme

**Files:**
- Modify: `apps/desktop/src/styles/globals.css`, `apps/desktop-wails/frontend/src/globals.css`

- [ ] **Step 1:** Import `@fastbuild/ui/theme.css` after the tokens import in each; delete each
  file's own `@theme inline` entries the shared theme provides.
- [ ] **Step 2: Verify.** `make desktop-check` and the Wails frontend `pnpm build` pass; open both
  apps once and compare with the canvas in light and dark.
- [ ] **Step 3: Commit** `feat(desktop): use the shared theme`.

### Task 7: Theme plugins on the new contract

**Files:**
- Modify: `registry/plugins/theme-{midnight,enterprise,warm}/files/apps/web/src/themes/presets/*.css`,
  `.../files/apps/admin/src/styles/themes/*.css`, each `plugin.json` (`version` minor bump,
  `fastbuild` to the release that ships this phase)
- Modify: `tools/guards/check-shared-tokens.py`

**Interfaces:**
- Consumes: Task 2 token names; Task 5 guard.

- [ ] **Step 1: Extend the guard (failing first):** for each plugin preset (Web and Admin), every
  color, radius, and shadow token defined in `tokens.css` `:root` is set in the preset's `:root`
  and `.dark`; no legacy name from Task 5 appears; and WCAG contrast ≥ 4.5 for `foreground` on
  `background`, `muted-foreground` on `background`, `primary-foreground` on `primary`, and each
  tone `fg` on its `bg` (convert OKLCH → linear sRGB → relative luminance; alpha values are
  composited over that mode's `background`). Apply the same contrast check to `tokens.css` itself.
- [ ] **Step 2: Run** — fails for all three plugins.
- [ ] **Step 3: Rewrite each preset** keeping its character (Midnight: navy surfaces, violet
  accent; Enterprise and Warm: their current hues), mapping their existing surface/text/border
  values onto `background/panel/card/sunken`, `foreground/muted-foreground/subtle`,
  `border/stroke`, and choosing tone and gradient values in the plugin's hue family.
- [ ] **Step 4: Verify.** The guard passes; `cd api && go test ./internal/infra/pluginregistry/...`
  and `cd packages/contracts && pnpm check:registry` pass.
- [ ] **Step 5: Commit** `feat(registry): move theme plugins to the Soft Neutral contract`.

### Task 8: Documentation, sync, and phase gate

**Files:**
- Modify: `apps/web/AGENTS.md`, `apps/admin/AGENTS.md`, `docs/scaffold/SCAFFOLD_SURFACES.md`,
  `UPGRADING.md`, `docs/scaffold/plans/shared-ui-package.md` (status line)

- [ ] **Step 1:** Document: tokens and theme come from `@fastbuild/tokens` + `@fastbuild/ui/theme.css`;
  the legacy Web names are gone; `UPGRADING.md` gets the rename table from Task 5 and says custom
  themes must set the new tokens (list them).
- [ ] **Step 2: Run** `make sync`, then `make verify-changed`, then `make agent-check` — all pass
  (ignore only the pre-existing trailing-whitespace findings in
  `apps/desktop-wails/build/windows/`, and say so in the report).
- [ ] **Step 3: Commit** `docs: record the shared token contract`.
