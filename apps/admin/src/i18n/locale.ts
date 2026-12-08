import type { SupportedLocale } from './resources';

// Listed by hand so resolving a locale never loads a message catalog. The mapped type fails
// type-check when a locale is added to or removed from `resources` without updating this list.
const localeIds: { [Locale in SupportedLocale]: Locale } = {
  'en-US': 'en-US',
  'zh-Hans': 'zh-Hans',
};

export const supportedLocales = Object.values(localeIds);

export function isSupportedLocale(value: unknown): value is SupportedLocale {
  return typeof value === 'string' && supportedLocales.includes(value as SupportedLocale);
}

export function normalizeLocale(value: string | null | undefined): SupportedLocale | undefined {
  if (!value) {
    return undefined;
  }

  if (isSupportedLocale(value)) {
    return value;
  }

  const normalized = value.toLowerCase();
  if (normalized.startsWith('zh')) {
    return 'zh-Hans';
  }
  if (normalized.startsWith('en')) {
    return 'en-US';
  }

  return undefined;
}

export function resolvePreferredLocale(
  candidates: readonly (string | null | undefined)[],
  fallback: SupportedLocale,
): SupportedLocale {
  for (const candidate of candidates) {
    const locale = normalizeLocale(candidate);
    if (locale) {
      return locale;
    }
  }

  return fallback;
}
