'use client';

import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';

import { LOCAL_ERROR_HANDLING_META } from '@/config/query-meta';
import { authService } from '@/features/auth/services/auth-service';

export const accountSessionsQueryKey = ['auth', 'sessions'] as const;

/**
 * @hook useAccountSessions
 * @description Loads the signed-in user's own active sessions.
 */
export function useAccountSessions() {
  return useQuery({
    queryKey: accountSessionsQueryKey,
    queryFn: () => authService.listSessions(),
    meta: LOCAL_ERROR_HANDLING_META,
    retry: false,
  });
}

/**
 * @hook useRevokeAccountSession
 * @description Ends one of the user's sessions and reloads the list.
 */
export function useRevokeAccountSession() {
  const queryClient = useQueryClient();

  return useMutation({
    mutationFn: (sessionId: string) => authService.revokeSession(sessionId),
    meta: LOCAL_ERROR_HANDLING_META,
    retry: false,
    onSettled: () => queryClient.invalidateQueries({ queryKey: accountSessionsQueryKey }),
  });
}

/**
 * @hook useRevokeOtherAccountSessions
 * @description Ends every session except the current one and reloads the list.
 */
export function useRevokeOtherAccountSessions() {
  const queryClient = useQueryClient();

  return useMutation({
    mutationFn: () => authService.revokeOtherSessions(),
    meta: LOCAL_ERROR_HANDLING_META,
    retry: false,
    onSuccess: () => queryClient.invalidateQueries({ queryKey: accountSessionsQueryKey }),
  });
}
