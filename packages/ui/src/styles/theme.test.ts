import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { test } from "node:test";

const tokens = readFileSync(new URL("../../../tokens/css/tokens.css", import.meta.url), "utf8");
const theme = readFileSync(new URL("./theme.css", import.meta.url), "utf8");

const rootBlock = /:root\s*\{([\s\S]*?)\n\}/.exec(tokens)?.[1] ?? "";
const rootNames = [...rootBlock.matchAll(/^\s*(--[a-z0-9-]+):/gm)].map((m) => m[1]);

const nonColor = new Set(["--radius", "--theme-color", "--font-sans", "--ease-soft", "--motion-response", "--motion-curve"]);
const isRadius = (n: string) => n.startsWith("--radius-");
const isShadow = (n: string) => n.startsWith("--shadow-");
const isMaterialShadow = (n: string) => n === "--material-shadow";

test("maps every token", () => {
  assert.ok(rootNames.length > 50, "tokens.css :root should be parsed");
  for (const name of rootNames) {
    if (nonColor.has(name) || isMaterialShadow(name)) continue;
    const key = name.slice(2);
    const expected = isRadius(name) || isShadow(name) ? `${name}: var(${name});` : `--color-${key}: var(${name});`;
    assert.ok(theme.includes(expected), `theme.css is missing "${expected}"`);
  }
  for (const name of ["--radius-sm", "--radius-md", "--radius-lg", "--radius-xl", "--font-sans", "--ease-soft"]) {
    assert.ok(theme.includes(`${name}:`), `theme.css is missing ${name}`);
  }
  assert.ok(theme.includes("@theme inline"));
});
