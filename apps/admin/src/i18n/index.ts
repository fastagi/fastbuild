import i18n from 'i18next';
import { initReactI18next } from 'react-i18next';
import { env } from '@/config/env';
import { resolvePreferredLocale, supportedLocales } from './locale';
import type { SupportedLocale } from './resources';
import { enUS, type LocaleResourceShape } from './source';

const localeStorageKey = 'fastbuild-spa-locale';

function resolveInitialLocale(): SupportedLocale {
  const stored = window.localStorage.getItem(localeStorageKey);
  const browserLocales = window.navigator.languages.length
    ? window.navigator.languages
    : [window.navigator.language];
  return resolvePreferredLocale([stored, ...browserLocales], env.DEFAULT_LOCALE);
}

type LocaleMessages = LocaleResourceShape<typeof enUS>['translation'];

/** Loads the catalog of a locale that does not ship with the entry. */
async function loadLocaleMessages(
  locale: Exclude<SupportedLocale, 'en-US'>,
): Promise<LocaleMessages> {
  const { resources } = await import('./resources');
  return resources[locale].translation;
}

/**
 * Makes a locale's messages available before i18next switches to it. A catalog that fails to load
 * leaves the `en-US` fallback in place rather than blocking the console.
 */
async function ensureLocaleMessages(locale: SupportedLocale): Promise<void> {
  if (locale === 'en-US' || i18n.hasResourceBundle(locale, 'translation')) {
    return;
  }
  try {
    i18n.addResourceBundle(locale, 'translation', await loadLocaleMessages(locale));
  } catch {
    // The fallback locale stays active; the next locale change retries the load.
  }
}

const initialLocale = resolveInitialLocale();

void i18n.use(initReactI18next).init({
  resources: { 'en-US': enUS },
  lng: initialLocale,
  fallbackLng: 'en-US',
  supportedLngs: supportedLocales,
  interpolation: {
    escapeValue: false,
  },
  returnNull: false,
});

document.documentElement.lang = i18n.language;

/**
 * Settles once the initial locale's catalog is available. The entry renders after it so the first
 * paint never shows fallback copy; `en-US` is bundled, so it settles without a request.
 */
export const i18nReady = ensureLocaleMessages(initialLocale);

i18n.on('languageChanged', (locale) => {
  if (supportedLocales.includes(locale as SupportedLocale)) {
    window.localStorage.setItem(localeStorageKey, locale);
    document.documentElement.lang = locale;
  }
});

export async function changeLocale(locale: SupportedLocale) {
  await ensureLocaleMessages(locale);
  await i18n.changeLanguage(locale);
}

export { i18n };
