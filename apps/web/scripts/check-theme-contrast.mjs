// Web theme contrast guard.
//
// Resolves the design tokens the way the browser cascades them: every stylesheet imported by
// src/app/globals.css (including the shared @fastbuild/tokens/tokens.css contract and, through
// src/themes/index.css, any theme preset), in order, where :root applies in both modes and .dark
// only in dark mode. Translucent tokens are composited over their surface before measuring.
// Readable text/surface pairs must meet WCAG AA 4.5:1 and focus rings 3:1 in light and dark mode.
// When the repository registry is present, every registry theme's Web preset is also layered on the
// core tokens and checked, so a theme plugin cannot ship unreadable pairs or leak light values into
// dark mode.
import { existsSync, readFileSync, readdirSync } from 'node:fs';
import { dirname, join, relative, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

import { converter, parse, wcagContrast } from 'culori';

const webRoot = resolve(dirname(fileURLToPath(import.meta.url)), '..');
const globalsFile = join(webRoot, 'src/app/globals.css');
const themeRoot = join(webRoot, 'src/themes');
const presetRoot = join(themeRoot, 'presets');
const sourceRoot = join(webRoot, 'src');
const registryPlugins = resolve(webRoot, '../../registry/plugins');
const minimumTextContrast = 4.5;

const checks = [
  ['foreground', 'background'],
  ['card-foreground', 'card'],
  ['popover-foreground', 'popover'],
  ['primary-foreground', 'primary'],
  ['secondary-foreground', 'secondary'],
  ['accent-foreground', 'accent'],
  ['foreground', 'card'],
  ['muted-foreground', 'background'],
  ['muted-foreground', 'card'],
  ['muted-foreground', 'sunken'],
  ['muted-foreground', 'muted'],
  ['danger', 'background'],
  ['danger', 'card'],
  ['danger', 'sunken'],
  ['success-strong', 'background'],
  ['success-strong', 'card'],
  ['success-strong', 'sunken'],
  ['warning-strong', 'background'],
  ['warning-strong', 'card'],
  ['warning-strong', 'sunken'],
  ['info', 'background'],
  ['info', 'card'],
  ['info', 'sunken'],
  ['destructive-foreground', 'destructive'],
  ['primary', 'background'],
  ['brand-strong', 'background'],
  // Primary buttons paint a gradient between these stops; tone badges pair fg on bg.
  ['primary-foreground', 'primary-from'],
  ['primary-foreground', 'primary-to'],
  ...['gray', 'blue', 'green', 'amber', 'pink', 'violet', 'red'].map(tone => [
    `tone-${tone}-fg`,
    `tone-${tone}-bg`,
  ]),
];

// Text drawn at reduced opacity on a surface that also carries a translucent wash of the same
// foreground, as the brand panels do. The blended result must still meet the text minimum.
const blendedChecks = [
  // Panel copy over the blurred glow orb.
  { foreground: 'primary-foreground', textAlpha: 0.85, washAlpha: 0.1, background: 'primary' },
  // Auth feature tile over the glow orb.
  { foreground: 'primary-foreground', textAlpha: 1, washAlpha: 0.2, background: 'primary' },
];

// Focus indicators and panel controls are non-text: WCAG 1.4.11 asks for 3:1 against what they touch.
const minimumNonTextContrast = 3;
const nonTextChecks = [
  ['ring', 'background'],
  ['ring', 'card'],
  ['ring', 'popover'],
  ['ring', 'sunken'],
  ['ring', 'secondary'],
  ['ring', 'muted'],
  ['ring', 'accent'],
  ['secondary', 'primary'],
];

// Fill states must be distinguishable from the surface they sit on. A menu highlight or a skeleton
// that resolves to its surface color simply disappears.
const minimumFillSeparation = 1.05;
const separationChecks = [
  ['accent', 'popover'],
  ['accent', 'card'],
  ['muted', 'card'],
  ['muted', 'popover'],
  ['secondary', 'card'],
];

function stripComments(source) {
  return source.replace(/\/\*[\s\S]*?\*\//g, '');
}

// Returns the stylesheet's rule blocks in source order: [{ selector, declarations }].
function readBlocks(file) {
  const source = stripComments(readFileSync(file, 'utf8'));
  const blocks = [];
  for (const match of source.matchAll(/([^{}]+)\{([^{}]*)\}/g)) {
    const declarations = new Map();
    for (const declaration of match[2].matchAll(/--([a-z0-9-]+)\s*:\s*([^;]+);/gi)) {
      declarations.set(declaration[1], declaration[2].trim());
    }
    blocks.push({ selector: match[1].trim(), declarations });
  }
  return blocks;
}

// Stylesheets a stylesheet pulls in, in cascade order (imports precede the importer's own rules):
// local files, followed recursively, plus the shared token contract (@fastbuild/tokens/tokens.css).
// Other package imports declare no tokens and are skipped.
const sharedTokens = resolve(webRoot, '../../packages/tokens/css/tokens.css');
function importChain(file) {
  const source = stripComments(readFileSync(file, 'utf8'));
  const chain = [];
  for (const match of source.matchAll(/@import\s+['"]([^'"]+)['"]/g)) {
    if (match[1].startsWith('.')) {
      chain.push(...importChain(resolve(dirname(file), match[1])));
    } else if (match[1] === '@fastbuild/tokens/tokens.css') {
      chain.push(sharedTokens);
    }
  }
  return [...chain, file];
}

// Token values for one mode after the cascade of the given stylesheets.
function cascade(files, mode) {
  const tokens = new Map();
  for (const file of files) {
    for (const { selector, declarations } of readBlocks(file)) {
      if (selector === ':root' || (mode === 'dark' && selector === '.dark')) {
        for (const [name, value] of declarations) {
          tokens.set(name, value);
        }
      }
    }
  }
  return tokens;
}

function parseToken(token, tokens, seen = new Set()) {
  if (seen.has(token)) {
    throw new Error(`Circular color token: --${token}`);
  }

  const value = tokens.get(token);
  if (!value) {
    throw new Error(`Unknown color token: --${token}`);
  }

  const reference = /^var\(--([a-z0-9-]+)\)$/i.exec(value)?.[1];
  if (reference) {
    return parseToken(reference, tokens, new Set([...seen, token]));
  }

  const color = parse(value);
  if (!color) {
    throw new Error(`Unsupported color value for --${token}: ${value}`);
  }

  return color;
}

const failures = [];
let checked = 0;

const toRgb = converter('rgb');

// Composites a translucent color over an opaque one in gamma-encoded sRGB, as browsers paint by default.
function blend(color, alpha, base) {
  const top = toRgb(color);
  const bottom = toRgb(base);
  const channel = name => top[name] * alpha + bottom[name] * (1 - alpha);
  return { mode: 'rgb', r: channel('r'), g: channel('g'), b: channel('b') };
}

// Opaque color of a token: a translucent token is composited over the backdrop.
function resolveColor(token, tokens, backdrop) {
  const color = parseToken(token, tokens);
  return color.alpha !== undefined && color.alpha < 1 ? blend(color, color.alpha, backdrop) : color;
}

// The page background is the final backdrop for translucent surfaces; a translucent foreground is
// composited over its pair's (already composited) surface.
function contrastOf(foreground, background, tokens) {
  const page = resolveColor('background', tokens, { mode: 'rgb', r: 1, g: 1, b: 1 });
  const surface = resolveColor(background, tokens, page);
  return wcagContrast(resolveColor(foreground, tokens, surface), surface);
}

function checkLayers(label, files) {
  for (const mode of ['light', 'dark']) {
    const tokens = cascade(files, mode);
    const measure = (description, minimum, compare) => {
      checked += 1;
      try {
        const ratio = compare();
        if (ratio < minimum) {
          failures.push(
            `${label} ${mode}: ${description} is ${ratio.toFixed(2)}:1, needs ${minimum}:1`
          );
        }
      } catch (error) {
        failures.push(`${label} ${mode}: ${error.message}`);
      }
    };
    const pair = (foreground, background, minimum) =>
      measure(`--${foreground} on --${background}`, minimum, () =>
        contrastOf(foreground, background, tokens)
      );

    for (const [foreground, background] of checks) {
      pair(foreground, background, minimumTextContrast);
    }
    for (const [foreground, background] of nonTextChecks) {
      pair(foreground, background, minimumNonTextContrast);
    }
    for (const [fill, surface] of separationChecks) {
      pair(fill, surface, minimumFillSeparation);
    }
    for (const { foreground, textAlpha, washAlpha, background } of blendedChecks) {
      measure(
        `--${foreground} at ${textAlpha} on --${background} under a ${washAlpha} wash`,
        minimumTextContrast,
        () => {
          const page = resolveColor('background', tokens, { mode: 'rgb', r: 1, g: 1, b: 1 });
          const text = resolveColor(foreground, tokens, page);
          const surface = blend(text, washAlpha, resolveColor(background, tokens, page));
          return wcagContrast(blend(text, textAlpha, surface), surface);
        }
      );
    }
  }
}

// A preset that overrides a token on :root must override it on .dark too when the core tokens
// give it a dark value; otherwise the preset's light value, imported later, wins in dark mode.
function checkPresetShape(label, presetFile, coreFiles) {
  const coreDark = new Set(
    coreFiles.flatMap(file =>
      readBlocks(file)
        .filter(block => block.selector === '.dark')
        .flatMap(block => [...block.declarations.keys()])
    )
  );
  const blocks = readBlocks(presetFile);
  for (const block of blocks) {
    if (block.selector !== ':root' && block.selector !== '.dark') {
      failures.push(`${label}: only :root and .dark blocks are allowed, found "${block.selector}"`);
    }
  }
  const presetDark = new Set(
    blocks
      .filter(block => block.selector === '.dark')
      .flatMap(block => [...block.declarations.keys()])
  );
  for (const block of blocks.filter(candidate => candidate.selector === ':root')) {
    for (const name of block.declarations.keys()) {
      if (coreDark.has(name) && !presetDark.has(name)) {
        failures.push(
          `${label}: --${name} is set on :root but not on .dark, so it leaks into dark mode`
        );
      }
    }
  }
}

const imported = importChain(globalsFile);
const coreFiles = imported.filter(file => !file.startsWith(presetRoot + '/'));
checkLayers('web', imported);
for (const file of imported.filter(candidate => candidate.startsWith(presetRoot + '/'))) {
  checkPresetShape(relative(webRoot, file), file, coreFiles);
}

let registryThemes = 0;
if (existsSync(registryPlugins)) {
  for (const plugin of readdirSync(registryPlugins).sort()) {
    const presetDirectory = join(registryPlugins, plugin, 'files/apps/web/src/themes/presets');
    if (!existsSync(presetDirectory)) {
      continue;
    }
    for (const name of readdirSync(presetDirectory)
      .filter(file => file.endsWith('.css'))
      .sort()) {
      const presetFile = join(presetDirectory, name);
      const label = relative(resolve(webRoot, '..'), presetFile);
      registryThemes += 1;
      checkPresetShape(label, presetFile, coreFiles);
      checkLayers(label, [...coreFiles, presetFile]);
    }
  }
}

function sourceFiles(directory) {
  return readdirSync(directory, { withFileTypes: true }).flatMap(entry => {
    const path = resolve(directory, entry.name);
    if (entry.isDirectory()) {
      if (entry.name === 'test') {
        return [];
      }
      return sourceFiles(path);
    }
    return /\.(ts|tsx)$/.test(entry.name) ? [path] : [];
  });
}

for (const file of sourceFiles(sourceRoot)) {
  const source = readFileSync(file, 'utf8');
  for (const match of source.matchAll(/text-destructive/g)) {
    const line = source.slice(0, match.index).split('\n').length;
    failures.push(
      `${relative(webRoot, file)}:${line}: use text-danger for readable copy; destructive is a surface/border token`
    );
  }
}

if (failures.length > 0) {
  console.error(`Theme contrast guard failed:\n${failures.map(failure => `- ${failure}`).join('\n')}`);
  process.exit(1);
}

console.log(
  `Theme contrast guard passed: ${checked} checks (text ${minimumTextContrast}:1, focus rings and controls ${minimumNonTextContrast}:1, fill separation ${minimumFillSeparation}:1) across the installed tokens and ${registryThemes} registry theme preset(s); readable copy avoids the destructive surface token.`
);
