import * as z from 'zod/mini';

export const operatorSchema = z.object({
  id: z.int().check(z.positive()),
  username: z.string(),
  email: z.string(),
  nickname: z.string(),
});

export const operatorSessionSchema = z.object({
  operator: operatorSchema,
  csrf_token: z.string().check(z.minLength(16), z.maxLength(128)),
});

export const mfaStatusSchema = z.object({
  enabled: z.boolean(),
  method: z.string(),
  remaining_recovery_codes: z.int().check(z.nonnegative()),
  enrolled_at: z.optional(z.string()),
});

export const mfaTotpEnrollSchema = z.object({
  secret: z.string().check(z.minLength(1)),
  otpauth_uri: z.string().check(z.minLength(1)),
  issuer: z.string().check(z.minLength(1)),
  account_name: z.string().check(z.minLength(1)),
});

export const mfaTotpVerifySchema = z.object({
  enabled: z.literal(true),
  recovery_codes: z.array(z.string().check(z.minLength(1))),
});

export const mfaTotpDisableSchema = z.object({
  enabled: z.literal(false),
});

export type Operator = z.infer<typeof operatorSchema>;
export type OperatorSession = z.infer<typeof operatorSessionSchema>;
export type MfaStatus = z.infer<typeof mfaStatusSchema>;
export type MfaTotpEnroll = z.infer<typeof mfaTotpEnrollSchema>;
export type MfaTotpVerify = z.infer<typeof mfaTotpVerifySchema>;
export type MfaTotpDisable = z.infer<typeof mfaTotpDisableSchema>;

export interface SignInInput {
  identifier: string;
  password: string;
  /** TOTP or recovery code; sent only after sign-in answered AUTH.MFA_REQUIRED. */
  code?: string;
}
