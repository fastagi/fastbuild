# Enterprise Theme

A calm blue theme for business and internal tools. It restyles both browser shells through design
tokens only, so every existing component, page, and block picks it up without code changes.

```bash
cd api && go run ./cmd/fastbuild plugin:add theme-enterprise
```

| Token area | Change |
|---|---|
| Color | Calm blue primary gradient, brand, info, and focus ring; cool blue-gray surfaces and tones |
| Borders | Opaque, slightly darker borders and inputs for crisp edges |
| Radius | `0.375rem` with 12px panels, 8px cards, 6px controls (default `0.625rem`, 18/14/10px) |
| Density | Tailwind spacing unit `0.24rem` (default `0.25rem`), about 4% denser |
| Material | Less translucent material and crisper card and popover shadows |

It installs two stylesheets and imports them at the theme slots:

- `apps/web/src/themes/presets/enterprise.css`, imported at `web.theme` in `apps/web/src/themes/index.css`
- `apps/admin/src/styles/themes/enterprise.css`, imported at `admin.theme` in `apps/admin/src/styles/globals.css`

Light and dark mode are both covered. The Web and Admin contrast guards (`pnpm lint`) check every
readable pair against WCAG AA 4.5:1. Only one theme can be installed at a time; run
`plugin:remove theme-enterprise` to return to the default tokens.
