import * as z from 'zod/mini';

export const appSettingSchema = z.object({
  scope: z.literal('app'),
  key: z.string(),
  kind: z.enum(['string', 'boolean', 'integer', 'enum', 'timezone']),
  visibility: z.string(),
  value: z.union([z.string(), z.number(), z.boolean()]),
  version: z.int().check(z.minimum(0)),
  source: z.enum(['default', 'override']),
  options: z.optional(z.array(z.string())),
  updated_at: z.nullable(z.string()),
});

export const appSettingListSchema = z.array(appSettingSchema);

export type AppSetting = z.infer<typeof appSettingSchema>;
export type AppSettingValue = AppSetting['value'];
