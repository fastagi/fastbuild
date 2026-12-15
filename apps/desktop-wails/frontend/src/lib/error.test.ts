import { expect, test } from 'vitest';
import { t } from '@/i18n';
import { errorCode, errorMessage } from './error.ts';

const failure = (code: string) => new Error('raw detail', { cause: { error_code: code } });

test('reads the code from the cause', () => {
  expect(errorCode(failure('SECRET.NOT_FOUND'))).toBe('SECRET.NOT_FOUND');
});

test('never shows raw details', () => {
  expect(errorMessage(failure('SECRET.NOT_FOUND'))).toBe(t('error.SECRET.NOT_FOUND'));
  for (const error of [failure('SOMETHING.NEW'), new Error('boom'), 'boom', undefined]) {
    expect(errorMessage(error)).toBe(t('error.COMMON.INTERNAL'));
  }
});
