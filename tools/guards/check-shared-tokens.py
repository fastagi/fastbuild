#!/usr/bin/env python3

"""Keep web-runtime apps on the shared token contract: no legacy Web token names."""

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


def main() -> int:
    failures: list[str] = []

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

    if (ROOT / "apps/admin/src/styles/tokens.css").exists():
        failures.append(
            "apps/admin/src/styles/tokens.css must not exist; import @fastbuild/tokens/tokens.css"
        )

    for relative in GLOBALS:
        path = ROOT / relative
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
