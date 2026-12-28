#!/usr/bin/env python3

"""Keep web-runtime apps on the shared token contract: no legacy Web token names.

It also keeps every registry theme plugin complete, so an installed theme never looks
half-themed. For each theme preset (Web `files/apps/web/src/themes/presets/*.css` and Admin
`files/apps/admin/src/styles/themes/*.css`):

- Every color, radius, and shadow token that `packages/tokens/css/tokens.css` defines on
  `:root` must be set in the preset's `:root`. Tokens whose contract value is only an alias
  (`var(--other)`, such as `--sidebar-primary`) are exempt: they follow the preset's values.
  Font, easing, and motion tokens are optional.
- Of those, every token the contract also sets on `.dark` (all colors and shadows) must be set
  in the preset's `.dark` too. Mode-independent tokens (the radii) may be set on `:root` only.
- No legacy token name (the list below, as a custom property such as `--bg-canvas:`) is set.

Contrast is not checked here: the Web and Admin `check-theme-contrast.mjs` guards layer each
preset on the shared tokens and check its readable pairs.
"""

from __future__ import annotations

import re
import sys
from pathlib import Path


ROOT = Path(__file__).resolve().parents[2]

LEGACY_NAMES = (
    r"bg-canvas|bg-surface|bg-subtle|surface-[123]|text-main|text-subtle|text-muted"
    r"|text-on-brand|border-main|border-subtle|border-strong|brand-panel[\w-]*"
    r"|error(?:-subtle)?|highlight(?:-subtle)?|primary-(?:subtle|strong|deeper)"
    r"|secondary-(?:subtle|deeper)"
)
LEGACY_UTILITY = re.compile(
    r"\b(?:bg|text|border|ring-offset|ring|fill|stroke|from|to|via|outline|divide|shadow|decoration|accent|caret)-(?:"
    + LEGACY_NAMES
    + r")\b"
)
LEGACY_VAR = re.compile(r"var\(--(?:" + LEGACY_NAMES + r")\)")

SOURCE_SUFFIXES = {".ts", ".tsx", ".css", ".tmpl", ".tpl", ".go", ".txt", ".md", ".mdx"}

# Paths that generate or ship Web files. Registry theme presets are rewritten separately.
SCAN_ROOTS = (
    "apps/web/src",
    "api/internal/infra/console/commands/templates",
)
REGISTRY_PLUGINS = "registry/plugins"
REGISTRY_SUBPATH = "files/apps/web"
TOKENS_CSS = "packages/tokens/css/tokens.css"
THEME_PRESET_DIRS = ("files/apps/web/src/themes/presets", "files/apps/admin/src/styles/themes")
LEGACY_PROPERTY = re.compile(r"(?<![\w-])--(?:" + LEGACY_NAMES + r")\s*:")
OPTIONAL_TOKEN = re.compile(r"^(?:font-|ease-|motion-)")
ALIAS_VALUE = re.compile(r"^var\(--[\w-]+\)$")
# The retired green brand; the contract's brand is neutral.
RETIRED_COLORS = ("0.52 0.12 178", "0.68 0.11 178")
GLOBALS = ("apps/web/src/app/globals.css", "apps/admin/src/styles/globals.css")


def scan_files() -> list[Path]:
    files: list[Path] = []
    for relative in SCAN_ROOTS:
        base = ROOT / relative
        if base.exists():
            files.extend(p for p in base.rglob("*") if p.is_file())
    plugins = ROOT / REGISTRY_PLUGINS
    if plugins.exists():
        for plugin in sorted(plugins.iterdir()):
            if plugin.name.startswith("theme-"):
                continue
            base = plugin / REGISTRY_SUBPATH
            if base.exists():
                files.extend(p for p in base.rglob("*") if p.is_file())
    return [p for p in files if p.suffix in SOURCE_SUFFIXES]


def css_blocks(path: Path) -> dict[str, dict[str, str]]:
    """Custom properties per selector (`:root`, `.dark`, ...), merged in source order."""
    source = re.sub(r"/\*.*?\*/", "", path.read_text(encoding="utf-8"), flags=re.S)
    blocks: dict[str, dict[str, str]] = {}
    for selector, body in re.findall(r"([^{}]+)\{([^{}]*)\}", source):
        declarations = blocks.setdefault(selector.strip(), {})
        for name, value in re.findall(r"--([\w-]+)\s*:\s*([^;]+);", body):
            declarations[name] = value.strip()
    return blocks


def theme_presets() -> list[Path]:
    plugins = ROOT / REGISTRY_PLUGINS
    if not plugins.exists():
        return []
    presets: list[Path] = []
    for plugin in sorted(plugins.iterdir()):
        if not plugin.name.startswith("theme-"):
            continue
        for relative in THEME_PRESET_DIRS:
            base = plugin / relative
            if base.exists():
                presets.extend(sorted(base.glob("*.css")))
    return presets


def check_theme_presets(failures: list[str]) -> None:
    contract = css_blocks(ROOT / TOKENS_CSS)
    root, dark = contract.get(":root", {}), contract.get(".dark", {})
    required_root = [
        name
        for name, value in root.items()
        if not OPTIONAL_TOKEN.match(name) and not ALIAS_VALUE.match(value)
    ]
    required_dark = [name for name in required_root if name in dark]
    for preset in theme_presets():
        label = preset.relative_to(ROOT)
        blocks = css_blocks(preset)
        for selector, required in ((":root", required_root), (".dark", required_dark)):
            declared = blocks.get(selector, {})
            missing = [name for name in required if name not in declared]
            if missing:
                failures.append(
                    f"{label}: {selector} misses {len(missing)} shared token(s): "
                    + ", ".join(f"--{name}" for name in missing)
                )
        text = preset.read_text(encoding="utf-8")
        for number, line in enumerate(text.splitlines(), start=1):
            for match in LEGACY_PROPERTY.finditer(line):
                failures.append(f"{label}:{number}: legacy token {match.group(0).rstrip(': ')!r}")


def main() -> int:
    failures: list[str] = []

    check_theme_presets(failures)

    for path in scan_files():
        try:
            lines = path.read_text(encoding="utf-8").splitlines()
        except UnicodeDecodeError:
            continue
        for number, line in enumerate(lines, start=1):
            for pattern in (LEGACY_UTILITY, LEGACY_VAR):
                for match in pattern.finditer(line):
                    failures.append(
                        f"{path.relative_to(ROOT)}:{number}: legacy token {match.group(0)!r}"
                    )

    tokens_css = ROOT / TOKENS_CSS
    if tokens_css.exists():
        tokens_source = tokens_css.read_text(encoding="utf-8")
        for retired in RETIRED_COLORS:
            if retired in tokens_source:
                failures.append(f"{TOKENS_CSS}: retired color {retired!r} must not return")

    if (ROOT / "apps/admin/src/styles/tokens.css").exists():
        failures.append(
            "apps/admin/src/styles/tokens.css must not exist; import @fastbuild/tokens/tokens.css"
        )

    for relative in GLOBALS:
        path = ROOT / relative
        # An app is removable: skip its check when the whole app directory is gone.
        if not (ROOT / Path(relative).parents[2]).is_dir():
            continue
        if not path.exists():
            failures.append(f"{relative} is missing")
        elif "@fastbuild/ui/theme.css" not in path.read_text(encoding="utf-8"):
            failures.append(f"{relative} must import @fastbuild/ui/theme.css")

    require = ROOT / "Makefile"
    if "check-shared-tokens.py" not in require.read_text(encoding="utf-8"):
        failures.append("Makefile governance must run check-shared-tokens.py")

    if failures:
        print("Shared token check failed:", file=sys.stderr)
        for failure in failures:
            print(f"  {failure}", file=sys.stderr)
        return 1

    print("Shared token check passed.")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
