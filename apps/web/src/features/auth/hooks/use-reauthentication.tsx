'use client';

import { useCallback, useEffect, useRef, useState, type ReactNode } from 'react';

import { ReauthenticationDialog } from '@/features/auth/components/reauthentication-dialog';
import { getAuthErrorCode } from '@/features/auth/utils/auth-failure';
import { ApiErrorCode } from '@/http/codes';

/** Rejects an action whose user closed the confirmation instead of completing it. */
export class ReauthenticationCancelledError extends Error {
  constructor() {
    super('Identity confirmation was cancelled');
    this.name = 'ReauthenticationCancelledError';
  }
}

/**
 * @hook useReauthentication
 * @description Runs a sensitive action and, when the API answers AUTH.REAUTHENTICATION_REQUIRED,
 * asks the user to confirm their identity and repeats the action once. Render `dialog` beside the
 * surface that starts the action. A closed dialog rejects with ReauthenticationCancelledError.
 */
export function useReauthentication(): {
  dialog: ReactNode;
  run: <T>(action: () => Promise<T>) => Promise<T>;
} {
  const [open, setOpen] = useState(false);
  const pending = useRef<((confirmed: boolean) => void) | null>(null);

  const settle = useCallback((confirmed: boolean) => {
    setOpen(false);
    pending.current?.(confirmed);
    pending.current = null;
  }, []);

  useEffect(
    () => () => {
      pending.current?.(false);
      pending.current = null;
    },
    []
  );

  const run = useCallback(async <T,>(action: () => Promise<T>): Promise<T> => {
    try {
      return await action();
    } catch (error) {
      if (getAuthErrorCode(error) !== ApiErrorCode.AUTH_REAUTHENTICATION_REQUIRED) {
        throw error;
      }
    }

    const confirmed = await new Promise<boolean>(resolve => {
      pending.current?.(false);
      pending.current = resolve;
      setOpen(true);
    });
    if (!confirmed) {
      throw new ReauthenticationCancelledError();
    }
    return action();
  }, []);

  return {
    dialog: open ? (
      <ReauthenticationDialog onConfirmed={() => settle(true)} onCancel={() => settle(false)} />
    ) : null,
    run,
  };
}
