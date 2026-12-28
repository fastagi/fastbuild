'use client';

import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';

import { LOCAL_ERROR_HANDLING_META } from '@/config/query-meta';
import { authService } from '@/features/auth/services/auth-service';

export const identitiesQueryKey = ['auth', 'identities'] as const;

/**
 * @hook useIdentities
 * @description Loads the provider accounts connected to the signed-in user's account.
 */
export function useIdentities() {
  return useQuery({
    queryKey: identitiesQueryKey,
    queryFn: () => authService.listIdentities(),
    meta: LOCAL_ERROR_HANDLING_META,
    retry: false,
  });
}

/**
 * @hook useDisconnectIdentity
 * @description Disconnects one provider account and reloads the list.
 */
export function useDisconnectIdentity() {
  const queryClient = useQueryClient();

  return useMutation({
    mutationFn: (id: number) => authService.disconnectIdentity(id),
    meta: LOCAL_ERROR_HANDLING_META,
    retry: false,
    onSuccess: () => queryClient.invalidateQueries({ queryKey: identitiesQueryKey }),
  });
}
