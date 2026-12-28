import { resolveAuthRoute } from '@/app/api/_shared/auth-route';
import { apiSuccessResponse } from '@/app/api/_shared/success-response';
import { privateAuthResponse } from '@/features/auth/server/auth-response';
import { forwardPublicGoApi } from '@/server/api-adapter/public-route';

export const runtime = 'nodejs';

export async function GET(request: Request) {
  const resolution = resolveAuthRoute();
  if (!resolution.available) return privateAuthResponse(resolution.response);
  if (resolution.backend === 'go-api') {
    return privateAuthResponse(
      await forwardPublicGoApi(request, { method: 'GET', path: 'auth/passkeys/status' })
    );
  }
  return privateAuthResponse(apiSuccessResponse({ enabled: true }));
}
