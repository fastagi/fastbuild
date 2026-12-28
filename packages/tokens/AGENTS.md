# AGENTS.md - @fastbuild/tokens

Platform-neutral design tokens, Modular Stack "F" SVG geometry, CSS variables, and React Native theme.

## Ownership

- `src/tokens.ts`: Soft Neutral OKLCH semantic tokens (zero-chroma surfaces; chroma only in brand, status, tone, ring, and gradient), radii, spacing, motion, typography.
- `src/brand.ts`: Canonical `BRAND_MARK_VIEWBOX` and `BRAND_MARK_RECTS` geometry for Web, Admin, Desktop, and Mobile.
- `src/rn-theme.ts`: Hex/rgba React Native / NativeWind theme mirroring the OKLCH palettes.
- `css/tokens.css`: Soft Neutral contract (unlayered `:root` and `.dark`) for Web, Admin, Desktop, and Desktop (Wails). Pair it with `@fastbuild/ui/theme.css`, the single Tailwind `@theme inline` mapping.

## Rules

1. Stay 100% platform-neutral: never import `react`, `react-dom`, `next/*`, `electron`, or `react-native`.
2. Keep neutral surfaces and text zero-chroma (`oklch(L 0 0)`). Only brand, status, tone, ring, the primary gradient, and the dark borders, input, and switch-off may carry chroma (slight and cool for the neutrals).
3. Run `node --test src/tokens.test.ts` after edits.
