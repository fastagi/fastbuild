import { afterEach, describe, expect, it, vi } from 'vitest';
import { resources } from './resources';

const localeStorageKey = 'fastbuild-spa-locale';
const english = resources['en-US'].translation.navigation.overview;
const chinese = resources['zh-Hans'].translation.navigation.overview;

async function loadI18n() {
  vi.resetModules();
  return import('./index');
}

describe('Admin i18n lifecycle', () => {
  afterEach(() => {
    document.documentElement.lang = '';
  });

  it('starts in the bundled source locale without waiting for another catalog', async () => {
    const { i18n, i18nReady } = await loadI18n();

    expect(i18n.language).toBe('en-US');
    expect(i18n.t('navigation.overview')).toBe(english);
    expect(i18n.hasResourceBundle('zh-Hans', 'translation')).toBe(false);
    await expect(i18nReady).resolves.toBeUndefined();
  });

  it('has the stored locale catalog once the initial load settles', async () => {
    window.localStorage.setItem(localeStorageKey, 'zh-Hans');

    const { i18n, i18nReady } = await loadI18n();
    await i18nReady;

    expect(i18n.language).toBe('zh-Hans');
    expect(document.documentElement.lang).toBe('zh-Hans');
    expect(i18n.t('navigation.overview')).toBe(chinese);
  });

  it('loads a catalog before switching to its locale and persists the choice', async () => {
    const { changeLocale, i18n, i18nReady } = await loadI18n();
    await i18nReady;

    await changeLocale('zh-Hans');

    expect(i18n.t('navigation.overview')).toBe(chinese);
    expect(document.documentElement.lang).toBe('zh-Hans');
    expect(window.localStorage.getItem(localeStorageKey)).toBe('zh-Hans');

    await changeLocale('en-US');

    expect(i18n.t('navigation.overview')).toBe(english);
  });
});
