# Admin Console Performance

## Build Budgets

`pnpm build` measures compressed production assets:

| Metric                           |    Budget |
| -------------------------------- | --------: |
| Initial JavaScript gzip          | 174,526 B |
| Application JavaScript gzip      |   300 KiB |
| Optional library JavaScript gzip |    20 KiB |
| Largest JavaScript chunk gzip    | 123,517 B |
| Total CSS gzip                   |    50 KiB |

Initial JavaScript is what every visit downloads before the first render: the
entry and its static imports. Application JavaScript is everything the console
can load: the entry, its static imports, and the lazy chunks of its own source,
such as route pages. Lazy loading therefore lowers the initial figure but not the
application figure; only removing code lowers both. Optional
library JavaScript is a lazy chunk whose module belongs to a dependency, fetched
only when that library opts into a feature at runtime; ui-sdk's touch-sheet
presentation is one, and the console never enables it. The script reads
`dist/.vite/manifest.json` to tell the two apart.

The build also fails when source maps or a server bundle appear. Budget changes
must include before/after production measurements and a clear user-facing
reason.

The application/optional split replaced a single total-JavaScript budget when the
console moved from Radix to ui-sdk. Measured gzip: Radix total 290,665 B;
ui-sdk with a native Select 297,807 B of application JavaScript plus 13,388 B for
the sheet chunk the console never fetches (311,195 B total). Counting that chunk
against the application budget would have rejected code no user downloads.

### Initial-load reduction

Measured gzip before and after moving optional code out of the entry and
replacing the classic Zod build:

| Metric                 |    Before |     After |    Change |
| ---------------------- | --------: | --------: | --------: |
| Initial JavaScript     | 188,160 B | 158,660 B | -29,500 B |
| Application JavaScript | 301,815 B | 287,888 B | -13,927 B |
| Largest chunk          | 125,660 B | 112,288 B | -13,372 B |

- Schemas import `zod/mini` instead of `zod`. The classic build attaches every
  method, including JSON Schema export, to each schema and cannot be
  tree-shaken; the functional build keeps only what the console calls. Zod went
  from about 27 KiB to about 9 KiB gzip, in both figures.
- The toast runtime (sonner) loads after the first render. Sonner replays toasts
  raised before its `Toaster` mounts, so none is lost.
- Only the `en-US` catalog ships in the entry. Another locale loads on demand,
  and the first render waits for it when it is the initial locale, which costs
  that visit one extra request of about 6 KiB.

The initial and largest-chunk budgets are the measured values plus 10%. The
application budget stays at 300 KiB (4.6% below the previous measurement, 6.3%
headroom) because the measurement plus 10% would loosen it. What remains in the
initial load is the runtime every route needs: React DOM (about 57 KiB), TanStack
Router and Query (about 45 KiB), i18next (about 14 KiB), tailwind-merge (about
8 KiB), and Zod for the environment and route search schemas (about 9 KiB).
Reducing the application figure further means replacing one of those libraries
or the ui-sdk popup stack behind dialogs and menus, which is a product decision
rather than a bundling change.

## Implementation Rules

- Keep TanStack Router automatic code splitting enabled.
- Route entries import feature pages; avoid importing all optional features
  through the root layout.
- Use TanStack Query for remote cache behavior instead of duplicate global
  stores.
- Keep provider composition small and stable.
- Prefer native platform APIs and existing dependencies over another runtime
  package.
- Import icons by name and avoid broad barrel imports for large libraries.
- Import schemas from `zod/mini` (`import * as z from 'zod/mini'`) and compose
  checks with `.check(...)`; do not import the classic `zod` entry.
- Keep optional runtime that no first render needs, such as the toaster, behind
  `import()`, and keep non-source locale catalogs out of the entry.
- Treat `index.html` as revalidated and content-hashed assets as immutable.

## Evidence

Build budgets are synthetic engineering evidence, not field Web Vitals.
Production applications should collect LCP, INP, and CLS at the 75th
percentile under an explicit device/reporting policy before making user
performance claims.

Use a bundle analyzer only when a shared dependency or route regression needs
diagnosis. Do not add analyzer runtime to the default production graph.
