import * as z from 'zod/mini';

const publicPathOrUrl = z.string().check(
  z.minLength(1),
  z.refine(
    (value) => {
      if (value.startsWith('/') && !value.startsWith('//')) {
        return true;
      }
      try {
        const url = new URL(value);
        return (
          url.protocol === 'https:' || (url.protocol === 'http:' && url.hostname === 'localhost')
        );
      } catch {
        return false;
      }
    },
    {
      message: 'must be a root-relative path, HTTPS URL, or localhost HTTP URL',
    },
  ),
);

const integerFromString = (fallback: number, minimum: number, maximum: number) =>
  z.pipe(
    z.transform((value) => (value === undefined || value === '' ? fallback : Number(value))),
    z.int().check(z.minimum(minimum), z.maximum(maximum)),
  );

// Optional features mirror API optional starters and are selected at build time.
const optionalFeatureNames = ['operator', 'organization', 'webhook', 'notification'] as const;
export type OptionalFeature = (typeof optionalFeatureNames)[number];

const optionalFeatures = z.pipe(
  z.string(),
  z.transform((value: string, context) => {
    const names = value
      .split(',')
      .map((name) => name.trim())
      .filter(Boolean);
    const unknown = names.filter(
      (name) => !(optionalFeatureNames as readonly string[]).includes(name),
    );
    if (unknown.length > 0) {
      context.issues.push({
        code: 'custom',
        input: value,
        message: `unknown optional features: ${unknown.join(', ')}`,
      });
      return z.NEVER;
    }
    return [...new Set(names)] as OptionalFeature[];
  }),
);

const envSchema = z.object({
  APP_NAME: z.string().check(z.trim(), z.minLength(1), z.maxLength(60)),
  API_BASE_URL: publicPathOrUrl,
  API_TIMEOUT_MS: integerFromString(8_000, 1_000, 30_000),
  API_MAX_RESPONSE_BYTES: integerFromString(1_048_576, 16_384, 5_242_880),
  DEFAULT_LOCALE: z.enum(['en-US', 'zh-Hans']),
  OPTIONAL_FEATURES: optionalFeatures,
});

const parsed = envSchema.safeParse({
  APP_NAME: import.meta.env.VITE_APP_NAME || 'FastBuild',
  API_BASE_URL: import.meta.env.VITE_API_BASE_URL || '/api',
  API_TIMEOUT_MS: import.meta.env.VITE_API_TIMEOUT_MS,
  API_MAX_RESPONSE_BYTES: import.meta.env.VITE_API_MAX_RESPONSE_BYTES,
  DEFAULT_LOCALE: import.meta.env.VITE_DEFAULT_LOCALE || 'en-US',
  OPTIONAL_FEATURES: import.meta.env.VITE_OPTIONAL_FEATURES || '',
});

if (!parsed.success) {
  const fields = parsed.error.issues.map((issue) => issue.path.join('.')).join(', ');
  throw new Error(`Invalid public Admin environment: ${fields}`);
}

export const env = Object.freeze(parsed.data);

export function isFeatureEnabled(feature: OptionalFeature): boolean {
  return env.OPTIONAL_FEATURES.includes(feature);
}

/** Operator screens for another starter need the operator session and that starter's feature. */
export function isOperatorFeatureEnabled(feature: Exclude<OptionalFeature, 'operator'>): boolean {
  return isFeatureEnabled('operator') && isFeatureEnabled(feature);
}
