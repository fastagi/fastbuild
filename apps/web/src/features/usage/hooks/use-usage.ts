'use client';

import { useQuery } from '@tanstack/react-query';

import { usageService } from '@/features/usage/services/usage-service';
import { usageKeys } from '@/features/usage/query-keys';

export { usageKeys };

export function useUserUsage() {
  return useQuery({
    queryKey: usageKeys.user(),
    queryFn: () => usageService.user(),
    staleTime: 30_000,
  });
}

export function useOrganizationUsage(organizationId: number) {
  return useQuery({
    queryKey: usageKeys.organization(organizationId),
    queryFn: () => usageService.organization(organizationId),
    enabled: Number.isSafeInteger(organizationId) && organizationId > 0,
    staleTime: 30_000,
  });
}
