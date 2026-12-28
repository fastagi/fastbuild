'use client';

import { useEffect, useEffectEvent } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';

import { LOCAL_ERROR_HANDLING_META } from '@/config/query-meta';
import { useCompleteLogin } from '@/features/auth/hooks/use-auth';
import { authService } from '@/features/auth/services/auth-service';
import type { PasskeyAssertion } from '@/features/auth/types';
import {
  createPasskey,
  isPasskeyAutofillSupported,
  isPasskeySupported,
  promptForPasskey,
  waitForAutofilledPasskey,
} from '@/features/auth/utils/passkey-ceremony';

export const passkeyStatusQueryKey = ['auth', 'passkeys', 'status'] as const;
export const passkeysQueryKey = ['auth', 'passkeys', 'list'] as const;

const AUTOFILL_REFRESH_MARGIN_SECONDS = 30;

/**
 * @hook usePasskeysAvailable
 * @description Tells whether both the deployment and this browser support passkeys. It is false
 * until the deployment has answered, so server and first client render agree.
 */
export function usePasskeysAvailable(): boolean {
  const status = useQuery({
    queryKey: passkeyStatusQueryKey,
    queryFn: () => authService.getPasskeyStatus(),
    meta: LOCAL_ERROR_HANDLING_META,
    retry: false,
    staleTime: Infinity,
  });
  return status.data?.enabled === true && isPasskeySupported();
}

/**
 * @hook usePasskeyLogin
 * @description Signs in with a passkey the user picked from autofill, or prompts for one.
 */
export function usePasskeyLogin() {
  const completeLogin = useCompleteLogin();

  return useMutation({
    mutationFn: async (picked: PasskeyAssertion | undefined) =>
      authService.loginWithPasskey(
        picked ?? (await promptForPasskey(() => authService.beginPasskeyLogin()))
      ),
    meta: LOCAL_ERROR_HANDLING_META,
    retry: false,
    onSuccess: completeLogin,
  });
}

/**
 * @hook usePasskeyAutofill
 * @description While active, offers passkeys in the autofill list of an input whose autocomplete
 * includes "webauthn". The challenge is replaced before it expires, only while the page is visible.
 * A prompt ends the offer, so a new `attempt` value starts it again.
 * It never reports its own failures: the user did not ask for anything yet.
 */
export function usePasskeyAutofill(
  active: boolean,
  attempt: number,
  onPicked: (assertion: PasskeyAssertion) => void
) {
  const handlePicked = useEffectEvent(onPicked);

  useEffect(() => {
    if (!active) return;
    const lifetime = new AbortController();
    void offerPasskeys(lifetime.signal)
      .then(assertion => {
        if (assertion && !lifetime.signal.aborted) handlePicked(assertion);
      })
      .catch(() => undefined);
    return () => lifetime.abort();
  }, [active, attempt]);
}

async function offerPasskeys(signal: AbortSignal): Promise<PasskeyAssertion | null> {
  if (!(await isPasskeyAutofillSupported())) return null;
  while (!signal.aborted) {
    await untilVisible(signal);
    if (signal.aborted) return null;
    const options = await authService.beginPasskeyLogin();
    const round = new AbortController();
    const endRound = () => round.abort();
    signal.addEventListener('abort', endRound, { once: true });
    if (signal.aborted) return null;
    let expired = false;
    const timer = setTimeout(
      () => {
        expired = true;
        endRound();
      },
      Math.max(options.expires_in - AUTOFILL_REFRESH_MARGIN_SECONDS, 15) * 1_000
    );
    try {
      return await waitForAutofilledPasskey(options, round.signal);
    } catch (error) {
      if (!expired) throw error;
    } finally {
      clearTimeout(timer);
      signal.removeEventListener('abort', endRound);
    }
  }
  return null;
}

function untilVisible(signal: AbortSignal): Promise<void> {
  if (document.visibilityState === 'visible') return Promise.resolve();
  return new Promise(resolve => {
    const settle = () => {
      if (document.visibilityState !== 'visible' && !signal.aborted) return;
      document.removeEventListener('visibilitychange', settle);
      signal.removeEventListener('abort', settle);
      resolve();
    };
    document.addEventListener('visibilitychange', settle);
    signal.addEventListener('abort', settle);
  });
}

/**
 * @hook usePasskeys
 * @description Loads the signed-in user's own passkeys.
 */
export function usePasskeys(enabled: boolean) {
  return useQuery({
    queryKey: passkeysQueryKey,
    queryFn: () => authService.listPasskeys(),
    enabled,
    meta: LOCAL_ERROR_HANDLING_META,
    retry: false,
  });
}

/**
 * @hook useAddPasskey
 * @description Creates a passkey on this device. `begin` starts the registration, so the caller can
 * confirm the user's identity around that step alone.
 */
export function useAddPasskey() {
  const queryClient = useQueryClient();

  return useMutation({
    mutationFn: async (begin: () => ReturnType<typeof authService.beginPasskeyRegistration>) => {
      const options = await begin();
      const credential = await createPasskey(options.public_key);
      return authService.createPasskey({ challenge_token: options.challenge_token, credential });
    },
    meta: LOCAL_ERROR_HANDLING_META,
    retry: false,
    onSuccess: () => queryClient.invalidateQueries({ queryKey: passkeysQueryKey }),
  });
}

/**
 * @hook useRenamePasskey
 * @description Renames one of the user's passkeys and reloads the list.
 */
export function useRenamePasskey() {
  const queryClient = useQueryClient();

  return useMutation({
    mutationFn: ({ id, name }: { id: number; name: string }) => authService.renamePasskey(id, name),
    meta: LOCAL_ERROR_HANDLING_META,
    retry: false,
    onSettled: () => queryClient.invalidateQueries({ queryKey: passkeysQueryKey }),
  });
}

/**
 * @hook useDeletePasskey
 * @description Deletes one of the user's passkeys and reloads the list.
 */
export function useDeletePasskey() {
  const queryClient = useQueryClient();

  return useMutation({
    mutationFn: (id: number) => authService.deletePasskey(id),
    meta: LOCAL_ERROR_HANDLING_META,
    retry: false,
    onSuccess: () => queryClient.invalidateQueries({ queryKey: passkeysQueryKey }),
  });
}
