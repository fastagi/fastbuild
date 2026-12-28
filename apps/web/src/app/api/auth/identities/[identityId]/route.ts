import { apiNotFoundResponse } from '@/app/api/_shared/error-response';
import { resolveAuthRoute } from '@/app/api/_shared/auth-route';
import { guardSameOriginMutation } from '@/app/api/_shared/mock-bff';
import { privateAuthResponse } from '@/features/auth/server/auth-response';
import { requireRecentMockAuthentication } from '@/features/auth/server/mock-account-session';
import { requireMockUser } from '@/features/auth/server/passkey-route';
import { forwardAuthenticatedGoApi } from '@/server/api-adapter/authenticated-route';

const identityIdPattern = /^[1-9]\d{0,15}$/;

export const runtime = 'nodejs';

interface RouteContext {
  params: Promise<{ identityId: string }>;
}

export async function DELETE(request: Request, context: RouteContext) {
  const { identityId } = await context.params;
  return privateAuthResponse(await handleDisconnect(request, identityId));
}

async function handleDisconnect(request: Request, identityId: string) {
  const resolution = resolveAuthRoute();
  if (!resolution.available) return resolution.response;

  const sameOriginGuard = guardSameOriginMutation(request);
  if (sameOriginGuard) return sameOriginGuard;
  if (!identityIdPattern.test(identityId)) return apiNotFoundResponse('Identity not found');
  if (resolution.backend === 'go-api') {
    return forwardAuthenticatedGoApi(request, {
      method: 'DELETE',
      path: `auth/identities/${identityId}`,
    });
  }

  const session = await requireMockUser();
  if (!session.ok) return session.response;
  const recentAuthenticationGuard = await requireRecentMockAuthentication(session.user.id);
  return recentAuthenticationGuard ?? apiNotFoundResponse('Identity not found');
}
