import { normalizeApiError } from '@fastbuild/core';
import { hasMessage, t } from '@/i18n';

/** Reads the stable code that the Go side puts in the error's cause. */
export function errorCode(error: unknown): string {
  return normalizeApiError(error instanceof Error ? error.cause : undefined).errorCode;
}

/** Returns text for the user. Unknown codes fall back to the generic message. */
export function errorMessage(error: unknown): string {
  const key = `error.${errorCode(error)}`;
  return hasMessage(key) ? t(key) : t('error.COMMON.INTERNAL');
}
