import * as z from 'zod/mini';

export const auditEntrySchema = z.object({
  id: z.int().check(z.positive()),
  user_id: z.optional(z.int().check(z.positive())),
  actor_type: z.string(),
  action: z.string(),
  resource: z.string(),
  target_type: z.optional(z.string()),
  target_id: z.optional(z.string()),
  result: z.optional(z.string()),
  method: z.string(),
  path: z.string(),
  status_code: z.int(),
  request_id: z.optional(z.string()),
  created_at: z.string(),
});

/** A keyset page: no total, and `next_cursor` reads the next, older page. */
export const auditPageSchema = z.object({
  code: z.literal(0),
  data: z.array(auditEntrySchema),
  meta: z.object({
    per_page: z.int().check(z.minimum(1)),
    has_more: z.boolean(),
    next_cursor: z.nullable(z.string().check(z.maxLength(128))),
  }),
});

export type AuditEntry = z.infer<typeof auditEntrySchema>;
export type AuditPage = z.infer<typeof auditPageSchema>;

/** Filters kept in the URL. `from` and `to` are local calendar days (YYYY-MM-DD); `to` is inclusive. */
export interface AuditSearch {
  action?: string | undefined;
  user_id?: number | undefined;
  from?: string | undefined;
  to?: string | undefined;
  /** Opaque keyset position from the previous page; absent means the newest entries. */
  cursor?: string | undefined;
}
