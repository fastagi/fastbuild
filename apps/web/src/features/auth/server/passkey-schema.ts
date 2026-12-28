import 'server-only';

import { z } from 'zod';

const challengeToken = z.string().min(1).max(128);

/** Shape only: the API verifies every WebAuthn field. */
const credential = z.looseObject({
  id: z.string().min(1).max(2048),
  rawId: z.string().min(1).max(2048),
  type: z.literal('public-key'),
  response: z.record(z.string(), z.unknown()),
});

export const passkeyAssertionSchema = z.object({ challenge_token: challengeToken, credential });

export const passkeyRegistrationSchema = z.object({
  challenge_token: challengeToken,
  credential,
  name: z.string().trim().min(1).max(64).optional(),
});

export const passkeyRenameSchema = z.object({ name: z.string().trim().min(1).max(64) });
