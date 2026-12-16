import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { describe, it } from 'node:test';
import {
  BRAND_IDENTIFIER,
  BRAND_MARK_RECTS,
  BRAND_MARK_VIEWBOX,
  BRAND_NAME,
  darkTokens,
  designTokens,
  getRnTheme,
  lightTokens,
  rnDarkTheme,
  rnLightTheme,
} from './index.ts';

describe('@fastbuild/tokens', () => {
  it('exposes the Modular Stack "F" brand geometry', () => {
    assert.equal(BRAND_NAME, 'FastBuild');
    assert.equal(BRAND_IDENTIFIER, 'fastbuild');
    assert.equal(BRAND_MARK_VIEWBOX, '0 0 24 24');
    assert.equal(BRAND_MARK_RECTS.length, 3);
    assert.deepEqual(BRAND_MARK_RECTS[0], { x: 4, y: 3.5, width: 16, height: 4.25, rx: 1.25 });
    assert.deepEqual(BRAND_MARK_RECTS[1], { x: 4, y: 10, width: 11.5, height: 4.25, rx: 1.25 });
    assert.deepEqual(BRAND_MARK_RECTS[2], { x: 4, y: 16.5, width: 5.25, height: 4.25, rx: 1.25 });
  });

  it('uses pure zero-chroma OKLCH neutrals for light and dark surfaces', () => {
    const neutralKeys = ['background', 'foreground', 'card', 'panel', 'sunken', 'secondary', 'muted'] as const;
    for (const key of neutralKeys) {
      assert.match(lightTokens[key], /^oklch\([\d.]+ 0 0( \/ [\d.]+%)?\)$/);
      assert.match(darkTokens[key], /^oklch\([\d.]+ 0 0( \/ [\d.]+%)?\)$/);
    }
    assert.equal(designTokens.colors.light, lightTokens);
    assert.equal(designTokens.colors.dark, darkTokens);
  });

  it('keeps React Native theme keys aligned with semantic color tokens', () => {
    const tokenKeys = Object.keys(lightTokens).sort();
    assert.deepEqual(Object.keys(rnLightTheme.colors).sort(), tokenKeys);
    assert.deepEqual(Object.keys(rnDarkTheme.colors).sort(), tokenKeys);
    assert.equal(getRnTheme('light'), rnLightTheme);
    assert.equal(getRnTheme('dark'), rnDarkTheme);
  });

  it('pins Soft Neutral surfaces', () => {
    assert.equal(lightTokens.background, 'oklch(0.97 0 0)');
    assert.equal(lightTokens.panel, 'oklch(0.991 0 0)');
    assert.equal(lightTokens.card, 'oklch(1 0 0)');
    assert.equal(lightTokens.sunken, 'oklch(0.985 0 0)');
    assert.equal(darkTokens.background, 'oklch(0.155 0 0)');
    assert.equal(darkTokens.panel, 'oklch(0.183 0 0)');
    assert.equal(darkTokens.card, 'oklch(0.214 0 0)');
    assert.equal(darkTokens.sunken, 'oklch(0.24 0 0)');
  });

  it('pins tone pairs and mirrors them in React Native', () => {
    assert.deepEqual(lightTokens.tones.blue, {
      bg: 'oklch(0.955 0.019 255.5)',
      fg: 'oklch(0.501 0.165 258.7)',
    });
    assert.equal(darkTokens.tones.gray.bg, 'oklch(1 0 0 / 7%)');
    for (const name of ['gray', 'blue', 'green', 'amber', 'pink', 'violet', 'red'] as const) {
      assert.deepEqual(Object.keys(rnLightTheme.colors.tones[name]).sort(), ['bg', 'fg']);
      assert.deepEqual(Object.keys(rnDarkTheme.colors.tones[name]).sort(), ['bg', 'fg']);
    }
  });

  const css = readFileSync(new URL('../css/tokens.css', import.meta.url), 'utf8');
  const block = (selector: string): string => {
    const start = css.indexOf(`${selector} {`);
    assert.ok(start >= 0, `missing ${selector} block`);
    return css.slice(start, css.indexOf('\n}', start));
  };
  const names = (body: string): Map<string, string> =>
    new Map([...body.matchAll(/^\s*(--[\w-]+):\s*([^;]+);/gm)].map((m) => [m[1]!, m[2]!.trim()]));

  it('defines every CSS color token in both modes', () => {
    const root = names(block(':root'));
    const dark = names(block('.dark'));
    const colorValued = [...root].filter(([name, v]) => /^(oklch|#|rgb)/.test(v) || (/^var\(--/.test(v) && !/motion|ease|font/.test(name)));
    for (const [name] of colorValued) {
      if (name === '--theme-color') continue;
      assert.ok(dark.has(name), `${name} is missing from .dark`);
    }
    for (const tone of ['gray', 'blue', 'green', 'amber', 'pink', 'violet', 'red']) {
      assert.ok(dark.has(`--tone-${tone}-bg`) && dark.has(`--tone-${tone}-fg`), tone);
    }
  });

  it('keeps tokens.ts values equal to the CSS custom properties', () => {
    const squash = (v: string): string => v.replace(/\s+/g, ' ').trim();
    const kebab = (k: string): string => k.replace(/([A-Z]|\d+)/g, '-$1').toLowerCase();
    for (const [mode, tokens, selector] of [
      ['light', lightTokens, ':root'],
      ['dark', darkTokens, '.dark'],
    ] as const) {
      const props = names(block(selector));
      for (const [key, value] of Object.entries(tokens)) {
        if (key === 'tones') {
          for (const [tone, pair] of Object.entries(value as Record<string, { bg: string; fg: string }>)) {
            for (const part of ['bg', 'fg'] as const) {
              const name = `--tone-${tone}-${part}`;
              assert.equal(squash(pair[part]), squash(props.get(name) ?? ''), `${mode} ${name}`);
            }
          }
          continue;
        }
        const name = `--${kebab(key)}`;
        const css = props.get(name);
        assert.ok(css !== undefined, `${mode} ${name} is missing from CSS`);
        if (/^var\(/.test(css)) continue;
        assert.equal(squash(value as string), squash(css), `${mode} ${name}`);
      }
    }
  });

  it('pins the CJK-safe font stack', () => {
    const font = names(block(':root')).get('--font-sans') ?? '';
    assert.ok(font.startsWith('"Inter Variable", Inter,'), font);
    assert.ok(font.includes('"PingFang SC"') && font.includes('"Microsoft YaHei"'), font);
  });

  it('keeps theme tokens plain unlayered CSS', () => {
    const code = css.replace(/\/\*[\s\S]*?\*\//g, '');
    assert.ok(!code.includes('@layer') && !code.includes('@theme'));
    const root = names(block(':root'));
    assert.equal(root.get('--radius-panel'), '18px');
    assert.equal(root.get('--ease-soft'), 'cubic-bezier(0.22, 1, 0.36, 1)');
  });

  it('keeps all nine sidebar names in both modes', () => {
    const sidebar = ['', '-foreground', '-primary', '-primary-foreground', '-accent', '-accent-foreground', '-border', '-ring', '-muted'];
    const root = names(block(':root'));
    const dark = names(block('.dark'));
    for (const suffix of sidebar) {
      assert.ok(root.has(`--sidebar${suffix}`), `--sidebar${suffix} missing from :root`);
      assert.ok(dark.has(`--sidebar${suffix}`), `--sidebar${suffix} missing from .dark`);
    }
  });
});
