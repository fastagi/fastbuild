# Warm Theme

A content-first theme for documentation, knowledge bases, blogs, and communities. It restyles both
browser shells through design tokens only, so every existing component, page, and block picks it
up without code changes.

```bash
cd api && go run ./cmd/fastbuild plugin:add theme-warm
```

| Token area | Change |
|---|---|
| Color | Warm paper neutrals, ink-like text, terracotta primary gradient, brand, and focus ring |
| Borders | Soft, warm borders that recede behind content |
| Radius | `0.75rem` with 20px panels, 16px cards, 12px controls (default `0.625rem`, 18/14/10px) |
| Tones | Warm gray, amber, and red tone washes that sit on paper surfaces |

It installs two stylesheets and imports them at the theme slots:

- `apps/web/src/themes/presets/warm.css`, imported at `web.theme` in `apps/web/src/themes/index.css`
- `apps/admin/src/styles/themes/warm.css`, imported at `admin.theme` in `apps/admin/src/styles/globals.css`

Light and dark mode are both covered. The Web and Admin contrast guards (`pnpm lint`) check every
readable pair against WCAG AA 4.5:1. Only one theme can be installed at a time; run
`plugin:remove theme-warm` to return to the default tokens.
